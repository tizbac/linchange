// Package config loads and validates the linchange server configuration.
//
// Configuration is a single YAML document supplied on the command line. Every
// value can be overridden with ${VAR} environment interpolation so that
// secrets need not be committed to the file. A configuration that fails to
// load or validate is a fatal startup error: the server never runs on
// partially-applied defaults.
package config

import "time"

// Config is the root configuration document.
type Config struct {
	Server   Server    `yaml:"server"`
	Database Database  `yaml:"database"`
	Listener Listeners `yaml:"listeners"`
	TLS      TLS       `yaml:"tls"`
	Auth     Auth      `yaml:"auth"`
	LDAP     LDAP      `yaml:"ldap"`
	Mail     Mail      `yaml:"mail"`
	Exchange Exchange  `yaml:"exchange"`
	Calendar Calendar  `yaml:"calendar"`
	Meetings Meetings  `yaml:"meetings"`
	WebRTC   WebRTC    `yaml:"webrtc"`
	Health   Health    `yaml:"health"`
	Web      Web       `yaml:"web"`
	Files    Files     `yaml:"files"`
	AI       AI        `yaml:"ai"`
	Log      Log       `yaml:"logging"`
	// XMPP is the built-in chat server the web chat, the meetings rooms and
	// external XMPP clients speak to.
	XMPP XMPP `yaml:"xmpp"`
	// Cluster names this instance's place in a multi-instance deployment and
	// the other members it syncs with. A deployment that names no members is
	// a single node: the framework stays completely inert.
	Cluster Cluster `yaml:"cluster"`
}

// AI configures the mail assistant and the embeddings index.
//
// The assistant has two layers: an organization's own configuration, written
// by its administrators, and the server-wide endpoint below, which governs
// every account whose organization has configured nothing. A user who holds
// their own key in their browser is above both — that key never reaches the
// server — but on the server the organization wins over the deployment.
//
// The embeddings index is the server's semantic search: message headers and
// bodies, and drive files, are embedded and stored as vectors, and the AI
// search toggle retrieves by meaning instead of by words. It is off by
// default and needs PostgreSQL with the pgvector extension.
type AI struct {
	// Assistant is the server-wide endpoint. It is used when the account's
	// organization has no configuration of its own, or its configuration is
	// disabled. An empty Provider disables the server-wide layer.
	Assistant AssistantEndpoint `yaml:"assistant"`

	// Embeddings selects where the embeddings come from, and is one of:
	//
	//   off      — the index is not built and AI search is unavailable.
	//   builtin  — the linchange-ai service on this host: a llama.cpp server
	//              running the embeddinggemma model, started by its own
	//              systemd unit, so a crash restarts it without this server
	//              noticing and the index resumes where it left off.
	//   http(s)://… — an OpenAI-compatible embeddings endpoint, a remote
	//              llama.cpp server or a gateway of your choice.
	Embeddings string `yaml:"embeddings"`

	// EmbeddingURL overrides the address the builtin service listens on. It
	// is only read in builtin mode, and defaults to the linchange-ai unit's
	// own port.
	EmbeddingURL string `yaml:"embedding_url"`

	// EmbeddingAPIKey authenticates against the endpoint in url mode. The
	// builtin service needs no key.
	EmbeddingAPIKey string `yaml:"embedding_api_key"`

	// EmbeddingModel is the model name sent to the endpoint. It is the
	// organization's to override per organization; this is the deployment's
	// default.
	EmbeddingModel string `yaml:"embedding_model"`

	// EmbeddingDimensions is the vector width the index stores. It must match
	// the model: embeddinggemma-2 produces 768. Changing it means rebuilding
	// the index, which the administration page reports until it happens.
	EmbeddingDimensions int `yaml:"embedding_dimensions"`

	// EmbeddingContextTokens is the model's context window, in tokens: the
	// text longer than one window is split into partially overlapping chunks
	// and their vectors averaged. embeddinggemma-2 embeds 8192; the estimate
	// is three characters a token, on the safe side, so a window is never
	// overflowed.
	EmbeddingContextTokens int `yaml:"embedding_context_tokens"`
}

// AssistantEndpoint is one OpenAI-compatible or Anthropic endpoint: the
// provider, the base URL, the model and the key. The same shape an
// organization's administrators write, at the deployment's scale.
type AssistantEndpoint struct {
	Provider string `yaml:"provider"`
	BaseURL  string `yaml:"base_url"`
	Model    string `yaml:"model"`
	APIKey   string `yaml:"api_key"`
}

