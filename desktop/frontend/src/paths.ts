import type { Connections } from './links'
import type { Report } from './model'

export const modes = { off: '默认路径', auto: '自动择优', manual: '手动指定', assist: '配合对端' }
export type Mode = keyof typeof modes
export type PathAction = `path:${Mode}:${string}`
export const reasons: Record<string, string> = {
  connecting: '正在连接内网中继', session_changed: '会话已变化，重新测量中',
  checking_direct: '正在确认直连恢复', checking_relay: '正在确认中继优势',
  manual: '已选用指定中继', relay_unavailable: '中继尚未可用或质量未达要求',
  assisting: '已跟随对端的选择', waiting_peer: '等待对端选择共同中继',
  holding: '已切换，短时保持以防反复切换', direct_recovered: '直连已恢复', better_relay: '内网中继持续更好',
  direct_better: '直连质量更好', relaying: '继续使用内网中继', cooldown: '已回到默认路径，继续观察',
  direct_unknown: '没有可核实的直连样本', sampling: '正在积累可比样本',
  native_preferred: '直连未持续劣化', no_advantage: '中继优势不足', native: '由网络核心选择路径',
}
export const states = { connecting: '正在连接', waiting_peer: '等待对端配合', probing: '验证中', ready: '可用' }

export interface Device { key: string; name: string; online: boolean; slot?: string }
export interface Quality { sent: number; replies: number; loss_pct?: number; rtt_ms?: number; jitter_ms?: number }
export interface Path {
  peer: string; mode: Exclude<Mode, 'off'>; relay?: string; reason: string; direct: Quality; updated: number
  sent: number; received: number
  relays: { id: string; state: keyof typeof states; quality: Quality }[]
}
export interface Panel { devices: Device[]; paths: Path[] }

const count = (n: number) => Number.isSafeInteger(n) && n >= 0
function quality(q: Quality) {
  if (!q || !count(q.sent) || q.sent > 10 || !count(q.replies) || q.replies > q.sent) return false
  if (!q.sent ? q.loss_pct !== undefined : typeof q.loss_pct !== 'number' || !Number.isFinite(q.loss_pct) ||
      Math.abs(q.loss_pct - 100 * (q.sent - q.replies) / q.sent) > 0.00001) return false
  if (!q.replies ? q.rtt_ms !== undefined : typeof q.rtt_ms !== 'number' || !(q.rtt_ms > 0 && q.rtt_ms <= 1500)) return false
  return q.jitter_ms === undefined || q.replies >= 2 && Number.isFinite(q.jitter_ms) && q.jitter_ms >= 0 && q.jitter_ms <= 1500
}

// Only render a coherent view returned by this local Full service. Never
// fall back to arbitrary text or pass a name/address to the native bridge.
export function pathPanel(report: Report | undefined, links: Connections | undefined): Panel | undefined {
  const v = report?.transport
  const now = report && Date.parse(report.at) / 1000
  if (!v || !links?.measured || !report?.controls || report.network.state !== 'Running' ||
      report.controls.shields || !now || !Array.isArray(v.devices) || v.devices.length > 512 ||
      !Array.isArray(v.paths) || v.paths.length > 8) return
  const keys = new Set<string>(), names = new Set<string>()
  for (const d of v.devices) {
    if (!d || typeof d.key !== 'string' || !/^[a-f0-9]{32}$/.test(d.key) || keys.has(d.key) ||
        typeof d.name !== 'string' || !/^[a-z0-9][a-z0-9_-]{0,62}$/.test(d.name) || d.name.includes('tskey-') ||
        names.has(d.name) || typeof d.online !== 'boolean' ||
        (d.slot !== undefined && !links.rows.some(r => r.slot === d.slot && r.name === d.name))) return
    keys.add(d.key)
    names.add(d.name)
  }
  const targets = new Set(v.paths.map(p => p?.peer))
  if (targets.size !== v.paths.length) return
  for (const p of v.paths) {
    if (!p || !keys.has(p.peer) || !['auto', 'assist', 'manual'].includes(p.mode) || !Object.hasOwn(reasons, p.reason) ||
        !quality(p.direct) || !count(p.sent) || !count(p.received) || !count(p.updated) ||
        p.updated > now + 2 || p.updated < now - 10 || !Array.isArray(p.relays) || !p.relays.length ||
        p.relays.length > (p.mode === 'manual' ? 1 : 3) || new Set(p.relays.map(r => r?.id)).size !== p.relays.length ||
        p.relays.some(r => !r || !keys.has(r.id) || targets.has(r.id) || !Object.hasOwn(states, r.state) || !quality(r.quality)) ||
        (p.relay !== undefined && !p.relays.some(r => r.id === p.relay && r.state === 'ready' && r.quality.replies))) return
  }
  return v
}

export function metric(n?: number, unit = ' ms') {
  if (n === undefined) return '—'
  return (n > 0 && n < 0.1 ? '<0.1' : Number(n.toFixed(1)).toString()) + unit
}
