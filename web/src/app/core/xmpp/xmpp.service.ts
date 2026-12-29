import { HttpClient } from '@angular/common/http';
import { Injectable, inject, signal } from '@angular/core';
import { firstValueFrom } from 'rxjs';
import { AuthService } from '../auth/auth.service';

// The XMPP service is the web client's bridge to the built-in chat server.
//
// The web UI never sees an application password: the session mints a
// short-lived web credential (POST /xmpp/credential) and the embedded
// converse.js client signs in to the server's WebSocket endpoint with it. The
// credential is revoked on sign-out; it expires on its own besides.
const API = '/api/v1';
const CONVERSE_JS = '/xmpp/converse.min.js';
const CONVERSE_CSS = '/xmpp/converse.min.css';
const ASSETS_PATH = '/xmpp';
// The name of the bridge plugin registerBridge adds; the initialize configs
// whitelist it so converse initializes it along with the core plugins.
const BRIDGE_PLUGIN = 'linchange-bridge';

export interface XmppConfig {
  domain: string;
  conference: string;
  websocket_path: string;
  // The signer's own JID. The signed-in config carries it; a guest's does not
  // — their JID comes with the guest credential instead.
  jid?: string;
}

export interface XmppRoom {
  jid: string;
  title: string;
  domain: string;
  org_default: boolean;
  created_by: string;
}

// converse is the global the vendored bundle defines; the fork is built for
// browsers and has no module entry point the app consumes. The public global
// exposes initialize and the plugin registry — not the API namespace: rooms
// are joined through the auto_join_rooms setting, and the one thing the app
// needs the API for (tearing the session down) goes through a bridge plugin,
// the documented extension point through which every plugin is handed the
// private _converse object with its API.
declare global {
  // eslint-disable-next-line no-var
  var converse: any;
}

@Injectable({ providedIn: 'root' })
export class XmppService {
  private readonly http = inject(HttpClient);
  private readonly auth = inject(AuthService);

  private scriptPromise: Promise<void> | null = null;
  private initialized = false;
  // The element the client currently renders into. The panel can be taken off
  // the page and put back (a full-screen route unmounts the shell), and a
  // client rendered into a detached element shows nothing — a start into a
  // different element tears the old session down and starts fresh.
  private container: HTMLElement | null = null;
  // The private API the bridge plugin hands over: the public global has no
  // API namespace, and stopping the session is the one thing that needs it.
  private api: any = null;
  private bridgeRegistered = false;

  // The bottom widget and the Chat app share one converse instance: the widget
  // owns it and these two signals decide how it is presented. The widget's own
  // button flips widgetOpen; the /apps/chat route flips widgetExpanded, which
  // grows the same panel to the whole viewport.
  readonly widgetOpen = signal(false);
  readonly widgetExpanded = signal(false);

  config(): Promise<XmppConfig> {
    return firstValueFrom(this.http.get<XmppConfig>(`${API}/xmpp/config`));
  }

  rooms(): Promise<{ rooms: XmppRoom[] }> {
    return firstValueFrom(this.http.get<{ rooms: XmppRoom[] }>(`${API}/xmpp/rooms`));
  }

  createRoom(title: string): Promise<{ jid: string; title: string }> {
    return firstValueFrom(this.http.post<{ jid: string; title: string }>(`${API}/xmpp/rooms`, { title }));
  }

  joinRoom(jid: string): Promise<void> {
    return firstValueFrom(
      this.http.post<void>(`${API}/xmpp/rooms/${encodeURIComponent(jid)}/join`, {}),
    );
  }

  // loadConverse loads the vendored bundle and its stylesheet once.
  loadConverse(): Promise<void> {
    if (this.scriptPromise) return this.scriptPromise;
    this.scriptPromise = new Promise<void>((resolve, reject) => {
      if (!document.querySelector(`link[href="${CONVERSE_CSS}"]`)) {
        const link = document.createElement('link');
        link.rel = 'stylesheet';
        link.href = CONVERSE_CSS;
        document.head.appendChild(link);
      }
      const existing = document.querySelector<HTMLScriptElement>(`script[src="${CONVERSE_JS}"]`);
      if (existing) {
        // The bundle may already be loaded by another tab's component.
        if (globalThis.converse) return resolve();
        existing.addEventListener('load', () => resolve());
        existing.addEventListener('error', () => reject(new Error('converse.js failed to load')));
        return;
      }
      const script = document.createElement('script');
      script.src = CONVERSE_JS;
      // The vendored bundle is an ES module: it loads its locale and plugin
      // chunks with import() and reads import.meta for its public path, so a
      // classic script tag cannot even parse it, let alone run it.
      script.type = 'module';
      script.async = true;
      script.onload = () => resolve();
      script.onerror = () => reject(new Error('converse.js failed to load'));
      document.head.appendChild(script);
    });
    return this.scriptPromise;
  }

  // registerBridge hands the private API over through the plugin extension
  // point: converse.initialize copies { _converse } onto every registered
  // plugin before calling its initialize, so the bridge captures the API from
  // there. It is registered once per page — the registry refuses a second
  // plugin of the same name — but its initialize runs on every
  // converse.initialize, refreshing the captured API after a teardown. The
  // initialize configs whitelist it, since plugins outside the core list are
  // not initialized by default.
  private registerBridge(): void {
    if (this.bridgeRegistered) return;
    this.bridgeRegistered = true;
    const service = this;
    globalThis.converse.plugins.add(BRIDGE_PLUGIN, {
      initialize(this: any) {
        const api = this?._converse?.api;
        if (api) service.api = api;
      },
    });
  }

