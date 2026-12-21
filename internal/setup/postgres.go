package setup

// PostgreSQL provisioning for the wizard: create the role and database the
// configuration points at, with a generated password, so a new installation
// does not have to copy a psql snippet and invent a password first.
//
// The cluster is administered through psql as the operating system's postgres
// user, which is how Debian's default cluster is reached: it uses peer
// authentication on the local socket and has no other superuser credential.
// That means this path only runs on the machine that hosts PostgreSQL, and only
// for an operator allowed to become root; anything else keeps the manual path.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// databasePasswordBytes is the entropy behind a generated database password.
// Base64 raw URL encoding yields a string of letters, digits, '-' and '_' with
// no quoting or URL-escaping hazards in the configuration file.
const databasePasswordBytes = 32

// GenerateDBPassword returns a random password for a provisioned role.
func GenerateDBPassword() (string, error) {
	raw := make([]byte, databasePasswordBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generating a database password: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// isLocalDBHost reports whether host names the PostgreSQL cluster on this
// machine, which is the only one this wizard can administer without a
// superuser credential.
func isLocalDBHost(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "127.0.0.1", "localhost", "::1", "[::1]", "":
		return true
	}
	return strings.HasPrefix(strings.TrimSpace(host), "/")
}

// canProvisionLocally reports whether this run has the two things automatic
// provisioning needs: root (for runuser) and psql. The wizard uses it to keep
// the prompt away from an installation that could never honour it.
func canProvisionLocally() bool {
	if os.Geteuid() != 0 {
		return false
	}
	_, err := exec.LookPath("psql")
	if err != nil {
		return false
	}
	_, err = exec.LookPath("runuser")
	return err == nil
}

// postgresAnswers asks whether a cluster is reachable. pg_isready (shipped by
// postgresql-client, a package this one depends on) answers most quickly; a
// TCP dial covers a host where that tool is absent.
func postgresAnswers(ctx context.Context, host string, port int) bool {
	if host == "" {
		host = "127.0.0.1"
	}
	if port <= 0 {
		port = 5432
	}
	if tool, err := exec.LookPath("pg_isready"); err == nil {
		check, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if exec.CommandContext(check, tool, "-q", "-h", host, "-p", strconv.Itoa(port)).Run() == nil {
			return true
		}
		// A Debian cluster can listen only on its local socket; the default
		// socket answers the same question without a host.
		if isLocalDBHost(host) {
			socketCheck, socketCancel := context.WithTimeout(ctx, 3*time.Second)
			defer socketCancel()
			return exec.CommandContext(socketCheck, tool, "-q", "-p", strconv.Itoa(port)).Run() == nil
		}
		return false
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 2*time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// quoteIdent renders a PostgreSQL identifier with quotes, so a role or
// database name containing a hyphen or a quote is still one identifier.
func quoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// quoteLiteral renders a string literal, which is how the generated password
// enters the CREATE ROLE statement.
func quoteLiteral(s string) string {
	return `'` + strings.ReplaceAll(s, `'`, `''`) + `'`
}

// provisionSQL is the script psql runs to make the configuration's role and
// database exist. It is idempotent: an existing role has its password set and
// login grant restored, and an existing database is left in place but its
// owner is set to the role. CREATE DATABASE cannot run inside a transaction,
// so it is emitted through psql's \gexec rather than a DO block.
func provisionSQL(user, password, name string) string {
	role := quoteIdent(user)
	db := quoteIdent(name)
	return fmt.Sprintf(`DO $linchange$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = %s) THEN
        EXECUTE format('ALTER ROLE %%I WITH LOGIN PASSWORD %%L', %s, %s);
    ELSE
        EXECUTE format('CREATE ROLE %%I LOGIN PASSWORD %%L', %s, %s);
    END IF;
END
$linchange$;
SELECT format('CREATE DATABASE %%I OWNER %%I', %s, %s)
WHERE NOT EXISTS (SELECT 1 FROM pg_database WHERE datname = %s) \gexec
SELECT format('ALTER DATABASE %%I OWNER TO %%I', %s, %s) \gexec
`,
		quoteLiteral(user), role, quoteLiteral(password), role, quoteLiteral(password),
		quoteLiteral(name), role, quoteLiteral(name),
		db, role)
}

// waitForPostgres waits the small amount of time a cluster that was just
// started needs to answer. A Debian install can configure linchange while
// PostgreSQL's own postinst is still bringing the cluster up; a wizard that
// gave up on the first probe would then be the confusing part of the install.
func waitForPostgres(ctx context.Context, host string, port int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if postgresAnswers(ctx, host, port) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// provisionExtensions are the extensions the schema's first migration creates.
// pgcrypto is not a trusted extension, so creating it needs the superuser that
// owns the cluster; pre-creating them here is what lets the migrations run as
// the unprivileged linchange role afterwards. IF NOT EXISTS makes it a no-op in
// a database that already has them.
const provisionExtensions = `CREATE EXTENSION IF NOT EXISTS citext;
CREATE EXTENSION IF NOT EXISTS pgcrypto;`

// ProvisionDatabase creates the role and database described by a, with a
// generated password when one is not already set. It reports what it did
// through the UI; the password itself is written to the configuration file and
// is deliberately never printed.
func ProvisionDatabase(ctx context.Context, ui UI, a *Answers) error {
	if !a.DBProvision {
		return nil
	}
	if !isLocalDBHost(a.DBHost) {
		return fmt.Errorf("automatic provisioning only works for a PostgreSQL cluster on this machine, not %s", a.DBHost)
	}
	if a.DBUser == "" || a.DBName == "" {
		return errors.New("automatic provisioning needs a database user and name")
	}
	if !postgresAnswers(ctx, a.DBHost, a.DBPort) {
		return errors.New("PostgreSQL is not answering; start it and run the wizard again")
	}
	password := a.DBPassword
	if password == "" {
		generated, err := GenerateDBPassword()
		if err != nil {
			return err
		}
		password = generated
	}

	run := ui.Progress(fmt.Sprintf("Creating role %s and database %s", a.DBUser, a.DBName))
	command := exec.CommandContext(ctx, "runuser", "-u", "postgres", "--",
		"psql", "-v", "ON_ERROR_STOP=1", "-q", "-p", strconv.Itoa(a.DBPort), "-f", "-")
	command.Stdin = strings.NewReader(provisionSQL(a.DBUser, password, a.DBName))
	out, err := command.CombinedOutput()
	if err != nil {
		run(err)
		detail := strings.TrimSpace(string(out))
		if detail == "" {
			return fmt.Errorf("creating the database role: %w", err)
		}
		return fmt.Errorf("creating the database role: %w: %s", err, detail)
	}
	// The schema's first migration creates citext and pgcrypto. pgcrypto is not
	// trusted, so it cannot be created by the unprivileged role that applies the
	// migrations; install both now, while psql is still the cluster's superuser.
	extensions := exec.CommandContext(ctx, "runuser", "-u", "postgres", "--",
		"psql", "-v", "ON_ERROR_STOP=1", "-q", "-p", strconv.Itoa(a.DBPort), "-d", a.DBName, "-c", provisionExtensions)
	extOut, err := extensions.CombinedOutput()
	if err != nil {
		run(err)
		detail := strings.TrimSpace(string(extOut))
		if detail == "" {
			return fmt.Errorf("installing the database extensions: %w", err)
		}
		return fmt.Errorf("installing the database extensions: %w: %s", err, detail)
	}
	run(nil)
	a.DBPassword = password
	ui.Detail("the database owner is the %s role", a.DBUser)
	return nil
}
