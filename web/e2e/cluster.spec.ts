import { Locator, Page, expect, test } from '@playwright/test';

// The two-instance cluster: one shared database, two servers linked by the
// cluster section. This suite is the acceptance test for what that buys —
//
//   - a chat message sent in a browser on one instance reaches a user whose
//     browser sits on the other, and the archive outlives the live delivery;
//   - a call whose participants sit on different instances carries video
//     between them over the member media tunnel.
//
// Playwright drives instance A (the config's base URL); the second context
// opens instance B directly. Both contexts share one browser but nothing else:
// separate storage, separate sessions, separate XMPP connections.

const USER = process.env.E2E_USER ?? 'e2e-user@example.com';
const GUEST = process.env.E2E_GUEST ?? 'e2e-other@example.com';
const PASS = process.env.E2E_PASSWORD ?? 'correct horse battery staple';
const RUN = Date.now().toString(36);

const portA = Number(process.env.E2E_CLUSTER_PORT_A ?? 18090);
const portB = Number(process.env.E2E_CLUSTER_PORT_B ?? 18091);
const baseA = `http://127.0.0.1:${portA}`;
const baseB = `http://127.0.0.1:${portB}`;

async function signIn(page: Page, address: string): Promise<void> {
  await page.goto('/login');
  await page.getByLabel('Email').fill(address);
  await page.getByLabel('Password').fill(PASS);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL(/\/dashboard$/);
}

// openWidget opens the bottom chat popup and waits for the embedded client to
// reach the default room: the composer only exists once converse has connected
// and opened the room, so it is the readiness signal.
async function openWidget(page: Page): Promise<void> {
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

function message(page: Page, text: string): Locator {
  return page.locator('converse-chat-message').filter({ hasText: text });
}

test.describe('cluster', () => {
  test('a message sent on one instance reaches a chat on the other', async ({ browser }) => {
    const ctxA = await browser.newContext({ baseURL: baseA });
    const ctxB = await browser.newContext({ baseURL: baseB });
    const pageA = await ctxA.newPage();
    const pageB = await ctxB.newPage();
    try {
      await signIn(pageA, USER);
      await signIn(pageB, GUEST);
      await openWidget(pageA);
      await openWidget(pageB);

      // A to B: the sender's instance has no stream of the recipient's, so
      // the message only arrives through the cluster event.
      const aToB = `cluster a-to-b ${RUN}`;
      await send(pageA, aToB);
      await expect(message(pageB, aToB)).toBeVisible({ timeout: 20000 });

      // B to A: the other direction, same story.
      const bToA = `cluster b-to-a ${RUN}`;
      await send(pageB, bToA);
      await expect(message(pageA, bToA)).toBeVisible({ timeout: 20000 });

      // The archive is the deployment's, not the instance's: B's client re-reads
      // its history from the database the sender's instance wrote to.
      await pageB.reload();
      await openWidget(pageB);
      await expect(message(pageB, aToB)).toBeVisible({ timeout: 20000 });
    } finally {
      await ctxA.close();
      await ctxB.close();
    }
  });

  test('a call between the instances carries video across the cluster', async ({ browser }) => {
    const ctxA = await browser.newContext({ baseURL: baseA });
    const ctxB = await browser.newContext({ baseURL: baseB });
    const pageA = await ctxA.newPage();
    const pageB = await ctxB.newPage();
    try {
      // The organiser books the meeting on A; the guest's browser sits on B.
      // The meeting and its room are the deployment's, so both instances see
      // the same one.
      await signIn(pageA, USER);
      await pageA.goto('/meetings');
      await pageA.getByRole('button', { name: 'New meeting' }).click();
      await pageA.getByLabel('Title').fill(`Cluster call ${RUN}`);
      await pageA.locator('textarea[name="attendees"]').fill(GUEST);
      await pageA.getByRole('button', { name: 'Create and invite' }).click();
      await pageA.waitForURL(/\/meetings\/[A-Za-z0-9_@-]+$/);
      const meetingUrl = pageA.url();

      await signIn(pageB, GUEST);
      await pageB.goto(new URL(meetingUrl).pathname);
      await expect(pageB.getByRole('heading', { name: `Cluster call ${RUN}` })).toBeVisible();

      // Both join from their own instance: A's call reaches A's SFU and B's
      // reaches B's, and the cluster moves the stream between them.
      const joinA = (await pageA.getByRole('link', { name: 'Join meeting' }).getAttribute('href')) ?? '';
      await pageA.goto(joinA);
      await pageA.waitForURL(/\/meetings\/[^/]+\/room/);
      await pageA.getByTestId('prejoin-join').click();
      await expect(pageA.getByTestId('call-grid')).toBeVisible({ timeout: 15000 });

      const joinB = (await pageB.getByRole('link', { name: 'Join meeting' }).getAttribute('href')) ?? '';
      await pageB.goto(joinB);
      await pageB.waitForURL(/\/meetings\/[^/]+\/room/);
      await pageB.getByTestId('prejoin-join').click();
      await expect(pageB.getByTestId('call-grid')).toBeVisible({ timeout: 15000 });

      // Each side sees the other as a remote tile, and the video actually
      // plays: the clock only advances once the stream has crossed the tunnel.
      await expectRemoteVideoAdvancing(pageA, GUEST);
      await expectRemoteVideoAdvancing(pageB, USER);
    } finally {
      await ctxA.close();
      await ctxB.close();
    }
  });
});

// expectRemoteVideoAdvancing waits for the tile named after member and asserts
// its video is playing: currentTime past zero and still moving. A tile without
// a video element is the "camera off" fallback — the fake media devices give
// every participant a camera, so it must not stay there.
async function expectRemoteVideoAdvancing(page: Page, member: string): Promise<void> {
  const tile = page.locator('[data-testid="call-tile"]').filter({ hasText: member });
  await expect(tile).toBeVisible({ timeout: 30000 });
  const video = tile.locator('video');
  await expect(video).toBeVisible({ timeout: 30000 });
  await expect
    .poll(
      async () => {
        const now = await video.evaluate((el) => el.currentTime);
        if (now <= 0) return false;
        await page.waitForTimeout(700);
        const later = await video.evaluate((el) => el.currentTime);
        return later > now;
      },
      { timeout: 45000, message: `${member}'s video on ${new URL(page.url()).host} never advanced` },
    )
    .toBe(true);
}
