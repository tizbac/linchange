package config

import (
	"fmt"
	"net"
	"net/mail"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// ValidationError collects every problem found in the configuration so that an
// operator fixing a deployment sees all of them at once instead of one per
// restart.
type ValidationError struct {
	Problems []string
}

func (e *ValidationError) Error() string {
	if len(e.Problems) == 1 {
		return "  - " + e.Problems[0]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d problems:\n", len(e.Problems))
	for _, p := range e.Problems {
		fmt.Fprintf(&b, "  - %s\n", p)
	}
	return b.String()
}

type validator struct {
	cfg      *Config
	problems []string
}

func (v *validator) addf(format string, args ...any) {
	v.problems = append(v.problems, fmt.Sprintf(format, args...))
}

// Validate checks the configuration for internal consistency. It reports every
// problem it finds rather than stopping at the first.
func (c *Config) Validate() error {
	v := &validator{cfg: c}

	v.validateServer()
	v.validateDatabase()
	v.validateListeners()
	v.validateTLS()
	v.validateAuth()
	v.validateLDAP()
	v.validateMail()
	v.validateExchange()
	v.validateCalendar()
	v.validateMeetings()
	v.validateWebRTC()
	v.validateHealth()
	v.validateFiles()
	v.validateAI()
	v.validateLog()

	if len(v.problems) > 0 {
		return &ValidationError{Problems: v.problems}
	}
	return nil
}

func (v *validator) validateServer() {
	c := v.server()
	if c.Server.Hostname == "" {
		v.addf("server.hostname is required")
	} else if !validHostname(c.Server.Hostname) {
		v.addf("server.hostname %q is not a valid hostname", c.Server.Hostname)
	}

	if c.Server.PublicIP == "" {
		v.addf("server.public_ip is required for correct EHLO advertisement")
	} else if _, err := netip.ParseAddr(c.Server.PublicIP); err != nil {
		v.addf("server.public_ip %q is not an IP address", c.Server.PublicIP)
	}

	if c.Server.DataDir == "" {
		v.addf("server.data_dir is required")
	}

	for _, cidr := range c.Server.TrustedProxies {
		if _, _, err := net.ParseCIDR(cidr); err != nil {
			v.addf("server.trusted_proxies: %q is not a CIDR block", cidr)
		}
	}
	if c.Server.HTTPBehindTLSProxy && len(c.Server.TrustedProxies) == 0 {
		v.addf("server.http_behind_tls_proxy requires at least one range in server.trusted_proxies")
	}

	// A bare hostname with the default loopback address will advertise
	// "localhost" to the outside world, which no remote MTA will accept.
	if c.Server.PublicIP == "127.0.0.1" && c.Server.Hostname != "localhost" {
		v.addf("server.public_ip is 127.0.0.1 but server.hostname is %q; "+
			"outbound mail will be rejected by remote MTAs", c.Server.Hostname)
	}
}

func (v *validator) validateDatabase() {
	c := v.server()
	if c.Database.URL == "" {
		v.addf("database.url is required")
	}
	if c.Database.MaxOpen < 1 {
		v.addf("database.max_open must be at least 1, got %d", c.Database.MaxOpen)
	}
	if c.Database.MaxIdle < 0 {
		v.addf("database.max_idle must not be negative, got %d", c.Database.MaxIdle)
	}
	if c.Database.MaxIdle > c.Database.MaxOpen {
		v.addf("database.max_idle (%d) must not exceed database.max_open (%d)",
			c.Database.MaxIdle, c.Database.MaxOpen)
	}
	if c.Database.ConnectTimeout < 0 {
		v.addf("database.connect_timeout must not be negative")
	}
}

func (v *validator) validateListeners() {
	c := v.server()
	seen := map[string]string{}

	type entry struct {
		name string
		addr string
	}
	all := []entry{
		{"listeners.smtp_loopback", c.Listener.SMTPLoopback.Addr},
		{"listeners.smtp_inbound", c.Listener.SMTPInbound.Addr},
		{"listeners.smtp_submission", c.Listener.SMTPSubmission.Addr},
		{"listeners.smtp_submission_tls", c.Listener.SMTPSubmissionTLS.Addr},
		{"listeners.imap", c.Listener.IMAP.Addr},
		{"listeners.imaps", c.Listener.IMAPS.Addr},
		{"listeners.pop3", c.Listener.POP3.Addr},
		{"listeners.pop3s", c.Listener.POP3S.Addr},
		{"listeners.lmtp", c.Listener.LMTP.Addr},
		{"listeners.http", c.Listener.HTTP.Addr},
		{"listeners.https", c.Listener.HTTPS.Addr},
	}

	for _, e := range all {
		if e.addr == "" {
			continue
		}
		if _, port, err := net.SplitHostPort(e.addr); err != nil {
			v.addf("%s: %q is not a host:port address", e.name, e.addr)
			continue
		} else if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 {
			v.addf("%s: %q has an invalid port", e.name, e.addr)
			continue
		}
		if other, dup := seen[e.addr]; dup {
			v.addf("%s and %s are both bound to %s", e.name, other, e.addr)
			continue
		}
		seen[e.addr] = e.name
	}

	if c.Listener.SMTPInboundMaxBytes < 1 {
		v.addf("listeners.smtp_inbound_max_bytes must be positive, got %d", c.Listener.SMTPInboundMaxBytes)
	}
	if c.Mail.MaxMessageBytes > 0 && c.Listener.SMTPInboundMaxBytes < c.Mail.MaxMessageBytes {
		// Not fatal, but the smaller cap silently wins and is confusing, so
		// it is worth surfacing.
		v.addf("listeners.smtp_inbound_max_bytes (%d) is below mail.max_message_bytes (%d); "+
			"the smaller value will apply", c.Listener.SMTPInboundMaxBytes, c.Mail.MaxMessageBytes)
	}

	if !c.TLSEnabled() {
		for name, addr := range map[string]string{
			"listeners.imaps":               c.Listener.IMAPS.Addr,
			"listeners.pop3s":               c.Listener.POP3S.Addr,
			"listeners.smtp_submission_tls": c.Listener.SMTPSubmissionTLS.Addr,
			"listeners.https":               c.Listener.HTTPS.Addr,
		} {
			if addr != "" {
				v.addf("%s is configured but no TLS certificate is available; "+
					"set tls.cert_file/tls.key_file or enable tls.acme", name)
			}
		}
	}

	if c.Server.Production {
		v.validateProductionListeners()
	}
}

// validateProductionListeners refuses the plaintext alternatives a production
// deployment must not publish to the network. TLS-only listeners keep their
// own certificate checks; this is about the listeners that stay plaintext.
func (v *validator) validateProductionListeners() {
	c := v.server()
	for name, addr := range map[string]string{
		"listeners.imap": c.Listener.IMAP.Addr,
		"listeners.pop3": c.Listener.POP3.Addr,
	} {
		if addr == "" {
			continue
		}
		if !isLoopbackAddr(addr) {
			v.addf("%s %q is a plaintext client protocol bound outside loopback; "+
				"in production bind it to loopback or disable it and use the TLS listener",
				name, addr)
		}
	}

	httpAddr := c.Listener.HTTP.Addr
	if httpAddr == "" || isLoopbackAddr(httpAddr) {
		return
	}
	proxyMode := c.Server.HTTPBehindTLSProxy && hasValidTrustedProxy(c.Server.TrustedProxies)
	redirectOnly := c.TLS.ACME.Enabled && c.TLS.RedirectHTTP && c.Listener.HTTPS.Addr != ""
	if !proxyMode && !redirectOnly {
		v.addf("listeners.http %q is exposed on a non-loopback address in production "+
			"without a trusted TLS proxy or ACME HTTP redirect; bind it to loopback, "+
			"enable server.http_behind_tls_proxy with server.trusted_proxies, "+
			"or use ACME with tls.redirect_http and listeners.https", httpAddr)
	}
}

// hasValidTrustedProxy reports whether at least one configured proxy range is
// a parseable CIDR. Invalid entries are already reported separately, but they
// must not be allowed to satisfy the production proxy requirement.
func hasValidTrustedProxy(cidrs []string) bool {
	for _, cidr := range cidrs {
		if _, _, err := net.ParseCIDR(cidr); err == nil {
			return true
		}
	}
	return false
}

// isLoopbackAddr reports whether a host:port listener address is bound only
// to a loopback interface. An empty host or an unspecified/wildcard address
// listens on every interface and is not loopback.
func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	if ip.Is4In6() {
		ip = ip.Unmap()
	}
	return ip.IsLoopback()
}

func (v *validator) validateTLS() {
	c := v.server()
	hasCert := c.TLS.CertFile != ""
	hasKey := c.TLS.KeyFile != ""

	if hasCert != hasKey {
		v.addf("tls.cert_file and tls.key_file must be set together")
	}
	if c.TLS.ACME.Enabled {
		if c.TLS.ACME.Email == "" {
			v.addf("tls.acme.email is required when ACME is enabled")
		} else if _, err := mail.ParseAddress(c.TLS.ACME.Email); err != nil {
			v.addf("tls.acme.email %q is not a valid address", c.TLS.ACME.Email)
		}
		if len(c.TLS.ACME.Domains) == 0 {
			v.addf("tls.acme.domains must list at least one name")
		}
		if hasCert {
			v.addf("tls.acme and tls.cert_file are mutually exclusive")
		}
	}
}

func (v *validator) validateAuth() {
	c := v.server()

	if c.Auth.JWT.Secret == "" {
		v.addf("auth.jwt.secret is required")
	} else if len(c.Auth.JWT.Secret) < 32 {
		v.addf("auth.jwt.secret must be at least 32 characters, got %d", len(c.Auth.JWT.Secret))
	}
	if c.Auth.JWT.AccessTTL <= 0 {
		v.addf("auth.jwt.access_ttl must be positive")
	}
	if c.Auth.JWT.RefreshTTL <= c.Auth.JWT.AccessTTL {
		v.addf("auth.jwt.refresh_ttl (%s) must be longer than access_ttl (%s)",
			c.Auth.JWT.RefreshTTL, c.Auth.JWT.AccessTTL)
	}

	a := c.Auth.Local.Argon2
	if a.MemoryKib < 8*1024 {
		v.addf("auth.local.argon2.memory_kib must be at least 8192, got %d", a.MemoryKib)
	}
	if a.Iterations < 1 {
		v.addf("auth.local.argon2.iterations must be at least 1, got %d", a.Iterations)
	}
	if a.Parallelism < 1 || a.Parallelism > 16 {
		v.addf("auth.local.argon2.parallelism must be between 1 and 16, got %d", a.Parallelism)
	}
	if a.SaltLength < 16 {
		v.addf("auth.local.argon2.salt_len must be at least 16, got %d", a.SaltLength)
	}
	if a.KeyLength < 16 {
		v.addf("auth.local.argon2.key_len must be at least 16, got %d", a.KeyLength)
	}
	if c.Auth.Local.MinPasswordLength < 8 {
		v.addf("auth.local.min_password_length must be at least 8, got %d", c.Auth.Local.MinPasswordLength)
	}

	if c.Auth.TOTP.Enabled {
		if c.Auth.TOTP.Issuer == "" {
			v.addf("auth.totp.issuer is required when TOTP is enabled")
		}
		if c.Auth.TOTP.Window > 5 {
			v.addf("auth.totp.window must not exceed 5, got %d", c.Auth.TOTP.Window)
		}
		if c.Auth.TOTP.RecoveryCodes < 0 || c.Auth.TOTP.RecoveryCodes > 32 {
			v.addf("auth.totp.recovery_codes must be between 0 and 32, got %d", c.Auth.TOTP.RecoveryCodes)
		}
		// Enrolment cannot store a secret it cannot encrypt, so refuse to
		// start rather than let the first user to enrol fail.
		if c.Auth.EncryptionKey == "" {
			v.addf("auth.encryption_key is required when TOTP is enabled, " +
				"because second-factor secrets are stored encrypted")
		} else if err := validateKeyMaterial("auth.encryption_key", c.Auth.EncryptionKey); err != nil {
			v.addf("%v", err)
		}
	}

	if c.Auth.Reset.Enabled && c.Auth.Reset.TokenTTL <= 0 {
		v.addf("auth.reset_password.token_ttl must be positive")
	}

	if c.Auth.Challenge.TTL <= 0 {
		v.addf("auth.challenge.ttl must be positive")
	}

	v.lockoutScope("auth.lockout.account", c.Auth.Lockout.Account)
	v.lockoutScope("auth.lockout.ip", c.Auth.Lockout.IP)
	v.lockoutScope("auth.protocol_lockout", c.Auth.ProtocolLockout)
	if c.Auth.Session.IdleTimeout > c.Auth.Session.AbsoluteTimeout {
		v.addf("auth.session.idle_timeout (%s) must not exceed absolute_timeout (%s)",
			c.Auth.Session.IdleTimeout, c.Auth.Session.AbsoluteTimeout)
	}

	if !c.Auth.Impersonation.Allowed && c.Auth.Impersonation.RequireReason {
		v.addf("auth.impersonation.require_reason is meaningless when impersonation is disabled")
	}
}

func (v *validator) validateLDAP() {
	c := v.server()
	names := map[string]struct{}{}

	for i, p := range c.LDAP.Providers {
		label := fmt.Sprintf("ldap.providers[%d]", i)
		if p.Name == "" {
			v.addf("%s.name is required", label)
		} else {
			if _, dup := names[p.Name]; dup {
				v.addf("%s.name %q is duplicated", label, p.Name)
			}
			names[p.Name] = struct{}{}
			label = "ldap.providers." + p.Name
		}

		if p.URL == "" {
			v.addf("%s.url is required", label)
		} else if !strings.HasPrefix(p.URL, "ldap://") && !strings.HasPrefix(p.URL, "ldaps://") {
			v.addf("%s.url %q must use the ldap:// or ldaps:// scheme", label, p.URL)
		}
		if p.BaseDN == "" {
			v.addf("%s.base_dn is required", label)
		}
		if p.UserFilter == "" {
			v.addf("%s.user_filter is required", label)
		} else if !strings.Contains(p.UserFilter, "{{username}}") {
			v.addf("%s.user_filter must contain the {{username}} placeholder", label)
		}
		if (p.BindDN == "") != (p.BindPassword == "") {
			v.addf("%s.bind_dn and %s.bind_password must be set together", label, label)
		}
		if p.DefaultDomain != "" && !validHostname(p.DefaultDomain) {
			v.addf("%s.default_domain %q is not a valid domain", label, p.DefaultDomain)
		}
		if p.MailboxQuotaBytes < 0 {
			v.addf("%s.mailbox_quota_bytes must not be negative", label)
		}
		if c.Mail.MaxQuotaBytes > 0 && p.MailboxQuotaBytes > c.Mail.MaxQuotaBytes {
			v.addf("%s.mailbox_quota_bytes (%d) exceeds mail.max_quota_bytes (%d)",
				label, p.MailboxQuotaBytes, c.Mail.MaxQuotaBytes)
		}
		// The off-domain AD rule depends on this group, so a provider that
		// can import off-domain users without it is a misconfiguration that
		// would silently refuse every off-domain domain admin.
		if p.DomainAdminsGroupDN == "" {
			v.addf("%s.domain_admins_group_dn is required so that members of it "+
				"can be given a domain_admin account when their address is off-domain", label)
		}
	}

	if c.LDAP.Sync.Enabled && len(c.LDAP.Providers) == 0 {
		v.addf("ldap.sync.enabled is true but no ldap.providers are configured")
	}
	if c.LDAP.Sync.Enabled && c.LDAP.Sync.Interval <= 0 {
		v.addf("ldap.sync.interval must be positive")
	}
	if c.LDAP.Sync.PageSize < 1 {
		v.addf("ldap.sync.page_size must be at least 1")
	}
	if c.LDAP.CacheTTL < 0 {
		v.addf("ldap.cache_ttl must not be negative")
	}
}

func (v *validator) validateMail() {
	c := v.server()

	if c.Mail.Submission.DailySendLimit < 0 {
		v.addf("mail.submission.daily_send_limit must not be negative, got %d", c.Mail.Submission.DailySendLimit)
	}
	if !c.Mail.Submission.RequireTLS {
		v.addf("mail.submission.require_tls must be true: authenticated submission " +
			"must not accept credentials on a plaintext connection")
	}
	if c.Mail.Submission.AllowInsecureAuth {
		v.addf("mail.submission.allow_insecure_auth must be false: authenticated " +
			"submission must not accept credentials before STARTTLS")
	}

	if c.Mail.DefaultQuotaBytes < 0 {
		v.addf("mail.default_quota_bytes must not be negative")
	}
	if c.Mail.MaxQuotaBytes > 0 && c.Mail.DefaultQuotaBytes > c.Mail.MaxQuotaBytes {
		v.addf("mail.default_quota_bytes (%d) exceeds mail.max_quota_bytes (%d)",
			c.Mail.DefaultQuotaBytes, c.Mail.MaxQuotaBytes)
	}
	if c.Mail.MaxMessageBytes < 1024 {
		v.addf("mail.max_message_bytes must be at least 1024, got %d", c.Mail.MaxMessageBytes)
	}
	if c.Mail.RecipientsPerMessage < 1 {
		v.addf("mail.recipients_per_message must be at least 1, got %d", c.Mail.RecipientsPerMessage)
	}
	if c.Mail.DKIM.KeyBits != 2048 && c.Mail.DKIM.KeyBits != 4096 {
		v.addf("mail.dkim.key_bits must be 2048 or 4096, got %d", c.Mail.DKIM.KeyBits)
	}
	if c.Mail.DKIM.SelectorPrefix == "" {
		v.addf("mail.dkim.selector_prefix is required")
	}
	if c.Mail.DKIM.SignAll {
		if c.Mail.DkimPrivateKeyEncryptionKey == "" {
			v.addf("mail.dkim_private_key_encryption_key is required when mail.dkim.sign_all is on, " +
				"so that private keys are not stored in plaintext on disk")
		} else if err := validateKeyMaterial("mail.dkim_private_key_encryption_key", c.Mail.DkimPrivateKeyEncryptionKey); err != nil {
			v.addf("%v", err)
		}
	}

	if c.Mail.Inbound.Spam.Enabled {
		if c.Mail.Inbound.Spam.JunkThreshold <= 0 {
			v.addf("mail.inbound.spam.junk_threshold must be positive")
		}
		if c.Mail.Inbound.Spam.RejectThreshold <= c.Mail.Inbound.Spam.JunkThreshold {
			v.addf("mail.inbound.spam.reject_threshold (%g) must exceed junk_threshold (%g)",
				c.Mail.Inbound.Spam.RejectThreshold, c.Mail.Inbound.Spam.JunkThreshold)
		}
	}
	if c.Mail.Inbound.Greylisting.Enabled {
		if c.Mail.Inbound.Greylisting.Delay <= 0 {
			v.addf("mail.inbound.greylisting.delay must be positive")
		}
		if c.Mail.Inbound.Greylisting.RetryWindow <= 0 {
			v.addf("mail.inbound.greylisting.retry_window must be positive")
		}
		if c.Mail.Inbound.Greylisting.Expiry <= c.Mail.Inbound.Greylisting.Delay {
			v.addf("mail.inbound.greylisting.expiry (%s) must exceed delay (%s)",
				c.Mail.Inbound.Greylisting.Expiry, c.Mail.Inbound.Greylisting.Delay)
		}
	}
	if c.Mail.Inbound.MaxRecipients < 1 {
		v.addf("mail.inbound.max_recipients must be at least 1, got %d", c.Mail.Inbound.MaxRecipients)
	}

	o := c.Mail.Outbound
	if o.SMTPHost == "" && (o.SMTPUsername != "" || o.SMTPPassword != "" || o.SMTPRequireTLS) {
		v.addf("mail.outbound.smtp_username, mail.outbound.smtp_password and " +
			"mail.outbound.smtp_require_tls require mail.outbound.smtp_host; " +
			"for direct MX delivery leave relay credentials and strict TLS unset")
	}
	if o.RelayRequiresTLS() && !o.SMTPStartTLS {
		v.addf("mail.outbound.smtp_starttls must be true when outbound relay TLS is required")
	}
	if o.Concurrency < 1 {
		v.addf("mail.outbound.concurrency must be at least 1, got %d", o.Concurrency)
	}
	if o.PerDomainConcurrency < 1 {
		v.addf("mail.outbound.per_domain_concurrency must be at least 1, got %d", o.PerDomainConcurrency)
	}
	if o.Retry.MaxAttempts < 1 {
		v.addf("mail.outbound.retry.max_attempts must be at least 1, got %d", o.Retry.MaxAttempts)
	}
	if o.Retry.BackoffBase <= 0 {
		v.addf("mail.outbound.retry.backoff_base must be positive")
	}
	if o.Retry.BackoffMax < o.Retry.BackoffBase {
		v.addf("mail.outbound.retry.backoff_max (%s) must not be below backoff_base (%s)",
			o.Retry.BackoffMax, o.Retry.BackoffBase)
	}
	if o.Retry.MaxLifetime > 0 && o.Retry.MaxLifetime < o.Retry.BackoffBase {
		v.addf("mail.outbound.retry.max_lifetime (%s) must not be below backoff_base (%s)",
			o.Retry.MaxLifetime, o.Retry.BackoffBase)
	}
	if o.DSN.Enabled {
		if o.DSN.FromAddress == "" {
			v.addf("mail.outbound.dsn.from_address is required when DSN is enabled, " +
				"so that bounces have a valid envelope sender")
		} else if _, err := mail.ParseAddress(o.DSN.FromAddress); err != nil {
			v.addf("mail.outbound.dsn.from_address %q is not a valid address", o.DSN.FromAddress)
		}
	}
}

func (v *validator) validateExchange() {
	c := v.server()
	if !c.Exchange.Enabled {
		return
	}
	if c.Exchange.Organization == "" {
		v.addf("exchange.organization is required when the Exchange endpoints are enabled; " +
			"Autodiscover and EWS report it to clients")
	}
	if c.Exchange.Autodiscover.Enabled && !strings.HasPrefix(c.Exchange.Autodiscover.Path, "/") {
		v.addf("exchange.autodiscover.path must start with /")
	}
	if c.Exchange.EWS.Enabled && !strings.HasPrefix(c.Exchange.EWS.Path, "/") {
		v.addf("exchange.ews.path must start with /")
	}
	v.validateAdvertisedPorts(c.Exchange.Advertised)
	if c.Exchange.EAS.Enabled {
		if !strings.HasPrefix(c.Exchange.EAS.Path, "/") {
			v.addf("exchange.eas.path must start with /")
		}
		if c.Exchange.EAS.MaxPingInterval < 60 {
			v.addf("exchange.eas.max_ping_interval must be at least 60 seconds, got %d",
				c.Exchange.EAS.MaxPingInterval)
		}
		if c.Exchange.EAS.MaxSyncItems < 1 {
			v.addf("exchange.eas.max_sync_items must be at least 1, got %d", c.Exchange.EAS.MaxSyncItems)
		}
	}
	if !c.Listener.HTTP.Enabled() && !c.Listener.HTTPS.Enabled() {
		v.addf("exchange endpoints are enabled but neither listeners.http nor listeners.https is set")
	}
	if c.Listener.HTTPS.Enabled() && !c.TLSEnabled() {
		v.addf("listeners.https is set but no TLS certificate is configured")
	}
}

// validateMeetings checks the meeting settings. Everything is optional: a
// deployment that says nothing about meetings has no public URL to check, and
// one that sets it must point at an address an invitee can reach. Chat is
// native, so there is no external chat server to validate.
func (v *validator) validateCalendar() {
	cal := v.server().Calendar
	if cal.MaxPerUser < 0 {
		v.addf("calendar.max_per_user must not be negative, got %d", cal.MaxPerUser)
	}
	if cal.MaxEventsPerMonth < 0 {
		v.addf("calendar.max_events_per_month must not be negative, got %d", cal.MaxEventsPerMonth)
	}
}

func (v *validator) validateMeetings() {
	c := v.server()
	m := c.Meetings
	if m.MaxActivePerUser < 0 {
		v.addf("meetings.max_active_per_user must not be negative, got %d", m.MaxActivePerUser)
	}
	if m.PublicURL == "" {
		return
	}
	if !strings.HasPrefix(m.PublicURL, "http://") && !strings.HasPrefix(m.PublicURL, "https://") {
		v.addf("meetings.public_url %q must start with http:// or https://", m.PublicURL)
	}
	if strings.HasSuffix(m.PublicURL, "/") {
		v.addf("meetings.public_url %q must not end with /", m.PublicURL)
	}
	if !c.Listener.HTTP.Enabled() && !c.Listener.HTTPS.Enabled() {
		v.addf("meetings.public_url is set but neither listeners.http nor listeners.https is set")
	}
}

// validateWebRTC checks the STUN/TURN settings.
//
// The built-in server is on by default, so a bad port range or an external IP
// that is not an address has to be caught at startup rather than at the first
// call. External ICE servers are only checked for shape: whether they answer is
// the browser's problem, not this process's.
func (v *validator) validateWebRTC() {
	w := v.cfg.WebRTC

	if w.TURN.Enabled {
		if w.TURN.Listen.Addr != "" {
			if _, _, err := net.SplitHostPort(w.TURN.Listen.Addr); err != nil {
				v.addf("webrtc.turn.listen %q is not a host:port address", w.TURN.Listen.Addr)
			}
		}
		if w.TURN.RelayMinPort < 1 || w.TURN.RelayMaxPort > 65535 ||
			w.TURN.RelayMinPort > w.TURN.RelayMaxPort {
			v.addf("webrtc.turn relay range %d-%d is not a valid port range",
				w.TURN.RelayMinPort, w.TURN.RelayMaxPort)
		}
		if w.TURN.ExternalIP != "" && net.ParseIP(w.TURN.ExternalIP) == nil {
			v.addf("webrtc.turn.external_ip %q must be an IP address", w.TURN.ExternalIP)
		}
		if w.TURN.CredentialTTL <= 0 {
			v.addf("webrtc.turn.credential_ttl must be greater than zero")
		}
	}

	for i, server := range w.ICEServers {
		if len(server.URLs) == 0 {
			v.addf("webrtc.ice_servers[%d] has no urls", i)
		}
		for _, u := range server.URLs {
			if !strings.HasPrefix(u, "stun:") && !strings.HasPrefix(u, "turn:") &&
				!strings.HasPrefix(u, "turns:") {
				v.addf("webrtc.ice_servers[%d] url %q must start with stun:, turn: or turns:", i, u)
			}
		}
	}
}

// validateAdvertisedPorts rejects advertised ports outside the valid range. A
// port of zero is not an error: it is how a deployment says "the standard port
// for this protocol", which is the common case.
func (v *validator) validateAdvertisedPorts(p Ports) {
	for _, f := range []struct {
		name string
		port int
	}{
		{"imap", p.IMAP},
		{"imaps", p.IMAPS},
		{"pop3", p.POP3},
		{"pop3s", p.POP3S},
		{"smtp", p.SMTP},
		{"smtps", p.SMTPS},
		{"submission", p.Submit},
		{"http", p.HTTP},
		{"https", p.HTTPS},
	} {
		if f.port < 0 || f.port > 65535 {
			v.addf("exchange.advertised.%s port %d is out of range (0 means the standard port)", f.name, f.port)
		}
	}
}

func (v *validator) validateHealth() {
	c := v.server()
	if c.Health.DNSBLInterval < 0 {
		v.addf("health.dnsbl_interval must not be negative, got %s", c.Health.DNSBLInterval)
	}
}

func (v *validator) validateFiles() {
	c := v.server()
	if c.Files.MaxUploadBytes < 1 {
		v.addf("files.max_upload_bytes must be positive, got %d", c.Files.MaxUploadBytes)
	}
	if c.Files.VersionSmallMaxBytes < 0 || c.Files.VersionSmallKeep < 0 ||
		c.Files.VersionMediumMaxBytes < 0 || c.Files.VersionMediumKeep < 0 {
		v.addf("files version limits must not be negative")
	}
	if c.Files.VersionCoalesceSeconds < 0 {
		v.addf("files.version_coalesce_seconds must not be negative, got %d", c.Files.VersionCoalesceSeconds)
	}
	if c.Files.VersionSmallMaxBytes > c.Files.VersionMediumMaxBytes && c.Files.VersionMediumMaxBytes > 0 {
		v.addf("files.version_small_max_bytes (%d) must not exceed files.version_medium_max_bytes (%d)",
			c.Files.VersionSmallMaxBytes, c.Files.VersionMediumMaxBytes)
	}
	if c.Files.TrashRetainDays < 1 {
		v.addf("files.trash_retain_days must be positive, got %d", c.Files.TrashRetainDays)
	}
	if c.Mail.AttachmentLinkThresholdBytes < 0 {
		v.addf("mail.attachment_link_threshold_bytes must not be negative")
	}
}

func (v *validator) validateAI() {
	c := v.server()
	switch p := c.AI.Assistant.Provider; p {
	case "":
	case "openai", "anthropic":
		if strings.TrimSpace(c.AI.Assistant.Model) == "" {
			v.addf("ai.assistant.model is required when ai.assistant.provider is set")
		}
	default:
		v.addf("ai.assistant.provider %q must be openai, anthropic, or empty", p)
	}

	switch e := strings.TrimSpace(c.AI.Embeddings); {
	case e == "" || e == "off" || e == "builtin":
	case strings.HasPrefix(e, "http://"), strings.HasPrefix(e, "https://"):
		if !validEndpointURL(e) {
			v.addf("ai.embeddings %q is not a valid URL", e)
		}
	default:
		v.addf("ai.embeddings %q must be off, builtin, or an http(s) URL", e)
	}
	if c.AI.EmbeddingDimensions < 0 {
		v.addf("ai.embedding_dimensions must not be negative, got %d", c.AI.EmbeddingDimensions)
	}
	if c.AI.EmbeddingContextTokens < 0 {
		v.addf("ai.embedding_context_tokens must not be negative, got %d", c.AI.EmbeddingContextTokens)
	}
	if strings.TrimSpace(c.AI.EmbeddingURL) != "" && !validEndpointURL(c.AI.EmbeddingURL) {
		v.addf("ai.embedding_url %q is not a valid URL", c.AI.EmbeddingURL)
	}
}

// validEndpointURL reports whether s parses as an http or https endpoint.
func validEndpointURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

func (v *validator) validateLog() {
	c := v.server()
	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		v.addf("logging.level %q must be one of debug, info, warn, error", c.Log.Level)
	}
	switch c.Log.Format {
	case "json", "text":
	default:
		v.addf("logging.format %q must be json or text", c.Log.Format)
	}
	if c.Log.AuditRetain <= 0 {
		v.addf("logging.audit_retain must be positive")
	}
}