// Health configures the outbound health poller behind the administration
// Health page: the address the internet sees for this installation, its
// reverse DNS entry, and the blocklists that judge it.
type Health struct {
	// DNSBLInterval is how often a health round runs: the blocklists and the
	// rest of the report are re-asked on that schedule, and the Health page
	// answers from the latest completed round instead of asking on every
	// visit. Zero or less keeps the default of thirty minutes.
	DNSBLInterval time.Duration `yaml:"dnsbl_interval"`
	// RelayOutboundIP is the address receiving servers see when this
	// installation sends through an external relay or antispam service. The
	// blocklist and reverse-DNS checks belong on that address, not on the
	// egress this host presents: an address literal is checked as it stands,
	// a hostname is resolved when the round runs. Empty checks the host's own
	// egress address, which is what checkip.dyndns.org reports.
	RelayOutboundIP string `yaml:"relay_outbound_ip"`
}

// Files configures the document drive: upload limits and the external craft
// apps a document may be opened with.
type Files struct {
	// MaxUploadBytes bounds one file. Zero keeps the built-in 100 MiB.
	MaxUploadBytes int64 `yaml:"max_upload_bytes"`
	// VersionSmallMaxBytes and VersionSmallKeep control how many replaced
	// versions of a file below the small size threshold are kept. The default
	// is 32 versions for files below 5 MiB.
	VersionSmallMaxBytes int64 `yaml:"version_small_max_bytes"`
	VersionSmallKeep     int   `yaml:"version_small_keep"`
	// VersionMediumMaxBytes and VersionMediumKeep apply to files below the
	// medium threshold. The default is 4 versions for files below 20 MiB.
	VersionMediumMaxBytes int64 `yaml:"version_medium_max_bytes"`
	VersionMediumKeep     int   `yaml:"version_medium_keep"`
	// VersionCoalesceSeconds is the window in which a replaced version
	// overwrites the previous one instead of adding another. Saves closer
	// together than this collapse into a single version. Zero keeps the
	// built-in 600 (ten minutes).
	VersionCoalesceSeconds int `yaml:"version_coalesce_seconds"`
	// TrashRetainDays is how long a deleted item stays in the trash before it
	// is permanently removed. The default is 30 days.
	TrashRetainDays int `yaml:"trash_retain_days"`
	// Craft is the set of external editors a file can be opened with.
	Craft Craft `yaml:"craft"`
}

// XMPP configures the built-in XMPP server.
type XMPP struct {
	// Domain is the deployment's XMPP domain. User JIDs are their mail
	// addresses; rooms live under conference.<domain>.
	Domain string `yaml:"domain"`
	// Listen is the TCP address client-to-client connections are accepted on,
	// for example :5222. Empty disables the TCP listener; browser clients use
	// the WebSocket path below either way.
	Listen string `yaml:"listen"`
	// TLSCert and TLSKey are the PEM files certifying the TCP listener.
	// Without them the listener speaks plaintext and must stay on a private
	// network.
	TLSCert string `yaml:"tls_cert"`
	TLSKey  string `yaml:"tls_key"`
	// WebSocketPath is the HTTP path browser clients upgrade on. The default
	// is /xmpp/websocket.
	WebSocketPath string `yaml:"websocket_path"`
}

// Cluster configures the inter-instance sync framework.
type Cluster struct {
	// Node is this instance's name in the cluster. Empty uses the hostname.
	Node string `yaml:"node"`
	// Secret is the static cluster key: member-to-member links are
	// authenticated and encrypted with it (HKDF-SHA256 into AES-256-GCM, HMAC
	// over the envelope). Every member of a deployment sets the same one.
	// Members may be configured without it only on a trusted private network,
	// which the framework refuses.
	Secret string `yaml:"secret"`
	// Members are the other instances of the cluster. Each is notified
	// directly when an event is published; the database event table is the
	// durable backbone that catches a member up when a direct notification
	// was lost.
	Members []ClusterMember `yaml:"members"`
}

// ClusterMember is one other instance.
type ClusterMember struct {
	ID  string `yaml:"id"`
	URL string `yaml:"url"`
}

// Craft holds the base URLs of the StoryTold craft apps. A file is opened with
// one by handing the app the file's download URL; a URL left empty means that
// app is not configured for this deployment.
type Craft struct {
	WordCraftURL     string `yaml:"wordcraft_url"`
	GridCraftURL     string `yaml:"gridcraft_url"`
	CADCraftURL      string `yaml:"cadcraft_url"`
	DeckCraftURL     string `yaml:"deckcraft_url"`
	PdfCraftURL      string `yaml:"pdfcraft_url"`
	PhotoCraftURL    string `yaml:"photocraft_url"`
	VectorCraftURL   string `yaml:"vectorcraft_url"`
	FilmCraftURL     string `yaml:"filmcraft_url"`
	LightCraftURL    string `yaml:"lightcraft_url"`
	EffectCraftURL   string `yaml:"effectcraft_url"`
	DesignCraftURL   string `yaml:"designcraft_url"`
	FigCraftURL      string `yaml:"figcraft_url"`
	TextureCraftURL  string `yaml:"texturecraft_url"`
	MaterialCraftURL string `yaml:"materialcraft_url"`
	SoundCraftURL    string `yaml:"soundcraft_url"`
	CraftAnythingURL string `yaml:"craft_anything_url"`
	SolidCraftURL    string `yaml:"solidcraft_url"`
	ScadCraftURL     string `yaml:"scadcraft_url"`
	MathCraftURL     string `yaml:"mathcraft_url"`
	ElectCraftURL    string `yaml:"electcraft_url"`
	LatexCraftURL    string `yaml:"latexcraft_url"`
	FieldCraftURL    string `yaml:"fieldcraft_url"`
	CamCraftURL      string `yaml:"camcraft_url"`
	LayoutCraftURL   string `yaml:"layoutcraft_url"`
	// OpenPcbURL is the address of the OpenPCB sidecar service (its web build,
	// run separately); empty disables the OpenPCB craft app.
	OpenPcbURL  string `yaml:"openpcb_url"`
	MarkTextURL string `yaml:"marktext_url"`
	BlenderURL  string `yaml:"blender_url"`
}

