// Read-only preflight. Never run code from the tag or from the downloaded
// receipt. The workflow checks out main, and reads tag contents with Git.
import { execFileSync } from 'node:child_process'
import { appendFileSync, lstatSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { p0, verifyReceipt } from './acceptance.mjs'
import { releasePage } from './release-page.mjs'
import { canonical, hash, publicationDocs, readEvidence, requireThat, sums, verifyManifest, version } from './manifest.mjs'

function command(cwd, program, args) {
  return execFileSync(program, args, { cwd, encoding: 'utf8', windowsHide: true,
    stdio: ['ignore', 'pipe', 'pipe'], timeout: 60_000, maxBuffer: 4 << 20 })
}

function changelog(text, tag) {
  const matches = [...text.replaceAll('\r\n', '\n').matchAll(/^## \[v?([^\]]+)\] - (\d{4}-\d{2}-\d{2})\n([\s\S]*?)(?=^## |(?![\s\S]))/gm)]
    .filter(m => m[1] === tag.slice(1))
  requireThat(matches.length === 1 && matches[0][3].trim(), 'Missing, empty or duplicate version in changelog')
  const date = matches[0][2]
  const instant = Date.parse(date + 'T00:00:00Z')
  requireThat(Number.isFinite(instant) && new Date(instant).toISOString().slice(0, 10) === date, 'Invalid changelog date')
  return date
}

export function resolveTag(cwd, event) {
  const { channel, tag, repository, trigger, ref, sha } = event
  const { beta } = version(channel, tag)
  requireThat(/^[\w.-]+\/[\w.-]+$/.test(repository) && /^[a-f0-9]{40}$/.test(sha), 'Invalid workflow identity')
  const git = (...args) => command(cwd, 'git', args)
  const tagRef = 'refs/tags/' + tag
  const object = git('rev-parse', '--verify', tagRef).trim()
  requireThat(git('cat-file', '-t', object).trim() === 'tag', 'An annotated tag is required')
  const header = git('cat-file', 'tag', object).split('\n')
  const commit = header[0].slice('object '.length)
  requireThat(header[0] === 'object ' + commit && /^[a-f0-9]{40}$/.test(commit) &&
    header[1] === 'type commit' && header[2] === 'tag ' + tag, 'Tag must name a commit directly with its own name')
  const head = git('rev-parse', 'HEAD').trim()
  requireThat(head === git('rev-parse', 'refs/remotes/origin/main').trim(), 'Expected trusted main checkout')
  const manual = trigger === 'workflow_dispatch' && ref === 'refs/heads/main' && head === sha
  const pushed = beta && trigger === 'push' && ref === tagRef && (commit === sha || object === sha)
  requireThat(manual || pushed, 'Unexpected triggering ref or revision')
  requireThat(git('rev-list', '--first-parent', head).trim().split('\n').includes(commit), 'Tag is not on main')
  const date = changelog(git('show', commit + ':CHANGELOG.md'), tag)
  requireThat(date === changelog(git('show', commit + ':docs/zh-CN/CHANGELOG.md'), tag), 'Changelog dates differ')
  return { repository, channel, tag, commit, object, date }
}

export function bindRun(target, run) {
  requireThat(run?.path === '.github/workflows/ci.yml' && run.event === 'push' &&
    run.head_branch === 'main' && run.head_sha === target.commit &&
    run.repository?.full_name === target.repository && run.status === 'completed' &&
    run.conclusion === 'success' && Number.isSafeInteger(run.id) && run.id > 0 &&
    Number.isSafeInteger(run.run_attempt) && run.run_attempt > 0, 'Latest main CI run is missing, stale or unsuccessful')
  return { ...target, run: run.id, attempt: run.run_attempt }
}

function fetchRuns(query) {
  return JSON.parse(command('.', 'gh', ['api', '--method', 'GET', query]))
}

export function trustedRun(target, getRuns = fetchRuns) {
  const query = 'repos/' + target.repository + '/actions/workflows/ci.yml/runs?branch=main&event=push&per_page=1&head_sha=' + target.commit
  const response = getRuns(query)
  return bindRun(target, response.workflow_runs?.[0])
}

// Count only files declared by a verified manifest. A Beta preview without
// evidence has no known inventory, even if we know the full GA target matrix.
function signedInventory(files) {
  const counts = { linux: 0, windows: 0, android: 0, documents: 0, sources: 0, imageIndexes: 0 }
  for (const { name } of files) {
    if (publicationDocs.includes(name)) counts.documents++
    else if (name === 'IMAGES.json') counts.imageIndexes++
    else if (name.startsWith('gpl-source-')) counts.sources++
    else if (name.includes('_linux_')) counts.linux++
    else if (name.includes('_windows_') || name.startsWith('Observer-Setup-')) counts.windows++
    else if (name.startsWith('FlClash-Observer-')) counts.android++
    else throw new Error('Missing platform in release inventory')
  }
  return { ...counts, products: counts.linux + counts.windows + counts.android, total: files.length }
}

export function plan(target, bytes, evidence = null) {
  const { beta, milestone } = version(target.channel, target.tag)
  const ci = verifyReceipt(bytes, target)
  const context = { ...target, ciSHA256: hash(bytes) }
  const blockers = Object.keys(ci.findings).filter(name => ci.findings[name] > 0)
  requireThat(beta || !blockers.length, 'Security findings block stable preflight')
  requireThat(beta || evidence, 'Stable preflight requires independent signed evidence')
  let m
  if (evidence) {
    m = verifyManifest(evidence.manifest, evidence.signature, evidence.publicKey, context)
    requireThat(evidence.checksums.equals(Buffer.from(sums(m.files))), 'Evidence checksums disagree')
  }
  return {
    mode: 'ci-only', publishes: false,
    release: { tag_name: target.tag, target_commitish: target.commit, name: 'Tailnet Observer ' + target.tag,
      prerelease: beta, make_latest: beta ? 'false' : 'true' },
    channel: target.channel, milestone, repository: target.repository, date: target.date, tagObject: target.object,
    ci: { run: target.run, attempt: target.attempt, sha256: context.ciSHA256 },
    securityReviewRequired: blockers, pendingP0: p0.filter(id => !m?.acceptance[id]),
    signedInventory: m ? signedInventory(m.files) : null,
    releaseNotesMarkdown: releasePage(target, m, beta, milestone),
    signedManifestSHA256: m ? hash(evidence.manifest) : null, payloadBytesCheckedInCI: false,
  }
}

function read(path, limit) {
  const stat = lstatSync(path)
  requireThat(stat.isFile() && stat.nlink === 1 && stat.size > 0 && stat.size <= limit, 'Invalid preflight input')
  return readFileSync(path)
}

function archive(cwd, target, publicKey) {
  const root = join(cwd, 'release-evidence')
  const dir = join(root, target.tag)
  for (const path of [root, dir]) {
    const entry = lstatSync(path, { throwIfNoEntry: false })
    if (!entry && target.channel === 'beta') return null
    requireThat(entry?.isDirectory(), 'Missing or invalid release evidence directory')
  }
  return readEvidence(dir, publicKey)
}

export function preflight(cwd, env, mode, getRuns = fetchRuns) {
  const target = resolveTag(cwd, { channel: env.RELEASE_CHANNEL, tag: env.RELEASE_TAG,
    repository: env.GITHUB_REPOSITORY, sha: env.GITHUB_SHA, ref: env.GITHUB_REF, trigger: env.GITHUB_EVENT_NAME })
  const selected = trustedRun(target, getRuns)
  const dir = env.RUNNER_TEMP
  if (mode === 'resolve') {
    appendFileSync(env.GITHUB_OUTPUT, 'run=' + selected.run + '\nattempt=' + selected.attempt + '\n')
  } else {
    requireThat(mode === 'plan', 'Use resolve or plan')
    const bytes = read(join(dir, 'verified-ci', 'acceptance.json'), 65536)
    const report = plan(selected, bytes, archive(cwd, target, env.RELEASE_VERIFY_KEY))
    const output = join(dir, 'release-ci')
    mkdirSync(output)
    writeFileSync(join(output, 'release-plan.json'), canonical(report), { flag: 'wx' })
    const files = report.signedInventory
    const summary = ['## ' + target.tag + (report.release.prerelease ? ' · Pre-release' : ' · Stable'),
      'CI preview only. No tag, release, image or deployment was created.',
      files
        ? `Signed inventory lists ${files.products} product files (Linux ${files.linux}, Windows ${files.windows}, Android ${files.android}) and ${files.total} files in total.`
        : 'No signed inventory supplied. The number of candidate files is unknown.',
      'Tested commit ' + target.commit, 'Main run ' + selected.run + ', attempt ' + selected.attempt,
      'P0 items without signed evidence — ' + (report.pendingP0.join(', ') || 'none'),
      'Security review required — ' + (report.securityReviewRequired.join(', ') || 'none'),
      'Payload verification and an independent publication decision remain separate.', '']
    if (report.releaseNotesMarkdown) {
      summary.push('<details><summary>发布页草稿 · Copy Markdown after verification</summary>',
        '```markdown\n' + report.releaseNotesMarkdown.trim() + '\n```', '</details>')
    }
    appendFileSync(env.GITHUB_STEP_SUMMARY, summary.join('\n\n'))
  }
}

if (import.meta.main) {
  try {
    preflight('.', process.env, process.argv[2])
  } catch (err) {
    // Never log external process output, raw tag bodies or untrusted evidence.
    console.error('Release preflight failed.', err.name === 'Error' && !err.cmd && !err.code
      ? err.message : 'Review the annotated tag, main CI receipt, public key and evidence files.')
    process.exitCode = 1
  }
}
