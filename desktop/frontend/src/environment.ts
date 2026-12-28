import { utcNanos } from '../../../ui/measurement.ts'
import type { Report } from './model'

const discoveries = { detected: '发现', unseen: '本次未发现', unknown: '未知' }
const mappings = { varies: '随目标变化', unchanged: '本次未见变化', unknown: '缺少证据' }
type Family = 'reply' | 'no-reply' | 'unknown'

export interface CachedNetwork {
  at: string
  udp4: Family; udp6: Family
  regions4: number; regions6: number
  mapping: keyof typeof mappings
  upnp: keyof typeof discoveries; pmp: keyof typeof discoveries; pcp: keyof typeof discoveries
}

function family(code: Family, count: number) {
  if (!Number.isInteger(count) || count < 0 || count > 65535) return
  if (count > 0) return code === 'reply' ? { label: '收到回应', detail: count + ' 个区域', tone: 'verified' } : undefined
  if (code === 'no-reply') return { label: '未见回应', detail: '已尝试发送', tone: 'quiet' }
  if (code === 'unknown') return { label: '缺少证据', detail: '无法判断', tone: 'neutral' }
}

// This is the last known daemon-wide observation at snapshot time. Show
// neither counts nor labels for unknown, contradictory or stale schemas.
export function describeNetwork(report: Report) {
  const n = report.environment
  if (!n || report.network?.state !== 'Running' || Object.keys(n).length !== 9) return
  const checked = utcNanos(n.at)
  const snapshot = utcNanos(report.at)
  if (checked === undefined || snapshot === undefined || checked > snapshot ||
      snapshot - checked >= 900_000_000_000n || !n.at.endsWith('Z')) return
  const v4 = family(n.udp4, n.regions4)
  const v6 = family(n.udp6, n.regions6)
  if (!v4 || !v6 || typeof n.mapping !== 'string' || !Object.hasOwn(mappings, n.mapping) ||
      (n.regions4 === 0 && n.mapping !== 'unknown')) return
  const protocols = [['UPnP', n.upnp], ['NAT-PMP', n.pmp], ['PCP', n.pcp]] as const
  if (!protocols.every(([, code]) => typeof code === 'string' && Object.hasOwn(discoveries, code))) return
  return {
    at: new Date(Number(checked / 1_000_000n)).toLocaleString('zh-CN', { hour12: false }),
    families: [{ ip: 'IPv4', ...v4 }, { ip: 'IPv6', ...v6 }],
    mapping: mappings[n.mapping],
    protocols: protocols.map(([name, code]) => ({ name, result: discoveries[code] })),
  }
}