// Web holds presentation defaults for the browser UI.
type Web struct {
	// Theme is the deployment-wide default: light, dark, system, or
	// custom:<uid> naming an uploaded theme. A user's own choice wins, then
	// their organization's, and only then this value.
	Theme string `yaml:"theme"`
}

// Server holds identity and filesystem settings shared by every subsystem.
type Server struct {
	// Hostname is the name this server announces in SMTP HELO/EHLO responses
	// and uses in Received headers and DKIM checks. It should have a matching
	// DNS A record pointing at PublicIP.
	Hostname string `yaml:"hostname"`
	// PublicIP is the externally visible address of the host, used to
	// advertise the correct EHLO name and to detect connections arriving on
	// the wrong interface.
	PublicIP string `yaml:"public_ip"`
	// DataDir holds the message blob store, DKIM key material, TLS state and
	// any other on-disk state.
	DataDir string `yaml:"data_dir"`
	// TrustedProxies are CIDR ranges of reverse proxies in front of the HTTP
	// listener. X-Forwarded-For is honoured only from these ranges.
	TrustedProxies []string `yaml:"trusted_proxies"`
	// Production turns on deployment-hardening checks, such as refusing
	// plaintext mail protocols on non-loopback interfaces.
	Production bool `yaml:"production"`
	// HTTPBehindTLSProxy says a private TLS-terminating reverse proxy sits in
	// front of the plain HTTP listener. It is only valid together with
	// trusted_proxies.
	HTTPBehindTLSProxy bool `yaml:"http_behind_tls_proxy"`
}

// Database describes the PostgreSQL connection and pool.
type Database struct {
	// URL is a libpq/pgx connection string. It is the only mandatory value in
	// the entire document.
	URL string `yaml:"url"`
	// MaxOpen bounds the connection pool.
	MaxOpen int `yaml:"max_open"`
	// MaxIdle bounds idle connections in the pool.
	MaxIdle int `yaml:"max_idle"`
	// MaxLifetime recycles connections to spread server-side load.
	MaxLifetime time.Duration `yaml:"max_lifetime"`
	// ConnectTimeout bounds the initial connection and each dial.
	ConnectTimeout time.Duration `yaml:"connect_timeout"`
	// AutoMigrate applies pending embedded migrations at startup.
	AutoMigrate bool `yaml:"auto_migrate"`
}

// Addr is an optional listener address. A zero Addr disables the listener
// entirely, which is how a deployment runs, for example, IMAP behind a proxy
// while still exposing SMTP.
type Addr struct {
	Addr string `yaml:"addr"`
}

// Enabled reports whether this listener should be started.
func (a Addr) Enabled() bool { return a.Addr != "" }

// Listeners enumerates every network listener the server may start.
type Listeners struct {
	SMTPLoopback        Addr  `yaml:"smtp_loopback"`
	SMTPInbound         Addr  `yaml:"smtp_inbound"`
	SMTPSubmission      Addr  `yaml:"smtp_submission"`
	SMTPSubmissionTLS   Addr  `yaml:"smtp_submission_tls"`
	IMAP                Addr  `yaml:"imap"`
	IMAPS               Addr  `yaml:"imaps"`
	POP3                Addr  `yaml:"pop3"`
	POP3S               Addr  `yaml:"pop3s"`
	LMTP                Addr  `yaml:"lmtp"`
	HTTP                Addr  `yaml:"http"`
	HTTPS               Addr  `yaml:"https"`
	SMTPInboundMaxBytes int64 `yaml:"smtp_inbound_max_bytes"`
}

