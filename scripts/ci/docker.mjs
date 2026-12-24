// Export local OCI layouts only. Never log in, push, load into a daemon, or
// pass the repository itself to BuildKit.
import { strict as assert } from 'node:assert'
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { createReadStream, lstatSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { arches, checkImageIndex, checkNamespace, developmentNamespace, isDigest, roles } from './image-index.mjs'
import { canonical, hash, version } from './manifest.mjs'

const oci = 'application/vnd.oci.image.'
const manifestType = oci + 'manifest.v1+json'
const indexType = oci + 'index.v1+json'
const programs = ['tailscale', 'tailscaled', 'observer-agent-full', 'observer-server']
const projectNotices = ['LICENSE', 'NOTICE']
const licenses = ['Go-LICENSE', ...projectNotices, 'Tailscale-LICENSE', 'Tailscale-PATENTS', 'tailscale.md', 'web-licenses.txt', 'web-notices.txt']

function file(path, limit) {
  const st = lstatSync(path)
  assert.ok(st.isFile() && st.nlink === 1 && st.size > 0 && st.size <= limit, 'Invalid regular file')
  return st.size
}

function directory(path) {
  assert.ok(lstatSync(path).isDirectory(), 'Expected a local directory')
}

function readJSON(path) {
  file(path, 4 << 20)
  return JSON.parse(readFileSync(path, 'utf8'))
}

async function digest(path) {
  const sha = createHash('sha256')
  for await (const part of createReadStream(path)) sha.update(part)
  return 'sha256:' + sha.digest('hex')
}

// Check exact membership before handing even the file names to Docker.
export async function checkContext(dir) {
  directory(dir)
  assert.deepEqual(readdirSync(dir).sort(), [...arches, 'licenses'])
  const notices = join(dir, 'licenses')
  directory(notices)
  assert.deepEqual(readdirSync(notices).sort(), licenses)
  for (const name of licenses) file(join(notices, name), 4 << 20)
  for (const name of projectNotices) {
    const original = readFileSync(new URL('../../' + name, import.meta.url))
    assert.ok(readFileSync(join(notices, name)).equals(original), 'Incorrect project notice: ' + name)
  }
  const inputs = {}
  for (const arch of arches) {
    const folder = join(dir, arch)
    directory(folder)
    assert.deepEqual(readdirSync(folder).sort(), ['SHA256SUMS', ...programs].sort())
    inputs[arch] = {}
    let sums = ''
    for (const name of programs) {
      const path = join(folder, name)
      file(path, 128 << 20)
      const binary = readFileSync(path)
      assert.ok(binary.subarray(0, 6).equals(Buffer.from([127, 69, 76, 70, 2, 1])) &&
        binary.readUInt16LE(18) === (arch === 'amd64' ? 62 : 183), 'Wrong ELF architecture')
      const sha = hash(binary)
      inputs[arch][name] = sha
      sums += sha + '  ' + name + '\n'
    }
    const list = join(folder, 'SHA256SUMS')
    file(list, 1024)
    assert.equal(readFileSync(list, 'utf8'), sums, 'Changed build input')
  }
  return inputs
}

function blob(dir, descriptor, max) {
  assert.ok(isDigest(descriptor.digest), 'Invalid OCI digest')
  const path = join(dir, 'blobs', 'sha256', descriptor.digest.slice(7))
  assert.equal(file(path, max), descriptor.size, 'OCI size mismatch')
  return path
}

function jsonBlob(dir, descriptor, type) {
  assert.equal(descriptor.mediaType, type)
  const raw = readFileSync(blob(dir, descriptor, 4 << 20))
  assert.equal('sha256:' + hash(raw), descriptor.digest, 'OCI JSON digest mismatch')
  return JSON.parse(raw.toString('utf8'))
}

async function verifyChild(dir, child, role, inputs) {
  const { architecture: arch, os, variant } = child.platform
  assert.equal(os, 'linux')
  assert.ok(arches.includes(arch) && (!variant || (arch === 'arm64' && variant === 'v8')), 'Unexpected platform')
  const manifest = jsonBlob(dir, child, manifestType)
  assert.equal(manifest.schemaVersion, 2)
  const config = jsonBlob(dir, manifest.config, oci + 'config.v1+json')
  assert.equal(config.architecture, arch)
  assert.equal(config.os, os)
  assert.equal(config.config.Labels?.['org.opencontainers.image.source'],
    'https://github.com/molicherry/Tailnet-Observer', 'Unexpected image source repository')
  assert.equal(config.config.User ?? '', role.user)
  assert.deepEqual(config.config.Entrypoint, ['/usr/local/bin/' + role.entry])
  assert.deepEqual(config.config.Cmd, role.args)
  assert.ok(!config.config.ExposedPorts && !config.config.Volumes, 'Unexpected ports or anonymous volumes')
  assert.ok(manifest.layers.length > 0 && manifest.layers.length <= 64)
  assert.equal(config.rootfs.diff_ids.length, manifest.layers.length)
  let layer
  for (const item of manifest.layers) {
    assert.ok([oci + 'layer.v1.tar+gzip', oci + 'layer.v1.tar'].includes(item.mediaType))
    layer = blob(dir, item, 256 << 20)
    assert.equal(await digest(layer), item.digest, 'OCI layer digest mismatch')
  }
  // The final filesystem layer is an explicit COPY. Read its bytes via stdout,
  // never extract arbitrary archive entries into the host filesystem.
  for (const name of role.target === 'core' ? ['tailscaled', 'tailscale'] : [role.entry]) {
    const raw = execFileSync('tar', ['-xOf', layer, 'usr/local/bin/' + name],
      { maxBuffer: 128 << 20, timeout: 60_000, windowsHide: true, stdio: ['ignore', 'pipe', 'pipe'] })
    const source = name === 'observer-agent-lite' ? 'observer-agent-full' : name
    assert.equal(hash(raw), inputs[arch][source], 'Image contains a different executable')
  }
}

export async function verifyLayout(dir, name, reference, expected, inputs) {
  directory(dir)
  directory(join(dir, 'blobs'))
  directory(join(dir, 'blobs', 'sha256'))
  assert.equal(readJSON(join(dir, 'oci-layout')).imageLayoutVersion, '1.0.0')
  const root = readJSON(join(dir, 'index.json'))
  assert.equal(root.schemaVersion, 2)
  assert.equal(root.manifests.length, 1, 'Expected a single tagged image index')
  const descriptor = root.manifests[0]
  assert.equal(descriptor.annotations?.['io.containerd.image.name'], reference, 'Wrong OCI image reference')
  assert.equal(descriptor.digest, expected, 'Buildx metadata disagrees with the index')
  const index = jsonBlob(dir, descriptor, indexType)
  assert.equal(index.schemaVersion, 2)
  const platforms = {}
  const attestations = new Set()
  for (const child of index.manifests) {
    const key = child.platform.os + '/' + child.platform.architecture
    if (key === 'unknown/unknown') {
      assert.equal(child.annotations?.['vnd.docker.reference.type'], 'attestation-manifest')
      const subject = child.annotations['vnd.docker.reference.digest']
      assert.ok(isDigest(subject) && !attestations.has(subject), 'Invalid attestation reference')
      attestations.add(subject)
      const evidence = jsonBlob(dir, child, manifestType)
      if (evidence.config.mediaType === 'application/vnd.oci.empty.v1+json') {
        assert.deepEqual(jsonBlob(dir, evidence.config, evidence.config.mediaType), {})
      } else {
        jsonBlob(dir, evidence.config, oci + 'config.v1+json')
      }
      for (const item of evidence.layers) assert.equal(await digest(blob(dir, item, 16 << 20)), item.digest)
      continue
    }
    assert.ok(!Object.hasOwn(platforms, key), 'Duplicated platform')
    await verifyChild(dir, child, roles[name], inputs)
    platforms[key] = child.digest
  }
  assert.deepEqual(Object.keys(platforms).sort(), arches.map(a => 'linux/' + a))
  for (const subject of attestations) assert.ok(Object.values(platforms).includes(subject), 'Unknown attestation subject')
  return { name, digest: descriptor.digest, platforms }
}

export function buildArgs(context, target, output, reference) {
  return ['buildx', 'build', '--file', 'deploy/docker/Dockerfile', '--target', target,
    '--platform', 'linux/amd64,linux/arm64', '--tag', reference, '--provenance=mode=min',
    '--metadata-file', output + '.json', '--output', 'type=oci,tar=false,compression=gzip,dest=' + output, context]
}

export function checkImageTag(namespace, tag) {
  checkNamespace(namespace)
  if (namespace === developmentNamespace && /^sha-[a-f0-9]{40}$/.test(tag) && tag !== 'sha-' + '0'.repeat(40)) return
  version(tag.includes('-beta.') ? 'beta' : 'stable', tag)
}

export async function imageLayouts(args) {
  const [mode, context, output, namespace, tag] = args
  assert.ok(args.length === 5 && ['build', 'verify'].includes(mode))
  checkImageTag(namespace, tag)
  assert.ok(context !== output && [context, output].every(x => /^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$/.test(x)))
  directory('build')
  const dir = join('build', context)
  const dest = join('build', output)
  const inputs = await checkContext(dir)
  if (mode === 'build') mkdirSync(dest)
  directory(dest)
  const index = { schema: 'observer-images-v1', namespace, tag, images: [] }
  for (const [name, role] of Object.entries(roles)) {
    const out = join(dest, name)
    const ref = namespace + '/' + name + ':' + tag
    if (mode === 'build') {
      execFileSync('docker', buildArgs(dir, role.target, out, ref),
        { windowsHide: true, timeout: 1200_000, stdio: ['ignore', 'inherit', 'inherit'] })
    }
    const result = await verifyLayout(out, name, ref, readJSON(out + '.json')['containerimage.digest'], inputs)
    index.images.push(result)
    console.log(name, result.digest, 'linux/amd64 + linux/arm64 verified')
  }
  // The image builder covers implemented roles. GA eligibility is checked
  // separately against all PRD 11.3 roles during release manifest preparation.
  checkImageIndex(index, tag, false)
  const file = join(dest, 'IMAGES.json')
  if (mode === 'build') writeFileSync(file, canonical(index), { flag: 'wx' })
  else assert.equal(readFileSync(file, 'utf8'), canonical(index), 'Image index changed')
  return index
}

if (import.meta.main) {
  try {
    await imageLayouts(process.argv.slice(2))
  } catch (error) {
    console.error('Container verification failed.', error?.code ?? 'Review the build context, images and platform metadata.')
    process.exitCode = 1
  }
}