  // startChat signs the embedded client in and renders it into container.
  // The client runs in converse's embedded view mode: it renders its whole UI
  // into the given element, which is what both presentations need — the bottom
  // widget's panel and the Chat app's full viewport are the same element,
  // restyled.
  async startChat(container: HTMLElement): Promise<void> {
    if (this.initialized) {
      if (this.container === container) return;
      // The element the client rendered into is gone; the session it holds
      // belongs to that element, so it is torn down and a fresh one starts
      // into the new element.
      this.stopChat();
    }
    const user = this.auth.user();
    if (!user) throw new Error('not signed in');
    await this.loadConverse();
    const [cfg, cred] = await Promise.all([
      this.config(),
      firstValueFrom(this.http.post<{ token: string }>(`${API}/xmpp/credential`, {})),
    ]);
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    // The organization-wide room, keyed the way the server keys it: the first
    // label of the deployment's domain under the conference domain. The server
    // prepares the room for every member at sign-in, so the client can join it
    // as soon as the connection is up.
    const orgRoom = `${cfg.domain.split('.')[0]}@${cfg.conference}`;
    this.registerBridge();
    globalThis.converse.initialize({
      // The embedded view mode renders the client into this element; "root" is
      // where converse looks for (or creates) its converse-root.
      root: container,
      view_mode: 'embedded',
      // The session's credential, not an application password: the web UI
      // signs in to XMPP with the credential this endpoint minted.
      authentication: 'login',
      auto_login: true,
      jid: user,
      password: cred.token,
      websocket_url: `${proto}//${location.host}${cfg.websocket_path}`,
      // The linchange theme, light and dark; the fork follows the app's
      // data-theme instead of the OS preference.
      theme: 'linchange',
      dark_theme: 'linchange-dark',
      assets_path: ASSETS_PATH,
      // Rooms live under conference.<domain>; lock the client to them so the
      // room search does not wander off the deployment.
      muc_domain: cfg.conference,
      allow_logout: false,
      auto_away: 0,
      auto_xa: 0,
      // The embedded client is part of the app, not a standalone window:
      // keep its own navigation out of the URL.
      enable_url_routing: false,
      // One chat, the one auto-joined below: converse's embedded view mode
      // drops the controlbox entirely for a singleton, so the room takes the
      // whole panel instead of squeezing beside a roster.
      singleton: true,
      // Chat works the moment the client is up: the org room joins itself
      // once the connection is established, no discovery step. The room joins
      // under the account's local part — the client has no profile nick of
      // its own to fall back to.
      auto_join_rooms: [{ jid: orgRoom, nick: user.split('@')[0] }],
      // Message archive on: the server keeps the history, the client pages it.
      muc_history_max_stanzas: 50,
      // The teardown bridge is not a core plugin; allow it explicitly. OMEMO
      // is off: the suite's chat is archived server-side by design, and the
      // encryption library is not vendored with the bundle. The chatview
      // plugin is not core either: it is what puts the paperclip — and the
      // XEP-0363 upload flow behind it — in the composer's toolbar.
      whitelisted_plugins: [BRIDGE_PLUGIN, 'converse-chatview'],
      blacklisted_plugins: ['converse-omemo'],
    });
    this.initialized = true;
    this.container = container;
  }

  // stopChat tears the client down (sign-out, leaving a meeting room). The
  // public global has no teardown method; the bridge plugin's API does. The
  // next initialize builds a fresh connection, so the tear-down never leaves
  // the client unusable.
  stopChat(): void {
    if (!this.initialized) return;
    try {
      this.api?.connection?.destroy?.();
    } catch {
      // A torn-down client has nothing left to destroy.
    }
    this.initialized = false;
    this.container = null;
  }

  // startMeetingChat signs a meeting participant into the meeting's XMPP room
  // and renders the client in container. The credentials are the caller's: a
  // signed-in participant's web credential, or an invitee's guest credential
  // from the invitation link. The room opens as soon as the connection is up.
  async startMeetingChat(
    container: HTMLElement,
    opts: { jid: string; password: string; roomJid: string; cfg?: XmppConfig },
  ): Promise<void> {
    // The meeting room owns the page's one converse instance: whatever the
    // widget was showing is torn down first, since the call room is a
    // full-screen route the widget is not rendered on anyway.
    this.stopChat();
    await this.loadConverse();
    // An invitee has no session to ask the signed-in config endpoint, so the
    // caller hands them the guest-flavoured config they fetched with their
    // invitation token; everyone else fetches their own.
    const cfg = opts.cfg ?? (await this.config());
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    this.registerBridge();
    globalThis.converse.initialize({
      // The embedded view mode renders the client into the meeting sidebar's
      // host element.
      root: container,
      view_mode: 'embedded',
      authentication: 'login',
      auto_login: true,
      jid: opts.jid,
      password: opts.password,
      websocket_url: `${proto}//${location.host}${cfg.websocket_path}`,
      theme: 'linchange-dark',
      dark_theme: 'linchange-dark',
      assets_path: ASSETS_PATH,
      muc_domain: cfg.conference,
      allow_logout: false,
      auto_away: 0,
      auto_xa: 0,
      enable_url_routing: false,
      singleton: true,
      // The meeting's room opens itself once the connection is up, under the
      // account's local part; converse retries the join if the connection
      // drops and comes back.
      auto_join_rooms: [{ jid: opts.roomJid, nick: opts.jid.split('@')[0] }],
      // The teardown bridge is not a core plugin; allow it explicitly. OMEMO
      // is off here as in the widget: the meeting chat is archived too. The
      // chatview plugin brings the paperclip and the upload flow, as in the
      // widget.
      whitelisted_plugins: [BRIDGE_PLUGIN, 'converse-chatview'],
      blacklisted_plugins: ['converse-omemo'],
    });
    this.initialized = true;
    this.container = container;
  }
}
