export const actions = ['preflight', 'healthcheck', 'start', 'stop'] as const
export type RelayAction = typeof actions[number]
export interface RelayNode {
  node: string
  state: 'running' | 'stopped' | 'login' | 'unavailable' | 'unverified' | 'conflict'
  version: string
  endpoint?: string
  revision: string
  since?: number
  checked?: number
  seen: number
  counters?: {
    clients: number
    received_bytes: number
    sent_bytes: number
    received_packets: number
    sent_packets: number
    denied: number
  }
}
export interface RelayDraft { node: string; action: RelayAction; revision: string }
export interface RelayPlan extends RelayDraft {
  id: string
  digest: string
  phase: 'awaiting_approval' | 'approved' | 'awaiting_commit' | 'confirming' | 'completed' | 'failed' | 'cancelled' | 'rollback_pending' | 'reconciling' | 'rolled_back'
  issued: number
  expires: number
  deadline?: number
}
export interface RelayBudget {
  limit_gib: number
  direction: 'out' | 'both'
  cycle_day: number
  offset_minutes: number
}
export interface RelayMonth {
  node: string
  revision: string
  version: number
  budget: RelayBudget
  start: number
  end: number
  last: number
  current: boolean
  covered_seconds: number
  gaps: number
  resets: number
  received_bytes: string
  sent_bytes: string
  counted_bytes: string
  percent: number
  level: 'unknown' | 'off' | 'tracking' | 'warning' | 'critical' | 'exceeded'
}
export interface Relays {
  usage?: RelayMonth[]
  status: 'ready' | 'unavailable'
  data?: { nodes: RelayNode[]; plans: RelayPlan[]; now: number }
}
export function findMonth(value: Relays | null, n: RelayNode) {
  return value?.usage?.find(m => m.node === n.node && m.revision === n.revision)
}
export function budgetValid(b: RelayBudget) {
  return Number.isInteger(b.limit_gib) && b.limit_gib >= 0 && b.limit_gib <= 1048576 &&
    (b.direction === 'out' || b.direction === 'both') && Number.isInteger(b.cycle_day) &&
    b.cycle_day >= 1 && b.cycle_day <= 31 && Number.isInteger(b.offset_minutes) &&
    b.offset_minutes >= -720 && b.offset_minutes <= 840 && b.offset_minutes % 15 === 0
}

export function offsetLabel(minutes: number) {
  const two = (v: number) => String(v).padStart(2, '0')
  const value = Math.abs(minutes)
  return 'UTC' + (minutes < 0 ? '−' : '+') + two(Math.floor(value / 60)) + ':' + two(value % 60)
}
export function monthlyBytes(raw: string) {
  if (typeof raw !== 'string' || !/^(0|[1-9][0-9]{0,18})$/.test(raw)) return '—'
  const bytes = BigInt(raw)
  if (bytes > 9223372036854775807n) return '—'
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB', 'EiB']
  let unit = 0, divisor = 1n
  while (bytes >= divisor * 1024n && unit < units.length - 1) { unit++; divisor *= 1024n }
  const rounded = (100n * bytes + divisor / 2n) / divisor
  return String(Number(rounded) / 100) + ' ' + units[unit]
}
export function quotaPercent(m: RelayMonth) {
  if (!m.covered_seconds || !m.budget.limit_gib) return '—'
  if (m.percent >= 100) return '≥100%'
  if (!m.percent && m.counted_bytes !== '0') return '<1%'
  return m.percent + '%'
}
export function budgetCurrent(m: RelayMonth, now: number) {
  return m.current === true && m.start <= now && m.last <= now && now < m.end && now - m.last <= 90
}
export const states = {
  running: '正在监听', stopped: '已停止', login: '等待入网', unavailable: '中继无响应',
  unverified: '身份核验失败', conflict: '监听失败',
} as const
export const labels = { preflight: '部署预检', healthcheck: '健康检查', start: '启动中继', stop: '停止中继' } as const
export const phases = {
  awaiting_approval: '等待独立审批', approved: '已批准，等待执行', awaiting_commit: '试运行，等待确认',
  confirming: '已确认，等待回执', completed: '已完成', failed: '未完成', cancelled: '已取消',
  rollback_pending: '等待核对回退', reconciling: '核对最终回执', rolled_back: '已回退',
} as const
export function heartbeat(n: RelayNode, now: number) {
  return Number.isSafeInteger(n.seen) && n.seen > 0 && Number.isSafeInteger(now) && now >= n.seen && now - n.seen < 45
}
// Same observation and receipt windows as derp.Node.Current.
function checkIssue(n: RelayNode, now: number) {
  const t = n.checked
  if (t === undefined || !Number.isSafeInteger(t) || t <= 0) return '缺少检查时间'
  if (t - n.seen > 5) return '检查时钟超前'
  if (now - t >= 45) return '检查已过期'
  return ''
}
export function fresh(n: RelayNode, now: number) {
  return heartbeat(n, now) && !checkIssue(n, now)
}
export function reportLabel(n: RelayNode, now: number) {
  if (!heartbeat(n, now)) return 'Runner 失联'
  if (n.state === 'unavailable') return states.unavailable
  return checkIssue(n, now) || states[n.state]
}
export function openPlan(plans: RelayPlan[], node: string) {
  return plans.find(p => p.node === node && ['awaiting_approval', 'approved', 'awaiting_commit', 'confirming', 'rollback_pending', 'reconciling'].includes(p.phase))
}
export function permitted(n: RelayNode, action: RelayAction, now: number, plans: RelayPlan[]) {
  if (!fresh(n, now) || openPlan(plans, n.node)) return false
  if (action === 'preflight') return n.state !== 'unavailable'
  if (action === 'start') return n.state === 'stopped'
  return (action === 'stop' || action === 'healthcheck') && n.state === 'running'
}
export function size(b?: number): string {
  if (b === undefined || !Number.isSafeInteger(b) || b < 0) return '—'
  let n = b
  let i = 0
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB']
  while (n >= 1024 && i + 1 < units.length) { n /= 1024; i++ }
  return String(+n.toFixed(i ? 2 : 0)) + ' ' + units[i]
}