// TLS configures transport security. Exactly one of the static file pair or
// the ACME block is used; see Validate.
type TLS struct {
	CertFile string `yaml:"cert_file"`
	KeyFile  string `yaml:"key_file"`
	// RedirectHTTP makes the plain HTTP listener answer every request with a
	// permanent redirect to the same URL on HTTPS, so clients that guess
	// http:// end up where they meant to go. ACME HTTP-01 challenges are
	// still served on HTTP: without them no certificate could ever be
	// issued. Defaults to on; set to false to keep serving plain HTTP.
	RedirectHTTP bool `yaml:"redirect_http"`
	ACME         ACME `yaml:"acme"`
}

// ACME enables automatic certificate issuance.
type ACME struct {
	Enabled  bool     `yaml:"enabled"`
	Email    string   `yaml:"email"`
	Domains  []string `yaml:"domains"`
	CacheDir string   `yaml:"cache_dir"`
}

// Auth covers every credential and session policy.
type Auth struct {
	Local LocalAuth `yaml:"local"`
	// AllowMainPassword lets the account's main password sign in to IMAP, POP3,
	// SMTP submission, CalDAV, CardDAV, EWS, EAS and MAPI. It is off by
	// default: clients use an application password made from the account page,
	// so a computer that is lost or compromised does not expose the password
	// that can change the account. The web sign-in always uses the main
	// password, with the second factor when one is enrolled.
	AllowMainPassword bool `yaml:"allow_main_password"`
	// EncryptionKey protects second-factor secrets at rest. It is separate
	// from the DKIM key on purpose: those have nothing to do with each other,
	// and sharing one key would mean rotating the DKIM key invalidates every
	// enrolled second factor, or the reverse.
	EncryptionKey string    `yaml:"encryption_key"`
	JWT           JWTAuth   `yaml:"jwt"`
	TOTP          TOTPAuth  `yaml:"totp"`
	Reset         ResetAuth `yaml:"reset_password"`
	Lockout       Lockout   `yaml:"lockout"`
	// ProtocolLockout throttles failed logins on the non-browser protocols:
	// IMAP, POP3, SMTP submission, CalDAV, CardDAV, EWS, EAS and MAPI. It is
	// separate from Lockout because those clients cannot present a second
	// factor and the operator may want a different threshold.
	ProtocolLockout LockoutScope  `yaml:"protocol_lockout"`
	Challenge       Challenge     `yaml:"challenge"`
	Session         SessionPolicy `yaml:"session"`
	Impersonation   Impersonation `yaml:"impersonation"`
}

// LocalAuth configures stored credentials for local users.
type LocalAuth struct {
	Argon2 Argon2Params `yaml:"argon2"`
	// MinPasswordLength is enforced on every password write.
	MinPasswordLength int `yaml:"min_password_length"`
}

// Argon2Params holds the argon2id cost parameters. The defaults follow the
// OWASP password storage recommendation.
type Argon2Params struct {
	MemoryKib   uint32 `yaml:"memory_kib"`
	Iterations  uint32 `yaml:"iterations"`
	Parallelism uint8  `yaml:"parallelism"`
	SaltLength  uint32 `yaml:"salt_len"`
	KeyLength   uint32 `yaml:"key_len"`
}

// JWTAuth configures the access and refresh tokens used by the web UI and the
// Exchange endpoints.
type JWTAuth struct {
	// Secret signs access tokens. Must be supplied explicitly; a generated
	// value would invalidate every session on restart.
	Secret     string        `yaml:"secret"`
	Issuer     string        `yaml:"issuer"`
	AccessTTL  time.Duration `yaml:"access_ttl"`
	RefreshTTL time.Duration `yaml:"refresh_ttl"`
}

// TOTPAuth configures optional two-factor authentication. TOTP secrets are
// held locally for every user including LDAP users, because the directory does
// not provide them.
type TOTPAuth struct {
	Enabled bool   `yaml:"enabled"`
	Issuer  string `yaml:"issuer"`
	// Window is the number of periods either side of the current one that
	// also verify, to tolerate clock skew.
	Window        uint `yaml:"window"`
	RecoveryCodes int  `yaml:"recovery_codes"`
}

// ResetAuth configures self-service password reset. Available to local users
// only; an LDAP user's password is changed in the directory.
type ResetAuth struct {
	Enabled  bool          `yaml:"enabled"`
	TokenTTL time.Duration `yaml:"token_ttl"`
}

// Lockout throttles repeated authentication failures.
//
// Both scopes are enforced together, because either one alone leaves an obvious
// way through. A per-account limit cannot see one host spraying many accounts;
// a per-IP limit cannot see a slow guess at one account from many hosts.
type Lockout struct {
	Account LockoutScope `yaml:"account"`
	IP      LockoutScope `yaml:"ip"`
}

// LockoutScope is the threshold set for one scope.
type LockoutScope struct {
	// MaxAttempts is how many failures are tolerated inside Window before the
	// subject is locked. Zero or less disables this scope, and a disabled scope
	// records nothing at all.
	MaxAttempts int `yaml:"max_attempts"`
	// Window is the period a run of failures covers. A failure arriving after
	// this has elapsed starts a new run rather than joining the current one.
	Window time.Duration `yaml:"window"`
	// Duration is how long a lock lasts once the threshold is reached.
	Duration time.Duration `yaml:"duration"`
}

