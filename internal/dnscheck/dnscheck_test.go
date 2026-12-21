package dnscheck

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestAnalyzeSPF(t *testing.T) {
	tests := []struct {
		name    string
		txts    []string
		present bool
		valid   bool
		lookups int
		issues  int
	}{
		{"no record", nil, false, false, 0, 1},
		{"valid single", []string{"v=spf1 mx -all"}, true, true, 1, 0},
		{"qualified all", []string{"v=spf1 include:_spf.example.com ~all"}, true, true, 1, 0},
		{"no all mechanism", []string{"v=spf1 mx"}, true, true, 1, 1},
		{"too many lookups", []string{"v=spf1 a a a a a a a a a a a -all"}, true, true, 11, 1},
		{"two records", []string{"v=spf1 mx -all", "v=spf1 a -all"}, true, false, 0, 1},
		{"not a version", []string{"v=slf1 mx -all"}, false, false, 0, 1},
		{"version only", []string{"v=spf1"}, true, false, 0, 1},
		{"redirect counts", []string{"v=spf1 redirect=example.com"}, true, true, 1, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := analyzeSPF(tc.txts)
			if got.Present != tc.present {
				t.Errorf("present = %v, want %v", got.Present, tc.present)
			}
			if got.Valid != tc.valid {
				t.Errorf("valid = %v, want %v", got.Valid, tc.valid)
			}
			if got.Lookups != tc.lookups {
				t.Errorf("lookups = %d, want %d", got.Lookups, tc.lookups)
			}
			if len(got.Issues) != tc.issues {
				t.Errorf("issues = %v, want %d of them", got.Issues, tc.issues)
			}
		})
	}
}

func rrHeader(name string, qtype uint16) dns.RR_Header {
	return dns.RR_Header{Name: name, Rrtype: qtype, Class: dns.ClassINET, Ttl: 300}
}

// fakeResolver answers the records SPF evaluation needs, so the evaluator can
// be tested without live DNS.
type fakeResolver struct {
	ips map[string][]net.IP
	mx  map[string][]string
	txt map[string][]string
	ptr map[string][]string
}

func (f fakeResolver) LookupIP(_ context.Context, host string) ([]net.IP, error) {
	if ips := f.ips[host]; len(ips) > 0 {
		return ips, nil
	}
	return nil, errors.New("no such host")
}

func (f fakeResolver) LookupMX(_ context.Context, domain string) ([]string, error) {
	return f.mx[domain], nil
}

func (f fakeResolver) LookupTXT(_ context.Context, domain string) ([]string, error) {
	return f.txt[domain], nil
}

func (f fakeResolver) LookupPTR(_ context.Context, ip net.IP) ([]string, error) {
	return f.ptr[ip.String()], nil
}

// TestSPFAuthorizesExpectedIP keeps the answer the administration page gives:
// the domain's record authorizes this installation's own address, and a record
// whose mechanisms point somewhere else does not. The expected address is the
// one the operator configured, not one guessed from the DNS.
func TestSPFAuthorizesExpectedIP(t *testing.T) {
	resolver := fakeResolver{
		ips: map[string][]net.IP{
			"example.test":     {net.ParseIP("203.0.113.10")},
			"mail.example.test": {net.ParseIP("203.0.113.10")},
		},
		mx: map[string][]string{
			"example.test": {"mail.example.test"},
		},
		txt: map[string][]string{
			"_spf.example.test": {"v=spf1 ip4:203.0.113.10 -all"},
		},
	}
	tests := []struct {
		name   string
		record string
		want   bool
		term   string
	}{
		{"ip4 match", "v=spf1 ip4:203.0.113.10 -all", true, "ip4:203.0.113.10"},
		{"ip4 network", "v=spf1 ip4:203.0.113.0/24 -all", true, "ip4:203.0.113.0/24"},
		{"address record", "v=spf1 a -all", true, "a"},
		{"mail exchanger", "v=spf1 mx -all", true, "mx"},
		{"include", "v=spf1 include:_spf.example.test -all", true, "include:_spf.example.test"},
		{"hard fail", "v=spf1 -all", false, "-all"},
		{"soft fail", "v=spf1 ~all", false, "~all"},
		{"wrong network", "v=spf1 ip4:198.51.100.0/24 -all", false, "-all"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			checker := &Checker{Resolver: resolver}
			got, term := checker.spfAuthorizes(context.Background(), "example.test",
				net.ParseIP("203.0.113.10"), tc.record)
			if got != tc.want {
				t.Errorf("authorized = %v, want %v", got, tc.want)
			}
			if term != tc.term {
				t.Errorf("term = %q, want %q", term, tc.term)
			}
		})
	}
}

