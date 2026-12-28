import { parseSurvey, refID, validObservation, type Survey } from '../../../ui/relaySurvey.ts'
import type { Report } from './model'
import type { PacketDevice, Panel as Approved } from './packet'

export type SurveyAction = `survey:${string}:${string}:${string}`
export interface SurveyPanel {
  devices: PacketDevice[]
  last?: string[]
  result?: Survey['observation']
  comparison?: string
}

// Match both the approved collector view and the selected action. A second
// namespace of short-lived handles prevents confusing a relay with an echo.
export function surveyPanel(report: Report | undefined, approved?: Approved): SurveyPanel | undefined {
  const s = report?.survey
  const at = report && Date.parse(report.at)
  if (!approved || !s || !at || !Array.isArray(s.devices) || !s.devices.length ||
      s.devices.length !== approved.devices.length ||
      !Object.keys(s).every(k => ['devices', 'last', 'result', 'comparison'].includes(k))) return
  const keys = new Set<string>()
  const echoes = new Set(approved.devices.map(d => d.key))
  for (const [i, d] of s.devices.entries()) {
    if (!d || Object.keys(d).length !== 2 || typeof d.key !== 'string' || !refID(d.key) || keys.has(d.key) ||
        echoes.has(d.key) || approved.devices[i].name !== d.name) return
    keys.add(d.key)
  }
  const { last, result, comparison } = s
  if (last === undefined && result === undefined && comparison === undefined) return s
  if (!Array.isArray(last) || new Set(last).size !== last.length || !last.every(ref => keys.has(ref)) ||
      !validObservation(result, last.length) || result.status === 'canceled' ||
      result.ended_ms > at || at - result.ended_ms >= 300000) return
  if (comparison !== undefined) {
    if (typeof comparison !== 'string') return
    const parsed = parseSurvey(comparison)
    if (!parsed || JSON.stringify(parsed.observation) !== JSON.stringify(result) || JSON.stringify(parsed) !== comparison) return
  }
  return s
}

export function requestSurvey(s: SurveyPanel, a: string, b: string, pair: boolean, code: string): SurveyAction | undefined {
  const match = (key: string) => refID(key) && s.devices.some(d => d.key === key)
  if (!match(a) || (b && (!match(b) || a === b)) || (pair && !refID(code))) return
  return `survey:${a}:${b}:${pair ? code : ''}`
}
