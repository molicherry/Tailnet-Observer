import { defineConfig } from '@playwright/test'

export default defineConfig({
  testDir: './tests/browser',
  workers: 1,
  timeout: 30000,
  use: {
    browserName: 'chromium',
    channel: process.env.OBSERVER_TEST_BROWSER || undefined,
    viewport: { width: 1080, height: 770 },
    locale: 'zh-CN',
    timezoneId: 'Asia/Shanghai',
    trace: 'off', video: 'off', screenshot: 'off',
  },
})
