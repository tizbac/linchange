import { Page, expect, test } from '@playwright/test';
import { writeFileSync } from 'node:fs';
import * as os from 'node:os';
import * as path from 'node:path';

const USER = process.env.E2E_USER ?? 'e2e-user@example.com';
const PASS = process.env.E2E_PASSWORD ?? 'correct horse battery staple';
const MEMBER = 'e2e-other@example.com';
const RUN = Date.now().toString(36);

async function signIn(page: Page, address: string): Promise<void> {
  await page.goto('/login');
  await page.getByLabel('Email').fill(address);
  await page.getByLabel('Password').fill(PASS);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL(/\/dashboard$/);
}

test('rectangle selection stays selected after the pointer is released', async ({ page }) => {
  const RUN = Date.now().toString(36);
  await signIn(page, USER);
  await page.goto('/files');
  await page.getByRole('heading', { name: 'Files' }).waitFor();
  await page.getByRole('button', { name: 'List', exact: true }).click();
  for (let i = 0; i < 4; i++) {
    const name = `drag-${RUN}-${i}.zip`;
    await page.locator('input[type="file"]').setInputFiles({ name, mimeType: 'application/zip', buffer: Buffer.from(name) });
    await expect(page.locator('tbody tr').filter({ hasText: name })).toBeVisible({ timeout: 15_000 });
  }

  const rows = page.locator('tbody tr[data-select-kind="file"]');
  const first = await rows.nth(0).boundingBox();
  const last = await rows.nth(3).boundingBox();
  await page.mouse.move(first.x + 30, first.y + 10);
  await page.mouse.down();
  await page.mouse.move(last.x + 300, last.y + 10, { steps: 8 });
  await page.mouse.up();
  await expect(rows.locator('input:checked')).toHaveCount(4, { timeout: 5_000 });

  await page.getByRole('button', { name: 'Grid', exact: true }).click();
  const cards = page.locator('div[data-select-kind="file"]');
  const cardFirst = await cards.nth(0).boundingBox();
  const cardLast = await cards.nth(3).boundingBox();
  await page.mouse.move(cardFirst.x + cardFirst.width / 2, cardFirst.y + cardFirst.height / 2);
  await page.mouse.down();
  await page.mouse.move(cardLast.x + cardLast.width / 2, cardLast.y + cardLast.height / 2, { steps: 8 });
  await page.mouse.up();
  await expect(cards.locator('input:checked')).toHaveCount(4, { timeout: 5_000 });
});

test('a profile preference makes single click select and double click open', async ({ page }) => {
  const RUN = Date.now().toString(36);
  const firstName = `click-select-${RUN}.zip`;
  const secondName = `click-select-two-${RUN}.zip`;
  const thirdName = `click-select-three-${RUN}.zip`;

  await signIn(page, USER);
  await page.goto('/profile');
  await page.getByRole('heading', { name: 'Your account' }).waitFor();
  await page.locator('input[name="driveClickSelect"]').check();
  await expect(page.getByText('Files preference saved.')).toBeVisible();

  await page.goto('/files');
  await page.getByRole('heading', { name: 'Files' }).waitFor();
  await page.getByRole('button', { name: 'List', exact: true }).click();
  for (const name of [firstName, secondName, thirdName]) {
    await page.locator('input[type="file"]').setInputFiles({ name, mimeType: 'application/zip', buffer: Buffer.from(name) });
    await expect(page.locator('tbody tr').filter({ hasText: name })).toBeVisible({ timeout: 15_000 });
  }

  const firstRow = page.locator('tbody tr').filter({ hasText: firstName });
  const secondRow = page.locator('tbody tr').filter({ hasText: secondName });
  const thirdRow = page.locator('tbody tr').filter({ hasText: thirdName });

  await firstRow.locator('td').nth(1).click();
  await expect(firstRow.locator('input')).toBeChecked();
  await expect(page.getByRole('heading', { name: firstName })).toHaveCount(0);

  await page.keyboard.down('Control');
  await secondRow.locator('td').nth(1).click();
  await page.keyboard.up('Control');
  await expect(secondRow.locator('input')).toBeChecked();

  await page.keyboard.down('Shift');
  await thirdRow.locator('td').nth(1).click();
  await page.keyboard.up('Shift');
  await expect(firstRow.locator('input')).toBeChecked();
  await expect(secondRow.locator('input')).toBeChecked();
  await expect(thirdRow.locator('input')).toBeChecked();

  await firstRow.dblclick();
  await expect(page.getByRole('heading', { name: firstName })).toBeVisible({ timeout: 15_000 });

  // Leave the account in its default click-to-open mode for the next test.
  await page.goto('/profile');
  await page.locator('input[name="driveClickSelect"]').uncheck();
  await expect(page.getByText('Files preference saved.')).toBeVisible();
});

