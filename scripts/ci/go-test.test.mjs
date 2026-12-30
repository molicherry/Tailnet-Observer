import { strict as assert } from 'node:assert'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { coverageSummary } from './coverage.mjs'
import { failureSummary, passiveStage, suites, verifyTests } from './go-test.mjs'

test('report statement-weighted coverage with the package guides, without credit for unmeasured code', () => {
  const module = 'example.invalid/project'
  const lines = ['mode: set', ...['pkg/protocol', 'internal/diagnostics', 'pkg/sdk', 'internal/server', 'internal/storage']
    .flatMap(pkg => [module + '/' + pkg + '/one.go:1.1,2.1 3 1', module + '/' + pkg + '/two.go:3.1,4.1 1 0'])]
  const summary = coverageSummary(lines.join('\r\n') + '\r\n', module)
  assert.match(summary, /coverage · 75\.0%/)
  assert.match(summary, /pkg\/protocol \| 75\.0% \| 80% \| Below guide/)
  assert.match(summary, /internal\/storage \| 75\.0% \| 70% \| Meets guide/)
  assert.match(summary, /internal\/manager \| — \| 80% \| No measured statements/)
  assert.throws(() => coverageSummary(lines.slice(0, -2).join('\n'), module), /Missing profile/)
  assert.throws(() => coverageSummary(lines.join('\n') + '\ninvalid', module))
  assert.throws(() => coverageSummary('mode: set\n', module))
})

test('each targeted job must actually run its named Go tests, without skipped or partial results', () => {
  const workflow = readFileSync(new URL('../../.github/workflows/ci.yml', import.meta.url), 'utf8')
  const used = [...workflow.matchAll(/scripts\/ci\/go-test\.mjs ([a-z]+) /g)].map(m => m[1])
  assert.deepEqual(used.sort(), Object.keys(suites).sort())
  const event = (Test, Action = 'pass') => JSON.stringify({ Package: 'fixture', Test, Action }) + '\n'
  for (const [suite, names] of Object.entries(suites)) {
    const events = names.map(n => event('Test' + n)).join('')
    const pkg = event(undefined)
    assert.equal(verifyTests(suite, events + pkg), names.length)
    for (const invalid of [
      pkg, events, events + event('TestOther', 'fail') + pkg, events.repeat(2) + pkg,
      events.replace('"pass"', '"skip"') + pkg, events + 'invalid\n' + pkg,
    ]) assert.throws(() => verifyTests(suite, invalid))
  }
})

