import { randomBytes } from 'node:crypto'
import { writeFile } from 'node:fs/promises'
import { expect, test } from '@playwright/test'

const origin = process.env.OBSERVER_TEST_ORIGIN
const target = process.env.OBSERVER_TEST_FINGERPRINT
if (!/^http:\/\/observer\.test:\d+$/.test(origin) || !target) throw new Error('Isolated fixture required')

test('receiver collects locally only after approval and can revoke each mode', async ({ page }, info) => {
  const admin = randomBytes(24).toString('hex')
  const panel = page.locator('.host-collector')
  const errors = []
  const writes = []
  page.on('pageerror', error => errors.push(error.message))
  page.on('request', r => {
    if (!r.url().startsWith(origin + '/')) errors.push('external request')
    if (r.url().endsWith('/host-collector') && r.method() === 'POST') writes.push(Object.keys(r.postDataJSON()).sort())
  })
  await page.goto(origin)
  await expect(page.locator('.fingerprint code')).toBeVisible()
  await writeFile(target, await page.locator('.fingerprint code').innerText(), { flag: 'wx' })
  await page.getByLabel('用户名').fill('operator')
  await page.getByLabel('密码', { exact: true }).fill(admin)
  await page.getByLabel('确认密码').fill(admin)
  await page.getByRole('button', { name: '创建账户并进入' }).click()
  await page.locator('nav a[href="#settings"]').click()
  const click = name => panel.getByRole('button', { name, exact: true }).click()
  await expect(panel).toContainText('尚未开启')
  await click('开启本机采集')
  await click('取消')
  expect(writes).toEqual([])
  for (const mode of ['Full', 'Lite']) {
    await page.setViewportSize({ width: mode === 'Full' ? 1366 : 320, height: 940 })
    await click(mode)
    await click('开启本机采集')
    await expect(panel.locator('dialog')).toContainText(mode)
    await panel.getByLabel('面板管理员密码').fill(admin)
    await click('确认开启')
    await expect(panel).toContainText('已收到本机样本', { timeout: 18000 })
    await expect(panel).toContainText('最近采集')
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBe(0)
    await page.screenshot({ path: info.outputPath(mode + '.png'), fullPage: true, animations: 'disabled' })
    await page.reload()
    await expect(panel).toContainText('已收到本机样本')
    await expect(panel).toContainText(mode)
    if (mode === 'Full') {
      await page.locator('.overview-map').count().then(n => expect(n).toBe(0))
      await page.evaluate(() => { location.hash = '' })
      const usage = page.locator('.traffic-usage')
      await expect(usage).toBeVisible()
      await usage.getByRole('button', {name:'混合链路'}).click()
      await expect(usage.locator('.usage-line').filter({hasText:'receiver-demo'})).toContainText('混合链路')
      await usage.getByRole('button', {name:'业务链路'}).click()
      await expect(usage.locator('.usage-line').filter({hasText:'receiver-demo'})).toHaveCount(0)
      await usage.locator('summary').click()
      await expect(usage).toContainText('暂无已确认的私网上报')
      await page.screenshot({ path: info.outputPath('usage.png'), fullPage:true, animations:'disabled' })
      await page.locator('nav a[href="#settings"]').click()
      await expect(panel).toContainText('已收到本机样本')
    }
    await click('撤销本机采集')
    await click('确认撤销')
    await expect(panel).toContainText('尚未开启')
  }
  await page.getByLabel('界面语言').selectOption('en')
  await expect(panel).toContainText('Enable local collection')
  expect(await panel.innerText()).not.toMatch(/[\u4e00-\u9fff]/)
  expect(writes).toEqual([['current_password', 'mode'], ['current_password', 'mode']])
  expect(await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]))).not.toContain(admin)
  expect(errors).toEqual([])
})
