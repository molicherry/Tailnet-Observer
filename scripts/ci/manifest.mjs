// Read-only release evidence. The verifier accepts a separately trusted public
// key. Signing is never performed here, including in release workflow jobs.
import { createHash, createPublicKey, verify } from 'node:crypto'
import { createReadStream, lstatSync, readFileSync, readdirSync, realpathSync, writeFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import { ids, p0, verifyReceipt } from './acceptance.mjs'
import { checkImageIndex } from './image-index.mjs'

export function requireThat(ok, message) {
  if (!ok) throw new Error(message)
}
export const hash = bytes => createHash('sha256').update(bytes).digest('hex')
export const canonical = object => JSON.stringify(object, null, 2) + '\n'
const digest = s => typeof s === 'string' && /^[a-f0-9]{64}$/.test(s) && !/^0+$/.test(s)
export const publicationDocs = [
  'CHANGELOG.md', 'COMPATIBILITY.md', 'CONTRIBUTING.md', 'LICENSE', 'NOTICE',
  'PROVENANCE.json', 'RELEASE_PUBLIC_KEY.pem', 'SBOM.cdx.json', 'SECURITY.md',
  'THIRD_PARTY_NOTICES.txt', 'UPGRADE.md',
]

export function version(channel, tag) {
  requireThat(typeof tag === 'string' && tag.length <= 64 && ['beta', 'stable'].includes(channel), 'Invalid channel or tag')
  const m = /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-beta\.([1-9]\d*))?$/.exec(tag)
  requireThat(m && (channel === 'beta') === Boolean(m[4]), 'Tag does not belong to this release channel')
  return { beta: channel === 'beta', milestone: m[1] === '0' }
}

// Only named public delivery files are eligible. Never glob a build tree or
// accept a Windows private test kit as a public installer.
export function products(tag) {
  const result = []
  for (const name of ['observer-server', 'observer-agent-lite', 'observer-agent-full',
    'observer-derp-manager', 'observer-derp-runner', 'observer-cli', 'mihomo-observer']) {
    for (const arch of ['amd64', 'arm64']) result.push(name + '_' + tag + '_linux_' + arch + '.tar.gz')
  }
  for (const name of ['observer-agent-lite', 'observer-cli', 'mihomo-observer']) {
    result.push(name + '_' + tag + '_windows_amd64.zip')
  }
  return [...result, 'Observer-Setup-' + tag + '-x64.exe', 'Observer-Setup-' + tag + '-x64.msi',
    'FlClash-Observer-' + tag + '-arm64-v8a.apk', 'gpl-source-' + tag + '.tar.gz', 'IMAGES.json']
}

function exactKeys(object, keys) {
  requireThat(object && typeof object === 'object' && !Array.isArray(object) &&
    Object.keys(object).length === keys.length && keys.every(k => Object.hasOwn(object, k)),
  'Unexpected or missing evidence fields')
}

export function sums(files) {
  return files.map(f => f.sha256 + '  ' + f.name + '\n').join('')
}

function inventory(files, context) {
  const { milestone, beta } = version(context.channel, context.tag)
  const expected = products(context.tag)
  const allowed = new Set([...publicationDocs, ...expected])
  requireThat(Array.isArray(files) && files.length <= allowed.size, 'Invalid asset inventory')
  const names = new Set()
  let previous = ''
  for (const file of files) {
    exactKeys(file, ['name', 'bytes', 'sha256'])
    requireThat(allowed.has(file.name) && file.name > previous, 'Unexpected, repeated or unordered asset')
    requireThat(Number.isSafeInteger(file.bytes) && file.bytes > 0 && digest(file.sha256), 'Invalid asset size or digest')
    names.add(file.name)
    previous = file.name
  }
  requireThat(publicationDocs.every(n => names.has(n)), 'Missing compliance documentation')
  requireThat(expected.some(n => names.has(n) && n !== 'IMAGES.json' && !n.startsWith('gpl-')), 'No deliverable')
  if ([...names].some(n => /^(mihomo-observer|FlClash-Observer)/.test(n))) {
    requireThat(names.has('gpl-source-' + context.tag + '.tar.gz'), 'Missing corresponding GPL source')
  }
  if (!beta && !milestone) {
    const setup = 'Observer-Setup-' + context.tag + '-x64.'
    requireThat(names.has(setup + 'exe') || names.has(setup + 'msi'), 'Missing Windows setup')
    requireThat(expected.every(n => n.startsWith(setup) || names.has(n)), 'Incomplete GA platform matrix')
  }
}

