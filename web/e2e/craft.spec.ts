import { Page, expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';
import * as path from 'node:path';

const USER = process.env.E2E_USER ?? 'e2e-user@example.com';
const PASS = process.env.E2E_PASSWORD ?? 'correct horse battery staple';

const APPS = [
  'wordcraft',
  'gridcraft',
  'cadcraft',
  'deckcraft',
  'pdfcraft',
  'photocraft',
  'vectorcraft',
  'filmcraft',
  'lightcraft',
  'effectcraft',
  'designcraft',
  'figcraft',
  'texturecraft',
  'materialcraft',
  'soundcraft',
  'craft-anything',
  'solidcraft',
  'scadcraft',
  'mathcraft',
  'electcraft',
  'latexcraft',
  'fieldcraft',
  'camcraft',
  'layoutcraft',
  'marktext',
  'blender',
];

async function signIn(page: Page): Promise<void> {
  await page.goto('/login');
  await page.getByLabel('Email').fill(USER);
  await page.getByLabel('Password').fill(PASS);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForURL(/\/dashboard$/);
}

// The craft web builds are shipped by the optional linchange-craft package.
// This suite runs the same check when that package is present and skips with a
// clear reason when it is not, so the ordinary CI stack is not failed for a
// feature it deliberately does not install.
test('every bundled craft app starts and paints a canvas', async ({ page }) => {
  await signIn(page);
  const probe = await page.request.get('/craft/wordcraft/index.html');
  test.skip(probe.status() === 404, 'linchange-craft is not installed in this stack');

  for (const app of APPS) {
    await page.goto(`/craft/${app}/?host=parent&author=e2e&webgl=1`);
    if (app === 'marktext') {
      await expect(page.locator('.mu-editor').first()).toBeVisible({ timeout: 60_000 });
    } else {
      await expect(page.locator('canvas').first()).toBeVisible({ timeout: 60_000 });
      await expect(page.locator('[id$="_loading"]')).toHaveCount(0, { timeout: 60_000 });
    }
  }
});

// Craft editors show a loading indicator over the frame until the app reports
// ready (SolidCraft uses its own loader and is deliberately excluded).
test('a craft loading indicator shows until the editor is ready', async ({ page }) => {
  const probe = await page.request.get('/craft/marktext/index.html');
  test.skip(probe.status() === 404, 'linchange-craft is not installed in this stack');

  const name = `Loading ${Date.now().toString(36)}.md`;
  await signIn(page);
  await page.route('**/craft/marktext/index.html*', async (route) => {
    await new Promise((resolve) => setTimeout(resolve, 1200));
    await route.continue();
  });
  await page.goto('/files');
  await page.getByRole('heading', { name: 'Files' }).waitFor();
  await page.locator('label input[type="file"]').first().setInputFiles({
    name,
    mimeType: 'text/markdown',
    buffer: Buffer.from('# Loading\n'),
  });
  const row = page.locator('[data-select-kind="file"]').filter({ hasText: name }).first();
  await row.waitFor({ timeout: 20_000 });
  await row.click();
  const loading = page.getByTestId('craft-loading');
  await expect(loading).toBeVisible({ timeout: 5_000 });
  await expect(loading).toHaveCount(0, { timeout: 30_000 });
});

// Blender's pthreads WebAssembly build needs a cross-origin isolated page and
// the offline wrapper exposes the same Craft control API as the other editors.
test('Blender loads offline in a cross-origin isolated page with its host bridge', async ({ page }) => {
  const probe = await page.request.get('/craft/blender/index.html');
  test.skip(probe.status() === 404, 'linchange-blender is not installed in this stack');

  await page.goto('/craft/blender/');
  await expect(page.locator('#canvas')).toBeVisible();
  await expect.poll(() => page.evaluate(() => crossOriginIsolated), { timeout: 30_000 }).toBe(true);
  expect(await page.evaluate(() => typeof SharedArrayBuffer)).toBe('function');
  await expect.poll(
    () => page.evaluate(() => typeof (window as unknown as { blender?: { execute?: unknown } }).blender?.execute),
    { timeout: 30_000 },
  ).toBe('function');
  await expect.poll(() => page.evaluate(() => document.querySelector('#stage-card')?.getAttribute('data-phase')), {
    timeout: 60_000,
  }).toBe('ready');
  expect(await page.locator('.top-nav, .credit-badge').count()).toBe(0);
});

// The Blender bridge mounts the folder through WebDAV and routes saves through
// the Craft host bridge. This checks the bridge-to-drive save path even on a
// headless browser without a WebGPU adapter, where the Blender runtime itself
// stops at its GPU gate.
test('a Blender document opens from Files and routes saves back through the bridge', async ({ page }) => {
  const probe = await page.request.get('/craft/blender/index.html');
  test.skip(probe.status() === 404, 'linchange-blender is not installed in this stack');

  const name = `Scene ${Date.now().toString(36)}.blend`;
  await signIn(page);
  await page.goto('/files');
  await page.getByRole('heading', { name: 'Files' }).waitFor();
  await page.locator('label input[type="file"]').first().setInputFiles({
    name,
    mimeType: 'application/x-blender',
    buffer: Buffer.from('BLENDER-v300 fake scene'),
  });
  const row = page.locator('[data-select-kind="file"]').filter({ hasText: name }).first();
  await row.waitFor({ timeout: 20_000 });
  await row.click();
  await expect(page.locator('iframe').first()).toBeVisible({ timeout: 30_000 });
  const frame = page.frames().find((f) => f.url().includes('/craft/blender'));
  expect(frame, 'the Blender frame opened').toBeTruthy();
  await expect.poll(
    () => frame!.evaluate(() => (window as unknown as { __linchangeBlender?: { hostMode?: boolean } }).__linchangeBlender?.hostMode),
    { timeout: 30_000 },
  ).toBe(true);

  const content = 'BLENDER-v300 saved by bridge';
  const saved = page.waitForResponse(
    (r) => r.request().method() === 'PUT' && r.url().includes('/api/v1/files/files/') && r.url().endsWith('/content'),
    { timeout: 20_000 },
  );
  await frame!.evaluate(async (text) => {
    const api = (window as unknown as {
      __linchangeBlender: { provider: { writeFile: (path: string, data: Uint8Array) => Promise<void> } };
    }).__linchangeBlender;
    await api.provider.writeFile('scene.blend', new TextEncoder().encode(text));
  }, content);
  const response = await saved;
  expect(response.status()).toBe(200);
  const body = (await response.json()) as { size: number };
  expect(body.size).toBe(content.length);
  await expect(page.getByText(/saved to the drive/i).first()).toBeVisible({ timeout: 20_000 });
});

// Markdown files open in MarkText (Muya) and save back through the Craft host
// bridge, without needing WebGL or WebGPU.
test('a Markdown document opens in MarkText and saves back', async ({ page }) => {
  const probe = await page.request.get('/craft/marktext/index.html');
  test.skip(probe.status() === 404, 'linchange-craft is not installed in this stack');

  const name = `Notes ${Date.now().toString(36)}.md`;
  await signIn(page);
  await page.goto('/files');
  await page.getByRole('heading', { name: 'Files' }).waitFor();
  await page.locator('label input[type="file"]').first().setInputFiles({
    name,
    mimeType: 'text/markdown',
    buffer: Buffer.from('# Heading\n\nOriginal **markdown**.\n'),
  });
  const row = page.locator('[data-select-kind="file"]').filter({ hasText: name }).first();
  await row.waitFor({ timeout: 20_000 });
  await row.click();
  await expect(page.locator('iframe').first()).toBeVisible({ timeout: 30_000 });
  const frame = page.frames().find((f) => f.url().includes('/craft/marktext'));
  expect(frame, 'the MarkText frame opened').toBeTruthy();
  await expect.poll(() => frame!.evaluate(() => document.title), { timeout: 30_000 }).toContain(name);
  await expect(frame!.locator('.mu-editor').first()).toBeVisible();
  await expect.poll(() => frame!.evaluate(() => typeof (window as unknown as { marktext?: { execute?: unknown } }).marktext?.execute), { timeout: 30_000 }).toBe('function');
  await frame!.locator('.mu-editor').first().click();
  await page.keyboard.type(' Edited');
  await frame!.evaluate(() => (window as unknown as { marktext: { execute: (command: string, params: object) => Promise<unknown> } }).marktext.execute('file.save', {}));
  await expect(page.getByText(/saved to the drive/i).first()).toBeVisible({ timeout: 20_000 });
});

// A WordCraft document created in the Files page is stored and can be saved
// back through the craft host bridge. The test only runs with the craft
// package, because without it the Files page correctly refuses to open the
// editor.
test('a new WordCraft document opens from the drive and saves back', async ({ page }) => {
  const probe = await page.request.get('/craft/wordcraft/index.html');
  test.skip(probe.status() === 404, 'linchange-craft is not installed in this stack');

  const name = `Craft ${Date.now().toString(36)}.docx`;
  await signIn(page);
  await page.goto('/files');
  await page.getByRole('heading', { name: 'Files' }).waitFor();
  page.once('dialog', (dialog) => dialog.accept(name));
  await page.getByRole('button', { name: 'New' }).click();
  await page.locator('div.z-20').getByRole('button', { name: 'WordCraft document', exact: true }).click();
  await expect(page.locator('[data-select-kind="file"]').filter({ hasText: name })).toBeVisible({ timeout: 20_000 });

  await page.locator('[data-select-kind="file"]').filter({ hasText: name }).first().click();
  await expect(page.locator('iframe').first()).toBeVisible({ timeout: 30_000 });
  const frame = page.frames().find((f) => f.url().includes('/craft/wordcraft'));
  expect(frame).toBeTruthy();
  await page.waitForTimeout(5_000);

  // The host bridge receives a save when the app saves its active document.
  await frame!.locator('body').click();
  await frame!.locator('body').press('Control+s');
  await page.waitForTimeout(2_000);
  await expect(page.getByText(/saved to the drive|saved/i).first()).toBeVisible({ timeout: 20_000 });
});

test('Apps lists every craft editor and opens it from there', async ({ page }) => {
  await signIn(page);
  await page.goto('/apps');
  for (const app of APPS) {
    await expect(page.getByTestId(`craft-app-${app}`)).toBeVisible();
  }
  const probe = await page.request.get('/craft/wordcraft/index.html');
  await page.getByTestId('craft-app-wordcraft').click();
  if (probe.status() === 404) {
    await expect(page.getByTestId('craft-standalone-error')).toContainText('not installed');
  } else {
    await expect(page.locator('iframe').first()).toBeVisible({ timeout: 30_000 });
  }
});

// CADCraft's browser build reads DWG through the pure-Rust acadrust bridge
// running in-process (the native child worker is unavailable in wasm).
// e2e/fixtures/sample-bracket.dwg comes from storytold/cadcraft-corpus (MIT OR
// Apache-2.0) and is opened from Files through the Craft host bridge.
test('a DWG drawing opens in CADCraft in the browser', async ({ page }) => {
  const probe = await page.request.get('/craft/cadcraft/index.html');
  test.skip(probe.status() === 404, 'linchange-craft is not installed in this stack');

  const name = `Bracket ${Date.now().toString(36)}.dwg`;
  await signIn(page);
  await page.goto('/files');
  await page.getByRole('heading', { name: 'Files' }).waitFor();
  const fixture = path.join(__dirname, 'fixtures', 'sample-bracket.dwg');
  const upload = page.locator('label input[type="file"]').first();
  await upload.setInputFiles({ name, mimeType: 'image/vnd.dwg', buffer: readFileSync(fixture) });
  const row = page.locator('[data-select-kind="file"]').filter({ hasText: name }).first();
  await row.waitFor({ timeout: 20_000 });
  await row.click();
  await expect(page.locator('iframe').first()).toBeVisible({ timeout: 30_000 });
  const frame = page.frames().find((f) => f.url().includes('/craft/cadcraft'));
  expect(frame, 'the CADCraft frame opened').toBeTruthy();
  await expect.poll(() => frame!.evaluate(() => document.title), { timeout: 60_000 }).toContain(name);
  await expect(page.getByText(/cannot be opened|failed to open/i)).toHaveCount(0);
});

// CamCraft's browser build opens and saves .camproj projects through the
// Craft host bridge. The fixture is CamCraft's own MIT OR Apache-2.0 example.
test('a CamCraft project opens from Files and saves back through the host bridge', async ({ page }) => {
  const probe = await page.request.get('/craft/camcraft/index.html');
  test.skip(probe.status() === 404, 'linchange-craft is not installed in this stack');

  const name = `Part ${Date.now().toString(36)}.camproj`;
  const buffer = readFileSync(path.join(__dirname, 'fixtures', 'camcraft-first-part.camproj'));
  await signIn(page);
  await page.goto('/files');
  await page.getByRole('heading', { name: 'Files' }).waitFor();
  await page.locator('label input[type="file"]').first().setInputFiles({ name, mimeType: 'application/json', buffer });
  const row = page.locator('[data-select-kind="file"]').filter({ hasText: name }).first();
  await row.waitFor({ timeout: 20_000 });
  await row.click();
  await expect(page.locator('iframe').first()).toBeVisible({ timeout: 30_000 });
  const frame = page.frames().find((f) => f.url().includes('/craft/camcraft'));
  expect(frame, 'the CamCraft frame opened').toBeTruthy();
  await expect.poll(() => frame!.evaluate(() => document.title), { timeout: 60_000 }).toContain(name);
  await expect.poll(() => frame!.evaluate(() => typeof (window as unknown as { camcraft?: { execute?: unknown } }).camcraft?.execute), { timeout: 30_000 }).toBe('function');
  await frame!.evaluate(() => (window as unknown as { camcraft: { execute: (command: string, params: object) => Promise<unknown> } }).camcraft.execute('file.save', {}));
  await expect(page.getByText(/saved to the drive/i).first()).toBeVisible({ timeout: 20_000 });
});

// LayoutCraft's browser build opens and saves .vsdx drawings through the
// Craft host bridge. The fixture is LayoutCraft's own MIT OR Apache-2.0
// public example (fixtures/public/sources of the LayoutCraft repository).
test('a LayoutCraft drawing opens from Files and saves back through the host bridge', async ({ page }) => {
  const probe = await page.request.get('/craft/layoutcraft/index.html');
  test.skip(probe.status() === 404, 'linchange-craft is not installed in this stack');

  const name = `Drawing ${Date.now().toString(36)}.vsdx`;
  const buffer = readFileSync(path.join(__dirname, 'fixtures', 'layoutcraft-public-connectors.vsdx'));
  await signIn(page);
  await page.goto('/files');
  await page.getByRole('heading', { name: 'Files' }).waitFor();
  await page.locator('label input[type="file"]').first().setInputFiles({ name, mimeType: 'application/vnd.ms-visio.drawing', buffer });
  const row = page.locator('[data-select-kind="file"]').filter({ hasText: name }).first();
  await row.waitFor({ timeout: 20_000 });
  await row.click();
  const frame = page.frames().find((f) => f.url().includes('/craft/layoutcraft'));
  expect(frame, 'the LayoutCraft frame opened').toBeTruthy();
  await frame!.locator('canvas').waitFor({ timeout: 60_000 });
  // the wasm document loads and draws; then File > Save (Ctrl+S) sends the
  // package back over the bridge instead of downloading it
  await page.waitForTimeout(5000);
  await frame!.locator('canvas').click({ position: { x: 200, y: 200 } });
  await page.keyboard.press('Control+s');
  await expect(page.getByText(/saved to the drive/i).first()).toBeVisible({ timeout: 30_000 });
});

// FieldCraft's browser build loads a .fc/.fieldcraft model's sibling design
// and mesh files through linchange's scoped read-only WebDAV capability before
// opening the model, then saves through the Craft host bridge. The fixture is
// FieldCraft's own MIT OR Apache-2.0 io-format test drawing.
test('a FieldCraft model opens with WebDAV companions and saves back', async ({ page }) => {
  const probe = await page.request.get('/craft/fieldcraft/index.html');
  test.skip(probe.status() === 404, 'linchange-craft is not installed in this stack');

  const name = `Model ${Date.now().toString(36)}.fieldcraft`;
  const dir = path.join(__dirname, 'fixtures', 'fieldcraft');
  await signIn(page);
  await page.goto('/files');
  await page.getByRole('heading', { name: 'Files' }).waitFor();
  const input = page.locator('label input[type="file"]').first();
  const uploads: Array<[string, Buffer]> = [
    [name, readFileSync(path.join(dir, 'design-mesh-results.fieldcraft'))],
    ['hollow-box.solidcraft', readFileSync(path.join(dir, 'hollow-box.solidcraft'))],
    ['probe.3mf', readFileSync(path.join(dir, 'probe.3mf'))],
  ];
  for (const [fileName, data] of uploads) {
    const existing = page.locator('[data-select-kind="file"]').filter({ hasText: fileName }).first();
    if (fileName !== name && (await existing.count())) continue;
    await input.setInputFiles({ name: fileName, mimeType: 'application/octet-stream', buffer: data });
    await page.locator('[data-select-kind="file"]').filter({ hasText: fileName }).first().waitFor({ timeout: 20_000 });
  }
  const webdav = page.waitForResponse((r) => r.url().includes('/webdav/hollow-box.solidcraft') && r.status() === 200, { timeout: 60_000 });
  await page.locator('[data-select-kind="file"]').filter({ hasText: name }).first().click();
  await expect(page.locator('iframe').first()).toBeVisible({ timeout: 30_000 });
  await webdav;
  const frame = page.frames().find((f) => f.url().includes('/craft/fieldcraft'));
  expect(frame, 'the FieldCraft frame opened').toBeTruthy();
  await expect.poll(() => frame!.evaluate(() => typeof (window as unknown as { fieldcraft?: { execute?: unknown } }).fieldcraft?.execute), { timeout: 30_000 }).toBe('function');
  await page.waitForTimeout(5000);
  await frame!.evaluate(() => (window as unknown as { fieldcraft: { execute: (command: string, params: object) => Promise<unknown> } }).fieldcraft.execute('file.save', {}));
  await expect(page.getByText(/saved to the drive/i).first()).toBeVisible({ timeout: 20_000 });
});
