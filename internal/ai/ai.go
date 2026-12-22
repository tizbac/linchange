// Package ai is the organization's AI assistant, server side: the per-
// organization configuration, the provider clients (OpenAI-compatible and
// Anthropic) that stream completions, and the agent loop that runs the
// mailbox tools between them.
//
// The API key is a secret: it is stored sealed under the deployment's
// encryption key and leaves this package only inside the request to the
// provider. No API ever returns it.
package ai

import (
	"context"
	"errors"
	"fmt"

	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/internal/store"
)

// Providers this package knows how to speak.
const (
	ProviderOpenAI    = "openai"
	ProviderAnthropic = "anthropic"
)

// OrgConfig is one organization's assistant configuration. APIKey is plaintext
// and lives in memory only: it is sealed on the way into the database and
// unsealed on the way out of it, never by an API response.
type OrgConfig struct {
	WorkgroupID int64
	Provider    string
	BaseURL     string
	Model       string
	APIKey      string
	Enabled     bool
}

// ErrInvalid is a configuration the caller can fix: an unknown provider, a
// missing API key. The HTTP layer answers it with a 400.
var ErrInvalid = errors.New("ai: invalid configuration")

// configRow is the table shape, with the key still sealed.
type configRow struct {
	WorkgroupID int64  `db:"workgroup_id"`
	Provider    string `db:"provider"`
	BaseURL     string `db:"base_url"`
	Model       string `db:"model"`
	APIKey      []byte `db:"api_key"`
	Enabled     bool   `db:"enabled"`
}

func (row configRow) config(key []byte) (OrgConfig, error) {
	secret, err := open(key, row.APIKey)
	if err != nil {
		return OrgConfig{}, err
	}
	return OrgConfig{
		WorkgroupID: row.WorkgroupID,
		Provider:    row.Provider,
		BaseURL:     row.BaseURL,
		Model:       row.Model,
		APIKey:      secret,
		Enabled:     row.Enabled,
	}, nil
}

const configColumns = `workgroup_id, provider, base_url, model, api_key, enabled`

// Repo reads and writes the ai_configs table.
type Repo struct {
	db         *sqlx.DB
	key        []byte
	workgroups *store.Workgroups
}

// NewRepo builds the repository. The encryption key is the deployment's auth
// encryption key, the same one the TOTP secrets and the import passwords are
// sealed under.
func NewRepo(db *sqlx.DB, encryptionKey string) *Repo {
	return &Repo{db: db, key: deriveKey(encryptionKey), workgroups: store.NewWorkgroups()}
}

// Get returns the organization's configuration with its key unsealed, or
// ErrNotFound when the organization has none.
func (r *Repo) Get(ctx context.Context, workgroupID int64) (OrgConfig, error) {
	var row configRow
	err := r.db.GetContext(ctx, &row,
		`SELECT `+configColumns+` FROM ai_configs WHERE workgroup_id = $1`, workgroupID)
	if store.IsNotFound(err) {
		return OrgConfig{}, store.ErrNotFound
	}
	if err != nil {
		return OrgConfig{}, fmt.Errorf("ai: reading the configuration: %w", err)
	}
	return row.config(r.key)
}

// Put inserts or replaces the organization's configuration. An empty APIKey
// keeps the key already stored, so an admin can change the model without
// re-typing the secret; a configuration that has no key yet and is written
// without one is refused.
func (r *Repo) Put(ctx context.Context, cfg OrgConfig) error {
	if cfg.Provider != ProviderOpenAI && cfg.Provider != ProviderAnthropic {
		return fmt.Errorf("%w: unknown provider %q", ErrInvalid, cfg.Provider)
	}
	key := cfg.APIKey
	if key == "" {
		existing, err := r.storedKey(ctx, cfg.WorkgroupID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return fmt.Errorf("%w: an API key is required", ErrInvalid)
			}
			return err
		}
		key = existing
	}
	sealed, err := seal(r.key, key)
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `
		INSERT INTO ai_configs (workgroup_id, provider, base_url, model, api_key, enabled)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (workgroup_id) DO UPDATE SET
			provider = EXCLUDED.provider,
			base_url = EXCLUDED.base_url,
			model = EXCLUDED.model,
			api_key = EXCLUDED.api_key,
			enabled = EXCLUDED.enabled,
			updated_at = now()`,
		cfg.WorkgroupID, cfg.Provider, cfg.BaseURL, cfg.Model, sealed, cfg.Enabled)
	if err != nil {
		return fmt.Errorf("ai: saving the configuration: %w", err)
	}
	return nil
}

// Delete removes the organization's configuration. Removing a configuration
// that was never there is not an error: the end state is what the caller
// asked for.
func (r *Repo) Delete(ctx context.Context, workgroupID int64) error {
	if _, err := r.db.ExecContext(ctx,
		`DELETE FROM ai_configs WHERE workgroup_id = $1`, workgroupID); err != nil {
		return fmt.Errorf("ai: deleting the configuration: %w", err)
	}
	return nil
}

// ResolveForAddress finds the configuration that governs one account: the
// enabled configuration of the organization the account belongs to, resolved
// the way the rest of the server resolves membership — by the account's
// domain first, and by an explicit membership row for a contractor or a second
// address added by hand. An account in no organization, or in one whose
// configuration is disabled or absent, resolves to nothing: the assistant is
// simply not there for it.
func (r *Repo) ResolveForAddress(ctx context.Context, address string) (OrgConfig, error) {
	membership, err := r.workgroups.MembershipForAddress(ctx, r.db, address)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return OrgConfig{}, store.ErrNotFound
		}
		return OrgConfig{}, fmt.Errorf("ai: resolving the organization: %w", err)
	}
	cfg, err := r.Get(ctx, membership.Workgroup.ID)
	if err != nil {
		return OrgConfig{}, err
	}
	if !cfg.Enabled {
		return OrgConfig{}, store.ErrNotFound
	}
	return cfg, nil
}

// storedKey returns the configuration's key as stored, unsealed for the
// "keep the existing key" path of Put.
func (r *Repo) storedKey(ctx context.Context, workgroupID int64) (string, error) {
	var row configRow
	err := r.db.GetContext(ctx, &row,
		`SELECT `+configColumns+` FROM ai_configs WHERE workgroup_id = $1`, workgroupID)
	if store.IsNotFound(err) {
		return "", store.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("ai: reading the stored configuration: %w", err)
	}
	return open(r.key, row.APIKey)
}
