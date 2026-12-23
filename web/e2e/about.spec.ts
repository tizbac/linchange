import { Page, expect, test } from '@playwright/test';

const USER = process.env.E2E_USER ?? 'e2e-user@example.com';
const PASS = process.env.E2E_PASSWORD ?? 'correct horse battery staple';

async function signIn(page: Page): Promise<void> {
  await page.goto('/login');
  await page.getByLabel('Email').fill(USER);
  await page.getByLabel('Password').fill(PASS);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL(/\/dashboard$/);
}

test('About page is reachable from the profile menu with contributors and licence notices', async ({ page }) => {
  await signIn(page);
  await page.getByTestId('account-menu').click();
  await page.getByTestId('nav-about').click();
  await page.waitForURL(/\/about$/);

  await expect(page.getByTestId('about-page')).toBeVisible();
  await expect(page.getByRole('heading', { name: 'About linchange' })).toBeVisible();
  await expect(page.getByText('Tiziano Bacocco', { exact: true })).toBeVisible();
  await expect(page.getByText('E.T.I. Srl', { exact: true })).toBeVisible();
  await expect(page.getByText('AGPL-3.0-or-later').first()).toBeVisible();
  await expect(page.getByText(/Section 13 of the AGPL/)).toBeVisible();

  // The optional craft editors are listed even when the package is not installed.
  await expect(page.locator('[data-component="WordCraft"]').first()).toBeVisible();
  await expect(page.locator('[data-component="SCADCraft"]').first()).toContainText('small wrapper by Tiziano Bacocco around OpenRSCAD');
  await expect(page.locator('[data-component="MathCraft"]').first()).toBeVisible();
  await expect(page.locator('[data-component="ElectCraft"]').first()).toBeVisible();
  await expect(page.locator('[data-component="LaTeXCraft"]').first()).toBeVisible();
  await expect(page.locator('[data-component="FieldCraft"]').first()).toBeVisible();
  await expect(page.locator('[data-component="CamCraft"]').first()).toBeVisible();
  await expect(page.locator('[data-component="acadrust (inside CADCraft)"]').first()).toContainText('MPL-2.0');

  // Third-party runtime libraries and the full licence texts are present.
  await expect(page.locator('[data-component="@angular/core"]').first()).toBeVisible();
  await expect(page.locator('[data-component="tinymce"]').first()).toBeVisible();
  await expect(page.locator('[data-component="github.com/pion/webrtc/v4"]').first()).toBeVisible();
  await expect(page.locator('#licence-AGPL-3-0-or-later')).toContainText('GNU AFFERO GENERAL PUBLIC LICENSE');
  await expect(page.locator('#licence-MIT')).toContainText('Permission is hereby granted');
  await expect(page.locator('#licence-MPL-2-0')).toContainText('Mozilla Public License Version 2.0');
});
