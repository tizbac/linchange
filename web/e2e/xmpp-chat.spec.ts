import { Page, expect, test } from '@playwright/test';

// The built-in chat: the embedded XMPP client over the linchange session.
//
// The web UI signs in to XMPP with a credential the session mints (never an
// application password), so this suite checks the whole path: the widget opens,
// converse connects with the session credential, the deployment's default room
// opens by itself, and a message sent in the browser is the message the room
// carries.

const USER = process.env.E2E_USER ?? 'e2e-user@example.com';
const PASS = process.env.E2E_PASSWORD ?? 'correct horse battery staple';
const RUN = Date.now().toString(36);
const MARKER = `xmpp marker ${RUN}`;

async function signIn(page: Page, address: string): Promise<void> {
  await page.goto('/login');
  await page.getByLabel('Email').fill(address);
  await page.getByLabel('Password').fill(PASS);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL(/\/dashboard$/);
}

// openWidget opens the bottom chat popup and waits for the embedded client to
// reach the room: the composer only exists once converse has connected and
// opened the default room, so it is the readiness signal. The v14 composer is
// a contenteditable rich editor carrying the chat-textarea class.
async function openWidget(page: Page) {
  await page.locator('[data-testid="chat-widget-button"]').click();
  await expect(page.locator('[data-testid="chat-widget-panel"]')).toBeVisible();
  await expect(page.locator('div.chat-textarea[contenteditable]')).toBeVisible({ timeout: 30000 });
}

async function send(page: Page, text: string): Promise<void> {
  const composer = page.locator('div.chat-textarea[contenteditable]');
  await composer.click();
  // The rich editor attaches on first focus; give it a moment before the keys,
  // or the first ones land before it is listening.
  await page.waitForTimeout(500);
  await composer.pressSequentially(text, { delay: 15 });
  await composer.press('Enter');
}

test.describe('xmpp chat', () => {
  test('the widget signs in with the session and chats in the default room', async ({ page }) => {
    await signIn(page, USER);

    // The widget is on every page, whatever the user is doing.
    await expect(page.locator('[data-testid="chat-widget-button"]')).toBeVisible();
    await openWidget(page);

    // A message sent here is the message the room carries: send it, and read
    // it back out of the client's own history.
    await send(page, MARKER);
    await expect(page.locator('converse-chat-message').filter({ hasText: MARKER })).toBeVisible({
      timeout: 20000,
    });

    // The history survives a reload: the server archived the message
    // (XEP-0313), so reopening the widget shows it again. The session
    // survives the reload too — the token lives in localStorage — so there is
    // nothing to sign in again, and the login page would turn a signed-in
    // visitor away anyway.
    await page.reload();
    await openWidget(page);
    await expect(page.locator('converse-chat-message').filter({ hasText: MARKER })).toBeVisible({
      timeout: 20000,
    });
  });

  test('Chat is an app on the Apps screen and opens full screen', async ({ page }) => {
    await signIn(page, USER);

    await page.goto('/apps');
    await expect(page.getByTestId('chat-app')).toBeVisible();
    await page.getByTestId('chat-app').click();
    await page.waitForURL(/\/apps\/chat$/);

    // The Chat app is the same client, grown to the viewport.
    await expect(page.locator('[data-testid="chat-widget-panel"]')).toBeVisible();
    await expect(page.locator('div.chat-textarea[contenteditable]')).toBeVisible({ timeout: 30000 });

    // Expanding back shrinks it to the widget without dropping the session.
    await page.goBack();
    await expect(page.locator('[data-testid="chat-widget-button"]')).toBeVisible();
  });
});
