import { Page, expect, test } from '@playwright/test';

// The composer's assistant panel: the waiting room when no endpoint is
// configured, and the personal endpoint — the browser's own configuration,
// saved in the browser and forwarded by the server — when the user sets one.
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

  // Saving a key switches the panel to personal mode. The configuration is
  // the browser's: the server is asked about completions, not about the key.
  await page.locator('input[placeholder="gpt-4o-mini"]').fill('gpt-4o-mini');
  await page.locator('input[type="password"]').fill('sk-e2e-test');
  // A plain-HTTP address beyond the local network warns while it is typed —
  // the conversation would travel in the clear, and the user says so before
  // saving, not after.
  await panel
    .locator('input[placeholder="https://api.openai.com/v1"]')
    .fill('http://203.0.113.9/v1');
  await expect(page.getByTestId('ai-insecure-endpoint')).toBeVisible();
  await page.getByRole('button', { name: 'Save', exact: true }).first().click();
  await expect(panel.getByText('Personal key')).toBeVisible();
  await expect(page.getByTestId('ai-settings')).toHaveCount(0);

  // The warning rides with the endpoint: the conversation panel carries it
  // while the insecure endpoint is the one in use.
  await expect(panel.getByTestId('ai-insecure-warning')).toBeVisible();

  // The key is the browser's: it is in localStorage, and the assistant still
  // answers "not configured" for the organization part of the status.
  const stored = await page.evaluate(() => localStorage.getItem('linchange.ai.personal.v1'));
  expect(stored).toContain('sk-e2e-test');

  // Removing it returns the panel to the waiting room, and the warning goes
  // with the endpoint it belonged to.
  await page.getByRole('button', { name: 'Assistant settings' }).click();
  await page.getByRole('button', { name: 'Remove', exact: true }).click();
  await expect(
    page.getByText('Your organization has not set up the AI assistant.'),
  ).toBeVisible();
  await expect(page.getByTestId('ai-insecure-warning')).toHaveCount(0);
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

// A real chat, end to end, through a real OpenAI-compatible endpoint: the
// organization's assistant is configured through the administration API with
// an empty key — a self-hosted endpoint on a private network needs none — and
// the assistant answers for real. The endpoint lives on the deployment's
// network, so the test skips when it cannot be reached.
const CHAT_URL = process.env.E2E_CHAT_URL ?? 'http://10.254.254.132:8080/v1';
const CHAT_MODEL = process.env.E2E_CHAT_MODEL ?? 'deepseek-v4.1-flash';

