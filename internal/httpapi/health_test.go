package httpapi_test

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/miekg/dns"

	"github.com/linchange/linchange/internal/dnscheck"
	"github.com/linchange/linchange/internal/healthcheck"
	"github.com/linchange/linchange/internal/httpapi"
	"github.com/linchange/linchange/internal/imapimport"
)

// cannedDNSQuery answers the hierarchy walk for example.com from a table: the
// TLD's servers, the domain's delegation, and its mail records. The checker
// asks whatever server the walk collected, so every question lands here.
func cannedDNSQuery() dnscheck.QueryFunc {
	return func(_ context.Context, server string, m *dns.Msg) (*dns.Msg, error) {
		resp := new(dns.Msg)
		resp.SetReply(m)
		q := m.Question[0]
		hdr := func(name string, qtype uint16) dns.RR_Header {
			return dns.RR_Header{Name: name, Rrtype: qtype, Class: dns.ClassINET, Ttl: 300}
		}
		switch {
		case q.Name == "com." && q.Qtype == dns.TypeNS:
			resp.Answer = append(resp.Answer, &dns.NS{Hdr: hdr("com.", dns.TypeNS), Ns: "a.gtld-servers.net."})
			resp.Extra = append(resp.Extra, &dns.A{Hdr: hdr("a.gtld-servers.net.", dns.TypeA), A: net.ParseIP("192.5.6.30")})
		case q.Name == "example.com." && q.Qtype == dns.TypeNS:
			resp.Answer = append(resp.Answer, &dns.NS{Hdr: hdr("example.com.", dns.TypeNS), Ns: "ns1.example.com."})
			resp.Extra = append(resp.Extra, &dns.A{Hdr: hdr("ns1.example.com.", dns.TypeA), A: net.ParseIP("192.0.2.53")})
		case q.Name == "example.com." && q.Qtype == dns.TypeMX:
			resp.Answer = append(resp.Answer, &dns.MX{Hdr: hdr("example.com.", dns.TypeMX), Preference: 10, Mx: "mail.example.com."})
		case q.Name == "example.com." && q.Qtype == dns.TypeTXT:
			resp.Answer = append(resp.Answer, &dns.TXT{Hdr: hdr("example.com.", dns.TypeTXT), Txt: []string{"v=spf1 -all"}})
		default:
			resp.Rcode = dns.RcodeNameError
		}
		return resp, nil
	}
}

// cannedHealthChecker answers one round entirely from a table: a known
// outbound address, a consistent reverse entry, and one clean blocklist.
func cannedHealthChecker() *healthcheck.Checker {
	return &healthcheck.Checker{
		PublicIP: func(context.Context) (string, error) { return "203.0.113.7", nil },
		LookupPTR: func(context.Context, string) ([]string, error) {
			return []string{"mail.example.com."}, nil
		},
		LookupIP: func(_ context.Context, host string) ([]string, error) {
			if host == "mail.example.com" {
				return []string{"203.0.113.7"}, nil
			}
			return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
		},
		LookupTXT: func(context.Context, string) ([]string, error) {
			return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
		},
		Zones:        []string{"bl.example.zone"},
		QueryTimeout: 2 * time.Second,
	}
}

func newCheckedServer(t *testing.T, db *sqlx.DB, dnsCheck *dnscheck.Checker, poller *healthcheck.Poller) *httpapi.Server {
	t.Helper()
	blobs := testBlobs(t)
	srv, err := httpapi.New(httpapi.Options{
		DB: db, Config: testConfig(), Blobs: blobs,
		Imports:       imapimport.New(db, blobs, nil, testConfig().Auth.EncryptionKey),
		Captcha:       testCaptcha(t),
		DNSCheck:      dnsCheck,
		Health:        poller,
		HealthChecker: cannedHealthChecker(),
	})
	if err != nil {
		t.Fatalf("building the server: %v", err)
	}
	return srv
}

