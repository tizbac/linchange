package httpapi

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/linchange/linchange/internal/auth/policy"
	"github.com/linchange/linchange/internal/blobstore"
	"github.com/linchange/linchange/internal/contacts"
	"github.com/linchange/linchange/internal/store"
	"github.com/linchange/linchange/internal/webmail"
)

// maxMailBody bounds a request that carries a message being composed.
//
// It is much larger than the auth limit because a compose posts attachments,
// which arrive base64-encoded and therefore about a third larger than the files.
// The webmail service enforces the real limits on the decoded bytes; this one
// exists so that an oversized request is refused before it is decoded.
const maxMailBody = 32 << 20

// mountMail routes the webmail API.
//
// Every route here is under the authenticated group, and every handler
// resolves the mailbox owner from the token rather than from the request. A
// handler that took an owner from a path segment would be one missing check away
// from serving one user's mail to another.
func (s *Server) mountMail(r chi.Router) {
	r.Route("/mail", func(r chi.Router) {
		r.Use(s.requireAuth)
		r.Use(s.requirePasswordChanged)
		r.Use(s.sharedMailbox)
		r.Get("/folders", s.handleListFolders)
		r.Post("/folders", s.handleCreateFolder)
		r.Patch("/folders/{id}", s.handleRenameFolder)
		r.Delete("/folders/{id}", s.handleDeleteFolder)
		r.Post("/folders/{id}/empty", s.handleEmptyFolder)
		r.Get("/folders/{id}/messages", s.handleListMessages)
		r.Get("/folders/{id}/threads", s.handleListThreads)
		r.Get("/folders/{id}/sort", s.handleGetMailSort)
		r.Put("/folders/{id}/sort", s.handleSetMailSort)

		r.Get("/messages/search", s.handleSearchMessages)
		r.Get("/messages/{id}", s.handleGetMessage)
		r.Get("/messages/{id}/raw", s.handleRawMessage)
		r.Get("/messages/{id}/attachments/{index}", s.handleAttachment)
		r.Post("/messages/{id}/attachments/{index}/drive", s.handleAttachmentToDrive)
		r.Get("/messages/{id}/inline/{contentID}", s.handleInlineImage)
		r.Post("/messages/{id}/read", s.handleMarkRead)
		r.Post("/messages/{id}/flags", s.handleSetFlag)

		r.Post("/messages/move", s.handleMoveMessages)
		r.Post("/messages/trash", s.handleTrashMessages)
		r.Post("/messages/archive", s.handleArchiveMessages)
		r.Post("/messages/delete", s.handleDeleteMessages)
		r.Post("/messages/export", s.handleExportMessages)

		r.Get("/threads/{key}", s.handleGetThread)

		r.Get("/settings", s.handleMailSettings)
		r.Post("/compose/send", s.handleSend)
		r.Post("/compose/draft", s.handleSaveDraft)

		r.Get("/rules", s.handleListRules)
		r.Post("/rules", s.handleCreateRule)
		r.Put("/rules/{id}", s.handleUpdateRule)
		r.Post("/rules/{id}/enabled", s.handleEnableRule)
		r.Delete("/rules/{id}", s.handleDeleteRule)

		r.Get("/aliases", s.handleOwnAliases)
		r.Get("/shared", s.handleAccessibleShared)

		s.mountImportRoutes(r)
		s.mountPSTImportRoutes(r)

		r.Get("/signature", s.handleGetSignature)
		r.Put("/signature", s.handleSaveSignature)
		r.Delete("/signature", s.handleClearSignature)

		// Image upload endpoints for TinyMCE
		r.Post("/images/signature", s.handleUploadSignatureImage)
		r.Post("/images/compose", s.handleUploadComposeImage)
		r.Get("/images/inline/{cid}", s.handleInlineSignatureImage)
	})
}

// handleGetSignature returns the caller's stored signature.
//
// A user who has never set one gets an empty signature rather than a 404, so
// that a client can load the editor and show an empty box without treating the
// ordinary case as an error.
func (s *Server) handleGetSignature(w http.ResponseWriter, r *http.Request) {
	sig, err := s.mail.Signature(r.Context(), mailOwner(r))
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"html":  sig.HTML,
		"owner": sig.Owner,
	})
}

// signatureRequest is the body of a signature write.
type signatureRequest struct {
	// HTML is the signature as the user wrote it. An empty value is a valid
	// request that clears the signature, so that a client has one call for both
	// "set" and "remove" rather than having to know which it is doing.
	HTML string `json:"html"`
}

// handleSaveSignature stores the caller's signature.
func (s *Server) handleSaveSignature(w http.ResponseWriter, r *http.Request) {
	var req signatureRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}

	sig, err := s.mail.SaveSignature(r.Context(), mailOwner(r), req.HTML)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"html":  sig.HTML,
		"owner": sig.Owner,
	})
}

