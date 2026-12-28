import { strict as assert } from 'node:assert'
import { execFileSync } from 'node:child_process'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { gzipSync } from 'node:zlib'
import test from 'node:test'
import { buildArgs, checkContext, verifyLayout } from './docker.mjs'
import { imageIndex, scratch } from './fixtures.mjs'
import { arches, checkImageIndex, programs, roles } from './image-index.mjs'
import { hash } from './manifest.mjs'
import { targets } from './scan.mjs'

const tag = 'v0.8.0-beta.1'
const source = path => readFileSync(new URL('../../' + path, import.meta.url), 'utf8').replaceAll('\r\n', '\n')

test('both image jobs require Runner reproduction to write and recheck the inventory', () => {
  for (const job of ['ci', 'ghcr']) {
    const workflow = source('.github/workflows/' + job + '.yml')
    const loop = workflow.split('for bin in ')[1].split('\n            done')[0]
    assert.ok(loop.includes('flags=()'))
    const proof = loop.indexOf('if [[ "$bin" == observer-derp-runner ]]; then flags=(-runner-rebuild "$arch"); fi')
    const invoke = 'build/phase3-bom -in "build/image-input/$arch/$bin" "${flags[@]}" '
    const write = loop.indexOf(invoke + '-out "build/image-$arch-$bin.cdx.json"')
    const check = loop.indexOf(invoke + '-check "build/image-$arch-$bin.cdx.json"')
    assert.ok(proof >= 0 && write > proof && check > write, job)
    assert.doesNotMatch(loop, /\|\|\s*(?:true|:|continue)|set \+e/)
  }
})

test('CI builds local indexes, checks staged applications and preserves the Full privilege split', () => {
  const dockerfile = source('deploy/docker/Dockerfile')
  assert.match(dockerfile, /debian:bookworm-slim@sha256:[a-f0-9]{64}/)
  assert.ok(dockerfile.includes('COPY ${TARGETARCH}/ /checked/'))
  assert.ok(dockerfile.includes('COPY licenses/ /usr/share/doc/tailnet-observer/licenses/'))
  const include = source('deploy/docker/Dockerfile.dockerignore').split('\n')
  for (const name of ['LICENSE', 'NOTICE']) assert.ok(include.includes('!licenses/' + name))
  assert.match(dockerfile, /sha256sum --strict -c SHA256SUMS/)
  assert.doesNotMatch(dockerfile, /^\s*(?:ADD|EXPOSE|VOLUME)\s|COPY\s+\.\s/m)
  const workflow = source('.github/workflows/ci.yml')
  for (const mode of ['build', 'verify']) assert.ok(workflow.includes('node scripts/ci/docker.mjs ' + mode + ' image-input image-output '))
  assert.doesNotMatch(workflow, /docker (?:login|push)|--push\b/)
  for (const arch of arches) {
    for (const program of programs) {
      assert.ok(include.includes('!' + arch + '/' + program))
      for (const name of ['ci', 'ghcr']) {
        const matrix = source('.github/workflows/' + name + '.yml').match(/for bin in (.+); do/)
        assert.deepEqual(matrix[1].split(' '), programs)
      }
      assert.ok(targets['linux-full'].includes('build/image-input/' + arch + '/' + program))
    }
  }
  for (const [name, role] of Object.entries(roles)) {
    const stage = dockerfile.split('FROM common AS ' + role.target + '\n')[1].split('\nFROM ')[0]
    const contents = [...stage.matchAll(/\/checked\/([a-z-]+)/g)].map(m => m[1])
    assert.deepEqual(contents.sort(), [...role.programs].sort())
    assert.ok(stage.includes('ENTRYPOINT ["/usr/local/bin/' + role.entry + '"]'))
    assert.ok(stage.includes('CMD ' + JSON.stringify(role.args)))
    if (role.user) assert.ok(stage.includes('USER ' + role.user))
    const args = buildArgs('build/input', role.target, 'build/output/' + name, 'registry.example.invalid/d/' + name + ':' + tag)
    assert.ok(args.includes('linux/amd64,linux/arm64'))
    assert.ok(args.includes('type=oci,tar=false,compression=gzip,dest=build/output/' + name))
    assert.doesNotMatch(args.join(' '), /--push|--load|type=registry|type=docker|--secret|--ssh/)
  }
  for (const name of ['lite', 'full', 'server']) {
    const compose = source('deploy/docker/compose.' + name + '.yml')
    assert.doesNotMatch(compose, /platform:|privileged:|ports:|network_mode: host|docker\.sock/)
    const restricted = name === 'full' ? compose.split('  collector:\n')[1] : compose
    assert.match(restricted, /cap_drop: \[ALL\]/)
    assert.match(restricted, /read_only: true/)
    assert.doesNotMatch(restricted, /NET_ADMIN|NET_RAW|\/dev\/net\/tun|cap_add:/)
    if (name === 'full') {
      assert.match(restricted, /network_mode: service:core/)
      assert.match(compose, /cap_add: \[NET_ADMIN, NET_RAW\]/)
    }
    if (name !== 'server') assert.match(restricted, /local-api:\/run\/tailscale:ro/)
  }
})