export function validateManifest(m, context) {
  exactKeys(m, ['schema', 'repository', 'commit', 'tag', 'ciSHA256', 'acceptance', 'files', 'sumsSHA256'])
  requireThat(m.schema === 'observer-release-v1' && m.tag === context.tag && m.repository === context.repository &&
    m.commit === context.commit && digest(m.ciSHA256) && m.ciSHA256 === context.ciSHA256,
  'Manifest is not bound to this repository, tag, commit and CI receipt')
  inventory(m.files, context)
  requireThat(m.sumsSHA256 === hash(sums(m.files)), 'Checksum inventory mismatch')
  exactKeys(m.acceptance, ids)
  for (const id of ids) {
    const proof = m.acceptance[id]
    const optional = context.channel === 'beta' || !p0.includes(id)
    requireThat(digest(proof) || (optional && proof === null), 'Missing or invalid evidence for ' + id)
  }
}

function releaseKey(publicPEM) {
  requireThat(typeof publicPEM === 'string' && publicPEM.startsWith('-----BEGIN PUBLIC KEY-----') &&
    !publicPEM.includes('PRIVATE KEY'), 'Configure the separate release verification key')
  const key = createPublicKey(publicPEM)
  requireThat(key.asymmetricKeyType === 'ed25519' &&
    key.export({ type: 'spki', format: 'pem' }).trimEnd() === publicPEM.replaceAll('\r\n', '\n').trimEnd(),
  'Expected a single Ed25519 public key')
  return key
}

export function verifyManifest(bytes, signature, publicPEM, context) {
  const key = releaseKey(publicPEM)
  requireThat(bytes.length <= 65536 &&
    signature.length === 64 && verify(null, bytes, key, signature), 'Invalid independent signature')
  const m = JSON.parse(bytes.toString('utf8'))
  requireThat(Buffer.from(canonical(m)).equals(bytes), 'Manifest must use canonical JSON')
  validateManifest(m, context)
  const publishedKey = m.files.find(f => f.name === 'RELEASE_PUBLIC_KEY.pem')
  const trusted = key.export({ type: 'spki', format: 'pem' })
  requireThat(publishedKey.sha256 === hash(trusted) && publishedKey.bytes === Buffer.byteLength(trusted),
    'Published key does not match the trusted key')
  return m
}

function regular(path, limit = Number.MAX_SAFE_INTEGER) {
  const stat = lstatSync(path)
  requireThat(stat.isFile() && stat.nlink === 1 && stat.size > 0 && stat.size <= limit, 'Expected a regular non-empty file')
  return stat
}

export function readEvidence(dir, publicKey) {
  const manifest = 'RELEASE_MANIFEST.txt'
  const signature = manifest + '.sig'
  const names = [manifest, signature, 'SHA256SUMS']
  requireThat(lstatSync(dir).isDirectory() && canonical(readdirSync(dir).sort()) === canonical(names),
    'Expected only the manifest, detached signature and checksums')
  function read(name, limit = 65536) {
    const file = join(dir, name)
    regular(file, limit)
    return readFileSync(file)
  }
  return { publicKey, manifest: read(manifest), signature: read(signature, 64), checksums: read('SHA256SUMS') }
}

