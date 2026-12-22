import { Page, expect, test } from '@playwright/test';
import { injectMail } from './smtp';

// One shared server + database for the whole run; every test signs in fresh and
// uses RUN-unique subjects so tests never collide with each other's messages.
const USER = process.env.E2E_USER ?? 'e2e-user@example.com';
const PASS = process.env.E2E_PASSWORD ?? 'correct horse battery staple';
const RUN = Date.now().toString(36);
const EXTERNAL = `external-${RUN}@example.invalid`;

async function signIn(page: Page): Promise<void> {
  await page.goto('/login');
  await page.getByLabel('Email').fill(USER);
  await page.getByLabel('Password').fill(PASS);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL(/\/dashboard$/);
}

// The inbox button carries an unread count when mail has arrived, so the
// folder buttons are matched as prefixes rather than exact names.
function folderButton(page: Page, name: string) {
  return page.locator('aside').getByRole('button', { name });
}

async function openSent(page: Page): Promise<void> {
  await folderButton(page, 'Sent').click();
}

async function sendCompose(page: Page, to: string, subject: string, body: string): Promise<void> {
  await page.goto('/mail/compose');
  await page.locator('#mc-to').fill(to);
  await page.locator('#mc-subject').fill(subject);
  await fillPlainTextBody(page, body);
  await page.getByRole('button', { name: 'Send' }).click();
  await page.waitForURL(/\/mail$/);
}

// The composer opens in rich text; the plain-text mode has the simple textarea
// the tests fill, so switch to it rather than driving the editor's iframe.
async function fillPlainTextBody(page: Page, body: string): Promise<void> {
  await page.getByRole('button', { name: 'Plain text', exact: true }).click();
  await page.locator('textarea[name="body"]').fill(body);
}

