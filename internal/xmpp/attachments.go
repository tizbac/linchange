package xmpp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/linchange/linchange/internal/auth/secret"
	"github.com/linchange/linchange/internal/blobstore"
	"github.com/linchange/linchange/internal/store"
)

// uploadTTL is how long a reserved upload slot stays open.
const uploadTTL = 10 * time.Minute

// maxUploadBytes bounds one attachment: images and small documents are the
// point, not archives.
const maxUploadBytes = 32 << 20

// uploadSlot is one reserved XEP-0363 slot: the token in the URL is the
// credential for the single upload it names.
type uploadSlot struct {
	token       string
	address     string
	counterpart string
	name        string
	mime        string
	size        int64
	expires     time.Time
}

// slotStore keeps the open slots of this instance; a slot never leaves the
// process that reserved it, which is why the upload URL carries its token.
type slotStore struct {
	mu    sync.Mutex
	slots map[string]uploadSlot
}

func newSlotStore() *slotStore {
	return &slotStore{slots: map[string]uploadSlot{}}
}

func (s *slotStore) put(slot uploadSlot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.slots[slot.token] = slot
}

func (s *slotStore) take(token string) (uploadSlot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot, ok := s.slots[token]
	delete(s.slots, token)
	if !ok || time.Now().After(slot.expires) {
		return uploadSlot{}, false
	}
	return slot, true
}

// newUploadToken reserves a slot for one attachment and returns its token.
func (s *Server) newUploadToken(address, counterpart, name, mime string, size int64) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("xmpp: reserving an upload slot: %w", err)
	}
	token := hex.EncodeToString(b[:])
	s.slots.put(uploadSlot{
		token:       token,
		address:     address,
		counterpart: counterpart,
		name:        name,
		mime:        mime,
		size:        size,
		expires:     time.Now().Add(uploadTTL),
	})
	return token, nil
}

// UploadHandler serves the PUT half of an XEP-0363 slot: the bytes become one
// item of the unified blob store and one row of the attachment table.
func (s *Server) UploadHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		token := path.Base(strings.TrimSuffix(r.URL.Path, "/"))
		slot, ok := s.slots.take(token)
		if !ok {
			http.Error(w, "the upload slot is gone", http.StatusNotFound)
			return
		}
		body := io.LimitReader(r.Body, maxUploadBytes+1)
		data, err := io.ReadAll(body)
		if err != nil {
			http.Error(w, "the upload could not be read", http.StatusBadRequest)
			return
		}
		if int64(len(data)) > maxUploadBytes {
			http.Error(w, "the attachment is too large", http.StatusRequestEntityTooLarge)
			return
		}
		if slot.size > 0 && int64(len(data)) > slot.size {
			http.Error(w, "the attachment grew past its slot", http.StatusRequestEntityTooLarge)
			return
		}
		digest, size, err := s.blobs.Put(data)
		if err != nil {
			http.Error(w, "the attachment could not be stored", http.StatusInternalServerError)
			return
		}
		_, err = s.opts.DB.ExecContext(r.Context(), `
			INSERT INTO xmpp_attachments (token, digest, sender, counterpart, name, mime, size)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			token, digest.String(), slot.address, slot.counterpart, slot.name, slot.mime, size)
		if err != nil {
			http.Error(w, "the attachment could not be recorded", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"url":"/xmpp/files/%s"}`, token)
	})
}

