import { APIRequestContext, Page, expect, test } from '@playwright/test';

// End-to-end media checks for meetings. Three real accounts (the seeded
// organiser, the seeded guest, and a third user created through the admin API)
// join the same room, and the assertions read the browser's own WebRTC stats
// and rendered <video> elements: both audio and video must actually arrive,
// not merely produce a tile with a name on it.

const USER = process.env.E2E_USER ?? 'e2e-user@example.com';
const PASS = process.env.E2E_PASSWORD ?? 'correct horse battery staple';
const GUEST = 'e2e-other@example.com';
const THIRD = 'e2e-third@example.com';
const RUN = Date.now().toString(36);

interface MediaStats {
  inAudioBytes: number;
  inAudioPackets: number;
  inVideoBytes: number;
  inVideoPackets: number;
  inVideoFrames: number;
  outAudioBytes: number;
  outAudioPackets: number;
  outVideoBytes: number;
  outVideoFrames: number;
}

// instrument records every RTCPeerConnection the app creates so the test can
// read getStats() without reaching into Angular internals. The SFU uses one
// connection per tab; recording all of them also covers the peer-to-peer path.
function instrument(): void {
  const Original = window.RTCPeerConnection;
  const pcs: RTCPeerConnection[] = [];
  (window as any).__pcs = pcs;
  (window as any).RTCPeerConnection = new Proxy(Original, {
    construct(target, args) {
      const pc = new (target as any)(...args);
      pcs.push(pc);
      return pc;
    },
  });
}

async function stats(page: Page): Promise<MediaStats> {
  return page.evaluate(async () => {
    const out = {
      inAudioBytes: 0,
      inAudioPackets: 0,
      inVideoBytes: 0,
      inVideoPackets: 0,
      inVideoFrames: 0,
      outAudioBytes: 0,
      outAudioPackets: 0,
      outVideoBytes: 0,
      outVideoFrames: 0,
    };
    const pcs: RTCPeerConnection[] = (window as any).__pcs ?? [];
    for (const pc of pcs) {
      if (pc.connectionState === 'closed') continue;
      let report: RTCStatsReport;
      try {
        report = await pc.getStats();
      } catch {
        continue;
      }
      report.forEach((r: any) => {
        if (r.type === 'inbound-rtp') {
          if (r.kind === 'audio') {
            out.inAudioBytes += r.bytesReceived ?? 0;
            out.inAudioPackets += r.packetsReceived ?? 0;
          } else if (r.kind === 'video') {
            out.inVideoBytes += r.bytesReceived ?? 0;
            out.inVideoPackets += r.packetsReceived ?? 0;
            out.inVideoFrames += r.framesDecoded ?? 0;
          }
        }
        if (r.type === 'outbound-rtp') {
          if (r.kind === 'audio') {
            out.outAudioBytes += r.bytesSent ?? 0;
            out.outAudioPackets += r.packetsSent ?? 0;
          } else if (r.kind === 'video') {
            out.outVideoBytes += r.bytesSent ?? 0;
            out.outVideoFrames += r.framesEncoded ?? 0;
          }
        }
      });
    }
    return out;
  });
}

interface RenderedMedia {
  videos: Array<{ width: number; height: number; ready: number; muted: boolean }>;
  remoteAudio: number;
  remoteVideo: number;
}

// rendered reads the tiles that are actually on screen: every remote video
// element must have decoded dimensions, and its stream must carry a live,
// unmuted audio track beside the video track.
async function rendered(page: Page): Promise<RenderedMedia> {
  return page.evaluate(() => {
    const out: RenderedMedia = { videos: [], remoteAudio: 0, remoteVideo: 0 };
    const videos = [...document.querySelectorAll('[data-testid="call-tile"] video')] as HTMLVideoElement[];
    for (const v of videos) {
      out.videos.push({
        width: v.videoWidth,
        height: v.videoHeight,
        ready: v.readyState,
        muted: v.muted,
      });
      if (v.muted) continue;
      const stream = v.srcObject as MediaStream | null;
      if (!stream) continue;
      if (stream.getAudioTracks().some((t) => t.readyState === 'live' && !t.muted && t.enabled)) {
        out.remoteAudio++;
      }
      if (stream.getVideoTracks().some((t) => t.readyState === 'live' && !t.muted && t.enabled)) {
        out.remoteVideo++;
      }
    }
    return out;
  });
}

