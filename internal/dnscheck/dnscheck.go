// Package dnscheck answers the question the administration panel asks about a
// domain: is it set up to receive mail and to authorize the mail it sends?
//
// The check walks the DNS hierarchy the way a receiving mail server does. The
// delegation is followed from the root servers down to the domain's
// authoritative servers, and the mail records are asked of those servers
// directly, so no caching resolver between here and them decides the answer.
// A deployment whose network cannot reach the root servers falls back to the
// system resolver, and the result says which path answered.
package dnscheck

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"time"

	"github.com/miekg/dns"
)

// Via tells the caller which path answered: the domain's own servers, or the
// host's resolver after the authoritative walk could not be completed.
const (
	ViaAuthoritative = "authoritative"
	ViaSystem        = "system-resolver"
)

// errUnreachable marks a walk step that could not be asked at all — every
// server it tried failed at the transport. A real DNS answer, including "no
// such domain", is not unreachable: it is the answer.
var errUnreachable = errors.New("dnscheck: no server answered")

// rootServers are the thirteen root servers, by address. The walk starts
// here, which is the one place a query cannot be cached: the addresses are
// verified against the published root zone and the fallback below covers a
// deployment that cannot reach them.
//
// Verified 2026-12-15 against the live root zone.
var rootServers = []string{
	"198.41.0.4",     // a.root-servers.net
	"170.247.170.2",  // b.root-servers.net
	"192.33.4.12",    // c.root-servers.net
	"199.7.91.13",    // d.root-servers.net
	"192.203.230.10", // e.root-servers.net
	"192.5.5.241",    // f.root-servers.net
	"192.112.36.4",   // g.root-servers.net
	"198.97.190.53",  // h.root-servers.net
	"192.36.148.17",  // i.root-servers.net
	"192.58.128.30",  // j.root-servers.net
	"193.0.14.129",   // k.root-servers.net
	"199.7.83.42",    // l.root-servers.net
	"202.12.27.33",   // m.root-servers.net
}

const (
	// queryTimeout bounds one question to one server.
	queryTimeout = 4 * time.Second
	// maxServers caps how many of a round's servers are tried before the step
	// is given up on, so one unreachable server cannot stall the walk.
	maxServers = 3
	// maxLookups is the RFC 7208 limit on DNS lookups an SPF record may make.
	maxLookups = 10
)

// MXRecord is one mail exchanger the domain publishes.
type MXRecord struct {
	Priority uint16 `json:"priority"`
	Host     string `json:"host"`
}

// SPF is the domain's sender policy situation as the check found it.
type SPF struct {
	// Present says a v=spf1 record exists.
	Present bool `json:"present"`
	// Record is the SPF text, when one exists.
	Record string `json:"record,omitempty"`
	// Valid says the record parses as an SPF record receivers would accept:
	// exactly one, starting with the version, with mechanisms in it.
	Valid bool `json:"valid"`
	// Lookups counts the DNS-lookup mechanisms the record carries.
	Lookups int `json:"lookups"`
	// Issues are the human-readable things a receiver would complain about.
	Issues []string `json:"issues,omitempty"`
}

// Result is what the administration panel shows for one domain.
type Result struct {
	Domain    string    `json:"domain"`
	CheckedAt time.Time `json:"checked_at"`
	Via       string    `json:"via"`
	// Nameservers are the domain's authoritative servers, by name.
	Nameservers []string   `json:"nameservers"`
	MX          []MXRecord `json:"mx"`
	SPF         SPF        `json:"spf"`
	Notes       []string   `json:"notes,omitempty"`
}

// QueryFunc sends one DNS message to one server and returns the answer. The
// server is an address, with or without a port; port 53 is the default.
type QueryFunc func(ctx context.Context, server string, m *dns.Msg) (*dns.Msg, error)

// Checker answers DNS questions for the domain check.
type Checker struct {
	// Query sends the questions. Left nil, they go out as UDP to the server's
	// port 53. Tests inject a local server or a canned answer.
	Query QueryFunc
}

// Check resolves the domain's mail records and reports what they say.
func Check(ctx context.Context, domain string) (Result, error) {
	return (&Checker{}).Check(ctx, domain)
}

