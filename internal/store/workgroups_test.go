package store_test

import (
	"context"
	"testing"

	"github.com/linchange/linchange/internal/auth/policy"
	"github.com/linchange/linchange/internal/store"
)

// An organization is defined by the domains it owns rather than by a list of
// members, so these are the lookups everything else is built on: which group a
// domain belongs to, which domains a group owns, and who is in one of them.
func TestOrganizationResolvesFromItsDomains(t *testing.T) {
	db := testMigratedDB(t)
	ctx := context.Background()
	domains := store.NewDomains()
	groups := store.NewWorkgroups()

	for _, name := range []string{"example.com", "example.org", "other.test"} {
		if err := domains.Create(ctx, db, store.CreateDomainRequest{Name: name}); err != nil {
			t.Fatalf("creating domain %s: %v", name, err)
		}
	}

	wg, err := groups.Create(ctx, db, store.CreateWorkgroupRequest{
		Name:        "engineering",
		Domain:      "example.com",
		DisplayName: "Engineering",
	})
	if err != nil {
		t.Fatalf("creating workgroup: %v", err)
	}

	// The home domain resolves even though nothing has attached it to a row yet:
	// a group created before domains.workgroup_id existed still owns its domain.
	got, err := groups.ForDomain(ctx, db, "example.com")
	if err != nil {
		t.Fatalf("for domain home: %v", err)
	}
	if got.ID != wg.ID {
		t.Errorf("for domain home = %d, want %d", got.ID, wg.ID)
	}

	// The second domain is attached through domains.workgroup_id.
	if err := domains.Update(ctx, db, "example.org", store.UpdateDomainRequest{
		Status:      store.DomainStatusActive,
		WorkgroupID: &wg.ID,
	}); err != nil {
		t.Fatalf("attaching domain: %v", err)
	}
	got, err = groups.ForDomain(ctx, db, "example.org")
	if err != nil {
		t.Fatalf("for domain attached: %v", err)
	}
	if got.ID != wg.ID {
		t.Errorf("for domain attached = %d, want %d", got.ID, wg.ID)
	}

	// A domain nobody owns belongs to no organization, which is a missing thing
	// rather than a failed lookup.
	if _, err := groups.ForDomain(ctx, db, "other.test"); !store.IsNotFound(err) {
		t.Errorf("for domain unattached = %v, want not found", err)
	}

	// Addresses resolve by their domain part, at any case, with no trailing
	// surprise from whoever typed it.
	got, err = groups.ForAddress(ctx, db, "Someone@EXAMPLE.org")
	if err != nil {
		t.Fatalf("for address: %v", err)
	}
	if got.ID != wg.ID {
		t.Errorf("for address = %d, want %d", got.ID, wg.ID)
	}
	if _, err := groups.ForAddress(ctx, db, "someone-without-a-domain"); !store.IsNotFound(err) {
		t.Errorf("for address without a domain = %v, want not found", err)
	}

	// The home domain comes first, then the rest in name order, because that is
	// the order the address book shows them in.
	owned, err := groups.Domains(ctx, db, wg.ID)
	if err != nil {
		t.Fatalf("domains: %v", err)
	}
	if len(owned) != 2 || owned[0] != "example.com" || owned[1] != "example.org" {
		t.Errorf("domains = %v, want [example.com example.org]", owned)
	}
}

// Membership in an organization is not a list of members: everyone with an
// address in one of its domains is a contact, and a disabled mailbox is not one.
func TestOrganizationPeopleAreEveryoneInTheDomains(t *testing.T) {
	db := testMigratedDB(t)
	ctx := context.Background()
	users := store.NewUsers()
	domains := store.NewDomains()
	groups := store.NewWorkgroups()

	wg, err := groups.Create(ctx, db, store.CreateWorkgroupRequest{
		Name:   "engineering",
		Domain: "example.com",
	})
	if err != nil {
		t.Fatalf("creating workgroup: %v", err)
	}

	// The second domain belongs to the same organization, so people on it count
	// as contacts too.
	for _, name := range []string{"example.com", "example.org", "other.test"} {
		if err := domains.Create(ctx, db, store.CreateDomainRequest{Name: name}); err != nil {
			t.Fatalf("creating domain %s: %v", name, err)
		}
	}
	if err := domains.Update(ctx, db, "example.org", store.UpdateDomainRequest{
		Status:      store.DomainStatusActive,
		WorkgroupID: &wg.ID,
	}); err != nil {
		t.Fatalf("attaching domain: %v", err)
	}

	people := []store.CreateUserRequest{
		{Address: "alice@example.com", Source: policy.SourceLocal, DisplayName: "Alice"},
		{Address: "bob@example.org", Source: policy.SourceLocal, DisplayName: "Bob"},
		{Address: "carol@other.test", Source: policy.SourceLocal, DisplayName: "Carol"},
		{Address: "dave@example.com", Source: policy.SourceLocal, DisplayName: "Dave"},
		// Erin is outside every domain but belongs through a member row.
		{Address: "erin@contractor.test", Source: policy.SourceLocal, DisplayName: "Erin"},
	}
	for _, p := range people {
		if err := users.Create(ctx, db, p); err != nil {
			t.Fatalf("creating %s: %v", p.Address, err)
		}
	}
	if err := groups.AddMember(ctx, db, wg.ID, "erin@contractor.test", store.WorkgroupRoleMember); err != nil {
		t.Fatalf("adding erin: %v", err)
	}
	if err := users.SetEnabled(ctx, db, "dave@example.com", false); err != nil {
		t.Fatalf("disabling dave: %v", err)
	}

	got, err := groups.People(ctx, db, wg.ID)
	if err != nil {
		t.Fatalf("people: %v", err)
	}
	want := []string{"alice@example.com", "bob@example.org", "erin@contractor.test"}
	if len(got) != len(want) {
		t.Fatalf("people = %v, want %v", got, want)
	}
	for i, address := range want {
		if got[i].Address != address {
			t.Errorf("people[%d] = %q, want %q", i, got[i].Address, address)
		}
	}

	// The member row is also enough to resolve the organization for an address
	// outside its domains.
	if wg, err := groups.ForAddress(ctx, db, "erin@contractor.test"); err != nil || wg.ID == 0 {
		t.Errorf("ForAddress for an explicit member = %+v, %v", wg, err)
	}
}