// FileHandler serves one stored attachment. The URL names the attachment
// either by its content digest or by the upload token an XEP-0363 slot handed
// out (the token is the key until the digest is known). The reader must be a
// party of the conversation the attachment belongs to: its sender, the peer of
// a one-to-one message, or a member of the room.
func (s *Server) FileHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		handle := path.Base(strings.TrimSuffix(r.URL.Path, "/"))
		// The row the URL names, by digest or by token. Which column matched
		// decides how access is judged below, so it comes back with the row.
		var (
			digestText  string
			sender      string
			counterpart string
			byToken     bool
		)
		err := s.opts.DB.QueryRowContext(r.Context(), `
			SELECT digest, sender, counterpart, token = $1 FROM xmpp_attachments
			WHERE digest = $1 OR token = $1 LIMIT 1`, handle).
			Scan(&digestText, &sender, &counterpart, &byToken)
		if err != nil {
			http.Error(w, "unknown attachment", http.StatusNotFound)
			return
		}
		digest, err := blobstore.ParseDigest(digestText)
		if err != nil {
			http.Error(w, "the attachment is unreadable", http.StatusInternalServerError)
			return
		}
		// An XEP-0363 GET URL names the attachment by the unguessable token the
		// slot handed out, and the XEP asks that anyone who knows the URL be
		// able to fetch it — the recipient of a chat message has no credential
		// to attach to a plain link, so the token is the whole credential. An
		// attachment already tied to a conversation (a non-empty counterpart)
		// is not given away by its token alone.
		givenAway := byToken && counterpart == ""
		if !givenAway {
			reader, ok := s.authenticateBearer(r.Context(), r.Header.Get("Authorization"))
			if !ok {
				http.Error(w, "the attachment needs a credential", http.StatusUnauthorized)
				return
			}
			// The uploader and the room's peers are parties.
			allowed := sender == reader || counterpart == reader || counterpart == ""
			if !allowed && strings.Contains(counterpart, "@") && isRoomJID(counterpart, s.opts.Domain) {
				room, rerr := s.rooms.GetByJID(r.Context(), counterpart)
				if rerr == nil {
					members, merr := s.rooms.Members(r.Context(), room.ID)
					if merr == nil {
						for _, m := range members {
							if m.Address == reader {
								allowed = true
								break
							}
						}
					}
				}
			}
			if !allowed {
				http.Error(w, "you are not a party of this conversation", http.StatusForbidden)
				return
			}
		}
		data, err := s.blobs.Get(digest)
		if err != nil {
			http.Error(w, "the attachment could not be read", http.StatusInternalServerError)
			return
		}
		var mime, name string
		_ = s.opts.DB.QueryRowContext(r.Context(), `SELECT mime, name FROM xmpp_attachments WHERE digest = $1`, digestText).Scan(&mime, &name)
		if mime == "" {
			mime = "application/octet-stream"
		}
		w.Header().Set("Content-Type", mime)
		if name != "" {
			w.Header().Set("Content-Disposition", "inline; filename=\""+name+"\"")
		}
		_, _ = w.Write(data)
	})
}

// authenticateBearer resolves a bearer credential to the address behind it: a
// web credential the linchange UI minted, or an application password of the
// shape mail and calendar hand to external clients.
func (s *Server) authenticateBearer(ctx context.Context, header string) (string, bool) {
	token, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || token == "" {
		return "", false
	}
	address, ok, err := s.webAuth.Resolve(ctx, token)
	if err != nil {
		return "", false
	}
	if ok {
		return address, true
	}
	prefix, secretPart, ok := splitAppToken(token)
	if !ok {
		return "", false
	}
	tokens := store.NewApplicationTokens()
	stored, err := tokens.Find(ctx, s.opts.DB, prefix)
	if err != nil {
		return "", false
	}
	hash, err := hex.DecodeString(stored.TokenHash)
	if err != nil || len(hash) == 0 || !secret.Equal(secretPart, hash) {
		return "", false
	}
	return stored.Address, true
}

// splitAppToken separates the public prefix and the secret of an application
// password (lcapp_<prefix>_<secret>), the shape mailauth hands external clients.
func splitAppToken(token string) (string, string, bool) {
	rest, ok := strings.CutPrefix(token, "lcapp_")
	if !ok {
		return "", "", false
	}
	prefix, secretPart, ok := strings.Cut(rest, "_")
	if !ok || prefix == "" || secretPart == "" {
		return "", "", false
	}
	return prefix, secretPart, true
}

func isRoomJID(j, domain string) bool {
	at := strings.IndexByte(j, '@')
	if at < 0 {
		return false
	}
	return j[at+1:] == "conference."+domain
}