async function signIn(page: Page, address: string): Promise<void> {
  await page.goto('/login');
  await page.getByLabel('Email').fill(address);
  await page.getByLabel('Password').fill(PASS);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL(/\/dashboard$/);
}

async function ensureThirdUser(request: APIRequestContext): Promise<void> {
  const login = await request.post('/api/v1/auth/login', {
    data: { login: USER, password: PASS },
  });
  expect(login.ok(), 'organiser API login').toBeTruthy();
  const token = (await login.json()).access_token as string;
  const created = await request.post('/api/v1/admin/users', {
    headers: { Authorization: `Bearer ${token}` },
    data: {
      address: THIRD,
      source: 'local',
      password: PASS,
      must_change_password: false,
    },
  });
  // A second test in the same run sees the account already there.
  expect([201, 409]).toContain(created.status());
}

async function createMeeting(
  page: Page,
  title: string,
  attendees: string[],
  opts: { webinar?: boolean; host?: string } = {},
): Promise<void> {
  await page.goto('/meetings');
  await page.getByRole('button', { name: 'New meeting' }).click();
  await page.getByLabel('Title').fill(title);
  await page.locator('textarea[name="attendees"]').fill(attendees.join('\n'));
  if (opts.webinar) {
    await page.getByLabel('One-way conference (webinar)').check();
    if (opts.host) await page.locator('input[name="host"]').fill(opts.host);
  }
  await page.getByRole('button', { name: 'Create and invite' }).click();
  await page.waitForURL(/\/meetings\/[A-Za-z0-9_@-]+$/);
  await expect(page.getByRole('heading', { name: title })).toBeVisible();
}

async function openMeeting(page: Page, title: string): Promise<void> {
  await page.goto('/meetings');
  await expect(page.getByText(title).first()).toBeVisible();
  await page.getByText(title).first().click();
  await expect(page.getByRole('heading', { name: title })).toBeVisible();
}

async function joinRoom(page: Page): Promise<void> {
  await page.goto((await page.getByRole('link', { name: 'Join meeting' }).getAttribute('href')) ?? '');
  await page.waitForURL(/\/meetings\/[^/]+\/room/);
  await page.getByTestId('prejoin-join').click();
  await expect(page.getByTestId('call-grid')).toBeVisible({ timeout: 15000 });
  const enable = page.getByTestId('enable-audio');
  if (await enable.isVisible().catch(() => false)) await enable.click();
}

async function expectAudioAndVideoIn(page: Page, who: string, remotes: number): Promise<MediaStats> {
  await expect
    .poll(async () => (await stats(page)).inVideoFrames, {
      timeout: 30000,
      message: `${who}: inbound video frames`,
    })
    .toBeGreaterThan(0);
  await expect
    .poll(async () => (await stats(page)).inAudioBytes, {
      timeout: 30000,
      message: `${who}: inbound audio bytes`,
    })
    .toBeGreaterThan(0);
  await expect
    .poll(async () => {
      const r = await rendered(page);
      return r.remoteVideo >= remotes && r.remoteAudio >= remotes;
    }, {
      timeout: 30000,
      message: `${who}: ${remotes} remote tile(s) rendering live audio+video`,
    })
    .toBe(true);
  const r = await rendered(page);
  expect(r.remoteVideo, `${who}: rendered remote video tracks`).toBeGreaterThanOrEqual(remotes);
  expect(r.remoteAudio, `${who}: rendered remote audio tracks`).toBeGreaterThanOrEqual(remotes);
  for (const v of r.videos.filter((x) => !x.muted)) {
    expect(v.width, `${who}: decoded video width`).toBeGreaterThan(0);
    expect(v.height, `${who}: decoded video height`).toBeGreaterThan(0);
    expect(v.ready, `${who}: video readyState`).toBeGreaterThanOrEqual(2);
  }
  const s = await stats(page);
  expect(s.inVideoBytes, `${who}: inbound video bytes`).toBeGreaterThan(0);
  expect(s.inAudioPackets, `${who}: inbound audio packets`).toBeGreaterThan(0);
  return s;
}

