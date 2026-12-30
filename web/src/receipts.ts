// This endpoint returns UTC RFC3339Nano from Go. Date.parse alone silently
// normalizes invalid days and cannot order two receipts within a millisecond.
export const relationLabel = {
  first: '本组起点',
  session: '采集会话变化',
  gap: '有缓存丢弃记录',
  unordered: '时序待核对',
  unknown: '缺少时序信息',
  advanced: '采样与接收均推进',
} as const
type Relation = keyof typeof relationLabel
export interface DeliveryPoint {
  sampled_at: string
  received_at: string
  relation: Relation
}
export interface DeliveryWindow {
  server_time: string
  samples: DeliveryPoint[]
}

function instant(iso: unknown): string {
  if (typeof iso !== 'string' || !/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?Z$/.test(iso)) return ''
  const ms = Date.parse(iso)
  if (!Number.isFinite(ms) || ms <= 0 || new Date(ms).toISOString().slice(0, 19) !== iso.slice(0, 19)) return ''
  return iso.slice(0, 19) + iso.slice(20, -1).padEnd(9, '0')
}

export function validReceipts(value: unknown): value is DeliveryWindow {
  if (!value || typeof value !== 'object') return false
  const w = value as DeliveryWindow
  const now = instant(w.server_time)
  if (!now || !Array.isArray(w.samples) || w.samples.length > 4) return false
  let previousSample = '', previousReceipt = ''
  for (const p of w.samples) {
    if (!p || typeof p.relation !== 'string' || !Object.hasOwn(relationLabel, p.relation)) return false
    if ((p.relation === 'first') !== !previousSample) return false
    const sample = instant(p.sampled_at), receipt = instant(p.received_at)
    if (!sample || !receipt || sample > now || receipt > now || sample < previousSample) return false
    if (p.relation === 'advanced' && (receipt <= previousReceipt || sample <= previousSample)) return false
    previousSample = sample
    previousReceipt = receipt
  }
  return true
}