// TestSPFAuthorizesAWrongAddress is the other side of the same question: a
// record that names one address does not authorize a different one, even when
// the mechanisms parse.
func TestSPFAuthorizesAWrongAddress(t *testing.T) {
	checker := &Checker{Resolver: fakeResolver{}}
	if ok, _ := checker.spfAuthorizes(context.Background(), "example.test",
		net.ParseIP("198.51.100.4"), "v=spf1 ip4:203.0.113.10 -all"); ok {
		t.Error("a record for 203.0.113.10 authorized 198.51.100.4")
	}
}


// TestCheckWalksTheHierarchyLocally stands a local DNS server up for the whole
// hierarchy — the root's answer for the TLD, the TLD's answer for the
// delegation, and the authoritative answer for the mail records — and checks
// that the check follows it and reports what it finds. The injected query
// sends every question to the local server, whatever address the walk
// collected, which is also what proves the walk is what ran.
func TestCheckWalksTheHierarchyLocally(t *testing.T) {
	mux := dns.NewServeMux()
	mux.HandleFunc("test.", func(w dns.ResponseWriter, r *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(r)
		q := r.Question[0]
		switch {
		case q.Name == "test." && q.Qtype == dns.TypeNS:
			m.Answer = append(m.Answer, &dns.NS{Hdr: rrHeader("test.", dns.TypeNS), Ns: "a.gtld.test."})
			m.Extra = append(m.Extra, &dns.A{Hdr: rrHeader("a.gtld.test.", dns.TypeA), A: net.ParseIP("127.0.0.1")})
		case q.Name == "example.test." && q.Qtype == dns.TypeNS:
			m.Answer = append(m.Answer, &dns.NS{Hdr: rrHeader("example.test.", dns.TypeNS), Ns: "ns1.auth.test."})
			m.Extra = append(m.Extra, &dns.A{Hdr: rrHeader("ns1.auth.test.", dns.TypeA), A: net.ParseIP("127.0.0.1")})
		case q.Name == "example.test." && q.Qtype == dns.TypeMX:
			m.Answer = append(m.Answer, &dns.MX{Hdr: rrHeader("example.test.", dns.TypeMX), Preference: 10, Mx: "mail.example.test."})
		case q.Name == "example.test." && q.Qtype == dns.TypeTXT:
			m.Answer = append(m.Answer, &dns.TXT{Hdr: rrHeader("example.test.", dns.TypeTXT), Txt: []string{"v=spf1 mx -all"}})
		default:
			m.Rcode = dns.RcodeNameError
		}
		_ = w.WriteMsg(m)
	})

	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatalf("listening: %v", err)
	}
	server := &dns.Server{PacketConn: conn, Handler: mux}
	go func() { _ = server.ActivateAndServe() }()
	t.Cleanup(func() { _ = server.Shutdown() })
	// Give the server a moment to bind; the first question retries anyway.
	time.Sleep(50 * time.Millisecond)

	client := &dns.Client{Net: "udp", Timeout: 2 * time.Second}
	queries := 0
	checker := &Checker{Query: func(ctx context.Context, server string, m *dns.Msg) (*dns.Msg, error) {
		queries++
		resp, _, err := client.ExchangeContext(ctx, m, conn.LocalAddr().String())
		return resp, err
	}}

	result, err := checker.Check(context.Background(), "example.test")
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if queries == 0 {
		t.Fatal("the injected query never ran: the check did not walk the hierarchy")
	}
	if result.Via != ViaAuthoritative {
		t.Errorf("via = %q, want %q", result.Via, ViaAuthoritative)
	}
	if len(result.Nameservers) != 1 || result.Nameservers[0] != "ns1.auth.test" {
		t.Errorf("nameservers = %v, want [ns1.auth.test]", result.Nameservers)
	}
	if len(result.MX) != 1 || result.MX[0].Host != "mail.example.test" || result.MX[0].Priority != 10 {
		t.Errorf("mx = %+v, want one exchanger at priority 10", result.MX)
	}
	if !result.SPF.Present || !result.SPF.Valid || result.SPF.Record != "v=spf1 mx -all" {
		t.Errorf("spf = %+v, want the published record, present and valid", result.SPF)
	}
	if len(result.Notes) != 0 {
		t.Errorf("notes = %v, want none for a complete setup", result.Notes)
	}
}

