// Package httpapi is the chi router behind the REST API and the web interface.
//
// It is deliberately a thin seam: it knows how to speak HTTP and how to turn a
// request into a call on the login and reset orchestrators, and nothing more.
// The security decisions live in those packages, so a rule is enforced once
// regardless of which listener a request arrives on.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/config"
	"github.com/linchange/linchange/internal/admin"
	"github.com/linchange/linchange/internal/ai"
	"github.com/linchange/linchange/internal/auth/captcha"
	ldapauth "github.com/linchange/linchange/internal/auth/ldap"
	"github.com/linchange/linchange/internal/auth/lockout"
	"github.com/linchange/linchange/internal/auth/login"
	"github.com/linchange/linchange/internal/auth/mailauth"
	"github.com/linchange/linchange/internal/auth/policy"
	"github.com/linchange/linchange/internal/auth/reset"
	"github.com/linchange/linchange/internal/auth/token"
	"github.com/linchange/linchange/internal/auth/totp"
	"github.com/linchange/linchange/internal/autodiscover"
	"github.com/linchange/linchange/internal/blobstore"
	"github.com/linchange/linchange/internal/caldav"
	"github.com/linchange/linchange/internal/calendar"
	"github.com/linchange/linchange/internal/carddav"
	"github.com/linchange/linchange/internal/chat"
	"github.com/linchange/linchange/internal/cluster"
	"github.com/linchange/linchange/internal/contacts"
	"github.com/linchange/linchange/internal/delivery"
	"github.com/linchange/linchange/internal/dnscheck"
	"github.com/linchange/linchange/internal/eas"
	"github.com/linchange/linchange/internal/embeddings"
	"github.com/linchange/linchange/internal/ews"
	"github.com/linchange/linchange/internal/files"
	"github.com/linchange/linchange/internal/forms"
	"github.com/linchange/linchange/internal/gantt"
	"github.com/linchange/linchange/internal/healthcheck"
	"github.com/linchange/linchange/internal/imapd"
	"github.com/linchange/linchange/internal/imapimport"
	"github.com/linchange/linchange/internal/mapihttp"
	"github.com/linchange/linchange/internal/meetings"
	"github.com/linchange/linchange/internal/notifications"
	"github.com/linchange/linchange/internal/polls"
	"github.com/linchange/linchange/internal/pstimport"
	"github.com/linchange/linchange/internal/sfu"
	"github.com/linchange/linchange/internal/store"
	"github.com/linchange/linchange/internal/webdavfiles"
	"github.com/linchange/linchange/internal/webmail"
	"github.com/linchange/linchange/internal/webrtc"
	"github.com/linchange/linchange/internal/xmpp"
)

// maxAuthBody bounds a request body to what an auth payload can plausibly be,
// so a client cannot stream gigabytes into a decode.
const maxAuthBody = 4096

// context keys for the principal and session the middleware resolves.
type contextKey int

const (
	principalKey contextKey = iota
	sessionIDKey
	mailOwnerKey
)

// Server holds the long-lived dependencies the handlers share.
type Server struct {
	db       *sqlx.DB
	log      *slog.Logger
	auth     *login.Authenticator
	reset    *reset.Resetter
	captcha  *captcha.Manager
	admin    *admin.Service
	tokens   *token.Manager
	sessions *store.Sessions
	// mail is the webmail service: folders, messages, composing and rules. It
	// is a separate object from the HTTP layer so that the same operations are
	// reachable by delivery and by the tests, not only by a request.
	mail *webmail.Service
	// ai reads the organizations' assistant configurations: the provider, the
	// endpoint and the sealed API key the chat endpoint streams through.
	ai *ai.Repo
	// aiChats stores the conversations: the chats and their messages, per
	// signed-in address, written incrementally as answers stream.
	aiChats *ai.Chats
	// aiProxyHosts is the deployment's allowlist of provider destinations: the
	// hosts and networks the personal mode's completions may be forwarded to.
	aiProxyHosts *ai.ProxyHosts
	// aiProxyClient forwards those completions: the guarded dial, no redirects,
	// the allowlist riding the request context.
	aiProxyClient *http.Client
	// embeddings is the index behind AI search: message and file vectors in
	// PostgreSQL with pgvector, built by a background queue that never runs on
	// a request's goroutine. It is off unless the deployment says otherwise.
	embeddings *embeddings.Service
	// mailAttachmentLinkBytes is the total attachment size above which the
	// composer stores files in the drive and adds public links to the message.
	mailAttachmentLinkBytes int64
	// calendar is the calendar service: occurrences, free/busy, iTIP.
	// It is separate so that an inbound scheduling message and the HTTP API
	// both apply the same logic.
	calendar *calendar.Service
	// caldav is the CalDAV server for standard calendar clients.
	caldav *caldav.Server
	// autodiscover is the Autodiscover service for Outlook.
	autodiscover *autodiscover.Autodiscover
	// ews is the Exchange Web Services endpoint.
	ews *ews.EWS
	// eas is the ActiveSync endpoint.
	eas *eas.EAS
	// mapihttp is the MAPI/HTTP endpoint for Outlook native.
	mapihttp *mapihttp.Server
	// The repositories below back the read-only listings the web client needs:
	// which aliases reach this mailbox, and which team mailboxes this member
	// may open.
	aliases *store.Aliases
	shared  *store.SharedMailboxes
	grants  *store.SharedMailboxGrants
	// workgroups answers "which organization is this address in", which the top
	// bar and the address book both need.
	workgroups *store.Workgroups
	// themes is the custom theme catalogue; defaultTheme is the deployment
	// fallback when neither the user nor their organization has chosen.
	themes       *store.Themes
	defaultTheme string
	// blobs serves organization logos and anything else the web client reads
	// by a public handle rather than through the mail service.
	blobs *blobstore.Store
	// policies is held so a handler can answer a question about this
	// deployment's switches. It is the same object the login path and the admin
	// service decide with, so there is one answer rather than three.
	policies  policy.Policy
	staticDir string
	// publicURL is the base address links in email point at. It is the same
	// address meeting invitations use, so an installation configures one place.
	publicURL string
	// imports runs remote-IMAP import jobs. It is nil when the application
	// did not build one (tests that never touch it); the routes are then
	// simply not mounted.
	imports *imapimport.Service
	// pstImports writes browser-parsed PST batches. It shares the database
	// and blob store with the rest of the server and is nil when no blob store
	// was supplied, in which case its routes are not mounted.
	pstImports *pstimport.Importer
	// meetings creates meetings: the invitation emails with their reply
	// links, the answers, and the native chat room behind the chat panel.
	meetings *meetings.Service
	// chat is the durable chat store, and chatHub carries it live over a
	// WebSocket.
	chat    *chat.Service
	chatHub *chat.Hub
	// webrtc hands the browser its STUN/TURN configuration. It is nil in
	// tests that do not build one, in which case the endpoint answers with an
	// empty list and the browser keeps its fallback.
	webrtc *webrtc.Service
	// drive is the document drive: folders, files, shares and public links.
	drive *files.Service
	// forms are shareable forms whose submissions are written into the drive.
	forms *forms.Service
	// notifications are per-user event rows shown by the header bell.
	notifications *notifications.Service
	// polls are organization polls with runs and anonymous or regular voting.
	polls *polls.Service
	// xmpp is the built-in chat server and clusterBus the inter-instance sync
	// framework; both are nil in deployments (and tests) that do not run
	// them, and their routes are simply not mounted.
	xmpp       *xmpp.Server
	clusterBus *cluster.Bus
	// clusterTunnel carries SFU stream data between cluster instances; nil on
	// a single-node deployment.
	clusterTunnel *cluster.Tunnel
	// userApps backs the Apps screen's administrator-added entries.
	userApps *store.UserApps
	// gantt stores Gantt chart documents and their shares.
	gantt *gantt.Service
	// webdav is the same drive spoken over WebDAV by a mail client. The
	// verifier it authenticates with is the one the other DAV services hold.
	webdav *webdavfiles.Server
	// contacts is the address book store the web routes and CardDAV share.
	contacts *contacts.Service
	// carddav speaks the same store over CardDAV.
	carddav *carddav.Server
	// totpVerifier issues and verifies authenticator secrets for the profile
	// page. It is nil when the deployment has second factors switched off.
	totpVerifier *totp.Verifier
	// argon2 and minPasswordLength are the password policy a self-service
	// change has to satisfy, shared with login and reset.
	argon2            config.Argon2Params
	minPasswordLength int
	// resetIPLimits and resetAddressLimits throttle the unauthenticated reset
	// form. The captcha is single-use, but one solved challenge must not open
	// an unlimited stream of reset emails from the same source or to the same
	// account.
	resetIPLimits      *rateLimiter
	resetAddressLimits *rateLimiter
	// appTokenIPLimits throttles unauthenticated starts of the application-
	// password device flow, which any stranger may ask for.
	appTokenIPLimits *rateLimiter
	// dnsCheck answers the per-domain DNS check; health serves the outbound
	// health report the Health page shows, from the poller's latest completed
	// round when there is one and on demand when there is not.
	dnsCheck      *dnscheck.Checker
	healthPoller  *healthcheck.Poller
	healthChecker *healthcheck.Checker
	// hostname is the installation's own name, which the health check compares
	// against the reverse DNS entries of the outbound address.
	hostname string
	// trustedProxies are the reverse proxy CIDRs whose forwarded headers are
	// believed. Empty means the plain TCP peer is always the client and headers
	// such as X-Forwarded-For/Proto are ignored.
	trustedProxies []string
	proxyPrefixes  []netip.Prefix
	// behindTLSProxy says the plain HTTP listener is reached through a TLS
	// terminating proxy. Only then is X-Forwarded-Proto honoured, and only from
	// a trusted proxy peer.
	behindTLSProxy bool
}

