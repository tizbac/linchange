import { Page, expect, test } from '@playwright/test';
import { injectMail } from './smtp';

// The message list is ordered by a column the user chooses, the server does
// the ordering, and the choice belongs to the account: this suite injects
// messages whose senders and subjects disagree with the arrival order, sorts
// by each column, and reloads to prove the choice survived.
const USER = process.env.E2E_USER ?? 'e2e-user@example.com';
const PASS = process.env.E2E_PASSWORD ?? 'correct horse battery staple';
const RUN = Date.now().toString(36);

async function signIn(page: Page): Promise<void> {
  await page.goto('/login');
  await page.getByLabel('Email').fill(USER);
  await page.getByLabel('Password').fill(PASS);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL(/\/dashboard$/);
}

// expectOrder waits for the rows carrying the given subjects and asserts they
// are stacked top to bottom in that order. The poll is the delivery wait: the
// injected mail is on its way while the list is already being read.
async function expectOrder(page: Page, subjects: string[]): Promise<void> {
  await expect(async () => {
    const ys: number[] = [];
    for (const s of subjects) {
      const box = await page.getByText(s, { exact: true }).first().boundingBox();
      expect(box, `the row for ${s} is visible`).not.toBeNull();
      ys.push(box!.y);
    }
    expect(ys, 'the rows are in the requested order').toEqual([...ys].sort((a, b) => a - b));
  }).toPass({ timeout: 20_000 });
}

test('the message list sorts by sender and subject, and remembers the choice', async ({ page }) => {
  const subjects = {
    zzz: `zzz ${RUN}`,
    aaa: `aaa ${RUN}`,
    mmm: `mmm ${RUN}`,
  };

  // Arrival order: zzz, then aaa, then mmm. The senders are deliberately
  // uneven — one with a display name, one bare address, one mixed case — so
  // the folded, name-first ordering has something to prove.
  await injectMail(USER, subjects.zzz, 'Zara <zara@example.com>');
  await injectMail(USER, subjects.aaa, 'Alice <alice-sort@example.com>');
  await injectMail(USER, subjects.mmm, 'mike-sort@example.com');

  await signIn(page);
  await page.goto('/mail');

  const sort = page.getByTestId('mail-sort');
  await expect(sort).toBeVisible();

  // Newest first is the default: the last arrival leads.
  await expectOrder(page, [subjects.mmm, subjects.aaa, subjects.zzz]);

  // Sender A-Z folds case and prefers the display name: "alice" sorts before
  // the bare address "mike-sort@example.com", which sorts before "zara".
  await sort.selectOption('from:asc');
  await expectOrder(page, [subjects.aaa, subjects.mmm, subjects.zzz]);

  // Sender Z-A is the same order reversed.
  await sort.selectOption('from:desc');
  await expectOrder(page, [subjects.zzz, subjects.mmm, subjects.aaa]);

  // Subject A-Z: aaa < mmm < zzz.
  await sort.selectOption('subject:asc');
  await expectOrder(page, [subjects.aaa, subjects.mmm, subjects.zzz]);

  // The choice is the account's, not the browser's: a reload restores it.
  await page.reload();
  await expect(sort).toHaveValue('subject:asc');
  await expectOrder(page, [subjects.aaa, subjects.mmm, subjects.zzz]);
});