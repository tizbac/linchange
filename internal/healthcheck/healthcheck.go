// Package healthcheck answers the question the administration Health page
// asks: is this installation's outbound mail healthy? Which address does the
// internet see for it, does that address have a working reverse DNS entry,
// and do the major DNS blocklists list it?
//
// The answers are kept current by a poller rather than asked per visit: a
// round runs at start and again every interval, and the endpoint answers from
// the latest completed round. A round that fails keeps the previous report,
// and a blocklist question that times out is reported as a timeout — never
// counted as a listing.
package healthcheck

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Zones are the DNS blocklists the health round queries. Every zone is asked
// in parallel, once per round.
var Zones = []string{
	"all.s5h.net",
	"b.barracudacentral.org",
	"bl.0spam.org",
	"bl.blocklist.de",
	"bl.fmb.la",
	"bl.mailspike.net",
	"bl.nordspam.com",
	"bl.nosolicitado.org",
	"bl.rbl.polspam.pl",
	"bl.scientificspam.net",
	"bl.spamcop.net",
	"bl.worst.nosolicitado.org",
	"blacklist.woody.ch",
	"bogons.cymru.com",
	"dnsbl-1.uceprotect.net",
	"dnsbl-2.uceprotect.net",
	"dnsbl-3.uceprotect.net",
	"dnsbl.calivent.com.pe",
	"dnsbl.dronebl.org",
	"dnsbl.spfbl.net",
	"dnsblchile.org",
	"dyna.spamrats.com",
	"ips.backscatterer.org",
	"korea.services.net",
	"noptr.spamrats.com",
	"psbl.surriel.com",
	"rbl.0spam.org",
	"rbl.abuse.ro",
	"singular.ttk.pte.hu",
	"spam.dnsbl.anonmails.de",
	"spam.spamrats.com",
	"spambot.bls.digibase.ca",
	"spamrbl.imp.ch",
	"spamsources.fabel.dk",
	"torexit.dan.me.uk",
	"truncate.gbudb.net",
	"wormrbl.imp.ch",
	"z.mailspike.net",
}

const (
	// queryTimeout bounds one blocklist question. The rounds run in the
	// background, so a slow list is waited for rather than cut short; a
	// question that does not answer in time is a timeout, not a listing.
	queryTimeout = 30 * time.Second
	// roundTimeout bounds one whole round, hung queries included.
	roundTimeout = 2 * time.Minute
	// defaultInterval is how often a round runs when the configuration does
	// not say.
	defaultInterval = 30 * time.Minute
	// maxPTRs caps how many reverse names are forward-confirmed.
	maxPTRs = 5
)

// ForwardEntry is one reverse name and the addresses it resolves to, which is
// what confirms a reverse entry points back at the installation.
type ForwardEntry struct {
	Host      string   `json:"host"`
	Addresses []string `json:"addresses"`
}

// Reverse is the reverse-DNS situation of the outbound address.
type Reverse struct {
	IP      string         `json:"ip"`
	PTRs    []string       `json:"ptrs"`
	Forward []ForwardEntry `json:"forward"`
	// Consistent says at least one PTR name resolves back to the address.
	Consistent bool `json:"consistent"`
	// MatchesHostname says a PTR name is the installation's own hostname.
	MatchesHostname bool     `json:"matches_hostname"`
	Notes           []string `json:"notes,omitempty"`
}

// DNSBLResult is what one blocklist answered. Listed is only ever true for a
// real answer: a timeout or a server failure is an Error, and an address that
// was not returned is not listed.
type DNSBLResult struct {
	Zone    string   `json:"zone"`
	Listed  bool     `json:"listed"`
	Code    int      `json:"code,omitempty"`
	Reasons []string `json:"reasons,omitempty"`
	Error   string   `json:"error,omitempty"`
}

// DNSBLReport is the blocklist half of a round.
type DNSBLReport struct {
	Checked int           `json:"checked"`
	Listed  int           `json:"listed"`
	Notes   []string      `json:"notes,omitempty"`
	Results []DNSBLResult `json:"results"`
}

// Report is one completed round.
type Report struct {
	IP        string      `json:"ip"`
	IPSource  string      `json:"ip_source"`
	CheckedAt time.Time   `json:"checked_at"`
	Reverse   Reverse     `json:"reverse"`
	DNSBL     DNSBLReport `json:"dnsbl"`
}

// Status is what the administration endpoint answers with: the latest
// completed round, when the last one was attempted, and whether it failed.
type Status struct {
	Ready           bool      `json:"ready"`
	Report          *Report   `json:"report,omitempty"`
	LastAttempt     time.Time `json:"last_attempt,omitempty"`
	LastError       string    `json:"last_error,omitempty"`
	IntervalSeconds int       `json:"interval_seconds"`
}

