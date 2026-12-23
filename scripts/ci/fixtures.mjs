// Synthetic inputs for node:test only. No real credentials or field results.
import { strict as assert } from 'node:assert'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { basename, dirname, join, resolve } from 'node:path'
import { jobs, receipt } from './acceptance.mjs'
import { canonical, hash } from './manifest.mjs'
import { roles } from './image-index.mjs'

export function scratch(t) {
  const base = resolve(tmpdir())
  const dir = mkdtempSync(join(base, 'observer-ci-'))
  t.after(() => {
    assert.equal(dirname(resolve(dir)), base)
    assert.match(basename(dir), /^observer-ci-[a-zA-Z0-9]+$/)
    rmSync(dir, { recursive: true })
  })
  return dir
}

export const context = {
  repository: 'example/observer', commit: 'a'.repeat(40), ref: 'refs/heads/main',
  event: 'push', run: 135, attempt: 2,
}

export function results() {
  return Object.fromEntries(jobs.map(name => [name, { result: 'success', outputs: { findings: '0' } }]))
}

export function bytes(c = context, needs = results()) {
  return Buffer.from(canonical(receipt(c, needs)))
}

export function imageIndex(tag, names = [...Object.keys(roles), 'observer-derp-manager']) {
  return { schema: 'observer-images-v1', namespace: 'registry.example.invalid/observer', tag,
    images: names.map(name => ({ name, digest: 'sha256:' + hash(name),
      platforms: { 'linux/amd64': 'sha256:' + hash(name + 'amd64'), 'linux/arm64': 'sha256:' + hash(name + 'arm64') } })) }
}