test.describe('webmail', () => {
  test('signs in and shows the standard folders', async ({ page }) => {
    await signIn(page);
    await page.goto('/mail');
    for (const name of ['INBOX', 'Sent', 'Drafts', 'Junk', 'Trash', 'Archive']) {
      await expect(folderButton(page, name)).toBeVisible();
    }
    await expect(page.getByText('Select a message to read it.')).toBeVisible();
  });

  test('sends a message with an attachment and files it in Sent', async ({ page }) => {
    const subject = `E2E ${RUN} with attachment`;
    const body = `Playwright says hello (${RUN}).`;

    await signIn(page);
    await page.goto('/mail/compose');
    await page.locator('#mc-to').fill(EXTERNAL);
    await page.locator('#mc-subject').fill(subject);
    await fillPlainTextBody(page, body);
    await page
      .locator('input[type="file"]')
      .setInputFiles([
        { name: 'note.txt', mimeType: 'text/plain', buffer: Buffer.from('hello from playwright') },
      ]);
    await expect(page.getByText('note.txt')).toBeVisible();

    await page.getByRole('button', { name: 'Send' }).click();
    await page.waitForURL(/\/mail$/);
    await openSent(page);
    await page.getByText(subject).first().click();

    await expect(page.getByRole('heading', { name: subject })).toBeVisible();
    await expect(page.locator('pre')).toContainText(body);
    await expect(page.getByText('note.txt')).toBeVisible();
  });

  test('autosaves an edited message to Drafts every thirty seconds', async ({ page }) => {
    const subject = `Draft timed ${RUN}`;
    await signIn(page);
    await page.goto('/mail/compose');
    await page.locator('#mc-subject').fill(subject);
    await fillPlainTextBody(page, `Autosaved body (${RUN}).`);
    await expect(page.getByText('Message saved to Drafts.')).toBeVisible({ timeout: 40_000 });
    await page.goto('/mail');
    await folderButton(page, 'Drafts').click();
    await expect(page.getByText(subject).first()).toBeVisible({ timeout: 10_000 });
  });

  test('saves an edited message when the tab hides and when the composer is left', async ({ page }) => {
    const hiddenSubject = `Draft hidden ${RUN}`;
    const leaveSubject = `Draft leave ${RUN}`;
    await signIn(page);
    await page.goto('/mail/compose');
    await page.locator('#mc-subject').fill(hiddenSubject);
    await fillPlainTextBody(page, `Hidden body (${RUN}).`);
    await page.evaluate(() => {
      Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'hidden' });
      document.dispatchEvent(new Event('visibilitychange'));
    });
    await expect(page.getByText('Message saved to Drafts.')).toBeVisible();

    // Leaving the composer stores the latest edit without waiting for a tick.
    await page.locator('#mc-subject').fill(leaveSubject);
    await page.getByRole('link', { name: 'Mail' }).click();
    await page.waitForURL(/\/mail$/);
    await page.waitForTimeout(1_500);
    await folderButton(page, 'Drafts').click();
    await expect(page.getByText(leaveSubject).first()).toBeVisible({ timeout: 10_000 });
  });

  test('replies to a sent message', async ({ page }) => {
    const subject = `E2E ${RUN} reply target`;
    const body = `Original message (${RUN}).`;

    await signIn(page);
    await sendCompose(page, EXTERNAL, subject, body);
    await openSent(page);
    await page.getByText(subject).first().click();
    await expect(page.getByRole('heading', { name: subject })).toBeVisible();

    await page.getByRole('button', { name: 'Reply', exact: true }).click();
    // The composer opens as a right-hand pane, so the mail view stays put and
    // there is no navigation to wait for. The pane's chunk loads lazily; the
    // subject assertion retries until the prefilled composer is showing.
    await expect(page.locator('#mc-subject')).toHaveValue(new RegExp(`^Re: `));
    await fillPlainTextBody(page, `Reply body (${RUN}).`);
    await page.getByRole('button', { name: 'Send' }).click();
    // Sending closes the pane and leaves the mail view in place.

    await openSent(page);
    await expect(page.getByText(`Re: ${subject}`).first()).toBeVisible();
  });

  test('searches a folder', async ({ page }) => {
    const subject = `E2E ${RUN} searchable`;
    await signIn(page);
    await sendCompose(page, EXTERNAL, subject, `Something to find (${RUN}).`);
    await openSent(page);
    await page.getByPlaceholder('Search mail').fill(subject);
    await page.getByRole('button', { name: 'Search', exact: true }).click();

    await expect(page.getByText(`Results for “${subject}”`)).toBeVisible();
    await expect(page.getByText(subject).first()).toBeVisible();
  });

  test('creates and deletes a folder', async ({ page }) => {
    const name = `E2E Folder ${RUN}`;
    await signIn(page);
    await page.goto('/mail');

    await page.getByRole('button', { name: 'New folder' }).click();
    await page.getByRole('dialog').getByLabel('Name').fill(name);
    await page.getByRole('dialog').getByRole('button', { name: 'Create' }).click();
    await expect(folderButton(page, name)).toBeVisible();

    await folderButton(page, name).click();
    page.once('dialog', (d) => void d.accept());
    await page.getByRole('button', { name: 'Delete', exact: true }).click();
    await expect(folderButton(page, name)).toHaveCount(0);
  });

  test('creates, disables and deletes a rule', async ({ page }) => {
    const name = `E2E rule ${RUN}`;
    await signIn(page);
    await page.goto('/mail/rules');
    await expect(page.getByRole('heading', { name: 'Rules' })).toBeVisible();

    await page.getByRole('button', { name: 'New rule' }).click();
    await page.getByPlaceholder('e.g. Invoices to the archive').fill(name);

    const selects = page.locator('form select.rrule');
    await selects.nth(0).selectOption('subject');
    await page.getByPlaceholder('Value').fill(`e2e-${RUN}`);
    await selects.nth(2).selectOption('move');
    await selects.nth(3).selectOption('Archive');

    await page.getByRole('button', { name: 'Save rule' }).click();
    await expect(page.getByRole('heading', { name: 'New rule' })).toHaveCount(0);
    await expect(page.getByText(name)).toBeVisible();

    const enabled = page.getByTitle('Enabled');
    await enabled.click();
    await expect(enabled).not.toBeChecked();

    page.once('dialog', (d) => void d.accept());
    await page.getByRole('button', { name: 'Delete', exact: true }).click();
    await expect(page.getByText(name)).toHaveCount(0);
  });

  test('an open inbox brings in new mail by itself', async ({ page, browser }) => {
    const subject = `E2E ${RUN} live arrival`;
    await signIn(page);
    await page.goto('/mail');
    await expect(page.getByText('Select a message to read it.')).toBeVisible();

    // Compose in another signed-in tab, leaving the Inbox open in this one: the
    // periodic look is what has to put the message into the list.
    const otherContext = await browser.newContext();
    const other = await otherContext.newPage();
    await signIn(other);
    await sendCompose(other, USER, subject, `Live arrival (${RUN}).`);
    await otherContext.close();

    await expect(page.getByText(subject).first()).toBeVisible({ timeout: 45_000 });
  });

  test('opens a shared mailbox and files a message with an editor grant', async ({ page }) => {
    const subject = `E2E ${RUN} to the team`;

    await signIn(page);
    // Mail addressed to the shared mailbox lands in that mailbox's own inbox.
    await sendCompose(page, 'team@example.com', subject, `Team copy (${RUN}).`);

    await page.goto('/mail');
    await expect(page.getByText('Shared with you')).toBeVisible();
    // Delivery is asynchronous. The Inbox now looks again on its own, so the
    // message appears in the open shared inbox without clicking it again.
    await page.getByText('Team Mailbox').first().click();
    const message = page.getByText(subject).first();
    await expect(message).toBeVisible({ timeout: 45_000 });
    await message.click();
    await expect(page.getByRole('heading', { name: subject })).toBeVisible();
    await expect(page.locator('pre')).toContainText(`Team copy (${RUN}).`);

    // The seeded member holds an editor grant — the level that may move or
    // delete somebody else's mail — so the interface administers the team
    // mailbox instead of refusing on its behalf. The message leaves the shared
    // inbox for that mailbox's own Trash, never the member's: their own Trash
    // is still empty, and the count beside the shared folder is what tells the
    // two apart.
    await page.locator('app-mail-reader').getByRole('button', { name: 'Trash' }).click();
    await expect(page.getByText(subject)).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Trash 1' })).toBeVisible();
  });
});