// ListedZone is one blocklist that moved from clean to listed.
type ListedZone struct {
	Zone    string
	Code    int
	Reasons []string
}

// ListingAlert is a transition worth warning about: blocklists that answered
// clean in the previous round and list the address in this one.
type ListingAlert struct {
	IP         string
	DetectedAt time.Time
	Zones      []ListedZone
}

// ListingNotifier is called when a blocklist transitions from clean to
// listed between two completed rounds. It is never called for a cold start,
// where no previous state exists, or for a zone the previous round could not
// answer: a transition needs two answers to be a transition.
type ListingNotifier interface {
	NotifyListing(ctx context.Context, alert ListingAlert)
}

// Checker performs one health round.
type Checker struct {
	// RelayOutboundIP is the address receiving servers see when this
	// installation sends through an external relay or antispam service. When
	// set, the round checks that address instead of the egress this host
	// presents: an address literal is checked as-is, a hostname is resolved at
	// check time. Empty checks the host's own egress via checkip.dyndns.org.
	RelayOutboundIP string
	// PublicIP reports the address the internet sees for this host. Left nil,
	// checkip.dyndns.org is queried.
	PublicIP func(ctx context.Context) (string, error)
	// LookupIP resolves a name to addresses. Left nil, the system resolver.
	LookupIP func(ctx context.Context, host string) ([]string, error)
	// LookupTXT resolves the text records of a name. Left nil, the system resolver.
	LookupTXT func(ctx context.Context, host string) ([]string, error)
	// LookupPTR resolves the reverse entries of an address. Left nil, the system resolver.
	LookupPTR func(ctx context.Context, ip string) ([]string, error)
	// Zones overrides the blocklist list. Left nil, Zones is used.
	Zones []string
	// QueryTimeout bounds one blocklist question. Left zero, the package
	// default applies; a test shortens it to exercise the timeout path.
	QueryTimeout time.Duration
}

// queryTimeout returns the per-question bound, with the default applied.
func (c *Checker) queryTimeout() time.Duration {
	if c.QueryTimeout > 0 {
		return c.QueryTimeout
	}
	return queryTimeout
}

// Check runs one round: the outbound address, its reverse entry, and the
// blocklists. hostname is the installation's own name, used to say whether a
// reverse entry carries it.
func (c *Checker) Check(ctx context.Context, hostname string) (Report, error) {
	ctx, cancel := context.WithTimeout(ctx, roundTimeout)
	defer cancel()

	ip, source, err := c.outboundIP(ctx)
	if err != nil {
		return Report{}, err
	}
	report := Report{IP: ip, IPSource: source, CheckedAt: time.Now().UTC()}
	report.Reverse = c.reverse(ctx, ip, hostname)
	report.DNSBL = c.dnsbl(ctx, ip)
	return report, nil
}

// outboundIP resolves the address the round checks: the configured relay
// address when there is one, otherwise the egress this host presents.
func (c *Checker) outboundIP(ctx context.Context) (ip, source string, err error) {
	if relay := strings.TrimSpace(c.RelayOutboundIP); relay != "" {
		if addr := net.ParseIP(relay); addr != nil {
			return addr.String(), "configured relay address", nil
		}
		addrs, err := c.lookupIP(ctx, relay)
		if err != nil || len(addrs) == 0 {
			return "", "", fmt.Errorf("healthcheck: the configured relay address %q could not be resolved: %w", relay, err)
		}
		addr := net.ParseIP(addrs[0])
		if addr == nil {
			return "", "", fmt.Errorf("healthcheck: the configured relay address %q did not resolve to an address", relay)
		}
		return addr.String(), "configured relay address", nil
	}
	if c.PublicIP != nil {
		ip, err := c.PublicIP(ctx)
		if err != nil {
			return "", "", err
		}
		if net.ParseIP(ip) == nil {
			return "", "", fmt.Errorf("healthcheck: the public address service returned %q", ip)
		}
		return ip, "checkip.dyndns.org", nil
	}
	ip, err = checkipDyndns(ctx)
	if err != nil {
		return "", "", err
	}
	return ip, "checkip.dyndns.org", nil
}

// publicIPRe matches the address the checkip service prints.
var publicIPRe = regexp.MustCompile(`Current IP Address:\s*([0-9a-fA-F:.]+)`)

// checkipDyndns asks the checkip service for the address this host presents
// to the internet. It is the one question that cannot be answered locally:
// only an outside observer sees what the outside world sees.
func checkipDyndns(ctx context.Context) (string, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	var lastErr error
	for _, url := range []string{"https://checkip.dyndns.org/", "http://checkip.dyndns.org/"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return "", err
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("healthcheck: %s answered %d", url, resp.StatusCode)
			continue
		}
		if readErr != nil {
			lastErr = readErr
			continue
		}
		match := publicIPRe.FindSubmatch(body)
		if match == nil {
			return "", errors.New("healthcheck: checkip.dyndns.org did not return an address")
		}
		return string(match[1]), nil
	}
	if lastErr == nil {
		lastErr = errors.New("healthcheck: checkip.dyndns.org could not be reached")
	}
	return "", lastErr
}

