import { randomBytes } from 'node:crypto'
import { expect, test } from '@playwright/test'

// Browser projection only. The .test HTTPS origin is fulfilled from local
// build artifacts, with no browser network or test CA. Go checks real sessions.
test('read-only origin hides administrative navigation and setup', async ({ page }, info) => {
  const problems = []
  page.on('pageerror', error => problems.push(error.message))
  const base = 'https://view.example.test'
  const routes = []
  const csrf = randomBytes(24).toString('hex')
  await page.route('**/*', async route => {
    const req = route.request()
    const { origin, pathname } = new URL(req.url())
    if (origin !== base) return route.abort()
    if (pathname === '/' || /^\/(observer\.svg|assets\/[\w.-]+\.(?:js|css))$/.test(pathname)) {
      return route.fulfill({ path: 'dist' + (pathname === '/' ? '/index.html' : pathname) })
    }
    routes.push(req.method() + ' ' + pathname)
    if (pathname === '/api/web/v1/session') return route.fulfill({ json: { state: 'login', read_only: true, expires_in: 900, csrf } })
    if (pathname === '/api/web/v1/login' && req.headers()['x-csrf-token'] === csrf) {
      return route.fulfill({ json: { state: 'authenticated', read_only: true, username: 'viewer', expires_in: 1800, csrf } })
    }
    if (pathname === '/api/web/v1/snapshot') {
      const server_time = new Date().toISOString()
      return route.fulfill({ json: { server_time, collector: null, links: [], roster: { server_time, sources: [] } } })
    }
    return route.fulfill({ status: 404 })
  })
  await page.goto(base + '/#collectors')
  await expect(page.getByText('公网只读 · HTTPS')).toBeVisible()
  await expect(page.getByText('授权此浏览器')).toHaveCount(0)
  await page.screenshot({ path: info.outputPath('readonly-login.png'), animations: 'disabled' })
  await page.locator('#name').fill('viewer')
  await page.locator('#password').fill(randomBytes(24).toString('hex'))
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await expect(page.getByText('只读用户')).toBeVisible()
  await expect(page.getByRole('heading', { name: '网络概览', exact: true })).toBeVisible()
  await expect(page.locator('[href="#collectors"]')).toHaveCount(0)
  await expect(page.locator('[href="#topology"]')).toHaveCount(0)
  await expect(page.locator('[href="#events"]')).toHaveCount(0)
  await page.evaluate(() => { location.hash = '#events' })
  await expect(page.getByRole('heading', { name: '网络概览', exact: true })).toBeVisible()
  expect(routes.some(p => p.includes('/events'))).toBe(false)
  await page.evaluate(() => { location.hash = '#topology' })
  await expect(page.getByRole('heading', { name: '网络概览', exact: true })).toBeVisible()
  await page.evaluate(() => { location.hash = '#topology/node/node-02' })
  await expect(page.getByRole('heading', { name: '网络概览', exact: true })).toBeVisible()
  await expect(page.getByRole('region', { name: '全网节点信息' })).toHaveCount(0)
  expect(routes.filter(path => path.includes('/topology'))).toEqual([])
  await expect(page.getByText('管理采集器')).toHaveCount(0)
  await expect(page.getByText('请检查私网连接')).toHaveCount(0)
  await page.getByRole('button', { name: 'HTTPS 公网只读' }).click()
  await expect(page.getByText('公网只读访问说明')).toBeVisible()
  await expect(page.getByText(/方案 C 使用/)).toHaveCount(0)
  expect(routes.filter(path => path.startsWith('POST'))).toEqual(['POST /api/web/v1/login'])
  expect(problems).toEqual([])
})
