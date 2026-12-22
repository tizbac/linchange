import { Page, expect, test } from '@playwright/test';

// The composer's assistant panel: the waiting room when no endpoint is
// configured, and the personal endpoint — the browser's own key, saved in the
// browser and never sent to the server — when the user sets one.
const USER = process.env.E2E_USER ?? 'e2e-user@example.com';
const PASS = process.env.E2E_PASSWORD ?? 'correct horse battery staple';

async function signIn(page: Page): Promise<void> {
  await page.goto('/login');
  await page.getByLabel('Email').fill(USER);
  await page.getByLabel('Password').fill(PASS);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL(/\/dashboard$/);
}

test('the composer opens the assistant and takes a personal endpoint', async ({ page }) => {
  await signIn(page);
  await page.goto('/mail/compose');

  await page.getByTestId('compose-assistant').click();
  const panel = page.getByTestId('ai-assistant');
  await expect(panel).toBeVisible();

  // The stack has no organization configuration: the waiting room says so and
  // offers the personal endpoint rather than failing on a send.
  await expect(
    page.getByText('Your organization has not set up the AI assistant.'),
  ).toBeVisible();
  await page.getByRole('button', { name: 'Use my own endpoint' }).click();
  await expect(page.getByTestId('ai-settings')).toBeVisible();

  // Saving a key switches the panel to personal mode. The key stays in the
  // browser: the server is never asked about it.
  await page.locator('input[placeholder="gpt-4o-mini"]').fill('gpt-4o-mini');
  await page.locator('input[type="password"]').fill('sk-e2e-test');
  await page.getByRole('button', { name: 'Save', exact: true }).first().click();
  await expect(panel.getByText('Personal key')).toBeVisible();
  await expect(page.getByTestId('ai-settings')).toHaveCount(0);

  // The key is the browser's: it is in localStorage, and the assistant still
  // answers "not configured" for the organization part of the status.
  const stored = await page.evaluate(() => localStorage.getItem('linchange.ai.personal.v1'));
  expect(stored).toContain('sk-e2e-test');

  // Removing it returns the panel to the waiting room.
  await page.getByRole('button', { name: 'Assistant settings' }).click();
  await page.getByRole('button', { name: 'Remove', exact: true }).click();
  await expect(
    page.getByText('Your organization has not set up the AI assistant.'),
  ).toBeVisible();
});

// The AI section: the user's stored conversations in one place, and a fresh
// one on demand. On the e2e stack there is no organization configuration, so
// the section offers the personal endpoint like the composer's drawer does.
test('the AI section starts a conversation with a personal endpoint', async ({ page }) => {
  await signIn(page);
  await page.getByRole('link', { name: 'AI', exact: true }).click();
  await expect(page.getByTestId('ai-section')).toBeVisible();
  await expect(page.getByTestId('ai-new-chat')).toBeVisible();
  await expect(
    page.getByText('Your organization has not set up the AI assistant.'),
  ).toBeVisible();

  await page.getByRole('button', { name: 'Use my own endpoint' }).click();
  await expect(page.getByTestId('ai-settings')).toBeVisible();
  await page.locator('input[placeholder="gpt-4o-mini"]').fill('gpt-4o-mini');
  await page.locator('input[type="password"]').fill('sk-e2e-test');
  await page.getByRole('button', { name: 'Save', exact: true }).click();

  // The endpoint is the browser's own: the conversation panel is live.
  await expect(page.getByTestId('ai-input')).toBeEnabled();
  const stored = await page.evaluate(() => localStorage.getItem('linchange.ai.personal.v1'));
  expect(stored).toContain('sk-e2e-test');
});

// The AI search toggles sit beside the mail and file search boxes and offer
// themselves only when the server's index can answer: on a stack without
// embeddings they are visible and disabled, not missing and not lying.
test('the AI search toggles wait for an index', async ({ page }) => {
  await signIn(page);
  await page.goto('/mail');
  const mailToggle = page.getByTestId('mail-ai-toggle');
  await expect(mailToggle).toBeVisible();
  await expect(mailToggle).toBeDisabled();

  await page.goto('/files');
  await expect(page.getByTestId('files-ai-toggle')).toBeVisible();
  await expect(page.getByTestId('files-ai-toggle')).toBeDisabled();
});