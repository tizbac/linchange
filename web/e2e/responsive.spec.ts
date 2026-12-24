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

// The responsive shell: the header spans the whole viewport, never scrolls
// sideways, keeps Apps visible for every signed-in user, and folds the five
// middle sections into the menu icon below xl.
test('the top bar spans the screen, keeps Apps visible and collapses the middle navigation', async ({ page }) => {
  await signIn(page);
  const widths = [
    { width: 390, collapsed: true },
    { width: 768, collapsed: true },
    { width: 1024, collapsed: true },
    { width: 1440, collapsed: false },
  ];
  for (const { width, collapsed } of widths) {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/dashboard');
    await expect(page.getByTestId('primary-nav')).toBeVisible();
    const metrics = await page.evaluate(() => {
      const header = document.querySelector('header')!;
      const rect = header.getBoundingClientRect();
      const nav = document.querySelector('[data-testid="primary-nav"]') as HTMLElement;
      const apps = document.querySelector('[data-testid="nav-apps"]') as HTMLElement;
      const menu = document.querySelector('[data-testid="nav-more-menu"]') as HTMLElement;
      const collapsible = document.querySelector('[data-testid="nav-collapsible"]') as HTMLElement;
      return {
        headerLeft: Math.round(rect.left),
        headerRight: Math.round(rect.right),
        viewport: window.innerWidth,
        pageOverflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
        navOverflow: nav.scrollWidth - nav.clientWidth,
        appsVisible: apps.getBoundingClientRect().width > 0,
        menuVisible: menu.getBoundingClientRect().width > 0,
        collapsibleVisible: collapsible.getBoundingClientRect().width > 0,
      };
    });
    expect(metrics.headerLeft, `header left at ${width}px`).toBe(0);
    expect(metrics.headerRight, `header right at ${width}px`).toBe(metrics.viewport);
    expect(metrics.pageOverflow, `page overflow at ${width}px`).toBeLessThanOrEqual(1);
    expect(metrics.navOverflow, `nav overflow at ${width}px`).toBeLessThanOrEqual(1);
    expect(metrics.appsVisible, `Apps link visible at ${width}px`).toBe(true);
    if (collapsed) {
      expect(metrics.menuVisible, `menu icon visible at ${width}px`).toBe(true);
      expect(metrics.collapsibleVisible, `inline links hidden at ${width}px`).toBe(false);
      await page.getByTestId('nav-more-menu').click();
      const dropdown = page.getByTestId('nav-more-dropdown');
      await expect(dropdown).toBeVisible();
      for (const key of ['mail', 'files', 'calendar', 'contacts', 'meetings']) {
        await expect(page.getByTestId(`nav-more-${key}`)).toBeVisible();
      }
      const box = await dropdown.boundingBox();
      expect(box!.x).toBeGreaterThanOrEqual(0);
      expect(box!.x + box!.width).toBeLessThanOrEqual(width + 1);
      if (width === 390) {
        await page.getByTestId('nav-more-files').click();
        await expect(page).toHaveURL(/\/files$/);
        await expect(page.getByTestId('nav-more-dropdown')).toHaveCount(0);
      } else {
        await page.getByTestId('nav-more-menu').click();
        await expect(page.getByTestId('nav-more-dropdown')).toHaveCount(0);
      }
    } else {
      expect(metrics.menuVisible, `menu icon hidden at ${width}px`).toBe(false);
      expect(metrics.collapsibleVisible, `inline links visible at ${width}px`).toBe(true);
      for (const key of ['mail', 'files', 'calendar', 'contacts', 'meetings']) {
        await expect(page.getByTestId(`nav-${key}`)).toBeVisible();
      }
    }
  }
});

test('the notifications panel and mobile language controls stay inside the phone viewport', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await signIn(page);
  await page.getByTestId('notifications-bell').click();
  const panel = page.getByTestId('notifications-panel');
  await expect(panel).toBeVisible();
  const box = await panel.boundingBox();
  expect(box!.x).toBeGreaterThanOrEqual(0);
  expect(box!.x + box!.width).toBeLessThanOrEqual(391);
  await page.getByTestId('notifications-bell').click();

  await page.getByTestId('account-menu').click();
  await expect(page.locator('select[aria-label="Language"]').last()).toBeVisible();
  await expect(page.locator('select[aria-label="Language"]').last().locator('option')).toHaveCount(4);
  await page.keyboard.press('Escape');
});

// Every main page (the craft editors are excluded: they are separate apps
// rendered on their own canvas) fits a phone and a tablet without the page
// itself scrolling sideways.
test('main pages fit phone and tablet viewports without horizontal page scroll', async ({ page }) => {
  await signIn(page);
  const routes = [
    '/dashboard',
    '/mail',
    '/mail/compose',
    '/files',
    '/calendar',
    '/contacts',
    '/meetings',
    '/apps',
    '/apps/forms',
    '/apps/forms/new',
    '/apps/polls',
    '/apps/polls/new',
    '/apps/gantt',
    '/notifications',
    '/profile',
    '/about',
  ];
  for (const width of [390, 768]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 1024 });
    for (const route of routes) {
      await page.goto(route);
      // Lazy route chunks can take a moment on a cold stack; measure only once
      // the app shell has rendered, otherwise there is no header to measure.
      await expect(page.getByTestId('primary-nav')).toBeVisible({ timeout: 20_000 });
      await page.waitForTimeout(600);
      const overflow = await page.evaluate(() => {
        const doc = document.documentElement;
        const header = document.querySelector('header')?.getBoundingClientRect();
        const nav = document.querySelector('[data-testid="primary-nav"]') as HTMLElement | null;
        return {
          page: doc.scrollWidth - doc.clientWidth,
          nav: nav ? nav.scrollWidth - nav.clientWidth : 0,
          headerRight: header ? Math.round(header.right) : 0,
          viewport: window.innerWidth,
        };
      });
      expect(overflow.page, `${route} page overflow at ${width}px`).toBeLessThanOrEqual(1);
      expect(overflow.nav, `${route} nav overflow at ${width}px`).toBeLessThanOrEqual(1);
      expect(overflow.headerRight, `${route} header right at ${width}px`).toBe(overflow.viewport);
      await expect(page.getByTestId('nav-apps')).toBeVisible();
    }
  }
});