// handleClearSignature removes the caller's signature.
func (s *Server) handleClearSignature(w http.ResponseWriter, r *http.Request) {
	if err := s.mail.ClearSignature(r.Context(), mailOwner(r)); err != nil {
		s.writeMailError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"html": "", "owner": mailOwner(r)})
}

// handleUploadSignatureImage uploads an image for use in a signature.
// The image is stored temporarily and a CID is returned for referencing it.
func (s *Server) handleUploadSignatureImage(w http.ResponseWriter, r *http.Request) {
	// Limit to 1 MB per image
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	defer r.Body.Close()

	file, _, err := r.FormFile("image")
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "no image provided")
		return
	}
	defer file.Close()

	// Read and validate the image
	imgData, err := io.ReadAll(file)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "could not read image")
		return
	}

	// Detect MIME type from content
	mimeType := http.DetectContentType(imgData)
	allowed := map[string]bool{
		"image/png":  true,
		"image/jpeg": true,
		"image/gif":  true,
		"image/webp": true,
	}
	if !allowed[mimeType] {
		s.writeError(w, http.StatusBadRequest, "unsupported image type: "+mimeType)
		return
	}

	// Store the image in the signature image store and get a CID
	cid, err := s.mail.StoreSignatureImage(r.Context(), mailOwner(r), imgData, mimeType)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}

	s.writeJSON(w, http.StatusOK, map[string]string{"cid": cid})
}

// handleInlineSignatureImage serves a signature/compose image by CID.
// The CID has the format "sig-<sha256>" and the image is retrieved from the blobstore via the mail service.
func (s *Server) handleInlineSignatureImage(w http.ResponseWriter, r *http.Request) {
	cid := pathParam(r, "cid")
	if cid == "" || !strings.HasPrefix(cid, "sig-") {
		s.writeError(w, http.StatusBadRequest, "invalid CID")
		return
	}
	hashStr := strings.TrimPrefix(cid, "sig-")
	digest, err := blobstore.ParseDigest(hashStr)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "invalid CID format")
		return
	}
	data, err := s.mail.GetBlob(r.Context(), digest)
	if err != nil {
		if errors.Is(err, blobstore.ErrNotFound) {
			s.writeError(w, http.StatusNotFound, "image not found")
			return
		}
		s.log.Error("failed to get signature image", "error", err, "cid", cid)
		s.writeError(w, http.StatusInternalServerError, "could not read image")
		return
	}
	// Detect MIME type from content
	mimeType := http.DetectContentType(data)
	serveDownload(w, mimeType, cid, data)
}

// handleUploadComposeImage uploads an image for use in a message body.
// The image is stored and a CID is returned for referencing it inline.
func (s *Server) handleUploadComposeImage(w http.ResponseWriter, r *http.Request) {
	// Limit to 5 MB per image (larger than signature for message body images)
	r.Body = http.MaxBytesReader(w, r.Body, 5<<20)
	defer r.Body.Close()

	file, _, err := r.FormFile("image")
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "no image provided")
		return
	}
	defer file.Close()

	imgData, err := io.ReadAll(file)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "could not read image")
		return
	}

	mimeType := http.DetectContentType(imgData)
	allowed := map[string]bool{
		"image/png":  true,
		"image/jpeg": true,
		"image/gif":  true,
		"image/webp": true,
	}
	if !allowed[mimeType] {
		s.writeError(w, http.StatusBadRequest, "unsupported image type: "+mimeType)
		return
	}

	// Use the same store for compose images
	cid, err := s.mail.StoreSignatureImage(r.Context(), mailOwner(r), imgData, mimeType)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}

	s.writeJSON(w, http.StatusOK, map[string]string{"cid": cid})
}

// mailOwner is the mailbox a request acts on.
//
// It is the authenticated address, always. The only exception is a shared
// mailbox, which is named explicitly and checked against the caller's grants by
// the sharedMailbox middleware before the handler runs.
func mailOwner(r *http.Request) string {
	if owner, ok := r.Context().Value(mailOwnerKey).(string); ok && owner != "" {
		return owner
	}
	return Principal(r.Context()).Address
}

