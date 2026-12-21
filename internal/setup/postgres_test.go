package setup

import (
	"strings"
	"testing"
)

func TestGenerateDBPassword(t *testing.T) {
	first, err := GenerateDBPassword()
	if err != nil {
		t.Fatalf("GenerateDBPassword: %v", err)
	}
	second, err := GenerateDBPassword()
	if err != nil {
		t.Fatalf("GenerateDBPassword: %v", err)
	}
	if first == second {
		t.Fatal("two generated passwords are identical")
	}
	// Base64 raw URL encoding keeps every byte out of a psql quoting hazard
	// and out of the URL the configuration stores.
	if len(first) < 32 {
		t.Errorf("password is %d characters, want at least 32", len(first))
	}
	for _, r := range first {
		if !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcde"+
			"fghijklmnopqrstuvwxyz0123456789-_", r) {
			t.Errorf("password contains %q, which the URL and SQL quoting do not expect", r)
		}
	}
}

func TestProvisionSQLCreatesRoleAndDatabaseOwner(t *testing.T) {
	sql := provisionSQL("linchange", "s3cret", "linchange")
	for _, want := range []string{
		"CREATE ROLE",
		"ALTER ROLE",
		"CREATE DATABASE",
		"OWNER TO",
		"'linchange'",
		"'s3cret'",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("provisioning SQL does not contain %q:\n%s", want, sql)
		}
	}
}

func TestProvisionSQLQuotesNamesAndPasswords(t *testing.T) {
	sql := provisionSQL(`lin"change`, "pa'ss", "mail-db")
	if !strings.Contains(sql, `"lin""change"`) {
		t.Errorf("the role name is not identifier-quoted:\n%s", sql)
	}
	if !strings.Contains(sql, `'pa''ss'`) {
		t.Errorf("the password is not literal-quoted:\n%s", sql)
	}
	if !strings.Contains(sql, `"mail-db"`) {
		t.Errorf("the database name is not identifier-quoted:\n%s", sql)
	}
}

func TestIsLocalDBHost(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "localhost", "::1", "", "/var/run/postgresql"} {
		if !isLocalDBHost(host) {
			t.Errorf("%q is treated as remote", host)
		}
	}
	for _, host := range []string{"db.example.com", "10.0.0.5", "198.51.100.8"} {
		if isLocalDBHost(host) {
			t.Errorf("%q is treated as local", host)
		}
	}
}