test('a delivery index must include exactly both products across both architectures', () => {
  const names = ['observer-server', 'observer-derp']
  assert.deepEqual(Object.keys(roles), names)
  assert.deepEqual(programs, ['tailscale', 'tailscaled', 'observer-agent-full', 'observer-server',
    'tailnet-observer', 'observer-derp', 'observer-derp-manager', 'observer-derp-runner'])
  for (const ga of [false, true]) {
    checkImageIndex(imageIndex(tag, names), tag, ga)
    for (const bad of [[], [names[0]], [names[1]], [names[0], names[0]], ['untrusted'], [...names, 'observer-derp-manager'],
      ['observer-full-core', 'observer-agent-full'], ['observer-server', 'observer-derp-manager']]) {
      assert.throws(() => checkImageIndex(imageIndex(tag, bad), tag, ga))
    }
  }
})

test('reject unexpected context files, mislabeled architectures and modified bytes before Docker sees the context', async t => {
  const dir = scratch(t)
  mkdirSync(join(dir, 'licenses'))
  for (const file of ['Go-LICENSE', 'Tailscale-LICENSE', 'Tailscale-PATENTS', 'tailscale.md', 'web-licenses.txt', 'web-notices.txt']) {
    writeFileSync(join(dir, 'licenses', file), 'synthetic notice')
  }
  for (const name of ['LICENSE', 'NOTICE']) writeFileSync(join(dir, 'licenses', name), source(name))
  for (const arch of arches) {
    const folder = join(dir, arch)
    mkdirSync(folder)
    let checks = ''
    for (const bin of programs) {
      const body = Buffer.alloc(80)
      body.set([127, 69, 76, 70, 2, 1])
      body.writeUInt16LE(arch === 'amd64' ? 62 : 183, 18)
      body.write(bin, 32)
      writeFileSync(join(folder, bin), body)
      checks += hash(body) + '  ' + bin + '\n'
    }
    writeFileSync(join(folder, 'SHA256SUMS'), checks)
  }
  const hashes = await checkContext(dir)
  assert.notEqual(hashes.amd64.tailscale, hashes.arm64.tailscale)
  for (const name of ['LICENSE', 'NOTICE']) {
    const notice = join(dir, 'licenses', name)
    writeFileSync(notice, 'wrong notice')
    await assert.rejects(checkContext(dir), { message: 'Incorrect project notice: ' + name })
    writeFileSync(notice, source(name))
  }
  const file = join(dir, 'arm64', 'tailscaled')
  const data = readFileSync(file)
  data[39] ^= 1
  writeFileSync(file, data)
  await assert.rejects(checkContext(dir), /Changed build input/)
  writeFileSync(file, readFileSync(join(dir, 'amd64', 'tailscaled')))
  await assert.rejects(checkContext(dir), /Wrong ELF/)
  writeFileSync(join(dir, 'config.json'), 'must not be sent')
  await assert.rejects(checkContext(dir))
})