async function measure(dir, tag) {
  requireThat(lstatSync(dir).isDirectory(), 'Use an isolated staging directory')
  const allowed = new Set([...publicationDocs, ...products(tag)])
  const files = []
  for (const name of readdirSync(dir).sort()) {
    requireThat(allowed.has(name), 'Staging directory contains an unapproved name')
    const path = join(dir, name)
    const { size } = regular(path)
    if (name === 'IMAGES.json') {
      requireThat(size <= 32768, 'Oversized image index')
      const raw = readFileSync(path)
      const index = JSON.parse(raw.toString('utf8'))
      requireThat(Buffer.from(canonical(index)).equals(raw), 'Use canonical JSON for the image index')
      const { milestone, beta } = version(tag.includes('-beta.') ? 'beta' : 'stable', tag)
      checkImageIndex(index, tag, !milestone && !beta)
      files.push({ name, bytes: raw.length, sha256: hash(raw) })
      continue
    }
    if (name === 'RELEASE_PUBLIC_KEY.pem') {
      requireThat(size <= 65536, 'Invalid public key size')
      const pem = readFileSync(path, 'utf8')
      requireThat(releaseKey(pem).export({ type: 'spki', format: 'pem' }) === pem, 'Use a canonical PEM with LF')
    }
    const sha = createHash('sha256')
    let count = 0
    for await (const chunk of createReadStream(path)) {
      count += chunk.length
      sha.update(chunk)
    }
    requireThat(count === size, 'File changed during measurement')
    files.push({ name, bytes: size, sha256: sha.digest('hex') })
  }
  return files
}

// Local operation only. Keep the payload separate from the signed metadata.
export async function candidate(mode, dir, metadata, receiptPath, tag, proofsOrPublicKey) {
  requireThat(['prepare', 'verify'].includes(mode), 'Use prepare or verify')
  const channel = tag.includes('-beta.') ? 'beta' : 'stable'
  version(channel, tag)
  regular(receiptPath, 65536)
  const raw = readFileSync(receiptPath)
  const receipt = JSON.parse(raw)
  verifyReceipt(raw, receipt)
  const context = { channel, tag, commit: receipt.commit, repository: receipt.repository, ciSHA256: hash(raw) }
  requireThat(channel === 'beta' || Object.values(receipt.findings).every(count => count === 0),
    'Stable manifest blocked by security findings')
  const files = await measure(dir, tag)
  const manifest = join(metadata, 'RELEASE_MANIFEST.txt')
  const checksums = join(metadata, 'SHA256SUMS')
  regular(proofsOrPublicKey, 65536)
  if (mode === 'prepare') {
    const m = { schema: 'observer-release-v1', repository: context.repository, commit: context.commit,
      tag, ciSHA256: context.ciSHA256, acceptance: JSON.parse(readFileSync(proofsOrPublicKey, 'utf8')),
      files, sumsSHA256: hash(sums(files)) }
    validateManifest(m, context)
    requireThat(lstatSync(metadata).isDirectory() && !readdirSync(metadata).length, 'Use an empty metadata directory')
    writeFileSync(manifest, canonical(m), { flag: 'wx' })
    writeFileSync(checksums, sums(files), { flag: 'wx' })
  } else {
    requireThat(relative(realpathSync(join(dir, 'RELEASE_PUBLIC_KEY.pem')), realpathSync(proofsOrPublicKey)) !== '',
      'Use an independently trusted verification key, not the candidate copy')
    const evidence = readEvidence(metadata, readFileSync(proofsOrPublicKey, 'utf8'))
    const m = verifyManifest(evidence.manifest, evidence.signature, evidence.publicKey, context)
    requireThat(canonical(m.files) === canonical(files) && evidence.checksums.equals(Buffer.from(sums(files))),
      'Physical assets or checksums differ from signed inventory')
  }
  return files.length
}

if (import.meta.main) {
  try {
    const args = process.argv.slice(2)
    requireThat(args.length === 6, 'Expected mode, payload, metadata, CI receipt, tag, proofs or public key')
    const n = await candidate(...args)
    console.log(args[0] === 'prepare' ? 'Prepared unsigned manifest for independent signing.' : 'Verified signed inventory and bytes.', n)
  } catch {
    console.error('Candidate validation failed. Check inputs, file inventory, evidence and signature.')
    process.exitCode = 1
  }
}
