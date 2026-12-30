import { test, expect } from '@playwright/test'
import { readFile } from 'node:fs/promises'
import { resolve } from 'node:path'
import { underlayFixture } from '../underlay-fixture.mjs'

// Only the compiled local files are served. No access to the user's account,
// daemon, login pages, browser profile or general network.
const sample = {
  at: '2026-12-01T00:00:00Z',
  platform: { windows_build: 26100, native_arch: 'amd64', binary_arch: 'amd64', windows_10_11_x64_target: true,
    wintun_0_14_1_sha256: 'missing', wintun_signature: 'not_checked' },
  service: { state: 'running', location: 'separate' },
  network: { state: 'Running', peers: 7, active: 3, expired: 1 },
  private_marker: 'must-never-appear',
}
test.beforeEach(async ({ page }) => {
  await page.route('**/*', async route => {
    const url = new URL(route.request().url())
    if (url.origin !== 'http://desktop.invalid') return route.abort()
    const rel = url.pathname === '/' ? 'index.html' : url.pathname.slice(1)
    if (rel !== 'index.html' && !/^assets\/[a-zA-Z0-9_-]+\.(css|js|svg)$/.test(rel)) return route.abort()
    return route.fulfill({ path: resolve('dist', rel) })
  })
})

async function openPage(page, name) {
  const nav = page.getByRole('navigation', { name: '本机功能' })
  const item = nav.getByRole('button', { name, exact: true })
  await item.click()
  await expect(item).toHaveAttribute('aria-current', 'page')
  await expect(nav.locator('[aria-current="page"]')).toHaveCount(1)
  await expect(page.getByRole('heading', { level: 1, name, exact: true })).toBeVisible()
  await expect(page.locator('[data-page]')).toHaveCount(1)
}

test('legacy Full keeps monitoring visible without offering an incompatible service', async ({ page }) => {
  await page.addInitScript(data => {
    window.go = { main: { Desktop: { Inspect: async () => structuredClone(data) } } }
  }, { ...sample, background: { revision: 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', state: 'absent', automatic: false,
    requires: 'core', actions: ['background-enable'] } })
  await page.goto('http://desktop.invalid')
  await openPage(page, '监控同步')
  const panel = page.getByRole('region', { name: '监控同步' })
  await expect(panel).toContainText('需更新核心')
  await expect(panel).toContainText('可先在客户端中同步')
  await expect(panel.getByRole('button')).toHaveCount(0)
})

test('background service check does not offer approval for an unsubmitted request', async ({ page }) => {
  await page.addInitScript(data => {
    window.go = { main: { Desktop: { Inspect: async () => structuredClone(data) } } }
  }, { ...sample, background: { revision: 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', state: 'checking-core', automatic: true,
    retrySeconds: 120, actions: ['background-compare', 'background-pause', 'background-remove'] } })
  await page.goto('http://desktop.invalid')
  await openPage(page, '监控同步')
  const panel = page.getByRole('region', { name: '监控同步' })
  await expect(panel).toContainText('核验本机核心')
  await expect(panel).toContainText('当前无需审批')
  await expect(panel).toContainText('120 秒')
  await expect(panel.getByRole('button', { name: '查看申请编号' })).toHaveCount(0)
  await expect(panel.getByRole('switch', { name: '同步监控数据' })).toBeVisible()
  await expect(panel).not.toContainText('等待管理员批准')
  await expect(panel).not.toContainText('服务器已收到数据')
})

test('background enrollment and receipt use separate checks and a one-use revision', async ({ page }) => {
  const revision = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ'
  const at = sample.at
  await page.addInitScript(data => {
    window.actions = []
    window.go = { main: { Desktop: {
      // Each Wails call returns a fresh JSON snapshot. Do not mutate the
      // existing shallowRef in place from the fake native process.
      Inspect: async () => structuredClone(data),
      Control: async (action, rev) => {
        window.actions.push([action, rev])
        data.background = { state: 'reporting', revision: rev, lastAck: Date.parse(data.at) / 1000 - 15, automatic: true, actions: ['background-pause', 'background-remove'] }
        return 'background-opened'
      },
    } } }
  }, { ...sample, at, background: { revision, state: 'pending', automatic: true, actions: ['background-compare', 'background-enable', 'not-valid'] } })
  await page.goto('http://desktop.invalid')
  await openPage(page, '监控同步')
  const panel = page.getByRole('region', { name: '监控同步' })
  await expect(panel).toContainText('等待管理员批准')
  await expect(panel.getByRole('button')).toHaveCount(1)
  await panel.getByRole('button', { name: '查看申请编号' }).click()
  expect(await page.evaluate(() => window.actions)).toEqual([['background-compare', revision]])
  await expect(panel).toContainText('服务器已收到数据')
  await expect(panel.getByRole('switch', { name: '同步监控数据' })).toBeVisible()
  await page.setViewportSize({ width: 580, height: 730 })
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
  expect(await page.evaluate(() => window.actions)).toEqual([['background-compare', revision]])
})

test('signed updates keep automatic checks, downloads and setup launch separate', async ({ page }) => {
  const revision = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ'
  await page.addInitScript(data => {
    window.actions = []
    window.go = { main: { Desktop: {
      Inspect: async () => structuredClone(data),
      Control: async (verb, rev) => {
        window.actions.push([verb, rev])
        if (verb === 'update-on') data.updates.automatic = true
        if (verb === 'update-check') Object.assign(data.updates, { phase: 'available', bytes: 2097152, latest: '25j' })
        if (verb === 'update-download') data.updates.phase = 'ready'
        if (verb === 'update-open') data.updates.phase = 'opened'
        return 'update-requested'
      },
    } } }
  }, { ...sample, updates: { revision, phase: 'idle', automatic: false, channel: 'preview', address: 'must-not-be-visible' } })
  await page.goto('http://desktop.invalid')
  await openPage(page, '诊断与版本')
  const panel = page.getByRole('region', { name: /客户端更新/ })
  const toggle = panel.getByRole('switch', { name: '每天检查更新' })
  await expect(toggle).toHaveAttribute('aria-checked', 'false')
  await toggle.click()
  await expect(toggle).toHaveAttribute('aria-checked', 'true')
  await panel.getByRole('button', { name: '检查更新' }).click()
  await expect(panel).toContainText('目标 25j · 2.0 MiB')
  await expect(panel).not.toContainText('must-not-be-visible')
  await expect(panel.getByRole('button', { name: '打开安装向导' })).toHaveCount(0)
  await panel.getByRole('button', { name: '下载并验签' }).click()
  await expect(panel).toContainText('完整安装包已验签')
  await page.setViewportSize({ width: 580, height: 730 })
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
  await panel.getByRole('button', { name: '打开安装向导' }).click()
  await expect(panel).toContainText('已请求打开向导')
  await expect(panel).not.toContainText('更新成功')
  expect(await page.evaluate(() => window.actions)).toEqual(['update-on','update-check','update-download','update-open'].map(v => [v, revision]))
})

test('Server 2025 displays the target but never offers control of an existing stock service', async ({ page }) => {
  const host = { ...sample,
    platform: { ...sample.platform, windows_10_11_x64_target: false, windows_server_x64_target: true,
      wintun_0_14_1_sha256: 'match', wintun_signature: 'verified_cached' },
    versions: { desktop: 'v0.0.0-dev', base: '1.106.6', core: '1.104.7', kind: 'reported' },
    controls: { revision: 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', actions: ['disconnect'],
      dns: false, routes: false, unattended: false, usingExit: false, advertising: false } }
  await page.addInitScript(value => {
    window.go = { main: { Desktop: { Inspect: async () => value } } }
  }, host)
  await page.goto('http://desktop.invalid')
  await expect(page.getByRole('button', { name: '断开连接' })).toHaveCount(0)
  await openPage(page, '诊断与版本')
  await expect(page.getByText('Windows Server 2025 · 26100')).toBeVisible()
  await expect(page.getByText('需单独迁移')).toBeVisible()
  await page.setViewportSize({ width: 580, height: 730 })
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
})

test('fresh local service, responsive layout, private report and forced refresh error', async ({ page }) => {
  await page.addInitScript(value => {
    window.go = { main: { Desktop: {
      Inspect() { return Promise.resolve(value) },
    } } }
  }, sample)
  await page.goto('http://desktop.invalid')
  await expect(page.getByRole('heading', { name: '已连接' })).toBeVisible()
  await expect(page.locator('.metrics strong')).toHaveText(['7', '3', '1'])
  await openPage(page, '诊断与版本')
  await expect(page.getByText('其他目录的服务')).toBeVisible()
  await openPage(page, '本机概览')
  await expect(page.locator('.tray-info')).toHaveCount(0)
  await expect(page.locator('.network')).not.toContainText('官方托盘')
  await expect(page.locator('body')).not.toContainText('must-never-appear')
  for (const [width, height] of [[1080, 770], [730, 600]]) {
    await page.setViewportSize({ width, height })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
    if (process.env.OBSERVER_DESKTOP_PREVIEW === '1') await page.screenshot({ path: resolve('../../build/desktop-' + width + '.png'), fullPage: true })
  }
  await openPage(page, '帮助')
  await page.locator('summary').filter({ hasText: '版本、签名' }).click()
  await expect(page.getByText(/本机检查只核对程序目录中的驱动文件/)).toBeVisible()
  await openPage(page, '本机概览')
  const download = page.waitForEvent('download')
  await page.getByRole('button', { name: '导出脱敏摘要' }).click()
  const file = await download
  expect(file.suggestedFilename()).toBe('observer-local-check.txt')
  const summary = await readFile(await file.path(), 'utf8')
  expect(summary).toContain('可见对端　7')
  expect(summary).not.toContain('must-never-appear')
  await page.evaluate(() => { window.go = undefined })
  await page.getByRole('button', { name: '刷新' }).click()
  await expect(page.getByRole('heading', { name: '检查不可用' })).toBeVisible()
  await expect(page.locator('.metrics strong')).toHaveText(['—', '—', '—'])
  await expect(page.getByRole('button', { name: '导出脱敏摘要' })).toBeDisabled()
})

test('no native binding is never treated as a healthy client', async ({ page }) => {
  await page.goto('http://desktop.invalid')
  await expect(page.getByRole('heading', { name: '检查不可用' })).toBeVisible()
  await expect(page.getByRole('button', { name: '导出脱敏摘要' })).toBeDisabled()
})

test('hiding during a check discards the old response and refreshes once on return', async ({ page }) => {
  await page.addInitScript(value => {
    window.calls = 0
    window.go = { main: { Desktop: {
      Inspect() {
        window.calls++
        if (window.calls === 1) return new Promise(resolve => { window.finishOld = () => resolve(value) })
        return Promise.resolve({ ...value, network: { state: 'Stopped' } })
      },
    } } }
    window.setHidden = hidden => {
      Object.defineProperty(document, 'hidden', { configurable: true, value: hidden })
      document.dispatchEvent(new Event('visibilitychange'))
    }
  }, sample)
  await page.goto('http://desktop.invalid')
  await expect(page.getByRole('heading', { name: '正在检查' })).toBeVisible()
  await page.evaluate(() => { window.setHidden(true); window.setHidden(false); window.finishOld() })
  await expect(page.getByRole('heading', { name: '已停止' })).toBeVisible()
  await expect(page.locator('.metrics strong')).toHaveText(['—', '—', '—'])
  expect(await page.evaluate(() => window.calls)).toBe(2)
})

test('approval, expiry, absent peers and an empty map stay distinct on refresh and export', async ({ page }) => {
  await page.addInitScript(initial => {
    window.report = initial
    window.go = { main: { Desktop: { Inspect: async () => window.report } } }
  }, sample)
  await page.goto('http://desktop.invalid')
  const counts = page.locator('.metrics strong')
  const refresh = page.getByRole('button', { name: '刷新' })
  const download = page.getByRole('button', { name: '导出脱敏摘要' })
  await expect(counts).toHaveText(['7', '3', '1'])
  const blank = ['—', '—', '—']
  for (const [state, service, countsPatch, title, expected] of [
    ['NeedsLogin', 'running', {}, '等待登录', blank],
    ['NeedsMachineAuth', 'running', {}, '等待设备批准', blank],
    ['expired', 'running', {}, '本机密钥已过期', blank],
    ['Running', 'stopped', {}, '连接状态未知', blank],
    ['Running', 'running', { peers: null, active: null, expired: null }, '已连接', blank],
    ['Running', 'running', { peers: 0, active: 0, expired: 0 }, '已连接', ['0', '0', '0']],
    ['Running', 'running', { peers: 2, active: 1, expired: 2 }, '已连接', blank],
  ]) {
    await page.evaluate(value => { window.report = value }, {
      ...sample,
      service: { ...sample.service, state: service },
      network: { ...sample.network, ...countsPatch, state, private_marker: sample.private_marker },
    })
    await refresh.click()
    await expect(page.getByRole('heading', { name: title, exact: true })).toBeVisible()
    await expect(counts).toHaveText(expected)
    const pending = page.waitForEvent('download')
    await download.click()
    const report = await readFile(await (await pending).path(), 'utf8')
    expect(report).toContain('网络　' + title)
    for (const [i, label] of ['可见对端', '活跃对端', '密钥过期'].entries()) {
      expect(report).toContain(label + '　' + (expected[i] === '—' ? '未知' : expected[i]))
    }
    expect(report).toContain('上报授权　未核验')
    expect(report).not.toContain(sample.private_marker)
  }
})

test('the visible clock polls once per period and hiding clears the last report', async ({ page }) => {
  await page.clock.install({ time: new Date('2026-12-01T00:00:00Z') })
  await page.clock.pauseAt(new Date('2026-12-01T00:01:00Z'))
  await page.addInitScript(value => {
    window.calls = 0
    window.go = { main: { Desktop: { Inspect: async () => {
      window.calls++
      if (window.calls === 3) throw new Error('private-failure')
      return value
    } } } }
    window.setHidden = hidden => {
      Object.defineProperty(document, 'hidden', { configurable: true, value: hidden })
      document.dispatchEvent(new Event('visibilitychange'))
    }
  }, sample)
  await page.goto('http://desktop.invalid')
  const calls = () => page.evaluate(() => window.calls)
  const counts = page.locator('.metrics strong')
  const download = page.getByRole('button', { name: '导出脱敏摘要' })
  await expect(counts).toHaveText(['7', '3', '1'])
  await page.clock.runFor(29999)
  expect(await calls()).toBe(1)
  await page.clock.runFor(1)
  expect(await calls()).toBe(2)
  await page.evaluate(() => window.setHidden(true))
  await expect(counts).toHaveText(['—', '—', '—'])
  await expect(download).toBeDisabled()
  await page.clock.runFor(90000)
  expect(await calls()).toBe(2)
  await page.evaluate(() => window.setHidden(false))
  await expect(page.getByRole('heading', { name: '检查不可用' })).toBeVisible()
  expect(await calls()).toBe(3)
  await expect(download).toBeDisabled()
  await expect(page.locator('body')).not.toContainText('private-failure')
  await page.clock.runFor(30000)
  expect(await calls()).toBe(4)
  await expect(counts).toHaveText(['7', '3', '1'])
  await expect(download).toBeEnabled()
})

const managed = {
  ...sample,
  service: { state: 'running', location: 'adjacent' },
  platform: { ...sample.platform, wintun_0_14_1_sha256: 'match', wintun_signature: 'verified_cached' },
  controls: {
    revision: 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', actions: ['disconnect', 'logout', 'dns-off', 'routes-on',
      'unattended-on', 'advertise-on', 'exit-choose'],
    dns: true, routes: false, unattended: false, usingExit: false, advertising: false,
  },
}

test('underlay uses already collected STUN results only and invalidates on profile loss', async ({ page }, info) => {
  const n = { at: '2026-11-30T23:54:01Z', udp4: 'reply', regions4: 2, udp6: 'no-reply', regions6: 0,
    mapping: 'varies', upnp: 'unseen', pmp: 'detected', pcp: 'unknown' }
  await page.addInitScript(snapshot => {
    window.snapshot = snapshot
    window.actions = []
    window.go = { main: { Desktop: { Inspect: async () => structuredClone(window.snapshot),
      Control: async action => window.actions.push(action) } } }
  }, { ...managed, environment: n })
  await page.goto('http://desktop.invalid')
  await openPage(page, '诊断与版本')
  const panel = page.getByRole('region', { name: '底层网络' })
  const refresh = () => page.getByRole('button', { name: '刷新', exact: true }).click()
  await expect(panel).toContainText('核心检查于')
  await expect(panel).toContainText('2 个区域')
  await expect(panel).toContainText('未见回应')
  await expect(panel).toContainText('随目标变化')
  await expect(panel.getByRole('button')).toHaveCount(0)
  for (const width of [1080, 730, 350]) {
    await page.setViewportSize({ width, height: 830 })
    expect(await panel.evaluate(el => el.scrollWidth <= el.clientWidth + 1 && el.getBoundingClientRect().right <= innerWidth)).toBe(true)
    await panel.screenshot({ path: info.outputPath('network-' + width + '.png'), animations: 'disabled' })
  }
  await page.evaluate(() => { window.snapshot.at = '2026-12-01T00:09:01Z' })
  await refresh()
  await expect(panel).toContainText('未取得近 15 分钟')
  await expect(panel).not.toContainText('随目标变化')
  await page.evaluate(() => { window.snapshot.at = '2026-12-01T00:03:00Z'; delete window.snapshot.controls })
  await refresh()
  await expect(panel).toHaveCount(0)
  expect(await page.evaluate(() => window.actions)).toEqual([])
  await expect(page.locator('body')).not.toContainText('must-never-appear')
})

