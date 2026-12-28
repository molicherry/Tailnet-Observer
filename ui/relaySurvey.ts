// This is an untrusted, voluntary local import. It has no effect on
// dashboard accounts, relay state, device settings, or routing.
const outcomes = ['complete', 'timeout', 'expired', 'canceled', 'disabled', 'unverified', 'close_failed'] as const
type Outcome = typeof outcomes[number]
type Site = {
  position: number
  outcome: Outcome
  rounds_started: number
  verified_rounds_ns: number[]
  below_clock_resolution: number
}
export type Survey = {
  group: string
  origin: string
  relays: string[]
  observation: {
    method: 'private_derp_pair_v1'
    consent: 'local_once'
    started_ms: number
    ended_ms: number
    status: 'complete' | 'partial' | 'canceled'
    sites: Site[]
  }
}
const objectWith = (v: unknown, keys: string): v is Record<string, unknown> =>
  typeof v === 'object' && !!v && !Array.isArray(v) && Object.keys(v).join(' ') === keys
const integer = (v: unknown, min: number, max: number): v is number =>
  typeof v === 'number' && Number.isSafeInteger(v) && min <= v && v <= max
export const refID = (v: unknown): v is string => typeof v === 'string' && /^[0-9a-f]{32}$/.test(v) && !/^0+$/.test(v)
const validSite = (x: unknown, index: number, span: number): x is Site => {
  if (!objectWith(x, 'position outcome rounds_started verified_rounds_ns below_clock_resolution') ||
    x.position !== index + 1 || !outcomes.some(outcome => outcome === x.outcome) ||
    !integer(x.rounds_started, 0, 3) || !integer(x.below_clock_resolution, 0, 3) ||
    !Array.isArray(x.verified_rounds_ns) || x.verified_rounds_ns.length > 3 ||
    !x.verified_rounds_ns.every(ns => integer(ns, 1, 2_999_999_999)) ||
    x.verified_rounds_ns.reduce((sum, value) => sum + value, 0) > (span + 1) * 1e6) return false
  const verified = x.verified_rounds_ns.length + x.below_clock_resolution
  return x.rounds_started >= verified && x.rounds_started - verified <= 1 &&
    ((x.outcome === 'complete' || x.outcome === 'close_failed') === (verified === 3))
}
export function validObservation(value: unknown, count: number): value is Survey['observation'] {
  if (!objectWith(value, 'method consent started_ms ended_ms status sites') ||
      value.method !== 'private_derp_pair_v1' || value.consent !== 'local_once' ||
      !integer(value.started_ms, 1, 253_402_300_799_999) ||
      !integer(value.ended_ms, value.started_ms, value.started_ms + 15_000) ||
      !integer(count, 1, 2) || !Array.isArray(value.sites) || value.sites.length !== count) return false
  const span = value.ended_ms - value.started_ms
  if (!value.sites.every((s, i) => validSite(s, i, span))) return false
  const status = value.sites.some(s => s.outcome === 'canceled') ? 'canceled'
    : value.sites.every(s => s.outcome === 'complete') ? 'complete' : 'partial'
  return status === value.status
}

export function parseSurvey(text: string): Survey | null {
  if (!text || text.length > 2048) return null
  const raw = text.trim()
  if (raw.length > 1800 || !/^[a-z0-9"_:,{}[\]]+$/.test(raw)) return null
  try {
    const data: unknown = JSON.parse(raw)
    // Each Full client emits one compact, canonical JSON line. Do not accept
    // adjacent logs, extra fields, duplicate keys or lossy numeric forms.
    if (JSON.stringify(data) !== raw || !objectWith(data, 'group origin relays observation') ||
      !refID(data.group) || !refID(data.origin) || !Array.isArray(data.relays) ||
      data.relays.length < 1 || data.relays.length > 2 || !data.relays.every(refID) ||
      new Set([data.group, data.origin, ...data.relays]).size !== data.relays.length + 2) return null
    return validObservation(data.observation, data.relays.length) ? data as Survey : null
  } catch { return null }
}

export const statusLabel: Record<Outcome, string> = {
  complete: '已核实转发', timeout: '步骤超时', canceled: '已取消', expired: '测量到期',
  unverified: '未核实', disabled: '已禁用', close_failed: '关闭未确认',
}

export function metric(ns: number) {
  return ns < 10000 ? '<0.01 ms' : String(Math.round(ns / 10000) / 100) + ' ms'
}

export function spread(site: Site) {
  const samples = site.verified_rounds_ns
  return samples.length < 2 ? '—' : metric(Math.max(...samples) - Math.min(...samples))
}