// Enabled reports whether this scope does anything.
func (s LockoutScope) Enabled() bool {
	return s.MaxAttempts > 0 && s.Window > 0 && s.Duration > 0
}

// Challenge bounds the gap between a correct password and a second factor.
//
// A user with TOTP enrolled is issued an opaque challenge instead of tokens
// once their password checks out, and the challenge is what the second factor
// step exchanges for a session. Nothing usable exists until the code is
// presented, so an intercepted first response carries no access.
//
// The window is short because it is a pause in one person's login, not a
// resumable session: it has to survive typing a code off a phone, and not much
// more.
type Challenge struct {
	TTL time.Duration `yaml:"ttl"`
}

// SessionPolicy bounds the lifetime of a web session.
type SessionPolicy struct {
	IdleTimeout     time.Duration `yaml:"idle_timeout"`
	AbsoluteTimeout time.Duration `yaml:"absolute_timeout"`
}

// Impersonation controls the domain admins' ability to act as a user.
type Impersonation struct {
	Allowed bool `yaml:"allowed"`
	// RequireReason forces the admin to type a justification, which is
	// recorded in the audit log.
	RequireReason bool `yaml:"require_reason"`
	// RequireGrant makes a specific impersonation_grants row a precondition,
	// so the admin can act as one named user rather than any of them.
	//
	// It is off by default because with it off, Allowed is a blanket power:
	// any admin can act as any user. Turning it on narrows that to the pairs
	// somebody deliberately created, and the grant can then be expired or
	// revoked without touching the configuration.
	RequireGrant bool `yaml:"require_grant"`
}

// LDAP holds directory integration.
type LDAP struct {
	Providers []LDAPProvider `yaml:"providers"`
	Sync      LDAPSync       `yaml:"sync"`
	// CacheTTL bounds how long a successful directory lookup is reused
	// before the live directory is consulted again.
	CacheTTL time.Duration `yaml:"cache_ttl"`
}

// LDAPProvider is one directory server.
type LDAPProvider struct {
	// Name identifies the provider in ldap_links and audit records.
	Name string `yaml:"name"`
	// URL is an ldap:// or ldaps:// address.
	URL string `yaml:"url"`
	// StartTLS upgrades a plaintext ldap:// connection.
	StartTLS bool `yaml:"start_tls"`
	// BindDN and BindPassword are the service account used for searches.
	// A direct user bind is used for authentication when they are empty.
	BindDN       string `yaml:"bind_dn"`
	BindPassword string `yaml:"bind_password"`
	// BaseDN is the search root.
	BaseDN string `yaml:"base_dn"`
	// UserFilter locates a user. {{username}} is substituted with the
	// escaped login name.
	UserFilter string         `yaml:"user_filter"`
	Attributes LDAPAttributes `yaml:"attributes"`
	// DomainAdminsGroupDN is the directory group whose members may log in
	// without mail functionality when their address is off-domain. An AD
	// user whose mail attribute is not in a hosted domain gets a
	// domain_admin account if and only if they are a member of this group;
	// every other off-domain user is refused.
	DomainAdminsGroupDN string `yaml:"domain_admins_group_dn"`
	// MailboxQuotaBytes is applied to mailboxes provisioned by sync.
	MailboxQuotaBytes int64 `yaml:"mailbox_quota_bytes"`
	// DefaultDomain is used when the directory has no mail attribute at all.
	DefaultDomain string `yaml:"default_domain"`
	// Timeout bounds each directory operation.
	Timeout time.Duration `yaml:"timeout"`
}

// LDAPAttributes maps directory fields onto the ones we consume. The first
// attribute present on the entry wins.
type LDAPAttributes struct {
	Mail        []string `yaml:"mail"`
	DisplayName []string `yaml:"display_name"`
	MemberOf    []string `yaml:"member_of"`
}

// LDAPSync configures the periodic reconcile of directory users.
type LDAPSync struct {
	Enabled bool `yaml:"enabled"`
	// Interval is how often to reconcile.
	Interval time.Duration `yaml:"interval"`
	// DisableMissingAfter disables a local user that has vanished from the
	// directory for this long, rather than immediately.
	DisableMissingAfter time.Duration `yaml:"disable_missing_after"`
	// PageSize is the directory paged-search size.
	PageSize uint32 `yaml:"page_size"`
}

