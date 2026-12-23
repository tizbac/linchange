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

test('polls, notifications, and gantt smoke', async ({ browser, request }) => {
  const owner = await browser.newPage();
  await signIn(owner, USER);

  // Poll creation, sharing, guest notification and voting.
  await owner.goto('/apps/polls');
  await owner.getByRole('link', { name: 'New poll' }).click();
  await owner.getByPlaceholder('Poll title').fill(`E2E poll ${RUN}`);
  await owner.getByPlaceholder('Week 1').fill('Round 1');
  await owner.getByLabel('Options (one per line)').fill('Red\nBlue');
  await owner.getByRole('button', { name: 'Create poll' }).click();
  await owner.waitForURL(/\/apps\/polls\/\d+$/);
  await expect(owner.getByText('Round 1')).toBeVisible();
  await owner.getByPlaceholder('person@example.com').fill(GUEST);
  await owner.getByRole('button', { name: 'Share', exact: true }).click();
  await expect(owner.getByText(GUEST)).toBeVisible();

  const guest = await browser.newPage();
  await signIn(guest, GUEST);
  await expect(guest.getByTestId('notifications-unread')).toBeVisible();
  await guest.getByTestId('notifications-bell').click();
  await expect(guest.getByTestId('notifications-panel')).toContainText(`E2E poll ${RUN}`);
  await guest.getByTestId('notifications-panel').getByRole('button').filter({ hasText: `E2E poll ${RUN}` }).click();
  await guest.waitForURL(/\/apps\/polls\/\d+$/);
  await guest.getByLabel('Red').check();
  await guest.getByRole('button', { name: 'Vote' }).click();
  await expect(guest.getByText('Vote recorded.')).toBeVisible();
  await expect(guest.getByText('You have already voted in this run.')).toBeVisible();
  // Owner sees the result count.
  await owner.reload();
  await expect(owner.getByText('1 voter')).toBeVisible();

  // Notifications page mark read/delete.
  await guest.goto('/notifications');
  await expect(guest.getByText('Notifications').first()).toBeVisible();
  await expect(guest.getByRole('button', { name: 'Mark all read' })).toBeDisabled();

  // Gantt chart create + load, and conflict handling via API is covered by Go tests.
  const login = await request.post('/api/v1/auth/login', { data: { login: USER, password: PASS } });
  const auth = await login.json();
  const headers = { Authorization: `Bearer ${auth.access_token}` };
  const created = await request.post('/api/v1/gantt/charts', {
    headers,
    data: {
      name: `Gantt ${RUN}`,
      data: {
        data: [{ id: 1, text: `Task ${RUN}`, start_date: '2026-12-24 09:00', duration: 3, progress: 0.2 }],
        links: [],
      },
    },
  });
  expect(created.ok()).toBeTruthy();
  const chart = await created.json();
  await owner.goto(`/apps/gantt/${chart.id}`);
  await expect(owner.locator('#gantt_here')).toBeVisible();
  await expect(owner.locator('.gantt_task_line')).toBeVisible({ timeout: 15000 });
  await expect(owner.locator('#gantt_here')).toContainText(`Task ${RUN}`);

  await owner.close();
  await guest.close();
});

test('gantt: create from Apps, save as .lingantt, edit from Files and handle conflict', async ({ browser }) => {
  const owner = await browser.newPage();
  await signIn(owner, USER);
  const name = `Gantt UI ${Date.now().toString(36)}`;
  await owner.goto('/apps/gantt');
  await owner.getByPlaceholder('Project plan').fill(name);
  await owner.getByRole('button', { name: 'Create chart' }).click();
  await owner.waitForURL(/\/apps\/gantt\/\d+$/);
  await expect(owner.locator('#gantt_here')).toBeVisible();

  // Save the chart as a .lingantt file in Files.
  await owner.getByTestId('gantt-save-to-files').click();
  const dialog = owner.getByTestId('gantt-save-files-dialog');
  await expect(dialog).toBeVisible();
  await dialog.getByRole('button', { name: 'Save to Files' }).click();
  await expect(owner.getByText(new RegExp(`Saved “${name}\\.lingantt” to Files`))).toBeVisible();

  const login = await owner.request.post('/api/v1/auth/login', { data: { login: USER, password: PASS } });
  const auth = await login.json();
  const headers = { Authorization: `Bearer ${auth.access_token}` };
  const home = await (await owner.request.get('/api/v1/files/', { headers })).json();
  const file = (home.files as Array<Record<string, unknown>>).find((f) => f['name'] === `${name}.lingantt`);
  expect(file).toBeTruthy();
  expect(file!['gantt_file']).toBe(true);
  const fileId = file!['id'] as number;

  // Open the .lingantt file in the Gantt editor and edit it.
  await owner.goto(`/apps/gantt/file/${fileId}`);
  await expect(owner.getByText('.lingantt file')).toBeVisible();
  await expect(owner.locator('#gantt_here')).toBeVisible();
  await owner.evaluate(() => {
    const g = (window as unknown as { gantt: any }).gantt;
    const before = g.serialize().data.length;
    g.addTask({
      id: 987654,
      text: 'Lingantt task',
      start_date: '2026-12-24 09:00',
      duration: 3,
      progress: 0.1,
    });
    g.updateTask(987654);
    return before;
  });
  await expect(owner.getByText('Unsaved changes')).toBeVisible();
  await owner.getByTestId('gantt-save').click();
  await expect(owner.getByText('Chart saved to Files.')).toBeVisible();

  const metaRes = await owner.request.get(`/api/v1/files/files/${fileId}`, { headers });
  const meta = await metaRes.json();
  expect(meta['gantt_file']).toBe(true);
  const staleSha = meta['sha256'] as string;
  const downloaded = await (await owner.request.get(`/api/v1/files/files/${fileId}/download`, { headers })).text();
  expect(downloaded).toContain('Lingantt task');
  expect(downloaded).toContain('"format": "lingantt"');

  // Simulate somebody else saving the file, then edit here and hit a conflict.
  const remote = JSON.stringify({
    format: 'lingantt',
    version: 1,
    data: { data: [{ id: 1, text: 'Remote edit', start_date: '2026-12-24 09:00', duration: 2 }], links: [] },
  });
  const remoteSave = await owner.request.put(`/api/v1/files/files/${fileId}/content`, {
    headers: {
      ...headers,
      'Content-Type': 'application/vnd.linchange.gantt+json',
      'If-Match': `"${staleSha}"`,
    },
    data: remote,
  });
  expect(remoteSave.ok()).toBeTruthy();

  await owner.evaluate(() => {
    const g = (window as unknown as { gantt: any }).gantt;
    const t = g.getTask(987654);
    t.text = 'Local edit';
    g.updateTask(t.id);
  });
  await owner.getByTestId('gantt-save').click();
  await expect(owner.getByTestId('gantt-file-conflict')).toBeVisible();
  await owner.getByTestId('gantt-file-conflict').getByRole('button', { name: 'Overwrite' }).click();
  await expect(owner.getByTestId('gantt-file-conflict')).toHaveCount(0);
  await expect(owner.getByText('File overwritten.')).toBeVisible();
  await owner.close();
});