// Options are the inputs to New.
type Options struct {
	DB     *sqlx.DB
	Config *config.Config
	Logger *slog.Logger
	// Blobs is the content-addressed store holding message bodies. The webmail
	// API reads messages through it, so a server built without one cannot serve
	// mail and says so at construction rather than at the first read.
	Blobs *blobstore.Store
	// StaticDir, when set, is the directory holding the built web app. The
	// router serves its asset files and falls back to index.html for the
	// client-side routes so the single-binary server can host the SPA too.
	StaticDir string
	// Directory authenticates the principals whose passwords a directory holds.
	// The application passes the same instance to the mail listeners so a
	// browser and a mail client agree about who an account is; left nil, one is
	// built from the configuration, which is what a caller that has no other
	// surface to share with wants.
	Directory login.Directory
	// MailAuth authenticates the non-browser protocol clients on this server:
	// CalDAV today, and whatever else arrives over HTTP with a password rather
	// than a bearer token. The application passes the same verifier the IMAP,
	// POP3 and SMTP listeners use. Sharing it is the point: one rule decides who
	// may log in and how the password is checked, so a calendar client and a mail
	// client cannot come to disagree about the same account. Left nil, one is
	// built here from DB and Directory, which refuses directory accounts the
	// caller did not supply a directory for.
	MailAuth *mailauth.Verifier
	// Imports is the remote-IMAP import service. Left nil, the import routes
	// are not mounted.
	Imports *imapimport.Service
	// WebRTC is the STUN/TURN service whose configuration the browser fetches
	// before opening a call. Left nil, the endpoint answers with an empty list.
	WebRTC *webrtc.Service
	// Contacts is the address book service. Left nil, one is built here.
	Contacts *contacts.Service
	// Captcha issues the challenge shown before a password reset. Left nil, a
	// manager with a fresh random key is built here. Supplying one lets several
	// front ends share challenges, and lets a test answer its own.
	Captcha *captcha.Manager
	// DNSCheck answers the per-domain DNS check the administration page
	// offers. Left nil, the default checker walks the DNS hierarchy from the
	// root servers; a test supplies one with its own queries.
	DNSCheck *dnscheck.Checker
	// Health is the outbound health poller the Health page answers from. It
	// runs its rounds in the background; the endpoint serves the latest
	// completed one. Left nil, the endpoint checks on demand instead.
	Health *healthcheck.Poller
	// HealthChecker is the checker behind the on-demand fallback and the
	// default for the poller. Left nil, one is built from the configuration.
	HealthChecker *healthcheck.Checker
	// XMPP is the built-in chat server. Left nil, its routes are not mounted
	// and the web client falls back to what it always had.
	XMPP *xmpp.Server
	// ClusterBus is the inter-instance sync framework. Left nil (the
	// single-node case), its notification endpoint is not mounted.
	ClusterBus *cluster.Bus
	// ClusterTunnel carries SFU stream data between cluster instances. Left
	// nil, the media server runs single-instance.
	ClusterTunnel *cluster.Tunnel
}

