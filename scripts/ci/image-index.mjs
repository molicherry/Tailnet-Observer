// An image index is a signed delivery file. The metadata in CI is only a
// digest of that file. Check its content while measuring the actual payload.
import { strict as assert } from 'node:assert'

export const developmentNamespace = 'ghcr.io/molicherry/tailnet-observer'

export const roles = {
  'observer-server': { target: 'server', user: '10002:10002', entry: 'observer-server', args: ['serve', '/var/lib/observer-server'] },
  'observer-agent-lite': { target: 'lite', user: '10003:10003', entry: 'observer-agent-lite', args: ['lite-run', '/var/lib/observer-lite'] },
  'observer-full-core': { target: 'core', user: '', entry: 'tailscaled', args: ['--tun=tailscale0',
    '--statedir=/var/lib/observer-tailscaled', '--socket=/run/tailscale/tailscaled.sock', '--port=0'] },
  'observer-agent-full': { target: 'collector', user: '10001:10001', entry: 'observer-agent-full', args: ['full-run', '/var/lib/observer-writer/profile'] },
}

export const arches = ['amd64', 'arm64']
export const isDigest = x => typeof x === 'string' && /^sha256:[a-f0-9]{64}$/.test(x) && !/^sha256:0+$/.test(x)

export function checkNamespace(value) {
  assert.ok(typeof value === 'string' && value.length <= 180 &&
    /^(?:[a-z0-9]+(?:-[a-z0-9]+)*\.)+[a-z][a-z0-9-]*(?:\/[a-z0-9]+(?:[._-][a-z0-9]+)*)+$/.test(value),
  'Use a registry host and repository namespace without credentials or a scheme')
}

export function checkImageIndex(index, tag, ga) {
  assert.deepEqual(Object.keys(index).sort(), ['images', 'namespace', 'schema', 'tag'])
  assert.equal(index.schema, 'observer-images-v1')
  assert.equal(index.tag, tag)
  checkNamespace(index.namespace)
  const allowed = [...Object.keys(roles), 'observer-derp-manager']
  assert.ok(Array.isArray(index.images) && index.images.length > 0 && index.images.length <= allowed.length)
  const seen = new Set()
  const usedDigests = new Set()
  for (const image of index.images) {
    assert.deepEqual(Object.keys(image).sort(), ['digest', 'name', 'platforms'])
    assert.ok(allowed.includes(image.name) && !seen.has(image.name), 'Unknown or duplicate image')
    seen.add(image.name)
    assert.deepEqual(Object.keys(image.platforms).sort(), arches.map(a => 'linux/' + a))
    const digests = [image.digest, ...Object.values(image.platforms)]
    for (const digest of digests) {
      assert.ok(isDigest(digest) && !usedDigests.has(digest), 'Missing or reused image digest')
      usedDigests.add(digest)
    }
  }
  assert.equal(seen.has('observer-full-core'), seen.has('observer-agent-full'), 'Incomplete Full image pair')
  if (ga) assert.ok(allowed.every(name => seen.has(name)), 'GA requires the complete image matrix including DERP Manager')
}