// reverse reports the reverse-DNS situation of the outbound address: its PTR
// names, whether any of them resolve back to it, and whether one is the
// installation's own hostname.
func (c *Checker) reverse(ctx context.Context, ip, hostname string) Reverse {
	out := Reverse{IP: ip, PTRs: []string{}, Forward: []ForwardEntry{}}
	addr := net.ParseIP(ip)
	if addr == nil {
		out.Notes = append(out.Notes, "The reported address is not a valid IP address.")
		return out
	}

	ptrs, err := c.lookupPTR(ctx, ip)
	if err != nil && !isNoRecords(err) {
		out.Notes = append(out.Notes, fmt.Sprintf("The reverse lookup could not be completed: %v", err))
		return out
	}
	if len(ptrs) == 0 {
		out.Notes = append(out.Notes,
			"No reverse DNS (PTR) record: many receivers refuse mail from an address without one.")
		return out
	}
	out.PTRs = ptrs

	consistent := false
	for _, name := range ptrs {
		if len(out.Forward) >= maxPTRs {
			break
		}
		name = strings.TrimSuffix(name, ".")
		entry := ForwardEntry{Host: name, Addresses: []string{}}
		addrs, err := c.lookupIP(ctx, name)
		if err == nil {
			for _, a := range addrs {
				entry.Addresses = append(entry.Addresses, a)
				if other := net.ParseIP(a); other != nil && other.Equal(addr) {
					consistent = true
				}
			}
		}
		out.Forward = append(out.Forward, entry)
		if hostname != "" && strings.EqualFold(name, strings.TrimSuffix(hostname, ".")) {
			out.MatchesHostname = true
		}
	}
	out.Consistent = consistent
	if !consistent {
		out.Notes = append(out.Notes,
			"No PTR name resolves back to this address: the reverse entry is not consistent (FCrDNS).")
	}
	if hostname != "" && !out.MatchesHostname {
		out.Notes = append(out.Notes, fmt.Sprintf(
			"No PTR name is the installation's hostname (%s).", hostname))
	}
	return out
}

// dnsbl asks every blocklist about the address, all of them at once. A zone
// that answers is listed or not; a zone that times out or fails is an error,
// and an error is never a listing.
func (c *Checker) dnsbl(ctx context.Context, ip string) DNSBLReport {
	zones := c.Zones
	if len(zones) == 0 {
		zones = Zones
	}
	report := DNSBLReport{Results: make([]DNSBLResult, len(zones))}

	addr := net.ParseIP(ip)
	if addr == nil || addr.To4() == nil {
		report.Notes = append(report.Notes,
			"The outbound address is not IPv4; the queried blocklists answer for IPv4 only.")
		return report
	}
	reversed := reverseOctets(addr.To4())

	var wg sync.WaitGroup
	for i, zone := range zones {
		wg.Add(1)
		go func(i int, zone string) {
			defer wg.Done()
			zoneCtx, cancel := context.WithTimeout(ctx, c.queryTimeout())
			defer cancel()
			report.Results[i] = c.checkZone(zoneCtx, zone, reversed)
		}(i, zone)
	}
	wg.Wait()

	for _, res := range report.Results {
		report.Checked++
		if res.Listed {
			report.Listed++
		}
	}
	return report
}

// checkZone asks one blocklist one question, with the reasons it publishes
// when it lists the address.
func (c *Checker) checkZone(ctx context.Context, zone, reversed string) DNSBLResult {
	res := DNSBLResult{Zone: zone}
	query := reversed + "." + zone

	addrs, err := c.lookupIP(ctx, query)
	if err != nil {
		if isNoRecords(err) {
			// Not listed: the blocklist answered, and the answer is nothing.
			return res
		}
		res.Error = timeoutOrError(ctx, err)
		return res
	}
	if len(addrs) == 0 {
		return res
	}
	res.Listed = true
	if listed := net.ParseIP(addrs[0]); listed != nil {
		res.Code = int(listed[len(listed)-1])
	}
	// The reasons are best effort: a zone that lists but does not publish
	// text is still listed, and a failed text query must not undo that.
	if txts, err := c.lookupTXT(ctx, query); err == nil {
		res.Reasons = txts
	}
	return res
}

// timeoutOrError names a context deadline as a timeout and anything else by
// its error, so the Health page can tell the two apart.
func timeoutOrError(ctx context.Context, err error) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "timeout"
	}
	return err.Error()
}