async function expectSendingAudioAndVideo(page: Page, who: string): Promise<MediaStats> {
  await expect
    .poll(async () => (await stats(page)).outVideoFrames, {
      timeout: 30000,
      message: `${who}: outbound video frames`,
    })
    .toBeGreaterThan(0);
  await expect
    .poll(async () => (await stats(page)).outAudioBytes, {
      timeout: 30000,
      message: `${who}: outbound audio bytes`,
    })
    .toBeGreaterThan(0);
  return stats(page);
}

test.describe('meetings audio and video', () => {
  test('regular meeting: three accounts hear and see each other', async ({ browser, request }) => {
    await ensureThirdUser(request);
    const title = `AV regular ${RUN}`;

    const organiser = await browser.newPage();
    await organiser.addInitScript(instrument);
    await signIn(organiser, USER);
    await createMeeting(organiser, title, [GUEST, THIRD]);
    await joinRoom(organiser);

    const guest = await browser.newPage();
    await guest.addInitScript(instrument);
    await signIn(guest, GUEST);
    await openMeeting(guest, title);
    await joinRoom(guest);

    // The second guest joins last, so both the organiser's and the first
    // guest's audio already exist on the media server when this socket joins.
    const third = await browser.newPage();
    await third.addInitScript(instrument);
    await signIn(third, THIRD);
    await openMeeting(third, title);
    await joinRoom(third);

    for (const [page, others] of [
      [organiser, [GUEST, THIRD]],
      [guest, [USER, THIRD]],
      [third, [USER, GUEST]],
    ] as const) {
      await expect(page.getByTestId('call-tile').filter({ hasText: 'You' })).toBeVisible();
      for (const member of others) {
        await expect(page.getByTestId('call-tile').filter({ hasText: member })).toBeVisible();
      }
    }

    for (const [page, who] of [
      [organiser, 'organiser'],
      [guest, 'guest'],
      [third, 'third'],
    ] as const) {
      await expectAudioAndVideoIn(page, who, 2);
      await expectSendingAudioAndVideo(page, who);
    }

    await organiser.close();
    await guest.close();
    await third.close();
  });

  test('webinar: presenter media reaches every guest, floor grants audio', async ({ browser, request }) => {
    await ensureThirdUser(request);
    const title = `AV webinar ${RUN}`;

    const organiser = await browser.newPage();
    await organiser.addInitScript(instrument);
    await signIn(organiser, USER);
    await createMeeting(organiser, title, [GUEST, THIRD], { webinar: true });
    await joinRoom(organiser);

    const guest = await browser.newPage();
    await guest.addInitScript(instrument);
    await signIn(guest, GUEST);
    await openMeeting(guest, title);
    await joinRoom(guest);

    const third = await browser.newPage();
    await third.addInitScript(instrument);
    await signIn(third, THIRD);
    await openMeeting(third, title);
    await joinRoom(third);

    // Presenter sends both media kinds; both guests receive both.
    await expectSendingAudioAndVideo(organiser, 'organiser presenter');
    await expectAudioAndVideoIn(guest, 'guest from presenter', 1);
    await expectAudioAndVideoIn(third, 'third guest from presenter', 1);

    // The guests joined muted and with their cameras off: no guest media
    // reaches the organiser before the floor is granted.
    await expect.poll(async () => (await stats(organiser)).inAudioBytes, { timeout: 10000 }).toBe(0);
    await expect.poll(async () => (await stats(organiser)).inVideoFrames, { timeout: 10000 }).toBe(0);
    const guestBefore = await stats(guest);
    expect(guestBefore.outAudioBytes, 'guest audio before floor').toBe(0);
    expect(guestBefore.outVideoBytes, 'guest video before floor').toBe(0);

    // A guest asks for the floor; the presenter grants it. The guest's audio
    // then reaches the presenter and the other guest.
    await guest.getByTestId('raise-hand').click();
    const hands = organiser.getByTestId('raised-hands');
    await expect(hands).toContainText(GUEST, { timeout: 15000 });
    await hands.getByRole('button', { name: 'Allow to speak' }).click();
    await expect(guest.getByRole('button', { name: 'Mute' })).toBeVisible({ timeout: 15000 });

    await expect.poll(async () => (await stats(guest)).outAudioBytes, {
      timeout: 30000,
      message: 'guest sending audio after floor grant',
    }).toBeGreaterThan(0);
    await expect.poll(async () => (await stats(organiser)).inAudioBytes, {
      timeout: 30000,
      message: 'presenter hears the guest with the floor',
    }).toBeGreaterThan(0);
    await expect.poll(async () => (await stats(third)).inAudioBytes, {
      timeout: 30000,
      message: 'other guest hears the guest with the floor',
    }).toBeGreaterThan(0);

    // Revoking the floor puts the guest back in listen-only mode.
    await hands.getByRole('button', { name: 'Mute' }).click();
    await expect(guest.getByRole('button', { name: 'Unmute' })).toBeVisible({ timeout: 15000 });

    await organiser.close();
    await guest.close();
    await third.close();
  });

  test('webinar: the explicitly named host is the presenter, not the organiser', async ({ browser, request }) => {
    await ensureThirdUser(request);
    const title = `AV named host ${RUN}`;

    const organiser = await browser.newPage();
    await organiser.addInitScript(instrument);
    await signIn(organiser, USER);
    await createMeeting(organiser, title, [THIRD], { webinar: true, host: GUEST });

    // The named host signs in with their own account and joins first as the
    // presenter.
    const host = await browser.newPage();
    await host.addInitScript(instrument);
    await signIn(host, GUEST);
    await openMeeting(host, title);
    await joinRoom(host);
    await expect(host.getByRole('button', { name: 'Mute' })).toBeVisible({ timeout: 15000 });
    await expect(host.getByTestId('share-screen')).toBeVisible();
    await expect(host.getByTestId('raise-hand')).toHaveCount(0);

    // The organiser is not the presenter when a host was named: they join
    // muted and ask for the floor like any other guest.
    await openMeeting(organiser, title);
    await joinRoom(organiser);
    await expect(organiser.getByRole('button', { name: 'Unmute' })).toBeVisible();
    await expect(organiser.getByTestId('raise-hand')).toBeVisible();
    await expect(organiser.getByTestId('share-screen')).toHaveCount(0);

    const third = await browser.newPage();
    await third.addInitScript(instrument);
    await signIn(third, THIRD);
    await openMeeting(third, title);
    await joinRoom(third);
    await expect(third.getByRole('button', { name: 'Unmute' })).toBeVisible();

    // The host's camera and microphone reach both guests.
    await expectSendingAudioAndVideo(host, 'named host presenter');
    await expectAudioAndVideoIn(organiser, 'organiser from named host', 1);
    await expectAudioAndVideoIn(third, 'third guest from named host', 1);

    // The organiser raises a hand, and the host (not the organiser) can grant
    // and then take back the floor.
    await organiser.getByTestId('raise-hand').click();
    const hands = host.getByTestId('raised-hands');
    await expect(hands).toContainText(USER, { timeout: 15000 });
    await hands.getByRole('button', { name: 'Allow to speak' }).click();
    await expect(organiser.getByRole('button', { name: 'Mute' })).toBeVisible({ timeout: 15000 });
    await expect.poll(async () => (await stats(host)).inAudioBytes, {
      timeout: 30000,
      message: 'named host hears the organiser with the floor',
    }).toBeGreaterThan(0);
    await hands.getByRole('button', { name: 'Mute' }).click();
    await expect(organiser.getByRole('button', { name: 'Unmute' })).toBeVisible({ timeout: 15000 });

    await organiser.close();
    await host.close();
    await third.close();
  });
});
