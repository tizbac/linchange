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

export interface XmppConfig {
  domain: string;
  conference: string;
  websocket_path: string;
  jid: string;
}

export interface XmppRoom {
  jid: string;
  title: string;
  domain: string;
  org_default: boolean;
  created_by: string;
}

// converse is the global the vendored bundle defines; the fork is built for
// browsers and has no module entry point the app consumes.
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
      script.async = true;
      script.onload = () => resolve();
      script.onerror = () => reject(new Error('converse.js failed to load'));
      document.head.appendChild(script);
    });
    return this.scriptPromise;
  }

  // startChat signs the embedded client in and renders it into container.
  // viewMode is converse's own: "fullbox" fills the page, "overlayed" floats
  // in a panel, which is what the bottom widget uses.
  async startChat(container: HTMLElement, viewMode: 'fullbox' | 'overlayed' = 'fullbox'): Promise<void> {
    if (this.initialized) return;
    const user = this.auth.user();
    if (!user) throw new Error('not signed in');
    await this.loadConverse();
    const [cfg, cred] = await Promise.all([
      this.config(),
      firstValueFrom(this.http.post<{ token: string }>(`${API}/xmpp/credential`, {})),
    ]);
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    globalThis.converse.initialize({
      root_element: container,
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
      view_mode: viewMode,
      // Rooms live under conference.<domain>; lock the client to them so the
      // room search does not wander off the deployment.
      muc_domain: cfg.conference,
      allow_logout: false,
      auto_away: 0,
      auto_xa: 0,
      // The embedded client is part of the app, not a standalone window:
      // keep its own navigation out of the URL.
      enable_url_routing: false,
      singleton: false,
      // Message archive on: the server keeps the history, the client pages it.
      muc: { history: { max_size: 50 } },
    });
    this.initialized = true;
    // Open the organization-wide room once connected: chat works the moment
    // the client is up, with no discovery step. The server prepares the room
    // for every member of the domain at sign-in.
    const orgRoom = `${cfg.domain.split(".")[0]}@${cfg.conference}`;
    globalThis.converse.api.listen.on('connected', () => {
      try {
        globalThis.converse.api.rooms.open(orgRoom);
      } catch {
        // The room may already be open.
      }
    });
  }

  // stopChat tears the client down (sign-out, tab close).
  stopChat(): void {
    if (!this.initialized) return;
    try {
      globalThis.converse?.api?.connection?.destroy?.();
    } catch {
      // A torn-down client has nothing left to destroy.
    }
    this.initialized = false;
  }

  // startMeetingChat signs a meeting participant into the meeting's XMPP room
  // and renders the client in container. The credentials are the caller's: a
  // signed-in participant's web credential, or an invitee's guest credential
  // from the invitation link. The room opens as soon as the connection is up.
  async startMeetingChat(
    container: HTMLElement,
    opts: { jid: string; password: string; roomJid: string },
  ): Promise<void> {
    // The meeting room owns the page's one converse instance: whatever the
    // widget was showing is torn down first, since the call room is a
    // full-screen route the widget is not rendered on anyway.
    this.stopChat();
    await this.loadConverse();
    const cfg = await this.config();
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    globalThis.converse.initialize({
      root_element: container,
      authentication: 'login',
      auto_login: true,
      jid: opts.jid,
      password: opts.password,
      websocket_url: `${proto}//${location.host}${cfg.websocket_path}`,
      theme: 'linchange-dark',
      dark_theme: 'linchange-dark',
      assets_path: ASSETS_PATH,
      view_mode: 'fullbox',
      muc_domain: cfg.conference,
      allow_logout: false,
      auto_away: 0,
      auto_xa: 0,
      enable_url_routing: false,
      singleton: false,
      // The call room is a dark surface; the chat sits inside it without the
      // control box and the roster the meeting's own gallery already covers.
      roster: { hidden: true },
      controlbox: { hidden: true },
    });
    this.initialized = true;
    // Open the meeting's room once connected; converse retries the join if
    // the connection drops and comes back.
    globalThis.converse.api.listen.on('connected', () => {
      try {
        globalThis.converse.api.rooms.open(opts.roomJid);
      } catch {
        // The room may already be open.
      }
    });
  }
}