// sharedMailbox resolves the ?owner= query on the mail routes.
//
// Without it every mail request acts on the caller's own mailbox. With it the
// request acts on a shared mailbox, and the caller's grant decides whether that
// is allowed at all. The decision is the shared-mailbox policy itself, asked as
// the action the request performs: reading needs read access, changing mail in
// the mailbox needs editor since a member who could move or delete messages in
// somebody else's mailbox is effectively administering it, and sending as the
// mailbox is the owner action it is, because the From header is the identity a
// third party sees.
//
// Doing this once, in middleware, is what keeps a new route from forgetting the
// check. Handlers below pass mailOwner(r) straight to services that are scoped
// by owner, and they are correct only because this ran first. The access is
// re-evaluated on every request, so a grant withdrawn after the shared listing
// was fetched is enforced on the next action, not on the next page load.
func (s *Server) sharedMailbox(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller := Principal(r.Context()).Address
		requested := r.URL.Query().Get("owner")
		if requested == "" || strings.EqualFold(requested, caller) {
			next.ServeHTTP(w, r)
			return
		}

		access, err := s.grants.Access(r.Context(), s.db, requested, caller)
		if err != nil || !sharedMailboxActionAllowed(r, access) {
			s.writeError(w, http.StatusForbidden, "you do not have access to that mailbox")
			return
		}

		ctx := context.WithValue(r.Context(), mailOwnerKey, requested)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// sharedMailboxActionAllowed reports whether the access covers the action the
// request performs. The decision is the shared-mailbox policy itself — the same
// one the /mail/shared listing reports through SharedPermissionsFor — asked as
// the action the route carries out, so the listing and the enforcement cannot
// drift apart.
func sharedMailboxActionAllowed(r *http.Request, access policy.SharedAccess) bool {
	var action policy.Action
	switch {
	case r.Method == http.MethodGet:
		action = policy.ActionReadMailbox
	case strings.HasPrefix(r.URL.Path, "/api/v1/mail/compose/send"):
		// Sending from the mailbox puts its address in the From header a third
		// party sees, which is the owner action.
		action = policy.ActionSendMail
	case strings.HasPrefix(r.URL.Path, "/api/v1/mail/compose/") ||
		strings.HasPrefix(r.URL.Path, "/api/v1/mail/images/"):
		// Drafts and staged images contribute a message to the mailbox: the
		// operation the policy table leaves out, kept at the level it had.
		return access.AtLeast(policy.GrantContribute)
	default:
		action = policy.ActionManageMailbox
	}
	return policy.CanSharedMailbox(action, access) == nil
}

// readOwner resolves the mailbox a read request acts on.
//
// Reads default to the caller's own mail. A ?owner= parameter names a shared
// mailbox instead, and the grant check decides whether the caller may look at
// it: every query below is still scoped to the owner it is handed, so opening a
// shared mailbox never loosens the scoping, it only redirects it to a mailbox
// the caller has been shown to have access to.
//
// The sharedMailbox middleware above has already granted this for every route
// under /mail, so what is left here is the comparison: a handler that resolves
// its owner this way still sees the shared address, never the caller's.
func (s *Server) readOwner(w http.ResponseWriter, r *http.Request) (string, bool) {
	owner := strings.ToLower(strings.TrimSpace(mailOwner(r)))
	v := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("owner")))
	if v == "" || v == owner {
		return owner, true
	}
	access, err := s.grants.Access(r.Context(), s.db, v, owner)
	if err != nil || !access.AtLeast(policy.GrantRead) {
		s.writeMailError(w, r, webmail.ErrDenied)
		return "", false
	}
	return v, true
}

// writeMailError maps a service error onto a status.
//
// The mapping is one function so that every route answers the same way: not
// found for anything the caller cannot see, denied for the policy refusals,
// invalid for a request the user can fix, and 500 only for what the user cannot.
func (s *Server) writeMailError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case err == nil:
		return
	case errors.Is(err, webmail.ErrNotFound), errors.Is(err, store.ErrNotFound):
		s.writeError(w, http.StatusNotFound, "not found")
	case errors.Is(err, webmail.ErrDenied), errors.Is(err, webmail.ErrQuota):
		if errors.Is(err, webmail.ErrQuota) {
			s.writeError(w, http.StatusForbidden, "the mailbox is full")
			return
		}
		s.writeError(w, http.StatusForbidden, "not permitted")
	case errors.Is(err, webmail.ErrInvalid):
		// The message names the field, and it is the user's own input, so it is
		// safe and useful to send back.
		s.writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), "webmail: "))
	default:
		s.log.Error("mail request failed", "error", err, "path", r.URL.Path)
		s.writeError(w, http.StatusInternalServerError, "the request could not be completed")
	}
}

