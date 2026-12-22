package ai_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/internal/ai"
	"github.com/linchange/linchange/internal/auth/policy"
	"github.com/linchange/linchange/internal/store"
	"github.com/linchange/linchange/internal/testdb"
)

const encryptionKey = "test-encryption-key"

func repo(t *testing.T) (*ai.Repo, *sqlx.DB) {
	t.Helper()
	db := testdb.Migrated(t)
	return ai.NewRepo(db, encryptionKey), db
}

func seedOrg(t *testing.T, db *sqlx.DB, name, domain string) int64 {
	t.Helper()
	ctx := context.Background()
	if err := store.NewDomains().Create(ctx, db, store.CreateDomainRequest{Name: domain}); err != nil {
		t.Fatalf("creating the domain: %v", err)
	}
	wg, err := store.NewWorkgroups().Create(ctx, db, store.CreateWorkgroupRequest{
		Name: name, Domain: domain, DisplayName: name,
	})
	if err != nil {
		t.Fatalf("creating the workgroup: %v", err)
	}
	return wg.ID
}

func seedMember(t *testing.T, db *sqlx.DB, workgroupID int64, address string) {
	t.Helper()
	if err := store.NewUsers().Create(context.Background(), db, store.CreateUserRequest{
		Address: address, Source: policy.SourceLocal,
	}); err != nil {
		t.Fatalf("creating %s: %v", address, err)
	}
	if _, err := db.ExecContext(context.Background(),
		`INSERT INTO workgroup_members (workgroup_id, address, role) VALUES ($1, $2, 'member')`,
		workgroupID, address); err != nil {
		t.Fatalf("adding the member: %v", err)
	}
}

// seedAccount creates an account and nothing else: its organization, if any,
// comes from its domain, the way the directory resolves membership.
func seedAccount(t *testing.T, db *sqlx.DB, address string) {
	t.Helper()
	if err := store.NewUsers().Create(context.Background(), db, store.CreateUserRequest{
		Address: address, Source: policy.SourceLocal,
	}); err != nil {
		t.Fatalf("creating %s: %v", address, err)
	}
}