// New builds a Server from an open database and a loaded config.
//
// It wires the login and reset orchestrators the same way every other listener
// does, which is the point of keeping authentication in one place. Directory
// sign-ins go through the LDAP client built here from the configuration; with no
// provider configured that client refuses, which is what keeps a directory
// account from being answered by a stored hash.
func New(opts Options) (*Server, error) {
	if opts.DB == nil {
		return nil, errors.New("httpapi: a database handle is required")
	}
	cfg := opts.Config
	if cfg == nil {
		return nil, errors.New("httpapi: config is required")
	}
	if cfg.Mail.AttachmentLinkThresholdBytes == 0 {
		cfg.Mail.AttachmentLinkThresholdBytes = 20 << 20
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}

	// The directory is shared with the mail listeners when the caller supplied
	// one, and built here when it did not. Either way it is never nil, because a
	// nil Directory would let login.New substitute its denial for the whole
	// application rather than for a deployment that merely has no directory.
	directory := opts.Directory
	if directory == nil {
		directory = ldapauth.New(cfg.LDAP, store.NewLDAPLinks(), opts.DB, nil)
	}

	// The mail verifier is the same object the IMAP, POP3 and SMTP listeners
	// hold, when the caller supplied it. Built here otherwise, from the directory
	// just resolved, so a CalDAV login goes through the same password check as a
	// mail login rather than through a second one that could disagree with it.
	mailVerifier := opts.MailAuth
	if mailVerifier == nil {
		mailVerifier = mailauth.NewWithOptions(opts.DB, log, directory, mailauth.Options{
			Lockout:           cfg.Auth.ProtocolLockout,
			AllowMainPassword: cfg.Auth.AllowMainPassword,
		})
	}

	tokens, err := token.NewManager(cfg.Auth.JWT)
	if err != nil {
		return nil, err
	}

	// A deployment that has not enabled a second factor has no verifier, and
	// the login package treats a nil verifier as "no second factor here".
	var verifier *totp.Verifier
	if cfg.Auth.TOTP.Enabled {
		verifier, err = totp.New(cfg.Auth.TOTP, cfg.Auth.EncryptionKey)
		if err != nil {
			return nil, err
		}
	}

	// The policy is built once and handed to everything that decides what a
	// principal may do. Constructing it per consumer would work until the day
	// one consumer learned a switch the others did not, and then impersonation
	// would be permitted in one place and refused in another.
	trustedProxies := make([]string, 0, len(cfg.Server.TrustedProxies))
	proxyPrefixes := make([]netip.Prefix, 0, len(cfg.Server.TrustedProxies))
	for _, raw := range cfg.Server.TrustedProxies {
		trimmed := strings.TrimSpace(raw)
		prefix, perr := netip.ParsePrefix(trimmed)
		if perr != nil {
			return nil, fmt.Errorf("httpapi: server.trusted_proxies %q is not a CIDR block", raw)
		}
		trustedProxies = append(trustedProxies, trimmed)
		proxyPrefixes = append(proxyPrefixes, prefix)
	}

	pol := policy.Policy{
		Impersonation: policy.Impersonation{
			Allowed:       cfg.Auth.Impersonation.Allowed,
			RequireReason: cfg.Auth.Impersonation.RequireReason,
			RequireGrant:  cfg.Auth.Impersonation.RequireGrant,
		},
	}

	// One session repository enforces the configured idle and absolute
	// lifetimes everywhere a token or session is issued or checked. Creating
	// it once keeps login, refresh and request authorization on the same rule.
	sessions := store.NewSessionsWithTTLs(cfg.Auth.Session.AbsoluteTimeout, cfg.Auth.Session.IdleTimeout)

	auth, err := login.New(login.Options{
		Credentials: store.NewCredentials(),
		Enrolments:  store.NewTOTP(),
		Attempts:    store.NewAuthAttempts(),
		Challenges:  store.NewChallenges(),
		Sessions:    sessions,
		// The two repositories below are what make impersonation more than a
		// configuration switch: one holds the per-user permission and the
		// other records that it was used. They are stateless, so sharing the
		// instances the admin service already uses costs nothing and keeps a
		// single view of the table.
		Grants: store.NewImpersonationGrants(),
		Audit:  store.NewAuditLog(),
		Tokens: tokens,
		TOTP:   verifier,
		Argon2: cfg.Auth.Local.Argon2,
		Lockout: lockout.Both{
			Account: lockout.Policy{
				MaxAttempts: cfg.Auth.Lockout.Account.MaxAttempts,
				Window:      cfg.Auth.Lockout.Account.Window,
				Duration:    cfg.Auth.Lockout.Account.Duration,
			},
			IP: lockout.Policy{
				MaxAttempts: cfg.Auth.Lockout.IP.MaxAttempts,
				Window:      cfg.Auth.Lockout.IP.Window,
				Duration:    cfg.Auth.Lockout.IP.Duration,
			},
		},
		Policy:       pol,
		ChallengeTTL: cfg.Auth.Challenge.TTL,
		// The directory backs the sign-ins of principals whose password it
		// holds. It is always present, so a deployment without a configured
		// provider gets the login package's own denial, which is what refuses
		// a directory account rather than letting it fall through to a stored
		// hash.
		Directory: directory,
	})
	if err != nil {
		return nil, err
	}

	// The webmail service is built here so the HTTP layer only calls methods on
	// it. It is the same object the inbound delivery path will use to apply
	// rules, so a rule behaves identically however a message arrived.
	mailService, err := webmail.New(webmail.Options{
		DB:              opts.DB,
		Blobs:           opts.Blobs,
		Logger:          log,
		Hostname:        cfg.Server.Hostname,
		Submission:      cfg.Mail.Submission,
		MaxRecipients:   cfg.Mail.RecipientsPerMessage,
		MaxMessageBytes: cfg.Mail.MaxMessageBytes,
		Outbound: delivery.Config{
			SMTP: delivery.SMTPConfig{
				Host:           cfg.Mail.Outbound.SMTPHost,
				Port:           cfg.Mail.Outbound.SMTPPort,
				TLS:            cfg.Mail.Outbound.SMTPStartTLS,
				ConnectTimeout: cfg.Mail.Outbound.ConnectTimeout,
				CommandTimeout: cfg.Mail.Outbound.CommandTimeout,
				Username:       cfg.Mail.Outbound.SMTPUsername,
				Password:       cfg.Mail.Outbound.SMTPPassword,
			},
		},
	})
	if err != nil {
		return nil, err
	}

	// The document drive shares the blob store and, through quota_usage, the
	// same byte quota as mail.
	driveService, err := files.New(files.Options{
		DB:                     opts.DB,
		Blobs:                  opts.Blobs,
		MaxUploadBytes:         cfg.Files.MaxUploadBytes,
		Craft:                  cfg.Files.Craft,
		Logger:                 log,
		VersionSmallMaxBytes:   cfg.Files.VersionSmallMaxBytes,
		VersionSmallKeep:       cfg.Files.VersionSmallKeep,
		VersionMediumMaxBytes:  cfg.Files.VersionMediumMaxBytes,
		VersionMediumKeep:      cfg.Files.VersionMediumKeep,
		VersionCoalesceSeconds: cfg.Files.VersionCoalesceSeconds,
		TrashRetainDays:        cfg.Files.TrashRetainDays,
	})
	if err != nil {
		return nil, err
	}
	webdavService := webdavfiles.NewServer("/webdav", driveService, mailVerifier)
	publicURL := strings.TrimSuffix(cfg.MeetingsPublicURL(), "/")
	formsService := forms.New(forms.Options{
		DB: opts.DB, Drive: driveService, PublicURL: publicURL, Logger: log,
	})
	notificationsService := notifications.New(opts.DB)
	pollsService := polls.New(polls.Options{
		DB: opts.DB, Notifications: notificationsService, Logger: log,
	})
	ganttService := gantt.New(opts.DB, log)
	// The reset link is delivered through the ordinary outbox. A sinker that
	// silently did nothing made the self-service flow look healthy while no
	// mail ever left the server.
	resetSink := func(ctx context.Context, to, token string, expiresAt time.Time) error {
		link := publicURL + "/reset-password?token=" + url.QueryEscape(token)
		body := fmt.Sprintf(`Hello,

A password reset was requested for your linchange account. Use the link below
to choose a new password. It works once and expires at %s.

%s

If you did not ask for this, you can ignore this message.
`, expiresAt.UTC().Format("2006-01-02 15:04 UTC"), link)
		_, err := mailService.SendExternal(ctx, systemFromAddress(publicURL, cfg.Server.Hostname),
			to, "Reset your linchange password", body)
		return err
	}

	r, err := reset.New(reset.Options{
		SecondaryEmails:   store.NewSecondaryEmails(),
		Tokens:            store.NewResetTokens(),
		Credentials:       store.NewCredentials(),
		Sessions:          sessions,
		Sinker:            resetSink,
		Enabled:           cfg.Auth.Reset.Enabled,
		Argon2:            cfg.Auth.Local.Argon2,
		MinPasswordLength: cfg.Auth.Local.MinPasswordLength,
		TokenTTL:          cfg.Auth.Reset.TokenTTL,
		Logger:            log,
	})
	if err != nil {
		return nil, err
	}

	// Password reset is reachable without an account, so it is the one form
	// that needs a challenge a script cannot trivially post. The manager is
	// created with the server: its key is deliberately not configuration, and
	// a restart invalidating challenges is acceptable for a ten-minute token.
	captchaManager := opts.Captcha
	if captchaManager == nil {
		captchaManager, err = captcha.New(10 * time.Minute)
		if err != nil {
			return nil, err
		}
	}

	// The administration service is built here so the HTTP layer only ever
	// calls methods on it. It holds the same policy object the login path uses,
	// so an impersonation decision is the same decision wherever it is made.
	adm, err := admin.New(admin.Options{
		DB:                        opts.DB,
		Argon2:                    cfg.Auth.Local.Argon2,
		MinPasswordLength:         cfg.Auth.Local.MinPasswordLength,
		MaxDailySendLimit:         cfg.Mail.Submission.DailySendLimit,
		DailySendLimitOverridable: cfg.Mail.Submission.DailySendLimitOverridable,
		Policy: policy.Policy{
			Impersonation: policy.Impersonation{
				Allowed:       cfg.Auth.Impersonation.Allowed,
				RequireReason: cfg.Auth.Impersonation.RequireReason,
				RequireGrant:  cfg.Auth.Impersonation.RequireGrant,
			},
		},
	})
	if err != nil {
		return nil, err
	}

	// The calendar service is built here so the HTTP layer and the inbound
	// scheduling path both use the same logic. It holds the store repositories
	// and the expansion limits from the configuration.
	calService := calendar.NewService(
		store.NewCalendars(),
		store.NewEvents(),
		store.NewWorkgroups(),
	).WithQuotas(cfg.Calendar.MaxPerUser, cfg.Calendar.MaxEventsPerMonth)

	// The CalDAV server is built here for standard calendar clients (Thunderbird,
	// iOS/macOS Calendar, Evolution, etc.). It uses the same calendar service.
	caldavServer := caldav.NewServer("/caldav", calService, opts.DB, mailVerifier)

	// Address books are shared by the web routes and CardDAV. The service is
	// stateless, so the application may pass the one it also uses for the
	// inbound and outbound hooks, or this server can build its own.
	contactsService := opts.Contacts
	if contactsService == nil {
		contactsService = contacts.New(opts.DB, log)
	}
	carddavServer := carddav.NewServer("/carddav", contactsService, opts.DB, mailVerifier)

	// Chat is native: it is built here, over the same database, and there is no
	// external chat server to configure or to be down. The hub is the live
	// socket layer; the service is the durable one.
	chatService := chat.New(opts.DB, opts.Blobs, log)
	chatHub := chat.NewHub(chatService, log)
	// Meeting media is routed through this process rather than through a
	// browser mesh. It uses the same public address and ICE servers the TURN
	// service advertises so a browser outside the host network can reach it.
	var iceServers []config.ICEServer
	if opts.WebRTC != nil {
		iceServers = opts.WebRTC.ICEServers()
	}
	chatHub.SetSFU(sfu.New(sfu.Options{
		PublicIP:   cfg.Server.PublicIP,
		ICEServers: iceServers,
		Logger:     log,
		// The cluster integration: a call whose participants sit on different
		// instances moves its stream data between them over the member links.
		// Both are nil on a single-node deployment.
		Bus:    opts.ClusterBus,
		Tunnel: opts.ClusterTunnel,
	}))

	// The meetings service turns a calendar event into an invitation: one
	// email per guest with their own reply link, and a chat room in the local
	// chat store.
	meetingsService, err := meetings.New(meetings.Options{
		DB:               opts.DB,
		Mail:             mailService,
		Calendar:         calService,
		Chat:             chatService,
		XMPP:             opts.XMPP,
		PublicURL:        cfg.MeetingsPublicURL(),
		MaxActivePerUser: cfg.Meetings.MaxActivePerUser,
		Logger:           log,
	})
	if err != nil {
		return nil, err
	}

	// The Autodiscover service for Outlook automatic configuration.
	autodiscoverService := autodiscover.New(cfg, opts.DB)

	// The EWS (Exchange Web Services) endpoint.
	ewsService := ews.New(ews.Options{
		Config:   cfg,
		DB:       opts.DB,
		Mail:     mailService,
		Calendar: calService,
		Contacts: contactsService,
		Blobs:    opts.Blobs,
		Messages: imapd.NewMessageRepo(),
		Auth:     mailVerifier,
		Policy:   pol,
		Logger:   log,
	})

	// The EAS (Exchange ActiveSync) endpoint, for phones and the mobile Outlook
	// app. It reads and writes through the same mail service and message store
	// the web client and EWS use, so a message sent on a phone and one sent in
	// the browser are rows in the same table.
	easService := eas.New(eas.Options{
		Config:   cfg,
		DB:       opts.DB,
		Mail:     mailService,
		Messages: imapd.NewMessageRepo(),
		Auth:     mailVerifier,
		Policy:   pol,
		Logger:   log,
	})

	// The MAPI/HTTP endpoint, for Outlook's native protocol. It reads and
	// writes through the same mail service, message store and user
	// directory EWS, EAS and the web client use, so a message sent from
	// Outlook and one sent from the browser are rows in the same table and
	// the address book Outlook browses is the same directory every other
	// logon path reads.
	mapihttpService := mapihttp.New(mapihttp.Options{
		DB:        opts.DB,
		Mail:      mailService,
		Messages:  imapd.NewMessageRepo(),
		Mailboxes: imapd.NewMailboxRepo(),
		Users:     store.NewUsers(),
		Contacts:  contactsService,
		Hostname:  cfg.Server.Hostname,
		Auth:      mailVerifier,
		Logger:    log,
	})

	// pstImports is built only with a blob store: its message path stores
	// bodies there, and a server without one cannot accept an import.
	var pstImporter *pstimport.Importer
	if opts.Blobs != nil {
		pstImporter = pstimport.New(opts.DB, opts.Blobs)
	}

	// The DNS check and the health checker are built here unless the caller
	// supplied them, so a server assembled by hand still answers both. The
	// health checker carries the configured relay address: when mail leaves
	// through a relay, the address receiving servers see is the relay's.
	dnsCheck := opts.DNSCheck
	if dnsCheck == nil {
		// The SPF half of the check answers whether this installation's own
		// address is authorized by the domain's sender policy, so it needs the
		// configured public address rather than only the DNS answers.
		dnsCheck = &dnscheck.Checker{ExpectedIP: cfg.Server.PublicIP}
	}
	healthChecker := opts.HealthChecker
	if healthChecker == nil {
		healthChecker = &healthcheck.Checker{RelayOutboundIP: cfg.Health.RelayOutboundIP}
	}

	// The AI repository carries the deployment's server-wide assistant
	// endpoint, from the configuration file: the layer below the
	// organizations, for accounts whose organization configured nothing.
	aiRepo := ai.NewRepo(opts.DB, cfg.Auth.EncryptionKey)
	aiRepo.SetServerWide(ai.OrgConfig{
		Provider: strings.ToLower(strings.TrimSpace(cfg.AI.Assistant.Provider)),
		BaseURL:  cfg.AI.Assistant.BaseURL,
		Model:    cfg.AI.Assistant.Model,
		APIKey:   cfg.AI.Assistant.APIKey,
		Enabled:  true,
	})

	// The embeddings index behind AI search. Its model resolves per owner:
	// the organization's override when it set one, the deployment's default
	// otherwise. The queue itself is started by StartEmbeddings, with the
	// server's context — it is background work, and it stays off the request
	// path entirely.
	embCfg := embeddings.Config{
		Mode:          cfg.AI.Embeddings,
		URL:           cfg.AI.EmbeddingURL,
		APIKey:        cfg.AI.EmbeddingAPIKey,
		Model:         cfg.AI.EmbeddingModel,
		Dimensions:    cfg.AI.EmbeddingDimensions,
		ContextTokens: cfg.AI.EmbeddingContextTokens,
		ModelForOwner: func(ctx context.Context, owner string) string {
			cfg, err := aiRepo.ResolveForAddress(ctx, owner)
			if err != nil {
				return ""
			}
			return cfg.EmbeddingModel
		},
	}
	embeddingsService := embeddings.New(opts.DB, embCfg, mailService, driveService, log)

	return &Server{
		db:                      opts.DB,
		log:                     log,
		auth:                    auth,
		reset:                   r,
		captcha:                 captchaManager,
		admin:                   adm,
		tokens:                  tokens,
		sessions:                sessions,
		policies:                pol,
		mail:                    mailService,
		ai:                      aiRepo,
		aiChats:                 ai.NewChats(opts.DB),
		aiProxyHosts:            ai.NewProxyHosts(opts.DB),
		aiProxyClient:           ai.NewProxyClient(),
		embeddings:              embeddingsService,
		calendar:                calService,
		caldav:                  caldavServer,
		autodiscover:            autodiscoverService,
		ews:                     ewsService,
		eas:                     easService,
		mapihttp:                mapihttpService,
		aliases:                 store.NewAliases(),
		shared:                  store.NewSharedMailboxes(),
		grants:                  store.NewSharedMailboxGrants(),
		workgroups:              store.NewWorkgroups(),
		themes:                  store.NewThemes(),
		defaultTheme:            defaultTheme(cfg.Web.Theme),
		blobs:                   opts.Blobs,
		staticDir:               opts.StaticDir,
		publicURL:               strings.TrimSuffix(cfg.MeetingsPublicURL(), "/"),
		imports:                 opts.Imports,
		pstImports:              pstImporter,
		meetings:                meetingsService,
		chat:                    chatService,
		chatHub:                 chatHub,
		webrtc:                  opts.WebRTC,
		drive:                   driveService,
		forms:                   formsService,
		notifications:           notificationsService,
		polls:                   pollsService,
		xmpp:                    opts.XMPP,
		clusterBus:              opts.ClusterBus,
		clusterTunnel:           opts.ClusterTunnel,
		userApps:                store.NewUserApps(),
		gantt:                   ganttService,
		mailAttachmentLinkBytes: cfg.Mail.AttachmentLinkThresholdBytes,
		webdav:                  webdavService,
		contacts:                contactsService,
		carddav:                 carddavServer,
		totpVerifier:            verifier,
		argon2:                  cfg.Auth.Local.Argon2,
		minPasswordLength:       cfg.Auth.Local.MinPasswordLength,
		resetIPLimits:           newRateLimiter(10, 15*time.Minute),
		resetAddressLimits:      newRateLimiter(5, 15*time.Minute),
		appTokenIPLimits:        newRateLimiter(30, 15*time.Minute),
		dnsCheck:                dnsCheck,
		healthPoller:            opts.Health,
		healthChecker:           healthChecker,
		hostname:                cfg.Server.Hostname,
		trustedProxies:          trustedProxies,
		proxyPrefixes:           proxyPrefixes,
		behindTLSProxy:          cfg.Server.HTTPBehindTLSProxy,
	}, nil
}

