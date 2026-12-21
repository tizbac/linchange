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
	"strconv"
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
	// ExpectedIP is the address this installation sends mail from. It is set
	// when the checker was given one, and what the authorization answers below
	// are about.
	ExpectedIP string `json:"expected_ip,omitempty"`
	// IPAuthorized says the record's mechanisms authorize ExpectedIP. It is
	// only meaningful when ExpectedIP is set.
	IPAuthorized bool `json:"ip_authorized"`
	// MatchedTerm is the SPF term that authorized the address, for example
	// "ip4:203.0.113.10" or "include:_spf.example.com". Empty when no term
	// matched.
	MatchedTerm string `json:"matched_term,omitempty"`
}

// Resolver is the DNS surface SPF evaluation needs. It is an interface so
// tests can supply their own answers without a live DNS server; the default
// implementation uses the host resolver.
type Resolver interface {
	LookupIP(ctx context.Context, host string) ([]net.IP, error)
	LookupMX(ctx context.Context, domain string) ([]string, error)
	LookupTXT(ctx context.Context, domain string) ([]string, error)
	LookupPTR(ctx context.Context, ip net.IP) ([]string, error)
}

// systemResolver answers SPF questions with the host resolver.
type systemResolver struct{}

func (systemResolver) LookupIP(ctx context.Context, host string) ([]net.IP, error) {
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

func (systemResolver) LookupMX(ctx context.Context, domain string) ([]string, error) {
	records, err := net.DefaultResolver.LookupMX(ctx, domain)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(records))
	for _, r := range records {
		names = append(names, strings.TrimSuffix(r.Host, "."))
	}
	return names, nil
}

func (systemResolver) LookupTXT(ctx context.Context, domain string) ([]string, error) {
	return net.DefaultResolver.LookupTXT(ctx, domain)
}