// The configuration round-trips through the database with its key sealed: the
// bytes in the table are not the key, and reading it back gives the key.
func TestConfigRoundTripSealsTheKey(t *testing.T) {
	r, db := repo(t)
	ctx := context.Background()
	wgID := seedOrg(t, db, "Acme", "acme.test")

	cfg := ai.OrgConfig{
		WorkgroupID: wgID,
		Provider:    ai.ProviderOpenAI,
		BaseURL:     "https://proxy.acme.test/v1",
		Model:       "gpt-test",
		APIKey:      "sk-secret-123",
		Enabled:     true,
	}
	if err := r.Put(ctx, cfg); err != nil {
		t.Fatalf("Put: %v", err)
	}

	var sealed []byte
	if err := db.GetContext(ctx, &sealed,
		`SELECT api_key FROM ai_configs WHERE workgroup_id = $1`, wgID); err != nil {
		t.Fatalf("reading the stored key: %v", err)
	}
	if string(sealed) == cfg.APIKey {
		t.Error("the API key is stored in plaintext, want it sealed")
	}

	got, err := r.Get(ctx, wgID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Provider != ai.ProviderOpenAI || got.Model != "gpt-test" || got.BaseURL != cfg.BaseURL {
		t.Errorf("Get = %+v, want the configuration that was put", got)
	}
	if got.APIKey != cfg.APIKey {
		t.Errorf("APIKey = %q, want the key that was put", got.APIKey)
	}
}

// An admin who changes the model must not have to re-type the secret: an empty
// key in Put keeps the one already stored, and a configuration with no key yet
// and no key in the request is refused.
func TestConfigPutKeepsTheStoredKeyWhenEmpty(t *testing.T) {
	r, db := repo(t)
	ctx := context.Background()
	wgID := seedOrg(t, db, "Acme", "acme.test")

	err := r.Put(ctx, ai.OrgConfig{WorkgroupID: wgID, Provider: ai.ProviderOpenAI, Model: "m1"})
	if !errors.Is(err, ai.ErrInvalid) {
		t.Fatalf("Put without any key = %v, want ErrInvalid", err)
	}

	if err := r.Put(ctx, ai.OrgConfig{
		WorkgroupID: wgID, Provider: ai.ProviderAnthropic, Model: "m1", APIKey: "key-1",
	}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := r.Put(ctx, ai.OrgConfig{
		WorkgroupID: wgID, Provider: ai.ProviderAnthropic, Model: "m2",
	}); err != nil {
		t.Fatalf("Put with an empty key: %v", err)
	}
	got, err := r.Get(ctx, wgID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Model != "m2" || got.Provider != ai.ProviderAnthropic {
		t.Errorf("Get = %+v, want the updated model and provider", got)
	}
	if got.APIKey != "key-1" {
		t.Errorf("APIKey = %q, want the stored key kept", got.APIKey)
	}

	// A replace works too.
	if err := r.Put(ctx, ai.OrgConfig{
		WorkgroupID: wgID, Provider: ai.ProviderAnthropic, Model: "m3", APIKey: "key-2",
	}); err != nil {
		t.Fatalf("Put replacing the key: %v", err)
	}
	got, _ = r.Get(ctx, wgID)
	if got.APIKey != "key-2" {
		t.Errorf("APIKey = %q, want the replaced key", got.APIKey)
	}
}

func TestConfigRejectsAnUnknownProvider(t *testing.T) {
	r, db := repo(t)
	err := r.Put(context.Background(), ai.OrgConfig{
		WorkgroupID: seedOrg(t, db, "Acme", "acme.test"),
		Provider:    "gemini", Model: "m", APIKey: "k",
	})
	if !errors.Is(err, ai.ErrInvalid) {
		t.Fatalf("Put with an unknown provider = %v, want ErrInvalid", err)
	}
}

// The configuration governs the organization's members and nobody else.
// Membership is the directory's: an account in an organization's domain belongs
// to it, and so does an account somebody added by hand — a contractor whose
// address lives outside every domain. An account in no organization, or in one
// without a configuration, resolves to nothing.
func TestResolveForAddress(t *testing.T) {
	r, db := repo(t)
	ctx := context.Background()

	wg1 := seedOrg(t, db, "One", "one.test")
	wg2 := seedOrg(t, db, "Two", "two.test")
	if err := store.NewDomains().Create(ctx, db, store.CreateDomainRequest{Name: "outside.test"}); err != nil {
		t.Fatalf("creating the contractor's domain: %v", err)
	}

	seedAccount(t, db, "alice@one.test") // domain member of One
	seedAccount(t, db, "bob@two.test")   // domain member of Two
	seedAccount(t, db, "stranger@else.test")
	// Carol's address lives in no organization's domain: she belongs to Two
	// through an explicit membership row, the contractor's way in.
	seedMember(t, db, wg2, "carol@outside.test")

	// Nobody configured yet: every account resolves to nothing.
	for _, address := range []string{"alice@one.test", "bob@two.test", "carol@outside.test", "stranger@else.test"} {
		if _, err := r.ResolveForAddress(ctx, address); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("resolving %s with no configuration = %v, want ErrNotFound", address, err)
		}
	}

	if err := r.Put(ctx, ai.OrgConfig{
		WorkgroupID: wg2, Provider: ai.ProviderOpenAI, Model: "m", APIKey: "k", Enabled: true,
	}); err != nil {
		t.Fatalf("Put: %v", err)
	}

	// Two's members are governed by its configuration — by domain and by
	// explicit row alike.
	for _, address := range []string{"bob@two.test", "carol@outside.test"} {
		cfg, err := r.ResolveForAddress(ctx, address)
		if err != nil {
			t.Fatalf("resolving %s: %v", address, err)
		}
		if cfg.WorkgroupID != wg2 {
			t.Errorf("%s is governed by workgroup %d, want %d", address, cfg.WorkgroupID, wg2)
		}
	}
	// One's members and the stranger are not.
	if _, err := r.ResolveForAddress(ctx, "alice@one.test"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("resolving alice = %v, want ErrNotFound: One configured nothing", err)
	}
	if _, err := r.ResolveForAddress(ctx, "stranger@else.test"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("resolving the stranger = %v, want ErrNotFound", err)
	}

	// A disabled configuration governs nobody until it is enabled again.
	if err := r.Put(ctx, ai.OrgConfig{
		WorkgroupID: wg2, Provider: ai.ProviderOpenAI, Model: "m", APIKey: "k", Enabled: false,
	}); err != nil {
		t.Fatalf("disabling: %v", err)
	}
	if _, err := r.ResolveForAddress(ctx, "bob@two.test"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("resolving with a disabled configuration = %v, want ErrNotFound", err)
	}
	_ = wg1
}

// Delete is idempotent: the end state is what the caller asked for.
func TestConfigDelete(t *testing.T) {
	r, db := repo(t)
	ctx := context.Background()
	wgID := seedOrg(t, db, "Acme", "acme.test")

	if err := r.Delete(ctx, wgID); err != nil {
		t.Fatalf("deleting a configuration that was never there: %v", err)
	}
	if err := r.Put(ctx, ai.OrgConfig{
		WorkgroupID: wgID, Provider: ai.ProviderOpenAI, Model: "m", APIKey: "k",
	}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := r.Delete(ctx, wgID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := r.Get(ctx, wgID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Get after Delete = %v, want ErrNotFound", err)
	}
}