test('the drive panel lists favourites and folders shared with the user', async ({ page, browser }) => {
  const folderName = `Drive ${RUN}`;
  const fileTerm = `note${RUN}`;
  const fileName = `${fileTerm}.txt`;
  const content = `hello ${RUN}`;

  await signIn(page, USER);
  await page.goto('/files');
  await expect(page.getByRole('heading', { name: 'Files' })).toBeVisible();
  // The drive starts in grid view; these steps exercise the list, so switch.
  await page.getByRole('button', { name: 'List', exact: true }).click();
  await expect(page.getByText('Storage shared with mail')).toBeVisible();

  // The panel starts empty for a fresh account.
  const panel = page.locator('aside');
  await expect(panel.getByRole('heading', { name: 'Favorites' })).toBeVisible();
  await expect(panel.getByRole('heading', { name: 'Shared with me' })).toBeVisible();
  await expect(panel.getByText('Star a folder or file to keep it here.')).toBeVisible();
  const menu = page.locator('div.fixed.z-50');

  // New folder, starred from its row.
  page.once('dialog', (dialog) => dialog.accept(folderName));
  await page.getByRole('button', { name: 'New' }).click();
  await page.locator('div.z-20').getByRole('button', { name: 'Folder', exact: true }).click();
  const folderRow = page.locator('tbody tr').filter({ hasText: folderName });
  await expect(folderRow).toBeVisible({ timeout: 15000 });
  await folderRow.getByRole('button', { name: 'Actions' }).click();
  await menu.getByRole('button', { name: 'Add to favorites', exact: true }).click();
  await expect(panel.getByRole('button', { name: folderName })).toBeVisible({ timeout: 15000 });
  await expect(panel.getByTitle('Remove from favorites')).toBeVisible();

  // The file lives inside the folder, so the later share covers it.
  await folderRow.click();
  await expect(page.getByText('Upper level')).toBeVisible();
  // The current folder is the trailing label; it must not repeat in the trail.
  await expect(page.locator('nav').getByText(folderName)).toHaveCount(1);
  // Navigation is a real URL, so reload and back/forward stay in this folder.
  expect(page.url()).toContain('folder=');
  await expect(panel.getByRole('button', { name: 'Home' })).toBeVisible();
  const uploadPath = path.join(os.tmpdir(), fileName);
  writeFileSync(uploadPath, content);
  await page.locator('input[type="file"]').setInputFiles(uploadPath);
  const fileRow = page.locator('tbody tr').filter({ hasText: fileName });
  await expect(fileRow).toBeVisible({ timeout: 15000 });
  await expect(fileRow.getByText('Text document')).toBeVisible();

  // Dropping a file on the table uploads it into the open folder.
  const droppedName = `dropped-${RUN}.txt`;
  await page.evaluate((name) => {
    const section = document.querySelector('section');
    if (!section) return;
    const transfer = new DataTransfer();
    transfer.items.add(new File([name], name, { type: 'text/plain' }));
    section.dispatchEvent(
      new DragEvent('drop', { dataTransfer: transfer, bubbles: true, cancelable: true }),
    );
  }, droppedName);
  await expect(page.locator('tbody tr').filter({ hasText: droppedName })).toBeVisible({ timeout: 15000 });
  await expect(page.getByText(/^Uploaded 1 file/)).toBeVisible();

  // A reload keeps the folder from the URL and shows the uploaded files.
  await page.reload();
  await page.getByRole('button', { name: 'List', exact: true }).click();
  await expect(page.locator('nav').getByText(folderName)).toHaveCount(1);
  await expect(page.locator('tbody tr').filter({ hasText: fileName })).toBeVisible({ timeout: 15000 });
  await expect(page.locator('tbody tr').filter({ hasText: droppedName })).toBeVisible();

  // Preview shows the text, then closes.
  await fileRow.locator('td').nth(1).click();
  await expect(page.getByRole('heading', { name: fileName })).toBeVisible();
  await expect(page.getByText(content)).toBeVisible();
  await page.getByRole('button', { name: 'Close' }).click();

  // Search is drive-wide and the panel stays in step; clear returns home.
  await page.locator('input[name="driveSearch"]').fill(fileTerm);
  await expect(page.getByText(`Search results for “${fileTerm}”`)).toBeVisible({ timeout: 15000 });
  await expect(page.locator('tbody tr').filter({ hasText: fileName })).toBeVisible();
  await page.getByRole('button', { name: 'Clear' }).click();
  await expect(page.getByText('Search results for')).toHaveCount(0);

  // Grid and list views both show the folder.
  await page.getByRole('button', { name: 'Grid', exact: true }).click();
  await expect(page.locator('div[data-select-kind="folder"]').filter({ hasText: folderName })).toBeVisible();
  await page.getByRole('button', { name: 'List', exact: true }).click();
  await expect(folderRow).toBeVisible();

  // Right-click a file: the menu offers craft editing and favourites. The
  // optional craft package is not installed in this stack, so the UI explains
  // that instead of opening a broken editor.
  await folderRow.click();
  await fileRow.click({ button: 'right' });
  await expect(menu.getByRole('button', { name: 'Download', exact: true })).toBeVisible();
  await expect(menu.getByRole('button', { name: 'Add to favorites', exact: true })).toBeVisible();
  await menu.getByRole('button', { name: 'Open in WordCraft', exact: true }).click();
  await expect(page.getByText(/is not installed/)).toBeVisible();
  await fileRow.click({ button: 'right' });
  await menu.getByRole('button', { name: 'Add to favorites', exact: true }).click();
  await expect(panel.getByRole('button', { name: fileName })).toBeVisible({ timeout: 15000 });

  // Back at the root the folder is still a row: ZIP downloads one archive and
  // the folder is shared read-only with another account.
  await page.locator('nav').getByRole('button', { name: 'My files' }).click();
  await expect(folderRow).toBeVisible();
  // The row's actions live in one dropdown button, not a row of tiny buttons.
  await folderRow.getByRole('button', { name: 'Actions' }).click();
  const downloadPromise = page.waitForEvent('download');
  await menu.getByRole('button', { name: 'Download as ZIP', exact: true }).click();
  const download = await downloadPromise;
  expect(download.suggestedFilename()).toBe(`${folderName}.zip`);

  await folderRow.click({ button: 'right' });
  await menu.getByRole('button', { name: 'Share', exact: true }).click();
  await expect(page.getByRole('heading', { name: `Share “${folderName}”` })).toBeVisible();
  // The share dialog is a tag input: type an address and commit it with Enter
  // (or a suggestion) to add the person chip, then share to everyone added.
  const draft = page.locator('input[name="shareDraft"]');
  await draft.fill(MEMBER);
  await draft.press('Enter');
  await page.getByRole('button', { name: 'Share with people' }).click();
  await expect(page.getByText(MEMBER)).toBeVisible({ timeout: 15000 });

  // The other side sees the tree under "Shared with me", opens it and reads
  // the file. The panel names the owner so two same-named trees can differ.
  const other = await browser.newPage();
  await signIn(other, MEMBER);
  await other.goto('/files');
  await other.getByRole('button', { name: 'List', exact: true }).click();
  const otherPanel = other.locator('aside');
  await expect(otherPanel.getByRole('heading', { name: 'Shared with me' })).toBeVisible();
  await expect(otherPanel.getByRole('button', { name: folderName })).toBeVisible({ timeout: 15000 });
  await expect(otherPanel.getByText(USER)).toBeVisible();
  await otherPanel.getByRole('button', { name: folderName }).click();
  await expect(other.locator('tbody tr').filter({ hasText: fileName }).first()).toBeVisible({ timeout: 15000 });
  await other.close();
});
