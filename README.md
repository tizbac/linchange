# linchange

**Self-hosted mail and groupware, in one process.**

[English](README.md) | [Italiano](README.it.md)

linchange is a self-hosted mail server with webmail, calendar, contacts,
meetings, chat and native Microsoft Exchange/Outlook compatibility. It is one
Go binary plus PostgreSQL; message bytes and attachments live in a
content-addressed blobstore on disk. There is no separate chat, meeting or
address-book service to install: everything ships in the same server.

> **Status:** active development. Keep backups and test upgrades before putting
> a new release into production.

## Contents

- [Features](#features)
- [Architecture](#architecture)
- [Ports](#ports)
- [Installation](#installation)
- [Configuration](#configuration)
- [First run and DNS](#first-run-and-dns)
- [Operations](#operations)
- [Development](#development)
- [Project layout](#project-layout)
- [License](#license)

## Features

### Mail

- **SMTP inbound** on port 25 with STARTTLS when a certificate is configured.
- **Authenticated submission** on 587 (STARTTLS) and 465 (implicit TLS), with
  sender-identity enforcement and per-user daily send limits.
- **IMAP/IMAPS and POP3/POP3S**, shared mailboxes, aliases with multiple
  targets, quotas, flags, threads, full-text search and attachments.
- **Outbound delivery queue** with per-domain concurrency, retries, delayed
  bounces (DSN), a smart-host option and DKIM signing.
- **Inbound authentication and filtering**: SPF, DKIM and DMARC verification,
  greylisting, per-source rate limiting, spam scoring with Junk/Reject
  thresholds and unknown-recipient rejection.
- **Per-domain inbound trust**: name the addresses or networks an external
  anti-spam service delivers from (mail from anywhere else is refused at RCPT
  time, and mail from a named relay is not re-checked against SPF, DKIM, DMARC
  or greylisting), and turn that service's verdict header — `X-Spam: YES`,
  for instance — into junk, rejection or discard with per-domain header rules.
- **Remote IMAP import** for migrating an existing mailbox.
- **PST/OST import** from the web client or with `linchange pst-import`, with
  folder-by-folder destination selection, 64 MiB transaction batches and
  duplicate-free re-runs. See [docs/pst-import.md](docs/pst-import.md).
- **Server-side rules**: conditions on sender, recipients, subject, body,
  headers, attachments, size and sender domain; actions to move, mark, forward
  or discard.

### Web client

- Angular single-page application for **mail, calendar, contacts, meetings,
  chat and administration**.
- English, Italian, German and Polish builds using Angular's own i18n
  (`@angular/localize`); the top bar switches language and remembers the
  choice, and a visitor who never picks one gets the language their browser
  asks for. A new language is a locale file in `web/src/locale`, an entry in
  `web/angular.json`, and the locale list in `internal/httpapi/server.go`.
- Light, dark and system themes, plus custom CSS themes uploaded as ZIPs by an
  administrator. The default can be set per organization or with `web.theme`;
  a user's own choice wins.
- A profile page to change the password, set a recovery email, enrol an
  authenticator app from a QR code with one-time recovery codes, and create or
  revoke **application passwords** for MailCraft, phones and other IMAP, SMTP,
  CalDAV and CardDAV clients.
- Conversation view, search, drafts, signatures, inline images, attachment
  handling and import progress.
- Two-factor authentication with TOTP and recovery codes, password reset,
  session management and domain-admin impersonation with a recorded reason.
- Administration for domains, users, aliases, shared mailboxes, workgroups,
  groups, quotas, impersonation grants, the outbound queue, the audit log and
  imports. Two roles reach it: a global administrator (`is_domain_admin`) sees
  every page, while an organization administrator administers only the users,
  aliases and shared mailboxes inside its own organization's domains.
- An organization can upload a logo in administration; it replaces the
  wordmark in the top bar and appears at the top of its meeting rooms.

### Calendar and meetings

- **CalDAV** for calendar clients, with shared calendars using an
  offer/accept model.
- Free/busy lookup, iCalendar import/export, iTIP invitations and RSVP, and
  inbound replies processed by mail.
- **Meetings** with email invitations, public RSVP pages, resend/cancel, and a
  full-screen meeting room with a Teams-style gallery and a collapsible chat
  sidebar. A guest joins from the invitation link without an account; camera
  and microphone are optional.
- **WebRTC calls** in the browser: media routed through the built-in server,
  so every participant keeps one connection and a room can grow to a hundred
  people. Each client receives up to ten camera or screen streams; audio
  follows the ten active speakers, and silent microphones send nothing.
  Screen sharing is a separate view-only feed, with hand raising and a
  presenter-controlled floor for one-way conferences and webinars.
- **Built-in STUN/TURN** by default, with short-lived TURN credentials and an
  option to point at an external ICE server instead.

### Contacts

- Personal address book, named books, and an organization directory.
- Sharing with people or groups through an offer the recipient must accept;
  read-only and read/write levels are enforced on every path.
- **CardDAV** for phones and desktop contact clients, plus web and composer
  autocomplete that shows which book each suggestion came from.
- **Outlook contact folders** through MAPI/HTTP, and organization-directory
  resolution through NSPI (GAL) and EWS `ResolveNames`.
- Automatic addition of recipients to the sender's personal book, with name
  backfill from received mail.

### Chat and presence

- Native chat over WebSocket, stored in the same database as mail: direct
  messages, ad-hoc groups, organization groups and meeting rooms.
- History, typing indicators and read receipts.
- File attachments in a room, stored in the content-addressed blob store and
  downloadable only by its members.
- Meeting rooms use the same signalling channel for WebRTC offers, answers and
  ICE candidates; no external chat or signalling service is involved.
- The meeting chat sits beside the video grid, so the conversation stays
  visible during the call instead of opening a separate page.

### Microsoft and Exchange compatibility

- **Autodiscover** at `/autodiscover/autodiscover.xml`.
- **EWS** at `/ews/exchange.asmx` for mail, calendar and directory name
  resolution.
- **Exchange ActiveSync** at `/Microsoft-Server-ActiveSync`, with `/eas` as a
  short alias, for Outlook and mobile mail and calendar clients.
- **MAPI/HTTP** at `/mapi` with the mailbox (`emsmdb`) and address-book
  (`nspi`) endpoints, so Outlook can use native mail and contact folders.

Compatibility notes:

- ActiveSync currently covers mail and calendar; contacts are served by
  CardDAV and MAPI.
- EWS exposes mail, calendar and name resolution; it does not model a separate
  contacts folder.
- Outlook contact groups (distribution lists) and contact photos are not yet
  mapped to MAPI properties.

### Security and operations

- Argon2id password hashing, short-lived JWT access tokens and refresh sessions.
- TOTP second factor with encrypted secrets at rest and recovery codes.
- Per-account and per-IP login lockouts.
- LDAP/Active Directory authentication and periodic directory reconciliation.
- Audit logging, impersonation grants and a reason requirement.
- ACME (Let's Encrypt) or static PEM certificates.
- DKIM private keys encrypted at rest.
- PostgreSQL schema migrations applied at startup or by the setup wizard.
- Packaging as a `.deb` (Docker-based builder included) and a multi-stage
  Docker image.

### Transport security and protocol authentication

- **TLS is opt-in, not implied by installing linchange.** The sample
  configuration enables plaintext HTTP, IMAP and POP3 and leaves the
  implicit-TLS listeners disabled until a certificate is configured. In
  production, configure `listeners.https` (or terminate TLS at a reverse
  proxy), enable the TLS-only listeners, and do not expose the plaintext ports
  to untrusted networks. CalDAV, CardDAV, EWS, EAS and MAPI use HTTP Basic
  authentication and must be behind TLS. See
  [Configuration](#configuration) and the comments in
  `config/linchange.example.yaml`.
- **Two-factor authentication covers the web sign-in; mail clients use
  application passwords.** IMAP, POP3, SMTP submission, CalDAV, CardDAV, EWS,
  EAS and MAPI do not ask for a TOTP code. Instead, a client uses an
  application password created from the account's profile page (or approved
  through the web page a client opens). Each is named for where it is used and
  can be revoked without changing the account password. The account password
  is **not accepted** by those protocols by default; an organization's
  administrator may allow it for that organization alone (Admin >
  Organizations > General), and a person who has enabled two-factor
  authentication always has to use an application password in a mail client.
  Keep the protocols behind TLS and network controls in any case.
- **Application-password approvals happen in the browser.** A client asks the
  server for a short approval, opens the server's own page, and the person
  signs in there (with the second factor when enrolled) and allows it. The
  client receives a password of its own; it never sees the account password.
- **Protocol logins are rate-limited per login address.** After
  `auth.protocol_lockout.max_attempts` wrong passwords within
  `auth.protocol_lockout.window`, further attempts for that login are refused
  for `auth.protocol_lockout.duration`. The defaults are 10 attempts, 5
  minutes and 5 minutes; set `max_attempts: 0` to disable the limit. A
  successful login clears the counter. This is separate from the stricter
  browser-login lockout in `auth.lockout`.

## Architecture

linchange is a single Go process. Every protocol listener, the HTTP API, the
web application and the background workers share one configuration, one
database and one set of services. That is deliberate: a mailbox, a calendar
event and a contact card have one representation, so a change made through
IMAP, the web client, CalDAV, CardDAV, EWS or Outlook is visible everywhere
else immediately.

```mermaid
flowchart TB
    subgraph Clients
        Browser["Web browser"]
        MailClient["IMAP / POP3 / SMTP client"]
        Outlook["Outlook / Exchange client"]
        DAVClient["CalDAV / CardDAV client"]
        Mobile["ActiveSync device"]
    end

    subgraph Linchange["linchange - one Go process"]
        HTTP["HTTP / HTTPS<br/>REST API + web app"]
        Compat["Autodiscover<br/>EWS + EAS"]
        MAPI["MAPI/HTTP<br/>EMSMDB + NSPI"]
        DAV["CalDAV + CardDAV"]
        SMTPIn["SMTP inbound<br/>:25"]
        Submission["Submission<br/>:587 / :465"]
        IMAP["IMAP<br/>:143 / :993"]
        POP3["POP3<br/>:110 / :995"]
        Delivery["Outbound delivery<br/>DKIM - retries - DSN"]
        Workers["LDAP sync<br/>IMAP import"]
        Chat["Chat hub<br/>WebRTC signalling"]
        Turn["STUN / TURN"]
    end

    subgraph Data
        PG[("PostgreSQL<br/>users, mail metadata,<br/>calendar, contacts, chat")]
        Blobs[("Blobstore<br/>RFC 5322 messages<br/>and attachments")]
    end

    Browser --> HTTP
    MailClient --> SMTPIn
    MailClient --> Submission
    MailClient --> IMAP
    MailClient --> POP3
    Outlook --> Compat
    Outlook --> MAPI
    DAVClient --> DAV
    Mobile --> Compat

    HTTP --> DAV
    HTTP --> MAPI
    HTTP --> Compat
    HTTP --> Chat
    Chat --> Turn

    SMTPIn --> PG
    SMTPIn --> Blobs
    Submission --> Delivery
    Delivery --> PG
    Delivery --> Blobs
    IMAP --> PG
    IMAP --> Blobs
    POP3 --> PG
    DAV --> PG
    MAPI --> PG
    Compat --> PG
    Workers --> PG
    PG --- Blobs
```

### Components

| Area | Package / directory | Responsibility |
| --- | --- | --- |
| Inbound mail | `internal/inbound` | SMTP :25, SPF/DKIM/DMARC, greylisting, spam score, local delivery |
| Submission | `internal/smtpd` | Authenticated SMTP :587/:465, sender identity, daily limits |
| Outbound mail | `internal/delivery` | Queue, MX/smart-host delivery, retries, DSN, DKIM signing |
| Mail access | `internal/imapd`, `internal/pop3d` | IMAP/POP3, flags, quotas, shared mailboxes |
| Mail model | `internal/webmail`, `internal/mail` | Message storage, search, reading, rules, composition |
| HTTP API | `internal/httpapi` | REST API, SPA host, WebSocket chat, ICE endpoint |
| Calendar | `internal/calendar`, `internal/caldav` | Events, free/busy, iTIP, CalDAV, sharing |
| Meetings | `internal/meetings` | Invitations, RSVP, meeting rooms, WebRTC signalling |
| Contacts | `internal/contacts`, `internal/carddav` | vCards, books, shares, CardDAV, autocomplete |
| Exchange compatibility | `internal/mapihttp`, `internal/ews`, `internal/eas`, `internal/autodiscover` | Outlook, EWS, ActiveSync and Autodiscover |
| Calls | `internal/webrtc`, `internal/chat` | STUN/TURN, ICE credentials, chat hub |
| Identity | `internal/auth`, `internal/ldap*`, `internal/store` | Passwords, tokens, TOTP, LDAP, principals |
| Storage | `internal/store`, `internal/blobstore`, `migrations` | PostgreSQL repositories, migrations, content-addressed blobs |
| Web client | `web/` | Angular application |
| Packaging | `package-docker.sh`, `package.sh`, `Dockerfile`, `packaging/` | Debian package and container image |

### Data and consistency

- **PostgreSQL is the source of truth** for accounts, domains, mailboxes,
  folder metadata, search indexes, calendar events, contacts, shares, chat,
  meetings, rules, quotas and audit entries.
- **Message bytes** are stored once in a content-addressed blobstore and
  referenced by SHA-256 from the `messages` table. IMAP, POP3, webmail, EWS and
  EAS all read the same bytes.
- **Calendars are iCalendar and contacts are vCard** underneath the relational
  projections. The projection is derived, not a second copy: CalDAV, CardDAV,
  the web UI and the Exchange surfaces edit the same record.
- **Migrations** are embedded in the binary and applied by `internal/store`;
  the schema version is checked on startup when auto-migration is disabled.
- The deployment model is **one active linchange process per database**.
  PostgreSQL may be a managed service on another host; the blobstore and the
  TLS/ACME cache are local to that process.

### Inbound mail flow

```mermaid
sequenceDiagram
    autonumber
    participant MTA as Remote MTA
    participant SMTP as linchange SMTP :25
    participant Check as relay allow-list<br/>SPF / DKIM / DMARC<br/>greylisting / score
    participant DB as PostgreSQL
    participant Blob as Blobstore
    participant User as IMAP / webmail / EWS

    MTA->>SMTP: EHLO, STARTTLS, MAIL FROM, RCPT TO
    SMTP->>Check: authenticate sender and score message
    Check-->>SMTP: accept, junk or reject
    SMTP->>DB: resolve recipient, check quota, insert metadata
    SMTP->>Blob: store RFC 5322 bytes once
    SMTP-->>MTA: 250 accepted
    User->>DB: list, search, fetch metadata
    User->>Blob: read message and attachments
```

## Ports

The defaults in `config/linchange.example.yaml`:

| Port | Protocol | Service | Notes |
| --- | --- | --- | --- |
| `25` | TCP | SMTP inbound | Must be reachable from the internet for MX delivery |
| `587` | TCP | Submission | STARTTLS + AUTH |
| `465` | TCP | Submission (implicit TLS) | Requires a certificate; set the address empty to disable |
| `143` | TCP | IMAP | STARTTLS when a certificate is present |
| `993` | TCP | IMAPS | Requires a certificate; set the address empty to disable |
| `110` | TCP | POP3 | STARTTLS when a certificate is present |
| `995` | TCP | POP3S | Requires a certificate; set the address empty to disable |
| `80` | TCP | ACME HTTP-01 | Only when `tls.acme.enabled` is true |
| `8080` | TCP | HTTP API + web app | Native default; put a reverse proxy in front for 443 |
| `443` | TCP | HTTPS | Reverse proxy, or the `https` listener when configured |
| `3478` | UDP + TCP | STUN/TURN | Built-in calls relay |
| `49152`-`49251` | UDP | TURN relay allocations | Every port in the range must be reachable |

Do **not** expose PostgreSQL (`5432`) to the internet. If you use the Docker
demo, the host ports are deliberately shifted (`5025`, `5587`, `5143`, ...);
see `docker-compose.yml`.

## Installation

### Requirements

- A Linux server. Debian 13 or Ubuntu 24.04+ is the recommended target for the
  `.deb`; systemd is used for service management.
- **PostgreSQL 14 or newer** (18 is used in the Docker examples).
- A hostname with an `A` record pointing at the server, a matching `PTR`
  record, and an `MX` record for each hosted mail domain.
- TLS: a Let's Encrypt account reachable on port 80, or a certificate/key pair.
- Outbound TCP 25 and DNS access for outbound delivery; many hosting providers
  block outbound port 25 by default, so check that before going live.
- For building from source only: **Go 1.27.5+** and **Node.js 22.22+**.

### Debian/Ubuntu package (recommended)

Build the package on a machine with Docker:

```bash
git clone https://github.com/tizbac/linchange.git
cd linchange
./package-docker.sh
```

The builder writes `dist/linchange_<version>_<arch>.deb`. Copy it to the
server (the glob below assumes `amd64`; use your architecture otherwise), then:

```bash
# 1. Install the package; PostgreSQL comes with it
sudo apt install ./dist/linchange_*_amd64.deb

# 2. Configure the server (skip if postinst already ran the wizard)
sudo linchange setup --config /etc/linchange/linchange.yaml

# 3. Start it
sudo systemctl enable --now linchange
```

The package's `postinst` starts PostgreSQL (which it installs) and waits for
the cluster before offering the wizard, so the database answers when the wizard
needs it. The wizard can create the `linchange` role and database itself and
generate a random password, writing it into the configuration file; in that case
the only database answer left is the encryption mode. An unattended run does
the same with:

```bash
sudo linchange setup --config /etc/linchange/linchange.yaml --non-interactive \
  --create-database \
  --hostname mail.example.com --public-ip 203.0.113.10 \
  --domain example.com --tls none \
  --admin-email admin@example.com --admin-password-stdin < password.txt
```

The wizard asks for the hostname, public IP, hosted domain, protocols, TLS mode
and the first administrator account; it applies the database schema and creates
the admin. For a database elsewhere, create the role and database first and pass
`--db-host`, `--db-user` and the password.

If you prefer to create the first administrator separately:

```bash
sudo linchange create-admin \
  --config /etc/linchange/linchange.yaml \
  --email admin@example.com
```

Check the service and open the web interface:

```bash
systemctl status linchange
curl http://127.0.0.1:8080/healthz   # or the HTTP port chosen by the wizard
```

The package installs:

| Path | Contents |
| --- | --- |
| `/usr/bin/linchange` | Server binary, `setup` and `create-admin` |
| `/usr/share/linchange/web` | Built web application |
| `/etc/linchange/linchange.example.yaml` | Fully commented example configuration |
| `/etc/linchange/linchange.yaml` | Generated configuration (0600, not shipped) |
| `/var/lib/linchange` | Blobstore, ACME cache and runtime data |
| `/var/log/linchange` | Log directory, when file logging is enabled |
| `/usr/lib/systemd/system/linchange.service` | systemd unit |

### Docker demo (evaluation)

The demo script builds the image, starts PostgreSQL and a demo instance, and
prints the credentials:

```bash
./run-demo.sh
```

It publishes non-standard host ports so it can run beside a real mail server:

- Web: `http://localhost:58080`
- Admin: `admin@localhost` / `DemoAdmin123!` (demo only)
- Host ports: `5025` SMTP, `5587` submission, `5143` IMAP, `5110` POP3,
  `58080` HTTP, `53478` TURN.

Do not expose the demo to the internet or reuse its credentials.

### Docker (production outline)

The container path needs a complete configuration file. Start from the
Docker-oriented example and fill in the deployment values:

```bash
cp config/linchange.docker.yaml config/linchange.yaml
$EDITOR config/linchange.yaml
```

At minimum set:

- `server.hostname`, `server.public_ip` and `server.data_dir`
- `database.url` (the compose file uses the `postgres` service name)
- `auth.jwt.secret`, `auth.encryption_key` and
  `mail.dkim_private_key_encryption_key`, wired to `JWT_SECRET`,
  `AUTH_ENCRYPTION_KEY` and `DKIM_ENCRYPTION_KEY`
- the database password via `DB_PASSWORD`

The encryption keys are required because TOTP and DKIM signing are enabled by
default; the server refuses to start without them. Then:

```bash
export JWT_SECRET="$(openssl rand -base64 32)"
export DB_PASSWORD='replace-with-a-strong-password'
export AUTH_ENCRYPTION_KEY="$(openssl rand -base64 32)"
export DKIM_ENCRYPTION_KEY="$(openssl rand -base64 32)"
docker compose --profile production up -d --build
```

The compose file maps standard container ports to the shifted host ports listed
above. The sample serves HTTP on 8080 for a reverse proxy and leaves the
TLS-only listeners (HTTPS, 465, 993, 995) disabled until a certificate is
configured. Terminate TLS at a reverse proxy, or provide
`tls.cert_file`/`tls.key_file` (or ACME) and set their addresses to `:8443`,
`:465`, `:993` and `:995`. The production profile is `linchange`;
`docker compose up -d` alone starts only PostgreSQL.

### Build from source

```bash
git clone https://github.com/tizbac/linchange.git
cd linchange
make up             # PostgreSQL on 127.0.0.1:55432
make dev-config     # generates linchange.dev.yaml and .env
make all            # server + web build
set -a; . ./.env; set +a
./bin/linchange --config linchange.dev.yaml \
  --web-dir web/dist/linchange-web/browser
```

For frontend development, run the API with `make dev` and the Angular dev
server separately:

```bash
cd web && npm start
```

The dev server proxies `/api` to `http://127.0.0.1:8080`. See
`web/proxy.conf.json`.

## Configuration

- The server requires `--config <path>`; there are no implicit defaults that
  would accept mail for an unconfigured domain.
- `config/linchange.example.yaml` is the complete, commented reference. Every
  value in it is a built-in default unless stated otherwise.
- `${VAR}` and `${VAR:-fallback}` are expanded from the environment. A
  reference with no value and no fallback is a startup error, so a missing
  secret fails immediately.
- The wizard writes a 0600 file with generated secrets. Keep it out of version
  control.
- Validate a file without starting the server:

```bash
linchange --config /etc/linchange/linchange.yaml --check-config
```

Required secrets are `auth.jwt.secret`, `auth.encryption_key` (when TOTP is
enabled) and `mail.dkim_private_key_encryption_key` (when DKIM signing is on).
Changing `auth.jwt.secret` signs everyone out; changing the encryption keys
makes existing TOTP enrolments and stored DKIM keys unreadable.

## First run and DNS

1. Point `mail.example.com` at the server and give the public address a
   matching PTR record. Outbound receivers reject mail without a matching
   forward and reverse DNS pair.
2. Publish an MX record for every hosted domain:

   ```dns
   example.com.        MX   10 mail.example.com.
   mail.example.com.   A    203.0.113.10
   10.113.0.203.in-addr.arpa. PTR mail.example.com.
   ```

3. Publish SPF and DMARC. A strict starting point:

   ```dns
   example.com. TXT "v=spf1 mx -all"
   _dmarc.example.com. TXT "v=DMARC1; p=quarantine; rua=mailto:postmaster@example.com"
   ```

4. Add the DKIM public key for the domain's selector in the admin panel
   (Domains → DKIM selector). The server signs outbound mail with the matching
   private key.
5. Sign in with the administrator created by the wizard, add domains and users,
   and open `/admin` for the management views.

If you use ACME, make sure port 80 is reachable and the hostname resolves to
this server before starting the service.

## Operations

### Backup

Back up both the database and the data directory:

```bash
pg_dump -Fc linchange > linchange-$(date +%F).dump
sudo tar czf linchange-data-$(date +%F).tgz \
  /var/lib/linchange /etc/linchange/linchange.yaml
```

The blobstore contains the message bytes and attachments; the database alone
is not a complete backup. Keep the configuration backup private: it contains
the database password and the encryption keys.

### Upgrade

```bash
sudo apt install ./dist/linchange_<new-version>_amd64.deb
```

The package restarts a running service and applies pending database migrations
when `database.auto_migrate` is enabled. Back up first, and read the release
notes for schema or configuration changes.

### Logs and health

```bash
journalctl -u linchange -f
curl http://127.0.0.1:8080/healthz
```

The admin panel also exposes the outbound queue and the audit log. The queue
keeps a successful send for one hour, hides it unless **Show sent** is ticked,
keeps permanent failures and bounces for 15 days, and leaves queued, sending and
deferred messages until they settle. **Delete filtered** removes exactly the
rows the current tags, sender and search select.

## Development

```bash
make help                 # all targets
make test-unit            # tests that need no database
make up                   # PostgreSQL for the integration suite
make test                 # unit + integration tests
cd web && npm run e2e     # Playwright end-to-end suite
```

The end-to-end suite starts its own stack on `127.0.0.1:18080` with a separate
database and non-standard ports; see `web/e2e/stack.sh`.

Publishing a GitHub release runs `.github/workflows/release-deb.yml`, which
builds the `.deb` with `package-docker.sh`, checks that both locale shells are
present, uploads the package as a workflow artifact, and attaches it to the
release.

## Project layout

```text
cmd/linchange/        server entry point, setup wizard, create-admin
config/               configuration types, validation, examples
internal/             server packages (protocols, services, storage)
migrations/           PostgreSQL schema migrations
web/                  Angular web client and Playwright tests
packaging/debian/     maintainer scripts shared by both packagers
docs/                 protocol and feature notes
Dockerfile            multi-stage runtime image
Dockerfile.build      Debian package builder image
package-docker.sh     build a .deb inside Docker (recommended)
package.sh            build a .deb with local Go/Node toolchains
```

## License

linchange is free software: you can redistribute it and/or modify it under the
terms of the GNU Affero General Public License as published by the Free Software
Foundation, either version 3 of the License, or (at your option) any later
version.

Section 13 of the AGPL requires anyone who runs a modified version of linchange
as a network service to offer the users of that service the Corresponding
Source code of their modifications.

See [LICENSE](LICENSE) for the full text. Upstream source code:
<https://github.com/tizbac/linchange>.

Copyright (C) 2026 linchange contributors.
