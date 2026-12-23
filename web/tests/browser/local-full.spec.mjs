import { randomBytes } from 'node:crypto'
import { writeFile } from 'node:fs/promises'
import { expect, test } from '@playwright/test'

const origin = process.env.OBSERVER_TEST_ORIGIN
const target = process.env.OBSERVER_TEST_FINGERPRINT
if (!/^http:\/\/observer\.test:\d+$/.test(origin) || !target) throw new Error('Isolated fixture required')

test('local Full installation is explicit, one-use and separate from VPN sign-in', async ({ page }, info) => {
  const button = name => page.getByRole('button', { name, exact: true })
  const full = page.locator('.local-full')
  const admin = randomBytes(24).toString('hex')
  const errors = []
  const writes = []
  page.on('pageerror', error => errors.push(error.message))
  page.on('request', r => {
    if (!r.url().startsWith(origin + '/')) errors.push('unexpected host')
    if (r.url().endsWith('/local-full') && r.method() === 'POST') writes.push(Object.keys(r.postDataJSON()).sort())
  })
  const capture = async (name, width) => {
    await page.setViewportSize({ width, height: 940 })
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBe(0)
    await page.screenshot({ path: info.outputPath(name + '.png'), fullPage: true, animations: 'disabled' })
  }
  await page.goto(origin)
  await expect(page.locator('.fingerprint code')).toBeVisible()
  await writeFile(target, await page.locator('.fingerprint code').innerText(), { flag: 'wx' })
  await page.getByLabel('用户名').fill('operator')
  await page.getByLabel('密码', { exact: true }).fill(admin)
  await page.getByLabel('确认密码').fill(admin)
  await button('创建账户并进入').click()
  await page.locator('nav a[href="#settings"]').click()
  await expect(full).toContainText('需要本机授权')
  await button('在本机安装 Full').click()
  const commands = full.getByRole('textbox', { name: '本机终端命令' })
  await expect(commands).toHaveValue('sh ./install-server.sh --allow-web-full')
  const exportLink = full.getByRole('link', { name: '下载命令文本' })
  await expect(exportLink).toHaveAttribute('download', 'observer-local-full.txt')
  expect(decodeURIComponent((await exportLink.getAttribute('href')).split(',')[1])).toEqual(await commands.inputValue() + '\n')
  await capture('authorize-narrow', 320)
  await button('重新检查').click()
  await expect(full).toContainText('已获本机授权')
  await capture('ready', 1440)
  await button('在本机安装 Full').click()
  await button('取消').click()
  expect(writes).toEqual([])
  await button('在本机安装 Full').click()
  await expect(button('确认安装')).toBeDisabled()
  await capture('confirm', 390)
  await page.getByLabel('面板管理员密码').fill(admin)
  await button('确认安装').click()
  await expect(full).toContainText('正在安装')
  await expect(full).toContainText('已检测到 Full')
  await expect(page.locator('.receiver-mode')).toContainText('独立节点')
  await expect(commands).toHaveValue('systemctl start observer-tailscaled.service\ntailnet-observer login')
  await expect(button('在本机安装 Full')).toHaveCount(0)
  await expect(page.locator('.local-full input')).toHaveValue('')
  expect(writes).toEqual([['current_password', 'offer']])
  expect(await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]))).not.toContain(admin)
  await page.getByLabel('界面语言').selectOption('en')
  await expect(full).toContainText('Full detected')
  await capture('prepared-en', 320)
  expect(await full.innerText()).not.toMatch(/[\u4e00-\u9fff]/)
  expect(errors).toEqual([])
})