// The DNS check reads live DNS about a domain, so it is an administrative
// question: a member gets a refusal, an administrator gets the records.
func TestAdminDNSCheckEndpoint(t *testing.T) {
	db := testMigratedDB(t)
	srv := newCheckedServer(t, db, &dnscheck.Checker{Query: cannedDNSQuery()}, nil)
	_, adminHeaders := seedAdmin(t, srv, db)
	memberHeaders := mailUser(t, srv, db, "alice@example.com")

	code, _ := do(t, srv, http.MethodGet, "/api/v1/admin/domains/example.com/dns-check", nil, memberHeaders)
	if code != http.StatusForbidden {
		t.Fatalf("a member asked for the DNS check = %d, want 403", code)
	}

	code, body := do(t, srv, http.MethodGet, "/api/v1/admin/domains/example.com/dns-check", nil, adminHeaders)
	if code != http.StatusOK {
		t.Fatalf("dns-check = %d %v, want 200", code, body)
	}
	if str(body, "domain") != "example.com" {
		t.Errorf("domain = %v, want example.com", body["domain"])
	}
	if str(body, "via") != "authoritative" {
		t.Errorf("via = %v, want the authoritative walk", body["via"])
	}
	mx, _ := body["mx"].([]any)
	if len(mx) != 1 {
		t.Fatalf("mx = %v, want one exchanger", body["mx"])
	}
	row, _ := mx[0].(map[string]any)
	if str(row, "host") != "mail.example.com" {
		t.Errorf("mx host = %v, want mail.example.com", row["host"])
	}
	spf, _ := body["spf"].(map[string]any)
	if spf == nil || spf["valid"] != true {
		t.Errorf("spf = %v, want a valid record", body["spf"])
	}
}

// The Health page answers from the poller's latest completed round: nothing
// to serve before the first one, the report after it, and a refusal to members
// throughout.
func TestAdminHealthEndpoint(t *testing.T) {
	db := testMigratedDB(t)
	poller := healthcheck.NewPoller(cannedHealthChecker(), time.Hour, "mail.example.com", nil)
	srv := newCheckedServer(t, db, nil, poller)
	_, adminHeaders := seedAdmin(t, srv, db)
	memberHeaders := mailUser(t, srv, db, "alice@example.com")

	code, _ := do(t, srv, http.MethodGet, "/api/v1/admin/health", nil, memberHeaders)
	if code != http.StatusForbidden {
		t.Fatalf("a member asked for the health report = %d, want 403", code)
	}

	// Before the first round there is nothing to serve, and the client is
	// told to come back rather than shown an empty page.
	code, _ = do(t, srv, http.MethodGet, "/api/v1/admin/health", nil, adminHeaders)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("health before the first round = %d, want 503", code)
	}

	poller.RunOnce(context.Background())
	code, body := do(t, srv, http.MethodGet, "/api/v1/admin/health", nil, adminHeaders)
	if code != http.StatusOK {
		t.Fatalf("health = %d %v, want 200", code, body)
	}
	if body["ready"] != true {
		t.Errorf("ready = %v, want true", body["ready"])
	}
	report, _ := body["report"].(map[string]any)
	if report == nil || str(report, "ip") != "203.0.113.7" {
		t.Fatalf("report = %v, want the canned round", body["report"])
	}
	if int(body["interval_seconds"].(float64)) != 3600 {
		t.Errorf("interval_seconds = %v, want the configured hour", body["interval_seconds"])
	}
}

// A server without the poller checks on demand instead of showing nothing.
func TestAdminHealthEndpointWithoutPoller(t *testing.T) {
	db := testMigratedDB(t)
	srv := newCheckedServer(t, db, nil, nil)
	_, adminHeaders := seedAdmin(t, srv, db)

	code, body := do(t, srv, http.MethodGet, "/api/v1/admin/health", nil, adminHeaders)
	if code != http.StatusOK {
		t.Fatalf("health without a poller = %d %v, want 200", code, body)
	}
	if body["ready"] != true {
		t.Errorf("ready = %v, want true", body["ready"])
	}
	report, _ := body["report"].(map[string]any)
	if report == nil || str(report, "ip") != "203.0.113.7" {
		t.Errorf("report = %v, want the on-demand round", body["report"])
	}
}
