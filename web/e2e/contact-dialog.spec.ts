import { Page, expect, test } from '@playwright/test';

// The composer's recipient chips carry a context menu: an address that is not
// a contact yet is offered "add to contacts" (a dialog that asks which book to
// write to and carries every field a card can hold), an address that is one is
// offered "show contact" (the card, read only). These tests drive both arms
// with RUN-unique addresses, as the other suites do.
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

test.describe('composer contact dialog', () => {
  test('shows a known contact and adds an unknown one from the chip menu', async ({ page }) => {
    const knownName = `Known Person ${RUN}`;
    const knownEmail = `known-${RUN}@example.com`;
    const addedName = `Added Person ${RUN}`;
    const addedEmail = `added-${RUN}@example.com`;

    await signIn(page);

    // One address is already a card in the personal book.
    await page.goto('/contacts');
    await page.getByRole('button', { name: 'New contact' }).click();
    await page.locator('input[name="displayName"]').fill(knownName);
    await page.getByTestId('email-value-0').fill(knownEmail);
    await page.getByRole('button', { name: 'Save' }).click();
    await expect(page.getByText(knownName).first()).toBeVisible();

    // Both addresses become chips in To.
    await page.goto('/mail/compose');
    await page.locator('#mc-to').fill(knownEmail);
    await page.keyboard.press(',');
    await page.locator('#mc-to').fill(addedEmail);
    await page.keyboard.press(',');
    await expect(page.locator('span.truncate', { hasText: knownEmail }).first()).toBeVisible();
    await expect(page.locator('span.truncate', { hasText: addedEmail }).first()).toBeVisible();

    // The known address offers the card, read only, with the book it lives in.
    await page.locator('span.truncate', { hasText: knownEmail }).first().click({ button: 'right' });
    const showContact = page.getByTestId('chip-show-contact');
    await expect(showContact).toBeVisible({ timeout: 15000 });
    await showContact.click();
    const dialog = page.getByRole('dialog');
    await expect(dialog).toBeVisible();
    await expect(dialog.getByRole('heading', { name: knownName })).toBeVisible();
    await expect(dialog.getByText('My contacts').first()).toBeVisible();
    await dialog.getByRole('button', { name: 'Close' }).first().click();
    await expect(dialog).toHaveCount(0);

    // The unknown address offers to be saved: the dialog asks for a book, the
    // address arrives prefilled, and the card lands in the book that was chosen.
    await page.locator('span.truncate', { hasText: addedEmail }).first().click({ button: 'right' });
    await page.getByTestId('chip-add-contact').click();
    await expect(page.getByTestId('contact-dialog-backdrop')).toBeVisible();
    await expect(page.locator('select[name="book"] option').first()).toHaveText(/./);
    // The dialog's email inputs bind [name] to the NgModel directive, not to
    // the DOM attribute, so the type selector is what finds the prefilled one.
    await expect(page.getByRole('dialog').locator('input[type="email"]')).toHaveValue(addedEmail);
    await page.locator('input[name="displayName"]').fill(addedName);
    await page.getByRole('dialog').getByRole('button', { name: 'Save' }).click();
    await expect(page.getByTestId('contact-dialog-backdrop')).toHaveCount(0);

    // The card is in the personal book, like every other card the user made.
    await page.goto('/contacts');
    await expect(page.getByText(addedName).first()).toBeVisible({ timeout: 15000 });
  });
});