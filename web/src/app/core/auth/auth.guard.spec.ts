import { HttpClient } from '@angular/common/http';
import { TestBed } from '@angular/core/testing';
import { ActivatedRouteSnapshot, Router, RouterStateSnapshot, UrlTree } from '@angular/router';
import { Observable, from, of, throwError } from 'rxjs';
import { onlyGuests, requireAuth, requireDomainAdmin } from './auth.guard';
import { AuthService } from './auth.service';
import type { LoginResponse, Me } from './models';

interface Deferred<T> {
  observable: Observable<T>;
  resolve(value: T): void;
}

function deferred<T>(): Deferred<T> {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((res) => {
    resolve = res;
  });
  return { observable: from(promise), resolve };
}

function profile(admin: boolean): Me {
  return {
    address: 'alice@example.com',
    source: 'local',
    enabled: true,
    mailbox_enabled: true,
    is_domain_admin: admin,
  };
}

function setup(post: (url: string, body: unknown) => Observable<unknown>, get: (url: string) => Observable<unknown>) {
  const http = {
    post: (url: string, body: unknown) => post(url, body),
    get: (url: string) => get(url),
  } as unknown as HttpClient;
  const router = {
    parseUrl: vi.fn((url: string) => ({ url } as unknown as UrlTree)),
  };
  TestBed.configureTestingModule({
    providers: [
      AuthService,
      { provide: HttpClient, useValue: http },
      { provide: Router, useValue: router },
    ],
  });
  return {
    service: TestBed.inject(AuthService),
    router,
  };
}

async function flush(): Promise<void> {
  await Promise.resolve();
  await Promise.resolve();
}

function guard(fn: () => unknown): Promise<unknown> {
  return Promise.resolve(TestBed.runInInjectionContext(fn));
}

describe('auth guards', () => {
  beforeEach(() => {
    localStorage.clear();
  });

  afterEach(() => {
    TestBed.resetTestingModule();
    localStorage.clear();
  });

  it('requireAuth waits for a delayed bootstrap before allowing navigation', async () => {
    const restore = deferred<LoginResponse>();
    const { router } = setup(
      () => restore.observable,
      () => of(profile(false)),
    );
    localStorage.setItem('linchange.refresh', 'refresh-token');
    localStorage.setItem('linchange.user', 'alice@example.com');

    let settled = false;
    const result = guard(() =>
      requireAuth({} as ActivatedRouteSnapshot, { url: '/mail' } as RouterStateSnapshot),
    ).then((value) => {
      settled = true;
      return value;
    });

    await flush();
    expect(settled).toBe(false);

    restore.resolve({ access_token: 'access', refresh_token: 'refresh-new' });
    await expect(result).resolves.toBe(true);
    expect(router.parseUrl).not.toHaveBeenCalled();
  });

  it('requireAuth redirects to login with the requested page once bootstrap fails', async () => {
    const { router } = setup(
      () => throwError(() => new Error('refresh failed')),
      () => of(profile(false)),
    );
    localStorage.setItem('linchange.refresh', 'stale');
    localStorage.setItem('linchange.user', 'alice@example.com');

    const result = await guard(() =>
      requireAuth({} as ActivatedRouteSnapshot, { url: '/mail?folder=2' } as RouterStateSnapshot),
    );

    expect(router.parseUrl).toHaveBeenCalledWith('/login?returnUrl=%2Fmail%3Ffolder%3D2');
    expect(result).toEqual({ url: '/login?returnUrl=%2Fmail%3Ffolder%3D2' });
  });

  it('onlyGuests waits for bootstrap and keeps signed-in users off the login page', async () => {
    const restore = deferred<LoginResponse>();
    const { router } = setup(
      () => restore.observable,
      () => of(profile(false)),
    );
    localStorage.setItem('linchange.refresh', 'refresh-token');
    localStorage.setItem('linchange.user', 'alice@example.com');

    let settled = false;
    const result = guard(() => onlyGuests({} as ActivatedRouteSnapshot, {} as RouterStateSnapshot)).then(
      (value) => {
        settled = true;
        return value;
      },
    );

    await flush();
    expect(settled).toBe(false);

    restore.resolve({ access_token: 'access', refresh_token: 'refresh-new' });
    await result;
    expect(router.parseUrl).toHaveBeenCalledWith('/');
  });

  it('requireDomainAdmin waits for a delayed profile and lets an admin through', async () => {
    const me = deferred<Me>();
    const { router } = setup(
      () => of<LoginResponse>({ access_token: 'access', refresh_token: 'refresh-new' }),
      () => me.observable,
    );
    localStorage.setItem('linchange.refresh', 'refresh-token');
    localStorage.setItem('linchange.user', 'admin@example.com');

    let settled = false;
    const result = guard(() => requireDomainAdmin({} as ActivatedRouteSnapshot, {} as RouterStateSnapshot)).then(
      (value) => {
        settled = true;
        return value;
      },
    );

    await flush();
    expect(settled).toBe(false);

    me.resolve(profile(true));
    await expect(result).resolves.toBe(true);
    expect(router.parseUrl).not.toHaveBeenCalled();
  });

  it('requireDomainAdmin sends a regular user to the dashboard', async () => {
    const { router } = setup(
      () => of<LoginResponse>({ access_token: 'access', refresh_token: 'refresh-new' }),
      () => of(profile(false)),
    );
    localStorage.setItem('linchange.refresh', 'refresh-token');
    localStorage.setItem('linchange.user', 'alice@example.com');

    const result = await guard(() =>
      requireDomainAdmin({} as ActivatedRouteSnapshot, {} as RouterStateSnapshot),
    );

    expect(router.parseUrl).toHaveBeenCalledWith('/dashboard');
    expect(result).toEqual({ url: '/dashboard' });
  });

  it('requireDomainAdmin sends a user whose profile is unavailable to the dashboard', async () => {
    const { service, router } = setup(
      () => of<LoginResponse>({ access_token: 'access', refresh_token: 'refresh-new' }),
      () => throwError(() => new Error('profile unavailable')),
    );
    localStorage.setItem('linchange.refresh', 'refresh-token');
    localStorage.setItem('linchange.user', 'alice@example.com');

    const result = await guard(() =>
      requireDomainAdmin({} as ActivatedRouteSnapshot, {} as RouterStateSnapshot),
    );

    expect(service.isAuthenticated()).toBe(true);
    expect(service.me()).toBeNull();
    expect(service.isDomainAdmin()).toBe(false);
    expect(router.parseUrl).toHaveBeenCalledWith('/dashboard');
    expect(result).toEqual({ url: '/dashboard' });
  });
});