// pathID reads a numeric path parameter.
func pathID(r *http.Request, name string) (int64, bool) {
	raw := chi.URLParam(r, name)
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// pathParam is a path parameter with its percent-escapes decoded.
//
// A client that escapes its path segments correctly — Angular's HttpClient does
// it for every address it puts in a URL — sends "root%40example.com", and chi
// reports the segment exactly as it arrived in the route path. Read raw, the
// address that reaches the service is one nobody has, so a perfectly ordinary
// request (change the password of an account that is right there on screen) is
// answered with 404 "no such thing".
//
// The meeting and CalDAV routes already decode for this reason. Doing it per
// handler is how half of them came to be right and half wrong, so every string
// parameter is read through here instead: an unescaped value passes through
// unchanged, and both spellings reach the same row.
func pathParam(r *http.Request, name string) string {
	raw := chi.URLParam(r, name)
	if decoded, err := url.PathUnescape(raw); err == nil {
		return decoded
	}
	// Not a decodable escape, so what arrived is what it says.
	return raw
}

// decodeMailBody reads a compose-sized JSON body.
func decodeMailBody(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxMailBody)
	defer r.Body.Close()

	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// queryInt reads an optional integer query parameter within bounds.
func queryInt(r *http.Request, name string, def, min, max int) int {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

// queryBool reads an optional boolean query parameter.
func queryBool(r *http.Request, name string) bool {
	v, err := strconv.ParseBool(strings.TrimSpace(r.URL.Query().Get(name)))
	if err != nil {
		return false
	}
	return v
}

// queryTime reads an RFC 3339 timestamp, which is how a cursor comes back.
func queryTime(r *http.Request, name string) time.Time {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

// ---------------------------------------------------------------------------
// Folders.
// ---------------------------------------------------------------------------

func (s *Server) handleListFolders(w http.ResponseWriter, r *http.Request) {
	// The ?owner= query, when present, was already resolved and checked by the
	// sharedMailbox middleware, so mailOwner is the mailbox this caller may read.
	owner := mailOwner(r)
	folders, err := s.mail.Folders(r.Context(), owner)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	// An owner with no folders at all is a mailbox nothing has ever been
	// delivered to, and the standard set is what every client expects to find:
	// IMAP, EWS and EAS address those folders by name, and the web client has
	// nothing to open without them. Creating them here is idempotent and covers
	// mailboxes declared before that was done at creation time.
	if len(folders) == 0 {
		if err := s.mail.EnsureFolders(r.Context(), owner); err != nil {
			s.writeMailError(w, r, err)
			return
		}
		if folders, err = s.mail.Folders(r.Context(), owner); err != nil {
			s.writeMailError(w, r, err)
			return
		}
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"folders": folders})
}

func (s *Server) handleCreateFolder(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name     string `json:"name"`
		ParentID *int64 `json:"parent_id"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}

	folder, err := s.mail.CreateFolderIn(r.Context(), mailOwner(r), in.Name, in.ParentID)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, folder)
}

func (s *Server) handleRenameFolder(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "malformed folder id")
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}

	folder, err := s.mail.RenameFolder(r.Context(), mailOwner(r), id, in.Name)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, folder)
}

func (s *Server) handleDeleteFolder(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "malformed folder id")
		return
	}
	if err := s.mail.DeleteFolder(r.Context(), mailOwner(r), id); err != nil {
		s.writeMailError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleEmptyFolder(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "malformed folder id")
		return
	}
	moved, err := s.mail.EmptyFolder(r.Context(), mailOwner(r), id)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]int{"moved": moved})
}

// ---------------------------------------------------------------------------
// Messages.
// ---------------------------------------------------------------------------

func (s *Server) handleListMessages(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "malformed folder id")
		return
	}

	owner, ok := s.readOwner(w, r)
	if !ok {
		return
	}

	// The list is ordered by one column in one direction, chosen per request.
	// An unknown column or direction is a mistake the client can fix, so it is
	// answered with a 400 rather than silently reordered.
	sort := r.URL.Query().Get("sort")
	if sort == "" {
		sort = "date"
	}
	if !validMailSortKey(sort) {
		s.writeError(w, http.StatusBadRequest, "unknown sort column")
		return
	}
	dir := r.URL.Query().Get("dir")
	if dir == "" {
		dir = "desc"
	}
	if dir != "asc" && dir != "desc" {
		s.writeError(w, http.StatusBadRequest, "unknown sort direction")
		return
	}

	page, err := s.mail.Messages(r.Context(), owner, webmail.ListQuery{
		FolderID:    id,
		Limit:       queryInt(r, "limit", 50, 1, 200),
		Sort:        sort,
		Ascending:   dir == "asc",
		CursorDate:  queryTime(r, "before"),
		CursorID:    int64(queryInt(r, "before_id", 0, 0, 1<<62)),
		CursorValue: r.URL.Query().Get("before_value"),
		UnreadOnly:  queryBool(r, "unread"),
		Flagged:     queryBool(r, "flagged"),
	})
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, page)
}

// validMailSortKey is the set of columns the message list can be ordered by.
func validMailSortKey(key string) bool {
	switch key {
	case "date", "from", "subject":
		return true
	}
	return false
}

// handleGetMailSort returns the sort the user last used in a folder, or empty
// keys when they never sorted it — the same contract the Files list keeps.
func (s *Server) handleGetMailSort(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		return
	}
	pref, err := store.GetMailSortPref(r.Context(), s.db, Principal(r.Context()).Address, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.writeJSON(w, http.StatusOK, map[string]string{"key": "", "dir": ""})
			return
		}
		s.writeError(w, http.StatusInternalServerError, "could not read the sort preference")
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"key": pref.SortKey, "dir": pref.SortDir})
}

// handleSetMailSort remembers the sort the user picked for a folder.
func (s *Server) handleSetMailSort(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		return
	}
	var in struct {
		Key string `json:"key"`
		Dir string `json:"dir"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	if !validMailSortKey(in.Key) || (in.Dir != "asc" && in.Dir != "desc") {
		s.writeError(w, http.StatusBadRequest, "unknown sort column or direction")
		return
	}
	if err := store.SetMailSortPref(r.Context(), s.db, Principal(r.Context()).Address, id, in.Key, in.Dir); err != nil {
		s.writeError(w, http.StatusInternalServerError, "could not save the sort preference")
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"key": in.Key, "dir": in.Dir})
}

func (s *Server) handleListThreads(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "malformed folder id")
		return
	}
	owner, ok := s.readOwner(w, r)
	if !ok {
		return
	}
	threads, err := s.mail.Threads(r.Context(), owner, id, queryInt(r, "limit", 50, 1, 200))
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"threads": threads})
}