type RichTextWindow = Window & {
  tinymce?: {
    activeEditor?: {
      initialized: boolean;
      getContent(): string;
      setContent(html: string): void;
      fire(event: string): void;
    };
  };
};

async function waitForEditor(page: Page): Promise<void> {
  await expect
    .poll(() =>
      page.evaluate(() => {
        const w = window as RichTextWindow;
        return !!w.tinymce?.activeEditor?.initialized;
      }),
    )
    .toBe(true);
  await expect(page.locator('iframe.tox-edit-area__iframe')).toBeVisible();
}

async function editorContent(page: Page): Promise<string> {
  return page.evaluate(() => {
    const w = window as RichTextWindow;
    return w.tinymce?.activeEditor?.getContent() ?? '';
  });
}

async function setEditorContent(page: Page, html: string): Promise<void> {
  await waitForEditor(page);
  await page.evaluate((content) => {
    const editor = (window as RichTextWindow).tinymce!.activeEditor!;
    editor.setContent(content);
    editor.fire('change');
  }, html);
}

const SIGNATURE_PNG =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=';

function occurrences(haystack: string, needle: string): number {
  return haystack.split(needle).length - 1;
}

test.describe('webmail drafts and signatures', () => {
  test('saves and reopens a draft with its body intact', async ({ page }) => {
    const subject = `E2E ${RUN} saved draft`;
    const body = `Draft body (${RUN}).`;

    await signIn(page);
    await page.goto('/mail/compose');
    await page.locator('#mc-to').fill(EXTERNAL);
    await page.locator('#mc-subject').fill(subject);
    await fillPlainTextBody(page, body);
    await page.getByRole('button', { name: 'Save draft' }).click();
    await page.waitForURL(/\/mail$/);

    await folderButton(page, 'Drafts').click();
    await expect(page.getByText(subject).first()).toBeVisible();
    await page.getByText(subject).first().click();
    // Clicking a draft opens it for editing in the composer pane, not the
    // read-only reader, so the mail view stays and the message is editable.
    await expect(page.locator('#mc-subject')).toHaveValue(subject);
    // It was saved as plain text, so it reopens in plain-text mode with the
    // body intact.
    await expect(page.locator('textarea[name="body"]')).toHaveValue(body);
  });

  test('edit during a pending save survives, failed saves keep edits and clear resets', async ({
    page,
  }) => {
    const marker = `E2E signature ${RUN}`;
    const first = `<p>${marker} submitted</p>`;
    const newest = `<p>${marker} newest</p>`;

    await signIn(page);
    await page.goto('/mail/signature');
    await waitForEditor(page);

    let release!: () => void;
    const gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    let requestHeld!: () => void;
    const held = new Promise<void>((resolve) => {
      requestHeld = resolve;
    });
    let submittedBody = '';
    const signatureUrl = '**/api/v1/mail/signature';
    await page.route(signatureUrl, async (route) => {
      if (route.request().method() === 'PUT') {
        submittedBody = route.request().postData() ?? '';
        requestHeld();
        await gate;
      }
      await route.continue();
    });

    await setEditorContent(page, first);
    await expect(page.locator('pre')).toContainText(`${marker} submitted`);
    await page.getByRole('button', { name: 'Save signature' }).click();
    await held;
    await expect(page.getByRole('button', { name: 'Saving…' })).toBeVisible();

    // The user types newer text while the first save is still in flight.
    await setEditorContent(page, newest);
    await expect(page.locator('pre')).toContainText(`${marker} newest`);
    release();

    await expect(page.getByRole('button', { name: 'Save signature' })).toBeEnabled();
    expect(submittedBody).toContain(`${marker} submitted`);
    expect(await editorContent(page)).toContain(`${marker} newest`);
    await expect(page.getByText('Signature saved.')).toHaveCount(0);

    // A failed save also leaves the newest edit in place.
    await page.unroute(signatureUrl);
    await page.route(signatureUrl, async (route) => {
      if (route.request().method() === 'PUT') {
        await route.fulfill({
          status: 500,
          contentType: 'application/json',
          body: JSON.stringify({ error: 'simulated signature failure' }),
        });
        return;
      }
      await route.continue();
    });
    await page.getByRole('button', { name: 'Save signature' }).click();
    await expect(page.getByText('simulated signature failure')).toBeVisible();
    await expect(page.getByRole('button', { name: 'Save signature' })).toBeEnabled();
    expect(await editorContent(page)).toContain(`${marker} newest`);
    await expect(page.getByText('Signature saved.')).toHaveCount(0);

    await page.unroute(signatureUrl);
    await page.getByRole('button', { name: 'Save signature' }).click();
    await expect(page.getByText('Signature saved.')).toBeVisible();
    await page.reload();
    await waitForEditor(page);
    await expect.poll(() => editorContent(page)).toContain(`${marker} newest`);

    await page.getByRole('button', { name: 'Remove', exact: true }).click();
    await expect(page.getByRole('button', { name: 'Save signature' })).toBeEnabled();
    await expect.poll(() => editorContent(page)).not.toContain(marker);
    await expect(page.getByRole('button', { name: 'Remove', exact: true })).toHaveCount(0);
    await page.reload();
    await waitForEditor(page);
    await expect.poll(() => editorContent(page)).not.toContain(marker);
  });

  test('a saved signature image appears once in the editor, composer and sent mail', async ({
    page,
  }) => {
    const marker = `E2E image signature ${RUN}`;
    const alt = `e2e-signature-image-${RUN}`;
    const subject = `E2E ${RUN} signed with image`;
    const signature = `<p>${marker}</p><p><img src="${SIGNATURE_PNG}" alt="${alt}"></p>`;

    await signIn(page);
    await page.goto('/mail/signature');
    await waitForEditor(page);
    await setEditorContent(page, signature);
    await expect(page.locator('pre')).toContainText(marker);
    await page.getByRole('button', { name: 'Save signature' }).click();
    await expect(page.getByText('Signature saved.')).toBeVisible();

    await page.reload();
    await waitForEditor(page);
    await expect.poll(() => editorContent(page)).toContain(marker);
    const savedEditor = await editorContent(page);
    expect(occurrences(savedEditor, alt)).toBe(1);
    expect(occurrences(savedEditor, 'data:image/png;base64,')).toBe(1);

    // The composer preview is separate from the body and shows the stored image
    // once; it is not sent as part of the body.
    await page.goto('/mail/compose');
    const preview = page.getByText('Your signature (appended on send)').locator('..');
    await expect(preview).toContainText(marker);
    await expect(preview.locator('img')).toHaveCount(1);
    expect(occurrences(await preview.innerText(), marker)).toBe(1);

    await page.locator('#mc-to').fill(EXTERNAL);
    await page.locator('#mc-subject').fill(subject);
    await setEditorContent(page, `<p>Body for the signed message (${RUN}).</p>`);
    await page.getByRole('button', { name: 'Send' }).click();
    await page.waitForURL(/\/mail$/);

    await openSent(page);
    await page.getByText(subject).first().click();
    await expect(page.getByRole('heading', { name: subject })).toBeVisible();
    const frame = page.frameLocator('iframe[title="message body"]');
    await expect(frame.locator('body')).toContainText(marker);
    await expect(frame.locator('img')).toHaveCount(1);
    const bodyText = (await frame.locator('body').innerText()) ?? '';
    expect(occurrences(bodyText, marker)).toBe(1);

    // Leave the account without a signature for the other tests in the file.
    await page.goto('/mail/signature');
    await waitForEditor(page);
    await page.getByRole('button', { name: 'Remove', exact: true }).click();
    await expect(page.getByRole('button', { name: 'Save signature' })).toBeEnabled();
    await expect.poll(() => editorContent(page)).not.toContain(marker);
  });
});

