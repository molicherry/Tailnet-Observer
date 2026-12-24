import { utcNanos } from '../../../ui/measurement.ts'
import { echoView, pathNames, type Connections, type Row } from './links.ts'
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
  if (m?.canProbe) return '当前只观察连接状态。选择在线设备后可测往返延迟、抖动和探测丢包率。'
  if (m?.waiting) return '采集申请待批准。获批后可选择对端测量延迟、抖动和探测丢包率。'
  if (m?.approved) return '当前没有可选择的测量对端。设备上线后可测延迟、抖动和探测丢包率。'
  return '本机可直接查看连接状态。启动已获批的采集后，可选择对端测量延迟、抖动和探测丢包率。'
}

// This is strictly window-local evidence. Never keep a report, display name,
// core identity, traffic or probe result in the history.
interface Reading {
  at: string
  online: boolean
  active: boolean
  path: Row['path']
}
export interface Trace {
  minutes: (Reading | undefined)[]
  changes: { at: string; stamp: bigint; online: boolean }[]
}
export interface History {
  stamp: bigint
  traces: Map<string, Trace>
}

const minute = 60_000_000_000n
const bins = 15
const maxGap = 75_000_000_000n

// Last observation per minute, including the current minute. Keep separately
// the observed changes even when two inspections fall in the same minute.
export function recordLinks(previous: History | undefined, links?: Connections, at?: string): History | undefined {
  if (!links || !at) return
  const stamp = utcNanos(at)
  if (stamp === undefined) return
  if (previous && (stamp < previous.stamp || stamp - previous.stamp > maxGap)) previous = undefined
  const shift = previous ? Number(stamp / minute - previous.stamp / minute) : 0
  const traces = new Map<string, Trace>()
  for (const { slot, online, active, path } of links.rows) {
    const prior = previous?.traces.get(slot)
    const last = prior?.minutes.at(-1)
    const minutes = prior ? prior.minutes.slice(shift) : new Array<Reading | undefined>(bins).fill(undefined)
    while (minutes.length < bins) minutes.push(undefined)
    minutes[bins - 1] = { at, online, active, path }
    const changes = prior?.changes.filter(c => stamp - c.stamp < BigInt(bins) * minute) ?? []
    if (previous && last && stamp > previous.stamp && last.online !== online) {
      changes.unshift({ at, stamp, online })
      if (changes.length > 12) changes.pop()
    }
    traces.set(slot, { minutes, changes })
  }
  return { stamp, traces }
}

export function readingState(sample?: Reading) {
  if (!sample) return 'missing'
  if (!sample.online) return 'offline'
  if (!sample.active) return 'idle'
  if (sample.path === 'unknown') return 'unknown'
  return sample.path === 'derp' || sample.path === 'peer_relay' ? 'relay' : 'direct'
}

export function readingText(sample: Pick<Reading, 'online' | 'active' | 'path'>) {
  return (sample.online ? '在线' : '离线') + ' · ' + (sample.active ? pathNames[sample.path] : '未活跃')
}

export const stateLabels = {
  direct: '直连', relay: '中继', unknown: '路径未知', idle: '未活跃', offline: '离线', missing: '无记录',
}

export function traceLabel(trace: Trace) {
  const counts = new Map<string, number>()
  for (const sample of trace.minutes) {
    const label = stateLabels[readingState(sample)]
    counts.set(label, (counts.get(label) ?? 0) + 1)
  }
  return '近 15 分钟的采样格，' + [...counts].map(([label, count]) => label + ' ' + count).join('，')
}
