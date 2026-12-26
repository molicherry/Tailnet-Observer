import { utcNanos } from '../../../ui/measurement.ts'
import { echoView, moment, routeText, type Connections, type LinkMinute, type LinkState, type Row } from './links.ts'
import type { monitorView, Report } from './model'

type Monitor = ReturnType<typeof monitorView>

export interface Preview {
  name: string
  row?: Row
  data?: ReturnType<typeof echoView>
}

// Only an explicit ordinal from the same verified native snapshot can
// associate a preview with a row. Never search for a peer by its name.
export function previewsFor(data: Report | undefined, links: Connections | undefined, monitor: Monitor): Preview[] {
  if (!data || !monitor?.canPassive || data.network.state !== 'Running' || (links && links !== data.connections) ||
      data.monitor?.revision !== monitor.revision || (data.monitor?.paired === true) !== monitor.paired) return []
  const rows = links?.rows ?? []
  function preview(index: 1 | 2): Preview {
    const second = index === 2
    const name = second ? links?.secondMeasuring : links?.measuring
    const matched = rows.filter(row => row.measurement === index)
    const candidate = matched.length === 1 ? matched[0] : undefined
    return {
      name: name || (second ? '第二台设备' : '第一台设备'),
      row: name && candidate?.online && candidate.name === name ? candidate : undefined,
      data: echoView(data, second),
    }
  }
  return monitor.paired ? [preview(1), preview(2)] : [preview(1)]
}

export function measurementHint(m: Monitor) {
  if (m?.excluded) return '不能测量本机或接收端。请选择其他在线设备。'
  if (m?.canProbe) return '如需独立验证，可选择在线设备加测 ICMP 探测丢包率。'
  if (m?.waiting) return '采集申请待批准。获批后可选设备加测 ICMP。'
  if (m?.approved) return '当前没有可加测 ICMP 的在线设备。'
  return '本机查看无需上报。启用已获批的监控采集后，还可以加测 ICMP。'
}

// Older snapshots have no tray history. Keep only their window-local states,
// never a report, display name, core identity, traffic or probe result.
interface Reading {
  relayName?: string
  at: string
  online: boolean
  active: boolean
  path: Row['path']
}
export type Minute = Reading | LinkMinute | undefined
export interface Trace {
  minutes: Minute[]
  changes: { at: string; stamp: bigint; online: boolean }[]
}
export interface History {
  stamp: bigint
  traces: Map<string, Trace>
}

const minute = 60_000_000_000n
const bins = 15
const maxGap = 75_000_000_000n

// A verified native snapshot is self-contained, even if the window was
// hidden, the view handle changed or the last inspection is >75 seconds old.
// Do not append stale WebView data to this freshly scoped history.
export function recordLinks(previous: History | undefined, links?: Connections, at?: string): History | undefined {
  if (!links || !at) return
  const stamp = utcNanos(at)
  if (stamp === undefined) return
  if (previous && (stamp < previous.stamp || stamp - previous.stamp > maxGap)) previous = undefined
  const shift = previous ? Number(stamp / minute - previous.stamp / minute) : 0
  const traces = new Map<string, Trace>()
  for (const { slot, online, active, path, relayName, timeline, presence } of links.rows) {
    if (timeline) {
      const minutes = new Array<Minute>(bins).fill(undefined)
      for (const item of timeline) minutes[bins - 1 - item.ago] = item
      const changes = (presence ?? []).map(c => ({ at: c.at, stamp: utcNanos(c.at)!, online: c.online }))
      traces.set(slot, { minutes, changes })
      continue
    }
    const prior = previous?.traces.get(slot)
    const last = prior?.minutes.at(-1)
    const legacy = last && 'online' in last ? prior : undefined
    const minutes = legacy ? legacy.minutes.slice(shift) : new Array<Minute>(bins).fill(undefined)
    while (minutes.length < bins) minutes.push(undefined)
    minutes[bins - 1] = { at, online, active, path, ...(relayName ? { relayName } : {}) }
    const changes = legacy?.changes.filter(c => stamp - c.stamp < BigInt(bins) * minute) ?? []
    if (previous && last && 'online' in last && stamp > previous.stamp && last.online !== online) {
      changes.unshift({ at, stamp, online })
      if (changes.length > 12) changes.pop()
    }
    traces.set(slot, { minutes, changes })
  }
  return { stamp, traces }
}

export function stateGroup(state: LinkState) {
  if (state === 'derp' || state === 'peer_relay') return 'relay'
  if (state === 'direct_ipv4' || state === 'direct_ipv6') return 'direct'
  return state
}

export function readingState(sample?: Minute) {
  if (!sample) return 'missing'
  if ('states' in sample) return sample.switches ? 'switched' : stateGroup(sample.states.at(-1)!)
  if (!sample.online) return 'offline'
  if (!sample.active) return 'idle'
  return stateGroup(sample.path)
}

export function readingText(sample: Pick<Reading, 'online' | 'active' | 'path' | 'relayName'>) {
  return (sample.online ? '在线' : '离线') + ' · ' + (sample.active ? routeText(sample.path, sample.relayName) : '未活跃')
}

export const stateLabels = {
  direct: '直连', relay: '中继', switched: '路径切换', unknown: '路径未知', idle: '未活跃', offline: '离线', missing: '无记录',
}

export const stateName = (s: LinkState, relay?: string) => s === 'idle' || s === 'offline' ? stateLabels[s] : routeText(s, relay)

export function minuteText(at: string, sample: Minute) {
  if (!sample) return '无记录'
  if (!('states' in sample)) return moment(at, sample.at) + ' · ' + readingText(sample)
  const order = (sample.truncated ? '… → ' : '') + sample.states.map((s, i) => stateName(s, sample.relays?.[i])).join(' → ')
  const count = sample.switches ? ' · ' + sample.switches + ' 次切换' : ''
  return '最近观察 ' + moment(at, sample.at) + count + ' · ' + order
}

export function traceLabel(trace: Trace) {
  const counts = new Map<string, number>()
  for (const sample of trace.minutes) {
    const label = stateLabels[readingState(sample)]
    counts.set(label, (counts.get(label) ?? 0) + 1)
  }
  return '近 15 分钟的采样格，' + [...counts].map(([label, count]) => label + ' ' + count).join('，')
}
