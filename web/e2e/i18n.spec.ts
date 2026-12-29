import { Page, expect, test } from '@playwright/test';

// Angular's i18n builds one app per locale. The header switcher moves to the
// same route in the other build and records the choice in a cookie.
const USER = process.env.E2E_USER ?? 'e2e-user@example.com';
const PASS = process.env.E2E_PASSWORD ?? 'correct horse battery staple';

// The label of the language selector is itself translated, which is a cheap way
// to prove the build really is the one asked for.
const LOCALES = [
  { code: 'en', label: 'Language', mail: 'Mail', forms: 'Forms', newForm: 'New form', polls: 'Polls', newPoll: 'New poll', gantt: 'Gantt Charts', createChart: 'Create chart', notifications: 'Notifications', markAllRead: 'Mark all read' },
  { code: 'it', label: 'Lingua', mail: 'Posta', forms: 'Moduli', newForm: 'Nuovo modulo', polls: 'Sondaggi', newPoll: 'Nuovo sondaggio', gantt: 'Diagrammi di Gantt', createChart: 'Crea diagramma', notifications: 'Notifiche', markAllRead: 'Segna tutto come letto' },
  { code: 'de', label: 'Sprache', mail: 'E-Mail', forms: 'Formulare', newForm: 'Neues Formular', polls: 'Umfragen', newPoll: 'Neue Umfrage', gantt: 'Gantt-Diagramme', createChart: 'Diagramm erstellen', notifications: 'Benachrichtigungen', markAllRead: 'Alle als gelesen markieren' },
  { code: 'pl', label: 'Język', mail: 'E-mail', forms: 'Formularze', newForm: 'Nowy formularz', polls: 'Ankiety', newPoll: 'Nowa ankieta', gantt: 'Wykresy Gantta', createChart: 'Utwórz wykres', notifications: 'Powiadomienia', markAllRead: 'Oznacz wszystkie jako przeczytane' },
];

const LANGUAGE_SELECTOR = /Language|Lingua|Sprache|Język/;

async function signIn(page: Page): Promise<void> {
  await page.goto('/login');
  await page.getByLabel('Email').fill(USER);
  await page.getByLabel('Password').fill(PASS);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL(/\/dashboard$/);
}

test('the web UI switches between every built locale', async ({ page }) => {
  // Four locale builds, each a full app load, across six routes apiece: this
  // is far past the suite's default per-test budget, so it carries its own.
  test.setTimeout(300_000);
  await signIn(page);
  await page.goto('/mail');
  const nav = page.getByRole('navigation');

  for (const locale of LOCALES) {
    await page.getByRole('combobox', { name: LANGUAGE_SELECTOR }).selectOption(locale.code);
    await expect(page.locator('html')).toHaveAttribute('lang', locale.code, { timeout: 15000 });
    await expect(nav.getByRole('link', { name: locale.mail, exact: true })).toBeVisible();
    await expect(page).toHaveTitle(`Linchange - ${locale.mail}`);

    // The pages added most recently are translated in every built locale.
    await page.goto('/apps/forms');
    await expect(page.getByRole('heading', { name: locale.forms, exact: true })).toBeVisible();
    await expect(page.getByRole('link', { name: locale.newForm, exact: true })).toBeVisible();
    await page.goto('/apps/polls');
    await expect(page.getByRole('heading', { name: locale.polls, exact: true })).toBeVisible();
    await expect(page.getByRole('link', { name: locale.newPoll, exact: true })).toBeVisible();
    await page.goto('/apps/gantt');
    await expect(page.getByRole('heading', { name: locale.gantt, exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: locale.createChart, exact: true })).toBeVisible();
    await page.goto('/notifications');
    await expect(page.getByRole('heading', { name: locale.notifications, exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: locale.markAllRead, exact: true })).toBeVisible();
    await page.goto('/mail');
  }

  // Let the shell finish restoring the session before navigating again. The
  // bootstrap refresh rotates the server-side token as it runs; a navigation
  // that lands while it is still in flight cancels the response, so the new
  // token is never stored and the next load presents the stale one — which the
  // server reads as theft and revokes the session. The header only renders
  // once the restore has settled, so its language selector is the settle point.
  await expect(page.getByRole('combobox', { name: LANGUAGE_SELECTOR })).toBeVisible({ timeout: 15000 });

  // The cookie makes the bare root serve the language last chosen, and going
  // back to English works from any locale.
  await page.goto('/');
  await expect(page.locator('html')).toHaveAttribute('lang', 'pl', { timeout: 15000 });

  await page.getByRole('combobox', { name: LANGUAGE_SELECTOR }).selectOption('en');
  await expect(page.locator('html')).toHaveAttribute('lang', 'en', { timeout: 15000 });
  await expect(nav.getByRole('link', { name: 'Mail', exact: true })).toBeVisible();
});

test('a visitor with no cookie is served the language their browser asks for', async ({ page }) => {
  // Asked through the request context rather than a browser navigation: Chromium
  // insists on its own Accept-Language, so a header set by the test is not what
  // the server would see. Negotiating the redirect directly is the point of the
  // check anyway - it is the server choosing the shell, not the app.
  for (const locale of LOCALES) {
    const response = await page.request.get('/login', {
      headers: { 'Accept-Language': `${locale.code}-DE,${locale.code};q=0.9,en;q=0.8` },
    });
    await expect(response.url()).toContain(`/${locale.code}/login`);
    const shell = await response.text();
    await expect(shell).toContain(`lang="${locale.code}"`);
  }
});