test('rail shows the current machine only and drops stale names and titles', async ({ page }) => {
  const name = 'laptop-' + 'x'.repeat(56)
  await page.addInitScript(value => {
    window.snapshot = value
    window.go = { main: { Desktop: { Inspect: async () => {
      if (!window.snapshot) throw new Error('fixture unavailable')
      return structuredClone(window.snapshot)
    } } } }
  }, { ...managed, localName: name })
  await page.goto('http://desktop.invalid')
  const rail = page.locator('.rail-foot')
  const label = rail.locator('bdi')
  const refresh = () => page.getByRole('button', { name: '刷新', exact: true }).click()
  await expect(label).toHaveText(name)
  await expect(rail).toHaveAttribute('title', name + ' · 本机控制')
  expect(await label.evaluate(n => n.scrollWidth > n.clientWidth && getComputedStyle(n).textOverflow === 'ellipsis')).toBe(true)
  await page.getByRole('button', { name: '折叠侧边栏' }).click()
  await expect(rail).toHaveAttribute('title', name + ' · 本机控制')
  await page.getByRole('button', { name: '展开侧边栏' }).click()
  await page.evaluate(() => { window.snapshot.localName = 'new-device' })
  await refresh()
  await expect(label).toHaveText('new-device')
  if (process.env.OBSERVER_DESKTOP_PREVIEW === '1') {
    await page.screenshot({ path: resolve('../../build/desktop-local-name.png'), animations: 'disabled' })
  }
  await openPage(page, '诊断与版本')
  const download = page.waitForEvent('download')
  await page.getByRole('button', { name: /导出/ }).click()
  const artifact = await download
  const body = await readFile(await artifact.path(), 'utf8')
  expect(body).not.toContain('new-device')
  expect(body).toContain('系统架构')
  await page.evaluate(() => { delete window.snapshot.controls })
  await refresh()
  await expect(rail).toHaveAttribute('title', '本机 · 只读检查')
  await page.evaluate(() => { window.snapshot = undefined })
  await refresh()
  await expect(label).toHaveText('本机')
})

test.describe('compact Windows display', () => {
  test.use({ viewport: { width: 730, height: 600 }, deviceScaleFactor: 1.5, forcedColors: 'active' })

  test('the folded rail follows the active device across background refreshes without moving focus', async ({ page }) => {
    await page.clock.install()
    await page.clock.pauseAt(new Date(Date.now() + 60000))
    const name = 'lab-' + 'a'.repeat(59)
    await page.addInitScript(value => {
      window.current = value
      window.commands = 0
      window.go = { main: { Desktop: {
        Inspect: async () => structuredClone(window.current),
        Control: async () => { window.commands++ },
      } } }
    }, { ...managed, localName: name })
    await page.goto('http://desktop.invalid')
    const group = page.locator('.rail-foot [role=group]')
    const title = async value => {
      await expect(group).toHaveAccessibleName(value)
      await expect(page.locator('.rail-foot')).toHaveAttribute('title', value)
    }
    await title(name + ' · 本机控制')
    const expand = page.getByRole('button', { name: '展开侧边栏' })
    await expand.focus()
    await page.keyboard.press('Enter')
    const label = group.locator('bdi')
    await expect(label).toHaveText(name)
    await expect(label).toBeInViewport({ ratio: 1 })
    expect(await label.evaluate(el => el.scrollWidth > el.clientWidth && getComputedStyle(el).textOverflow === 'ellipsis')).toBe(true)
    await page.keyboard.press('Enter')
    await expect(expand).toBeFocused()
    await expect(label).toBeHidden()
    await page.evaluate(() => { window.current.localName = 'studio-pc' })
    await page.clock.runFor(30100)
    await title('studio-pc · 本机控制')
    await page.evaluate(() => { delete window.current.controls })
    await page.clock.runFor(30100)
    await title('本机 · 只读检查')
    await expect(expand).toBeFocused()
    await expect(page.locator('.rail-foot')).not.toContainText('studio-pc')
    expect(await page.evaluate(() => window.commands)).toBe(0)
  })
})

test('verified local controls, tray status and shared mark are visible at normal and compact window sizes', async ({ page }) => {
  await page.addInitScript(value => {
    value.controls.actions.push('devices', 'shields-on')
    value.controls.shields = false
    value.tray = true
    value.service.location = 'companion'
    value.versions = { desktop: 'v0.0.0-dev', base: '1.106.6', core: '1.106.6', kind: 'reported' }
    value.network.paths = { direct4: 2, direct6: 1, peerRelay: 0, unknown: 0 }
    value.monitor = { state: 'running', registration: 'approved', receipt: '2026-11-30T23:59:00Z',
      canProbe: true, action: 'monitor-stop', revision: value.controls.revision }
    window.toggleTray = () => { value.tray = !value.tray }
    window.actions = []
    window.go = { main: { Desktop: {
      Inspect: async () => structuredClone(value),
      Control: async name => window.actions.push(name),
    } } }
  }, managed)
  await page.setViewportSize({ width: 1080, height: 770 })
  await page.goto('http://desktop.invalid')
  await expect(page.locator('.brand img')).toHaveJSProperty('complete', true)
  expect(await page.locator('.brand img').evaluate(e => e.naturalWidth)).toBeGreaterThan(0)
  await expect(page.locator('.network')).not.toContainText('官方托盘菜单选 Exit')
  await openPage(page, '帮助')
  await expect(page.locator('.tray-info')).toContainText('官方托盘菜单选 Exit')
  await expect(page.locator('.tray-info')).toContainText('请勿手动卸载原版')
  const receiverHelp = page.locator('summary').filter({ hasText: '怎样更换监控接收端' })
  await receiverHelp.click()
  await expect(page.getByText(/只有新接收端确认注册后/)).toBeVisible()
  await expect(page.getByText(/新旧接收端分别保存授权/)).toBeVisible()
  await receiverHelp.click()
  const setupHelp = page.locator('summary').filter({ hasText: '怎样更新客户端' })
  await setupHelp.click()
  await expect(page.getByText(/向导先核对文件/)).toBeVisible()
  await expect(setupHelp.locator('..')).toContainText('切换期间连接可能中断')
  await expect(page.getByText(/仅在确认转换后/)).toBeVisible()
  await setupHelp.click()
  const versionHelp = page.locator('summary').filter({ hasText: '如何核对版本' })
  await versionHelp.click()
  await expect(versionHelp.locator('..')).toContainText('下载并验签')
  await expect(versionHelp.locator('..')).toContainText('不会替你下载安装')
  await versionHelp.click()
  const reportingHelp = page.locator('summary').filter({ hasText: '为什么看板没有新数据' })
  await reportingHelp.click()
  await expect(reportingHelp.locator('..')).toContainText('后台服务有独立授权')
  await expect(reportingHelp.locator('..')).toContainText('最近四次采样')
  await reportingHelp.click()
  await expect(page.locator('.tray-info')).toContainText('托盘已就绪')
  await openPage(page, '监控同步')
  await expect(page.locator('.monitor .tag')).toHaveClass(/good/)
  await openPage(page, '本机概览')
  await expect(page.locator('.paths .bar')).toBeVisible()
  const colors = await page.locator('.paths i.p0').evaluateAll(elements => elements.map(e => getComputedStyle(e).backgroundColor))
  expect(colors.length).toBe(2)
  expect(colors[0]).toBe(colors[1])
  const capture = async name => {
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(page.viewportSize().width)
    if (process.env.OBSERVER_DESKTOP_PREVIEW === '1') {
      await page.screenshot({ path: resolve('../../build/desktop-preview/' + name + '.png'), animations: 'disabled' })
    }
  }
  await capture('desktop')
  await page.getByRole('button', { name: 'VPN 设置', exact: true }).click()
  await expect(page.getByRole('switch', { name: '阻止传入连接' })).toBeVisible()
  await capture('settings')
  await page.getByRole('button', { name: '本机概览' }).click()
  await page.setViewportSize({ width: 730, height: 600 })
  await capture('desktop-compact')
  await page.evaluate(() => window.toggleTray())
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  await openPage(page, '帮助')
  await expect(page.locator('.tray-info')).toContainText('暂未检测到托盘')
  expect(await page.evaluate(() => window.actions)).toEqual([])
})

test('tray navigation, local settings and session-only measurements use fresh views', async ({ page }, info) => {
  await page.addInitScript(value => {
    const controls = value.controls
    controls.actions.push('devices', 'shields-on')
    controls.shields = false
    value.service.location = 'companion'
    value.monitor = { state: 'running', registration: 'approved', canProbe: true, action: 'monitor-stop', revision: controls.revision }
    window.actions = []
    window.runtime = { EventsOn: (event, handler) => {
      if (event === 'observer:tray') window.selectTray = handler
      return () => { window.selectTray = null }
    } }
    window.go = { main: { Desktop: {
      Inspect: async () => structuredClone(value),
      Directory: async (revision) => revision === controls.revision ? 'ready' : 'hidden',
      Control: async (name, revision) => {
        if (revision !== controls.revision) throw new Error('stale revision')
        window.actions.push(name)
        if (name === 'monitor-probe' || name === 'monitor-passive') {
          value.monitor.probeExcluded = name === 'monitor-probe' && window.actions.filter(x => x === 'monitor-probe').length > 1
          value.monitor.probing = name === 'monitor-probe' && !value.monitor.probeExcluded
          value.monitor.canPassive = value.monitor.probing
          value.monitor.canProbe = !value.monitor.probing
          return 'monitoring'
        }
        return 'cancelled'
      },
    } } }
  }, managed)
  await page.goto('http://desktop.invalid')
  const button = name => page.getByRole('button', { name, exact: true })
  await expect(button('网络设备')).toBeVisible()
  await page.evaluate(() => window.selectTray('settings'))
  await expect(page.getByRole('switch', { name: '阻止传入连接' })).toBeVisible()
  await page.evaluate(() => window.selectTray('connect'))
  await expect(page.getByRole('status')).toContainText('当前状态已变化')
  expect(await page.evaluate(() => window.actions)).toEqual([])
  await page.evaluate(() => window.selectTray('devices'))
  await expect(page.locator('[data-page="devices"] .native-directory')).toHaveAttribute('data-state', 'ready')
  expect(await page.evaluate(() => window.actions)).toEqual([])
  await openPage(page, '监控同步')
  await button('选择测量对端').click()
  await expect(button('恢复被动采集')).toBeVisible()
  await page.setViewportSize({ width: 1080, height: 770 })
  await page.screenshot({ path: info.outputPath('desktop-settings.png'), fullPage: true })
  await button('恢复被动采集').click()
  await expect(button('选择测量对端')).toBeVisible()
  await page.evaluate(() => window.selectTray('not-a-command'))
  expect(await page.evaluate(() => window.actions)).toEqual(['monitor-probe','monitor-passive'])
  await button('选择测量对端').click()
  await expect(page.getByText(/不能测量本机或监控接收端/)).toBeVisible()
  await expect(button('恢复被动采集')).toHaveCount(0)
  await expect(page.getByRole('switch', { name: '同步监控数据' })).toBeVisible()
})