// Mail holds delivery, policy and quota settings.
type Mail struct {
	Submission Submission `yaml:"submission"`
	Inbound    Inbound    `yaml:"inbound"`
	Outbound   Outbound   `yaml:"outbound"`
	DKIM       DKIM       `yaml:"dkim"`
	Import     Import     `yaml:"import"`
	// DefaultQuotaBytes is applied to new mailboxes that do not inherit a
	// domain-specific value.
	DefaultQuotaBytes int64 `yaml:"default_quota_bytes"`
	// MaxQuotaBytes caps what a domain admin may grant.
	MaxQuotaBytes int64 `yaml:"max_quota_bytes"`
	// RecipientsPerMessage caps recipients on one submitted or composed
	// message (SMTP submission and the web/Exchange send paths).
	RecipientsPerMessage int `yaml:"recipients_per_message"`
	// MaxMessageBytes caps a single message at delivery time.
	MaxMessageBytes int64 `yaml:"max_message_bytes"`
	// AttachmentLinkThresholdBytes is the total attachment size above which
	// the composer stores files in the drive and adds public links to the
	// message instead of attaching them. Zero keeps the built-in 20 MiB.
	AttachmentLinkThresholdBytes int64 `yaml:"attachment_link_threshold_bytes"`
	// DkimPrivateKeyEncryptionKey encrypts DKIM private keys at rest. It is
	// required whenever outbound signing is enabled.
	DkimPrivateKeyEncryptionKey string `yaml:"dkim_private_key_encryption_key"`
}

// Import configures remote-IMAP mailbox migration.
type Import struct {
	// AllowPrivateHosts lets an import connect to loopback or RFC 1918
	// addresses. It is off by default because the import form otherwise turns
	// an authenticated account into a network probe; a deployment migrating
	// from a server on its own LAN can enable it deliberately.
	AllowPrivateHosts bool `yaml:"allow_private_hosts"`
}

// Submission configures the authenticated submission listeners.
type Submission struct {
	// RequireTLS refuses AUTH on a connection that has not been upgraded.
	RequireTLS bool `yaml:"require_tls"`
	// AllowInsecureAuth permits AUTH before STARTTLS. It exists for
	// debugging against a plaintext sink and must stay false in production.
	AllowInsecureAuth bool `yaml:"allow_insecure_auth"`
	// EnforceSenderIdentity rejects any MAIL FROM that is not the
	// authenticated principal or one of its aliases.
	EnforceSenderIdentity bool `yaml:"enforce_sender_identity"`
	// DailySendLimit caps messages sent per user per UTC day. Zero disables
	// the cap.
	DailySendLimit int `yaml:"daily_send_limit"`
	// DailySendLimitOverridable lets a domain admin raise or lower the cap
	// for individual users.
	DailySendLimitOverridable bool `yaml:"daily_send_limit_overridable"`
}

// Inbound configures the :25 MTA listener.
type Inbound struct {
	Enabled bool `yaml:"enabled"`
	// RejectUnknownRecipients refuses mail for addresses with no matching
	// user, alias or shared mailbox, rather than accepting and bouncing.
	RejectUnknownRecipients bool `yaml:"reject_unknown_recipients"`
	// MaxRecipients caps RCPT TO on a single transaction.
	MaxRecipients int         `yaml:"max_recipients"`
	Greylisting   Greylisting `yaml:"greylisting"`
	Spam          Spam        `yaml:"spam"`
}

// Greylisting defers first contact from an unknown sender, which most spam
// does not retry.
type Greylisting struct {
	Enabled bool `yaml:"enabled"`
	// Delay is how long a greylisted sender must wait.
	Delay time.Duration `yaml:"delay"`
	// Expiry discards a greylist entry after this long.
	Expiry time.Duration `yaml:"expiry"`
	// RetryWindow is how long past the delay a retry is still accepted.
	RetryWindow time.Duration `yaml:"retry_window"`
}

// Spam controls scoring-based routing.
type Spam struct {
	Enabled bool `yaml:"enabled"`
	// JunkThreshold is the score at or above which mail lands in Junk.
	JunkThreshold float64 `yaml:"junk_threshold"`
	// RejectThreshold is the score at or above which mail is refused at RCPT.
	RejectThreshold float64 `yaml:"reject_threshold"`
}

// Outbound configures the delivery queue and its workers.
type Outbound struct {
	Concurrency int `yaml:"concurrency"`
	// PerDomainConcurrency limits simultaneous connections to one remote
	// domain, which is what remote MTAs expect.
	PerDomainConcurrency int   `yaml:"per_domain_concurrency"`
	Retry                Retry `yaml:"retry"`
	DSN                  DSN   `yaml:"dsn"`
	// ConnectTimeout and CommandTimeout bound each delivery attempt.
	ConnectTimeout time.Duration `yaml:"connect_timeout"`
	CommandTimeout time.Duration `yaml:"command_timeout"`
	// SMTPHost is the default smart host for outbound delivery. If empty,
	// the worker resolves MX records for the destination domain.
	SMTPHost string `yaml:"smtp_host"`
	// SMTPPort is the port for the smart host. Default is 587.
	SMTPPort int `yaml:"smtp_port"`
	// SMTPStartTLS asks for STARTTLS when delivering through the smart host.
	// A server whose EHLO advertises no STARTTLS is contacted in the clear
	// rather than refused — an MTA that accepts mail without TLS still
	// accepts the mail — while one that offers STARTTLS and cannot complete
	// the handshake is reported as a failure. When false, the session is in
	// the clear from the first byte.
	SMTPStartTLS bool `yaml:"smtp_starttls"`
	// SMTPRequireTLS refuses to deliver to the smart host unless the session
	// is upgraded with verified TLS. Authenticating to a relay implies the
	// same requirement via RelayRequiresTLS.
	SMTPRequireTLS bool `yaml:"smtp_require_tls"`
	// SMTPUsername and SMTPPassword are used for authentication.
	SMTPUsername string `yaml:"smtp_username"`
	SMTPPassword string `yaml:"smtp_password"`
}

