import assert from 'node:assert/strict'
import { test } from 'node:test'
import { surveyPanel, requestSurvey } from '../src/survey.ts'
import { packetPanel } from '../src/packet.ts'
import { parseSurvey, matchSurvey } from '../../../web/src/relaySurvey.ts'
import { testSurvey } from '../../../web/tests/survey-fixture.mjs'

const revision = 'O'.repeat(24)
const code = '1'.repeat(32)
const [a, b, c, d] = Array.from('abcd', s => s.repeat(32))
const devices = (x, y) => [{ key: x, name: 'alpha' }, { key: y, name: 'bravo' }]
function sample() {
  const comparison = testSurvey()
  return {
    at: new Date(comparison.observation.ended_ms).toISOString(),
    controls: { revision, dns: false }, network: { state: 'Running' },
    monitor: { revision, state: 'running', action: 'monitor-stop', registration: 'approved' },
    packet: { devices: devices(a, b), dns: false },
    survey: { devices: devices(c, d), last: [c, d], result: comparison.observation, comparison: JSON.stringify(comparison) },
  }
}
const panel = v => surveyPanel(v, packetPanel(v, revision))

test('relay choices require explicit selection, a live monitor and fresh purpose-specific handles', () => {
  const s = panel(sample())
  assert.ok(s)
  assert.equal(requestSurvey(s, c, '', false, code), 'survey:' + c + '::')
  assert.equal(requestSurvey(s, d, c, true, code), 'survey:' + d + ':' + c + ':' + code)
  for (const input of [
    [c, c, false, ''], [a, d, false, ''], [c, b, false, ''], [c, '', true, ''], ['', d, false, ''],
    [c, d, true, code + 'a'], [c, d, true, '0'.repeat(32)], ['100.64.1.2', c, false, ''],
  ]) assert.equal(requestSurvey(s, ...input), undefined)
  for (const edit of [
    v => v.monitor.registration = 'pending', v => delete v.monitor, v => v.controls.revision = 'other',
    v => v.survey.devices[0].key = a, v => v.survey.devices[1].key = c,
    v => v.survey.devices[1].name = 'moved', v => v.survey.devices[1].name = 2, v => v.survey.devices.pop(),
    v => v.survey.devices[1].ip = 'redacted', v => v.survey.last = [c, c], v => v.survey.last = [a, b],
    v => v.survey.result.sites[0].verified_rounds_ns[0] = 0, v => v.survey.result.sites[0].note = 'invalid',
    v => v.survey.result.sites[0].position++, v => v.survey.result.status = 'partial',
    v => v.survey.result.ended_ms++, v => v.at = new Date(Date.parse(v.at) + 300_000).toISOString(),
    v => v.survey.comparison += ' ', v => v.survey.comparison = JSON.stringify(testSurvey('c', true)),
    v => delete v.survey.result, v => delete v.survey.last,
  ]) {
    const v = sample()
    edit(v)
    assert.equal(panel(v), undefined, edit.toString())
  }
})

test('both clients use the browser comparison schema without requiring a share code for local results', () => {
  const v = sample()
  const desktop = parseSurvey(panel(v).comparison)
  const linux = parseSurvey(JSON.stringify(testSurvey('b', true)))
  const pair = matchSurvey(desktop, linux)
  assert.deepEqual(pair.pairs.map(p => [p.a, p.b, p.estimate]), [[1, 2, 25e6], [2, 1, 74e6]])
  delete v.survey.comparison
  assert.ok(panel(v).result)
  delete v.survey.result
  delete v.survey.last
  assert.equal(panel(v), v.survey)
})