func (s *Server) handleSearchMessages(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		s.writeError(w, http.StatusBadRequest, "a search needs something to search for")
		return
	}
	folderID := int64(queryInt(r, "folder_id", 0, 0, 1<<62))
	limit := queryInt(r, "limit", 50, 1, 200)

	owner, ok := s.readOwner(w, r)
	if !ok {
		return
	}

	// AI search retrieves by meaning: the query is embedded and the closest
	// messages come back, nearest first. The toggle answers with the word
	// search — flagged, so the interface can say so — whenever the index is
	// not there or the query cannot be embedded: a search the user asked for
	// must not dead-end because the index is off, down, or still catching up.
	aiWanted := r.URL.Query().Get("ai") == "1" && s.embeddings != nil && s.embeddings.Available()
	if aiWanted {
		ids, aerr := s.embeddings.SearchMessages(r.Context(), owner, q, folderID, limit)
		if aerr == nil {
			msgs, merr := s.mail.MessagesByIDs(r.Context(), owner, ids)
			if merr != nil {
				s.writeMailError(w, r, merr)
				return
			}
			s.writeJSON(w, http.StatusOK, map[string]any{
				"messages": msgs,
				"ai":       true,
				"coverage": s.embeddings.Coverage(r.Context(), owner, "message"),
			})
			return
		}
		// The semantic search could not run; the word search below answers.
		aiWanted = false
	}

	messages, err := s.mail.Search(r.Context(), owner, q, folderID, limit)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	resp := map[string]any{"messages": messages, "ai": false}
	if r.URL.Query().Get("ai") == "1" {
		// The toggle was on and the index was not there to answer it.
		resp["ai_requested"] = true
	}
	s.writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleGetMessage(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "malformed message id")
		return
	}
	owner, ok := s.readOwner(w, r)
	if !ok {
		return
	}
	msg, err := s.mail.Message(r.Context(), owner, id)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, msg)
}

func (s *Server) handleRawMessage(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "malformed message id")
		return
	}
	owner, ok := s.readOwner(w, r)
	if !ok {
		return
	}
	raw, err := s.mail.Raw(r.Context(), owner, id)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	// It is served as an attachment rather than rendered: these are somebody
	// else's bytes, and a browser that treated them as a page would be running
	// the sender's HTML on this origin.
	w.Header().Set("Content-Type", "message/rfc822")
	w.Header().Set("Content-Disposition", "attachment")
	http.ServeContent(w, r, "message.eml", time.Time{}, strings.NewReader(string(raw)))
}

func (s *Server) handleAttachment(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "malformed message id")
		return
	}
	index, err := strconv.Atoi(chi.URLParam(r, "index"))
	if err != nil || index < 0 {
		s.writeError(w, http.StatusBadRequest, "malformed attachment index")
		return
	}

	owner, ok := s.readOwner(w, r)
	if !ok {
		return
	}
	att, content, err := s.mail.AttachmentContent(r.Context(), owner, id, index)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	serveDownload(w, att.MIMEType, att.Filename, content)
}

func (s *Server) handleInlineImage(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "malformed message id")
		return
	}
	owner, ok := s.readOwner(w, r)
	if !ok {
		return
	}
	img, content, err := s.mail.InlineImageContent(r.Context(), owner, id, chi.URLParam(r, "contentID"))
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	// Inline images are referenced by the HTML body, so they are served inline
	// rather than as downloads, with a neutral type: a sender-chosen
	// Content-Type of text/html here would be the HTML body being served as an
	// image.
	serveDownload(w, img.MIMEType, img.Filename, content)
}

