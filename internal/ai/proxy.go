package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/internal/store"
)

// The personal mode's endpoint lives in the browser, and the browser asks this
// server to forward each completion to it. That makes the server an HTTP client
// to an address its users name — the shape of an SSRF problem — so the
// forwarding is bounded three ways, and all three are here rather than spread
// across the handler:
//
//   - the destination allowlist: a deployment table of hostnames and CIDRs,
//     seeded with the major providers and extended by administrators;
//   - the address guards: the loopback and link-local addresses — the server's
//     own machine and the cloud metadata addresses — are never destinations,
//     whatever the table says, and the check runs at dial time on the address
//     the name actually resolved to;
//   - the request shape: one chat completion, in the OpenAI or the Anthropic
//     dialect, to the completion path of the configured endpoint, with nothing
//     of the caller's own headers riding along.
//
// The key travels with each forwarded request and is used for it alone: it is
// never stored, never logged, and never sent anywhere but the endpoint it
// belongs to.

// ProxyTimeout bounds one forwarded completion, stream included. The bound is
// the one a slow self-hosted model gets: reasoning over a long prompt takes
// its time, and an answer that has not started by then is not coming.
const ProxyTimeout = 5 * time.Minute

// ErrProxyBlocked is the address guard's refusal: the address is one the proxy
// never reaches, whatever the allowlist says.
var ErrProxyBlocked = errors.New("ai: the provider address is not reachable through the proxy")

// ErrProxyNotAllowed is the allowlist's refusal: the address is not on the
// deployment's allowed list. An administrator adds it — or the network it
// lives in — from the administration pages.
var ErrProxyNotAllowed = errors.New("ai: the provider address is not on the deployment's allowed provider hosts")

// blockedProxyIP reports whether an address is one the proxy never dials: the
// server's own machine (loopback), the cloud metadata and local-link space
// (link-local), the unspecified address, and multicast. The allowlist cannot
// open these: they are not destinations a mail server proxies to, and the
// metadata address is a credential thief one request away.
func blockedProxyIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast()
}

// blockedNetworks are the ranges blockedProxyIP covers, as networks, for the
// entry validation that refuses a CIDR entirely inside one of them: an entry
// that could never serve is refused at the door rather than discovered at the
// dial.
var blockedNetworks = func() []*net.IPNet {
	_, l, _ := net.ParseCIDR("127.0.0.0/8")
	_, l6, _ := net.ParseCIDR("::1/128")
	_, ll, _ := net.ParseCIDR("169.254.0.0/16")
	_, ll6, _ := net.ParseCIDR("fe80::/10")
	_, m, _ := net.ParseCIDR("224.0.0.0/4")
	_, m6, _ := net.ParseCIDR("ff00::/8")
	return []*net.IPNet{l, l6, ll, ll6, m, m6}
}()

func containedInBlocked(ipnet *net.IPNet) bool {
	for _, b := range blockedNetworks {
		// Same family and width, or wider: the blocked network then holds the
		// entry's whole range.
		bOnes, bBits := b.Mask.Size()
		eOnes, eBits := ipnet.Mask.Size()
		if b.Contains(ipnet.IP) && bBits == eBits && bOnes <= eOnes {
			return true
		}
	}
	return false
}

// --- the allowed destinations ---------------------------------------------------

// ProxyHosts is the deployment's allowlist of provider destinations: a table
// of hostnames and CIDRs, server-global, seeded with the major providers and
// extended by administrators. It is read on every forwarded request, so an
// administrator's change takes effect with the next one.
type ProxyHosts struct {
	db *sqlx.DB
}

func NewProxyHosts(db *sqlx.DB) *ProxyHosts { return &ProxyHosts{db: db} }

// ProxyHostEntry is one allowed destination as the administration sees it.
type ProxyHostEntry struct {
	ID        int64     `json:"id" db:"id"`
	Entry     string    `json:"entry" db:"entry"`
	CreatedAt time.Time `json:"created_at" db:"created_at"`
}

func (s *ProxyHosts) List(ctx context.Context) ([]ProxyHostEntry, error) {
	entries := []ProxyHostEntry{}
	if err := s.db.SelectContext(ctx, &entries,
		`SELECT id, entry, created_at FROM ai_proxy_hosts ORDER BY entry`); err != nil {
		return nil, err
	}
	return entries, nil
}