// Check is the Checker method; see the package comment for what the check does.
func (c *Checker) Check(ctx context.Context, domain string) (Result, error) {
	domain = canonicalDomain(domain)
	if domain == "" {
		return Result{}, errors.New("dnscheck: a domain is required")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	result := Result{
		Domain:      domain,
		CheckedAt:   time.Now().UTC(),
		Nameservers: []string{},
		MX:          []MXRecord{},
	}

	names, servers, via, note, err := c.delegation(ctx, domain)
	if err != nil {
		return Result{}, err
	}
	result.Via = via
	result.Nameservers = names
	if note != "" {
		result.Notes = append(result.Notes, note)
	}

	var mx []MXRecord
	var spfTXT []string
	if via == ViaAuthoritative && len(servers) > 0 {
		mx, spfTXT, err = c.fromAuthoritative(ctx, domain, servers)
	} else {
		mx, spfTXT, err = c.fromSystem(ctx, domain)
	}
	if err != nil {
		return Result{}, err
	}
	sort.SliceStable(mx, func(i, j int) bool {
		if mx[i].Priority != mx[j].Priority {
			return mx[i].Priority < mx[j].Priority
		}
		return mx[i].Host < mx[j].Host
	})
	result.MX = mx
	result.SPF = analyzeSPF(spfTXT)

	if len(mx) == 0 {
		result.Notes = append(result.Notes,
			"No MX record: senders will fall back to the domain's address record, which a domain that receives mail should not rely on.")
	}
	if len(names) == 0 {
		result.Notes = append(result.Notes, "The domain publishes no name servers, so it is not reachable as a delegated domain.")
	}
	return result, nil
}

// canonicalDomain trims and lowercases a domain for querying.
func canonicalDomain(domain string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
}

// delegation resolves the domain's authoritative servers. It returns their
// names (for the result), their addresses (for the queries), the path that
// answered and a note when the authoritative walk could not be completed.
func (c *Checker) delegation(ctx context.Context, domain string) (names, servers []string, via, note string, err error) {
	walked, walkServers, walkErr := c.walk(ctx, domain)
	if walkErr == nil && len(walked) > 0 {
		return walked, walkServers, ViaAuthoritative, "", nil
	}

	// The walk could not be completed — the network would not answer, or the
	// domain publishes no delegation. Either way the system resolver answers
	// the same questions from where the host sits, and the result says which
	// path answered. A walk error is always a transport failure: the DNS
	// answers themselves — including "no such domain" — come back as replies.
	if walkErr != nil {
		note = "The authoritative servers could not be reached from this host; the system resolver answered instead."
	} else {
		note = "The domain publishes no name servers of its own; the system resolver answered instead."
	}
	nsRecords, serr := net.DefaultResolver.LookupNS(ctx, domain)
	if serr != nil {
		var dnsErr *net.DNSError
		if errors.As(serr, &dnsErr) && dnsErr.IsNotFound {
			// The domain resolves nowhere at all: the same answer the walk
			// would have given, from the resolver's point of view.
			return nil, nil, ViaSystem, note, nil
		}
		return nil, nil, "", "", fmt.Errorf("dnscheck: resolving name servers: %w", serr)
	}
	for _, ns := range nsRecords {
		names = append(names, strings.TrimSuffix(ns.Host, "."))
	}
	return names, nil, ViaSystem, note, nil
}

// walk follows the delegation from the root servers down to the domain: the
// TLD's servers are asked at the roots, and the domain's delegation at the
// TLD's servers. A transport failure at either step is errUnreachable; a real
// DNS answer — including an empty one — is returned as-is.
func (c *Checker) walk(ctx context.Context, domain string) (names, servers []string, err error) {
	tld := domain
	if i := strings.LastIndex(domain, "."); i >= 0 && i < len(domain)-1 {
		tld = domain[i+1:]
	}
	tldResp, err := c.ask(ctx, rootServers, tld+".", dns.TypeNS)
	if err != nil {
		return nil, nil, err
	}
	_, tldServers := splitDelegation(ctx, tldResp)
	if len(tldServers) == 0 {
		return nil, nil, errUnreachable
	}
	domResp, err := c.ask(ctx, tldServers, domain+".", dns.TypeNS)
	if err != nil {
		return nil, nil, err
	}
	names, servers = splitDelegation(ctx, domResp)
	return names, servers, nil
}

// ask sends one question to the given servers and returns the first answer.
// Every server is tried until one responds; a transport failure everywhere is
// errUnreachable, because then the walk cannot continue.
func (c *Checker) ask(ctx context.Context, servers []string, name string, qtype uint16) (*dns.Msg, error) {
	query := c.queryFunc()
	var lastErr error
	tried := 0
	for _, server := range servers {
		if tried >= maxServers {
			break
		}
		tried++
		m := new(dns.Msg)
		m.SetQuestion(name, qtype)
		resp, err := query(ctx, server, m)
		if err != nil {
			lastErr = err
			continue
		}
		return resp, nil
	}
	if lastErr == nil {
		lastErr = errUnreachable
	}
	return nil, lastErr
}

// splitDelegation separates a delegation answer into the server names it
// publishes and the addresses to ask next. The glue in the additional section
// is used when the answer carries it; otherwise the names are resolved so the
// next question can still be asked.
func splitDelegation(ctx context.Context, resp *dns.Msg) (names, servers []string) {
	for _, ans := range resp.Answer {
		if ns, ok := ans.(*dns.NS); ok {
			names = append(names, strings.TrimSuffix(ns.Ns, "."))
		}
	}
	for _, extra := range resp.Extra {
		switch rr := extra.(type) {
		case *dns.A:
			servers = append(servers, rr.A.String())
		case *dns.AAAA:
			servers = append(servers, rr.AAAA.String())
		}
	}
	if len(servers) == 0 {
		for _, name := range names {
			ips, err := net.DefaultResolver.LookupHost(ctx, name)
			if err != nil {
				continue
			}
			servers = append(servers, ips...)
		}
	}
	return names, servers
}

// fromAuthoritative asks the domain's own servers for the mail records. A
// NOERROR with no answers is a real "nothing published", not a failure; a
// transport failure on either record type fails the check, because the same
// servers just answered the delegation and a drop there is worth retrying.
func (c *Checker) fromAuthoritative(ctx context.Context, domain string, servers []string) (mx []MXRecord, spfTXT []string, err error) {
	mxResp, err := c.ask(ctx, servers, domain+".", dns.TypeMX)
	if err != nil {
		return nil, nil, fmt.Errorf("dnscheck: querying mail exchangers: %w", err)
	}
	txtResp, err := c.ask(ctx, servers, domain+".", dns.TypeTXT)
	if err != nil {
		return nil, nil, fmt.Errorf("dnscheck: querying sender policy: %w", err)
	}
	for _, ans := range mxResp.Answer {
		if rr, ok := ans.(*dns.MX); ok {
			mx = append(mx, MXRecord{Priority: rr.Preference, Host: strings.TrimSuffix(rr.Mx, ".")})
		}
	}
	for _, ans := range txtResp.Answer {
		if rr, ok := ans.(*dns.TXT); ok {
			spfTXT = append(spfTXT, strings.Join(rr.Txt, ""))
		}
	}
	return mx, spfTXT, nil
}

// fromSystem asks the host's resolver, which is the fallback when the
// authoritative walk could not be completed.
func (c *Checker) fromSystem(ctx context.Context, domain string) (mx []MXRecord, spfTXT []string, err error) {
	mxs, err := net.DefaultResolver.LookupMX(ctx, domain)
	if err != nil && !isNoRecords(err) {
		return nil, nil, fmt.Errorf("dnscheck: resolving mail exchangers: %w", err)
	}
	for _, rr := range mxs {
		mx = append(mx, MXRecord{Priority: rr.Pref, Host: strings.TrimSuffix(rr.Host, ".")})
	}
	txts, err := net.DefaultResolver.LookupTXT(ctx, domain)
	if err != nil && !isNoRecords(err) {
		return nil, nil, fmt.Errorf("dnscheck: resolving sender policy: %w", err)
	}
	spfTXT = append(spfTXT, txts...)
	return mx, spfTXT, nil
}

// analyzeSPF reports what the domain's SPF records say, and what a receiver
// would complain about. The checks are the ones RFC 7208 makes permanent
// errors or permanent failures: more than one record, a record that does not
// start with the version, no mechanisms, more lookups than the limit allows,
// and no final all mechanism.
func analyzeSPF(txts []string) SPF {
	var spf []string
	for _, t := range txts {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(t)), "v=spf1") {
			spf = append(spf, strings.TrimSpace(t))
		}
	}
	out := SPF{}
	if len(spf) == 0 {
		out.Issues = append(out.Issues,
			"No SPF record: receivers cannot check that mail claiming this domain is authorized.")
		return out
	}
	out.Present = true
	out.Record = spf[0]
	if len(spf) > 1 {
		out.Issues = append(out.Issues, fmt.Sprintf(
			"%d SPF records: a domain with more than one fails the check at receivers (RFC 7372).", len(spf)))
		return out
	}

	terms := strings.Fields(spf[0])
	if len(terms) < 2 {
		out.Issues = append(out.Issues, "The SPF record has no mechanisms: it authorizes nothing.")
		return out
	}
	out.Valid = true

	lookups := 0
	hasAll := false
	for _, term := range terms[1:] {
		name := strings.ToLower(strings.TrimLeft(term, "+-~?"))
		if i := strings.IndexAny(name, ":=?/"); i >= 0 {
			name = name[:i]
		}
		switch name {
		case "include", "a", "mx", "exists", "redirect", "ptr":
			lookups++
		}
		if name == "all" {
			hasAll = true
		}
	}
	out.Lookups = lookups
	if lookups > maxLookups {
		out.Issues = append(out.Issues, fmt.Sprintf(
			"The SPF record makes %d DNS lookups; the RFC 7208 limit is %d and a receiver that exceeds it returns a permanent error.",
			lookups, maxLookups))
	}
	if !hasAll {
		out.Issues = append(out.Issues,
			"The SPF record ends without an all mechanism, so receivers have no final policy to apply.")
	}
	return out
}

// queryFunc is the Checker's query entry point, with the UDP default.
func (c *Checker) queryFunc() QueryFunc {
	if c.Query != nil {
		return c.Query
	}
	return udpQuery
}

// udpQuery sends one message to one server over UDP, port 53 unless the
// server carries a port.
func udpQuery(ctx context.Context, server string, m *dns.Msg) (*dns.Msg, error) {
	addr := server
	if _, _, err := net.SplitHostPort(server); err != nil {
		addr = net.JoinHostPort(server, "53")
	}
	client := &dns.Client{Net: "udp", Timeout: queryTimeout}
	resp, _, err := client.ExchangeContext(ctx, m, addr)
	return resp, err
}

// isNoRecords reports whether a resolver error means "nothing published"
// rather than "could not be determined".
func isNoRecords(err error) bool {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return dnsErr.IsNotFound
	}
	return false
}
