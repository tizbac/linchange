import { defineConfig } from '@playwright/test';
import * as path from 'path';

// The two-instance cluster stack: one shared database, two servers on
// alternate ports, linked by the cluster section. Instance A is the base URL
// Playwright drives; tests that need B open their own context against it.
const portA = Number(process.env.E2E_CLUSTER_PORT_A ?? 18090);
const base = `http://127.0.0.1:${portA}`;

export default defineConfig({
  testDir: '.',
  testMatch: /cluster.*\.spec\.ts/,
  timeout: 120_000,
  expect: { timeout: 15_000 },
  fullyParallel: false,
  workers: 1,
  retries: 0,
  reporter: [['list']],
  outputDir: path.join(__dirname, 'test-results'),
  use: {
    baseURL: base,
    trace: 'retain-on-failure',
    // The meeting call needs a camera and microphone. Chromium's fake devices
    // give every test a deterministic stream without touching real hardware,
    // so the WebRTC signalling can be exercised in CI.
    launchOptions: {
      args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream'],
    },
  },
  webServer: {
    command: `bash "${path.join(__dirname, 'stack-cluster.sh')}"`,
    url: `${base}/healthz`,
    timeout: 240_000,
    reuseExistingServer: false,
  },
});