// Allowlist loads the entries into the matcher one forwarded request is judged
// by.
func (s *ProxyHosts) Allowlist(ctx context.Context) (*ProxyAllowlist, error) {
	entries, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	return buildProxyAllowlist(entries), nil
}

// Add validates an entry and allows it. Adding one that is already allowed is
// not an error: the table says so once.
func (s *ProxyHosts) Add(ctx context.Context, entry string) (*ProxyHostEntry, error) {
	canonical, err := canonicalProxyHostEntry(entry)
	if err != nil {
		return nil, err
	}
	var out ProxyHostEntry
	err = s.db.QueryRowxContext(ctx, `
		INSERT INTO ai_proxy_hosts (entry) VALUES ($1)
		ON CONFLICT (entry) DO UPDATE SET entry = EXCLUDED.entry
		RETURNING id, entry, created_at`, canonical).StructScan(&out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// Remove withdraws one allowed destination.
func (s *ProxyHosts) Remove(ctx context.Context, id int64) error {
	tag, err := s.db.ExecContext(ctx, `DELETE FROM ai_proxy_hosts WHERE id = $1`, id)
	if err != nil {
		return err
	}
	n, err := tag.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return store.ErrNotFound
	}
	return nil
}

var hostnameRE = regexp.MustCompile(
	`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

// canonicalProxyHostEntry validates one allowlist entry and returns it in the
// form the table stores: a lowercased hostname, a normalized IP literal, or a
// canonical CIDR. Everything else is refused — a port, a path or a scheme
// would not name an address, and an address the proxy never reaches has no
// business being offered as reachable.
func canonicalProxyHostEntry(entry string) (string, error) {
	e := strings.TrimSpace(entry)
	if e == "" {
		return "", fmt.Errorf("%w: an entry is required", ErrInvalid)
	}
	if strings.ContainsAny(e, " \t") {
		return "", fmt.Errorf("%w: an entry is a single host or network", ErrInvalid)
	}
	if strings.Contains(e, "/") {
		_, ipnet, err := net.ParseCIDR(e)
		if err != nil {
			return "", fmt.Errorf("%w: %q is not a host or a network", ErrInvalid, entry)
		}
		if containedInBlocked(ipnet) {
			return "", fmt.Errorf("%w: %q names addresses the proxy never reaches", ErrInvalid, entry)
		}
		return ipnet.String(), nil
	}
	if ip := net.ParseIP(e); ip != nil {
		if blockedProxyIP(ip) {
			return "", fmt.Errorf("%w: %q names addresses the proxy never reaches", ErrInvalid, entry)
		}
		return ip.String(), nil
	}
	h := strings.ToLower(strings.TrimSuffix(e, "."))
	if len(h) > 253 || !hostnameRE.MatchString(h) {
		return "", fmt.Errorf("%w: %q is not a host or a network", ErrInvalid, entry)
	}
	return h, nil
}

// ProxyAllowlist is the matcher built from the table's entries: exact hosts
// and IP literals, and the networks that contain them.
type ProxyAllowlist struct {
	hosts map[string]struct{}
	nets  []*net.IPNet
}

func buildProxyAllowlist(entries []ProxyHostEntry) *ProxyAllowlist {
	a := &ProxyAllowlist{hosts: make(map[string]struct{}, len(entries))}
	for _, e := range entries {
		if strings.Contains(e.Entry, "/") {
			if _, n, err := net.ParseCIDR(e.Entry); err == nil {
				a.nets = append(a.nets, n)
			}
			continue
		}
		a.hosts[strings.ToLower(e.Entry)] = struct{}{}
	}
	return a
}

// allowsHost reports whether a URL's host is named exactly by an entry. An
// address literal is judged on its own; a hostname that no entry names is not
// yet refused — the address it resolves to is judged at the dial, and may fall
// inside an allowed network.
func (a *ProxyAllowlist) allowsHost(host string) bool {
	_, ok := a.hosts[strings.ToLower(host)]
	return ok
}

// allowsIP reports whether an address an entry allows: inside one of the
// networks, or named exactly.
func (a *ProxyAllowlist) allowsIP(ip net.IP) bool {
	for _, n := range a.nets {
		if n.Contains(ip) {
			return true
		}
	}
	_, ok := a.hosts[ip.String()]
	return ok
}

// --- the forwarded request --------------------------------------------------------

// ProxySettings is one completion the browser asks the server to forward: the
// endpoint it configured, the key for it, and the request in the provider's
// dialect. The settings travel with the request; the server stores none of
// them.
type ProxySettings struct {
	Provider string
	BaseURL  string
	APIKey   string
	Body     json.RawMessage
}

// ProxyHeaders returns the headers the forwarded request carries and nothing
// else: the provider's own authentication, and for Anthropic the API version
// it insists on. Nothing of the caller's headers rides along — no cookies, no
// session token, no hop-by-hop fields.
func ProxyHeaders(provider, apiKey string) map[string]string {
	h := map[string]string{}
	switch provider {
	case ProviderAnthropic:
		h["x-api-key"] = apiKey
		h["anthropic-version"] = anthropicVersion
	case ProviderOpenAI:
		// The key rides only when there is one: a self-hosted OpenAI-compatible
		// server on a private network answers without one.
		if apiKey != "" {
			h["Authorization"] = "Bearer " + apiKey
		}
	}
	return h
}

// ValidateProviderBaseURL validates an optional provider base URL. An empty
// value means the provider's default endpoint and is valid. The address must
// be an http(s) URL without credentials, query or fragment, and a literal
// address must not be one the proxy never reaches. A hostname is judged at
// dial time on the address it resolves to.
func ValidateProviderBaseURL(base string) error {
	base = strings.TrimSpace(base)
	if base == "" {
		return nil
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: the endpoint address is not a URL", ErrInvalid)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%w: the endpoint must be http or https", ErrInvalid)
	}
	if u.User != nil {
		return fmt.Errorf("%w: the endpoint address carries credentials", ErrInvalid)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%w: the endpoint address carries a query or a fragment", ErrInvalid)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%w: the endpoint address is not a URL", ErrInvalid)
	}
	if ip := net.ParseIP(host); ip != nil && blockedProxyIP(ip) {
		return fmt.Errorf("%w: %q names addresses the proxy never reaches", ErrInvalid, host)
	}
	return nil
}

// ProxyTarget validates a proxy request and returns the URL to POST its body
// to. The validation is the request-shape bound: the provider must be one the
// API knows, the endpoint an http(s) address without credentials or query,
// the body a completion — a model, messages, and for Anthropic the max_tokens
// the API requires — and the URL the completion path of the endpoint, cleaned
// of anything that would walk it elsewhere.
func ProxyTarget(s ProxySettings, allow *ProxyAllowlist) (string, error) {
	switch s.Provider {
	case ProviderOpenAI, ProviderAnthropic:
	default:
		return "", fmt.Errorf("%w: the provider must be openai or anthropic", ErrInvalid)
	}

	base := strings.TrimSpace(s.BaseURL)
	if base == "" {
		return "", fmt.Errorf("%w: an endpoint address is required", ErrInvalid)
	}
	if err := ValidateProviderBaseURL(base); err != nil {
		return "", err
	}
	u, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("%w: the endpoint address is not a URL", ErrInvalid)
	}

	// The allowlist, at the door where it can say so cleanly. A name no entry
	// carries is judged on the address it resolves to, at the dial; an address
	// literal no entry carries is refused here.
	host := u.Hostname()
	if !allow.allowsHost(host) {
		if ip := net.ParseIP(host); ip != nil && !allow.allowsIP(ip) {
			return "", ErrProxyNotAllowed
		}
	}

	// The request must be a completion: the shape both dialects are built on.
	var req map[string]json.RawMessage
	if len(s.Body) == 0 || json.Unmarshal(s.Body, &req) != nil {
		return "", fmt.Errorf("%w: the request is not a JSON object", ErrInvalid)
	}
	var model string
	if err := json.Unmarshal(req["model"], &model); err != nil || strings.TrimSpace(model) == "" {
		return "", fmt.Errorf("%w: the request names no model", ErrInvalid)
	}
	var messages []json.RawMessage
	if err := json.Unmarshal(req["messages"], &messages); err != nil || len(messages) == 0 {
		return "", fmt.Errorf("%w: the request carries no messages", ErrInvalid)
	}
	if s.Provider == ProviderAnthropic {
		var maxTokens float64
		if err := json.Unmarshal(req["max_tokens"], &maxTokens); err != nil || maxTokens <= 0 {
			return "", fmt.Errorf("%w: the Anthropic API requires max_tokens", ErrInvalid)
		}
		if strings.TrimSpace(s.APIKey) == "" {
			return "", fmt.Errorf("%w: the Anthropic API needs a key", ErrInvalid)
		}
	}

	// The URL: the dialect's completion endpoint, joined as the provider
	// clients join it, then cleaned so a base carrying dot segments cannot
	// walk the request off the completion it was meant to be — and required to
	// still end at the completion path after the cleaning.
	var target, suffix string
	if s.Provider == ProviderOpenAI {
		target, suffix = openAIEndpoint(base), "/chat/completions"
	} else {
		target, suffix = anthropicEndpoint(base), "/messages"
	}
	tu, err := url.Parse(target)
	if err != nil {
		return "", fmt.Errorf("%w: the endpoint address is not a URL", ErrInvalid)
	}
	tu.Path = path.Clean(tu.Path)
	if !strings.HasSuffix(tu.Path, suffix) {
		return "", fmt.Errorf("%w: the endpoint address is not a completion endpoint", ErrInvalid)
	}
	return tu.String(), nil
}

// --- the guarded client ------------------------------------------------------------

// proxyAllowlistKey carries the deployment's allowlist to the dial: the client
// is shared across requests, and the list one request is judged by belongs to
// that request.
type proxyAllowlistKey struct{}

// WithProxyAllowlist binds the allowlist to the context the forwarded request
// is made with.
func WithProxyAllowlist(ctx context.Context, allow *ProxyAllowlist) context.Context {
	return context.WithValue(ctx, proxyAllowlistKey{}, allow)
}

// httpClientKey carries the guarded client a provider request must use when
// the caller has one. Provider clients fall back to http.DefaultClient for
// direct package use and for the trusted deployment-wide endpoint.
type httpClientKey struct{}

// WithHTTPClient binds the HTTP client a provider request uses.
func WithHTTPClient(ctx context.Context, client *http.Client) context.Context {
	return context.WithValue(ctx, httpClientKey{}, client)
}

func httpClientFor(ctx context.Context) *http.Client {
	if client, ok := ctx.Value(httpClientKey{}).(*http.Client); ok && client != nil {
		return client
	}
	return http.DefaultClient
}

// dialerTimeout bounds one dial: an address that does not answer within it is
// not a slow endpoint, it is an unreachable one.
const dialerTimeout = 15 * time.Second

// guardedDialContext is the proxy's dial: the name is resolved here, the
// addresses it resolves to are judged here — the blocked ranges never, the
// allowlist's networks and hosts only — and the connection is made to an
// allowed address. Judging at dial time is what keeps a name that resolves
// differently from last time from reaching anywhere.
func guardedDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	allow, _ := ctx.Value(proxyAllowlistKey{}).(*ProxyAllowlist)
	if allow == nil {
		// A forward without the deployment's list is a bug, not a permission.
		return nil, ErrProxyNotAllowed
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, fmt.Errorf("ai: the provider address could not be resolved: %w", err)
	}
	hostAllowed := allow.allowsHost(host)
	var allowed []string
	var refusal error
	for _, a := range ips {
		ip := net.IP(a.AsSlice())
		if blockedProxyIP(ip) {
			refusal = ErrProxyBlocked
			continue
		}
		if !hostAllowed && !allow.allowsIP(ip) {
			refusal = ErrProxyNotAllowed
			continue
		}
		allowed = append(allowed, ip.String())
	}
	if len(allowed) == 0 {
		if refusal == nil {
			refusal = ErrProxyNotAllowed
		}
		return nil, refusal
	}
	dialer := &net.Dialer{Timeout: dialerTimeout}
	var lastErr error
	for _, a := range allowed {
		conn, derr := dialer.DialContext(ctx, network, net.JoinHostPort(a, port))
		if derr == nil {
			return conn, nil
		}
		lastErr = derr
	}
	return nil, lastErr
}

// NewProxyClient returns the client the proxy forwards with: the guarded dial,
// no redirects followed — a redirect is how an allowed address becomes a
// forbidden one — and no client-wide timeout, because each request's context
// carries the bound (ProxyTimeout) and the allowlist it is judged by.
func NewProxyClient() *http.Client {
	return &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			DialContext:           guardedDialContext,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 120 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
			MaxIdleConns:          32,
			MaxIdleConnsPerHost:   8,
			IdleConnTimeout:       90 * time.Second,
		},
	}
}
