// The template comes from the trusted main checkout. Only validated public
// delivery names may become links. Never interpolate tag bodies, raw logs,
// arbitrary changelog content, signed URLs or a registry credential.
import { readFileSync } from 'node:fs'
import { strict as assert } from 'node:assert'

const template = new URL('../../.github/release-template.md', import.meta.url)
const metadata = ['RELEASE_MANIFEST.txt', 'RELEASE_MANIFEST.txt.sig', 'SHA256SUMS']

function label(name) {
  if (name.endsWith('_linux_amd64.tar.gz')) return 'Linux amd64'
  if (name.endsWith('_linux_arm64.tar.gz')) return 'Linux arm64'
  if (name.endsWith('_windows_amd64.zip')) return 'Windows x64'
  if (name.endsWith('.exe')) return 'Windows x64 · EXE'
  if (name.endsWith('.msi')) return 'Windows x64 · MSI'
  if (name.endsWith('.apk')) return 'arm64-v8a · APK'
  return name
}

export function releasePage(target, manifest, beta, milestone) {
  if (!manifest) return null
  const { repository, tag, date } = target
  assert.match(repository, /^[\w.-]+\/[\w.-]+$/)
  const base = 'https://github.com/' + repository
  const names = new Set([...metadata, ...manifest.files.map(file => file.name)])
  const linked = new Set()
  function download(name, text = label(name)) {
    assert.ok(names.has(name), 'Missing signed release asset')
    linked.add(name)
    return '[' + text + '](' + base + '/releases/download/' + tag + '/' + name + ')'
  }
  const advice = []
  if ([...names].some(n => n.includes('_linux_'))) {
    advice.push('Linux 下运行 `uname -m`。`x86_64` 对应 **amd64**，`aarch64` 对应 **arm64**。')
  }
  if ([...names].some(n => n.startsWith('observer-agent-lite_'))) {
    advice.push('希望保留现有 VPN 客户端时，展开下方的 **Lite**。')
  }
  const images = names.has('IMAGES.json')
    ? 'Docker 根据主机自动选择 Linux amd64 或 arm64。默认 Compose 启用两个产品镜像，observer-server 提供接收端和 Full，observer-derp 提供私有中继、Manager 和 Runner。\n\n' +
      download('IMAGES.json', '镜像清单与摘要') + ' · [按用途选择 Compose 配置](' +
      base + '/blob/' + tag + '/deploy/docker/README.md)'
    : '本次未提供容器镜像。'
  const guides = [
    download('COMPATIBILITY.md', '支持范围'), download('UPGRADE.md', '升级与回退'), download('CHANGELOG.md', '完整变更'),
  ]
  const page = readFileSync(template, 'utf8').replaceAll('\r\n', '\n').replace(/<!--[^]*?-->\n*/g, '')
    .replaceAll('<tag>', tag).replace('{{date}}', date)
    .replace('{{channel}}', beta ? 'Beta · 预发布' : milestone ? '里程碑 · 0.x' : 'Stable · 正式版')
    .replace('{{changes}}', '[中文变更](' + base + '/blob/' + tag + '/docs/zh-CN/CHANGELOG.md) · [English](' + base + '/blob/' + tag + '/CHANGELOG.md)')
    .replace('{{platformAdvice}}', advice.join('\n\n'))
    .replace('{{containers}}', images).replace('{{guides}}', guides.join(' · '))
  const advanced = []
  let optional = false
  let start = -1
  let entries = 0
  const rows = []
  for (const line of page.split('\n')) {
    if (line === '<details>') {
      optional = true
      start = rows.length
      entries = 0
    }
    if (line === '</details>' && start !== -1) {
      const empty = !entries
      if (empty) rows.length = start
      start = -1
      optional = false
      if (empty) continue
    }
    if (!line.startsWith('|') || !line.includes('`')) {
      rows.push(line)
      continue
    }
    const columns = line.split('|')
    const patterns = [...columns[2].matchAll(/`([^`]+)`/g)].map(m => m[1])
    const files = patterns.flatMap(p => p.includes('<arch>') ? ['amd64', 'arm64'].map(a => p.replace('<arch>', a)) : [p])
      .filter(name => names.has(name))
    if (optional && (!files.length || files.every(n => linked.has(n)) && files[0].endsWith('.msi'))) continue
    const product = columns[1].match(/^ \*\*(.+)\*\* $/)
    if (optional && product) advanced.push(product[1])
    if (!files.length && patterns[0].endsWith('.exe') && names.has('Observer-Setup-' + tag + '-x64.msi')) {
      files.push('Observer-Setup-' + tag + '-x64.msi')
      columns[3] = ' 仅提供干净安装，当前无迁移向导 '
    }
    if (!files.length) columns[3] = ' — '
    columns[2] = ' ' + (files.map(name => download(name)).join(' · ') || '本次未提供') + ' '
    rows.push(columns.join('|'))
    entries++
  }
  assert.deepEqual(linked, names, 'Release template missed a signed file')
  return rows.join('\n').replace('{{advanced}}', advanced.join('、')).replace(/\n{3,}/g, '\n\n')
}
