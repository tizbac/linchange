import { Page, expect, test } from '@playwright/test';

const USER = process.env.E2E_USER ?? 'e2e-user@example.com';
const PASS = process.env.E2E_PASSWORD ?? 'correct horse battery staple';
const GUEST = 'e2e-other@example.com';
const RUN = Date.now().toString(36);

async function signIn(page: Page, address: string): Promise<void> {
  await page.goto('/login');
  await page.getByLabel('Email').fill(address);
  await page.getByLabel('Password').fill(PASS);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL(/\/dashboard$/);
}

function solveCaptcha(dataUrl: string): string {
  const b64 = dataUrl.split(',')[1] ?? '';
  const svg = Buffer.from(b64, 'base64').toString('utf8');
  return [...svg.matchAll(/<text[^>]*>([^<]+)<\/text>/g)].map((m) => m[1]).join('');
}

test('forms: build, share, public fill with captcha, output file', async ({ browser }) => {
  const title = `E2E form ${RUN}`;
  const owner = await browser.newPage();
  await signIn(owner, USER);
  await expect(owner.getByTestId('nav-apps')).toBeVisible();
  await owner.getByTestId('nav-apps').click();
  await owner.getByRole('link', { name: /Forms/ }).click();
  await owner.getByRole('link', { name: 'New form' }).click();
  await owner.getByPlaceholder('Untitled form').fill(title);

  // First field is there; name it and mark required.
  const first = owner.locator('div.rounded-xl').filter({ has: owner.getByPlaceholder('Question or column name') }).first();
  await first.getByPlaceholder('Question or column name').fill('Your name');
  await first.getByLabel('Required').check();

  // Add a checkbox field.
  await owner.getByRole('button', { name: '+ Add field' }).click();
  const second = owner.locator('div.rounded-xl').filter({ has: owner.getByPlaceholder('Question or column name') }).nth(1);
  await second.getByPlaceholder('Question or column name').fill('Subscribe');
  await second.locator('select').selectOption('checkbox');

  await owner.getByPlaceholder('form-responses.xlsx').fill('e2e-registrations');
  await owner.locator('select').filter({ hasText: 'Excel workbook' }).selectOption('csv');
  await owner.getByRole('button', { name: 'Save form' }).click();
  await owner.waitForURL(/\/apps\/forms\/\d+$/);
  await expect(owner.getByText('e2e-registrations.csv')).toBeVisible();
  const publicUrl = (await owner.locator('code').first().innerText()).trim();
  expect(publicUrl).toContain('/forms/');

  // Share with the local guest as fill.
  await owner.getByPlaceholder('person@example.com').fill(GUEST);
  await owner.getByRole('button', { name: 'Share', exact: true }).click();
  await expect(owner.getByText(GUEST)).toBeVisible();

  // Guest fills it signed in (no captcha).
  const guest = await browser.newPage();
  await signIn(guest, GUEST);
  await guest.goto('/apps/forms');
  await expect(guest.getByText(title)).toBeVisible();
  await guest.getByRole('link', { name: 'Fill out' }).click();
  await guest.getByLabel(/Your name/).fill('Guest Person');
  await guest.getByRole('button', { name: 'Submit' }).click();
  await expect(guest.getByText('Response recorded')).toBeVisible();

  // External visitor uses the public link with captcha.
  const anon = await browser.newPage();
  await anon.goto(publicUrl);
  await expect(anon.getByRole('heading', { name: title })).toBeVisible();
  await anon.getByLabel(/Your name/).fill('External Person');
  const captchaImg = anon.getByAltText('Verification code');
  await expect(captchaImg).toBeVisible();
  const code = solveCaptcha((await captchaImg.getAttribute('src')) ?? '');
  await anon.getByPlaceholder('Type the characters').fill(code);
  await anon.getByRole('button', { name: 'Submit' }).click();
  await expect(anon.getByText('Response recorded')).toBeVisible();

  // Output file download contains both rows.
  await owner.reload();
  const fileHref = await owner.getByRole('link', { name: 'e2e-registrations.csv' }).getAttribute('href');
  expect(fileHref).toContain('/api/v1/files/files/');
  const login = await owner.request.post('/api/v1/auth/login', { data: { login: USER, password: PASS } });
  const loginBody = await login.json();
  const res = await owner.request.get(fileHref!, {
    headers: { Authorization: `Bearer ${loginBody.access_token}` },
  });
  expect(res.ok()).toBeTruthy();
  const csv = await res.text();
  expect(csv).toContain('Your name');
  expect(csv).toContain('Guest Person');
  expect(csv).toContain('External Person');

  await owner.close();
  await guest.close();
  await anon.close();
});

test('forms: sections and conditional fields', async ({ browser }) => {
  const title = `E2E conditional ${Date.now().toString(36)}`;
  const page = await browser.newPage();
  await signIn(page, USER);
  await page.goto('/apps/forms/new');
  await page.getByPlaceholder('Untitled form').fill(title);
  const cards = page.locator('div.rounded-xl').filter({ has: page.getByPlaceholder('Question or column name') });

  await cards.nth(0).getByPlaceholder('Question or column name').fill('Name');
  await page.getByRole('button', { name: '+ Add field' }).click();
  await cards.nth(1).getByPlaceholder('Question or column name').fill('Has company');
  await cards.nth(1).locator('select').selectOption('checkbox');
  await page.getByRole('button', { name: '+ Add section' }).click();
  await cards.nth(2).getByPlaceholder('Question or column name').fill('Company section');
  await page.getByRole('button', { name: '+ Add field' }).click();
  await cards.nth(3).getByPlaceholder('Question or column name').fill('Company name');
  await cards.nth(3).getByLabel('Required').check();
  await cards.nth(3).getByLabel('Show this field only if').selectOption({ label: 'Has company' });

  await page.getByRole('button', { name: 'Save form' }).click();
  await page.waitForURL(/\/apps\/forms\/\d+$/);
  await page.getByRole('link', { name: 'Open form' }).click();
  await expect(page.getByText('Company name')).toHaveCount(0);
  await expect(page.getByText('Company section')).toHaveCount(0);

  await page.getByLabel('Has company').check();
  await expect(page.getByText('Company section')).toBeVisible();
  await page.getByLabel(/Company name/).fill('Acme');
  await page.getByRole('button', { name: 'Submit' }).click();
  await expect(page.getByText('Response recorded')).toBeVisible();
  await page.close();
});
