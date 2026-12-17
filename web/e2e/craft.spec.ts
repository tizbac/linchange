import { Page, expect, test } from '@playwright/test';

const USER = process.env.E2E_USER ?? 'e2e-user@example.com';
const PASS = process.env.E2E_PASSWORD ?? 'correct horse battery staple';

const APPS = [
  'wordcraft',
  'gridcraft',
  'cadcraft',
  'deckcraft',
  'pdfcraft',
  'photocraft',
  'vectorcraft',
  'filmcraft',
  'lightcraft',
  'effectcraft',
  'designcraft',
  'figcraft',
  'texturecraft',
  'materialcraft',
  'soundcraft',
  'craft-anything',
  'solidcraft',
];

async function signIn(page: Page): Promise<void> {
  await page.goto('/login');
  await page.getByLabel('Email').fill(USER);
  await page.getByLabel('Password').fill(PASS);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL(/\/dashboard$/);
}

// The craft web builds are shipped by the optional linchange-craft package.
// This suite runs the same check when that package is present and skips with a
// clear reason when it is not, so the ordinary CI stack is not failed for a
// feature it deliberately does not install.
test('every bundled craft app starts and paints a canvas', async ({ page }) => {
  await signIn(page);
  const probe = await page.request.get('/craft/wordcraft/index.html');
  test.skip(probe.status() === 404, 'linchange-craft is not installed in this stack');

  for (const app of APPS) {
    await page.goto(`/craft/${app}/?host=parent&author=e2e&webgl=1`);
    await expect(page.locator('canvas').first()).toBeVisible({ timeout: 60_000 });
    await expect(page.locator('[id$="_loading"]')).toHaveCount(0, { timeout: 60_000 });
  }
});

// A WordCraft document created in the Files page is stored and can be saved
// back through the craft host bridge. The test only runs with the craft
// package, because without it the Files page correctly refuses to open the
// editor.
test('a new WordCraft document opens from the drive and saves back', async ({ page }) => {
  const probe = await page.request.get('/craft/wordcraft/index.html');
  test.skip(probe.status() === 404, 'linchange-craft is not installed in this stack');

  const name = `Craft ${Date.now().toString(36)}.docx`;
  await signIn(page);
  await page.goto('/files');
  await page.getByRole('heading', { name: 'Files' }).waitFor();
  page.once('dialog', (dialog) => dialog.accept(name));
  await page.getByRole('button', { name: 'New' }).click();
  await page.locator('div.z-20').getByRole('button', { name: 'WordCraft document', exact: true }).click();
  await expect(page.locator('div[data-select-kind="file"]').filter({ hasText: name })).toBeVisible({ timeout: 20_000 });

  await page.locator('div[data-select-kind="file"]').filter({ hasText: name }).first().click();
  await expect(page.locator('iframe').first()).toBeVisible({ timeout: 30_000 });
  const frame = page.frames().find((f) => f.url().includes('/craft/wordcraft'));
  expect(frame).toBeTruthy();
  await page.waitForTimeout(5_000);

  // The host bridge receives a save when the app saves its active document.
  await frame!.locator('body').click();
  await frame!.locator('body').press('Control+s');
  await page.waitForTimeout(2_000);
  await expect(page.getByText(/saved to the drive|saved/i).first()).toBeVisible({ timeout: 20_000 });
});
