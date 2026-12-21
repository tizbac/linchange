package admin_test

import (
	"context"
	"errors"
	"testing"

	"github.com/linchange/linchange/internal/admin"
	"github.com/linchange/linchange/internal/auth/policy"
	"github.com/linchange/linchange/internal/store"
)

// TestOrganizationAdminScopeIsItsOrganization makes the tenant boundary a
// fact: a workgroup administrator may create and change accounts, aliases and
// shared mailboxes in the organization's domains, and nothing in another
// organization's domains. The global administrator keeps the whole
// installation.
func TestOrganizationAdminScopeIsItsOrganization(t *testing.T) {
	svc, _ := newService(t)
	ctx := context.Background()
	root := seedDomainAndAdmin(t, svc)

	if _, err := svc.CreateDomain(ctx, root, store.CreateDomainRequest{Name: "acme.test", IsLocal: true}); err != nil {
		t.Fatalf("creating acme.test: %v", err)
	}
	if _, err := svc.CreateDomain(ctx, root, store.CreateDomainRequest{Name: "other.test", IsLocal: true}); err != nil {
		t.Fatalf("creating other.test: %v", err)
	}
	// An organization administrator is an explicit membership row, so their own
	// address is outside the organization's domains (an outside address stays
	// removable; everybody inside is a member implicitly).
	if _, err := svc.CreateDomain(ctx, root, store.CreateDomainRequest{Name: "external.test", IsLocal: true}); err != nil {
		t.Fatalf("creating external.test: %v", err)
	}
	org, err := svc.CreateWorkgroup(ctx, root, admin.CreateWorkgroupRequest{Name: "acme", Domain: "acme.test"})
	if err != nil {
		t.Fatalf("creating the organization: %v", err)
	}
	if _, err := svc.CreateUser(ctx, root, admin.CreateUserRequest{
		Address: "orgadmin@external.test", Source: policy.SourceLocal, Password: testPassword,
	}); err != nil {
		t.Fatalf("creating the organization administrator: %v", err)
	}
	if _, err := svc.CreateUser(ctx, root, admin.CreateUserRequest{
		Address: "other@other.test", Source: policy.SourceLocal, Password: testPassword,
	}); err != nil {
		t.Fatalf("creating the other customer's user: %v", err)
	}
	if err := svc.AddWorkgroupMember(ctx, root, org.ID, "orgadmin@external.test", store.WorkgroupRoleAdmin); err != nil {
		t.Fatalf("making them an organization administrator: %v", err)
	}
	orgAdmin := personPrincipal("orgadmin@external.test")

	// Listing users is scoped: the other customer's account is not in it.
	users, err := svc.ListUsers(ctx, orgAdmin)
	if err != nil {
		t.Fatalf("ListUsers as an organization administrator: %v", err)
	}
	for _, u := range users {
		if u.Address == "other@other.test" || u.Address == "root@example.com" {
			t.Errorf("%s appears in the organization administrator's list", u.Address)
		}
	}

	// Creating and changing a user in the organization is allowed.
	if _, err := svc.CreateUser(ctx, orgAdmin, admin.CreateUserRequest{
		Address: "alice@acme.test", Source: policy.SourceLocal, Password: testPassword,
	}); err != nil {
		t.Fatalf("creating a user in the organization: %v", err)
	}
	if _, err := svc.GetUser(ctx, orgAdmin, "alice@acme.test"); err != nil {
		t.Fatalf("reading a user in the organization: %v", err)
	}
	if err := svc.DeleteUser(ctx, orgAdmin, "alice@acme.test"); err != nil {
		t.Fatalf("deleting a user in the organization: %v", err)
	}

	// The same operations against another organization are refused.
	if _, err := svc.CreateUser(ctx, orgAdmin, admin.CreateUserRequest{
		Address: "alice@other.test", Source: policy.SourceLocal, Password: testPassword,
	}); !errors.Is(err, admin.ErrDenied) {
		t.Errorf("creating a user outside the organization = %v, want ErrDenied", err)
	}
	if _, err := svc.GetUser(ctx, orgAdmin, "other@other.test"); !errors.Is(err, admin.ErrDenied) {
		t.Errorf("reading a user outside the organization = %v, want ErrDenied", err)
	}
	if err := svc.DeleteUser(ctx, orgAdmin, "other@other.test"); !errors.Is(err, admin.ErrDenied) {
		t.Errorf("deleting a user outside the organization = %v, want ErrDenied", err)
	}

	// Administration grants stay with the global administrator.
	if _, err := svc.CreateUser(ctx, orgAdmin, admin.CreateUserRequest{
		Address: "admin2@acme.test", Source: policy.SourceLocal, Password: testPassword,
		IsDomainAdmin: true,
	}); !errors.Is(err, admin.ErrDenied) {
		t.Errorf("granting global administration = %v, want ErrDenied", err)
	}

	// Aliases are scoped the same way, including their targets.
	if err := svc.CreateAlias(ctx, root, store.CreateAliasRequest{
		Address: "team@acme.test",
		Targets: []store.AliasTargetRequest{{TargetKind: store.AliasTargetUser, TargetAddress: ptrAddr("alice@acme.test")}},
	}); err != nil {
		t.Fatalf("creating an alias in the organization: %v", err)
	}
	if err := svc.CreateAlias(ctx, root, store.CreateAliasRequest{
		Address: "team@other.test",
		Targets: []store.AliasTargetRequest{{TargetKind: store.AliasTargetUser, TargetAddress: ptrAddr("other@other.test")}},
	}); err != nil {
		t.Fatalf("creating an alias in the other organization: %v", err)
	}
	aliases, err := svc.ListAliases(ctx, orgAdmin)
	if err != nil {
		t.Fatalf("ListAliases as an organization administrator: %v", err)
	}
	if len(aliases) != 1 || aliases[0].Address != "team@acme.test" {
		t.Errorf("aliases = %+v, want only team@acme.test", aliases)
	}
	if err := svc.CreateAlias(ctx, orgAdmin, store.CreateAliasRequest{
		Address: "other-alias@other.test",
		Targets: []store.AliasTargetRequest{{TargetKind: store.AliasTargetUser, TargetAddress: ptrAddr("other@other.test")}},
	}); !errors.Is(err, admin.ErrDenied) {
		t.Errorf("creating an alias outside the organization = %v, want ErrDenied", err)
	}
	if err := svc.CreateAlias(ctx, orgAdmin, store.CreateAliasRequest{
		Address: "cross@acme.test",
		Targets: []store.AliasTargetRequest{{TargetKind: store.AliasTargetUser, TargetAddress: ptrAddr("other@other.test")}},
	}); !errors.Is(err, admin.ErrDenied) {
		t.Errorf("an alias targeting another organization's user = %v, want ErrDenied", err)
	}

	// Installation-wide surfaces stay with the global administrator.
	if _, err := svc.ListDomains(ctx, orgAdmin); !errors.Is(err, admin.ErrDenied) {
		t.Errorf("ListDomains as an organization administrator = %v, want ErrDenied", err)
	}
	if _, err := svc.ListWorkgroups(ctx, orgAdmin); !errors.Is(err, admin.ErrDenied) {
		t.Errorf("ListWorkgroups as an organization administrator = %v, want ErrDenied", err)
	}
}