// Handler builds the chi router.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	// X-Forwarded-For is honoured only when the TCP peer is one of the
	// configured reverse proxies. A direct client cannot spoof its address;
	// chi's middleware falls back to RemoteAddr for an untrusted peer.
	if len(s.trustedProxies) > 0 {
		r.Use(middleware.ClientIPFromXFF(s.trustedProxies...))
	}
	r.Use(s.securityHeaders)
	r.Use(s.recover)
	r.NotFound(notFound)
	r.MethodNotAllowed(methodNotAllowed)

	r.Get("/healthz", s.health)
	r.Get("/verify-email", s.handleVerifyEmailGet)
	s.mountSharePages(r)

	r.Route("/api/v1", func(r chi.Router) {
		r.Post("/auth/login", s.handleLogin)
		r.Post("/auth/second-factor", s.handleSecondFactor)
		r.Post("/auth/refresh", s.handleRefresh)
		r.Get("/auth/captcha", s.handleCaptcha)
		r.Post("/auth/reset/request", s.handleResetRequest)
		r.Post("/auth/reset/complete", s.handleResetComplete)
		r.Post("/auth/verify-email", s.handleVerifyEmailPost)
		// A mail client asks for an application password; the person approves
		// it in their browser, where the account password and second factor
		// are asked for. The client never sees those.
		r.Post("/auth/app-token", s.handleAppTokenStart)
		r.Post("/auth/app-token/token", s.handleAppTokenPoll)

		// Organization logos are shown in the header and in a meeting room,
		// including to a guest who has no account, so the image route is
		// public and keyed by an unguessable handle.
		s.mountBranding(r)

		r.Group(func(r chi.Router) {
			r.Use(s.requireAuth)
			r.Post("/auth/logout", s.handleLogout)
			r.Get("/auth/me", s.handleMe)
			r.Put("/auth/me/theme", s.handleSetTheme)
			r.Post("/auth/stop-impersonating", s.handleStopImpersonating)
		})

		// Every administrative route requires a bearer token, and then requires
		// the caller to be a domain admin. The second check is the service's,
		// not the router's: a route group that assumed "authenticated" meant
		// "permitted" would be one refactor away from being wrong.
		s.mountAdmin(r)

		// The mail routes are for the signed-in user's own mailbox. They are
		// mounted in the same authenticated group, and resolve the owner from
		// the token rather than from the request.
		s.mountMail(r)

		// The AI assistant chat: one authenticated endpoint that streams the
		// organization's configured provider's answer back to the browser.
		s.mountAI(r)

		// The calendar routes are for the signed-in user's calendars and any
		// workgroup calendars they may see. The same authenticated group applies.
		s.mountCalendar(r)

		// The organization routes answer "who is in my organization", which the
		// header, the address book and the invite picker all need.
		s.mountOrganization(r)

		// The signed-in user's own account: password, recovery address and
		// second factor. These are separate from /admin because every account
		// owns them, not only an administrator.
		s.mountProfile(r)

		// Address books for the web client. CardDAV speaks the same store and
		// is mounted at the origin root below, where its discovery document
		// has to live.
		s.mountContacts(r)

		// The document drive: the signed-in user's own folders and files,
		// shares to organization members and group, and public links.
		s.mountFiles(r)

		// The public link API must be reachable without a session; its share
		// page is a plain HTML landing page outside the app.
		s.mountPublicFiles(r)

		// Shareable forms: owner/shared routes are authenticated, while the
		// public link routes are token-gated with a captcha.
		s.mountForms(r)

		// Per-user notifications and organization polls with runs.
		s.mountNotifications(r)
		s.mountPolls(r)
		s.mountGantt(r)

		// Meetings sit on top of the calendar and the mailbox: creating one
		// writes an event and queues an invitation. The invitee-facing routes
		// are mounted in the same group but outside requireAuth, because the
		// person following an invitation link has no session to present.
		s.mountMeetings(r)

		// Chat is native and lives on the same server: the REST routes for
		// history and conversation lists, and the WebSocket that carries
		// messages, typing, receipts and WebRTC signalling.
		s.mountChat(r)

		// The built-in XMPP server's REST surface: the web credential the
		// embedded client signs in with, and the rooms it manages.
		s.mountXMPP(r)

		// The Apps screen's administrator-added entries.
		s.mountUserApps(r)

		// The browser fetches its STUN/TURN configuration from here, so the
		// built-in relay can be swapped for an external one by configuration
		// alone.
		s.mountWebRTC(r)
	})

	// The XMPP transport: the WebSocket browser clients upgrade on and the
	// attachment endpoints. They authenticate themselves (web credential at
	// sign-in, bearer credential for files), so they sit outside requireAuth.
	s.mountXMPPTransport(r)

	// The cluster notification endpoint: sealed member-to-member pushes from
	// the other instances of the deployment. A single-node deployment has no
	// members and never receives one; the endpoint answers only sealed events.
	if s.clusterBus != nil {
		r.Handle(cluster.NotifyPath, s.clusterBus.Handler())
	}
	// The cluster media tunnel: the SFU's stream data between instances. It is
	// mounted only where a cluster exists; single-node never dials it.
	if s.clusterTunnel != nil {
		r.Handle(cluster.MediaPath, s.clusterTunnel.Handler())
	}

	// CardDAV follows RFC 6764: the discovery document is at the origin root and
	// the service is at /carddav. It is registered before the CalDAV catch-all
	// so the well-known path reaches it rather than the calendar handler.
	r.Handle("/.well-known/carddav", s.carddav.WellKnownHandler())
	r.Mount("/carddav", s.carddav.Handler())

	// WebDAV exposes the signed-in account's drive to a standard client. It
	// authenticates with an application password over HTTP Basic, like the
	// DAV services above.
	r.Mount("/webdav", s.webdav.Handler())

	// CalDAV is not part of the REST surface: a calendar client is handed
	// /.well-known/caldav or /caldav and follows it, so the endpoint has to sit
	// where those point. Mounting it under /api/v1 worked only for a caller who
	// already knew the path, which no calendar client does.
	caldavHandler := s.caldav.Handler()
	r.Mount("/", caldavHandler)
	// The mounted handler sits at the root, and the SPA's GET catch-all below
	// would otherwise take every GET to a calendar or an object resource before
	// it. Those GETs are how a client checks that a calendar is alive and how a
	// client fetches one object, so they are registered explicitly ahead of it.
	// (PROPFIND, REPORT and the write methods are not shadowed by a GET route.)
	for _, path := range []string{"/caldav", "/caldav/", "/caldav/*", "/.well-known/caldav"} {
		r.Get(path, caldavHandler.ServeHTTP)
	}

	// Autodiscover (outside /api/v1 for Outlook compatibility)
	r.Mount("/autodiscover", s.autodiscover.Handler())

	// EWS (Exchange Web Services)
	r.Mount("/ews", s.ews.Handler())

	// EAS (Exchange ActiveSync). The canonical Microsoft path is what Outlook
	// and mobile clients try when Autodiscover is unavailable; /eas remains the
	// shorter path used by the documentation and by previous releases.
	r.Mount("/eas", s.eas.Handler())
	r.Mount("/Microsoft-Server-ActiveSync", s.eas.Handler())

	// MAPI/HTTP (Outlook native). The mount is the prefix both endpoints
	// share: /mapi/emsmdb carries the ROPs a mailbox client sends and
	// /mapi/nspi the address book it browses, each holding its own Session
	// Context.
	r.Mount("/mapi", s.mapihttp.Handler())

	// With a web build present, the same server hosts the SPA: asset files are
	// served directly and every other GET is answered with the app shell, which
	// the client-side router then takes over. The API routes above win for their
	// exact paths, so this never shadows the API.
	if s.staticDir != "" {
		// The bundled StoryTold craft web builds live under /craft and are
		// served as ordinary static files. They are registered before the SPA
		// catch-all, which would otherwise redirect a locale-less path.
		r.Handle("/craft/*", s.craftAssets())
		r.Get("/*", s.serveSPA)
	}

	return r
}