// The shared mailbox the seed grants the user editor access to.
const SHARED = process.env.E2E_SHARED ?? 'team@example.com';

// The seeded user is a domain administrator, so the suite can change the
// shared mailbox grants through the real administration API and watch the mail
// view follow. The token comes from the same login endpoint the UI uses.
async function adminToken(page: Page): Promise<string> {
  const res = await page.request.post('/api/v1/auth/login', {
    data: { login: USER, password: PASS },
  });
  if (!res.ok()) throw new Error(`admin login failed: ${res.status()}`);
  const body = (await res.json()) as { access_token?: string };
  if (!body.access_token) throw new Error('login did not return an access token');
  return body.access_token;
}

// setSharedGrant raises the user's grant to a level, or takes it away with
// null. It is the administration API the admin page itself calls.
async function setSharedGrant(page: Page, token: string, level: string | null): Promise<void> {
  const url = `/api/v1/admin/shared-mailboxes/${SHARED}/members`;
  const headers = { Authorization: `Bearer ${token}` };
  const res =
    level === null
      ? await page.request.delete(url, { data: { member: USER }, headers })
      : await page.request.post(url, { data: { member: USER, level }, headers });
  if (!res.ok()) throw new Error(`the ${level ?? 'revocation'} failed: ${res.status()}`);
}