func ptrAddr(s string) *string { return &s }

// A person inside the organization's own domain is already an implicit member,
// so a plain member row is refused; the admin role is the row that has to exist.
func TestInDomainPersonCanBecomeOrganizationAdministrator(t *testing.T) {
	svc, _ := newService(t)
	ctx := context.Background()
	root := seedDomainAndAdmin(t, svc)

	if _, err := svc.CreateDomain(ctx, root, store.CreateDomainRequest{Name: "acme.test", IsLocal: true}); err != nil {
		t.Fatalf("creating the domain: %v", err)
	}
	org, err := svc.CreateWorkgroup(ctx, root, admin.CreateWorkgroupRequest{Name: "acme", Domain: "acme.test"})
	if err != nil {
		t.Fatalf("creating the organization: %v", err)
	}
	if _, err := svc.CreateUser(ctx, root, admin.CreateUserRequest{
		Address: "alice@acme.test", Source: policy.SourceLocal, Password: testPassword,
	}); err != nil {
		t.Fatalf("creating the person: %v", err)
	}
	if err := svc.AddWorkgroupMember(ctx, root, org.ID, "alice@acme.test", store.WorkgroupRoleMember); err == nil {
		t.Error("an in-domain member row was accepted; it duplicates the implicit membership")
	}
	if err := svc.AddWorkgroupMember(ctx, root, org.ID, "alice@acme.test", store.WorkgroupRoleAdmin); err != nil {
		t.Fatalf("making an in-domain person an organization administrator: %v", err)
	}
	orgAdmin := personPrincipal("alice@acme.test")
	if _, err := svc.ListUsers(ctx, orgAdmin); err != nil {
		t.Fatalf("the in-domain organization administrator could not list users: %v", err)
	}
}