func (s *Server) handleMarkRead(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "malformed message id")
		return
	}
	var in struct {
		Read bool `json:"read"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	if err := s.mail.MarkRead(r.Context(), mailOwner(r), id, in.Read); err != nil {
		s.writeMailError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSetFlag(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "malformed message id")
		return
	}
	var in struct {
		Flag string `json:"flag"`
		Set  bool   `json:"set"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	if err := s.mail.SetFlag(r.Context(), mailOwner(r), id, in.Flag, in.Set); err != nil {
		s.writeMailError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// serveDownload writes a body with the headers a browser needs to save it under
// the right name.
//
// Both the plain filename and the RFC 5987 form are sent. The plain form is what
// older clients read, and it cannot carry a non-ASCII name, which every
// attachment filename eventually is.
func serveDownload(w http.ResponseWriter, mimeType, filename string, content []byte) {
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("Content-Length", strconv.Itoa(len(content)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Content-Disposition", contentDisposition("attachment", filename))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content)
}

// contentDisposition builds the Content-Disposition value for a name.
//
// The name is sanitised rather than trusted: it came out of somebody else's
// message, so it may contain a quote or a newline that would otherwise let it
// inject a header of its own.
func contentDisposition(kind, filename string) string {
	name := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' {
			return '_'
		}
		return r
	}, filename)
	if name == "" {
		name = "attachment"
	}
	return fmt.Sprintf("%s; filename=\"%s\"; filename*=UTF-8''%s",
		kind, name, url.PathEscape(filename))
}

// messageIDs is the shape every batch action posts.
type messageIDs struct {
	IDs []int64 `json:"ids"`
}

func (s *Server) messageIDs(w http.ResponseWriter, r *http.Request) ([]int64, bool) {
	var in messageIDs
	if err := decodeMailBody(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return nil, false
	}
	if len(in.IDs) == 0 || len(in.IDs) > 500 {
		s.writeError(w, http.StatusBadRequest, "name between 1 and 500 messages")
		return nil, false
	}
	return in.IDs, true
}

func (s *Server) handleMoveMessages(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs      []int64 `json:"ids"`
		FolderID int64   `json:"folder_id"`
	}
	if err := decodeMailBody(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	if len(in.IDs) == 0 || len(in.IDs) > 500 {
		s.writeError(w, http.StatusBadRequest, "name between 1 and 500 messages")
		return
	}
	if in.FolderID <= 0 {
		s.writeError(w, http.StatusBadRequest, "a move needs a destination folder")
		return
	}

	moved, err := s.mail.Move(r.Context(), mailOwner(r), in.IDs, in.FolderID)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]int{"moved": moved})
}

func (s *Server) handleTrashMessages(w http.ResponseWriter, r *http.Request) {
	ids, ok := s.messageIDs(w, r)
	if !ok {
		return
	}
	moved, err := s.mail.Trash(r.Context(), mailOwner(r), ids)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]int{"moved": moved})
}

func (s *Server) handleArchiveMessages(w http.ResponseWriter, r *http.Request) {
	ids, ok := s.messageIDs(w, r)
	if !ok {
		return
	}
	moved, err := s.mail.Archive(r.Context(), mailOwner(r), ids)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]int{"moved": moved})
}

func (s *Server) handleDeleteMessages(w http.ResponseWriter, r *http.Request) {
	ids, ok := s.messageIDs(w, r)
	if !ok {
		return
	}
	deleted, usage, err := s.mail.Delete(r.Context(), mailOwner(r), ids)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"deleted":       deleted,
		"used_bytes":    usage.UsedBytes,
		"message_count": usage.MessageCount,
	})
}

// handleExportMessages streams the selected messages as one zip of .eml
// files. The raw bytes are served attachment-style, exactly as a single
// message's raw export does, so the archive holds the same RFC 5322 bytes a
// mail client would import.
func (s *Server) handleExportMessages(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if err := decodeMailBody(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	if len(in.IDs) == 0 || len(in.IDs) > 500 {
		s.writeError(w, http.StatusBadRequest, "export between 1 and 500 messages")
		return
	}
	owner := mailOwner(r)
	// The subjects name the archive's entries; a message that cannot be read
	// is skipped rather than ending the whole export.
	msgs, err := s.mail.MessagesByIDs(r.Context(), owner, in.IDs)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	subjects := make(map[int64]string, len(msgs))
	for _, m := range msgs {
		subjects[m.ID] = m.Subject
	}

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", contentDisposition("attachment", "messages.zip"))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	zw := zip.NewWriter(w)
	used := make(map[string]int, len(in.IDs))
	for _, id := range in.IDs {
		raw, err := s.mail.Raw(r.Context(), owner, id)
		if err != nil {
			continue
		}
		name := mailExportEntryName(id, subjects[id], used)
		entry, err := zw.Create(name)
		if err != nil {
			break
		}
		if _, err := entry.Write(raw); err != nil {
			break
		}
	}
	// The archive has already started, so an error can only end the stream;
	// the client reports a truncated download. CloseError surfaces a failed
	// flush to the logger.
	if err := zw.Close(); err != nil && s.log != nil {
		s.log.Warn("mail export failed", "path", r.URL.Path, "error", err)
	}
}

// mailExportEntryName builds one archive entry's name: the message's subject
// when it has one, with the characters a zip entry cannot carry replaced, and
// the id as a fallback and as the disambiguator when subjects repeat.
func mailExportEntryName(id int64, subject string, used map[string]int) string {
	base := strings.TrimSpace(subject)
	if base == "" {
		base = fmt.Sprintf("message-%d", id)
	}
	var b strings.Builder
	for _, r := range base {
		switch {
		case r == '/' || r == '\\':
			b.WriteRune('-')
		case r < 0x20 || r == 0x7f:
			// Control characters never name an entry.
		default:
			b.WriteRune(r)
		}
	}
	name := strings.TrimSpace(b.String())
	if name == "" {
		name = fmt.Sprintf("message-%d", id)
	}
	if len(name) > 120 {
		name = name[:120]
	}
	name += ".eml"
	if _, seen := used[name]; seen {
		stem := strings.TrimSuffix(name, ".eml")
		for i := 2; ; i++ {
			candidate := fmt.Sprintf("%s-%d.eml", stem, i)
			if _, seen := used[candidate]; !seen {
				name = candidate
				break
			}
		}
	}
	used[name] = 1
	return name
}

func (s *Server) handleGetThread(w http.ResponseWriter, r *http.Request) {
	key := pathParam(r, "key")
	if strings.TrimSpace(key) == "" {
		s.writeError(w, http.StatusBadRequest, "a thread needs a key")
		return
	}
	owner, ok := s.readOwner(w, r)
	if !ok {
		return
	}
	messages, err := s.mail.Thread(r.Context(), owner, key)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"messages": messages})
}