// craftAssets serves the optional linchange-craft web builds. A deployment
// without the package gets a 404; the files API also reports availability so
// the UI warns before opening an editor frame.
func (s *Server) craftAssets() http.Handler {
	root := filepath.Join(s.staticDir, "craft")
	fileServer := http.FileServer(http.Dir(root))
	return http.StripPrefix("/craft/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".wasm") {
			w.Header().Set("Content-Type", "application/wasm")
		} else if strings.HasSuffix(r.URL.Path, ".js") {
			w.Header().Set("Content-Type", "text/javascript")
		}
		if strings.Contains(r.URL.Path, "/") && !strings.HasSuffix(r.URL.Path, "/") &&
			!strings.HasSuffix(r.URL.Path, "index.html") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		fileServer.ServeHTTP(w, r)
	}))
}

// webLocales are the shells the web build produces. angular.json defines them,
// and this list has to agree: each entry is a directory under the web root.
var webLocales = []string{"en", "it", "de", "pl"}

// serveSPA serves a real asset if one exists at the requested path and otherwise
// hands back the app shell, so /login and /second-factor work without a 404.
//
// Angular builds one shell per locale: /en/, /it/, /de/ and /pl/. A path without
// a locale is redirected to the visitor's preferred one, which keeps old links
// and the invitation URLs working.
func (s *Server) serveSPA(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if path == "/api" || strings.HasPrefix(path, "/api/") || path == "/healthz" {
		s.writeError(w, http.StatusNotFound, "not found")
		return
	}

	root := filepath.Clean(s.staticDir)
	rel := strings.Trim(path, "/")

	locale := ""
	for _, candidate := range webLocales {
		if rel == candidate || strings.HasPrefix(rel, candidate+"/") {
			locale = candidate
			rel = strings.TrimPrefix(strings.TrimPrefix(rel, candidate), "/")
			break
		}
	}

	// A path with no locale is either a real root asset (the web manifest, say)
	// or an old link. Real files are served; everything else moves under the
	// preferred locale.
	if locale == "" {
		if rel != "" {
			if rootFile, ok := webPath(root, rel); ok {
				if info, err := os.Stat(rootFile); err == nil && !info.IsDir() {
					s.serveFile(w, r, rootFile)
					return
				}
			}
		}
		target := "/" + preferredLanguage(r) + "/"
		if rel != "" {
			target += rel
		}
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusFound)
		return
	}

	base := filepath.Join(root, locale)
	shell := filepath.Join(base, "index.html")
	target := shell
	if rel != "" {
		full, ok := webPath(base, rel)
		if !ok {
			s.writeError(w, http.StatusNotFound, "not found")
			return
		}
		if info, err := os.Stat(full); err == nil && !info.IsDir() {
			target = full
		}
	}
	s.serveFile(w, r, target)
}