// A tiny synthetic OCI layout tests the reader without a daemon or network.
// The file bodies are inert strings, never real application or field data.
function layout(t, name, change = {}) {
  const dir = scratch(t)
  const ref = 'registry.example.invalid/dev/' + name + ':' + tag
  const role = roles[name]
  const store = join(dir, 'blobs', 'sha256')
  const bin = join(dir, 'usr', 'local', 'bin')
  mkdirSync(bin, { recursive: true })
  mkdirSync(store, { recursive: true })
  const write = (type, data) => {
    const raw = Buffer.isBuffer(data) ? data : Buffer.from(JSON.stringify(data))
    const sha = hash(raw)
    writeFileSync(join(store, sha), raw)
    return { mediaType: 'application/vnd.oci.image.' + type, size: raw.length, digest: 'sha256:' + sha }
  }
  const inputs = {}
  const manifests = []
  for (const arch of arches) {
    inputs[arch] = {}
    const names = role.programs
    for (const file of names) {
      const value = 'fixture ' + file + '-' + arch
      writeFileSync(join(bin, file), value)
      inputs[arch][file] = hash(value)
    }
    const archive = execFileSync('tar', ['-cf', '-', '-C', dir, ...names.map(f => 'usr/local/bin/' + f)], { windowsHide: true })
    const layer = write('layer.v1.tar+gzip', gzipSync(archive))
    const config = write('config.v1+json', { architecture: change.arch ?? arch, os: 'linux',
      rootfs: { diff_ids: ['sha256:' + hash(archive)] },
      config: { Entrypoint: ['/usr/local/bin/' + role.entry], Cmd: role.args, User: change.user ?? role.user,
        Labels: { 'org.opencontainers.image.source': change.source ?? 'https://github.com/molicherry/Tailnet-Observer' } } })
    const item = write('manifest.v1+json', { schemaVersion: 2, config, layers: [layer] })
    item.platform = { os: 'linux', architecture: arch }
    manifests.push(item)
    if (change.corrupt) writeFileSync(join(store, layer.digest.slice(7)), Buffer.alloc(layer.size))
  }
  if (change.missing) manifests.pop()
  if (change.duplicate) manifests.push(manifests[0])
  if (change.attest) {
    const attestation = write('manifest.v1+json', { schemaVersion: 2, config: write('config.v1+json', {}), layers: [] })
    manifests.push({ ...attestation, platform: { os: 'unknown', architecture: 'unknown' },
      annotations: { 'vnd.docker.reference.type': 'attestation-manifest',
        'vnd.docker.reference.digest': change.attest === 'valid' ? manifests[0].digest : 'sha256:' + hash('wrong') } })
  }
  const index = write('index.v1+json', { schemaVersion: 2, manifests })
  index.annotations = { 'io.containerd.image.name': ref }
  writeFileSync(join(dir, 'oci-layout'), JSON.stringify({ imageLayoutVersion: '1.0.0' }))
  writeFileSync(join(dir, 'index.json'), JSON.stringify({ schemaVersion: 2, manifests: [index] }))
  return { dir, ref, inputs, digest: index.digest }
}

test('read both OCI platform manifests and the actual application layer for every role', async t => {
  for (const name of Object.keys(roles)) {
    const { dir, ref, inputs, digest } = layout(t, name, { attest: 'valid' })
    const result = await verifyLayout(dir, name, ref, digest, inputs)
    assert.deepEqual(Object.keys(result.platforms).sort(), ['linux/amd64', 'linux/arm64'])
    assert.notEqual(result.platforms['linux/amd64'], result.platforms['linux/arm64'])
    await assert.rejects(verifyLayout(dir, name, ref + '-wrong', digest, inputs), /reference/)
    await assert.rejects(verifyLayout(dir, name, ref, 'sha256:' + hash('other'), inputs), /metadata/)
    for (const bin of roles[name].programs) {
      const mutated = structuredClone(inputs)
      mutated.arm64[bin] = hash('replaced')
      await assert.rejects(verifyLayout(dir, name, ref, digest, mutated), /different executable/)
    }
    inputs.arm64 = inputs.amd64
    await assert.rejects(verifyLayout(dir, name, ref, digest, inputs), /different executable/)
  }
})

test('reject partial or corrupt OCI outputs and a wrong user, target architecture or attestation', async t => {
  const name = 'observer-server'
  for (const change of [{ missing: true }, { duplicate: true }, { corrupt: true }, { user: '0' }, { arch: 'amd64' }, { attest: 'bad' },
    { source: 'https://example.invalid/other' }]) {
    const { dir, ref, inputs, digest } = layout(t, name, change)
    await assert.rejects(verifyLayout(dir, name, ref, digest, inputs))
  }
})
