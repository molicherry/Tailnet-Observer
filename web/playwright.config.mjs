import { defineConfig } from '@playwright/test'

export default defineConfig({
  testDir: './tests/browser',
  timeout: 60000,
  expect: { timeout: 10000 },
  use: {
    browserName: 'chromium',
    channel: process.env.OBSERVER_TEST_BROWSER || undefined,
    launchOptions: { args: ['--host-resolver-rules=MAP observer.test 127.0.0.1', '--no-proxy-server'] },
    viewport: { width: 1440, height: 1000 },
    locale: 'zh-CN',
    timezoneId: 'Asia/Shanghai',
    trace: 'off',
    video: 'off',
    screenshot: 'off',
  },
})
