package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/linchange/linchange/internal/store"
)

// The directory endpoints answer three different questions, and the answers
// must stay separate: a known organization has a directory of its own, no
// organization falls back to the caller's domain, and the two must not be
// confused with each other.
func TestOrganizationDirectoryPerCustomer(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	ctx := context.Background()

	domains := store.NewDomains()
	groups := store.NewWorkgroups()
	for _, name := range []string{"acme.test", "acme2.test", "beta.test", "loner.test"} {
		if err := domains.Create(ctx, db, store.CreateDomainRequest{Name: name}); err != nil {
			t.Fatalf("creating domain %s: %v", name, err)
		}
	}
	a, err := groups.Create(ctx, db, store.CreateWorkgroupRequest{
		Name: "acme", Domain: "acme.test", DisplayName: "Acme",
	})
	if err != nil {
		t.Fatalf("creating customer A: %v", err)
	}
	if _, err := groups.Create(ctx, db, store.CreateWorkgroupRequest{
		Name: "beta", Domain: "beta.test", DisplayName: "Beta",
	}); err != nil {
		t.Fatalf("creating customer B: %v", err)
	}
	if err := domains.Update(ctx, db, "acme2.test", store.UpdateDomainRequest{
		Status: store.DomainStatusActive, WorkgroupID: &a.ID,
	}); err != nil {
		t.Fatalf("attaching the second domain: %v", err)
	}
	if _, err := store.NewGroups().Create(ctx, db, a.ID, "Team", "The acme team"); err != nil {
		t.Fatalf("creating the group: %v", err)
	}

	mailUser(t, srv, db, "alice@acme.test")
	mailUser(t, srv, db, "bob@acme2.test")
	mailUser(t, srv, db, "carol@beta.test")
	mailUser(t, srv, db, "dave@loner.test")

	// Alice is in customer A. Her directory covers both of A's domains and
	// nothing of B's, and the organization itself is named.
	alice := adminToken(t, srv, "alice@acme.test")
	code, body := do(t, srv, http.MethodGet, "/api/v1/organization", nil, alice)
	if code != http.StatusOK {
		t.Fatalf("organization = %d %v", code, body)
	}
	org, _ := body["organization"].(map[string]any)
	if org == nil || str(org, "name") != "acme" {
		t.Fatalf("organization = %v, want acme", body["organization"])
	}

	code, body = do(t, srv, http.MethodGet, "/api/v1/organization/people", nil, alice)
	if code != http.StatusOK {
		t.Fatalf("people = %d %v", code, body)
	}
	people, _ := body["people"].([]any)
	if len(people) != 2 {
		t.Fatalf("alice's directory = %v, want alice and bob from both acme domains", body["people"])
	}

	code, body = do(t, srv, http.MethodGet, "/api/v1/organization/groups", nil, alice)
	if code != http.StatusOK {
		t.Fatalf("groups = %d %v", code, body)
	}
	// Every organization carries its Everyone group by trigger, so alice's list
	// is that one plus the named team.
	groupList, _ := body["groups"].([]any)
	if len(groupList) != 2 {
		t.Fatalf("alice's groups = %v, want Everyone and the acme team", body["groups"])
	}

	// Carol is customer B: her own domain only, and no group of A's.
	carol := adminToken(t, srv, "carol@beta.test")
	code, body = do(t, srv, http.MethodGet, "/api/v1/organization/people", nil, carol)
	if code != http.StatusOK {
		t.Fatalf("carol people = %d %v", code, body)
	}
	if people, _ := body["people"].([]any); len(people) != 1 {
		t.Errorf("carol's directory = %v, want carol alone", body["people"])
	}
	code, body = do(t, srv, http.MethodGet, "/api/v1/organization/groups", nil, carol)
	if code != http.StatusOK {
		t.Fatalf("carol groups = %d %v", code, body)
	}
	// Carol's organization has its own Everyone group and none of A's.
	carolGroups, _ := body["groups"].([]any)
	if len(carolGroups) != 1 {
		t.Errorf("carol's groups = %v, want only her own organization's Everyone", body["groups"])
	} else if row, ok := carolGroups[0].(map[string]any); !ok || str(row, "name") != "Everyone" {
		t.Errorf("carol's groups = %v, want only her own organization's Everyone", body["groups"])
	}

	// Dave's domain belongs to no organization: the organization is null, the
	// directory is his own domain, and the group list is empty. That is the
	// documented no-organization case, not a failed lookup.
	dave := adminToken(t, srv, "dave@loner.test")
	code, body = do(t, srv, http.MethodGet, "/api/v1/organization", nil, dave)
	if code != http.StatusOK {
		t.Fatalf("dave organization = %d %v", code, body)
	}
	if body["organization"] != nil {
		t.Errorf("dave organization = %v, want null", body["organization"])
	}
	code, body = do(t, srv, http.MethodGet, "/api/v1/organization/people", nil, dave)
	if code != http.StatusOK {
		t.Fatalf("dave people = %d %v", code, body)
	}
	if people, _ := body["people"].([]any); len(people) != 1 {
		t.Errorf("dave's directory = %v, want dave alone from his domain", body["people"])
	}
	code, body = do(t, srv, http.MethodGet, "/api/v1/organization/groups", nil, dave)
	if code != http.StatusOK {
		t.Fatalf("dave groups = %d %v", code, body)
	}
	if groupList, _ := body["groups"].([]any); len(groupList) != 0 {
		t.Errorf("dave's groups = %v, want none", body["groups"])
	}
}