// The two-customer directory: customer A has a home domain, a second domain and
// a contractor; customer B has a separate domain. Both of A's domains resolve to
// A, B resolves separately, and the contractor follows the explicit membership
// rule — which is what distinguishes directory scope from mailbox access.
func TestDirectoryMembershipSeparatesCustomersAndContractors(t *testing.T) {
	db := testMigratedDB(t)
	ctx := context.Background()
	domains := store.NewDomains()
	groups := store.NewWorkgroups()

	for _, name := range []string{"acme.test", "acme2.test", "beta.test", "contractor.test"} {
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
	b, err := groups.Create(ctx, db, store.CreateWorkgroupRequest{
		Name: "beta", Domain: "beta.test", DisplayName: "Beta",
	})
	if err != nil {
		t.Fatalf("creating customer B: %v", err)
	}
	// A's second domain is attached to A, not to B and not loose.
	if err := domains.Update(ctx, db, "acme2.test", store.UpdateDomainRequest{
		Status:      store.DomainStatusActive,
		WorkgroupID: &a.ID,
	}); err != nil {
		t.Fatalf("attaching the second domain: %v", err)
	}
	// The contractor belongs to A's directory by an explicit row; contractor.test
	// belongs to no organization. Membership rows reference the users table, so
	// the addresses exist as accounts first.
	users := store.NewUsers()
	for _, address := range []string{"contractor@contractor.test", "ops@acme.test"} {
		if err := users.Create(ctx, db, store.CreateUserRequest{
			Address: address, Source: policy.SourceLocal,
		}); err != nil {
			t.Fatalf("creating %s: %v", address, err)
		}
	}
	if err := groups.AddMember(ctx, db, a.ID, "contractor@contractor.test", store.WorkgroupRoleMember); err != nil {
		t.Fatalf("adding the contractor: %v", err)
	}

	tests := []struct {
		address    string
		wantOrg    int64
		wantDomain string
		byDomain   bool
	}{
		{"home@acme.test", a.ID, "acme.test", true},
		{"second@acme2.test", a.ID, "acme2.test", true},
		{"user@beta.test", b.ID, "beta.test", true},
		{"contractor@contractor.test", a.ID, "contractor.test", false},
	}
	for _, tc := range tests {
		m, err := groups.MembershipForAddress(ctx, db, tc.address)
		if err != nil {
			t.Fatalf("MembershipForAddress(%s) = %v", tc.address, err)
		}
		if m.Workgroup.ID != tc.wantOrg {
			t.Errorf("%s resolved to organization %d, want %d", tc.address, m.Workgroup.ID, tc.wantOrg)
		}
		if m.Domain != tc.wantDomain {
			t.Errorf("%s domain = %q, want %q", tc.address, m.Domain, tc.wantDomain)
		}
		if m.ByDomain != tc.byDomain {
			t.Errorf("%s ByDomain = %v, want %v: the directory must record whether membership came from a domain or an invitation",
				tc.address, m.ByDomain, tc.byDomain)
		}
		// ForAddress still answers the same organization; the new method only
		// adds how it was reached.
		if wg, err := groups.ForAddress(ctx, db, tc.address); err != nil || wg.ID != tc.wantOrg {
			t.Errorf("ForAddress(%s) = %+v, %v", tc.address, wg, err)
		}
	}

	// An address in no domain and with no membership row belongs to nobody.
	if _, err := groups.MembershipForAddress(ctx, db, "stranger@nowhere.test"); !store.IsNotFound(err) {
		t.Errorf("MembershipForAddress for an unaffiliated address = %v, want not found", err)
	}

	// The administered domains are the tenant scope: an admin member of A covers
	// both of A's domains and nothing of B's; a plain member of A administers
	// nothing.
	if err := groups.AddMember(ctx, db, a.ID, "ops@acme.test", store.WorkgroupRoleAdmin); err != nil {
		t.Fatalf("adding the A admin: %v", err)
	}
	owned, err := groups.AdministeredDomains(ctx, db, "ops@acme.test")
	if err != nil {
		t.Fatalf("AdministeredDomains: %v", err)
	}
	// Both of A's domains, in whatever order the database sorts them: the scope
	// is a set, and the order it comes back in is not part of the contract.
	if len(owned) != 2 {
		t.Fatalf("AdministeredDomains(ops@acme.test) = %v, want the two acme domains", owned)
	}
	seen := map[string]bool{owned[0]: true, owned[1]: true}
	if !seen["acme.test"] || !seen["acme2.test"] {
		t.Errorf("AdministeredDomains(ops@acme.test) = %v, want [acme.test acme2.test]", owned)
	}
	owned, err = groups.AdministeredDomains(ctx, db, "contractor@contractor.test")
	if err != nil {
		t.Fatalf("AdministeredDomains for a plain member: %v", err)
	}
	if len(owned) != 0 {
		t.Errorf("a plain member administers %v, want nothing", owned)
	}
}