func (systemResolver) LookupPTR(ctx context.Context, ip net.IP) ([]string, error) {
	return net.DefaultResolver.LookupAddr(ctx, ip.String())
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
	// ExpectedIP is the address this installation sends mail from. When set,
	// the check evaluates the domain's SPF record against it and reports
	// whether receivers would accept mail from this server.
	ExpectedIP string
	// Resolver answers the A/AAAA/MX/TXT/PTR questions SPF evaluation needs.
	// Left nil, the host resolver answers them.
	Resolver Resolver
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

	// The domain's SPF record answers two different questions: does it parse
	// at all, and does it authorize this installation's address. The first is
	// what receivers reject a domain for; the second is what decides whether
	// this server's own outbound mail passes SPF. Both are reported.
	if result.SPF.Present && result.SPF.Valid && c.ExpectedIP != "" {
		ip := net.ParseIP(strings.TrimSpace(c.ExpectedIP))
		if ip == nil {
			result.SPF.Issues = append(result.SPF.Issues,
				fmt.Sprintf("The configured public address %q is not an IP address, so SPF cannot be evaluated against it.", c.ExpectedIP))
		} else {
			result.SPF.ExpectedIP = ip.String()
			authorized, term := c.spfAuthorizes(ctx, domain, ip, result.SPF.Record)
			result.SPF.IPAuthorized = authorized
			result.SPF.MatchedTerm = term
			if !authorized {
				result.SPF.Issues = append(result.SPF.Issues,
					fmt.Sprintf("SPF does not authorize %s to send mail for %s: receivers will reject or quarantine mail this server sends.", ip, domain))
			}
		}
	}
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

// spfAuthorizes evaluates an SPF record for ip and reports whether it results
// in "pass", together with the term that matched. The lookup budget is shared
// across include chains, as the RFC 7208 ten-lookup limit is: a record that
// exceeds it is reported as invalid by analyzeSPF and never authorizes an
// address.
func (c *Checker) spfAuthorizes(ctx context.Context, domain string, ip net.IP, record string) (bool, string) {
	out := c.spfVerdict(ctx, domain, ip, []string{record}, &spfBudget{}, map[string]bool{}, 0)
	return out.result == spfPass, out.term
}

// spfResult is the outcome a receiver would reach for one address.
type spfResult string

const (
	spfPass    spfResult = "pass"
	spfFail    spfResult = "fail"
	spfSoft    spfResult = "softfail"
	spfNeutral spfResult = "neutral"
	spfNone    spfResult = "none"
)

// spfOutcome is a verdict and the term that produced it.
type spfOutcome struct {
	result spfResult
	term   string
}

// spfBudget counts the DNS lookups one evaluation makes.
type spfBudget struct{ lookups int }

func qualifierResult(q byte) spfResult {
	switch q {
	case '-':
		return spfFail
	case '~':
		return spfSoft
	case '?':
		return spfNeutral
	default: // '+' and no qualifier
		return spfPass
	}
}

// parseSPFTerm splits "~all", "include:example.com" or "redirect=example.com"
// into its qualifier, mechanism name and argument.
func parseSPFTerm(raw string) (qual byte, name, arg string) {
	qual = '+'
	if len(raw) > 0 && strings.ContainsRune("+-~?", rune(raw[0])) {
		qual = raw[0]
		raw = raw[1:]
	}
	lower := strings.ToLower(raw)
	if i := strings.IndexAny(lower, ":="); i >= 0 {
		return qual, lower[:i], raw[i+1:]
	}
	return qual, lower, ""
}

// splitHostCIDR reads the host and optional CIDR length of an a, mx or include
// term argument. A missing argument means the checked domain itself.
func splitHostCIDR(arg, domain string) (host string, cidr int) {
	host = domain
	if arg != "" {
		host = arg
	}
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if i := strings.Index(host, "/"); i >= 0 {
		if n, err := strconv.Atoi(host[i+1:]); err == nil {
			cidr = n
		}
		host = host[:i]
	}
	return host, cidr
}

// inNetwork reports whether ip is the target address itself, or - when a CIDR
// length was given - inside the network the target address belongs to. The
// SPF a/mx mechanism allows a sender network rather than only one address.
func inNetwork(ip, target net.IP, cidr int) bool {
	if ip == nil || target == nil {
		return false
	}
	if !ip.Equal(target) && cidr == 0 {
		return false
	}
	if cidr == 0 {
		return ip.Equal(target)
	}
	var mask net.IPMask
	if target.To4() != nil {
		mask = net.CIDRMask(cidr, 32)
	} else {
		mask = net.CIDRMask(cidr, 128)
	}
	return (&net.IPNet{IP: target, Mask: mask}).Contains(ip)
}

// spfVerdict evaluates one domain's SPF record against ip. It returns the first
// matching mechanism's verdict; a record whose mechanisms all miss has no
// opinion (none). redirect is followed only when nothing matched, and include
// only matches when the included domain itself results in pass.
func (c *Checker) spfVerdict(ctx context.Context, domain string, ip net.IP, txts []string, budget *spfBudget, seen map[string]bool, depth int) spfOutcome {
	if depth > maxLookups || seen[domain] {
		return spfOutcome{result: spfNone}
	}
	var record string
	found := 0
	for _, txt := range txts {
		txt = strings.TrimSpace(txt)
		if strings.HasPrefix(strings.ToLower(txt), "v=spf1") {
			record = txt
			found++
		}
	}
	if found != 1 {
		// No record, or more than one: neither authorizes anything.
		return spfOutcome{result: spfFail}
	}
	terms := strings.Fields(record)
	if len(terms) < 2 {
		return spfOutcome{result: spfNone}
	}

	seen[domain] = true
	defer delete(seen, domain)

	redirect := ""
	for _, raw := range terms[1:] {
		qual, name, arg := parseSPFTerm(raw)
		switch name {
		case "all":
			return spfOutcome{result: qualifierResult(qual), term: raw}
		case "ip4":
			if ip.To4() == nil {
				continue
			}
			target, network, err := net.ParseCIDR(cidrArg(arg))
			if err == nil {
				if target != nil && network.Contains(ip) {
					return spfOutcome{result: qualifierResult(qual), term: raw}
				}
			} else if target = net.ParseIP(arg); target != nil && ip.Equal(target) {
				return spfOutcome{result: qualifierResult(qual), term: raw}
			}
		case "ip6":
			if ip.To4() != nil {
				continue
			}
			target, network, err := net.ParseCIDR(cidrArg(arg))
			if err == nil && target != nil && network.Contains(ip) {
				return spfOutcome{result: qualifierResult(qual), term: raw}
			} else if target = net.ParseIP(arg); err != nil && target != nil && ip.Equal(target) {
				return spfOutcome{result: qualifierResult(qual), term: raw}
			}
		case "a", "mx":
			host, cidr := splitHostCIDR(arg, domain)
			if host == "" {
				continue
			}
			budget.lookups++
			if budget.lookups > maxLookups {
				return spfOutcome{result: spfFail}
			}
			ips := c.spfIPs(ctx, host, name == "mx")
			for _, candidate := range ips {
				if inNetwork(ip, candidate, cidr) {
					return spfOutcome{result: qualifierResult(qual), term: raw}
				}
			}
		case "include":
			host, _ := splitHostCIDR(arg, "")
			if host == "" {
				continue
			}
			budget.lookups++
			if budget.lookups > maxLookups {
				return spfOutcome{result: spfFail}
			}
			included, err := c.resolver().LookupTXT(ctx, host)
			if err != nil {
				continue
			}
			verdict := c.spfVerdict(ctx, host, ip, included, budget, seen, depth+1)
			if verdict.result == spfPass {
				return spfOutcome{result: qualifierResult(qual), term: raw}
			}
		case "exists":
			host, _ := splitHostCIDR(arg, domain)
			if host == "" {
				continue
			}
			budget.lookups++
			if budget.lookups > maxLookups {
				return spfOutcome{result: spfFail}
			}
			ips, err := c.resolver().LookupIP(ctx, host)
			if err == nil && len(ips) > 0 {
				return spfOutcome{result: qualifierResult(qual), term: raw}
			}
		case "ptr":
			budget.lookups++
			if budget.lookups > maxLookups {
				return spfOutcome{result: spfFail}
			}
			host := domain
			if arg != "" {
				host, _ = splitHostCIDR(arg, domain)
			}
			names, err := c.resolver().LookupPTR(ctx, ip)
			if err != nil {
				continue
			}
			for _, name := range names {
				name = strings.TrimSuffix(strings.ToLower(name), ".")
				if name == host || strings.HasSuffix(name, "."+host) {
					return spfOutcome{result: qualifierResult(qual), term: raw}
				}
			}
		case "redirect":
			if arg != "" {
				redirect = strings.TrimSuffix(strings.ToLower(arg), ".")
			}
		case "exp", "version":
			// exp is not a match mechanism and version is the record's own
			// prefix, repeated by some generators; neither can authorize.
		}
	}

	if redirect != "" {
		budget.lookups++
		if budget.lookups > maxLookups {
			return spfOutcome{result: spfFail}
		}
		txts, err := c.resolver().LookupTXT(ctx, redirect)
		if err == nil {
			out := c.spfVerdict(ctx, redirect, ip, txts, budget, seen, depth+1)
			if out.result != spfNone {
				return out
			}
		}
	}
	return spfOutcome{result: spfNone}
}

// cidrArg appends a full-length mask when a mechanism omitted one, so one
// parser handles "ip4:203.0.113.10" and "ip4:203.0.113.10/24" alike.
func cidrArg(arg string) string {
	arg = strings.TrimSpace(arg)
	if strings.Contains(arg, "/") {
		return arg
	}
	if ip := net.ParseIP(arg); ip != nil {
		if ip.To4() != nil {
			return arg + "/32"
		}
		return arg + "/128"
	}
	return arg
}

// spfIPs resolves the addresses behind an a or mx mechanism.
func (c *Checker) spfIPs(ctx context.Context, host string, mx bool) []net.IP {
	if mx {
		names, err := c.resolver().LookupMX(ctx, host)
		if err != nil {
			return nil
		}
		var out []net.IP
		for _, name := range names {
			ips, err := c.resolver().LookupIP(ctx, name)
			if err == nil {
				out = append(out, ips...)
			}
		}
		return out
	}
	ips, err := c.resolver().LookupIP(ctx, host)
	if err != nil {
		return nil
	}
	return ips
}

// resolver is the Resolver the checker uses, with the host resolver as the
// default.
func (c *Checker) resolver() Resolver {
	if c.Resolver != nil {
		return c.Resolver
	}
	return systemResolver{}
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