// ---------------------------------------------------------------------------
// Composing.
// ---------------------------------------------------------------------------

func (s *Server) handleSend(w http.ResponseWriter, r *http.Request) {
	var in webmail.ComposeRequest
	if err := decodeMailBody(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}

	result, err := s.mail.Send(r.Context(), mailOwner(r), in)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	// Writing to somebody is the most reliable statement that you know them,
	// so the recipients go into the sender's personal book. A failure here is
	// logged by the contacts service and never fails the send: the message is
	// already queued.
	recipients := make([]contacts.Recipient, 0, len(in.To)+len(in.Cc)+len(in.Bcc))
	for _, group := range [][]webmail.Address{in.To, in.Cc, in.Bcc} {
		for _, to := range group {
			recipients = append(recipients, contacts.Recipient{Address: to.Address, Name: to.Name})
		}
	}
	s.contacts.AddRecipients(r.Context(), mailOwner(r), recipients)
	// Accepted, not created: the message is queued and the SMTP conversation
	// has not happened yet, so a client that shows "sent" here is overstating
	// what the server knows.
	s.writeJSON(w, http.StatusAccepted, result)
}

func (s *Server) handleSaveDraft(w http.ResponseWriter, r *http.Request) {
	var in webmail.ComposeRequest
	if err := decodeMailBody(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}

	id, err := s.mail.SaveDraft(r.Context(), mailOwner(r), in)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, map[string]int64{"message_id": id})
}

// ---------------------------------------------------------------------------
// Rules.
// ---------------------------------------------------------------------------

func (s *Server) handleListRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.mail.Rules(r.Context(), mailOwner(r))
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"rules": rules})
}

func (s *Server) handleCreateRule(w http.ResponseWriter, r *http.Request) {
	var in webmail.Rule
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	rule, err := s.mail.SaveRule(r.Context(), mailOwner(r), 0, in)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, rule)
}

func (s *Server) handleUpdateRule(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "malformed rule id")
		return
	}
	var in webmail.Rule
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	rule, err := s.mail.SaveRule(r.Context(), mailOwner(r), id, in)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, rule)
}

func (s *Server) handleEnableRule(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "malformed rule id")
		return
	}
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	if err := s.mail.SetRuleEnabled(r.Context(), mailOwner(r), id, in.Enabled); err != nil {
		s.writeMailError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteRule(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "malformed rule id")
		return
	}
	if err := s.mail.DeleteRule(r.Context(), mailOwner(r), id); err != nil {
		s.writeMailError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleOwnAliases lists the aliases that deliver into the caller's mailbox.
//
// It is the composer's recipient list: a user writing to their own alias should
// reach their own mailbox, and it is also how the compose form can say that a
// message to an alias will arrive in the mailbox it points at.
func (s *Server) handleOwnAliases(w http.ResponseWriter, r *http.Request) {
	all, err := s.aliases.ListForTarget(r.Context(), s.db, mailOwner(r))
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}

	type alias struct {
		Address string   `json:"address"`
		Targets []string `json:"targets"`
		Enabled bool     `json:"enabled"`
	}
	out := make([]alias, 0, len(all))
	for _, a := range all {
		targets := make([]string, 0, len(a.Targets))
		for _, t := range a.Targets {
			if t.TargetAddress != nil {
				targets = append(targets, *t.TargetAddress)
			} else if t.WorkgroupID != nil {
				targets = append(targets, fmt.Sprintf("workgroup:%d", *t.WorkgroupID))
			}
		}
		out = append(out, alias{Address: a.Address, Targets: targets, Enabled: a.Enabled})
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"aliases": out})
}

