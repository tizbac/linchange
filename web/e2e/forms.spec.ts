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

// Adds one collection link from the builder and returns its URL.
async function addLink(page: Page, opts: { label: string; audience: string; name: string; format: string }): Promise<string> {
  await page.getByLabel('Link name (optional)').fill(opts.label);
  await page.getByLabel('Who can answer').selectOption(opts.audience);
  await page.getByPlaceholder('responses.xlsx').fill(opts.name);
  await page.locator('select').filter({ hasText: 'Excel workbook' }).selectOption(opts.format);
  await page.getByRole('button', { name: 'Add link' }).click();
  // Wait for the new row so the URL read below picks the link just created.
  await expect(page.getByText(`${opts.name}.${opts.format}`)).toBeVisible();
  const url = await page.getByTestId('form-link-url').last().innerText();
  return url.trim();
}

test('forms: build, links with audiences, captcha fill and per-link output files', async ({ browser }) => {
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

  await owner.getByRole('button', { name: 'Save form' }).click();
  await owner.waitForURL(/\/apps\/forms\/\d+$/);

  // Two links: a public run and an internal run, each with its own target.
  const publicUrl = await addLink(owner, { label: 'Public run', audience: 'anyone', name: `e2e-registrations-${RUN}`, format: 'csv' });
  expect(publicUrl).toContain('/forms/');
  const internalUrl = await addLink(owner, { label: 'Staff run', audience: 'internal', name: `e2e-staff-${RUN}`, format: 'csv' });
  await expect(owner.getByText(`e2e-registrations-${RUN}.csv`)).toBeVisible();
  await expect(owner.getByText(`e2e-staff-${RUN}.csv`)).toBeVisible();

  // An anonymous visitor on an internal link is offered a sign-in, not the form.
  const stranger = await browser.newPage();
  await stranger.goto(internalUrl);
  await expect(stranger.getByRole('heading', { name: 'This link is for internal users' })).toBeVisible();
  await expect(stranger.getByRole('heading', { name: title })).toHaveCount(0);
  await stranger.close();

  // A signed-in user answers the internal link without a captcha.
  const guest = await browser.newPage();
  await signIn(guest, GUEST);
  await guest.goto(internalUrl);
  await expect(guest.getByRole('heading', { name: title })).toBeVisible();
  await guest.getByLabel(/Your name/).fill('Guest Person');
  await guest.getByRole('button', { name: 'Submit' }).click();
  await expect(guest.getByText('Response recorded')).toBeVisible();
  await guest.close();

  // An external visitor uses the public link with a captcha.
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
  await anon.close();

  // Each link's target file only holds the responses it collected.
  await owner.reload();
  const login = await owner.request.post('/api/v1/auth/login', { data: { login: USER, password: PASS } });
  const loginBody = await login.json();
  const download = async (name: string): Promise<string> => {
    const href = await owner.getByRole('link', { name: `${name}.csv` }).getAttribute('href');
    expect(href).toContain('/api/v1/files/files/');
    const res = await owner.request.get(href!, {
      headers: { Authorization: `Bearer ${loginBody.access_token}` },
    });
    expect(res.ok()).toBeTruthy();
    return res.text();
  };
  const publicCsv = await download(`e2e-registrations-${RUN}`);
  expect(publicCsv).toContain('Your name');
  expect(publicCsv).toContain('External Person');
  expect(publicCsv).not.toContain('Guest Person');
  const staffCsv = await download(`e2e-staff-${RUN}`);
  expect(staffCsv).toContain('Guest Person');
  expect(staffCsv).not.toContain('External Person');

  await owner.close();
});

test('forms: sections and conditional fields follow the link', async ({ browser }) => {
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
  const url = await addLink(page, { label: 'Run', audience: 'internal', name: `e2e-conditional-${Date.now().toString(36)}`, format: 'csv' });

  // The fill page hides conditional fields until their condition is met.
  await page.goto(url);
  await expect(page.getByText('Company name')).toHaveCount(0);
  await expect(page.getByText('Company section')).toHaveCount(0);

  await page.getByLabel('Has company').check();
  await expect(page.getByText('Company section')).toBeVisible();
  await page.getByLabel(/Company name/).fill('Acme');
  await page.getByRole('button', { name: 'Submit' }).click();
  await expect(page.getByText('Response recorded')).toBeVisible();
  await page.close();
});