// RelayRequiresTLS reports whether outbound delivery through the configured
// relay must refuse plaintext. Supplying either credential implies strict TLS,
// because sending a relay password over an unencrypted connection exposes it,
// and an explicit smtp_require_tls asks for the same policy without auth.
func (o Outbound) RelayRequiresTLS() bool {
	return o.SMTPRequireTLS || o.SMTPUsername != "" || o.SMTPPassword != ""
}

// Retry controls queue backoff.
type Retry struct {
	MaxAttempts int           `yaml:"max_attempts"`
	BackoffBase time.Duration `yaml:"backoff_base"`
	BackoffMax  time.Duration `yaml:"backoff_max"`
	// MaxLifetime abandons a message that has been retrying this long.
	MaxLifetime time.Duration `yaml:"max_lifetime"`
}

// DSN controls delayed bounce message generation.
type DSN struct {
	Enabled bool `yaml:"enabled"`
	// Delay is how long after the final failure a bounce is generated, giving
	// a transiently broken remote host time to recover.
	Delay time.Duration `yaml:"delay"`
	// FromAddress is the envelope sender of generated bounces.
	FromAddress string `yaml:"from_address"`
}

// DKIM configures outbound signing.
type DKIM struct {
	SelectorPrefix string `yaml:"selector_prefix"`
	KeyBits        int    `yaml:"key_bits"`
	// SignAll signs mail from local domains even when a domain has no key
	// yet, generating one on first use.
	SignAll bool `yaml:"sign_all"`
}

// Exchange holds the Microsoft compatibility endpoints.
type Exchange struct {
	Enabled      bool         `yaml:"enabled"`
	Autodiscover Autodiscover `yaml:"autodiscover"`
	EWS          EWS          `yaml:"ews"`
	EAS          EAS          `yaml:"eas"`
	// Organization is reported in Autodiscover and EWS responses.
	Organization string `yaml:"organization"`
	// Advertised is the port set Autodiscover reports to clients. A zero value
	// means the standard port for the protocol, which is what a server on the
	// public internet wants. Anything else - a container publishing 143 as 5143,
	// a reverse proxy on 8443 - has to be stated here, because a client that
	// believes the standard port is talking to a mail server that is not there.
	Advertised Ports `yaml:"advertised"`
}

// Ports are the externally visible ports of the mail and web listeners. Each
// zero entry means the standard port for that service.
type Ports struct {
	IMAP   int `yaml:"imap"`
	IMAPS  int `yaml:"imaps"`
	POP3   int `yaml:"pop3"`
	POP3S  int `yaml:"pop3s"`
	SMTP   int `yaml:"smtp"`
	SMTPS  int `yaml:"smtps"`
	Submit int `yaml:"submission"`
	HTTP   int `yaml:"http"`
	HTTPS  int `yaml:"https"`
}

// Or returns the advertised port for a service, falling back to standard when
// the deployment did not override it.
func (p Ports) Or(advertised, standard int) int {
	if advertised != 0 {
		return advertised
	}
	return standard
}

// Autodiscover serves the MS-OXDISCO POX endpoint.
type Autodiscover struct {
	Enabled bool   `yaml:"enabled"`
	Path    string `yaml:"path"`
}

// EWS serves the Exchange Web Services SOAP endpoint.
type EWS struct {
	Enabled bool   `yaml:"enabled"`
	Path    string `yaml:"path"`
}

// EAS serves Exchange ActiveSync.
type EAS struct {
	Enabled bool   `yaml:"enabled"`
	Path    string `yaml:"path"`
	// MaxPingInterval is the longest interval a device may request between
	// PING calls, in seconds.
	MaxPingInterval int `yaml:"max_ping_interval"`
	// MaxSyncItems caps the number of changes returned by one Sync command.
	MaxSyncItems int `yaml:"max_sync_items"`
}

