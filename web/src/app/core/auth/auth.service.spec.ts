import { HttpClient } from '@angular/common/http';
import { TestBed } from '@angular/core/testing';
import { Observable, from, of, throwError } from 'rxjs';
import { AuthService } from './auth.service';
import type { LoginResponse, Me } from './models';

interface Deferred<T> {
  observable: Observable<T>;
  resolve(value: T): void;
  reject(reason: unknown): void;
}

function deferred<T>(): Deferred<T> {
  let resolve!: (value: T) => void;
  let reject!: (reason: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { observable: from(promise), resolve, reject };
}

const PROFILE: Me = {
  address: 'alice@example.com',
  source: 'local',
  enabled: true,
  mailbox_enabled: true,
  is_domain_admin: true,
};

interface Call {
  method: 'GET' | 'POST';
  url: string;
  body?: unknown;
}

interface FakeHttp {
  client: HttpClient;
  calls: Call[];
  get?: (url: string) => Observable<unknown>;
  post?: (url: string, body: unknown) => Observable<unknown>;
}

function setup(): FakeHttp {
  const fake: FakeHttp = {
    calls: [],
    client: null as unknown as HttpClient,
  };
  fake.client = {
    get: (url: string) => {
      fake.calls.push({ method: 'GET', url });
      if (!fake.get) throw new Error(`unexpected GET ${url}`);
      return fake.get(url);
    },
    post: (url: string, body: unknown) => {
      fake.calls.push({ method: 'POST', url, body });
      if (!fake.post) throw new Error(`unexpected POST ${url}`);
      return fake.post(url, body);
    },
  } as unknown as HttpClient;
  TestBed.configureTestingModule({
    providers: [AuthService, { provide: HttpClient, useValue: fake.client }],
  });
  return fake;
}

async function flush(): Promise<void> {
  await Promise.resolve();
  await Promise.resolve();
}

describe('AuthService', () => {
  beforeEach(() => {
    localStorage.clear();
  });

  afterEach(() => {
    TestBed.resetTestingModule();
    localStorage.clear();
  });

  it('adopts complete login tokens and waits for the profile', async () => {
    const http = setup();
    const profile = deferred<Me>();
    http.post = () =>
      of<LoginResponse>({
        access_token: 'access-login',
        refresh_token: 'refresh-login',
        must_change_password: true,
      });
    http.get = () => profile.observable;

    const service = TestBed.inject(AuthService);
    let settled = false;
    const login = service.login('Alice@Example.com', 'secret').then((challenge) => {
      settled = true;
      return challenge;
    });

    await flush();
    expect(settled).toBe(false);
    expect(service.isAuthenticated()).toBe(true);
    expect(service.me()).toBeNull();

    profile.resolve(PROFILE);
    await expect(login).resolves.toBe(false);

    expect(service.state()).toEqual({
      user: 'Alice@Example.com',
      mustChangePassword: true,
      accessToken: 'access-login',
      refreshToken: 'refresh-login',
    });
    expect(service.isDomainAdmin()).toBe(true);
    expect(localStorage.getItem('linchange.refresh')).toBe('refresh-login');
    expect(localStorage.getItem('linchange.user')).toBe('Alice@Example.com');
  });

  it.each([
    ['access token', { refresh_token: 'refresh-only' }],
    ['refresh token', { access_token: 'access-only' }],
    ['both tokens', {}],
  ])('rejects incomplete login response without %s', async (_label, response) => {
    const http = setup();
    http.post = () => of<LoginResponse>(response);
    http.get = () => {
      throw new Error('profile must not be fetched without tokens');
    };

    const service = TestBed.inject(AuthService);
    await expect(service.login('alice@example.com', 'secret')).rejects.toThrow(/did not issue tokens/i);

    expect(service.isAuthenticated()).toBe(false);
    expect(service.state()).toBeNull();
    expect(service.me()).toBeNull();
    expect(localStorage.getItem('linchange.refresh')).toBeNull();
    expect(localStorage.getItem('linchange.user')).toBeNull();
    expect(http.calls.filter((c) => c.method === 'GET')).toHaveLength(0);
  });

  it('restores complete tokens under the stored username and waits for the profile', async () => {
    const http = setup();
    localStorage.setItem('linchange.refresh', 'refresh-old');
    localStorage.setItem('linchange.user', 'stored@example.com');
    const profile = deferred<Me>();
    http.post = (url, body) => {
      if (url === '/api/v1/auth/refresh' && (body as { refresh_token?: string }).refresh_token === 'refresh-old') {
        return of<LoginResponse>({
          access_token: 'access-restored',
          refresh_token: 'refresh-restored',
          must_change_password: true,
        });
      }
      return throwError(() => new Error(`unexpected POST ${url}`));
    };
    http.get = () => profile.observable;

    const service = TestBed.inject(AuthService);
    let settled = false;
    const bootstrap = service.bootstrap().then(() => {
      settled = true;
    });

    await flush();
    expect(settled).toBe(false);

    profile.resolve(PROFILE);
    await bootstrap;

    expect(service.isAuthenticated()).toBe(true);
    expect(service.state()).toEqual({
      user: 'stored@example.com',
      mustChangePassword: true,
      accessToken: 'access-restored',
      refreshToken: 'refresh-restored',
    });
    expect(service.me()).toEqual(PROFILE);
    expect(localStorage.getItem('linchange.refresh')).toBe('refresh-restored');
    expect(localStorage.getItem('linchange.user')).toBe('stored@example.com');
  });

  it.each([
    ['access token', { refresh_token: 'refresh-new' }],
    ['refresh token', { access_token: 'access-new' }],
    ['both tokens', {}],
  ])('rejects an incomplete restore response without %s', async (_label, response) => {
    const http = setup();
    localStorage.setItem('linchange.refresh', 'refresh-old');
    localStorage.setItem('linchange.user', 'stored@example.com');
    http.post = () => of<LoginResponse>(response);
    http.get = () => {
      throw new Error('profile must not be fetched without tokens');
    };

    const service = TestBed.inject(AuthService);
    await service.bootstrap();

    expect(service.isAuthenticated()).toBe(false);
    expect(service.state()).toBeNull();
    expect(service.me()).toBeNull();
    expect(localStorage.getItem('linchange.refresh')).toBeNull();
    expect(localStorage.getItem('linchange.user')).toBeNull();
    expect(http.calls.filter((c) => c.method === 'GET')).toHaveLength(0);
  });

  it('keeps the session signed in when the profile is unavailable', async () => {
    const http = setup();
    localStorage.setItem('linchange.refresh', 'refresh-old');
    localStorage.setItem('linchange.user', 'stored@example.com');
    http.post = () =>
      of<LoginResponse>({
        access_token: 'access-restored',
        refresh_token: 'refresh-restored',
      });
    http.get = () => throwError(() => new Error('profile unavailable'));

    const service = TestBed.inject(AuthService);
    await service.bootstrap();

    expect(service.isAuthenticated()).toBe(true);
    expect(service.me()).toBeNull();
    expect(service.isDomainAdmin()).toBe(false);
  });
});