// handleAccessibleShared lists the shared mailboxes the caller may see.
//
// It is a read-only listing for the folder picker: which team mailboxes exist
// and what this member may do with each one. The capabilities are the policy's
// own decisions — the same CanSharedMailbox answers the server enforces at
// execution time — so a client renders controls the server would accept. They
// describe one point in time: a later action is re-evaluated when the server
// performs it, and a grant withdrawn in between is enforced on the next request
// rather than remembered here. Granting and revoking are administrative and
// live under /admin, so this endpoint cannot change access.
func (s *Server) handleAccessibleShared(w http.ResponseWriter, r *http.Request) {
	owner := mailOwner(r)

	grants, err := s.grants.ListForMember(r.Context(), s.db, owner)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}

	type shared struct {
		Address          string `json:"address"`
		Name             string `json:"display_name"`
		Level            string `json:"level"`
		Writable         bool   `json:"writable"`
		CanRead          bool   `json:"can_read"`
		CanManageFolders bool   `json:"can_manage_folders"`
		CanSendAs        bool   `json:"can_send_as"`
	}
	// entry is one listed mailbox with the policy's decisions attached.
	entry := func(box store.SharedMailbox, access policy.SharedAccess) shared {
		perms := policy.SharedPermissionsFor(access)
		level := access.Level
		if level == "" && access.Open {
			// Domain-wide read is a role the listing names even though no grant
			// row carries it.
			level = policy.GrantRead
		}
		return shared{
			Address:          box.Address,
			Name:             box.DisplayName,
			Level:            string(level),
			Writable:         access.AtLeast(policy.GrantContribute),
			CanRead:          perms.CanRead,
			CanManageFolders: perms.CanManageFolders,
			CanSendAs:        perms.CanSendAs,
		}
	}

	out := make([]shared, 0, len(grants))
	seen := make(map[string]bool, len(grants))
	for _, g := range grants {
		if seen[g.SharedAddress] {
			continue
		}
		seen[g.SharedAddress] = true

		box, err := s.shared.Get(r.Context(), s.db, g.SharedAddress)
		if err != nil {
			// A grant whose mailbox has gone is skipped rather than failing the
			// whole list: the caller's own mailboxes are still worth showing.
			s.log.Warn("grant names a mailbox that no longer exists",
				"shared", g.SharedAddress, "error", err)
			continue
		}
		access, err := s.grants.Access(r.Context(), s.db, g.SharedAddress, owner)
		if err != nil {
			continue
		}
		out = append(out, entry(box, access))
	}
	// An open mailbox has no grant row, so nothing above would ever name it even
	// though reading it is allowed. The enumeration is scoped to the caller's own
	// domain, because a mailbox opened to one domain is not opened to another:
	// two domains can share a directory without sharing their mailboxes. It is
	// never writable without a grant, which is what stops "open" from being a way
	// around the grant list.
	if _, domain, found := strings.Cut(owner, "@"); found && domain != "" {
		if boxes, err := s.shared.OpenAccessFor(r.Context(), s.db, domain); err != nil {
			s.log.Warn("could not list open shared mailboxes", "error", err)
		} else {
			for _, box := range boxes {
				if seen[box.Address] {
					continue
				}
				seen[box.Address] = true
				access, err := s.grants.Access(r.Context(), s.db, box.Address, owner)
				if err != nil {
					continue
				}
				out = append(out, entry(box, access))
			}
		}
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"shared": out})
}

// handleMailSettings reports the compose limits the web client needs to decide
// whether an attachment can travel with the message or must become a link.
func (s *Server) handleMailSettings(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, http.StatusOK, map[string]int64{
		"attachment_link_threshold_bytes": s.mailAttachmentLinkBytes,
	})
}

// handleAttachmentToDrive copies one mail attachment into the drive's Mail
// attachments folder and opens a public link for it. The Files page can then
// open the copy with the craft app that edits its type.
func (s *Server) handleAttachmentToDrive(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "malformed message id")
		return
	}
	index, err := strconv.Atoi(chi.URLParam(r, "index"))
	if err != nil || index < 0 {
		s.writeError(w, http.StatusBadRequest, "malformed attachment index")
		return
	}
	owner, ok := s.readOwner(w, r)
	if !ok {
		return
	}
	att, content, err := s.mail.AttachmentContent(r.Context(), owner, id, index)
	if err != nil {
		s.writeMailError(w, r, err)
		return
	}
	file, link, err := s.drive.UploadMailAttachment(r.Context(), owner, att.Filename, att.MIMEType, content)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, map[string]any{
		"file":  s.viewDriveFile(r, file),
		"url":   "/api/v1/public/file/" + link.Token,
		"token": link.Token,
	})
}