test('the assistant chats through a keyless OpenAI-compatible endpoint', async ({ page }) => {
  // The endpoint may be slow to answer — a real model, reasoning over the
  // tool schema, on a private network. The test allows it up to five minutes.
  test.setTimeout(330_000);
  try {
    const probe = await fetch(`${CHAT_URL}/models`, { signal: AbortSignal.timeout(10_000) });
    if (!probe.ok) throw new Error(`status ${probe.status}`);
  } catch {
    test.skip(true, `${CHAT_URL} is not reachable`);
    return;
  }

  await signIn(page);

  // The configuration goes through the administration API — the e2e user is a
  // domain admin — with an empty key, which an OpenAI-compatible endpoint
  // accepts. The access token comes from the stored refresh token, the way
  // any client of the API would.
  await page.evaluate(async ({ url, model }) => {
    const rt = localStorage.getItem('linchange.refresh') ?? '';
    const refreshed = await fetch('/api/v1/auth/refresh', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ refresh_token: rt }),
    });
    const auth = (await refreshed.json()) as { access_token?: string; refresh_token?: string };
    // The refresh rotates: the token just used cannot mint another pair. Keep
    // the new one stored, or the app's next full load finds a stale session.
    if (auth.refresh_token) localStorage.setItem('linchange.refresh', auth.refresh_token);
    const token = auth.access_token ?? '';
    const headers: Record<string, string> = {
      'Content-Type': 'application/json',
      Authorization: `Bearer ${token}`,
    };

    // The organization of the e2e user's domain, or a fresh one for it.
    let wgId = 0;
    const list = (await (await fetch('/api/v1/admin/workgroups', { headers })).json()) as {
      workgroups?: Array<{ id: number; domain?: string }>;
    };
    for (const wg of list.workgroups ?? []) {
      if ((wg.domain ?? '') === 'example.com') {
        wgId = wg.id;
        break;
      }
    }
    if (!wgId) {
      const created = (await (
        await fetch('/api/v1/admin/workgroups', {
          method: 'POST',
          headers,
          body: JSON.stringify({ name: 'E2E Chat', domain: 'example.com' }),
        })
      ).json()) as { id?: number };
      wgId = created.id ?? 0;
    }
    if (!wgId) throw new Error('no workgroup for example.com');

    const put = await fetch(`/api/v1/admin/workgroups/${wgId}/ai-config`, {
      method: 'PUT',
      headers,
      body: JSON.stringify({ provider: 'openai', baseUrl: url, model, apiKey: '' }),
    });
    if (!put.ok) throw new Error(`ai-config: ${put.status} ${await put.text()}`);
  }, { url: CHAT_URL, model: CHAT_MODEL });

  try {
    // The section picks the organization's assistant up, and the chat answers
    // for real. The model may think before it answers — its reasoning rides in
    // the same turn — so the test waits for the answer itself: the chat the
    // user resumes must carry what the model said, stored or not.
    await page.goto('/ai');
    await expect(page.getByTestId('ai-section')).toBeVisible();
    await page.getByTestId('ai-input').fill('Reply with exactly one word: pong');
    await page.getByTestId('ai-send').click();
    await expect(page.locator('[data-testid="ai-error"]')).toHaveCount(0);

    // The answer is stored, not only streamed: poll the chat until the
    // assistant's stored text carries it. The poll is the assertion — a chat
    // that never carries the answer fails it.
    const token = await page.evaluate(async () => {
      const rt = localStorage.getItem('linchange.refresh') ?? '';
      const refreshed = await fetch('/api/v1/auth/refresh', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ refresh_token: rt }),
      });
      const auth = (await refreshed.json()) as {
        access_token?: string;
        refresh_token?: string;
      };
      if (auth.refresh_token) localStorage.setItem('linchange.refresh', auth.refresh_token);
      return auth.access_token ?? '';
    });
    await expect
      .poll(
        async () => {
          return page.evaluate(async (tok) => {
            const headers: Record<string, string> = { Authorization: `Bearer ${tok}` };
            const list = (await (await fetch('/api/v1/ai/chats', { headers })).json()) as {
              chats?: Array<{ id: number }>;
            };
            const id = list.chats?.[0]?.id ?? 0;
            if (!id) return '';
            const detail = (await (
              await fetch(`/api/v1/ai/chats/${id}`, { headers })
            ).json()) as { messages?: Array<{ role: string; content?: string }> };
            return (detail.messages ?? [])
              .filter((m) => m.role === 'assistant')
              .map((m) => m.content ?? '')
              .join(' ');
          }, token);
        },
        { timeout: 300_000, intervals: [2000] },
      )
      .toMatch(/pong/i);
  } finally {
    // The configuration is this test's: remove it so the suite's other tests
    // find the stack as they expect it.
    await page.evaluate(async () => {
      const rt = localStorage.getItem('linchange.refresh') ?? '';
      const refreshed = await fetch('/api/v1/auth/refresh', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ refresh_token: rt }),
      });
      const auth = (await refreshed.json()) as { access_token?: string; refresh_token?: string };
      if (auth.refresh_token) localStorage.setItem('linchange.refresh', auth.refresh_token);
      const headers: Record<string, string> = {
        'Content-Type': 'application/json',
        Authorization: `Bearer ${auth.access_token ?? ''}`,
      };
      const list = (await (await fetch('/api/v1/admin/workgroups', { headers })).json()) as {
        workgroups?: Array<{ id: number; domain?: string }>;
      };
      for (const wg of list.workgroups ?? []) {
        if ((wg.domain ?? '') === 'example.com') {
          await fetch(`/api/v1/admin/workgroups/${wg.id}/ai-config`, {
            method: 'DELETE',
            headers,
          });
        }
      }
      // The conversations this test started are its own: the stack goes back
      // to the state it was found in.
      const mine = (await (await fetch('/api/v1/ai/chats', {
        headers: { Authorization: `Bearer ${auth.access_token ?? ''}` },
      })).json()) as { chats?: Array<{ id: number }> };
      for (const chat of mine.chats ?? []) {
        await fetch(`/api/v1/ai/chats/${chat.id}`, {
          method: 'DELETE',
          headers: { Authorization: `Bearer ${auth.access_token ?? ''}` },
        });
      }
    });
  }
});

