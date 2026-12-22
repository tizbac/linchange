import { Component, HostListener, LOCALE_ID, OnInit, inject, signal } from '@angular/core';
import { NavigationEnd, Router, RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';
import { AuthService } from './core/auth/auth.service';
import { ThemeOption } from './core/auth/models';
import { setUILocale } from './core/calendar/ui';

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
  imports: [RouterOutlet, RouterLink, RouterLinkActive],
  templateUrl: './app.html',
})
export class App implements OnInit {
  protected readonly auth = inject(AuthService);
  private readonly router = inject(Router);
  protected readonly ready = signal(false);
  protected readonly menuOpen = signal(false);
  // The call room and the detached composer own the whole viewport. The shell
  // header is hidden for both, so neither is pushed down by the navigation bar
  // and the page does not scroll behind it.
  protected readonly fullScreen = signal(isFullScreen(window.location.href));
  // The locale the app was built for. Angular's i18n is compile-time, so
  // switching means loading the other build rather than swapping strings.
  protected readonly locale = inject(LOCALE_ID);

  constructor() {
    // The page's own locale, not the browser's, is what dates in mail and
    // calendar views should use.
    setUILocale(this.locale);
  }

  ngOnInit(): void {
    // The theme is applied before the shell is shown, and again once /me has
    // supplied the resolved choice.
    this.auth.applyTheme();
    this.router.events.subscribe((event) => {
      if (event instanceof NavigationEnd) {
        this.fullScreen.set(isFullScreen(event.urlAfterRedirects));
      }
    });
    // Wait for a prior session to be restored (or ruled out) before letting the
    // router decide where an unauthenticated-looking visitor should go.
    this.auth.bootstrap().then(() => {
      this.auth.applyTheme();
      this.ready.set(true);
    });
  }

  protected changeTheme(event: Event): void {
    void this.auth.setTheme((event.target as HTMLSelectElement).value).catch(() => undefined);
  }

  protected toggleMenu(event: Event): void {
    event.stopPropagation();
    this.menuOpen.update((open) => !open);
  }

  // A click anywhere else, or Escape, closes the account menu. The menu's own
  // content stops propagation so a click on a link is not swallowed.
  @HostListener('document:click')
  protected closeMenu(): void {
    this.menuOpen.set(false);
  }

  @HostListener('document:keydown.escape')
  protected closeMenuOnEscape(): void {
    this.menuOpen.set(false);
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
    await this.auth.logout();
    this.router.navigateByUrl('/login');
  }

  protected async stopImpersonating(): Promise<void> {
    await this.auth.stopImpersonating();
  }
}