test.describe('webmail grants', () => {
  test('the sender list and an open draft follow a changed grant', async ({ page }) => {
    const subject = `E2E ${RUN} from the team`;
    const body = `Draft body (${RUN}).`;

    await signIn(page);

    // The seeded grant is editor: the mailbox is in the folder tree, readable
    // and fileable...
    await page.goto('/mail');
    await expect(page.getByText('Shared with you')).toBeVisible();

    // ...but sending as it is the owner's act, so the team address is not
    // offered as a sender.
    await page.goto('/mail/compose');
    await expect(page.locator('#mc-from option', { hasText: SHARED })).toHaveCount(0);

    // The administration page raises the grant to owner, and the confirmation
    // names the mailbox and the person it is granted to.
    await page.goto('/admin/shared-mailboxes');
    const levelSelect = page.locator('select[title*="send as the mailbox"]').first();
    await expect(levelSelect).toBeVisible();
    let confirmed = '';
    page.once('dialog', (dialog) => {
      confirmed = dialog.message();
      void dialog.accept();
    });
    await levelSelect.selectOption('owner');
    await expect(page.getByText(`now has owner access to ${SHARED}`)).toBeVisible();
    expect(confirmed).toContain(SHARED);
    expect(confirmed).toContain(USER);

    // With the owner grant the team address is offered, and the message keeps
    // its draft when the grant is taken away while it is open.
    await page.goto('/mail/compose');
    // An <option> is never "visible" to Playwright; its presence in the list is
    // what the owner grant changes.
    await expect(page.locator('#mc-from option', { hasText: SHARED })).toHaveCount(1);
    await page.locator('#mc-from').selectOption(SHARED);
    await page.locator('#mc-to').fill(EXTERNAL);
    await page.locator('#mc-subject').fill(subject);
    await fillPlainTextBody(page, body);

    const token = await adminToken(page);
    await setSharedGrant(page, token, null);
    await page.evaluate(() => window.dispatchEvent(new Event('focus')));

    // The sender is no longer available, but the identity is not swapped
    // silently: the draft is kept and the user confirms a sender.
    await expect(page.getByText(`You were writing as ${SHARED}`)).toBeVisible();
    await expect(page.locator('#mc-subject')).toHaveValue(subject);
    await expect(page.locator('textarea[name="body"]')).toHaveValue(body);

    // Confirming puts the message back on a footing it can be sent from.
    await page.getByRole('button', { name: `Send as ${USER}` }).click();
    await expect(page.locator('#mc-from')).toHaveValue(USER);
    await expect(page.getByText(`You were writing as ${SHARED}`)).toHaveCount(0);

    // Leave the account with the seeded editor grant for the suites after this one.
    await setSharedGrant(page, token, 'editor');
  });

  test('a withdrawn read permission closes the open shared mailbox', async ({ page }) => {
    const subject = `E2E ${RUN} open team inbox`;

    await signIn(page);
    await sendCompose(page, SHARED, subject, `Team copy (${RUN}).`);

    await page.goto('/mail');
    await page.getByText('Team Mailbox').first().click();
    // Delivery is asynchronous; the open inbox looks again on its own.
    await expect(page.getByText(subject).first()).toBeVisible({ timeout: 45_000 });

    const token = await adminToken(page);
    await setSharedGrant(page, token, null);
    await page.evaluate(() => window.dispatchEvent(new Event('focus')));

    // The mailbox leaves the sidebar, and the selection, the list and the
    // preview that belonged to it are cleared with it.
    await expect(page.getByText('Team Mailbox')).toHaveCount(0);
    await expect(page.getByText(subject)).toHaveCount(0);
    await expect(page.getByText('Select a message to read it.')).toBeVisible();

    // Restoring the grant brings the mailbox back.
    await setSharedGrant(page, token, 'editor');
    await page.evaluate(() => window.dispatchEvent(new Event('focus')));
    await expect(page.getByText('Team Mailbox')).toBeVisible();
  });
});