// TestCheckReportsMissingRecords covers the domain that publishes nothing:
// the check must say so rather than fail, because "no MX" and "no SPF" are
// the findings an administrator needs to see.
func TestCheckReportsMissingRecords(t *testing.T) {
	mux := dns.NewServeMux()
	mux.HandleFunc("test.", func(w dns.ResponseWriter, r *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(r)
		q := r.Question[0]
		switch {
		case q.Name == "test." && q.Qtype == dns.TypeNS:
			m.Answer = append(m.Answer, &dns.NS{Hdr: rrHeader("test.", dns.TypeNS), Ns: "a.gtld.test."})
			m.Extra = append(m.Extra, &dns.A{Hdr: rrHeader("a.gtld.test.", dns.TypeA), A: net.ParseIP("127.0.0.1")})
		case q.Name == "quiet.test." && q.Qtype == dns.TypeNS:
			m.Answer = append(m.Answer, &dns.NS{Hdr: rrHeader("quiet.test.", dns.TypeNS), Ns: "ns1.auth.test."})
			m.Extra = append(m.Extra, &dns.A{Hdr: rrHeader("ns1.auth.test.", dns.TypeA), A: net.ParseIP("127.0.0.1")})
		default:
			// NOERROR with no answers: nothing published for MX or TXT.
			m.Rcode = dns.RcodeSuccess
		}
		_ = w.WriteMsg(m)
	})

	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatalf("listening: %v", err)
	}
	server := &dns.Server{PacketConn: conn, Handler: mux}
	go func() { _ = server.ActivateAndServe() }()
	t.Cleanup(func() { _ = server.Shutdown() })
	time.Sleep(50 * time.Millisecond)

	client := &dns.Client{Net: "udp", Timeout: 2 * time.Second}
	checker := &Checker{Query: func(ctx context.Context, server string, m *dns.Msg) (*dns.Msg, error) {
		resp, _, err := client.ExchangeContext(ctx, m, conn.LocalAddr().String())
		return resp, err
	}}

	result, err := checker.Check(context.Background(), "quiet.test")
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if len(result.MX) != 0 {
		t.Errorf("mx = %+v, want none", result.MX)
	}
	if result.SPF.Present {
		t.Errorf("spf = %+v, want absent", result.SPF)
	}
	foundNoMX, foundNoSPF := false, false
	for _, note := range result.Notes {
		if strings.HasPrefix(note, "No MX ") {
			foundNoMX = true
		}
	}
	for _, issue := range result.SPF.Issues {
		if strings.HasPrefix(issue, "No SPF record") {
			foundNoSPF = true
		}
	}
	if !foundNoMX || !foundNoSPF {
		t.Errorf("notes = %v, spf issues = %v, want the missing MX and SPF called out",
			result.Notes, result.SPF.Issues)
	}
}

// TestCheckFallsBackToTheSystemResolver covers a deployment whose network
// cannot reach the root servers: the round falls back to the host resolver and
// says which path answered, instead of failing the check.
func TestCheckFallsBackToTheSystemResolver(t *testing.T) {
	checker := &Checker{Query: func(ctx context.Context, server string, m *dns.Msg) (*dns.Msg, error) {
		return nil, errors.New("network is unreachable")
	}}

	// .test is reserved and never resolves, so the system resolver's answer is
	// deterministic: nothing is published, and the check must report that.
	result, err := checker.Check(context.Background(), "unreachable.test")
	if err != nil {
		t.Skipf("the test environment has no usable DNS resolver: %v", err)
	}
	if result.Via != ViaSystem {
		t.Errorf("via = %q, want %q", result.Via, ViaSystem)
	}
	if len(result.Notes) == 0 {
		t.Errorf("notes = %v, want the fallback explained", result.Notes)
	}
	if len(result.MX) != 0 || result.SPF.Present {
		t.Errorf("result = %+v, want nothing published for a .test domain", result)
	}
}