// Calendar configures the limits that keep a calendar client from being buried
// by a malicious or accidental list. They are not storage quotas: the data is
// small, and the harm they prevent is a client drawing ten thousand rows.
type Calendar struct {
	// MaxPerUser is the most calendars one person may own, and the most a
	// principal's calendar list shows. Zero disables the limit.
	MaxPerUser int `yaml:"max_per_user"`
	// MaxEventsPerMonth is the most events one calendar may hold in one month,
	// by the month their start falls in (UTC). A recurring series is one row,
	// however many times it happens. Zero disables the limit.
	MaxEventsPerMonth int `yaml:"max_events_per_month"`
}

// Meetings configures scheduled meetings: the invitation emails and the join
// and RSVP links they carry. A meeting's chat room is native to linchange, so
// there is nothing external to configure.
type Meetings struct {
	// PublicURL is the base address join and RSVP links point at, for example
	// https://mail.example.com. It is what an invitee outside this network
	// types into a browser, so it has to be the address they can actually
	// reach, not the bind address. Empty derives it from server.hostname with
	// https.
	PublicURL string `yaml:"public_url"`
	// MaxActivePerUser is the most non-expired meetings one person may
	// organise. Zero disables the limit.
	MaxActivePerUser int `yaml:"max_active_per_user"`
}

// MeetingsPublicURL is the base address join and RSVP links are built from.
//
// A deployment that states one gets it verbatim. One that does not gets
// https://<server.hostname>, which is the address an invitee on the public
// internet would use; a server reached over plain HTTP has to say so, because
// there is no way to derive a scheme from a hostname.
func (c *Config) MeetingsPublicURL() string {
	if c.Meetings.PublicURL != "" {
		return c.Meetings.PublicURL
	}
	return "https://" + c.Server.Hostname
}

// WebRTC configures how browsers reach each other for calls.
//
// linchange runs its own STUN/TURN server by default, so a single install needs
// no external signalling or relay infrastructure. A deployment that already
// operates one can name its servers in ICEServers instead, and those are handed
// to the browser in place of the built-in credentials.
type WebRTC struct {
	// ICEServers are external STUN/TURN servers. When set, the browser is given
	// these instead of the built-in server's credentials.
	ICEServers []ICEServer `yaml:"ice_servers"`
	// TURN is the built-in STUN/TURN server.
	TURN TURN `yaml:"turn"`
}

// ICEServer is one STUN/TURN server as the browser's RTCConfiguration takes it.
// A STUN server needs only URLs; a TURN server also needs the long-term
// username and credential it authenticates with.
type ICEServer struct {
	URLs       []string `yaml:"urls" json:"urls"`
	Username   string   `yaml:"username" json:"username,omitempty"`
	Credential string   `yaml:"credential" json:"credential,omitempty"`
}

// TURN configures the STUN/TURN server built into linchange.
//
// A TURN server relays media when two browsers cannot reach each other
// directly. It is the part that makes a call work across a symmetric NAT or a
// corporate firewall, and it is the reason a call does not depend on an
// external service being run correctly somewhere else.
type TURN struct {
	// Enabled runs the built-in server. It is on by default, which is what
	// makes a single install sufficient; set it to false to run without it.
	Enabled bool `yaml:"enabled"`
	// Realm is the authentication realm, sent to clients in the challenge.
	Realm string `yaml:"realm"`
	// Listen is the UDP and TCP address of the STUN/TURN listener. 3478 is the
	// IANA-assigned port for both.
	Listen Addr `yaml:"listen"`
	// RelayMinPort and RelayMaxPort bound the ports allocations use. Every port
	// in the range must be reachable over UDP, so keep it as small as the
	// expected number of simultaneous calls requires.
	RelayMinPort int `yaml:"relay_min_port"`
	RelayMaxPort int `yaml:"relay_max_port"`
	// ExternalIP is the address clients use to reach the relay. It must be an
	// address the browsers can route to, not the bind address; it defaults to
	// server.public_ip.
	ExternalIP string `yaml:"external_ip"`
	// Host is the name put in the URLs handed to browsers. It defaults to
	// ExternalIP; set it when the relay is reached by a name rather than an
	// address.
	Host string `yaml:"host"`
	// Secret signs the short-lived credentials. When empty a random secret is
	// generated at startup, which invalidates credentials issued before a
	// restart; set it to keep them valid across restarts.
	Secret string `yaml:"secret"`
	// CredentialTTL is how long an issued credential remains valid.
	CredentialTTL time.Duration `yaml:"credential_ttl"`
}

// Log configures logging and audit.
type Log struct {
	// Level is one of debug, info, warn, error.
	Level string `yaml:"level"`
	// Format is json or text.
	Format string `yaml:"format"`
	// File writes logs to this path in addition to stderr. Empty means
	// stderr only.
	File string `yaml:"file"`
	// Audit enables writing an audit_log row for every privileged action.
	Audit bool `yaml:"audit"`
	// AuditRetain bounds audit log growth.
	AuditRetain time.Duration `yaml:"audit_retain"`
}
