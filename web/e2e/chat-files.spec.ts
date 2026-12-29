import { Page, expect, test } from '@playwright/test';

// A file sent into a meeting's chat travels the XMPP way: the embedded client
// uploads it to the deployment's HTTP upload service (XEP-0363), the room
// carries the file's URL as a message, and the other side reads the bytes back
// from the unified blob store through that URL.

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

// roomChat waits for the meeting's embedded chat client to reach the room: the
// composer only exists once converse has connected and joined, so it is the
// readiness signal for everything the test does with the panel.
async function roomChat(page: Page) {
  const host = page.locator('[data-testid="meeting-chat-host"]');
  await expect(host.locator('div.chat-textarea[contenteditable]')).toBeVisible({ timeout: 30000 });
  return host;
}

test('a file sent in the meeting chat is downloadable by the other side', async ({ page, browser }) => {
  const title = `Chat files ${RUN}`;
  const body = `hello from ${RUN}`;

  await signIn(page, USER);
  await page.goto('/meetings');
  await page.getByRole('button', { name: 'New meeting' }).click();
  await page.getByLabel('Title').fill(title);
  await page.locator('textarea[name="attendees"]').fill(GUEST);
  await page.getByRole('button', { name: 'Create and invite' }).click();
  await page.waitForURL(/\/meetings\/[A-Za-z0-9_@-]+$/);
  const meetingUrl = page.url();

  await page.goto((await page.getByRole('link', { name: 'Join meeting' }).getAttribute('href')) ?? '');
  await page.waitForURL(/\/meetings\/[^/]+\/room/);
  await page.getByTestId('prejoin-join').click();
  const host = await roomChat(page);

  const guest = await browser.newPage();
  await signIn(guest, GUEST);
  await guest.goto(meetingUrl);
  await guest.goto((await guest.getByRole('link', { name: 'Join meeting' }).getAttribute('href')) ?? '');
  await guest.waitForURL(/\/meetings\/[^/]+\/room/);
  await guest.getByTestId('prejoin-join').click();
  const guestHost = await roomChat(guest);

  // The paperclip's hidden file input is what carries the file: the client
  // discovers the upload service, asks for a slot and puts the bytes.
  await host.locator('input.fileupload').setInputFiles({
    name: 'notes.txt',
    mimeType: 'text/plain',
    buffer: Buffer.from(body),
  });

  // The sender's message is the file's URL once the upload is done, and the
  // room delivers the same message to the other side.
  const senderMsg = host.locator('converse-chat-message').filter({ hasText: '/xmpp/files/' });
  await expect(senderMsg.first()).toBeVisible({ timeout: 20000 });
  const guestMsg = guestHost.locator('converse-chat-message').filter({ hasText: '/xmpp/files/' });
  await expect(guestMsg.first()).toBeVisible({ timeout: 20000 });

  // The URL is the file: read it back through the guest's own context and the
  // bytes are the bytes sent.
  const text = await guestMsg.first().innerText();
  const url = /https?:\/\/\S*\/xmpp\/files\/\S+/.exec(text)?.[0];
  if (!url) throw new Error('the delivered message carries no file URL');
  const res = await guest.request.get(url);
  expect(res.ok()).toBeTruthy();
  expect(await res.text()).toBe(body);

  await guest.close();
});
