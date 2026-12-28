package xmpp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/internal/auth/mailauth"
	"github.com/linchange/linchange/internal/auth/policy"
)

// webCredentialTTL is how long a credential minted for the embedded web client
// stays usable. The web UI mints one while the user is signed in; signing out
// revokes it, and expiry caps a leaked one.
const webCredentialTTL = 12 * time.Hour

// WebCredentials mints and checks the short-lived credentials the linchange web
// UI uses so the embedded chat client signs in without an application password:
// the web session is already authenticated, and handing the account password to
// a chat component would widen what that component can do.
type WebCredentials struct {
	db *sqlx.DB
}

// NewWebCredentials opens the credential store.
func NewWebCredentials(db *sqlx.DB) *WebCredentials { return &WebCredentials{db: db} }

// Mint issues a credential for the address and returns it once; only its digest
// is stored.
func (w *WebCredentials) Mint(ctx context.Context, address string) (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("xmpp: minting a web credential: %w", err)
	}
	token := hex.EncodeToString(raw[:])
	_, err := w.db.ExecContext(ctx, `
		INSERT INTO xmpp_web_credentials (token_hash, address, expires_at)
		VALUES ($1, $2, now() + $3::interval)`,
		hashToken(token), address, fmt.Sprintf("%d seconds", int(webCredentialTTL.Seconds())))
	if err != nil {
		return "", fmt.Errorf("xmpp: storing the web credential: %w", err)
	}
	return token, nil
}

// Revoke drops every credential of the address (sign-out).
func (w *WebCredentials) Revoke(ctx context.Context, address string) error {
	_, err := w.db.ExecContext(ctx, `DELETE FROM xmpp_web_credentials WHERE address = $1`, address)
	return err
}

// Resolve maps a presented credential to its address, or false when it is not a
// live web credential.
func (w *WebCredentials) Resolve(ctx context.Context, token string) (string, bool, error) {
	var address string
	err := w.db.QueryRowContext(ctx, `
		SELECT address FROM xmpp_web_credentials
		WHERE token_hash = $1 AND expires_at > now()`, hashToken(token)).Scan(&address)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("xmpp: resolving the web credential: %w", err)
	}
	return address, true, nil
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// authenticate resolves the credential presented at sign-in to a principal. The
// order is the product decision: a web credential the linchange UI minted, a
// guest credential for a meeting invitee without an account, then an
// application password (external clients), then the account password itself.
// mailauth owns the rules for the last two, including the application-password
// digests and the deployment's refusals.
func (s *Server) authenticate(ctx context.Context, login, password string) (string, error) {
	if login == "" || password == "" {
		return "", errAuthFailed
	}
	address, ok, err := s.webAuth.Resolve(ctx, password)
	if err != nil {
		return "", err
	}
	if ok {
		// A web credential names its address already; the account must still
		// be enabled.
		var enabled bool
		err = s.opts.DB.QueryRowContext(ctx, `SELECT enabled FROM users WHERE address = $1`, address).Scan(&enabled)
		if err != nil {
			return "", fmt.Errorf("xmpp: loading %s: %w", address, err)
		}
		if !enabled {
			return "", errAuthFailed
		}
		return address, nil
	}
	// A guest credential signs a meeting invitee in under a guest JID. The
	// invitation token is what authorised them; the credential is spent here.
	guestJID, _, ok, err := s.guestAuth.Resolve(ctx, password)
	if err != nil {
		return "", err
	}
	if ok {
		return guestJID + "@" + s.opts.Domain, nil
	}
	address, err = s.resolveLogin(ctx, login)
	if err != nil {
		return "", err
	}
	principal, err := s.opts.Verifier.Authenticate(ctx, address, password, policy.ActionXMPP)
	if err != nil {
		if errors.Is(err, mailauth.ErrRejected) {
			return "", errAuthFailed
		}
		return "", err
	}
	return principal.Address, nil
}

// resolveLogin turns the username a client presented at SASL into the mail
// address it names. XMPP clients present the SASL username the way their
// library does, and many present the bare localpart of the JID rather than the
// full address; the account is found by its localpart. The deployment's own
// domain settles the login when more than one account carries it; an
// ambiguity that domain cannot settle is refused rather than guessed.
func (s *Server) resolveLogin(ctx context.Context, login string) (string, error) {
	if strings.Contains(login, "@") {
		return login, nil
	}
	rows, err := s.opts.DB.QueryContext(ctx,
		`SELECT address FROM users WHERE address_local = $1 AND enabled AND deleted_at IS NULL`,
		login)
	if err != nil {
		return "", fmt.Errorf("xmpp: resolving %s: %w", login, err)
	}
	defer rows.Close()
	var candidates []string
	for rows.Next() {
		var address string
		if err := rows.Scan(&address); err != nil {
			return "", fmt.Errorf("xmpp: resolving %s: %w", login, err)
		}
		candidates = append(candidates, address)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("xmpp: resolving %s: %w", login, err)
	}
	switch len(candidates) {
	case 0:
		// Nobody holds this localpart; hand the login on untouched so the
		// refusal comes from the credential check, not from here.
		return login, nil
	case 1:
		return candidates[0], nil
	}
	home := login + "@" + s.opts.Domain
	for _, address := range candidates {
		if strings.EqualFold(address, home) {
			return address, nil
		}
	}
	return "", errAuthFailed
}

var errAuthFailed = errors.New("xmpp: the credential was refused")
