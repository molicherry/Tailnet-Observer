import type { Connections } from './links'
import type { Report } from './model'

export const modes = { off: '默认路径', auto: '自动择优', manual: '手动指定', assist: '配合对端' }
export type Mode = keyof typeof modes
export type PathAction = `path:${Mode | 'save'}:${string}` | 'path:clear'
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
export interface Hints {
  direct: string; relays: string[]
  wait: number; target: number; votes: number; need: number
}
export interface Path {
  hints?: Hints
  delta?: { rounds: number; rtt_ms: number; loss_points: number; jitter_ms: number }
  peer: string; mode: Exclude<Mode, 'off'>; relay?: string; reason: string; direct: Quality; updated: number
  sent: number; received: number
  relays: { id: string; state: keyof typeof states; quality: Quality }[]
}
export interface Preset { peer: string; mode: Exclude<Mode, 'off'>; relays: string[] }
export interface Panel { devices: Device[]; paths: Path[]; presets?: { items: Preset[]; hidden: number } }

const count = (n: number) => Number.isSafeInteger(n) && n >= 0
// Native labels come from the shared formatter. Never render raw responses
// from the core or derive a switch countdown from UI refreshes.
function safeNote(note: string) {
  if (typeof note !== 'string' || !note || note.length > 96) return false
  return note.split(' · ').every(part =>
    /^(?:本窗口未发出探测|无有效回包|缺少相邻回包|达到候选门槛|待确认链路可用|往返超 180 ms|抖动超 30 ms|超时率超 5%|(?:10|[1-9]) 次(?:超时|高延迟|大幅波动)|采样 [1-5]\/6 轮|连续确认 [1-3]\/[34] 轮|(?:不足 0\.1|[0-9]{1,4}\.[0-9]) 分)$/.test(part))
}
export function pathHints(p: Path): Hints | undefined {
  const h = p.hints
  if (!h || p.mode !== 'auto' || !safeNote(h.direct) || !Array.isArray(h.relays) ||
      h.relays.length !== p.relays.length || !h.relays.every(safeNote) ||
      ![h.need, h.target, h.votes, h.wait].every(count) || h.target > h.relays.length || h.wait > 20) return
  const lines = [h.direct, ...h.relays]
  const pending = p.reason === 'checking_relay' || p.reason === 'checking_direct'
  const waiting = p.reason === 'holding' || p.reason === 'cooldown'
  if (pending) {
    if (!h.votes || h.votes >= h.need || h.wait || ![3, 4].includes(h.need) ||
        (p.reason === 'checking_direct' ? h.target !== 0 || !p.relay :
          !h.target || h.need !== 3 || p.relays[h.target - 1].id === p.relay)) return
  } else if (h.votes || h.need || h.target || waiting !== (h.wait > 0)) return
  const caption = `连续确认 ${h.votes}/${h.need} 轮`
  if (lines.some((line, i) => pending && i === h.target ? !line.endsWith(caption) : line.includes('连续确认'))) return
  return h
}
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
  if (v.presets !== undefined && !validPresets(v)) {
    // A storage problem must not suppress live connection information.
    return { devices: v.devices, paths: v.paths }
  }
  return v
}

function validPresets(v: Panel): boolean {
  const saved = v.presets
  if (!saved || !Array.isArray(saved.items) || !count(saved.hidden) || saved.items.length + saved.hidden > 8) return false
  const online = new Set(v.devices.filter(d => d.online).map(d => d.key))
  const seen = new Set<string>()
  for (const p of saved.items) {
    if (!p || !online.has(p.peer) || seen.has(p.peer) || !['auto', 'manual', 'assist'].includes(p.mode) ||
        !Array.isArray(p.relays) || !p.relays.length || p.relays.length > (p.mode === 'manual' ? 1 : 3) ||
        new Set(p.relays).size !== p.relays.length || p.relays.some(id => !online.has(id) || id === p.peer)) return false
    seen.add(p.peer)
  }
  return true
}

// Only show deltas explicitly attested by the native snapshot and matching
// both of its visible sample windows. The comparison is not a new score.
export function probeDelta(p: Path) {
  const d = p.delta
  const r = p.relays.find(row => row.id === p.relay && row.state === 'ready')?.quality
  if (!d || !r || !pathHints(p) || !quality(p.direct) || !quality(r) || d.rounds < 6 ||
      p.direct.sent !== d.rounds || r.sent !== d.rounds) return
  const metrics = [
    ['往返', d.rtt_ms, r.rtt_ms, p.direct.rtt_ms, ' ms'],
    ['超时率', d.loss_points, r.loss_pct, p.direct.loss_pct, ' 个百分点'],
    ['抖动', d.jitter_ms, r.jitter_ms, p.direct.jitter_ms, ' ms'],
  ] as const
  if (metrics.some(([, diff, a, b]) => a === undefined || b === undefined || !Number.isFinite(diff) || Math.abs(a - b - diff) > 0.000001)) return
  return { rounds: d.rounds, rows: metrics.map(([label, n, , , unit]) => ({
    label, value: (n === 0 ? '持平' : (n > 0 ? '↑ ' : '↓ ') + metric(Math.abs(n), unit)),
    tone: n > 0 ? 'higher' : n < 0 ? 'lower' : 'same',
  })) }
}

export function metric(n?: number, unit = ' ms') {
  if (n === undefined) return '—'
  return (n > 0 && n < 0.1 ? '<0.1' : Number(n.toFixed(1)).toString()) + unit
}