// server gives the validator access to the configuration under validation. It
// exists so the methods can be written against a single receiver type.
func (v *validator) server() *Config { return v.cfg }

// validHostname performs a conservative RFC 1123 host check. It intentionally
// rejects anything with a scheme, port or path so that a misconfigured
// hostname is caught here rather than producing malformed EHLO responses.
func validHostname(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	h = strings.TrimSuffix(h, ".")
	for _, label := range strings.Split(h, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			isAlnum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
			if !isAlnum && c != '-' {
				return false
			}
		}
	}
	return true
}

// minKeyBytes is the shortest key accepted for an at-rest encryption key.
// AES-256 is the target, so anything shorter is not really protecting the
// secrets it is named for.
const minKeyBytes = 32

// validateKeyMaterial checks that a configured encryption key is present and
// long enough to be meaningful.
//
// The key is accepted as an arbitrary string rather than requiring base64,
// because an operator generating one with openssl should not have to know which
// encoding this program happens to want. The TOTP package derives a fixed-size
// key from it.
func validateKeyMaterial(name, key string) error {
	if key == "" {
		return fmt.Errorf("%s is required", name)
	}
	if len([]byte(key)) < minKeyBytes {
		return fmt.Errorf("%s must be at least %d bytes, got %d; generate one with "+
			"`openssl rand -base64 32`", name, minKeyBytes, len([]byte(key)))
	}
	return nil
}

// lockoutScope checks one of the two authentication lockout scopes.
//
// A scope with max_attempts of 0 or less is switched off, and the rest of its
// settings are then ignored rather than required, so an operator who disables a
// limit does not have to invent a window and a duration that will never be read.
//
// Nothing is required about the relationship between window and duration. Both
// orderings are coherent: a lock longer than its window is simply a long
// throttle, and a lock shorter than its window clears the counter when it is
// served rather than re-locking on the next attempt. An earlier version of this
// file refused duration > window on the reasoning that the window would then be
// the real limit, which is not how the policy works, and it rejected the shipped
// per-address default of 20 attempts per 15 minutes with a one hour lock.
func (v *validator) lockoutScope(name string, s LockoutScope) {
	if s.MaxAttempts <= 0 {
		return
	}
	if s.Window <= 0 {
		v.addf("%s.window must be positive when max_attempts is set", name)
	}
	if s.Duration <= 0 {
		v.addf("%s.duration must be positive when max_attempts is set", name)
	}
}