// inboxTotal reads the INBOX message count through the API, which wants the
// bearer token the page itself carries.
async function inboxTotal(page: Page, token: string): Promise<number> {
  const res = await page.request.get('/api/v1/mail/folders', {
    headers: { Authorization: `Bearer ${token}` },
  });
  if (!res.ok()) return -1;
  const body = (await res.json()) as { folders?: { name: string; total: number }[] };
  const inbox = (body.folders ?? []).find((f) => f.name.toUpperCase() === 'INBOX');
  return inbox ? inbox.total : -1;
}

// waitInboxAtLeast polls until INBOX holds at least `want` messages, because
// SMTP delivery is asynchronous relative to the test. The count is a floor,
// not an exact number: the shared stack already holds messages from the
// earlier tests in the suite.
async function waitInboxAtLeast(page: Page, token: string, want: number): Promise<void> {
  const deadline = Date.now() + 45_000;
  for (;;) {
    const got = await inboxTotal(page, token);
    if (got >= want) return;
    if (Date.now() > deadline) {
      throw new Error(`the inbox reached ${got} of ${want} messages in time`);
    }
    await page.waitForTimeout(500);
  }
}

test.describe('webmail list pagination', () => {
  test('reaching the bottom of the list loads the next page', async ({ page }) => {
    // One page of fifty plus five more: the oldest five can only appear once
    // the bottom of the list asks for the next page.
    const total = 55;

    await signIn(page);
    const token = await adminToken(page);
    const baseline = await inboxTotal(page, token);
    for (let i = 1; i <= total; i++) {
      await injectMail(USER, `E2E ${RUN} scroll ${i}`);
    }
    await waitInboxAtLeast(page, token, baseline + total);

    await page.goto('/mail');
    // The fifty injected messages are the newest, so the first page is scroll
    // 6 through scroll 55; the oldest five are not there yet. The matches are
    // exact: "scroll 5" is a prefix of "scroll 50" and its friends.
    await expect(page.getByText(`E2E ${RUN} scroll 6`, { exact: true })).toBeVisible();
    await expect(page.getByText(`E2E ${RUN} scroll 5`, { exact: true })).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Load older' })).toBeVisible();

    // Scrolling to the bottom is what loads the next page.
    await page
      .locator('section .overflow-y-auto')
      .first()
      .evaluate((el) => {
        el.scrollTop = el.scrollHeight;
      });

    // The oldest injected messages arrive with the next page.
    await expect(page.getByText(`E2E ${RUN} scroll 1`, { exact: true })).toBeVisible();
    await expect(page.getByText(`E2E ${RUN} scroll 5`, { exact: true })).toBeVisible();
  });
});