// reverseOctets spells an IPv4 address backwards, the form a DNS blocklist
// query is made of: 203.0.113.7 is asked as 7.113.0.203.zone.
func reverseOctets(ip net.IP) string {
	v4 := ip.To4()
	parts := make([]string, 4)
	for i := range parts {
		parts[i] = fmt.Sprintf("%d", v4[3-i])
	}
	return strings.Join(parts, ".")
}

func (c *Checker) lookupIP(ctx context.Context, host string) ([]string, error) {
	if c.LookupIP != nil {
		return c.LookupIP(ctx, host)
	}
	addrs, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, a.String())
	}
	return out, nil
}

func (c *Checker) lookupTXT(ctx context.Context, host string) ([]string, error) {
	if c.LookupTXT != nil {
		return c.LookupTXT(ctx, host)
	}
	return net.DefaultResolver.LookupTXT(ctx, host)
}

func (c *Checker) lookupPTR(ctx context.Context, ip string) ([]string, error) {
	if c.LookupPTR != nil {
		return c.LookupPTR(ctx, ip)
	}
	return net.DefaultResolver.LookupAddr(ctx, ip)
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

// Poller keeps the health report current. A round runs at start and again
// every interval; the administration endpoint answers from the latest
// completed round instead of asking the blocklists on every visit.
type Poller struct {
	checker  *Checker
	interval time.Duration
	hostname string
	notifier ListingNotifier

	mu      sync.Mutex
	report  Report
	have    bool
	lastTry time.Time
	lastErr string
	// clean remembers the zones the last published round answered
	// definitively, so the next round can tell a transition from a repeat. A
	// zone the round could not answer is absent, and an absent zone is an
	// unknown state: nothing is ever warned about an unknown.
	clean     map[string]bool
	haveClean bool
}

// NewPoller builds a poller. An interval of zero or less keeps the default.
func NewPoller(checker *Checker, interval time.Duration, hostname string, notifier ListingNotifier) *Poller {
	if interval <= 0 {
		interval = defaultInterval
	}
	return &Poller{checker: checker, interval: interval, hostname: hostname, notifier: notifier}
}

// Start runs the first round immediately and then one every interval, until
// ctx is done. It never blocks the caller: the endpoint answers from the
// cache, and the first round is the slow one.
func (p *Poller) Start(ctx context.Context) {
	go p.loop(ctx)
}

// SetNotifier installs the warning recipient after construction, for a caller
// that builds the poller before the thing that warns exists.
func (p *Poller) SetNotifier(n ListingNotifier) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.notifier = n
}

func (p *Poller) loop(ctx context.Context) {
	p.runOnce(ctx)
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.runOnce(ctx)
		}
	}
}

// RunOnce runs one round synchronously and publishes it. It exists for the
// tests and for a caller that wants a round now; the poller's loop is the
// usual driver.
func (p *Poller) RunOnce(ctx context.Context) {
	p.runOnce(ctx)
}

func (p *Poller) runOnce(ctx context.Context) {
	roundCtx, cancel := context.WithTimeout(ctx, roundTimeout)
	defer cancel()

	report, err := p.checker.Check(roundCtx, p.hostname)

	p.mu.Lock()
	p.lastTry = time.Now()
	if err != nil {
		// A failed round keeps the previous report: an outage of the check is
		// not an outage of the mail, and the last good answer is still the
		// best one on file.
		p.lastErr = err.Error()
		p.mu.Unlock()
		return
	}
	p.lastErr = ""

	// A transition is clean-then-listed between two published rounds. A cold
	// start has no previous state, and a zone the previous round could not
	// answer is unknown: neither is warned about.
	var newly []ListedZone
	if p.haveClean {
		for _, res := range report.DNSBL.Results {
			if res.Listed && p.clean[res.Zone] {
				newly = append(newly, ListedZone{Zone: res.Zone, Code: res.Code, Reasons: res.Reasons})
			}
		}
	}
	clean := make(map[string]bool, len(report.DNSBL.Results))
	for _, res := range report.DNSBL.Results {
		if res.Error == "" {
			clean[res.Zone] = !res.Listed
		}
	}
	p.report = report
	p.have = true
	p.clean = clean
	p.haveClean = true
	notifier := p.notifier
	p.mu.Unlock()

	if len(newly) > 0 && notifier != nil {
		notifier.NotifyListing(ctx, ListingAlert{
			IP:         report.IP,
			DetectedAt: report.CheckedAt,
			Zones:      newly,
		})
	}
}

// Status answers what the administration endpoint serves: the latest
// completed round, the last attempt and whether it failed.
func (p *Poller) Status() Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	status := Status{
		Ready:           p.have,
		LastAttempt:     p.lastTry,
		LastError:       p.lastErr,
		IntervalSeconds: int(p.interval.Seconds()),
	}
	if p.have {
		report := p.report
		status.Report = &report
	}
	return status
}