// The personal mode's whole path, through the server's forward: the user's own
// endpoint — a self-hosted address a browser could not reach directly — is
// allowed by the deployment's list (added here through the admin API, the way
// an administrator would), the configuration lives in the browser, and the
// answer comes back through the server and is stored like any other.
test('the personal endpoint chats through the server forward', async ({ page }) => {
  test.setTimeout(330_000);
  let host = '';
  try {
    const probe = await fetch(`${CHAT_URL}/models`, { signal: AbortSignal.timeout(10_000) });
    if (!probe.ok) throw new Error(`status ${probe.status}`);
    host = new URL(CHAT_URL).hostname;
  } catch {
    test.skip(true, `${CHAT_URL} is not reachable`);
    return;
  }

  await signIn(page);

  // The endpoint must be on the deployment's allowed provider hosts before the
  // forward will reach it — the allowlist is the SSRF boundary. The e2e user
  // administers the domain, so it can add it, and removes it afterwards.
  const allowed = await page.evaluate(async ({ host, chatUrl, model }) => {
    const rt = localStorage.getItem('linchange.refresh') ?? '';
    const refreshed = await fetch('/api/v1/auth/refresh', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ refresh_token: rt }),
    });
    const auth = (await refreshed.json()) as {
      access_token?: string;
      refresh_token?: string;
    };
    if (auth.refresh_token) localStorage.setItem('linchange.refresh', auth.refresh_token);
    const headers: Record<string, string> = {
      'Content-Type': 'application/json',
      Authorization: `Bearer ${auth.access_token ?? ''}`,
    };

    const added = await fetch('/api/v1/admin/ai/proxy-hosts', {
      method: 'POST',
      headers,
      body: JSON.stringify({ entry: host }),
    });
    if (!added.ok) return `proxy-hosts: ${added.status} ${await added.text()}`;

    // The personal configuration is the browser's own: it lives in
    // localStorage, exactly as the settings form would leave it — keyless,
    // because the endpoint on a private network needs no key.
    localStorage.setItem(
      'linchange.ai.personal.v1',
      JSON.stringify({ provider: 'openai', baseUrl: chatUrl, model, apiKey: '' }),
    );
    return '';
  }, { host, chatUrl: CHAT_URL, model: CHAT_MODEL });
  expect(allowed).toBe('');

  try {
    // The personal mode picks the configuration up and the forward carries the
    // completion; the answer is stored, so the test polls the chat for it.
    await page.goto('/ai');
    await expect(page.getByTestId('ai-section')).toBeVisible();
    await page.getByTestId('ai-input').fill('Reply with exactly one word: pong');
    await page.getByTestId('ai-send').click();
    await expect(page.locator('[data-testid="ai-error"]')).toHaveCount(0);

    const token = await page.evaluate(async () => {
      const rt = localStorage.getItem('linchange.refresh') ?? '';
      const refreshed = await fetch('/api/v1/auth/refresh', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ refresh_token: rt }),
      });
      const auth = (await refreshed.json()) as {
        access_token?: string;
        refresh_token?: string;
      };
      if (auth.refresh_token) localStorage.setItem('linchange.refresh', auth.refresh_token);
      return auth.access_token ?? '';
    });
    await expect
      .poll(
        async () => {
          return page.evaluate(async (tok) => {
            const headers: Record<string, string> = { Authorization: `Bearer ${tok}` };
            const list = (await (await fetch('/api/v1/ai/chats', { headers })).json()) as {
              chats?: Array<{ id: number }>;
            };
            const id = list.chats?.[0]?.id ?? 0;
            if (!id) return '';
            const detail = (await (
              await fetch(`/api/v1/ai/chats/${id}`, { headers })
            ).json()) as { messages?: Array<{ role: string; content?: string }> };
            return (detail.messages ?? [])
              .filter((m) => m.role === 'assistant')
              .map((m) => m.content ?? '')
              .join(' ');
          }, token);
        },
        { timeout: 300_000, intervals: [2000] },
      )
      .toMatch(/pong/i);
  } finally {
    // The test's own traces go: the allowlist entry it added, the
    // configuration it stored, the conversations it started.
    await page.evaluate(async ({ host }) => {
      localStorage.removeItem('linchange.ai.personal.v1');
      const rt = localStorage.getItem('linchange.refresh') ?? '';
      const refreshed = await fetch('/api/v1/auth/refresh', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ refresh_token: rt }),
      });
      const auth = (await refreshed.json()) as {
        access_token?: string;
        refresh_token?: string;
      };
      if (auth.refresh_token) localStorage.setItem('linchange.refresh', auth.refresh_token);
      const headers: Record<string, string> = {
        Authorization: `Bearer ${auth.access_token ?? ''}`,
      };
      const list = (await (
        await fetch('/api/v1/admin/ai/proxy-hosts', { headers })
      ).json()) as { hosts?: Array<{ id: number; entry: string }> };
      for (const h of list.hosts ?? []) {
        if (h.entry === host) {
          await fetch(`/api/v1/admin/ai/proxy-hosts/${h.id}`, { method: 'DELETE', headers });
        }
      }
      const chats = (await (await fetch('/api/v1/ai/chats', { headers })).json()) as {
        chats?: Array<{ id: number }>;
      };
      for (const chat of chats.chats ?? []) {
        await fetch(`/api/v1/ai/chats/${chat.id}`, { method: 'DELETE', headers });
      }
    }, { host });
  }
});