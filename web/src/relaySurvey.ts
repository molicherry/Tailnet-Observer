import { refID, type Survey } from '../../ui/relaySurvey.ts'
export { parseSurvey, statusLabel, metric, spread } from '../../ui/relaySurvey.ts'

type Site = Survey['observation']['sites'][number]
type Stage = 'setup' | 'first_round'
type TimeoutClue = { stage: Stage; control: boolean }
export type Pair = { a: number; b: number; estimate: number | null; timeout?: TimeoutClue }
export type PairResult = { warning: string; pairs: Pair[] }
const refuse = (warning: string): PairResult => ({ warning, pairs: [] })
function middle(v: Site) {
  if (v.outcome !== 'complete' || v.verified_rounds_ns.length !== 3) return null
  return [...v.verified_rounds_ns].sort((a, b) => a - b)[1]
}
// Outcomes are not authenticated. In particular, a timeout before any
// round may be local authorization or verification, not failed forwarding.
function stage(site: Site): Stage | undefined {
  if (site.outcome !== 'timeout' || site.below_clock_resolution || site.verified_rounds_ns.length) return
  if (site.rounds_started === 0) return 'setup'
  if (site.rounds_started === 1) return 'first_round'
}

export function matchSurvey(a: Survey | null, b: Survey | null): PairResult {
  if (!a || !b) return refuse('')
  if (a.group !== b.group) return refuse('两份记录的网络或本轮对照码不同。')
  if (a.origin === b.origin) return refuse('两份记录来自同一台设备。需要另一端独立测量。')
  if (Math.abs(a.observation.started_ms - b.observation.started_ms) > 300_000)
    return refuse('两端开始时间相差超过 5 分钟。请核对时钟和测量时段。')
  if (a.relays.length !== b.relays.length || !a.relays.every(id => b.relays.includes(id)))
    return refuse('两端选择的候选中继不一致。')
  if (a.observation.status === 'canceled' || b.observation.status === 'canceled')
    return refuse('有一端取消了测量，仅展示已有样本。')
  const overlap = Math.max(a.observation.started_ms, b.observation.started_ms)
    < Math.min(a.observation.ended_ms, b.observation.ended_ms)
  const matches = a.relays.map((id, i) => {
    const j = b.relays.indexOf(id)
    return { i, j, left: a.observation.sites[i], right: b.observation.sites[j] }
  })
  const control = matches.some(m => m.left.outcome === 'complete' && m.right.outcome === 'complete')
  return {
    warning: '',
    pairs: matches.map(({ i, j, left, right }) => {
      const x = middle(left), y = middle(right)
      const p: Pair = { a: i + 1, b: j + 1, estimate: x === null || y === null ? null : (x + y) / 2 }
      const phase = stage(left)
      if (overlap && phase && phase === stage(right)) p.timeout = { stage: phase, control }
      return p
    }),
  }
}

export function newPairCode(): string {
  if (!globalThis.crypto?.getRandomValues) return ''
  try {
    const value = Array.from(crypto.getRandomValues(new Uint8Array(16)), n => n.toString(16).padStart(2, '0')).join('')
    return refID(value) ? value : ''
  } catch { return '' }
}
