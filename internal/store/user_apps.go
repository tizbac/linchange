package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// UserApp scopes: a global app is every deployment's, an org app belongs to one
// organization's domain.
const (
	UserAppScopeGlobal = "global"
	UserAppScopeOrg    = "org"
)

// UserApp is one entry a administrator added to the Apps screen: a name, a URL
// and an icon, shown as a card beside the built-in tools.
type UserApp struct {
	ID        int64     `db:"id" json:"id"`
	Scope     string    `db:"scope" json:"scope"`
	Domain    string    `db:"domain" json:"domain"`
	Name      string    `db:"name" json:"name"`
	URL       string    `db:"url" json:"url"`
	Icon      string    `db:"icon" json:"icon"`
	CreatedBy string    `db:"created_by" json:"created_by"`
	Position  int       `db:"position" json:"position"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
}

// ErrNoUserApp means no such app.
var ErrNoUserApp = errors.New("store: no such user app")

// UserApps is the store behind the Apps screen's administrator-added entries.
type UserApps struct{}

// NewUserApps opens the store.
func NewUserApps() *UserApps { return &UserApps{} }

const userAppColumns = `id, scope, domain, name, url, icon, created_by, position, created_at`

// ListFor returns the apps a member of domain sees: every global app and the
// organization's own.
func (u *UserApps) ListFor(ctx context.Context, db Querier, domain string) ([]UserApp, error) {
	rows, err := db.QueryxContext(ctx, `
		SELECT `+userAppColumns+` FROM user_apps
		WHERE scope = $1 OR (scope = $2 AND domain = $3)
		ORDER BY position, id`, UserAppScopeGlobal, UserAppScopeOrg, domain)
	if err != nil {
		return nil, fmt.Errorf("store: listing user apps: %w", err)
	}
	defer rows.Close()
	var out []UserApp
	for rows.Next() {
		var app UserApp
		if err := rows.StructScan(&app); err != nil {
			return nil, fmt.Errorf("store: scanning a user app: %w", err)
		}
		out = append(out, app)
	}
	return out, rows.Err()
}

// ListGlobal returns every global app, for the administration surface.
func (u *UserApps) ListGlobal(ctx context.Context, db Querier) ([]UserApp, error) {
	rows, err := db.QueryxContext(ctx, `
		SELECT `+userAppColumns+` FROM user_apps WHERE scope = $1 ORDER BY position, id`,
		UserAppScopeGlobal)
	if err != nil {
		return nil, fmt.Errorf("store: listing global user apps: %w", err)
	}
	defer rows.Close()
	var out []UserApp
	for rows.Next() {
		var app UserApp
		if err := rows.StructScan(&app); err != nil {
			return nil, fmt.Errorf("store: scanning a user app: %w", err)
		}
		out = append(out, app)
	}
	return out, rows.Err()
}

// Create adds one app. An org app names its domain; a global app does not.
func (u *UserApps) Create(ctx context.Context, db Querier, app UserApp) (UserApp, error) {
	if app.Scope != UserAppScopeGlobal && app.Scope != UserAppScopeOrg {
		return UserApp{}, fmt.Errorf("store: unknown user app scope %q", app.Scope)
	}
	if app.Scope == UserAppScopeOrg && app.Domain == "" {
		return UserApp{}, errors.New("store: an organization app needs a domain")
	}
	err := db.QueryRowxContext(ctx, `
		INSERT INTO user_apps (scope, domain, name, url, icon, created_by, position)
		VALUES ($1, $2, $3, $4, $5, $6,
			COALESCE((SELECT MAX(position) + 1 FROM user_apps
				WHERE scope = $7 AND (domain = $8 OR $7 = $9)), 0))
		RETURNING `+userAppColumns,
		app.Scope, app.Domain, app.Name, app.URL, app.Icon, app.CreatedBy,
		app.Scope, app.Domain, UserAppScopeGlobal).StructScan(&app)
	if err != nil {
		return UserApp{}, fmt.Errorf("store: creating the user app: %w", err)
	}
	return app, nil
}

// Delete removes one app.
func (u *UserApps) Delete(ctx context.Context, db Querier, id int64) error {
	res, err := db.ExecContext(ctx, `DELETE FROM user_apps WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("store: deleting the user app: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoUserApp
	}
	return nil
}

// Get loads one app.
func (u *UserApps) Get(ctx context.Context, db Querier, id int64) (UserApp, error) {
	var app UserApp
	err := db.QueryRowxContext(ctx, `
		SELECT `+userAppColumns+` FROM user_apps WHERE id = $1`, id).StructScan(&app)
	if errors.Is(err, sql.ErrNoRows) {
		return UserApp{}, ErrNoUserApp
	}
	if err != nil {
		return UserApp{}, fmt.Errorf("store: loading the user app: %w", err)
	}
	return app, nil
}