// webPath joins a URL-relative path onto a web root and reports whether the
// result stays inside that root.
//
// The request path is attacker-controlled and is not normalised by net/http or
// by chi, so it may contain "..", encoded separators or a leading slash. The
// only safe operation is to clean it and then prove containment with
// filepath.Rel; a prefix check on the joined string is not enough because
// "/root/web-evil" has "/root/web" as a prefix.
func webPath(root, rel string) (string, bool) {
	if strings.ContainsRune(rel, '\x00') {
		return "", false
	}
	clean := filepath.Clean("/" + filepath.FromSlash(rel))
	clean = strings.TrimPrefix(clean, string(filepath.Separator))
	full := filepath.Join(root, clean)
	inside, err := filepath.Rel(root, full)
	if err != nil {
		return "", false
	}
	if inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
		return "", false
	}
	return full, true
}

// serveFile writes one file from the web root, or a 404 when it is missing.
func (s *Server) serveFile(w http.ResponseWriter, r *http.Request, target string) {
	f, err := os.Open(target)
	if err != nil {
		s.writeError(w, http.StatusNotFound, "not found")
		return
	}
	defer f.Close()
	// Blender runs in a same-origin iframe and needs SharedArrayBuffer, which
	// requires the top-level page to be cross-origin isolated too. Only the
	// HTML shell gets the isolation headers; the API and static assets do not
	// need them.
	if filepath.Base(target) == "index.html" {
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		w.Header().Set("Cross-Origin-Embedder-Policy", "require-corp")
	}
	if stat, err := f.Stat(); err == nil {
		http.ServeContent(w, r, filepath.Base(target), stat.ModTime(), f)
		return
	}
	s.writeError(w, http.StatusNotFound, "not found")
}

