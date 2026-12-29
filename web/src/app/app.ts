import {
  Component,
  ElementRef,
  HostListener,
  LOCALE_ID,
  OnDestroy,
  OnInit,
  effect,
  inject,
  signal,
  viewChild,
} from '@angular/core';
import { NavigationEnd, Router, RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';
import { AuthService } from './core/auth/auth.service';
import { ThemeOption } from './core/auth/models';
import { XmppService } from './core/xmpp/xmpp.service';
import { AppNotification, NotificationsApi } from './core/notifications/notifications-api';
import { setUILocale } from './core/calendar/ui';
import { ChatWidgetComponent } from './xmpp/chat-widget.component';

// The locales the build produces. The language selector and the server agree on
// this list: a value here is a directory the server can serve.
const SUPPORTED_LANGUAGES = new Set(['en', 'it', 'de', 'pl']);

// isFullScreen says whether the current URL is a page that owns the whole
// viewport and must render without the shell header.
//
// The meeting room is one: a call should not sit under a navigation bar. The
// detached composer is the other — it is a popup opened by the Detach button,
// so it shows the message and nothing else. Its ?detach= parameter is stripped
// by the composer after the handshake, but that is a replaceState, which does
// not re-fire a navigation, so the latch set on the initial load holds for the
// window's lifetime.
function isFullScreen(url: string): boolean {
  const [path, query] = url.split('?');
  if (/\/meetings\/[^/]+\/room$/.test(path)) return true;
  return /\/mail\/compose$/.test(path) && /(^|&)detach=/.test(query ?? '');
}

@Component({
  selector: 'app-root',
  imports: [RouterOutlet, RouterLink, RouterLinkActive, ChatWidgetComponent],
  templateUrl: './app.html',
})
export class App implements OnInit, OnDestroy {
  protected readonly auth = inject(AuthService);
  private readonly router = inject(Router);
  private readonly xmpp = inject(XmppService);
  private readonly notificationsApi = inject(NotificationsApi);
  protected readonly ready = signal(false);
  protected readonly menuOpen = signal(false);
  protected readonly navMenuOpen = signal(false);
  protected readonly notifications = signal<AppNotification[]>([]);
  protected readonly unread = signal(0);
  protected readonly notifOpen = signal(false);
  protected readonly desktopPromptVisible = signal(false);
  private seenNotificationIDs = new Set<number>();
  private notificationsLoaded = false;
  private notificationTimer?: ReturnType<typeof setInterval>;
  // The call room and the detached composer own the whole viewport. The shell
  // header is hidden for both, so neither is pushed down by the navigation bar
  // and the page does not scroll behind it.
  protected readonly fullScreen = signal(isFullScreen(window.location.href));
  // The locale the app was built for. Angular's i18n is compile-time, so
  // switching means loading the other build rather than swapping strings.
  protected readonly locale = inject(LOCALE_ID);
  // The primary navigation links that collapse into a menu icon when the
  // viewport is too narrow to show the whole row without overflowing.
  protected readonly collapsibleNav = [
    { key: 'mail', path: '/mail', label: $localize`:@@nav.mailMenu:Mail` },
    { key: 'files', path: '/files', label: $localize`:@@nav.filesMenu:Files` },
    { key: 'calendar', path: '/calendar', label: $localize`:@@nav.calendarMenu:Calendar` },
    { key: 'contacts', path: '/contacts', label: $localize`:@@nav.contactsMenu:Contacts` },
    { key: 'meetings', path: '/meetings', label: $localize`:@@nav.meetingsMenu:Meetings` },
  ];

  // The shell header's height, published as --shell-header-h: the chat
  // widget's expanded panel hangs below the sticky header instead of covering
  // it, so the Chat app keeps the navigation bar. The header appears once
  // signed in and is absent on full-screen routes, so the observer is
  // re-attached whenever it comes and goes.
  private readonly shellHeader = viewChild<ElementRef<HTMLElement>>('shellHeader');
  private headerObserver?: ResizeObserver;

  constructor() {
    // The page's own locale, not the browser's, is what dates in mail and
    // calendar views should use.
    setUILocale(this.locale);
    effect(() => {
      this.headerObserver?.disconnect();
      const el = this.shellHeader()?.nativeElement;
      if (!el) {
        document.documentElement.style.removeProperty('--shell-header-h');
        return;
      }
      const publish = () =>
        document.documentElement.style.setProperty('--shell-header-h', `${el.offsetHeight}px`);
      publish();
      this.headerObserver = new ResizeObserver(publish);
      this.headerObserver.observe(el);
    });
  }

  ngOnDestroy(): void {
    this.headerObserver?.disconnect();
  }

  ngOnInit(): void {
    // The theme is applied before the shell is shown, and again once /me has
    // supplied the resolved choice.
    this.auth.applyTheme();
    this.updateDesktopPrompt();
    this.router.events.subscribe((event) => {
      if (event instanceof NavigationEnd) {
        this.fullScreen.set(isFullScreen(event.urlAfterRedirects));
        this.navMenuOpen.set(false);
        if (this.auth.isAuthenticated()) void this.loadNotifications();
      }
    });
    this.notificationTimer = setInterval(() => {
      if (this.auth.isAuthenticated()) void this.loadNotifications();
    }, 30000);
    // Wait for a prior session to be restored (or ruled out) before letting the
    // router decide where an unauthenticated-looking visitor should go.
    this.auth.bootstrap().then(() => {
      this.auth.applyTheme();
      this.ready.set(true);
      if (this.auth.isAuthenticated()) void this.loadNotifications();
    });
  }

  private updateDesktopPrompt(): void {
    if (typeof Notification === 'undefined') {
      this.desktopPromptVisible.set(false);
      return;
    }
    const choice = localStorage.getItem('linchange.desktopNotifications');
    this.desktopPromptVisible.set(Notification.permission === 'default' && !choice);
  }

  private async loadNotifications(): Promise<void> {
    try {
      const res = await this.notificationsApi.list(20);
      const items = res.notifications ?? [];
      if (this.notificationsLoaded && typeof Notification !== 'undefined' && Notification.permission === 'granted') {
        for (const n of items) {
          if (!this.seenNotificationIDs.has(n.id)) {
            try {
              new Notification(n.title, { body: n.body || undefined });
            } catch {
              // Desktop notification support may be unavailable.
            }
          }
        }
      }
      for (const n of items) this.seenNotificationIDs.add(n.id);
      this.notificationsLoaded = true;
      this.notifications.set(items);
      this.unread.set(res.unread ?? 0);
    } catch {
      // The bell is an enhancement; a transient failure keeps the last list.
    }
  }

  protected enableDesktopNotifications(): void {
    if (typeof Notification === 'undefined') {
      this.desktopPromptVisible.set(false);
      return;
    }
    void Notification.requestPermission().then((permission) => {
      localStorage.setItem('linchange.desktopNotifications', permission);
      this.desktopPromptVisible.set(false);
    });
  }

  protected dismissDesktopNotifications(): void {
    localStorage.setItem('linchange.desktopNotifications', 'dismissed');
    this.desktopPromptVisible.set(false);
  }

  protected toggleNotifications(event: Event): void {
    event.stopPropagation();
    this.menuOpen.set(false);
    this.navMenuOpen.set(false);
    this.notifOpen.update((open) => !open);
    if (this.notifOpen()) void this.loadNotifications();
  }

  protected async openNotification(n: AppNotification): Promise<void> {
    if (!n.read) {
      try {
        await this.notificationsApi.markRead(n.id);
        this.notifications.update((list) => list.map((x) => x.id === n.id ? { ...x, read: true } : x));
        this.unread.update((u) => Math.max(0, u - 1));
      } catch {
        // continue to the target even if the read flag could not be saved
      }
    }
    this.notifOpen.set(false);
    if (n.link) await this.router.navigateByUrl(n.link);
  }

  protected async markNotificationRead(n: AppNotification, event: Event): Promise<void> {
    event.stopPropagation();
    if (n.read) return;
    try {
      await this.notificationsApi.markRead(n.id);
      this.notifications.update((list) => list.map((x) => x.id === n.id ? { ...x, read: true } : x));
      this.unread.update((u) => Math.max(0, u - 1));
    } catch {
      // ignore
    }
  }

  protected async deleteNotification(n: AppNotification, event: Event): Promise<void> {
    event.stopPropagation();
    try {
      await this.notificationsApi.remove(n.id);
      this.notifications.update((list) => list.filter((x) => x.id !== n.id));
      if (!n.read) this.unread.update((u) => Math.max(0, u - 1));
    } catch {
      // ignore
    }
  }

  protected async markAllNotificationsRead(event: Event): Promise<void> {
    event.stopPropagation();
    try {
      await this.notificationsApi.markAllRead();
      this.notifications.update((list) => list.map((x) => ({ ...x, read: true })));
      this.unread.set(0);
    } catch {
      // ignore
    }
  }

  protected notificationTime(iso: string): string {
    const d = new Date(iso);
    return Number.isNaN(d.getTime()) ? iso : d.toLocaleString();
  }

  protected changeTheme(event: Event): void {
    void this.auth.setTheme((event.target as HTMLSelectElement).value).catch(() => undefined);
  }

  protected toggleMenu(event: Event): void {
    event.stopPropagation();
    this.navMenuOpen.set(false);
    this.notifOpen.set(false);
    this.menuOpen.update((open) => !open);
  }

  protected toggleNavMenu(event: Event): void {
    event.stopPropagation();
    this.menuOpen.set(false);
    this.notifOpen.set(false);
    this.navMenuOpen.update((open) => !open);
  }

  // A click anywhere else, or Escape, closes the account menu. The menu's own
  // content stops propagation so a click on a link is not swallowed.
  @HostListener('document:click')
  protected closeMenu(): void {
    this.menuOpen.set(false);
    this.notifOpen.set(false);
    this.navMenuOpen.set(false);
  }

  @HostListener('document:keydown.escape')
  protected closeMenuOnEscape(): void {
    this.menuOpen.set(false);
    this.notifOpen.set(false);
    this.navMenuOpen.set(false);
  }

  protected initials(): string {
    const name = this.auth.me()?.display_name || this.auth.user();
    const local = name.split('@')[0];
    const parts = local.split(/[._\- ]+/).filter(Boolean);
    if (parts.length >= 2) {
      return (parts[0][0] + parts[1][0]).toUpperCase();
    }
    return local.slice(0, 2).toUpperCase() || '?';
  }

  // Custom themes already carry their chosen name; the built-ins are
  // translated here so a theme selector reads naturally in either language.
  protected themeLabel(option: ThemeOption): string {
    switch (option.kind) {
      case 'light':
        return $localize`:@@theme.light:Light`;
      case 'dark':
        return $localize`:@@theme.dark:Dark`;
      case 'system':
        return $localize`:@@theme.system:System`;
    }
    return option.name;
  }

  // switchLanguage keeps the current page and moves to the same route in the
  // other locale's build. A cookie lets the server send the bare "/" there on
  // the next visit.
  protected switchLanguage(language: string): void {
    if (!SUPPORTED_LANGUAGES.has(language)) return;
    if (language === this.locale) return;
    const path = window.location.pathname;
    const bare = path.replace(/^\/(?:en|it|de|pl)(?=\/|$)/, '') || '/';
    const target = `/${language}${bare === '/' ? '/' : bare}`;
    document.cookie = `linchange_lang=${language}; path=/; max-age=31536000; samesite=lax`;
    window.location.assign(target || '/');
  }

  protected async signOut(): Promise<void> {
    // The embedded chat client signs out with the session: its XMPP connection
    // must not outlive the login, and the credential it signed in with is
    // revoked anyway.
    this.xmpp.stopChat();
    await this.auth.logout();
    this.router.navigateByUrl('/login');
  }

  protected async stopImpersonating(): Promise<void> {
    await this.auth.stopImpersonating();
  }
}