test('installed controls require an explicit click and fresh status after each request', async ({ page }) => {
  await page.addInitScript(value => {
    window.actions = []
    window.go = { main: { Desktop: {
      Inspect: async () => structuredClone(value),
      Control: async (name, revision) => {
        window.actions.push([name, revision])
        if (name === 'dns-off') {
          value.controls.dns = false
          value.controls.actions[2] = 'dns-on'
          value.controls.revision = 'BCDEFGHIJKLMNOPQRSTUVWXYZA'
          return 'requested'
        }
        if (name === 'exit-choose') return 'cancelled'
        if (name === 'logout') throw new Error('never-show-backend-error')
        return new Promise(resolve => { window.release = () => resolve('unconfirmed') })
      },
    } } }
  }, managed)
  await page.goto('http://desktop.invalid')
  const disconnect = page.getByRole('button', { name: '断开连接' })
  await expect(disconnect).toBeEnabled()
  expect(await page.evaluate(() => window.actions)).toEqual([])
  await openPage(page, 'VPN 设置')
  const dns = page.getByRole('switch', { name: '使用 Tailnet DNS' })
  await expect(dns).toHaveAttribute('aria-checked', 'true')
  for (const width of [1080, 730]) {
    await page.setViewportSize({ width, height: 770 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    if (process.env.OBSERVER_DESKTOP_PREVIEW === '1') {
      await page.screenshot({ path: resolve('../../build/desktop-local-' + width + '.png'), fullPage: true })
    }
  }
  await dns.click()
  await expect(dns).toHaveAttribute('aria-checked', 'false')
  await expect(page.getByRole('status')).toContainText('已接收请求')
  await page.getByRole('button', { name: '选择出口' }).click()
  await expect(page.getByRole('status')).toContainText('已取消')
  await page.getByRole('button', { name: '退出账号' }).click()
  await expect(page.getByRole('status')).toContainText('未能确认')
  await expect(page.locator('body')).not.toContainText('never-show-backend-error')
  await openPage(page, '本机概览')
  await disconnect.click()
  await expect(disconnect).toBeDisabled()
  await expect(page.getByRole('button', { name: '刷新' })).toBeDisabled()
  await openPage(page, 'VPN 设置')
  await expect(dns).toBeDisabled()
  await openPage(page, '本机概览')
  await page.evaluate(() => window.release())
  await expect(disconnect).toBeEnabled()
  await expect(page.getByRole('heading', { name: '已连接' })).toBeVisible()
  await expect(page.getByRole('status')).toContainText('未能确认')
  expect(await page.evaluate(() => window.actions)).toEqual([
    ['dns-off', managed.controls.revision],
    ...['exit-choose', 'logout', 'disconnect'].map(name => [name, 'BCDEFGHIJKLMNOPQRSTUVWXYZA']),
  ])
  const download = page.waitForEvent('download')
  await page.getByRole('button', { name: '导出脱敏摘要' }).click()
  const report = await readFile(await (await download).path(), 'utf8')
  expect(report).not.toMatch(/ABCDEF|BCDEFG|never-show|exit-choose|must-never-appear/)
})

test('enrollment opens a native prompt and sends only a command and revision', async ({ page }) => {
  const initial = structuredClone(managed)
  initial.network = { state: 'NeedsLogin', active: null, peers: null, expired: null }
  initial.controls.actions = ['login', 'login-key']
  await page.addInitScript(value => {
    window.sent = []
    window.go = { main: { Desktop: {
      Inspect: async () => structuredClone(value),
      Control: async (...args) => {
        window.sent.push(args)
        value.network.state = 'NeedsMachineAuth'
        value.controls.actions = ['disconnect', 'logout']
        return 'key-submitted'
      },
    } } }
  }, initial)
  await page.goto('http://desktop.invalid')
  await expect(page.getByRole('button', { name: '登录 Tailscale' })).toBeVisible()
  await expect(page.locator('input[type=password]')).toHaveCount(0)
  await page.getByRole('button', { name: '使用入网密钥' }).click()
  await expect(page.getByRole('heading', { name: '等待设备批准' })).toBeVisible()
  await expect(page.getByRole('button', { name: '使用入网密钥' })).toHaveCount(0)
  await expect(page.getByRole('status')).toContainText('已提交入网请求')
  expect(await page.evaluate(() => window.sent)).toEqual([['login-key', initial.controls.revision]])
})

test('login, approval and disconnected views never imply a connected VPN', async ({ page }) => {
  const initial = structuredClone(managed)
  initial.network = { state: 'NeedsLogin', active: null, peers: null, expired: null }
  initial.controls.actions = ['login']
  await page.addInitScript(value => {
    window.go = { main: { Desktop: {
      Inspect: async () => structuredClone(value),
      Control: async name => {
        if (name !== 'login') throw new Error('unexpected action')
        value.network.state = 'NeedsMachineAuth'
        value.controls.actions = ['disconnect', 'logout']
        return 'browser'
      },
    } } }
  }, initial)
  await page.goto('http://desktop.invalid')
  await expect(page.locator('.metrics strong')).toHaveText(['—', '—', '—'])
  await page.getByRole('button', { name: '登录 Tailscale' }).click()
  await expect(page.getByRole('heading', { name: '等待设备批准' })).toBeVisible()
  await expect(page.getByRole('status')).toContainText('浏览器中授权')
  await expect(page.locator('a')).toHaveCount(0)
  await expect(page.getByRole('button', { name: '断开连接' })).toBeVisible()
})

test('another service stays read-only even if a control object is supplied', async ({ page }) => {
  await page.addInitScript(value => {
    window.go = { main: { Desktop: { Inspect: async () => value } } }
  }, { ...managed, service: sample.service })
  await page.goto('http://desktop.invalid')
  await openPage(page, '诊断与版本')
  await expect(page.getByText('其他目录的服务')).toBeVisible()
  await openPage(page, '本机概览')
  await expect(page.getByRole('button', { name: '断开连接' })).toHaveCount(0)
  await openPage(page, 'VPN 设置')
  await expect(page.locator('.preferences')).toHaveCount(0)
  await expect(page.locator('.unavailable')).toContainText('只读')
})

test('current path counts, unknowns, stale refresh and local text export', async ({ page }) => {
  await page.addInitScript(value => {
    const state = { ...value, network: { ...value.network, active: 5,
      paths: { direct4: 2, direct6: 1, peerRelay: 1, unknown: 1, endpoint: 'private-path-value' } } }
    window.go = { main: { Desktop: { Inspect: async () => state } } }
  }, sample)
  await page.goto('http://desktop.invalid')
  const section = page.getByRole('region', { name: '当前活跃链路' })
  await expect(section.locator('b')).toHaveText(['2', '1', '1', '1'])
  await expect(section).not.toContainText('private-path-value')
  for (const width of [1080, 730, 580]) {
    await page.setViewportSize({ width, height: 770 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
    if (process.env.OBSERVER_DESKTOP_PREVIEW === '1') {
      await page.screenshot({ path: resolve('../../build/desktop-paths-' + width + '.png'), fullPage: true })
    }
  }
  const saved = page.waitForEvent('download')
  await page.getByRole('button', { name: '导出脱敏摘要' }).click()
  const report = await readFile(await (await saved).path(), 'utf8')
  expect(report).toContain('IPv4 直连　2')
  expect(report).toContain('路径未确认　1')
  expect(report).not.toContain('private-path-value')
  await page.evaluate(() => { window.go.main.Desktop.Inspect = async () => {
    throw new Error('private-path-value')
  } })
  await page.getByRole('button', { name: '刷新' }).click()
  await expect(section).toHaveCount(0)
  await expect(page.locator('body')).not.toContainText('private-path-value')
})

test('a private writer stays independent of VPN control, including after the service goes away', async ({ page }) => {
  await page.addInitScript(value => {
    window.actions = []
    value.network.paths = { direct4: 1, direct6: 0, peerRelay: 1, unknown: 1 }
    value.monitor = { state: 'stopped', registration: 'unknown', action: 'monitor-start',
      revision: value.controls.revision, extra: 'private-agent-detail' }
    window.go = { main: { Desktop: {
      Inspect: async () => structuredClone(value),
      Control: async (action, version) => {
        window.actions.push([action, version])
        if (action === 'monitor-start') {
          value.monitor = { state: 'waiting', registration: 'pending', action: 'monitor-stop', revision: 'BCDEFGHIJKLMNOPQRSTUVWXYZA' }
          value.controls.revision = value.monitor.revision
          return 'monitoring'
        }
        if (action === 'monitor-stop') {
          delete value.monitor
          return 'stopping'
        }
        throw new Error('unexpected VPN action')
      },
    } } }
    window.testAgent = (state, registration) => {
      Object.assign(value.monitor, { state, registration, receipt: '2026-11-30T23:59:00Z' })
      if (state === 'detached') {
        value.service.state = 'stopped'
        delete value.controls
      }
    }
  }, managed)
  await page.goto('http://desktop.invalid')
  await openPage(page, '监控同步')
  const area = page.getByRole('region', { name: '监控同步' })
  const refresh = page.getByRole('button', { name: '刷新' })
  await expect(area).toContainText('未开启')
  await refresh.click()
  expect(await page.evaluate(() => window.actions)).toEqual([])
  await area.getByRole('switch', { name: '同步监控数据' }).click()
  await expect(area).toContainText('等待管理员批准')
  await expect(area.locator('.receipt-strip')).toHaveCount(0)
  await page.evaluate(() => window.testAgent('running', 'approved'))
  await refresh.click()
  await expect(area).toContainText('同步中')
  await expect(area.locator('.receipt-strip')).toContainText('上次收到服务器确认')
  await expect(page.getByRole('status')).toHaveCount(0)
  await expect(area).not.toContainText('未确认')
  await expect(page.locator('body')).not.toContainText('private-agent-detail')
  for (const width of [1080, 730]) {
    await page.setViewportSize({ width, height: 770 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
    if (process.env.OBSERVER_DESKTOP_PREVIEW === '1') {
      await page.screenshot({ path: resolve('../../build/desktop-collector-' + width + '.png'), fullPage: true })
    }
  }
  const saved = page.waitForEvent('download')
  await page.getByRole('button', { name: '导出脱敏摘要' }).click()
  const report = await readFile(await (await saved).path(), 'utf8')
  expect(report).toContain('监控同步　同步中')
  expect(report).toContain('本窗口采集　运行中')
  expect(report).toContain('上报授权　已确认')
  expect(report).not.toContain('private-agent-detail')
  expect(report).not.toContain('BCDEFGHIJKLMNOPQRSTUVWXYZA')
  await page.evaluate(() => window.testAgent('detached', 'unknown'))
  await refresh.click()
  await expect(area).toContainText('连接状态已变化')
  await expect(area.locator('.receipt-strip')).toHaveCount(0)
  await openPage(page, '本机概览')
  await expect(page.getByRole('button', { name: '断开连接' })).toHaveCount(0)
  await openPage(page, '监控同步')
  await area.getByRole('switch', { name: '同步监控数据' }).click()
  await expect(area.locator('.sync-summary')).toHaveCount(0)
  await expect(area.getByRole('switch')).toHaveCount(0)
  expect(await page.evaluate(() => window.actions)).toEqual([
    ['monitor-start', 'ABCDEFGHIJKLMNOPQRSTUVWXYZ'], ['monitor-stop', 'BCDEFGHIJKLMNOPQRSTUVWXYZA'],
  ])
})

for (const setup of [true, false]) test('native enrollment stays local and approval starts the running collector · ' + (setup ? 'wizard' : 'client'), async ({ page }) => {
  await page.clock.install({ time: new Date('2026-12-01T00:00:00Z') })
  await page.clock.pauseAt(new Date('2026-12-01T00:01:00Z'))
  await page.addInitScript(value => {
    window.actions = []
    const revision = value.controls.revision
    value.service.location = 'companion'
    const ready = () => {
      value.monitor = { state: 'stopped', registration: 'unknown', action: 'monitor-start', configure: true, revision }
      value.network.state = 'Running'
      value.controls.actions = ['disconnect']
    }
    window.connected = ready
    window.lostPoll = () => { value.monitor.retrying = true }
    if (value.setup) {
      value.network.state = 'NeedsLogin'
      value.controls.actions = ['login']
    } else ready()
    window.received = () => Object.assign(value.monitor, { state: 'running', registration: 'approved', receipt: '2026-11-30T23:59:00Z' })
    window.go = { main: { Desktop: {
      Inspect: async () => structuredClone(value),
      Control: async (...args) => {
        window.actions.push(args)
        if (args[0] === 'monitor-configure') {
          value.setup = false
          value.monitor = { state: 'waiting', registration: 'pending', compare: true, action: 'monitor-stop',
            revision, target: 'private-address', application: 'private-application' }
          return 'monitoring'
        }
        if (args[0] === 'monitor-compare') return 'compared'
        throw new Error('unexpected action')
      },
    } } }
  }, { ...managed, setup })
  await page.goto('http://desktop.invalid')
  const area = page.getByRole('region', { name: '监控同步' })
  const checkLayout = async state => {
    const width = setup ? 730 : 1080
    await page.setViewportSize({ width, height: 770 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
    if (process.env.OBSERVER_DESKTOP_PREVIEW === '1') {
      await page.screenshot({ path: resolve('../../build/desktop-enrollment-' + width + '-' + state + '.png'), fullPage: true })
    }
  }
  if (setup) {
    await expect(area).toContainText('连接 VPN 后可在这里开启同步')
    await expect(area.getByRole('switch')).toHaveCount(0)
    expect(await page.evaluate(() => window.actions)).toEqual([])
    await page.evaluate(() => window.connected())
    // A passive navigation is refreshed on the normal interval, never on
    // a special timer that can start the registration dialog.
    await page.clock.runFor(30000)
  } else {
    await openPage(page, '监控同步')
  }
  // Navigation and first successful connection must not open a native dialog.
  await expect(area.getByRole('switch', { name: '同步监控数据' })).toBeVisible()
  await expect(area.getByRole('button', { name: '手动填写服务器地址' })).toBeHidden()
  expect(await page.evaluate(() => window.actions)).toEqual([])
  await area.locator('.sync-options summary').click()
  await expect(area.getByRole('button', { name: '手动填写服务器地址' })).toBeVisible()
  await checkLayout('configure')
  await area.getByRole('button', { name: '手动填写服务器地址' }).click()
  await expect(area).toContainText('等待管理员批准')
  await expect(area.getByRole('button', { name: '手动填写服务器地址' })).toHaveCount(0)
  await expect(area.getByRole('button', { name: '查看申请编号' })).toBeInViewport()
  await checkLayout('pending')
  await area.getByRole('button', { name: '查看申请编号' }).click()
  await expect(page.locator('body')).not.toContainText('private-')
  await page.evaluate(() => window.lostPoll())
  await page.clock.runFor(5000)
  await expect(area).toContainText('正在重查审批')
  await expect(area).toContainText('确认批准前不会采集')
  await page.evaluate(() => window.received())
  await page.clock.runFor(5000)
  await expect(area).toContainText('同步中')
  await expect(area.locator('.receipt-strip')).toContainText('上次收到服务器确认')
  await expect(area).not.toContainText('未确认')
  await expect(area.getByRole('button', { name: '查看申请编号' })).toHaveCount(0)
  await checkLayout('approved')
  expect(await page.evaluate(() => window.actions)).toEqual([['monitor-configure', managed.controls.revision], ['monitor-compare', managed.controls.revision]])
})

test('monitor transitions poll briefly without replay, stale banners or background reads', async ({ page }) => {
  await page.clock.install({ time: new Date('2026-12-01T00:00:00Z') })
  await page.clock.pauseAt(new Date('2026-12-01T00:01:00Z'))
  await page.addInitScript(value => {
    window.reads = 0
    window.actions = []
    value.monitor = { state: 'stopped', registration: 'unknown', action: 'monitor-start', revision: value.controls.revision }
    window.go = { main: { Desktop: {
      Inspect: async () => {
        window.reads++
        return structuredClone(value)
      },
      Control: async action => {
        window.actions.push(action)
        if (action === 'monitor-start') {
          value.monitor = { state: 'starting', registration: 'unknown', action: 'monitor-stop', revision: value.controls.revision }
          return 'monitoring'
        }
        if (action === 'monitor-stop') {
          value.monitor = { state: 'stopping', registration: 'unknown' }
          return 'stopping'
        }
        throw new Error('unexpected action')
      },
    } } }
    window.hideDesktop = () => {
      Object.defineProperty(document, 'hidden', { value: true, configurable: true })
      document.dispatchEvent(new Event('visibilitychange'))
    }
  }, managed)
  await page.goto('http://desktop.invalid')
  await openPage(page, '监控同步')
  const area = page.getByRole('region', { name: '监控同步' })
  await area.getByRole('switch', { name: '同步监控数据' }).click()
  await expect(area).toContainText('正在检查')
  await expect(page.getByRole('status')).toContainText('正在检查同步状态')
  await page.clock.runFor(1999)
  expect(await page.evaluate(() => window.reads)).toBe(2)
  await page.clock.runFor(1)
  await expect(page.getByRole('status')).toHaveCount(0)
  expect(await page.evaluate(() => window.reads)).toBe(3)
  await page.clock.runFor(13000)
  expect(await page.evaluate(() => window.reads)).toBe(7)
  await area.getByRole('switch', { name: '同步监控数据' }).click()
  await expect(area).toContainText('正在暂停')
  await expect(area.getByRole('button')).toHaveCount(0)
  await page.clock.runFor(2000)
  expect(await page.evaluate(() => window.reads)).toBe(9)
  await page.evaluate(() => window.hideDesktop())
  await page.clock.runFor(60000)
  expect(await page.evaluate(() => [window.reads, window.actions])).toEqual([9, ['monitor-start', 'monitor-stop']])
  await expect(area.locator('.sync-summary')).toHaveCount(0)
})

test('versions, startup and upgrade status stay local, current and sanitized', async ({ page }) => {
  const report = {
    ...sample,
    service: { state: 'running', location: 'separate', startup: 'delayed', path: 'must-never-appear' },
    versions: { desktop: 'v0.0.0-dev', base: '1.106.6', core: '1.106.6', kind: 'reported', revision: 'must-never-appear' },
  }
  await page.addInitScript(value => {
    window.current = value
    // Wails decodes a separate JSON message for every completed inspection.
    window.go = { main: { Desktop: { Inspect: async () => structuredClone(window.current) } } }
  }, report)
  await page.goto('http://desktop.invalid')
  await openPage(page, '诊断与版本')
  const panels = page.locator('.panels')
  const row = label => panels.locator('dl div').filter({ has: page.getByText(label, { exact: true }) }).locator('dd')
  const refresh = () => page.getByRole('button', { name: '刷新' }).click()
  await expect(row('桌面版本')).toHaveText('v0.0.0-dev')
  await expect(row('本机升级状态')).toHaveText('需单独迁移')
  await expect(row('服务启动方式')).toHaveText('自动（延迟启动）')
  await expect(row('核心报告版本')).toHaveText('1.106.6')
  await openPage(page, 'VPN 设置')
  await expect(page.getByRole('switch', { name: '无人值守' })).toHaveCount(0)
  await openPage(page, '诊断与版本')
  await page.evaluate(() => {
    window.current.service.location = 'adjacent'
    window.current.versions.kind = 'unstamped'
  })
  await refresh()
  await expect(row('核心报告版本')).toHaveText('1.106.6 · 标识不完整')
  await expect(row('本机升级状态')).toHaveText('需核对构建来源')
  await page.evaluate(() => {
    window.current.versions.kind = 'observer-dev'
    window.current.service.startup = 'automatic'
  })
  await refresh()
  await expect(row('核心报告版本')).toHaveText('1.106.6 · Full 开发版')
  await expect(row('本机升级状态')).toHaveText('开发版不支持升级')
  await expect(page.getByRole('button', { name: /升级|接管|迁移/ })).toHaveCount(0)
  for (const [width, height] of [[1080, 770], [730, 600], [580, 720]]) {
    await page.setViewportSize({ width, height })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth &&
      [...document.querySelectorAll('dd')].every(el => el.scrollWidth <= el.clientWidth))).toBe(true)
    if (width === 1080) {
      await page.setViewportSize({ width, height: 720 })
      await expect(page.getByRole('button', { name: '导出脱敏摘要' })).toBeInViewport({ ratio: 1 })
      await page.setViewportSize({ width, height })
    }
    if (process.env.OBSERVER_VERSION_PREVIEW === '1') await page.screenshot({ path: resolve('../../build/desktop-version-' + width + '.png'), fullPage: true })
  }
  const download = page.waitForEvent('download')
  await page.getByRole('button', { name: '导出脱敏摘要' }).click()
  const text = await readFile(await (await download).path(), 'utf8')
  expect(text).toContain('服务启动方式　自动')
  expect(text).toContain('核心报告版本　1.106.6 · Full 开发版')
  expect(text).toContain('桌面版本　v0.0.0-dev')
  expect(text).toContain('本机升级状态　开发版不支持升级')
  expect(text).not.toContain('must-never-appear')
  await page.evaluate(() => {
    window.current.versions.core = '1.106.6-must-never-appear'
    window.current.versions.kind = 'reported'
    window.current.service.startup = 'must-never-appear'
  })
  await refresh()
  await expect(row('核心报告版本')).toHaveText('未知')
  await expect(row('本机升级状态')).toHaveText('未核验')
  await expect(row('服务启动方式')).toHaveText('未知')
  await expect(page.locator('body')).not.toContainText('must-never-appear')
  const retry = page.waitForEvent('download')
  await page.getByRole('button', { name: '导出脱敏摘要' }).click()
  const clean = await readFile(await (await retry).path(), 'utf8')
  expect(clean).toContain('核心报告版本　未知')
  expect(clean).not.toContain('Full 开发版')
  expect(clean).not.toContain('must-never-appear')
})

const extensionSample = () => {
  const revision = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ'
  return {
    ...sample, tray: true, at: '2026-12-01T07:16:33Z',
    service: { state: 'running', location: 'companion', startup: 'automatic' },
    platform: { ...sample.platform, wintun_0_14_1_sha256: 'match', wintun_signature: 'verified_cached' },
    network: { state: 'Running', peers: 18, online: 12, offline: 5, active: 3, expired: 1, paths: { direct4: 1, direct6: 1, peerRelay: 0, derp: 1, unknown: 0 } },
    versions: { desktop: 'v0.0.0-dev', base: '1.106.6', core: '1.106.6', kind: 'observer-dev' },
    controls: { revision, dns: true, routes: true, shields: false, unattended: true, usingExit: false, advertising: false,
      actions: ['disconnect', 'logout', 'devices', 'dns-off', 'routes-off', 'unattended-off', 'shields-on', 'account-switch',
        'file-send', 'file-receive', 'drive-list', 'drive-start', 'drive-share', 'drive-unshare', 'drive-stop'], sharing: 1 },
    monitor: { revision, state: 'running', action: 'monitor-stop', registration: 'approved', receipt: '2026-12-01T07:16:27Z', canProbe: true },
    connections: { measured: true, seconds: 30, rows: [
      { slot: 'AAAAAAAAAAAAAAAA', name: 'studio-pc', active: true, online: true, handshake: '2026-12-01T07:15:55Z', lastSend: '2026-12-01T07:16:31Z',
        packets: { sent: 2184, received: 7825 }, changes: [{ at: '2026-12-01T07:16:12Z', from: 'derp', to: 'direct_ipv4', direct: 'restored' }],
        path: 'direct_ipv4', bytes: { sent: 109780181, received: 81376103 }, delta: { sent: 3145728, received: 9911296 },
        transfers: [{ path: 'direct_ipv4', bytes: { sent: 3145728, received: 9910296 } }, { path: 'derp', bytes: { sent: 0, received: 1000 } }] },
      { slot: 'BBBBBBBBBBBBBBBB', name: 'home-nas', active: true, online: true, path: 'direct_ipv6', handshake: '2026-12-01T07:14:02Z',
        bytes: { sent: 163527418, received: 968333237 }, delta: { sent: 15425536, received: 73577271 },
        transfers: [{ path: 'direct_ipv6', bytes: { sent: 15425536, received: 73577271 } }] },
      { slot: 'CCCCCCCCCCCCCCCC', name: 'travel-laptop', active: true, online: true, path: 'derp', handshake: '2026-12-01T07:13:49Z',
        bytes: { sent: 1200092, received: 1820800 }, delta: { sent: 0, received: 0 } },
      { slot: 'DDDDDDDDDDDDDDDD', name: 'lab-tablet', active: false, online: false, path: 'unknown', lastSend: '2026-12-01T07:04:32Z' },
    ] },
  }
}

test('network evidence shows both directions, clears on contrary checks and only navigates locally', async ({ page }, info) => {
  await page.addInitScript(value => {
    window.snapshot = value
    window.commands = []
    window.go = { main: { Desktop: { Inspect: async () => structuredClone(window.snapshot),
      Control: async action => window.commands.push(action) } } }
  }, underlayFixture(extensionSample()))
  await page.goto('http://desktop.invalid')
  await openPage(page, '诊断与版本')
  const card = page.getByRole('region', { name: '底层网络' })
  const evidence = card.locator('.evidence')
  await expect(evidence).toContainText('R04 · underlay-1')
  await expect(evidence).toContainText('studio-pc')
  await expect(evidence).toContainText('IPv4 直连')
  const pick = evidence.getByLabel('查看其他方向')
  await pick.selectOption({ index: 1 })
  await expect(evidence).toContainText('R03 · underlay-1')
  await expect(evidence).toContainText('travel-laptop')
  await expect(evidence).toContainText('0 / 8')
  await expect(evidence).toContainText('9 / 9')
  // The selector deliberately still lists every device. Only its selected
  // option and the evidence below may describe the current direction.
  await expect(pick.locator('option')).toHaveCount(2)
  await expect(pick.locator('option:checked')).toHaveText('2 / 2 · travel-laptop · R03')
  await expect(evidence.locator('strong bdi')).toHaveText('travel-laptop')
  expect(await evidence.evaluate(el => {
    const content = el.cloneNode(true)
    content.querySelector('select').remove()
    return content.textContent
  })).not.toMatch(/studio-pc|R04|直连切至|路径事件/)
  for (const width of [1080, 730, 350]) {
    await page.setViewportSize({ width, height: 830 })
    expect(await card.evaluate(el => el.scrollWidth <= el.clientWidth + 1 && el.getBoundingClientRect().right <= innerWidth)).toBe(true)
    await card.screenshot({ path: info.outputPath('underlay-' + width + '.png'), animations: 'disabled' })
  }
  const refresh = () => page.getByRole('button', { name: '刷新', exact: true }).click()
  await page.evaluate(() => { window.snapshot.environment.udp4 = 'unknown' })
  await refresh()
  await expect(pick).toHaveCount(0)
  await expect(evidence).toContainText('R04 · underlay-1')
  await expect(evidence).not.toContainText('travel-laptop')
  await expect(evidence).not.toContainText('R03')
  await expect(evidence.locator('strong bdi')).toHaveText('studio-pc')
  await card.screenshot({ path: info.outputPath('underlay-v6.png'), animations: 'disabled' })
  await evidence.getByRole('button', { name: '查看路径事件' }).click()
  await expect(page.getByRole('heading', { level: 1, name: '对端连接' })).toBeVisible()
  await openPage(page, '诊断与版本')
  await page.evaluate(() => { Object.assign(window.snapshot.environment, { udp6: 'reply', regions6: 1 }) })
  await refresh()
  await expect(evidence).toHaveCount(0)
  await expect(card).toContainText('1 个区域')
  expect(await page.evaluate(() => window.commands)).toEqual([])
})

test('private relay survey uses local confirmation, optional sharing and separate cancellation', async ({ page }, info) => {
  const v = structuredClone(managed)
  const x = 'd'.repeat(32), y = 'e'.repeat(32)
  const code = '0123456789abcdef'.repeat(2)
  const devices = (left, right) => [{ key: left, name: 'relay-north' }, { key: right, name: 'relay-south' }]
  v.monitor = { action: 'monitor-stop', registration: 'approved', state: 'running', revision: v.controls.revision }
  v.packet = { devices: devices('6'.repeat(32), '7'.repeat(32)), dns: true }
  v.survey = { devices: devices(x, y) }
  await page.addInitScript(value => {
    window.actions = []
    window.snapshot = value
    window.go = { main: { Desktop: {
      Inspect: async () => structuredClone(value),
      Control: async (action, revision) => {
        window.actions.push([action, revision])
        if (action === 'survey-cancel') {
          window.finish('cancelled')
          return 'survey-canceling'
        }
        if (window.actions.length > 1) return new Promise(resolve => { window.finish = resolve })
        const end = Date.parse(value.at)
        value.survey.last = value.survey.devices.map(d => d.key)
        value.survey.result = {
          method: 'private_derp_pair_v1', consent: 'local_once',
          started_ms: end - 4400, ended_ms: end, status: 'partial', sites: [
            { position: 1, outcome: 'complete', rounds_started: 3, verified_rounds_ns: [27110000, 32000000, 23500000], below_clock_resolution: 0 },
            { position: 2, outcome: 'timeout', rounds_started: 0, verified_rounds_ns: [], below_clock_resolution: 0 },
          ],
        }
        value.survey.comparison = JSON.stringify({
          group: 'f'.repeat(32), origin: '1'.repeat(32), relays: ['2'.repeat(32), '3'.repeat(32)],
          observation: value.survey.result,
        })
        return 'survey-partial'
      },
    } } }
  }, v)
  await page.goto('http://desktop.invalid')
  await openPage(page, '诊断与版本')
  const tab = page.getByRole('button', { name: '私有中继测量', exact: true })
  await tab.click()
  await expect(tab).toHaveAttribute('aria-pressed', 'true')
  await expect(page.getByRole('region', { name: '对端体检' })).toHaveCount(0)
  const box = page.getByRole('region', { name: '私有中继测量' })
  const [a, b] = [box.getByRole('combobox', { name: /候选一/ }), box.getByRole('combobox', { name: /候选二/ })]
  const share = box.getByRole('checkbox')
  const start = box.getByRole('button', { name: '开始测量' })
  await expect(start).toBeDisabled()
  await expect(b).toBeDisabled()
  await a.selectOption(x)
  await expect(b.locator('option')).toHaveCount(2)
  await b.selectOption(y)
  await share.check()
  const input = box.getByLabel('本轮对照码')
  await input.fill('not a code')
  await expect(input).toHaveValue('')
  await expect(start).toBeDisabled()
  await input.fill(code)
  await expect(start).toBeEnabled()
  expect(await page.evaluate(() => window.actions)).toEqual([])
  await start.click()
  const result = box.getByRole('group', { name: '中继测量结果' })
  await expect(result).toContainText('27.11 ms')
  await expect(result).toContainText('步骤超时')
  await expect(result).toContainText('尚未进入收发')
  await expect(result).not.toContainText('丢包率 100%')
  await expect(share).not.toBeChecked()
  await expect(input).toHaveCount(0)
  for (const width of [1080, 350]) {
    await page.setViewportSize({ width, height: 820 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    await box.screenshot({ path: info.outputPath('survey-' + width + '.png') })
  }
  await result.getByText('查看双端对照记录').click()
  const receipt = await box.getByLabel('本轮对照记录').inputValue()
  expect(JSON.parse(receipt).observation.status).toBe('partial')
  expect(receipt).not.toContain(code)
  await page.setViewportSize({ width: 1080, height: 820 })
  const download = page.waitForEvent('download')
  await page.getByRole('button', { name: '导出脱敏摘要' }).click()
  const text = await readFile(await (await download).path(), 'utf8')
  const local = await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]))
  for (const field of [x, code, y, 'relay-north', 'relay-south', '27110000', 'private_derp_pair_v1']) {
    expect(text).not.toContain(field)
    expect(local).not.toContain(field)
  }
  await a.selectOption(y)
  await expect(b).toHaveValue('')
  await expect(result).toHaveCount(0)
  await start.click()
  await box.getByRole('button', { name: '取消测量' }).click()
  await expect(box.getByRole('status')).toContainText('取消')
  await start.click()
  await expect(box.getByRole('button', { name: '取消测量' })).toBeVisible()
  await openPage(page, '本机概览')
  await expect.poll(() => page.evaluate(() => window.actions)).toEqual([
    'survey:' + x + ':' + y + ':' + code, 'survey:' + y + '::', 'survey-cancel', 'survey:' + y + '::', 'survey-cancel',
  ].map(a => [a, v.controls.revision]))
  await page.evaluate(() => { window.snapshot.monitor.registration = 'rejected' })
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  await openPage(page, '诊断与版本')
  await expect(tab).toHaveCount(0)
  await expect(box).toHaveCount(0)
})

test('packet check is opt in and remains local through refresh, cancellation and hidden states', async ({ page }, info) => {
  const v = structuredClone(managed)
  v.monitor = { action: 'monitor-stop', registration: 'approved', state: 'running', revision: v.controls.revision }
  const peer = 'd'.repeat(32), other = 'e'.repeat(32)
  v.packet = { devices: [{ key: peer, name: 'studio-pc' }, { key: other, name: 'kitchen-tablet' }], dns: true }
  await page.addInitScript(value => {
    window.actions = []
    window.snapshot = value
    window.go = { main: { Desktop: {
      Inspect: async () => structuredClone(value),
      Control: async (action, revision) => {
        window.actions.push([action, revision])
        if (action === 'packet-cancel') {
          window.finish('cancelled')
          return 'packet-canceling'
        }
        if (window.actions.length > 1) return new Promise(resolve => { window.finish = resolve })
        const end = Date.parse(value.at)
        value.packet.last = value.packet.devices[0].key
        value.packet.result = {
          method: 'icmp4_df_1', status: 'complete', selected: 'direct_ipv4', started: end - 1947, ended: end,
          echoes: [{ bytes: 44, outcome: 'reply', rttUs: 10981 }, { bytes: 1228, outcome: 'timeout' },
            { bytes: 44, outcome: 'reply', rttUs: 12106 }],
          dns: { status: 'resolved', ipv4: 'fake', ipv6: 'missing' },
        }
        return 'packet-complete'
      },
    } } }
  }, v)
  await page.goto('http://desktop.invalid')
  await openPage(page, '诊断与版本')
  const box = page.getByRole('region', { name: '对端体检' })
  const choose = box.getByRole('combobox', { name: '在线设备' })
  const dns = box.getByRole('checkbox')
  const start = box.getByRole('button', { name: '开始体检' })
  await expect(start).toBeDisabled()
  await expect(dns).not.toBeChecked()
  await choose.selectOption(peer)
  await dns.check()
  await choose.selectOption(other)
  await expect(dns).not.toBeChecked()
  await choose.selectOption(peer)
  await dns.check()
  expect(await page.evaluate(() => window.actions)).toEqual([])
  await start.click()
  const result = box.getByRole('group', { name: '本次体检结果' })
  await expect(result).toContainText('10.98 ms')
  await expect(result).toContainText('等待超时')
  await expect(result).toContainText('R13')
  await expect(result).toContainText('R14')
  await expect(dns).not.toBeChecked()
  await expect(page.locator('body')).not.toContainText(peer)
  for (const width of [1080, 730, 350]) {
    await page.setViewportSize({ width, height: 760 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    await page.screenshot({ path: info.outputPath('packet-' + width + '.png'), fullPage: true })
  }
  const download = page.waitForEvent('download')
  await page.getByRole('button', { name: '导出脱敏摘要' }).click()
  const text = await readFile(await (await download).path(), 'utf8')
  for (const field of [peer, 'studio-pc', 'FakeIP', 'icmp4_df_1', '10981', 'R14']) expect(text).not.toContain(field)
  await choose.selectOption(other)
  await expect(result).toHaveCount(0)
  await start.click()
  await box.getByRole('button', { name: '取消体检' }).click()
  await expect(box.getByRole('status')).toContainText('取消')
  await expect(start).toBeEnabled()
  await start.click()
  await expect(box.getByRole('button', { name: '取消体检' })).toBeVisible()
  await openPage(page, '本机概览')
  await expect.poll(() => page.evaluate(() => window.actions)).toEqual([
    'packet:dns:' + peer, 'packet:ip:' + other, 'packet-cancel', 'packet:ip:' + other, 'packet-cancel',
  ].map(x => [x, v.controls.revision]))
  await page.evaluate(() => { window.snapshot.monitor.registration = 'rejected' })
  await openPage(page, '诊断与版本')
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  await expect(box).toHaveCount(0)
})

test('auto decision shows the real vote and excludes a slow but reachable site', async ({ page }, info) => {
  const v = extensionSample()
  const [peer, relay, extra] = ['a', 'b', 'c'].map(c => c.repeat(32))
  v.transport = {
    devices: v.connections.rows.slice(0,3).map(({ slot, name }, i) => ({ slot, name, key: [peer, relay, extra][i], online: true })),
    paths: [{
      mode: 'auto', peer, sent: 0, received: 0, reason: 'checking_relay', updated: Date.parse(v.at) / 1000,
      direct: { sent: 10, replies: 9, loss_pct: 10, rtt_ms: 160, jitter_ms: 48 },
      relays: [
        { id: relay, state: 'ready', quality: { sent: 10, replies: 10, loss_pct: 0, rtt_ms: 30, jitter_ms: 2 } },
        { id: extra, state: 'ready', quality: { sent: 10, replies: 10, loss_pct: 0, rtt_ms: 701, jitter_ms: 125 } },
      ],
      hints: { target: 1, votes: 2, need: 3, wait: 0,
        direct: '1 次超时 · 5 次高延迟 · 4 次大幅波动 · 296.0 分',
        relays: ['达到候选门槛 · 34.0 分 · 连续确认 2/3 轮','往返超 180 ms · 抖动超 30 ms · 951.0 分'] },
    }],
  }
  await page.addInitScript(value => {
    window.log = []
    window.go = { main: { Desktop: {
      Inspect: async () => structuredClone(value),
      Control: async action => { window.log.push(action); return '' },
    } } }
  }, v)
  await page.goto('http://desktop.invalid')
  await openPage(page, '对端连接')
  await page.locator('.path-toggle').click()
  const panel = page.locator('.path-picker')
  await expect(panel.locator('.decision')).toContainText('正在确认中继优势')
  await expect(panel.locator('.voting')).toContainText('连续确认 2/3 轮')
  await expect(panel.locator('.votes .filled')).toHaveCount(2)
  await expect(panel.locator('.selected')).toHaveCount(0)
  await expect(panel.getByText('travel-laptop', {exact:true}).first()).toBeVisible()
  await expect(panel.locator('.path-note').last()).toContainText('往返超 180 ms')
  for (const width of [1080, 670, 350]) {
    await page.setViewportSize({width, height:930})
    await panel.scrollIntoViewIfNeeded()
    expect(await panel.evaluate(el => el.scrollWidth <= el.clientWidth + 1 && Array.from(el.querySelectorAll('.path-note, .path-metrics')).every(r => r.scrollWidth <= r.clientWidth+1))).toBe(true)
    if (width !== 670 && process.env.OBSERVER_DESKTOP_PREVIEW === '1') {
      await panel.screenshot({ path: info.outputPath('choice-' + width + '.png'), animations: 'disabled' })
    }
  }
  await panel.getByText('看懂本轮判断').click()
  await expect(panel.getByText(/直连超时过多/)).toBeVisible()
  await expect(panel.locator('.votes .filled')).toHaveCount(2)
  await expect(panel.getByRole('button', {name:'应用设置'})).toBeDisabled()
  expect(await page.evaluate(() => window.log)).toEqual([])
})

test('remembering a path and prefilling it after restart do not select a route', async ({ page }, info) => {
  const value = extensionSample()
  const [peer, relay] = ['a', 'b'].map(c => c.repeat(32))
  value.transport = {
    devices: value.connections.rows.slice(0,2).map(({ slot, name }, i) => ({ slot, name, key: [peer, relay][i], online: true })),
    presets: { items: [], hidden: 0 },
    paths: [{peer, mode:'auto', reason:'relaying', relay, updated:Date.parse(value.at)/1000, sent:20,received:15,
      direct:{sent:10,replies:9,loss_pct:10,rtt_ms:160,jitter_ms:48},
      relays:[{id:relay,state:'ready',quality:{sent:10,replies:10,loss_pct:0,rtt_ms:30,jitter_ms:2}}],
      hints:{direct:'1 次超时 · 296.0 分',relays:['达到候选门槛 · 34.0 分'],wait:0,target:0,votes:0,need:0},
      delta:{rounds:10,rtt_ms:-130,loss_points:-10,jitter_ms:-46},
    }],
  }
  await page.addInitScript(({value,peer,relay}) => {
    window.log = []
    window.go = {main:{Desktop:{
      Inspect:async () => structuredClone(value),
      Control:async action => {
        window.log.push(action)
        if (action === 'path:save:'+peer) {
          value.transport.presets.items = [{peer,mode:'auto',relays:[relay]}]
          value.transport.paths = []
          return 'path-saved'
        }
        if (action === 'path:clear') {value.transport.presets.items = [];return 'path-cleared'}
        return 'unavailable'
      },
    }}}
  },{value,peer,relay})
  await page.goto('http://desktop.invalid')
  await openPage(page,'对端连接')
  await page.locator('.path-toggle').click()
  const panel=page.locator('.path-picker')
  const button=name=>panel.getByRole('button',{name,exact:true})
  await expect(panel.locator('.delta')).toContainText('↓ 10 个百分点')
  for (const width of [1080, 670, 350]) {
    await page.setViewportSize({width,height:960})
    expect(await panel.evaluate(el=>el.scrollWidth<=el.clientWidth+1)).toBe(true)
    if (process.env.OBSERVER_DESKTOP_PREVIEW === '1') await panel.screenshot({path:info.outputPath('preset-'+width+'.png'),animations:'disabled'})
  }
  await button('保存为预设').click()
  await expect(button('填入预设')).toBeVisible()
  await button('填入预设').click()
  await expect(button('应用设置')).toBeEnabled()
  await expect(button('自动择优')).toHaveAttribute('aria-pressed','true')
  await expect(button('home-nas')).toHaveAttribute('aria-pressed','true')
  expect(await page.evaluate(()=>window.log)).toEqual(['path:save:'+peer])
  await button('撤销编辑').click()
  await button('清除全部预设').click()
  await expect(button('填入预设')).toHaveCount(0)
  expect(await page.evaluate(()=>window.log)).toEqual(['path:save:'+peer,'path:clear'])
})

test('private path editor keeps drafts local, names both routes and restores the native path', async ({ page }) => {
  const v = extensionSample()
  const [peer, relay, extra] = ['a', 'b', 'c'].map(c => c.repeat(32))
  v.transport = {
    devices: v.connections.rows.slice(0,3).map(({ slot, name }, i) => ({ slot, name, key: [peer, relay, extra][i], online: true })),
    paths: [],
  }
  await page.addInitScript(value => {
    window.log = []
    window.go = { main: { Desktop: {
      Inspect: async () => structuredClone(value),
      Control: async (action, revision) => {
        window.log.push([action, revision])
        const [, mode, peer, relay] = action.split(':')
        value.transport.paths = mode === 'off' ? [] : [{ mode, peer, relay, sent: 23, received: 16, reason: 'better_relay',
          updated: Date.parse(value.at) / 1000, direct: { sent: 10, replies: 8, loss_pct: 20, rtt_ms: 180, jitter_ms: 18 },
          relays: [{ id: relay, state: 'ready', quality: { sent: 10, replies: 10, loss_pct: 0, rtt_ms: 30, jitter_ms: 2 } }] }]
        return mode === 'off' ? 'path-native' : 'path-set'
      },
    } } }
  }, v)
  await page.goto('http://desktop.invalid')
  await openPage(page, '对端连接')
  await page.locator('.link-row').first().click()
  await page.getByRole('button', { name: '选择路径', exact: true }).click()
  const panel = page.locator('.path-picker')
  const button = name => panel.getByRole('button', { name, exact: true })
  await expect(panel.getByLabel('连接到')).toHaveValue(peer)
  await button('手动指定').click()
  await button('home-nas').click()
  await button('travel-laptop').click()
  await expect(button('home-nas')).toHaveAttribute('aria-pressed', 'false')
  await button('配合对端').click()
  await button('home-nas').click()
  await expect(panel.getByText('已选 2 / 3')).toBeVisible()
  await button('自动择优').click()
  await button('travel-laptop').click()
  expect(await page.evaluate(() => window.log)).toEqual([])
  await button('应用设置').click()
  await expect(panel.getByRole('status')).toContainText('已保存本次选路设置')
  await expect(page.locator('.toast')).toHaveCount(0)
  await expect(panel.locator('.path-toggle')).toContainText(/经 home-nas\s*studio-pc/)
  await expect(panel.locator('.readings')).toContainText('180 ms')
  await expect(panel.locator('.selected')).toContainText('30 ms')
  await expect(panel.locator('.readings')).toContainText('20%')
  await expect(panel.locator('.details')).toContainText('发 23 / 收 16')
  for (const width of [1080, 740, 455]) {
    await page.setViewportSize({width, height:740})
    expect(await panel.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true)
  }
  await button('默认路径').click()
  await button('恢复默认').click()
  await expect(panel.locator('.readings')).toHaveCount(0)
  expect(await page.evaluate(() => window.log)).toEqual([
    ['path:auto:' + peer + ':' + relay, v.controls.revision],
    ['path:off:' + peer, v.controls.revision],
  ])
  expect(await page.evaluate(() => Object.keys(localStorage).some(k => k.includes('path')))).toBe(false)
  await openPage(page, '帮助')
  await page.getByText('怎样在直连卡顿时自动切到内网中继？').click()
  await expect(page.getByText(/两边都允许同一台已运行 Observer DERP/)).toBeVisible()
})

test('monitor introduction is optional and can never grant consent', async ({ page }) => {
  const current = extensionSample()
  current.monitor = { revision: current.controls.revision, action: 'monitor-start', state: 'stopped',
    registration: 'unknown', configure: true, startup: 'setup' }
  await page.addInitScript(value => {
    window.log = []
    window.go = { main: { Desktop: {
      Inspect: async () => value,
      Control: async (...args) => { window.log.push(args); return 'cancelled' },
    } } }
  }, current)
  await page.goto('http://desktop.invalid')
  const intro = page.getByRole('region', { name: '要同步这台设备的连接统计吗？' })
  await expect(intro).toBeVisible()
  await expect(intro.getByText(/自动查找当前网络的服务器/)).toBeVisible()
  expect(await page.evaluate(() => window.log)).toEqual([])
  await intro.getByRole('button', { name: '开启同步' }).click()
  await expect(page.getByRole('heading', { level: 1, name: '监控同步' })).toBeVisible()
  expect(await page.evaluate(() => window.log)).toEqual([['monitor-start', current.controls.revision]])
  await expect(page.getByText(/开启后会自动查找服务器/)).toBeVisible()
  await openPage(page, '本机概览')
  await intro.getByRole('button', { name: '暂不开启' }).click()
  await expect(intro).toHaveCount(0)
  await page.reload()
  await expect(page.getByRole('heading', { name: '已连接' })).toBeVisible()
  await expect(intro).toHaveCount(0)
  await openPage(page, '监控同步')
  await page.locator('.sync-options summary').click()
  await expect(page.getByRole('button', { name: '手动填写服务器地址' })).toBeVisible()
  await expect(page.getByRole('switch', { name: '打开客户端时自动同步' })).toHaveCount(0)
  expect(await page.evaluate(() => window.log)).toEqual([])
})

test('first start checks once and keeps the address form available on failure', async ({ page }) => {
  const current = extensionSample()
  current.monitor = { revision: current.controls.revision, action: 'monitor-start', state: 'unconfigured',
    registration: 'unknown', configure: true }
  await page.addInitScript(value => {
    window.log = []
    window.go = { main: { Desktop: {
      Inspect: async () => structuredClone(value),
      Control: async (...args) => {
        window.log.push(args)
        if (args[0] === 'monitor-start') return new Promise(resolve => { window.finish = () => resolve('receiver-check') })
        return 'cancelled'
      },
    } } }
  }, current)
  await page.goto('http://desktop.invalid')
  await openPage(page, '监控同步')
  const panel = page.getByRole('region', { name: '监控同步' })
  const start = panel.getByRole('switch', { name: '同步监控数据' })
  const address = panel.getByRole('button', { name: '手动填写服务器地址' })
  await expect(panel).toContainText('自动查找服务器')
  await expect(start).toHaveAttribute('aria-checked', 'false')
  await expect(address).toBeHidden()
  await panel.locator('.sync-options summary').click()
  expect(await page.evaluate(() => window.log)).toEqual([])
  await start.click()
  await expect(page.getByRole('status')).toContainText('正在核对接收端')
  await expect(start).toBeDisabled()
  await expect(address).toBeDisabled()
  await page.evaluate(() => window.finish())
  await expect(page.getByRole('status')).toContainText('未提交申请')
  await expect(address).toBeEnabled()
  await address.click()
  await expect(start).toBeEnabled()
  expect(await page.evaluate(() => window.log)).toEqual([
    ['monitor-start', current.controls.revision], ['monitor-configure', current.controls.revision],
  ])
})

test('approved startup choice and switch reflect only the native state', async ({ page }, info) => {
  const host = extensionSample()
  host.monitor.startup = 'ask'
  await page.addInitScript(value => {
    window.log = []
    window.current = value
    window.reject = true
    window.localStorage.setItem('observer.monitor.intro-dismissed', '1')
    window.go = { main: { Desktop: {
      Inspect: async () => structuredClone(window.current),
      Control: async (...args) => {
        window.log.push(args)
        if (window.reject) return 'cancelled'
        if (args[0] === 'monitor-startup-on') { window.current.monitor.startup = 'on'; return 'startup-on' }
        if (args[0] === 'monitor-startup-off') { window.current.monitor.startup = 'off'; return 'startup-off' }
        return 'unavailable'
      },
    } } }
  }, host)
  await page.goto('http://desktop.invalid')
  // No second decision during installation, on first approval or next launch.
  const ask = page.getByRole('region', { name: '打开客户端时自动采集吗？' })
  await expect(ask).toHaveCount(0)
  expect(await page.evaluate(() => window.log)).toEqual([])
  await openPage(page, '监控同步')
  await page.setViewportSize({ width: 730, height: 630 })
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
  const toggle = page.getByRole('switch', { name: '打开客户端时自动同步' })
  await expect(toggle).toBeHidden()
  await page.locator('.sync-options summary').click()
  await expect(toggle).toHaveAttribute('aria-checked', 'false')
  if (process.env.OBSERVER_STARTUP_PREVIEW === '1') await page.screenshot({ path: info.outputPath('prompt.png'), fullPage: true })
  await toggle.click()
  await expect(page.getByText('操作已取消。')).toBeVisible()
  await expect(toggle).toHaveAttribute('aria-checked', 'false')
  await page.evaluate(() => { window.reject = false })
  await toggle.click()
  await expect(toggle).toHaveAttribute('aria-checked', 'true')
  await expect(page.getByRole('switch', { name: '同步监控数据' })).toBeVisible()
  await page.setViewportSize({ width: 1080, height: 740 })
  if (process.env.OBSERVER_STARTUP_PREVIEW === '1') await page.screenshot({ path: info.outputPath('toggle.png'), fullPage: true, animations: 'disabled' })
  await toggle.click()
  await expect(toggle).toHaveAttribute('aria-checked', 'false')
  await page.getByRole('button', { name: '刷新' }).click()
  await expect(toggle).toHaveAttribute('aria-checked', 'false')
  await expect(page.getByRole('switch', { name: '同步监控数据' })).toBeVisible()
  await openPage(page, '本机概览')
  await expect(ask).toHaveCount(0)
  expect(await page.evaluate(() => window.log)).toEqual(['on', 'on', 'off'].map(v => ['monitor-startup-' + v, host.controls.revision]))
  expect(await page.evaluate(() => Object.keys(localStorage))).toEqual(['observer.monitor.intro-dismissed'])
})

const installExtension = async page => {
  await page.addInitScript(value => {
    window.current = value
    window.placements = []
    window.log = []
    window.held = false
    window.calls = 0
    window.go = { main: { Desktop: {
      Inspect: async () => {
        window.calls++
        if (window.held) await new Promise(resolve => { window.finish = resolve })
        return structuredClone(window.current)
      },
      Directory: async (...args) => {
        window.placements.push(args)
        if (!args[0]) return 'hidden'
        if (window.waitForDirectory) await new Promise(resolve => { window.finishDirectory = resolve })
        return window.directoryResult ?? 'ready'
      },
      Control: async (...args) => {
        window.log.push(args)
        return window.reply ?? 'probe-skipped'
      },
    } } }
  }, extensionSample())
  await page.goto('http://desktop.invalid')
  await openPage(page, '对端连接')
  await expect(page.locator('.link-row')).toHaveCount(4)
}

test('connection navigation stays available while unverified and stale peer details are withheld', async ({ page }, info) => {
  await installExtension(page)
  const nav = page.getByRole('button', { name: '对端连接', exact: true })
  const panel = page.getByRole('region', { name: '本机对端连接' })
  const refresh = () => page.getByRole('button', { name: '刷新', exact: true }).click()
  const verifyHidden = async reason => {
    await refresh()
    await expect(nav).toBeVisible()
    await nav.click()
    await expect(page.getByRole('heading', { level: 1, name: '对端连接' })).toBeFocused()
    await expect(panel).toContainText(reason)
    await expect(panel.locator('.link-row')).toHaveCount(0)
    await expect(panel.getByRole('group', { name: '本机区间收发' })).toHaveCount(0)
    await expect(page.locator('body')).not.toContainText('home-nas')
  }
  await page.evaluate(() => { window.current.network.state = 'Stopped' })
  await verifyHidden('本机 VPN 已停止')
  await page.evaluate(() => { window.current.network.state = 'NeedsLogin' })
  await verifyHidden('请先在本机登录')
  await page.evaluate(() => {
    window.current.network.state = 'Running'
    window.current.service.location = 'separate'
  })
  await verifyHidden('服务位于其他目录')
  await page.evaluate(() => {
    window.current.service.location = 'companion'
    window.current.platform.wintun_signature = 'untrusted'
  })
  await verifyHidden('尚未核实本机驱动')
  await page.evaluate(() => {
    window.current.platform.wintun_signature = 'verified_cached'
    window.current.connections.rows[0].name = 'not-a-label.example.invalid'
  })
  await verifyHidden('未能核实对端明细')
  await expect(panel).not.toContainText('not-a-label.example.invalid')
  await page.setViewportSize({ width: 360, height: 720 })
  await expect(panel.getByRole('button', { name: '查看本机诊断' })).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  if (process.env.OBSERVER_DESKTOP_PREVIEW === '1') {
    await panel.screenshot({ path: info.outputPath('unverified.png'), animations: 'disabled' })
  }
  await panel.getByRole('button', { name: '查看本机诊断' }).click()
  await expect(page.getByRole('heading', { level: 1, name: '诊断与版本' })).toBeFocused()
  await expect(page.locator('.panels')).toBeVisible()
  await openPage(page, '对端连接')
  await page.evaluate(() => { window.current.connections.rows = [] })
  await refresh()
  await expect(panel).toContainText('暂无可核实的近期通信')
  await page.evaluate(value => { window.current = value }, extensionSample())
  await refresh()
  await expect(panel.locator('.link-row')).toHaveCount(4)
  await expect(panel).toContainText('home-nas')
  expect(await page.evaluate(() => window.log)).toEqual([])
})

test('local events open the matching connection inline, even with duplicate names, and expire on refresh', async ({ page }, info) => {
  await installExtension(page)
  const button = name => page.getByRole('button', { name, exact: true })
  const search = page.getByRole('textbox', { name: '搜索连接设备' })
  const events = page.locator('.event-row')
  await page.evaluate(() => {
    const [a,b,c] = window.current.connections.rows
    b.name = a.name
    b.changes = [{ at: '2026-12-01T07:15:33Z', from: 'direct_ipv4', to: 'direct_ipv6' }]
    c.changes = [{ at: '2026-12-01T07:14:27Z', from: 'direct_ipv6', to: 'derp' }]
    c.changes.push({ ...c.changes[0] })
  })
  await button('刷新').click()
  await button('路径事件').click()
  await expect(events).toHaveCount(3)
  await expect(events.locator('strong')).toHaveText(['studio-pc · 1','studio-pc · 2','travel-laptop'])
  await expect(events.locator('.event-kind')).toHaveText(['恢复直连','路径变化','转为中继 ×2'])
  await expect(events.first().locator('.route')).toHaveText(['DERP 中继', 'IPv4 直连'])
  for (const width of [360, 595, 1024]) {
    await page.setViewportSize({ width, height: 740 })
    await expect(events.first()).toBeVisible()
    expect(await events.evaluateAll(list => list.every(r => r.scrollWidth <= r.clientWidth))).toBe(true)
    if (process.env.OBSERVER_PAGES_PREVIEW === '1') {
      await page.screenshot({ path: info.outputPath('local-events-' + width + '.png'), animations: 'disabled' })
    }
  }
  await search.fill('absent')
  await expect(events).toHaveCount(0)
  await expect(page.getByText('符合搜索条件的设备没有近期路径记录。')).toBeVisible()
  await search.fill('STUDIO')
  await expect(events).toHaveCount(2)
  await events.last().press('Enter')
  await expect(button('全部')).toHaveAttribute('aria-pressed', 'true')
  await expect(page.locator('.link-row').nth(1)).toBeFocused()
  await expect(page.locator('.inspection h4')).toHaveText('studio-pc · 2')
  await expect(page.locator('.changes .route')).toHaveText(['IPv4 直连', 'IPv6 直连'])
  await page.evaluate(() => { window.current.connections.rows.reverse() })
  await button('刷新').click()
  await expect(page.locator('.inspection .changes .route')).toHaveText(['IPv4 直连', 'IPv6 直连'])
  await button('路径事件').click()
  await search.fill('')
  await page.evaluate(() => { window.current.at = '2026-12-01T07:31:13Z' })
  await button('刷新').click()
  await expect(page.getByText('本机近期没有可核实的路径切换记录。')).toBeVisible()
  await expect(events).toHaveCount(0)
  expect(await page.evaluate(() => window.log)).toEqual([])
  expect(await page.locator('body').innerText()).not.toMatch(/[A-D]{16}/)
})

test('recent connections open the native directory inline without consuming a control action', async ({ page }) => {
  await installExtension(page)
  const panel = page.getByRole('region', { name: '本机对端连接' })
  const all = panel.getByRole('button', { name: '查看全部设备' })
  await expect(panel.locator('.total')).toHaveText('近期 4')
  await page.getByRole('textbox', { name: '搜索连接设备' }).fill('no-match')
  await expect(panel.locator('.link-row')).toHaveCount(0)
  await all.click()
  await expect(page.locator('[data-page="devices"] .native-directory')).toHaveAttribute('data-state', 'ready')
  const placed = await page.evaluate(() => window.placements.at(-1))
  expect(placed[0]).toBe(extensionSample().controls.revision)
  expect(placed).toHaveLength(7)
  expect(placed.slice(1).every(Number.isInteger)).toBe(true)
  expect(await page.evaluate(() => window.log)).toEqual([])
  await page.evaluate(() => {
    window.current.controls.actions = window.current.controls.actions.filter(action => action !== 'devices')
  })
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  await expect(page.locator('.native-directory')).toHaveCount(0)
  await expect.poll(() => page.evaluate(() => window.placements.at(-1))).toEqual(['', 0, 0, 0, 0, 0, 0])
  await openPage(page, '对端连接')
  await expect(all).toHaveCount(0)
  await expect(panel.locator('.total')).toHaveText('近期 4')
  expect(await page.evaluate(() => window.log.length)).toBe(0)
})

test('device card follows main-window geometry and refresh, and a delayed attach cannot cover the next page', async ({ page }) => {
  await installExtension(page)
  await openPage(page, '网络设备')
  const host = page.locator('.native-directory')
  await expect(host).toHaveAttribute('data-state', 'ready')
  const check = async () => {
    await expect.poll(() => page.evaluate(() => {
      const last = window.placements.at(-1)
      if (!last?.[0]) return false
      const [, x, y, w, h, vw, vh] = last
      const box = document.querySelector('.native-directory').getBoundingClientRect()
      const header = document.querySelector('main > header').getBoundingClientRect()
      return x >= box.left && x < box.left + 1 && y >= header.bottom && y >= box.top && y < box.top + 1 &&
        w >= 290 && h >= 184 && x + w <= box.right && y + h <= box.bottom &&
        x + w <= innerWidth && y + h <= innerHeight && innerWidth === vw && innerHeight === vh
    })).toBe(true)
  }
  await check()
  const count = await page.evaluate(() => window.placements.length)
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await expect.poll(() => page.evaluate(() => window.placements.length)).toBeGreaterThan(count)
  await expect(host).toHaveAttribute('data-state', 'ready')
  await check()
  const before = await host.boundingBox()
  await page.getByRole('button', { name: '折叠侧边栏' }).click()
  await check()
  expect((await host.boundingBox()).width).toBeGreaterThan(before.width)
  for (const [width, height] of [[730, 600], [360, 720], [1180, 825]]) {
    await page.setViewportSize({ width, height })
    await check()
  }
  await page.evaluate(() => {
    window.waitForDirectory = true
    window.current.controls.revision = 'B'.repeat(26)
    window.card = document.querySelector('.native-directory')
  })
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  await expect.poll(() => page.evaluate(() => typeof window.finishDirectory)).toBe('function')
  expect(await page.evaluate(() => window.card === document.querySelector('.native-directory'))).toBe(true)
  await openPage(page, '帮助')
  await page.evaluate(() => { window.waitForDirectory = false; window.finishDirectory() })
  await expect.poll(() => page.evaluate(() => window.placements.at(-1))).toEqual(['', 0, 0, 0, 0, 0, 0])
  await expect(host).toHaveCount(0)
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(await page.evaluate(() => [window.log, window.placements.every(p => p.length === 7 &&
    ['', 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', 'B'.repeat(26)].includes(p[0]) && p.slice(1).every(Number.isInteger))])).toEqual([[], true])
})

test('an unavailable device surface stays in place with a safe retry and no modal fallback', async ({ page }) => {
  await installExtension(page)
  await page.evaluate(() => { window.directoryResult = 'untrusted-host-detail' })
  await openPage(page, '网络设备')
  await expect(page.locator('.native-directory')).toHaveAttribute('data-state', 'unavailable')
  await expect(page.locator('body')).not.toContainText('untrusted-host-detail')
  await page.evaluate(() => { window.directoryResult = 'ready'; window.current.controls.revision = 'C'.repeat(26) })
  await page.getByRole('button', { name: '重新检查' }).click()
  await expect(page.locator('.native-directory')).toHaveAttribute('data-state', 'ready')
  expect(await page.evaluate(() => window.log)).toEqual([])
})

test('recent connections use measured paths, visible counters and a collapsible rail without exporting peer labels', async ({ page }) => {
  await installExtension(page)
  const rows = page.locator('.link-row')
  const button = name => page.getByRole('button', { name, exact: true })
  await expect(rows.nth(0)).toContainText('102 KiB/s')
  await expect(rows.nth(0)).toContainText('IPv4 直连')
  await expect(rows.nth(1)).toContainText('IPv6 直连')
  await expect(rows.nth(2)).toContainText('DERP 中继')
  await expect(rows.nth(2)).toContainText('0 B/s')
  await expect(rows.nth(3)).toContainText('离线')
  await expect(rows.nth(3)).not.toContainText('0 B/s')
  await openPage(page, '本机概览')
  await expect(page.locator('.paths .legend b')).toHaveText(['1', '1', '0', '0', '1'])
  const shot = async name => {
    if (process.env.OBSERVER_DESKTOP_PREVIEW === '1') await page.screenshot({ path: resolve('../../build/desktop-connections/' + name + '.png'), animations:'disabled' })
  }
  await shot('home')
  await button('折叠侧边栏').click()
  await expect(button('展开侧边栏')).toHaveAttribute('aria-expanded', 'false')
  await expect(button('网络设备')).toBeVisible()
  await openPage(page, '对端连接')
  await rows.first().click()
  await expect(page.locator('.transfer')).toHaveCount(2)
  await expect(page.locator('.transfer').last()).toContainText('1000 B')
  await expect(page.locator('.changes time')).toHaveText('15:16:12')
  await expect(page.locator('.changes .route')).toHaveText(['DERP 中继', 'IPv4 直连'])
  await expect(page.locator('.inspection')).toContainText('发送 2,184 包')
  await page.locator('.inspection').scrollIntoViewIfNeeded()
  await expect(page.locator('.inspection')).toBeInViewport({ratio:0.99})
  await shot('expanded')
  await button('文件与共享').click()
  await expect(page.getByRole('region', { name: '文件与共享' })).toBeInViewport()
  await shot('sharing')
  await button('本机概览').click()
  await button('展开侧边栏').click()
  await openPage(page, '对端连接')
  for (const [width, height] of [[730, 600], [580, 720], [360, 740], [1080, 770]]) {
    await page.setViewportSize({ width, height })
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    await shot('narrow-' + width)
    if (width === 730) {
      await button('展开侧边栏').click()
      await expect(button('折叠侧边栏')).toBeVisible()
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    }
  }
  await button('有收发').click()
  await expect(rows).toHaveCount(2)
  await button('活跃').click()
  await expect(rows).toHaveCount(3)
  await page.getByRole('textbox', { name: '搜索连接设备' }).fill('NAS')
  await expect(rows).toHaveCount(1)
  await expect(rows).toContainText('home-nas')
  await button('清空搜索').click()
  await button('全部').click()
  const download = page.waitForEvent('download')
  await button('导出脱敏摘要').click()
  const report = await readFile(await (await download).path(), 'utf8')
  expect(report).toContain('DERP 中继　1')
  expect(report).not.toMatch(/studio-pc|home-nas|travel-laptop|lab-tablet|NaN|undefined|9911296|[A-Z]{26}/)
  await page.evaluate(() => { window.current.connections.rows[0].name = 'private.example.invalid' })
  await button('刷新').click()
  await expect(rows).toHaveCount(0)
  await expect(page.locator('body')).not.toContainText('private.example.invalid')
})

test('local traffic shows interval bytes and packets per peer, independent of monitoring, search and row expansion', async ({ page }, info) => {
  await installExtension(page)
  const totals = page.getByRole('group', { name: '本机区间收发' })
  const first = page.locator('.link-row').first()
  const refresh = () => page.getByRole('button', { name: '刷新', exact: true }).click()
  await expect(totals).toContainText('已计入 3 / 4 个对端')
  await expect(totals.locator('.pair strong')).toHaveText('—')
  await expect(first.locator('.pair [aria-hidden]')).toHaveText('2184 / 7825 包')
  await expect(first.locator('.pair .sr-only')).toHaveText('发送 2,184 包，接收 7,825 包')
  await expect(first.locator('.up')).toContainText('3 MiB')
  await expect(first.locator('.up')).toContainText('102 KiB/s')
  await expect(page.locator('.inspection')).toHaveCount(0)
  await page.evaluate(() => {
    delete window.current.monitor
    const v = window.current.connections
    const [a, b, c] = v.rows
    v.seconds = 30
    a.delta = { sent: 1331, received: 2048 }
    a.transfers = [{ path: 'direct_ipv4', bytes: a.delta }]
    a.packets = { sent: 17, received: 17 }
    b.delta = { sent: 2048, received: 0 }
    b.transfers = [{ path: 'direct_ipv6', bytes: b.delta }]
    b.packets = { sent: 4, received: 0 }
    c.packets = { sent: 0, received: 0 }
  })
  await refresh()
  await expect(page.locator('.period')).toContainText('最近 30 秒')
  await expect(first.locator('.up')).toContainText('1.3 KiB')
  await expect(first.locator('.down')).toContainText('2 KiB')
  await expect(first.locator('.pair [aria-hidden]')).toHaveText('17 / 17 包')
  await expect(totals.locator('.up strong')).toHaveText('3.3 KiB')
  await expect(totals.locator('.down strong')).toHaveText('2 KiB')
  await expect(totals.locator('.pair strong')).toHaveText('21 / 17 包')
  await expect(page.locator('.link-row').nth(2).locator('.pair [aria-hidden]')).toHaveText('0 / 0 包')
  await expect(page.locator('.link-row').last().locator('.pair [aria-hidden]')).toHaveText('—')
  await openPage(page, '本机概览')
  await expect(page.locator('.traffic-summary strong')).toHaveText(['3.3 KiB', '2 KiB'])
  await expect(page.locator('.traffic-summary small')).toHaveText(['21 包', '17 包'])
  await expect(page.locator('.traffic-summary')).toContainText('已计入 3 / 4 个对端')
  await page.getByRole('button', { name: '对端连接', exact: true }).click()
  for (const width of [1080, 830, 730, 580, 360, 320]) {
    await page.setViewportSize({ width, height: 800 })
    const panel = page.getByRole('region', { name: '本机对端连接' })
    expect(await panel.evaluate(el => [el, ...el.querySelectorAll('.interval,.entries,.link-row,.volume,.pair')]
      .every(item => item.scrollWidth <= item.clientWidth + 1))).toBe(true)
    if (process.env.OBSERVER_DESKTOP_PREVIEW === '1' && [1080, 360].includes(width)) {
      await panel.screenshot({ path: info.outputPath('traffic-' + width + '.png'), animations: 'disabled' })
    }
  }
  await page.getByRole('textbox', { name: '搜索连接设备' }).fill('studio')
  await expect(page.locator('.link-row')).toHaveCount(1)
  await expect(totals.locator('.pair strong')).toHaveText('21 / 17 包')
  await page.evaluate(() => {
    const v = window.current.connections
    delete v.seconds
    for (const row of v.rows) {
      delete row.transfers
      delete row.delta
      delete row.packets
    }
  })
  await refresh()
  await expect(totals).toContainText('等待连续计数')
  await expect(totals).not.toContainText('0 B')
  await expect(first.locator('.pair [aria-hidden]')).toHaveText('—')
  await expect(first).not.toContainText('17 / 17')
  expect(await page.evaluate(() => window.log)).toEqual([])
})

test('automatic inspection holds the expanded row, focus, brightness and scroll position without replaying a click', async ({ page }) => {
  await page.clock.install({ time: new Date('2026-12-01T00:00:00Z') })
  await page.clock.pauseAt(new Date('2026-12-01T00:01:00Z'))
  await installExtension(page)
  await page.locator('.link-row').first().click()
  const search = page.getByRole('textbox', { name: '搜索连接设备' })
  await search.fill('studio')
  await page.evaluate(() => {
    window.held = true
    window.scrollTo(0, 110)
    window.first = document.querySelector('.link-row')
  })
  const snapshot = () => page.evaluate(() => ({
    focused: document.activeElement === document.querySelector('.search input'),
    row: document.querySelector('.link-row') === window.first, scroll: scrollY,
    state: [...document.querySelectorAll('main button')].map(b => [b.textContent, b.disabled, b.offsetTop, getComputedStyle(b).opacity]),
  }))
  const previous = await snapshot()
  await page.clock.runFor(30100)
  await expect.poll(() => page.evaluate(() => window.calls)).toBe(2)
  expect(await snapshot()).toEqual(previous)
  await page.evaluate(() => {
    window.current.connections.rows[0].bytes.sent += 1048576
    window.finish()
  })
  await expect(page.locator('.inspection')).toContainText('106 MiB')
  expect(await snapshot()).toEqual(previous)
  await page.clock.runFor(30000)
  await page.getByRole('button', { name: '查看全部设备' }).click()
  await expect(page.locator('[data-page="devices"]')).toBeVisible()
  await expect(page.locator('.toast')).toHaveCount(0)
  await page.evaluate(() => { window.current.connections.rows = []; window.finish() })
  await openPage(page, '对端连接')
  await expect(page.locator('.link-row')).toHaveCount(0)
  expect(await page.evaluate(() => window.log)).toEqual([])
})

test('explicit file, share, account and measurement controls use only a local operation and the active revision', async ({ page }) => {
  await installExtension(page)
  const commands = [
    ['选择测量对端', 'monitor-probe', 'probe-skipped', '继续被动采集'],
    ['选择测量对端', 'monitor-probe', 'probe-picker', '无法打开测量设备列表'],
    ['发送文件', 'file-send', 'drop-empty', '同账号'],
    ['接收文件', 'file-receive', 'file-exists', '未覆盖'],
    ['查看共享', 'drive-list', 'drive-empty', '还没有共享目录'],
    ['新建共享', 'drive-share', 'drive-exists', '已存在'],
    ['启动已有共享', 'drive-start', 'drive-enabled', '取决于网络策略'],
    ['停止本窗口共享', 'drive-stop', 'drive-stopped', '仍保留'],
    ['移除共享', 'drive-unshare', 'drive-removed', '本地文件保留'],
    ['切换账号', 'account-switch', 'profile-busy', '未切换账号'],
  ]
  for (const [label, command, reply, message] of commands) {
    await openPage(page, command.startsWith('monitor-') ? '监控同步' : command === 'account-switch' ? 'VPN 设置' : '文件与共享')
    await page.evaluate(v => { window.reply = v }, reply)
    await page.getByRole('button', { name: label, exact: true }).click()
    await expect(page.getByRole('status')).toContainText(message)
    await expect(page.getByRole('button', { name: '刷新' })).toBeEnabled()
    expect(await page.evaluate(() => window.log.at(-1))).toEqual([command, extensionSample().controls.revision])
    await page.getByRole('button', { name: '关闭提示' }).click()
  }
  expect(await page.evaluate(() => window.log.length)).toBe(commands.length)
})

test('overview distinguishes current relay, historical selection and private version receipt', async ({ page }, info) => {
  await installExtension(page)
  const refresh = () => page.getByRole('button', { name: '刷新', exact: true }).click()
  await page.evaluate(() => {
    const { connections, monitor, at, versions } = window.current
    versions.desktop = '24e'
    monitor.serverVersion = 'v1.8.2-beta.7'
    const [a, b, c] = connections.rows
    a.changes[0].fromRelay = 'lab/1b'
    a.timeline = [{ ago: 0, at, states: ['derp', 'direct_ipv4'], relays: ['lab/1b', ''], switches: 1 }]
    b.path = 'peer_relay'
    b.relayName = 'test-hop'
    c.relayName = 'lab/2c'
    for (const row of [a, b, c]) row.passive = { intervals: 1, positions: 4000, missing: 3, loss_percent: 0.075, limited: false,
      paths: [{ path: row === b ? 'peer_relay' : 'direct_ipv4', count: 6, p50_ms: 10.5, p95_ms: 14.9, p99_ms: 14.9, jitter_ms: 1.2 }] }
  })
  await refresh()
  await openPage(page, '本机概览')
  const home = page.getByRole('region', { name: '本机连接质量' })
  const badges = home.locator('.passive-peer .route')
  await expect(badges).toHaveText(['IPv4 直连', '设备中继 · test-hop', 'DERP 中继 · lab/2c'])
  await expect(home).not.toContainText('lab/1b')
  await expect(badges.last()).toHaveAttribute('title', '当前路径 · DERP 中继 · lab/2c')
  await expect(home.locator('.sample-path')).toHaveText(['样本来自 直连 IPv4'])
  for (const width of [1080, 730, 500]) {
    await page.setViewportSize({ width, height: 740 })
    await expect.poll(() => home.evaluate(e => e.scrollWidth <= e.clientWidth && document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
    await home.screenshot({ path: info.outputPath('relays-' + width + '.png'), animations: 'disabled' })
  }
  const longName = 'zone'.repeat(4) + '/' + 'a'.repeat(63)
  await page.evaluate(name => { window.current.connections.rows[2].relayName = name }, longName)
  await refresh()
  await expect(badges.last()).toContainText(longName)
  await expect.poll(() => home.evaluate(e => e.scrollWidth <= e.clientWidth && document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
  await page.evaluate(() => { window.current.connections.rows[2].relayName = 'lab/2c' })
  await refresh()
  await expect(badges.last()).toContainText('lab/2c')
  await page.setViewportSize({ width: 1080, height: 740 })
  await home.getByRole('button', { name:'全部连接' }).click()
  const search = page.getByRole('textbox', { name: '搜索连接设备' })
  await search.fill('LAB/2c')
  await expect(page.locator('.link-row')).toHaveCount(1)
  await expect(page.locator('.link-row')).toContainText('travel-laptop')
  await search.fill('lab/1b')
  await expect(page.locator('.link-row')).toHaveCount(0)
  await search.clear()
  const row = page.locator('.link-row').filter({hasText:'studio-pc'})
  await expect(row.locator('.route')).toHaveText('IPv4 直连')
  await expect(page.locator('.link-row').filter({hasText:'travel-laptop'})).toContainText('lab/2c')
  await row.click()
  await expect(page.locator('.changes')).toContainText('lab/1b')
  await expect(page.locator('.minute-info')).toContainText('DERP 中继 · lab/1b → IPv4 直连')
  await openPage(page, '诊断与版本')
  await expect(page.locator('dt').filter({hasText:'桌面版本'}).locator('..')).toContainText('24e')
  await expect(page.locator('dt').filter({hasText:'服务端版本'}).locator('..')).toContainText('v1.8.2-beta.7')
  await openPage(page, '监控同步')
  await expect(page.locator('.receipt-strip')).toContainText('v1.8.2-beta.7')
  await page.evaluate(() => {
    delete window.current.monitor.serverVersion
    delete window.current.connections.rows[2].relayName
  })
  await refresh()
  await expect(page.locator('.receipt-strip')).toContainText('回执未提供')
  await openPage(page, '本机概览')
  await expect(badges.last()).toHaveAttribute('title', '当前路径 · DERP 中继 · 中继名称未确认')
  await expect(home).not.toContainText('lab/2c')
  expect(await page.evaluate(() => window.log)).toEqual([])
})

test('passive quality needs no collector or probe and clears on the next empty interval', async ({ page }, info) => {
  await installExtension(page)
  await openPage(page, '本机概览')
  const home = page.getByRole('region', { name: '本机连接质量' })
  const refresh = () => page.getByRole('button', { name: '刷新', exact: true }).click()
  await page.evaluate(() => {
    delete window.current.monitor
    const [a, b] = window.current.connections.rows
    a.passive = { intervals: 1, positions: 4000, missing: 3, loss_percent: 0.075, limited: false,
      paths: [{ path: 'direct_ipv4', count: 6, p50_ms: 10.5, p95_ms: 14.9, p99_ms: 14.9, jitter_ms: 1.2 }] }
    b.passive = { intervals: 1, positions: 61, missing: 0, loss_percent: 0, limited: false, paths: [] }
  })
  await refresh()
  await expect(home.locator('.passive-peer')).toHaveCount(2)
  await expect(home.locator('.passive-peer').first()).toContainText('10.5 ms')
  await expect(home.locator('.passive-peer').first()).toContainText('0.08%')
  await expect(home.locator('.passive-peer').last()).toContainText('心跳 RTT —')
  await expect(home.locator('.passive-peer').last()).toContainText('0%')
  await expect(home.getByRole('button', { name: '选择测量对端' })).toHaveCount(0)
  await home.screenshot({ path: info.outputPath('passive-home.png'), animations: 'disabled' })
  await home.getByRole('button', { name: '全部连接' }).click()
  const row = page.locator('.link-row').filter({ hasText: 'studio-pc' })
  await expect(row).toContainText('入站估算丢包')
  await expect(row).toContainText('抖动 1.2 ms')
  await row.click()
  await expect(page.locator('.passive-detail')).toContainText('缺口 3 / 4,000')
  await expect(page.locator('.passive-detail')).toContainText('P95 14.9 ms')
  for (const width of [1080, 730, 500]) {
    await page.setViewportSize({ width, height: 700 })
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
    await page.locator('.entries article').first().screenshot({ path: info.outputPath('passive-row-' + width + '.png'), animations: 'disabled' })
  }
  await page.evaluate(() => { for (const r of window.current.connections.rows) delete r.passive })
  await refresh()
  await expect(page.locator('.passive-metrics')).toHaveCount(0)
  expect(await page.evaluate(() => window.log)).toEqual([])
})

test('link health follows only an approved measurement ordinal from overview to peer and back', async ({ page }) => {
  await installExtension(page)
  const button = name => page.getByRole('button', { name, exact: true })
  const refresh = () => button('刷新').click()
  const home = page.getByRole('region', { name: '本机连接质量' })
  const shot = async name => {
    if (process.env.OBSERVER_QUALITY_PREVIEW === '1') {
      await page.screenshot({ path: resolve('../../build/quality24/' + name + '.png'), fullPage: true, animations: 'disabled' })
    }
  }
  await openPage(page, '本机概览')
  await expect(home).toContainText('探测丢包率')
  await expect(home).not.toContainText('%')
  await shot('passive')
  await page.setViewportSize({ width: 730, height: 600 })
  await shot('passive-730')
  await home.getByRole('button', { name: '路径事件 1 台' }).click()
  await expect(button('路径事件')).toHaveAttribute('aria-pressed', 'true')
  await expect(page.locator('.event-row')).toHaveCount(1)
  await page.setViewportSize({ width: 1080, height: 770 })
  await openPage(page, '本机概览')
  await home.getByRole('button', { name: '选择测量对端' }).click()
  await expect(page.getByRole('status')).toContainText('继续被动采集')
  await page.evaluate(() => {
    const m = window.current.monitor, v = window.current.connections
    Object.assign(m, { probing: true, canProbe: false, canPassive: true, paired: true })
    v.measuring = v.rows[0].name
    v.secondMeasuring = v.rows[2].name
    v.rows[0].measurement = 1
    v.rows[2].measurement = 2
  })
  await refresh()
  await expect(home.getByText(/等待本轮 ICMP/)).toHaveCount(2)
  await expect(home).not.toContainText('%')
  // A minute per observation. Two simulated offline readings, then a relay
  // and a return to a direct path. No user network or local service involved.
  for (let minute = 1; minute <= 14; minute++) {
    await page.evaluate(i => {
      const d = window.current
      d.at = new Date(Date.parse(d.at) + 60000).toISOString()
      const row = d.connections.rows[0]
      if (i === 1) d.connections.rows[3].lastSend = d.at
      row.online = row.active = i !== 4 && i !== 5
      row.path = !row.online ? 'unknown' : i >= 6 && i < 10 ? 'derp' : 'direct_ipv4'
      d.network.active = row.online ? 3 : 2
      d.network.paths.direct4 = row.path === 'direct_ipv4' ? 1 : 0
      d.network.paths.derp = row.path === 'derp' ? 2 : 1
      d.network.online = row.online ? 12 : 11
      d.network.offline = row.online ? 5 : 6
      d.connections.rows[1].active = i < 7 || i > 9
      d.connections.rows[1].path = d.connections.rows[1].active ? 'direct_ipv6' : 'unknown'
      if (!d.connections.rows[1].active) {
        d.network.active--
        d.network.paths.direct6 = 0
      } else d.network.paths.direct6 = 1
    }, minute)
    await refresh()
  }
  await page.evaluate(() => {
    const d = window.current
    const at = min => new Date(Date.parse(d.at) - min * 60000).toISOString()
    const [desk, nas, laptop] = d.connections.rows
    desk.changes = [{ at: at(4), from: 'derp', to: 'direct_ipv4' }]
    desk.transfers = [{ path: 'direct_ipv4', bytes: desk.delta }]
    desk.lastSend = at(.03)
    desk.handshake = at(.5)
    nas.handshake = at(1)
    laptop.handshake = at(2)
    nas.packets = { sent: 10972, received: 53926 }
    laptop.packets = { sent: 0, received: 0 }
    d.monitor.receipt = at(.1)
    const series = (values, offset) => values.map((rttMs, i) => ({
      at: at(50 - i * 10 + offset), ...(rttMs ? { outcome: 'received', rttMs } : { outcome: 'timeout' }),
    }))
    d.monitor.samples = series([21, 19, 24, 0, 18, 21], 0)
    d.monitor.secondSamples = series([74, 72, 76, 73, 0, 0], 5)
  })
  await refresh()
  const readings = home.locator('.quality-reading')
  await expect(readings).toHaveCount(2)
  await expect(readings.first()).toContainText('16.7%')
  await expect(readings.first()).toContainText('1/6 超时')
  await expect(readings.first()).toContainText('4 ms')
  await expect(readings.last()).toContainText('33.3%')
  await expect(readings.last()).toContainText('连续 2 次超时')
  await expect(readings.last()).toContainText('在线 · DERP 中继')
  await shot('overview')
  await home.getByRole('button', { name: '上下线 1 台' }).click()
  await expect(button('上下线')).toHaveAttribute('aria-pressed', 'true')
  await expect(page.locator('.status-event')).toHaveCount(2)
  await openPage(page, '本机概览')
  await button('查看测量趋势').click()
  await expect(page.locator('.echo')).toHaveCount(2)
  await openPage(page, '对端连接')
  const rows = page.locator('.link-row')
  await expect(rows.first().locator('.quality-line')).toContainText('1/6 超时')
  await expect(rows.nth(1).locator('.quality-line')).toHaveCount(0)
  await expect(rows.nth(2).locator('.quality-line')).toContainText('2/6 超时')
  await expect(rows.first().locator('.trail i')).toHaveCount(15)
  await expect(rows.first().locator('.trail .offline')).toHaveCount(2)
  await expect(rows.first().locator('.trail .relay')).toHaveCount(4)
  await expect(rows.nth(1).locator('.trail .idle')).toHaveCount(3)
  await shot('connections')
  await button('上下线').click()
  const events = page.getByRole('group', { name: '本机近期上下线记录' })
  await expect(events.getByRole('button')).toHaveCount(2)
  await expect(events.getByRole('button').first()).toContainText('重新上线')
  await expect(events.getByRole('button').last()).toContainText('转为离线')
  await events.getByRole('button').last().click()
  await expect(rows.first()).toBeFocused()
  await expect(page.locator('.inspection')).toContainText('P95 24 ms')
  await expect(page.locator('.inspection')).toContainText('回包 5 次，超时 1 次')
  await rows.first().click()
  for (const width of [930, 720, 580, 360, 1080]) {
    await page.setViewportSize({ width, height: 770 })
    expect(await page.evaluate(() => [document.documentElement, ...document.querySelectorAll('.state-line, .quality-line, .link-row')]
      .every(el => el.scrollWidth <= el.clientWidth + 1))).toBe(true)
    if (width === 360) await shot('compact')
    await openPage(page, '本机概览')
    expect(await home.evaluate(el => [el, ...el.querySelectorAll('.quality-reading')].every(v => v.scrollWidth <= v.clientWidth + 1))).toBe(true)
    await openPage(page, '对端连接')
  }
  await page.evaluate(() => {
    const rows = window.current.connections.rows
    rows[1].name = rows[0].name
    rows.reverse()
  })
  await refresh()
  await expect(rows.last().locator('.quality-line')).toContainText('16.7%')
  await expect(rows.nth(2).locator('.quality-line')).toHaveCount(0)
  await page.evaluate(() => { window.current.connections.rows.pop() })
  await refresh()
  await expect(page.locator('.quality-reading')).toContainText('未匹配近期连接')
  await expect(rows.last().locator('.quality-line')).toHaveCount(0)
  await page.evaluate(() => { window.current.monitor.registration = 'rejected' })
  await refresh()
  await expect(page.locator('.quality-reading,.quality-line')).toHaveCount(0)
  expect(await page.evaluate(() => window.log)).toEqual([['monitor-probe', extensionSample().controls.revision]])
})

test('tray history reopens under fresh handles and distinguishes first, restored and unproven selection', async ({ page }, info) => {
  await installExtension(page)
  const button = name => page.getByRole('button', { name, exact: true })
  const rows = page.locator('.link-row')
  const strip = rows.first().locator('.trail')
  const panel = page.getByRole('region', { name: '本机对端连接' })
  const shot = async name => {
    if (process.env.OBSERVER_DESKTOP_PREVIEW === '1') {
      await panel.screenshot({ path: info.outputPath(name + '.png'), animations: 'disabled' })
    }
  }
  await page.evaluate(() => {
    Object.defineProperty(document, 'hidden', { configurable: true, value: true })
    document.dispatchEvent(new Event('visibilitychange'))
  })
  await expect(rows).toHaveCount(0)
  await expect(page.locator('body')).not.toContainText('studio-pc')
  await page.evaluate(() => {
    const d = window.current
    d.at = '2026-12-01T07:23:00Z'
    const at = seconds => new Date(Date.parse(d.at) - seconds * 1000).toISOString()
    const [a, b, c, last] = d.connections.rows
    a.slot = 'EEEEEEEEEEEEEEEE'
    a.changes = [
      { at: at(68), from: 'derp', to: 'direct_ipv4', direct: 'restored' },
      { at: at(83), from: 'direct_ipv4', to: 'derp' },
      { at: at(400), from: 'derp', to: 'direct_ipv4', direct: 'first' },
    ]
    a.timeline = Array.from({ length: 15 }, (_, ago) => ({
      ago, at: at(ago * 60), switches: ago === 1 ? 2 : ago === 6 ? 1 : 0,
      states: ago === 1 ? ['direct_ipv4','derp','direct_ipv4'] : ago === 6 ? ['derp','direct_ipv4']
        : ago > 8 ? ['idle'] : ago > 6 ? ['derp'] : ['direct_ipv4'],
    })).filter(m => m.ago !== 10)
    b.changes = [{ at: at(36), from: 'unknown', to: 'direct_ipv6', direct: 'first' }]
    b.timeline = [{ ago: 0, at: at(0), states: ['direct_ipv6'], switches: 0 }]
    c.changes = [
      { at: at(10), from: 'direct_ipv4', to: 'derp' },
      { at: at(20), from: 'derp', to: 'direct_ipv4' },
    ]
    c.timeline = [{ ago: 0, at: at(0), states: ['derp','direct_ipv4','derp'], switches: 2 }]
    last.timeline = [{ ago: 0, at: at(0), states: ['offline'], switches: 0 }]
    last.presence = [{ at: at(12), online: false }]
    // The verified 30-second interval now starts at the last tray read,
    // not when the old window handle was last visible.
    d.connections.seconds = 30
    delete document.hidden
    document.dispatchEvent(new Event('visibilitychange'))
  })
  await expect(rows).toHaveCount(4)
  await expect(panel.locator('.period')).toContainText('收发统计 · 最近 30 秒')
  await expect(panel.locator('.interval')).toContainText('已计入 3 / 4 个对端')
  await expect(rows.first().locator('.route')).toHaveText('IPv4 直连')
  await expect(rows.last()).toContainText('转为离线')
  await expect(strip.locator('i')).toHaveCount(15)
  await expect(strip.locator('.missing')).toHaveCount(1)
  await expect(strip.locator('.switched')).toHaveCount(2)
  await expect(strip.locator('i').nth(13)).toHaveAttribute('title', /2 次切换 · IPv4 直连 → DERP 中继 → IPv4 直连/)
  expect(await strip.locator('i').nth(13).locator('span').evaluateAll(list => list.map(e => e.dataset.tone)))
    .toEqual(['direct', 'relay', 'direct'])
  await expect(strip).toHaveAccessibleName(/路径切换 2/)
  await expect(rows.first().locator('.switch-count')).toHaveText('3 次切换')
  await shot('minutes')
  await button('活跃').click()
  await strip.locator('i').nth(13).click()
  await expect(button('活跃')).toHaveAttribute('aria-pressed', 'true')
  await expect(page.locator('.minute-info')).toContainText('2 次切换 · IPv4 直连 → DERP 中继 → IPv4 直连')
  await rows.first().click()
  await button('路径事件').click()
  const events = page.locator('.event-row')
  await expect(events.locator('.event-kind')).toHaveText(['转为中继','转为直连','首次建立直连','恢复直连','转为中继','首次建立直连'])
  await expect(events.nth(2).locator('.route')).toHaveText(['IPv6 直连'])
  await expect(events.last().locator('.route')).toHaveText(['DERP 中继', 'IPv4 直连'])
  await shot('events')
  await events.last().press('Enter')
  await expect(rows.first()).toBeFocused()
  const minutes = page.getByRole('group', { name: /左右键逐格查看/ }).getByRole('button')
  await expect(minutes).toHaveCount(15)
  await expect(minutes.nth(8)).toHaveAttribute('aria-pressed', 'true')
  await expect(page.locator('.minute-info')).toContainText('DERP 中继 → IPv4 直连')
  await minutes.nth(13).click()
  await expect(page.locator('.minute-info')).toContainText('2 次切换 · IPv4 直连 → DERP 中继 → IPv4 直连')
  await shot('details')
  await minutes.nth(13).press('ArrowRight')
  await expect(minutes.last()).toBeFocused()
  await expect(minutes.last()).toHaveAttribute('aria-pressed', 'true')
  await minutes.last().press('Home')
  await expect(minutes.first()).toBeFocused()
  await minutes.nth(4).click()
  await expect(page.locator('.minute-info')).toContainText('无记录')
  for (const width of [1080, 820, 730, 580, 360]) {
    await page.setViewportSize({ width, height: 770 })
    expect(await page.evaluate(() => [document.documentElement, ...document.querySelectorAll('.link-row,.trail,.minutes,.minute-info,.state-line,.inspection')]
      .every(el => el.scrollWidth <= el.clientWidth + 1))).toBe(true)
  }
  await button('刷新').click()
  await expect(strip.locator('.switched')).toHaveCount(2)
  await page.evaluate(() => {
    const v = window.current.connections
    const a = v.rows[0]
    a.timeline = [a.timeline[0]]
    delete a.changes
    delete v.seconds
    for (const r of v.rows) {
      delete r.delta
      delete r.packets
      delete r.transfers
    }
  })
  await button('刷新').click()
  await expect(panel.locator('.period')).toContainText('收发统计等待连续采样')
  await expect(strip.locator('.missing')).toHaveCount(14)
  await expect(page.locator('.inspection .changes')).toHaveCount(0)
  expect(await page.evaluate(() => window.log)).toEqual([])
})

test('legacy link health discards window history on hide or unverified views and never triggers probes', async ({ page }) => {
  await installExtension(page)
  const refresh = () => page.getByRole('button', { name: '刷新', exact: true }).click()
  const row = page.locator('.link-row').first()
  const change = async () => {
    await page.evaluate(() => {
      const d = window.current
      d.at = new Date(Date.parse(d.at) + 60000).toISOString()
      d.connections.rows[0].online = !d.connections.rows[0].online
    })
    await refresh()
  }
  await change()
  await expect(row).toContainText('转为离线')
  await page.evaluate(() => {
    Object.defineProperty(document, 'hidden', { configurable: true, value: true })
    document.dispatchEvent(new Event('visibilitychange'))
  })
  await expect(row).toHaveCount(0)
  await page.evaluate(() => {
    delete document.hidden
    document.dispatchEvent(new Event('visibilitychange'))
  })
  await expect(row.locator('.trail i.missing')).toHaveCount(14)
  await expect(row).not.toContainText('转为离线')
  await change()
  await expect(row).toContainText('重新上线')
  await page.evaluate(() => { window.current.service.location = 'separate' })
  await refresh()
  await expect(row).toHaveCount(0)
  await page.evaluate(() => { window.current.service.location = 'companion' })
  await refresh()
  await expect(row.locator('.trail i.missing')).toHaveCount(14)
  await expect(row).not.toContainText('重新上线')
  expect(await page.evaluate(() => window.log)).toEqual([])
})

test('full 128-peer window keeps a long named, measured peer isolated through filter, refresh and removal', async ({ page }) => {
  await installExtension(page)
  const refresh = () => page.getByRole('button', { name: '刷新', exact: true }).click()
  const name = 'last-' + 'z'.repeat(58)
  await page.evaluate(label => {
    const d = window.current
    d.connections = { measured: false, more: 3, measuring: label, rows: Array.from({ length: 128 }, (_, i) => ({
      slot: 'A'.repeat(14) + String.fromCharCode(65 + Math.floor(i / 16), 65 + i % 16),
      online: true, active: true, path: 'derp',
      ...(i === 127 ? { name: label, measurement: 1 } : { name: 'peer-' + i }),
    })) }
    Object.assign(d.network, { peers: 131, active: 131, online: 131, offline: 0, expired: 0,
      paths: { direct4: 0, direct6: 0, peerRelay: 0, derp: 131, unknown: 0 } })
    Object.assign(d.monitor, { canProbe: false, probing: true, canPassive: true,
      samples: [{ at: d.at, outcome: 'timeout' }] })
  }, name)
  await refresh()
  const rows = page.locator('.link-row')
  await expect(rows).toHaveCount(128)
  await expect(page.locator('.trail i')).toHaveCount(128 * 15)
  await expect(rows.last()).toContainText('100%')
  await expect(rows.last().locator('.quality-line')).not.toContainText('0 ms')
  const search = page.getByRole('textbox', { name: '搜索连接设备' })
  await search.fill('last-')
  await expect(rows).toHaveCount(1)
  await rows.click()
  await expect(page.locator('.inspection h4')).toHaveText(name)
  await page.evaluate(() => {
    window.current.connections.rows.reverse()
    window.current.at = '2026-12-01T07:17:03Z'
  })
  await refresh()
  await expect(rows).toHaveAttribute('aria-expanded', 'true')
  await expect(rows.locator('.trail')).toHaveAccessibleName(/中继 2/)
  await page.setViewportSize({ width: 360, height: 740 })
  await expect(rows.locator('.quality-line')).toContainText('1/1 超时')
  await expect(page.locator('.inspection')).toContainText('抖动至少需要两次回包')
  await openPage(page, '本机概览')
  const summary = page.getByRole('region', { name: '本机连接质量' })
  await expect(summary).toContainText(name)
  await expect(summary).toContainText('100%')
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  await page.evaluate(() => {
    const v = window.current.connections
    v.rows[0] = { ...v.rows[1], name: v.measuring, slot: 'ZZZZZZZZZZZZZZZZ' }
  })
  await refresh()
  await expect(summary).toContainText('未匹配近期连接')
  await openPage(page, '对端连接')
  await expect(rows.first()).toContainText('暂无测量结果')
  await expect(rows.locator('.quality-line')).toHaveCount(0)
  expect(await page.evaluate(() => window.log)).toEqual([])
})

test('local echo history uses recent, scoped ICMP results and never confuses skipped checks with loss', async ({ page }) => {
  await installExtension(page)
  await openPage(page, '监控同步')
  const refresh = page.getByRole('button', { name: '刷新', exact: true })
  const results = page.getByRole('region', { name: '本机 ICMP 测量结果' })
  await expect(results).toHaveCount(0)
  await page.evaluate(() => {
    window.current.connections.measuring = 'home-nas'
    Object.assign(window.current.monitor, { probing:true, canProbe:false, canPassive:true })
  })
  await refresh.click()
  await expect(page.getByText(/正在低频测量 home-nas/)).toContainText('等待本机 ICMP 结果')
  await expect(results).toHaveCount(0)
  await page.evaluate(() => {
    window.current.monitor.samples = [
      { at: '2026-12-01T06:26:05Z', outcome: 'unavailable' },
      { at: '2026-12-01T06:31:11Z', outcome: 'canceled' },
    ]
  })
  await refresh.click()
  await expect(results).toContainText('暂无有效样本')
  await expect(results).not.toContainText('%')
  await page.evaluate(() => {
    window.current.monitor.samples.push(...[15.2,16.6,0,18.2,16.3,15.3,17.1,15.8,18.4].map((ms,i) => ({
      at:new Date(Date.parse('2026-12-01T06:36:19Z')+i*300000).toISOString(),
      ...(ms?{outcome:'received',rttMs:ms}:{outcome:'timeout'}),
    })))
  })
  await refresh.click()
  await page.getByRole('button', { name: '监控同步', exact: true }).click()
  await expect(results).toContainText('18.4 ms')
  await expect(results).toContainText('11.1%')
  await expect(results).toContainText('有效探测 9 次')
  await expect(results).toContainText('回包 8')
  await results.locator('summary').click()
  await expect(results.locator('li')).toHaveCount(11)
  await expect(results.locator('li').nth(6)).toContainText('超时')
  await expect(results.locator('li').nth(6)).not.toContainText('ms')
  if (process.env.OBSERVER_DESKTOP_PREVIEW === '1') await page.screenshot({ path:resolve('../../build/desktop-connections/echo.png'), animations:'disabled' })
  for (const width of [740,570,360,1000]) {
    await page.setViewportSize({width,height:722})
    await expect(results.locator('summary span').first()).toBeVisible()
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  }
  await refresh.click()
  await expect(results.locator('li').last()).toBeVisible()
  await page.evaluate(() => { window.current.monitor.state='paused' })
  await refresh.click()
  await expect(results).toHaveCount(0)
  await expect(page.getByText(/正在低频测量/)).toHaveCount(0)
})

test('explicit pair separates measured peers and trends without any extra command', async ({page}) => {
  await installExtension(page)
  await openPage(page,'监控同步')
  const refresh = page.getByRole('button',{name:'刷新', exact:true})
  await page.evaluate(() => {
    window.current.connections.measuring='studio'
    window.reply='pair-skipped'
    Object.assign(window.current.monitor,{ probing:true, canProbe:false, canPair:true, canPassive:true,
      samples:[{at:'2026-12-01T06:56:00Z',outcome:'received',rttMs:12},{at:'2026-12-01T07:06:00Z',outcome:'received',rttMs:20}] })
  })
  await refresh.click()
  const pair = page.getByRole('button',{name:'添加第二台设备'})
  await pair.click()
  await expect(page.getByRole('status')).toContainText('保留原有测量')
  await page.evaluate(()=>{
    window.current.connections.secondMeasuring='office'
    Object.assign(window.current.monitor,{paired:true,canPair:false,secondSamples:[
      {at:'2026-12-01T06:56:00Z',outcome:'timeout'}, {at:'2026-12-01T07:06:00Z',outcome:'canceled'},
    ]})
  })
  await refresh.click()
  await expect(pair).toHaveCount(0)
  const first = page.getByRole('region',{name:'studio · 本机 ICMP 测量结果'})
  const second = page.getByRole('region',{name:'office · 本机 ICMP 测量结果'})
  await expect(first).toContainText('P50 12 ms')
  await expect(first).toContainText('P95 20 ms')
  await expect(first).toContainText('抖动 8 ms')
  await expect(first.locator('.level')).toHaveCount(2)
  await expect(second.locator('.level')).toHaveCount(0)
  await expect(second).toContainText('100%')
  await expect(second).toContainText('无有效回应')
  await first.getByRole('button',{name:'抖动'}).click()
  await expect(first.locator('.level')).toHaveCount(1)
  await second.getByRole('button',{name:'探测丢包率'}).click()
  await expect(second.locator('.level')).toHaveCount(1)
  await expect(second.getByRole('slider')).toHaveAttribute('aria-valuetext', /超时 1 \/ 1/)
  await second.getByRole('slider').press('Home')
  await expect(second.getByRole('slider')).toHaveAttribute('aria-valuetext',/无有效请求/)
  if (process.env.OBSERVER_PAGES_PREVIEW==='1') {
    await page.setViewportSize({width:1080,height:1520})
    await second.getByRole('slider').press('End')
    await page.mouse.move(2,2)
    await page.locator('.monitor').screenshot({path:resolve('../../build/inline-23d/paired.png'),animations:'disabled'})
  }
  for (const width of [740,540,360,1080]) {
    await page.setViewportSize({width,height:740})
    await expect.poll(()=>page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true)
  }
  await page.evaluate(()=>{window.current.monitor.registration='rejected'})
  await refresh.click()
  await expect(first).toHaveCount(0)
  await expect(second).toHaveCount(0)
  expect(await page.evaluate(()=>window.log)).toEqual([['monitor-pair',extensionSample().controls.revision]])
})

test('same display name keeps the appropriate expanded link across ranking changes and resets with a new owner', async ({ page }) => {
  await installExtension(page)
  const refresh = page.getByRole('button', { name: '刷新', exact: true })
  await page.evaluate(() => { window.current.connections.rows[1].name = 'studio-pc' })
  await refresh.click()
  const rows = page.locator('.link-row')
  await expect(rows.nth(0)).toContainText('studio-pc · 1')
  await expect(rows.nth(1)).toContainText('studio-pc · 2')
  await rows.first().click()
  await expect(page.locator('.inspection')).toContainText('105 MiB')
  await page.evaluate(() => { window.current.connections.rows.reverse() })
  await refresh.click()
  await expect(rows.nth(0)).toHaveAttribute('aria-expanded', 'true')
  await expect(rows.nth(0)).toContainText('IPv4 直连')
  await expect(page.locator('.inspection')).toContainText('105 MiB')
  await page.evaluate(() => { window.current.connections.rows.forEach((row,i) => row.slot=String.fromCharCode(75+i).repeat(16)) })
  await refresh.click()
  await expect(page.locator('.inspection')).toHaveCount(0)
  await expect(rows.first()).toContainText('lab-tablet')
})

test('independent pages isolate controls, help and device presence with a folded or expanded rail', async ({ page }, info) => {
  await page.setViewportSize({ width: 1080, height: 770 })
  await installExtension(page)
  const pages = [
    ['本机概览', 'overview', '.network'],
    ['对端连接', 'connections', '.connections'],
    ['网络设备', 'devices', '.device-summary'],
    ['监控同步', 'monitor', '.monitor'],
    ['文件与共享', 'files', '.tools'],
    ['VPN 设置', 'settings', '.preferences'],
    ['诊断与版本', 'diagnostics', '.panels'],
    ['帮助', 'help', '.help-topics'],
  ]
  const content = page.locator('main [data-page]')
  const preview = async (width, key) => {
    if (process.env.OBSERVER_PAGES_PREVIEW === '1') {
      await page.screenshot({ path: info.outputPath(key + '-' + width + '.png'), animations: 'disabled' })
    }
  }
  for (const [width, height] of [[1080, 770], [730, 600], [360, 720]]) {
    await page.setViewportSize({ width, height })
    for (const [label, key, selector] of pages) {
      await openPage(page, label)
      await expect(content).toHaveAttribute('data-page', key)
      await expect(content.locator(pages.map(p => p[2]).join(','))).toHaveCount(1)
      await expect(content.locator(selector)).toBeVisible()
      await expect(page.getByRole('heading', { level: 1 })).toBeFocused()
      expect(await page.evaluate(() => scrollY)).toBe(0)
      for (const name of ['关闭窗口与退出', '如何判读检查结果']) {
        await expect(page.getByText(name, { exact: true })).toHaveCount(key === 'help' ? 1 : 0)
      }
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
      if (key === 'devices') await expect(content.locator('.presence strong')).toHaveText(['12', '5', '1'])
      if (key !== 'connections') await expect(content).not.toContainText('home-nas')
      if (key === 'overview') await expect(content.locator('.traffic-summary small')).toHaveText(['— 包', '— 包'])
      if (width >= 730 && ['overview', 'settings'].includes(key)) {
        expect(await content.locator('button').evaluateAll(buttons => buttons.every(b => b.getBoundingClientRect().bottom <= innerHeight))).toBe(true)
      }
      await preview(width, key)
    }
  }
  expect(await page.evaluate(() => [window.calls, window.log])).toEqual([1, []])
  await openPage(page, '网络设备')
  const directory = page.locator('.native-directory')
  await expect(directory).toHaveAttribute('data-state', 'ready')
  expect(await page.evaluate(() => window.placements.at(-1)[0])).toBe('ABCDEFGHIJKLMNOPQRSTUVWXYZ')
  expect(await page.evaluate(() => window.log)).toEqual([])
  await expect(page.getByRole('button', { name: '打开设备清单' })).toHaveCount(0)
  await page.evaluate(() => {
    window.current.network.online++
    window.current.controls.actions = window.current.controls.actions.filter(action => action !== 'devices')
  })
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  await expect(directory).toHaveCount(0)
  await expect(content.locator('.presence strong')).toHaveText(['—', '—', '—'])
  await page.getByRole('button', { name: '查看近期通信和路径' }).click()
  await expect(content).toHaveAttribute('data-page', 'connections')
})

test('overview shortcuts only navigate, while unverified pages stay read-only', async ({ page }) => {
  await installExtension(page)
  for (const [label, title] of [['可见对端', '网络设备'], ['活跃对端', '对端连接'], ['密钥过期', '网络设备']]) {
    await openPage(page, '本机概览')
    await page.locator('.metrics').getByRole('button', { name: new RegExp(label) }).click()
    await expect(page.getByRole('heading', { level: 1 })).toHaveText(title)
  }
  await page.evaluate(() => {
    delete window.current.controls
    delete window.current.monitor
  })
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  await expect(page.getByRole('button', { name: '打开设备清单' })).toHaveCount(0)
  for (const name of ['监控同步', 'VPN 设置', '文件与共享']) {
    await openPage(page, name)
    await expect(page.locator('.unavailable')).toContainText('只读')
    await expect(page.locator('[data-page] button')).toHaveCount(1)
    await expect(page.getByRole('button', { name: '查看本机诊断' })).toBeVisible()
  }
  await openPage(page, '帮助')
  await expect(page.locator('.tray-info')).toContainText('暂未核实无人值守')
  await expect(page.locator('.tray-info')).not.toContainText('官方托盘菜单选 Exit')
  expect(await page.evaluate(() => window.log)).toEqual([])
})

test('page state survives polling, without a stale view or a second command', async ({ page }) => {
  await page.clock.install()
  await page.clock.pauseAt(new Date(Date.now() + 60000))
  await installExtension(page)
  await openPage(page, '帮助')
  const topic = page.locator('.help-topics details').last()
  await topic.locator('summary').click()
  await page.evaluate(() => { window.current.tray = false })
  await page.clock.runFor(30100)
  await expect(page.locator('.tray-info')).toContainText('暂未检测到托盘')
  await expect(topic).toHaveJSProperty('open', true)
  await expect(topic.locator('summary')).toBeFocused()
  await openPage(page, '对端连接')
  const search = page.getByRole('textbox', { name: '搜索连接设备' })
  await search.fill('studio')
  await page.clock.runFor(30100)
  await expect(search).toHaveValue('studio')
  await expect(search).toBeFocused()
  await expect(page.locator('.link-row')).toHaveCount(1)
  await openPage(page, '帮助')
  await expect(search).toHaveCount(0)
  await expect(page.locator('body')).not.toContainText('studio-pc')
  expect(await page.evaluate(() => [window.calls, window.log])).toEqual([3, []])
})
