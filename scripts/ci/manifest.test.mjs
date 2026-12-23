import test from 'node:test'
import { strict as assert } from 'node:assert'
import { generateKeyPairSync, sign } from 'node:crypto'
import { linkSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { ids, p0 } from './acceptance.mjs'
import {
  candidate, canonical, hash, products, publicationDocs, readEvidence,
  sums, validateManifest, verifyManifest,
} from './manifest.mjs'
import { plan } from './release.mjs'
import { bytes, context, imageIndex, results, scratch } from './fixtures.mjs'

const tag = 'v1.2.3'
const target = { ...context, tag, channel: 'stable', date: '2026-03-20', ciSHA256: hash(bytes()) }
const proofs = () => Object.fromEntries(ids.map(id => [id, p0.includes(id) ? hash('fixture-' + id) : null]))
const keypair = generateKeyPairSync('ed25519')
const publicKey = keypair.publicKey.export({ type: 'spki', format: 'pem' })
const signBytes = data => sign(null, data, keypair.privateKey)
const content = (name, version = tag) => name === 'RELEASE_PUBLIC_KEY.pem' ? publicKey
  : name === 'IMAGES.json' ? canonical(imageIndex(version)) : 'synthetic file ' + name + '\n'

function make(tgt = target) {
  const names = [...publicationDocs, ...products(tgt.tag)].sort()
  const files = names.map(name => ({ name, bytes: Buffer.byteLength(content(name, tgt.tag)), sha256: hash(content(name, tgt.tag)) }))
  return {
    schema: 'observer-release-v1', tag: tgt.tag, repository: tgt.repository, commit: tgt.commit,
    ciSHA256: tgt.ciSHA256, acceptance: proofs(), files, sumsSHA256: hash(sums(files)),
  }
}

function signed(m = make()) {
  const manifest = Buffer.from(canonical(m))
  return { manifest, signature: signBytes(manifest), publicKey, checksums: Buffer.from(sums(m.files)) }
}

test('the download template and release guide cover the entire allowed inventory', () => {
  const guide = readFileSync(new URL('../../docs/RELEASING.md', import.meta.url), 'utf8')
  const template = readFileSync(new URL('../../.github/release-template.md', import.meta.url), 'utf8')
  for (const file of publicationDocs) assert.ok(guide.includes('`' + file + '`'), file)
  for (const release of [tag, 'v0.8.0-beta.1']) {
    const filenames = [...template.matchAll(/`([^`\n]+<tag>[^`\n]+|IMAGES\.json)`/g)]
      .flatMap(([, file]) => file.includes('<arch>') ? ['amd64', 'arm64'].map(a => file.replace('<arch>', a)) : file)
      .map(file => file.replace('<tag>', release))
    assert.deepEqual(filenames.sort(), products(release).sort())
  }
})

test('signed inventory counts the supplied products once, excluding metadata, sources and image indexes', () => {
  function subset(tgt, keep) {
    const m = make(tgt)
    m.files = m.files.filter(f => publicationDocs.includes(f.name) || keep(f.name))
    m.sumsSHA256 = hash(sums(m.files))
    return plan(tgt, bytes(), signed(m)).signedInventory
  }
  const ga = { linux: 14, windows: 4, android: 1, documents: 11, sources: 1, imageIndexes: 1, products: 19, total: 32 }
  for (const suffix of ['.exe', '.msi']) assert.deepEqual(subset(target, n => !n.endsWith(suffix)), ga)
  assert.deepEqual(subset(target, () => true), { ...ga, windows: 5, products: 20, total: 33 })
  for (const tgt of [
    { ...target, tag: 'v0.7.1' }, { ...target, tag: 'v1.2.3-beta.1', channel: 'beta' },
  ]) {
    assert.deepEqual(subset(tgt, n => n === 'observer-server_' + tgt.tag + '_linux_arm64.tar.gz'), {
      linux: 1, windows: 0, android: 0, documents: 11, sources: 0, imageIndexes: 0, products: 1, total: 12,
    })
  }
})

test('release notes put four common choices first, separating signed advanced and verification downloads', () => {
  const { releaseNotesMarkdown: md } = plan(target, bytes(), signed())
  const [quick, advanced, verification] = md.split('<details>')
  assert.deepEqual([...quick.matchAll(/^\| \*\*(.+?)\*\* \|/gm)].map(m => m[1]),
    ['Windows Full', 'Linux Full', 'Android', 'Observer Server'])
  assert.match(quick, /Linux amd64/)
  assert.match(quick, /Linux arm64/)
  assert.match(quick, /Windows x64 · EXE/)
  assert.match(quick, /arm64-v8a · APK/)
  assert.doesNotMatch(quick, /\.msi\)|observer-derp-|observer-cli_|observer-agent-lite_/)
  for (const text of ['Windows x64 · MSI', 'observer-derp-manager_', 'observer-derp-runner_', 'observer-cli_', 'mihomo-observer_', 'observer-agent-lite_']) {
    assert.ok(advanced.includes(text), text)
  }
  for (const text of ['SHA256SUMS', 'RELEASE_MANIFEST.txt.sig', 'IMAGES.json', 'gpl-source-']) assert.ok(verification.includes(text))
  assert.doesNotMatch(md, /<tag>|<arch>|\{\{|<!--|[`]{3}/)
  const href = 'https://github.com/' + target.repository + '/releases/download/' + tag + '/'
  const downloads = [...md.matchAll(/\]\(([^)]+)\)/g)].map(m => m[1]).filter(x => x.startsWith(href))
  assert.deepEqual(new Set(downloads.map(x => x.slice(href.length))),
    new Set([...make().files.map(f => f.name), 'RELEASE_MANIFEST.txt', 'RELEASE_MANIFEST.txt.sig', 'SHA256SUMS']))
})

test('a partial Beta draft never links unverified builds or sends a migration user to an MSI', () => {
  const tgt = { ...target, channel: 'beta', tag: 'v0.8.0-beta.3' }
  assert.equal(plan(tgt, bytes()).releaseNotesMarkdown, null)
  for (const suffix of ['-x64.msi', '_linux_arm64.tar.gz']) {
    const m = make(tgt)
    const file = suffix.includes('msi') ? 'Observer-Setup-' + tgt.tag + suffix : 'observer-server_' + tgt.tag + suffix
    m.files = m.files.filter(f => f.name === file || publicationDocs.includes(f.name))
    m.sumsSHA256 = hash(sums(m.files))
    const md = plan(tgt, bytes(), signed(m)).releaseNotesMarkdown
    assert.ok(md.includes('/releases/download/' + tgt.tag + '/' + file + ')'))
    assert.doesNotMatch(md, /\.exe\)|_linux_amd64|\.apk\)|IMAGES.json|支持全新安装或迁移|高级下载|\*\*Lite\*\*/)
    assert.equal(md.split('本次未提供 |').length - 1, 3)
    if (file.endsWith('.msi')) {
      assert.match(md, /仅提供干净安装/)
      assert.equal(md.split(file).length - 1, 1)
    }
  }
})

test('the advanced heading and architecture tips reflect only this Beta inventory', () => {
  const tgt = { ...target, channel: 'beta', tag: 'v0.8.0-beta.3' }
  const m = make(tgt)
  m.files = m.files.filter(f => publicationDocs.includes(f.name) || f.name.startsWith('observer-agent-lite_') && f.name.endsWith('.zip'))
  m.sumsSHA256 = hash(sums(m.files))
  const md = plan(tgt, bytes(), signed(m)).releaseNotesMarkdown
  assert.match(md, /高级下载 · Lite<\/strong>/)
  assert.match(md, /\*\*Lite\*\*/)
  assert.doesNotMatch(md, /MSI|Mihomo|DERP|CLI|uname -m|\{\{/)
})

test('stable plan requires signed P0 evidence and does not publish or claim physical verification', () => {
  const e = signed()
  const preview = plan(target, bytes(), e)
  assert.equal(preview.publishes, false)
  assert.equal(preview.payloadBytesCheckedInCI, false)
  assert.equal(preview.release.prerelease, false)
  assert.equal(preview.release.make_latest, 'true')
  assert.equal(preview.signedManifestSHA256, hash(e.manifest))
  assert.deepEqual(preview.pendingP0, [])
  for (const id of p0) {
    const m = make()
    m.acceptance[id] = null
    assert.throws(() => plan(target, bytes(), signed(m)), new RegExp(id))
  }
  for (const id of ['AT19', 'AT34']) {
    const m = make()
    delete m.acceptance[id]
    assert.throws(() => plan(target, bytes(), signed(m)), /missing evidence/)
  }
})

test('beta can record outstanding field work without permitting bad or missing signatures on supplied evidence', () => {
  const tgt = { ...target, tag: 'v0.7.0-beta.3', channel: 'beta' }
  const m = make(tgt)
  m.acceptance.AT34 = null
  const e = signed(m)
  const preview = plan(tgt, bytes(), e)
  assert.deepEqual(preview.pendingP0, ['AT34'])
  assert.throws(() => plan(tgt, bytes(), { ...e, signature: Buffer.alloc(64) }))
  assert.throws(() => plan(tgt, bytes(), signed()), /not bound/)
  m.acceptance.AT34 = '0'.repeat(64)
  assert.throws(() => plan(tgt, bytes(), signed(m)), /AT34/)
})

test('detect wrong trust roots, modified signatures, altered checksums and noncanonical bytes', () => {
  const e = signed()
  const wrong = generateKeyPairSync('ed25519').publicKey.export({ type: 'spki', format: 'pem' })
  for (const change of [
    { publicKey: '' }, { publicKey: wrong }, { publicKey: publicKey + wrong },
    { signature: e.signature.subarray(1) }, { signature: Buffer.alloc(64) },
    { manifest: Buffer.from(e.manifest.toString().replace('example', 'changed')) },
    { checksums: Buffer.from(e.checksums.toString().replaceAll('\n', '\r\n')) },
  ]) assert.throws(() => plan(target, bytes(), { ...e, ...change }))
  const compact = Buffer.from(JSON.stringify(make()))
  assert.throws(() => verifyManifest(compact, signBytes(compact), publicKey, target), /canonical/)
  const m = make()
  const substituted = m.files.find(f => f.name === 'RELEASE_PUBLIC_KEY.pem')
  substituted.sha256 = hash(wrong)
  m.sumsSHA256 = hash(sums(m.files))
  assert.throws(() => plan(target, bytes(), signed(m)), /Published key/)
})

test('even a signed manifest cannot authorize a different source, receipt, tag, inventory or extra fields', () => {
  for (const change of [
    { repository: 'example/fork' }, { commit: 'b'.repeat(40) }, { tag: 'v2.0.0' },
    { ciSHA256: hash('unrelated') }, { schema: 'other' }, { notes: 'not allowed' }, { sumsSHA256: hash('bad') },
  ]) assert.throws(() => plan(target, bytes(), signed({ ...make(), ...change })))
  for (const mutate of [
    files => files.reverse(), files => files.push(files[0]), files => { files[0].bytes = 0 },
    files => { files[0].sha256 = 'x'.repeat(64) }, files => { files[0].path = 'extra' },
    files => { files[0].name = '../unexpected' }, files => { files[0].name = 'Observer-Setup-x64.exe' },
  ]) {
    const m = make()
    mutate(m.files)
    m.sumsSHA256 = hash(sums(m.files))
    assert.throws(() => plan(target, bytes(), signed(m)))
  }
})

test('enforce compliance documentation, corresponding GPL source and GA platforms, with either Windows installer', () => {
  function without(tgt, exclude) {
    const m = make(tgt)
    m.files = m.files.filter(f => !exclude(f.name))
    m.sumsSHA256 = hash(sums(m.files))
    validateManifest(m, tgt)
  }
  for (const name of publicationDocs) assert.throws(() => without(target, n => n === name), /compliance/)
  for (const name of products(tag)) {
    if (name.startsWith('Observer-Setup-')) without(target, n => n === name)
    else assert.throws(() => without(target, n => n === name))
  }
  assert.throws(() => without(target, n => n.startsWith('Observer-Setup-')), /Windows setup/)
  for (const tgt of [
    { ...target, channel: 'beta', tag: 'v0.7.1-beta.1' }, { ...target, tag: 'v0.7.1' },
  ]) {
    without(tgt, n => !publicationDocs.includes(n) && !n.startsWith('observer-server_'))
    assert.throws(() => without(tgt, n => n.startsWith('gpl-source-')), /GPL source/)
    assert.throws(() => without(tgt, n => !publicationDocs.includes(n)), /No deliverable/)
  }
})

function stage(t) {
  const dir = scratch(t)
  const assets = join(dir, 'assets')
  const metadata = join(dir, 'meta')
  const report = join(dir, 'receipt.json')
  const verification = join(dir, 'trusted.pem')
  const evidence = join(dir, 'proofs.json')
  mkdirSync(assets)
  mkdirSync(metadata)
  writeFileSync(report, bytes())
  writeFileSync(verification, publicKey)
  writeFileSync(evidence, canonical(proofs()))
  for (const { name } of make().files) writeFileSync(join(assets, name), content(name))
  const prepare = () => candidate('prepare', assets, metadata, report, tag, evidence)
  const verify = (key = verification) => candidate('verify', assets, metadata, report, tag, key)
  return { dir, assets, metadata, report, prepare, verify }
}

test('prepare a physical inventory, sign only in test memory, verify disk bytes and recheck the plan', async t => {
  const s = stage(t)
  const n = await s.prepare()
  assert.equal(n, make().files.length)
  assert.deepEqual(readdirSync(s.metadata).sort(), ['RELEASE_MANIFEST.txt', 'SHA256SUMS'])
  await assert.rejects(s.prepare(), /empty metadata/)
  await assert.rejects(s.verify(), /detached signature/)
  const manifest = join(s.metadata, 'RELEASE_MANIFEST.txt')
  writeFileSync(manifest + '.sig', signBytes(readFileSync(manifest)))
  assert.equal(await s.verify(), n)
  const proof = readEvidence(s.metadata, publicKey)
  assert.equal(plan(target, bytes(), proof).signedManifestSHA256, hash(proof.manifest))
  await assert.rejects(s.verify(join(s.assets, 'RELEASE_PUBLIC_KEY.pem')), /independently trusted/)
  const product = join(s.assets, products(tag)[0])
  const changed = readFileSync(product)
  changed[0] ^= 1
  writeFileSync(product, changed)
  await assert.rejects(s.verify(), /Physical assets/)
  writeFileSync(join(s.metadata, 'extra'), 'unexpected')
  assert.throws(() => readEvidence(s.metadata, publicKey), /Expected only/)
})

test('physical GA checks require dual-platform images, including a real Manager inventory entry', async t => {
  const s = stage(t)
  for (const mutate of [
    x => x.images.pop(), x => delete x.images[0].platforms['linux/arm64'],
    x => { x.images[1].digest = 'latest' }, x => { x.tag = 'v1.2.4' },
    x => { x.namespace = 'https://example.invalid/observer' },
    x => { x.images[1].platforms = { ...x.images[0].platforms, 'linux/386': 'sha256:' + hash('unsupported') } },
    x => { x.images[0].platforms['linux/arm64'] = x.images[0].platforms['linux/amd64'] },
    x => { x.images[1].platforms['linux/arm64'] = x.images[0].platforms['linux/arm64'] },
    x => { x.images[1].digest = x.images[0].digest },
  ]) {
    const index = imageIndex(tag)
    mutate(index)
    writeFileSync(join(s.assets, 'IMAGES.json'), canonical(index))
    await assert.rejects(s.prepare())
    assert.deepEqual(readdirSync(s.metadata), [])
  }
})

test('reject extra files, linked data, empty assets, private test directories and unclean stable runs', async t => {
  const s = stage(t)
  const needs = results()
  needs.embedded.outputs.findings = '1'
  writeFileSync(s.report, bytes(context, needs))
  await assert.rejects(s.prepare(), /security findings/)
  writeFileSync(s.report, bytes())
  const asset = join(s.assets, 'LICENSE')
  writeFileSync(asset, '')
  await assert.rejects(s.prepare(), /regular non-empty/)
  writeFileSync(asset, content('LICENSE'))
  linkSync(asset, join(s.dir, 'linked'))
  await assert.rejects(s.prepare(), /regular non-empty/)
  mkdirSync(join(s.assets, '.unexpected'))
  await assert.rejects(s.prepare(), /unapproved name/)
  assert.deepEqual(readdirSync(s.metadata), [])
})
