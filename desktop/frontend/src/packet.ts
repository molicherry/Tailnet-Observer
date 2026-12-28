import type { Report } from './model'

export type CheckAction = `packet:${ 'ip' | 'dns' }:${string}`
export interface PacketDevice { key: string; name: string }
export interface Echo {
  bytes: number
  outcome: 'reply' | 'timeout' | 'too_big'
  rttUs?: number
}
const paths = { direct_ipv4: 'IPv4 直连', direct_ipv6: 'IPv6 直连', derp: 'DERP 中继', peer_relay: '对端中继', unknown: '有变化或未核实' }
const family = { match: '地址一致', other: '地址不符', mixed: '多类地址', fake: '仅 FakeIP', missing: '无结果' }
type Family = keyof typeof family
interface DNS { status: 'not_checked' | 'skipped' | 'no_answer' | 'resolved'; ipv4?: Family; ipv6?: Family }
export interface PacketResult {
  method: 'icmp4_df_1'
  status: 'complete'
  started: number
  ended: number
  selected: keyof typeof paths
  echoes: Echo[]
  dns: DNS
}
export interface Panel { devices: PacketDevice[]; dns: boolean; last?: string; result?: PacketResult }

const exact = (value: object, allowed: string[]) =>
  value && typeof value === 'object' && !Array.isArray(value) &&
    Object.keys(value).every(k => allowed.includes(k))
const choice = (s: unknown, options: object) => typeof s === 'string' && Object.hasOwn(options, s)

function validDNS(d: DNS) {
  if (!exact(d, ['status', 'ipv4', 'ipv6'])) return false
  if (d.status === 'resolved')
    return choice(d.ipv4, family) && choice(d.ipv6, family) && d.ipv6 !== 'fake' &&
      !(d.ipv4 === 'missing' && d.ipv6 === 'missing')
  return (d.status === 'not_checked' || d.status === 'skipped' || d.status === 'no_answer') &&
    d.ipv4 === undefined && d.ipv6 === undefined
}

function validResult(r: PacketResult, now: number) {
  if (!exact(r, ['method', 'status', 'started', 'ended', 'selected', 'echoes', 'dns']) ||
      r.method !== 'icmp4_df_1' || r.status !== 'complete' || !choice(r.selected, paths) ||
      !Number.isSafeInteger(r.started) || !Number.isSafeInteger(r.ended) ||
      r.started < 1 || r.started > r.ended || r.ended - r.started > 9000 ||
      r.ended > now || now - r.ended >= 300000 || !validDNS(r.dns) ||
      !Array.isArray(r.echoes) || r.echoes.length !== 3) return false
  let total = 0
  for (const [i, e] of r.echoes.entries()) {
    if (!exact(e, ['outcome', 'bytes', 'rttUs']) || e.bytes !== [44, 1228, 44][i]) return false
    if (e.outcome === 'reply') {
      if (!Number.isSafeInteger(e.rttUs) || !e.rttUs || e.rttUs < 1 || e.rttUs > 3000000) return false
      total += e.rttUs
    } else if (e.rttUs !== undefined || e.outcome !== 'timeout' && e.outcome !== 'too_big') return false
  }
  return Math.floor(total / 1000) <= r.ended - r.started
}

// A packet check has a separate namespace of opaque handles. It is never
// chosen by a route setting, a collector response or a remembered DNS choice.
export function packetPanel(report: Report | undefined, revision?: string): Panel | undefined {
  const v = report?.packet, m = report?.monitor, now = report && Date.parse(report.at)
  if (!v || !now || !revision || revision !== report.controls?.revision || revision !== m?.revision ||
      m.action !== 'monitor-stop' || m.registration !== 'approved' || !['running', 'delayed', 'gap'].includes(m.state) ||
      report.network.state !== 'Running' || !exact(v, ['devices', 'dns', 'last', 'result']) ||
      typeof v.dns !== 'boolean' || v.dns !== report.controls.dns || !Array.isArray(v.devices) || v.devices.length > 512) return
  const keys = new Set<string>(), names = new Set<string>()
  for (const d of v.devices) {
    if (!exact(d, ['name', 'key']) || typeof d.key !== 'string' || !/^[a-f0-9]{32}$/.test(d.key) || keys.has(d.key) ||
        typeof d.name !== 'string' || !/^[a-z0-9][a-z0-9_-]{0,62}$/i.test(d.name) || /tskey-/i.test(d.name) ||
        names.has(d.name.toLowerCase())) return
    keys.add(d.key)
    names.add(d.name.toLowerCase())
  }
  if (v.result === undefined && v.last === undefined) return v
  if (typeof v.last !== 'string' || !keys.has(v.last) || !v.result || !validResult(v.result, now)) return
  return v
}

export function packetReading(r: PacketResult) {
  const [first, large, last] = r.echoes
  const dns = r.dns
  const sizeClue = r.selected !== 'unknown' && first?.outcome === 'reply' &&
    large?.outcome === 'timeout' && last?.outcome === 'reply'
  const dnsClue = dns.status === 'resolved' && dns.ipv4 === 'fake' && (dns.ipv6 === 'missing' || dns.ipv6 === 'other') &&
    r.echoes.some(e => e.outcome === 'reply')
  const dnsText = dns.status === 'resolved' ? 'IPv4 ' + family[dns.ipv4!] + '  ·  IPv6 ' + family[dns.ipv6!] :
    dns.status === 'not_checked' ? '未选择' : dns.status === 'skipped' ?
      '已跳过，未核实设备全名或解析条件' : '无可核验的响应'
  return {
    sizeClue, dnsClue, dnsText, path: paths[r.selected],
    replies: r.echoes.filter(e => e.outcome === 'reply').length,
    tooBig: r.echoes.some(e => e.outcome === 'too_big'),
  }
}

export function packetTime(v: Echo) {
  if (v.outcome === 'timeout') return '等待超时'
  if (v.outcome === 'too_big') return '系统报告包过大'
  if (!v.rttUs) return '未核实'
  return v.rttUs < 1000 ? v.rttUs + ' μs' : Number((v.rttUs / 1000).toFixed(2)) + ' ms'
}
