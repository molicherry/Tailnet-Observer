import { strict as assert } from 'node:assert'
import { readFileSync } from 'node:fs'
import test from 'node:test'

// Report build inputs only. Support, rollout and field-test claims still
// need review against the signed artifacts and their own platform evidence.
const read = name => readFileSync(new URL('../../' + name, import.meta.url), 'utf8').replaceAll('\r\n', '\n')
const constant = (source, name) => {
  const matches = [...source.matchAll(new RegExp('^[ \\t]*(?:const )?' + name + '[ \\t]*=[ \\t]*("[^"\\n]+"|\\d+)[ \\t]*$', 'gm'))]
  assert.equal(matches.length, 1, 'Expected one literal for ' + name)
  return String(JSON.parse(matches[0][1]))
}

const pins = read('scripts/internal/pinned/official.go')
const profiles = read('internal/ingest/full.go')
const upstream = prefix => {
  const module = constant(pins, prefix + 'Module')
  assert.match(module, /^tailscale\.com@v\d+\.\d+\.\d+$/)
  return [module.split('@')[1], constant(pins, prefix + 'Revision')]
}
const base = upstream('Official')
const windows = upstream('Windows')
// The shipping Linux build stages an isolated module. The receiver's
// base module stays at the revision needed for the original profiles.
const linux = windows
const platforms = [
  ['Linux', ...linux, constant(profiles, 'LinuxFullVersion')],
  ['Windows', ...windows, constant(profiles, 'WindowsFullVersion')],
  ['Android', ...windows, constant(profiles, 'AndroidFullVersion')],
]
const code = s => '\x60' + s + '\x60'
const rows = platforms.map(([platform, ...parts]) => '| ' + platform + ' | ' + parts.map(code).join(' | ') + ' |')
const build = constant(read('internal/buildversion/version.go'), 'Current')
const schema = constant(read('pkg/protocol/model.go'), 'CurrentSchemaVersion')
const history = constant(read('internal/storage/store.go'), 'serverSchema')
const mobile = read('android/full/AndroidManifest.xml')
const toolchain = read('integrations/tsnetserver/go.mod').match(/^go (\d+\.\d+\.\d+)$/m)[1]

function checkMatrix(markdown) {
  assert.deepEqual(markdown.split('\n').filter(line => /^\| (Linux|Windows|Android) \|/.test(line)), rows, 'Unexpected Full profile or upstream pin')
  assert.ok(markdown.includes('**Observer ' + code(build) + ' '), 'Observer version mismatch')
  assert.ok(markdown.includes('Go ' + code(toolchain)), 'Runtime toolchain mismatch')
  const legacy = markdown.split('\n').filter(line => /^- \*\*(Receiver first\.|接收端先行。)\*\*/.test(line))
  assert.equal(legacy.length, 1, 'Missing receiver upgrade guidance')
  for (const token of [constant(profiles, 'FullVersion'), constant(profiles, 'AndroidLegacyVersion'), ...base]) {
    assert.ok(legacy[0].includes(code(token)), 'Missing or swapped older profile or revision')
  }
  const platform = markdown.split('\n').find(line => line.includes('arm64-v8a'))
  const manifest = ['minSdkVersion', 'targetSdkVersion', 'package'].map(name => mobile.match(new RegExp('\\b' + name + '="([^"]+)"'))[1])
  const inline = line => [...line.matchAll(/\x60([^\x60\n]+)\x60/g)].map(match => match[1])
  assert.deepEqual(inline(platform), manifest, 'Unexpected Android SDK range or development package')
  const versions = markdown.split('\n').find(line => /^- \*\*(Data\.|数据。)\*\*/.test(line))
  assert.deepEqual(inline(versions), [schema, history], 'Unexpected wire or history schema')
}

test('both compatibility matrices follow the runtime, writer profiles and pinned cores', () => {
  assert.equal(constant(profiles, 'FullRevision'), base[1])
  for (const field of ['Module', 'Revision', 'Sum']) {
    assert.match(pins, new RegExp('^[ \\t]*Linux' + field + '[ \\t]*=[ \\t]*Windows' + field + '[ \\t]*$', 'm'))
  }
  assert.match(profiles, /^\s*LinuxFullRevision\s*=\s*WindowsFullRevision\s*$/m)
  assert.equal(constant(profiles, 'WindowsFullRevision'), windows[1])
  assert.match(profiles, /^\s*AndroidFullRevision\s*=\s*WindowsFullRevision\s*$/m)
  for (const [dir, [version]] of [['desktop', windows], ['integrations/tsnetserver', base]]) {
    const mod = read(dir + '/go.mod')
    assert.ok(mod.includes('\n\t' + 'tailscale.com ' + version + '\n'), dir + ' core mismatch')
    assert.ok(mod.includes('\ngo ' + toolchain + '\n'), dir + ' toolchain mismatch')
  }
  for (const file of ['COMPATIBILITY.md', 'docs/zh-CN/COMPATIBILITY.md']) checkMatrix(read(file))
})

test('a stale, swapped, absent or repeated platform claim cannot satisfy the matrix', () => {
  const text = read('COMPATIBILITY.md')
  for (const line of rows) {
    assert.throws(() => checkMatrix(text.replace(line, '')))
    assert.throws(() => checkMatrix(text + '\n' + line))
  }
  assert.throws(() => checkMatrix(text.replace(windows[1], base[1])))
  assert.throws(() => checkMatrix(text.replace(code(constant(profiles, 'LinuxFullVersion')), code(constant(profiles, 'FullVersion')))))
  for (const token of [constant(profiles, 'FullVersion'), constant(profiles, 'AndroidLegacyVersion'), ...base]) {
    assert.throws(() => checkMatrix(text.replace(code(token), code('unknown'))))
  }
  assert.throws(() => checkMatrix(text.replace(code(build), code('unknown'))))
  assert.throws(() => checkMatrix(text.replace(code(toolchain), code('unknown'))))
})
