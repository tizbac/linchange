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
// key in Put keeps the one already stored. An OpenAI-compatible endpoint may
// need no key at all and is stored keyless; the Anthropic API always needs
// one, and a configuration with none is refused.
func TestConfigPutKeepsTheStoredKeyWhenEmpty(t *testing.T) {
	r, db := repo(t)
	ctx := context.Background()
	wgID := seedOrg(t, db, "Acme", "acme.test")

	// A keyless OpenAI-compatible endpoint is a configuration, not a refusal.
	if err := r.Put(ctx, ai.OrgConfig{WorkgroupID: wgID, Provider: ai.ProviderOpenAI, Model: "m0"}); err != nil {
		t.Fatalf("Put keyless openai = %v, want it stored", err)
	}
	got, err := r.Get(ctx, wgID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.APIKey != "" {
		t.Errorf("keyless configuration carries key %q, want none", got.APIKey)
	}

	// The Anthropic API always needs a key: a configuration with none is
	// refused, whatever the provider it replaces.
	err = r.Put(ctx, ai.OrgConfig{WorkgroupID: wgID, Provider: ai.ProviderAnthropic, Model: "m1"})
	if !errors.Is(err, ai.ErrInvalid) {
		t.Fatalf("Put anthropic without any key = %v, want ErrInvalid", err)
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
	got, err = r.Get(ctx, wgID)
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

func TestConfigRejectsBlockedProviderAddress(t *testing.T) {
	r, db := repo(t)
	wgID := seedOrg(t, db, "Acme", "acme.test")
	for _, base := range []string{
		"http://127.0.0.1:9000/v1",
		"http://169.254.169.254/latest",
		"http://[::1]:9000/v1",
		"ftp://api.openai.com/v1",
	} {
		err := r.Put(context.Background(), ai.OrgConfig{
			WorkgroupID: wgID, Provider: ai.ProviderOpenAI, BaseURL: base, Model: "m",
		})
		if !errors.Is(err, ai.ErrInvalid) {
			t.Errorf("Put with baseURL %q = %v, want ErrInvalid", base, err)
		}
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

// The server-wide endpoint from the configuration file is the layer below the
// organizations: it answers for accounts whose organization configured nothing,
// and for accounts in no organization at all — and yields to an organization's
// own configuration whenever there is one.
func TestServerWideFallback(t *testing.T) {
	r, db := repo(t)
	ctx := context.Background()

	wg := seedOrg(t, db, "Configured", "cfg.test")
	seedAccount(t, db, "member@cfg.test") // in the organization
	seedAccount(t, db, "configured@cfg.test")
	seedAccount(t, db, "lonely@else.test") // in no organization

	// Without a server-wide endpoint, nothing resolves — the old behaviour.
	if _, err := r.ResolveForAddress(ctx, "lonely@else.test"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("resolving with no server-wide endpoint = %v, want ErrNotFound", err)
	}

	r.SetServerWide(ai.OrgConfig{
		Provider: ai.ProviderOpenAI,
		BaseURL:  "https://server-wide.test/v1",
		Model:    "server-model",
		APIKey:   "server-key",
	})

	// The lonely account is answered by the deployment's endpoint, and it says
	// so: the status endpoint reports which layer answered.
	cfg, err := r.ResolveForAddress(ctx, "lonely@else.test")
	if err != nil {
		t.Fatalf("resolving the lonely account: %v", err)
	}
	if cfg.Source != ai.SourceServer || cfg.Model != "server-model" {
		t.Errorf("server-wide resolution = %+v", cfg)
	}
	if cfg.WorkgroupID != 0 {
		t.Errorf("server-wide resolution carries workgroup %d, want none", cfg.WorkgroupID)
	}

	// The organization's own configuration still wins over the deployment's.
	if err := r.Put(ctx, ai.OrgConfig{
		WorkgroupID: wg, Provider: ai.ProviderAnthropic, Model: "org-model", APIKey: "org-key", Enabled: true,
	}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	cfg, err = r.ResolveForAddress(ctx, "configured@cfg.test")
	if err != nil {
		t.Fatalf("resolving the member: %v", err)
	}
	if cfg.Source != ai.SourceOrganization || cfg.Model != "org-model" {
		t.Errorf("organization resolution = %+v, want the organization's", cfg)
	}

	// A disabled organization configuration falls through to the deployment's.
	if err := r.Put(ctx, ai.OrgConfig{
		WorkgroupID: wg, Provider: ai.ProviderAnthropic, Model: "org-model", APIKey: "org-key", Enabled: false,
	}); err != nil {
		t.Fatalf("disabling: %v", err)
	}
	cfg, err = r.ResolveForAddress(ctx, "configured@cfg.test")
	if err != nil || cfg.Source != ai.SourceServer {
		t.Errorf("disabled organization = %+v %v, want the server-wide endpoint", cfg, err)
	}
}

// The organization's embedding model rides along with its configuration: the
// queue asks which model its members' items carry, and the answer is the
// organization's when it set one.
func TestEmbeddingModelRoundTrip(t *testing.T) {
	r, db := repo(t)
	ctx := context.Background()

	wg := seedOrg(t, db, "Embedders", "embed.test")
	seedAccount(t, db, "embed@embed.test")

	if err := r.Put(ctx, ai.OrgConfig{
		WorkgroupID: wg, Provider: ai.ProviderOpenAI, Model: "m", APIKey: "k",
		EmbeddingModel: "our-embedding-model", Enabled: true,
	}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	cfg, err := r.Get(ctx, wg)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if cfg.EmbeddingModel != "our-embedding-model" {
		t.Errorf("embedding model = %q, want the one stored", cfg.EmbeddingModel)
	}
	resolved, err := r.ResolveForAddress(ctx, "embed@embed.test")
	if err != nil {
		t.Fatalf("ResolveForAddress: %v", err)
	}
	if resolved.EmbeddingModel != "our-embedding-model" {
		t.Errorf("resolved embedding model = %q", resolved.EmbeddingModel)
	}
}