// preferredLanguage is the UI language a browser should get. The explicit
// cookie wins; otherwise the first supported tag in Accept-Language decides.
// English is the source locale and the fallback.
func preferredLanguage(r *http.Request) string {
	if c, err := r.Cookie("linchange_lang"); err == nil {
		for _, locale := range webLocales {
			if c.Value == locale {
				return locale
			}
		}
	}
	for _, part := range strings.Split(r.Header.Get("Accept-Language"), ",") {
		tag := strings.ToLower(strings.TrimSpace(strings.SplitN(part, ";", 2)[0]))
		for _, locale := range webLocales {
			if strings.HasPrefix(tag, locale) {
				return locale
			}
		}
	}
	return "en"
}

// requireAuth validates the bearer access token and confirms the session it
// names is still live before the handler runs.
//
// The token proves the caller minted it; the session check proves it still may
// be used. Access tokens are a cache, and this is where the cache is checked.
func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := token.BearerToken(r.Header.Get("Authorization"))
		if err != nil {
			s.writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		_, sessionID, err := s.tokens.Parse(raw, token.TypeAccess)
		if err != nil {
			s.writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		// The signed token is only a cache of identity. Reload the session and
		// its current principal so demotions, forced password changes, mailbox
		// changes, disables and impersonation grants take effect immediately.
		session, err := s.sessions.Load(r.Context(), s.db, sessionID)
		if err != nil {
			s.writeError(w, http.StatusUnauthorized, "this sign-in is no longer active")
			return
		}
		principal := session.Principal
		principal.Authenticated = true

		if session.Impersonating != "" {
			// An impersonation session acts as the target for every data route,
			// while the auth control routes stay reachable so the administrator
			// can always sign out or end an impersonation whose grant was
			// revoked.
			permitted := s.policies.Impersonation.Allowed &&
				principal.Can(policy.ActionAdminister) == nil
			if permitted && s.policies.Impersonation.RequireGrant {
				active, err := store.NewImpersonationGrants().ActiveFor(
					r.Context(), s.db, session.Address, session.Impersonating)
				if err != nil {
					s.log.ErrorContext(r.Context(), "checking impersonation grant failed", "error", err)
					s.writeError(w, http.StatusInternalServerError, "the sign-in could not be verified")
					return
				}
				permitted = active
			}
			if !permitted {
				switch r.URL.Path {
				case "/api/v1/auth/stop-impersonating", "/api/v1/auth/logout", "/api/v1/auth/me":
					// Control routes use the session owner and do not expose data.
				default:
					s.writeError(w, http.StatusForbidden, "this impersonation is no longer permitted")
					return
				}
			} else {
				target, err := store.LoadPrincipal(r.Context(), s.db, session.Impersonating)
				if err != nil {
					s.writeError(w, http.StatusUnauthorized, "this sign-in is no longer active")
					return
				}
				target.Authenticated = true
				principal = target
			}
		}

		ctx := context.WithValue(r.Context(), principalKey, principal)
		ctx = context.WithValue(ctx, sessionIDKey, sessionID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// requirePasswordChanged refuses the data APIs while an account is under a
// forced password change.
//
// Login deliberately issues a session for such an account so the profile page
// can set a new password, and the token carries the flag. The web client
// redirects to that page, but a client calling the API directly must be refused
// too; otherwise the temporary password keeps full mailbox access. The profile,
// auth, theme and administration routes stay reachable, which is where the
// change is made and where the policy explicitly allows an administrator in.
func (s *Server) requirePasswordChanged(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if Principal(r.Context()).MustChangePassword {
			s.writeError(w, http.StatusForbidden, "change your password before using this account")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// securityHeaders adds the browser protections that apply to every response.
//
// The SPA stores bearer tokens in localStorage, so an injected script is
// immediately a credential theft; the CSP is deliberately restrictive. The
// inline style allowance is required by Angular component styles and the rich
// text editor, while scripts come only from this origin. Attachment and theme
// handlers overwrite the CSP with their own sandbox policy.
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	const csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data: blob:; font-src 'self' data:; media-src 'self' blob:; " +
		"connect-src 'self' ws: wss:; frame-src 'self' data: blob:; worker-src 'self' blob:; " +
		"frame-ancestors 'none'; object-src 'none'; base-uri 'self'; form-action 'self'"

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		if strings.HasPrefix(r.URL.Path, "/craft/") {
			// The craft apps are embedded in a same-origin iframe by the Files
			// page. Their CSP must allow being framed, and the browser needs
			// WebAssembly compilation and the inline bootstrap script.
			if strings.HasPrefix(r.URL.Path, "/craft/blender/") {
				// The zstd decoder is embedded as a data: WebAssembly module;
				// connect-src must allow fetching it.
				h.Set("Content-Security-Policy",
					"default-src 'self' data: blob:; script-src 'self' 'unsafe-inline' 'unsafe-eval' 'wasm-unsafe-eval'; "+
						"style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; "+
						"connect-src 'self' data: blob:; worker-src 'self' blob:; frame-ancestors 'self'")
			} else {
				h.Set("Content-Security-Policy",
					"default-src 'self' data: blob:; script-src 'self' 'unsafe-inline' 'unsafe-eval' 'wasm-unsafe-eval'; "+
						"style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; "+
						"connect-src 'self'; worker-src 'self' blob:; frame-ancestors 'self'")
			}
			// The SPA shell is cross-origin isolated so Blender's iframe can
			// use SharedArrayBuffer; every same-origin craft frame embedded by
			// it also needs COEP and CORP to be allowed to load.
			h.Set("Cross-Origin-Opener-Policy", "same-origin")
			h.Set("Cross-Origin-Embedder-Policy", "require-corp")
			h.Set("Cross-Origin-Resource-Policy", "same-origin")
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "SAMEORIGIN")
			h.Set("Referrer-Policy", "no-referrer")
			if s.requestIsHTTPS(r) {
				h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
			}
			next.ServeHTTP(w, r)
			return
		}
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		if s.requestIsHTTPS(r) {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

// recover turns a panic into a 500 instead of killing the connection, and keeps
// the request going if the handler recovers cleanly.
func (s *Server) recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("handler panicked", "error", rec, "path", r.URL.Path)
				s.writeError(w, http.StatusInternalServerError, "the server hit an unexpected error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// Principal returns the authenticated principal the middleware resolved, or the
// zero value if the handler ran outside it.
func Principal(ctx context.Context) policy.Principal {
	p, _ := ctx.Value(principalKey).(policy.Principal)
	return p
}

// SessionID returns the session the authenticated request belongs to.
func SessionID(ctx context.Context) string {
	id, _ := ctx.Value(sessionIDKey).(string)
	return id
}

// requestIsHTTPS reports whether the browser reached this request over TLS,
// either directly or through the configured TLS-terminating proxy. Forwarded
// headers are only considered when http_behind_tls_proxy is on and the TCP
// peer is a trusted proxy, so a direct client cannot spoof the scheme.
func (s *Server) requestIsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if !s.behindTLSProxy || !s.isTrustedProxyPeer(r.RemoteAddr) {
		return false
	}
	values := strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")
	proto := strings.TrimSpace(values[len(values)-1])
	return strings.EqualFold(proto, "https")
}

func (s *Server) isTrustedProxyPeer(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return false
	}
	ip = ip.Unmap().WithZone("")
	for _, prefix := range s.proxyPrefixes {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}

// clientIP resolves the caller's address. It prefers the value a proxy
// middleware (middleware.ClientIPFromXFF) has published, and otherwise parses
// the direct peer from RemoteAddr. When nothing resolves it fails closed to the
// zero address, which relaxes per-address lockout rather than inventing an IP.
func clientIP(r *http.Request) netip.Addr {
	if ip := middleware.GetClientIPAddr(r.Context()); ip.IsValid() {
		return ip
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return ip
}

// decodeJSON reads a small JSON body into v, rejecting unknown fields so a
// typo'd request fails loudly instead of being silently half-applied.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxAuthBody)
	defer r.Body.Close()
	return strictJSON(r).Decode(v)
}

// strictJSON decodes a body, rejecting unknown fields so a typo'd request fails
// loudly instead of being silently half-applied.
func strictJSON(r *http.Request) *json.Decoder {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec
}

// writeJSON encodes v as the response body.
func (s *Server) writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError is the one shape every failure response takes.
func (s *Server) writeError(w http.ResponseWriter, code int, message string) {
	s.writeJSON(w, code, map[string]string{"error": message})
}

// mapErrorCode returns the HTTP status code for an error.
//
// The policy denial codes map to 403, the store errors map to 404/409,
// everything else is 500 or 400 depending on whether it's a client or server
// fault. This keeps the logic in one place rather than scattered across handlers.
func mapErrorCode(err error) int {
	var denied *policy.Denied
	if errors.As(err, &denied) {
		switch denied.Code {
		case policy.CodeNotCalendarOwner, policy.CodeWorkgroupClosed,
			policy.CodeNotWorkgroupAdmin, policy.CodeFreeBusyHidden,
			policy.CodeNotAWorkgroupCalendar:
			return http.StatusForbidden
		default:
			return http.StatusForbidden
		}
	}
	if errors.Is(err, store.ErrNotFound) {
		return http.StatusNotFound
	}
	if errors.Is(err, store.ErrConflict) {
		return http.StatusConflict
	}
	if errors.Is(err, store.ErrLimit) {
		return http.StatusTooManyRequests
	}
	if errors.Is(err, calendar.ErrDenied) {
		return http.StatusForbidden
	}
	if errors.Is(err, calendar.ErrStale) {
		return http.StatusConflict
	}
	if errors.Is(err, calendar.ErrBadRequest) {
		return http.StatusBadRequest
	}
	if errors.Is(err, meetings.ErrInvalid) {
		return http.StatusBadRequest
	}
	if errors.Is(err, meetings.ErrDenied) {
		return http.StatusForbidden
	}
	if errors.Is(err, meetings.ErrExpired) || errors.Is(err, meetings.ErrCancelled) {
		return http.StatusGone
	}
	if errors.Is(err, ErrInvalid) {
		return http.StatusBadRequest
	}
	// Unknown: assume server error to be safe
	return http.StatusInternalServerError
}

// systemFromAddress is the no-reply sender service notices use. It is derived
// from the configured public address, never from a request header.
func systemFromAddress(publicURL, hostname string) string {
	host := strings.TrimSpace(hostname)
	if u, err := url.Parse(publicURL); err == nil && u.Hostname() != "" {
		host = u.Hostname()
	}
	if host == "" {
		host = "localhost"
	}
	return "noreply@" + host
}

func notFound(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "not found"})
}

func methodNotAllowed(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusMethodNotAllowed)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "method not allowed"})
}

// secondsUntil is a duration-to-seconds helper for the expires_in fields.
func secondsUntil(t time.Time) int64 {
	return int64(time.Until(t).Seconds())
}

// StartDriveMaintenance permanently removes trash that has sat past its
// retention window. The first pass runs immediately so a server that was
// offline for a while catches up on its first request cycle, then once a day.
// StartEmbeddings brings the AI search index up, with the server's context.
// It is a no-op when the deployment left the index off, and it never fails the
// server: an index that cannot start reports why and stays out of the way.
func (s *Server) StartEmbeddings(ctx context.Context) {
	if s.embeddings != nil {
		s.embeddings.Start(ctx)
	}
}

func (s *Server) StartDriveMaintenance(ctx context.Context) {
	if s.drive == nil {
		return
	}
	go func() {
		pass := func() {
			if err := s.drive.PurgeTrash(ctx); err != nil && ctx.Err() == nil {
				s.log.Warn("purging drive trash", "error", err)
			}
		}
		pass()
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pass()
			}
		}
	}()
}
