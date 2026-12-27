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
export interface Relays {
  status: 'ready' | 'unavailable'
  data?: { nodes: RelayNode[]; plans: RelayPlan[]; now: number }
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
export function fresh(n: RelayNode, now: number) {
  return now >= n.seen && now - n.seen < 45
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