test('Linux offline journal lab requires the signed upgrade, all interrupts and an intact container pipeline', () => {
  const workflow = readFileSync(new URL('../../.github/workflows/ci.yml', import.meta.url), 'utf8').replaceAll('\r', '')
  const step = workflow.split('      - name: Exercise the migration journal,')[1].split('      - name:')[0]
  assert.match(step, /shell: bash\n +run: \|\n +set -euo pipefail\n/)
  assert.match(step, /-tags=integration,migrationlab .*\.\/cmd\/observer-migrate/)
  assert.match(step, /docker run --rm --network=none --read-only --cap-drop=ALL /)
  assert.match(step, /exec \/lab\/run -test\.v=test2json -test\.timeout=45s' \|\n +node scripts\/ci\/go-test\.mjs migrationlab --offline-container/)
  const required = suites.migrationlab
  assert.equal(required.filter(name => name.startsWith('LinuxInterruptProcess/')).length, 22)
  assert.ok(required.includes('LinuxUpdateAgentUnitExchange'))
  const native = readFileSync(new URL('../../cmd/observer-migrate/update_native_linux_test.go', import.meta.url), 'utf8')
  const names = [...native.matchAll(/^func Test(\w+)\(t \*testing\.T\)/gm)].map(m => m[1])
  assert.deepEqual(names, ['LinuxUpdatePrivateInventory', 'LinuxUpdateSeparateOperatorAndAtomicExchange'])
  for (const name of names) assert.ok(required.includes(name))
})

test('only disclose fixed lab stages for an exact passive smoke counter line', () => {
  const line = { Action: 'output', Package: 'github.com/molicherry/Tailnet-Observer/test/phase3',
    Test: 'TestPassiveSmoke/agent-full',
    Output: '    passive_test.go:319: writer=0 connects=2 errors=1 wsa_timeout=1 deadlines=0 slow_connects=1 worst_ms=1052 challenges=0 registrations=0 uploads=0\n' }
  assert.equal(passiveStage(line), 'loopback system timeout')
  const failed = JSON.stringify({ ...line, Action: 'fail' })
  assert.deepEqual(failureSummary('telemetry', JSON.stringify(line) + '\n' + failed),
    [line.Test, [line.Test + ' loopback system timeout']])
  const read = output => passiveStage({ ...line, Output: output })
  const ok = line.Output.replace('errors=1 wsa_timeout=1', 'errors=0 os_timeout=0')
  const registered = ok.replace('registrations=0', 'registrations=1')
  assert.equal(read(ok), 'registration not observed')
  assert.equal(read(registered), 'upload not observed')
  assert.equal(read(registered.replace('uploads=0', 'uploads=1')), 'upload reached handler')
  assert.equal(read(ok.replace('connects=2', 'connects=0')), 'no dial recorded')
  assert.equal(read(line.Output.replace('wsa_timeout=1', 'wsa_timeout=0')), 'loopback dial error')
  assert.equal(read(line.Output.replace('wsa_timeout=1 deadlines=0', 'os_timeout=0 deadlines=1')), 'loopback deadline')
  for (const bad of [{ Package: 'other' }, { Test: 'TestPassiveSmoke/other' }, { Action: 'fail' },
    { Output: 'untrusted ' + ok }, { Output: ok + 'extra' }, { Output: line.Output.replace('errors=1', 'errors=0') },
    { Output: ok.repeat(3) }, { Output: null }]) assert.equal(passiveStage({ ...line, ...bad }), undefined)
})

test('a package or parent pass cannot replace a required scenario', () => {
  for (const [suite, scenario] of [
    ['android', 'StandaloneReadback/duplicate-lib/arm64-v8a/libobserver.so'],
    ['android', 'StandaloneReadback/mutate-assets/licenses.txt'],
    ['android', 'StandaloneReadback/tail-classes.dex'],
    ['telemetry', 'PassiveSmoke/agent-lite'],
    ['telemetry', 'PassiveSmoke/agent-full'],
    ['telemetry', 'PassiveSmoke/agent-embedded'],
    ['telemetry', 'FullFeedbackBudget'],
    ['selector', 'ObserverFailbackDoesNotMixReasons'],
    ['selector', 'ObserverFailbackStartsFreshOnRecovery'],
    ['selector', 'ObserverFailbackAlternatingAndUnavailable'],
    ['localapi', 'ObserverDecisionReadOnly'],
    ['transport', 'ObserverIdentityRotationDiscardsPendingAndActiveGrants'],
    ['path', 'ObserverPathAutomatic/jitter'],
    ['path', 'ObserverPathNoUsableImprovement/over_budget'],
    ['relay', 'LocalEnrollmentOverPrivateControl/approval'],
    ['runner', 'CycleRollbackBeforeDelivery'],
    ['runner', 'RollbackRetryAfterWriteRefusal'],
    ['runner', 'TrialRollbackWriteFailure/start/conflict'],
    ['runner', 'TrialRollbackWriteFailure/stop/expired'],
    ['manager', 'HistoryTrialMayOnlyBeArchivedAfterReconciliation/rollback'],
    ['manager', 'StaleRelayCannotAuthorize/deliver'],
    ['manager', 'ManagerNeedsCurrentRelayCheck/rolled_back'],
    ['manager', 'RelayCheckMustFollowApproval'],
    ['capacity', 'RelayUsageNeedsCurrentCheck/expired'],
  ]) {
    const event = (name, action) => JSON.stringify({ Package: 'fixture', Test: name && 'Test' + name, Action: action }) + '\n'
    assert.ok(suites[suite].includes(scenario))
    const rest = suites[suite].filter(n => n !== scenario).map(n => event(n, 'pass')).join('')
    const pkg = event(undefined, 'pass')
    for (const partial of ['', event(scenario, 'skip'), event(scenario, 'run'), event(scenario + '#01', 'pass')]) {
      assert.throws(() => verifyTests(suite, rest + partial + pkg))
    }
    assert.equal(verifyTests(suite, rest + event(scenario, 'pass') + pkg), suites[suite].length)
  }
})

test('every private browser test is mandatory in exactly one CI suite', () => {
  const source = readFileSync(new URL('../../web/browser_test.go', import.meta.url), 'utf8')
  const tests = [...source.matchAll(/^func Test(Browser\w*)\(t \*testing\.T\)/gm)].map(m => m[1])
  assert.deepEqual([...suites.dashboard, ...suites.alertbrowser].sort(), tests.sort())
  assert.deepEqual(suites.alertbrowser, ['BrowserAlerts'])
  const events = ['output', 'fail'].map(Action => JSON.stringify({
    Action, Package: 'github.com/molicherry/Tailnet-Observer/web', Test: 'TestBrowserAlerts',
    Output: 'Error: expect(locator).toBeVisible() failed',
  })).join('\n')
  assert.deepEqual(failureSummary('alertbrowser', events),
    ['TestBrowserAlerts', ['TestBrowserAlerts browser assertion failed']])
  assert.deepEqual(failureSummary('dashboard', events), ['', []])
})

test('private browser failures report only fixed listener stages for the correct test', () => {
  const event = { Package: 'github.com/molicherry/Tailnet-Observer/web', Test: 'TestBrowserHostCollector' }
  const failure = {
    ...event, Action: 'output',
    Output: 'Error: page.goto: net::ERR_CONNECTION_TIMED_OUT at http://observer.test:9001/',
  }
  function summary(detail) {
    const lines = [failure, { ...failure, ...detail }, { ...event, Action: 'fail' }]
    return failureSummary('dashboard', lines.map(v => JSON.stringify(v)).join('\n'))[1]
  }
  const label = 'TestBrowserHostCollector browser navigation timeout'
  for (const stage of ['entry handler reached', 'entry handler returned', 'connection accepted without entry', 'no connection accepted']) {
    const Output = '    browser_test.go:89: browser fixture: ' + stage + '\n'
    assert.deepEqual(summary({ Output }), [label + ' (' + stage + ')'])
    assert.deepEqual(summary({ Output, Package: 'other' }), [label])
    assert.deepEqual(summary({ Output, Test: 'TestBrowser' }), [label])
    assert.deepEqual(summary({ Output: Output.trim() + ' extra detail' }), [label])
  }
})

test('dashboard diagnostics identify a stage only for the failed suite and never publish test output', () => {
  const example = { Action: 'output', Package: 'github.com/molicherry/Tailnet-Observer/web', Test: 'TestBrowser',
    Output: '    \x1B[31mError: page.goto: net::ERR_CONNECTION_TIMED_OUT at http://observer.test:54321/#collectors\x1B[39m\r\n' }
  const problem = (event, extra = []) => [JSON.stringify(event), ...extra, JSON.stringify({ ...example, Action: 'fail' })].join('\n')
  const read = (event, extra) => failureSummary('dashboard', problem(event, extra))
  for (const [Output, stage] of [
    [example.Output, 'browser navigation timeout'],
    ['Error: page.goto: net::ERR_CONNECTION_REFUSED at http://observer.test:54321/', 'browser connection refused'],
    ['    Error: expect(locator).toHaveCount(expected) failed', 'browser assertion failed'],
    ['    browser_test.go:296: browser execution did not finish: context deadline exceeded', 'browser process deadline'],
    ['    Test timeout of 60000ms exceeded.', 'browser test deadline'],
  ]) {
    const stream = problem({ ...example, Output }, [JSON.stringify(example)])
    assert.deepEqual(failureSummary('dashboard', stream), ['TestBrowser', ['TestBrowser ' + stage]])
    assert.throws(() => verifyTests('dashboard', stream), /failure/)
  }
  for (const bad of [{ Action: 'skip' }, { Package: 'other' }, { Test: 'TestBrowserHostCollector' },
    { Test: 'TestBrowser/other' }, { Output: null }, { Output: example.Output.repeat(20) },
    { Output: example.Output.replace('observer.test', 'other.invalid') },
    { Output: 'injected context ' + example.Output }, { Output: '    Test timeout of 123ms exceeded. confidential' }]) {
    assert.deepEqual(read({ ...example, ...bad }), ['TestBrowser', []])
  }
  assert.deepEqual(failureSummary('dashboard', JSON.stringify(example)), ['', []])
  assert.deepEqual(failureSummary('dashboard', 'bad\nnull\n' + JSON.stringify({ Action: 'fail', Test: 'TestOtherUntrusted' })), ['', []])
  assert.deepEqual(failureSummary('telemetry', problem(example)), ['', []])
})
