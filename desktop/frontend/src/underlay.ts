import { utcNanos } from '../../../ui/measurement.ts'
import { routeTitle, type Connections, type Row } from './links.ts'
import { describeNetwork } from './environment.ts'
import type { Report } from './model'
import type { Panel } from './paths'

export interface IPv6Evidence {
  reply: string
  start: string
  direct: string
  switch: string
  noReply: string
  since: string
  confirmed: string
}

const second = 1_000_000_000n
const minute = 60n * second
const time = (stamp: bigint) => new Date(Number(stamp / 1_000_000n)).toLocaleTimeString('zh-CN', { hour12: false })

function v6Clue(row: Row, check: bigint, now: bigint) {
  const value = row.ipv6, e = row.changes?.[0]
  if (!value || row.exit || row.path === 'direct_ipv6' || row.path === 'unknown' ||
      row.relayName?.startsWith('private/') || !e || e.from !== 'direct_ipv6' || e.to !== row.path ||
      (e.toRelay && e.toRelay !== row.relayName)) return
  const reply = utcNanos(value.reply), start = utcNanos(value.start), direct = utcNanos(value.direct)
  const changed = utcNanos(value.switch), since = utcNanos(value.since), confirmed = utcNanos(value.confirmed)
  if (reply === undefined || start === undefined || direct === undefined || changed === undefined ||
      since === undefined || confirmed === undefined || confirmed > now || utcNanos(e.at) !== changed ||
      utcNanos(value.noReply) !== check || check <= direct || check > confirmed || check > changed + minute ||
      start >= direct || direct - start >= minute || reply > direct || now - reply >= 5n * minute ||
      changed <= direct || changed - direct >= minute || now - changed >= 2n * minute ||
      since < changed || confirmed <= since || confirmed - since >= minute) return
  return {
    kind: 'R04' as const, slot: row.slot, name: row.name, route: routeTitle(row.path, row.relayName),
    before: time(reply), after: time(check), transition: time(changed),
    direct: time(start) + ' – ' + time(direct), following: time(since) + ' – ' + time(confirmed),
  }
}

function directClue(row: Row, panel: Panel, check: bigint, now: bigint) {
  const member = panel.devices.find(d => d.online && d.slot === row.slot)
  const p = member && panel.paths.find(path => path.peer === member.key)
  if (!p || p.mode !== 'auto' || p.direct.sent < 6 || p.direct.replies !== 0 ||
      p.direct.loss_pct !== 100 || !Number.isSafeInteger(p.updated)) return
  const updated = BigInt(p.updated) * second
  if (updated > now || now - updated >= 5n * second || now - check > 30n * second) return
  // Only a separately verified and responding control is useful. Do not
  // mistake a selected route, an empty result or a manual switch for a test.
  const lane = p.relays.find(r => r.state === 'ready' && r.quality.sent >= 6 && r.quality.replies > 0 &&
    panel.devices.some(d => d.key === r.id && d.online))
  const relay = lane && panel.devices.find(d => d.key === lane.id)
  if (!relay || !lane) return
  return {
    kind: 'R03' as const, slot: row.slot, name: row.name, check: time(check), updated: time(updated),
    trials: p.direct.sent, relay: relay.name, replies: lane.quality.replies, total: lane.quality.sent,
  }
}

// Caller supplies the already validated, current view and local path panel.
// No persistence, network request or action is reachable from this renderer.
export function networkClues(report: Report, links?: Connections, panel?: Panel) {
  const network = report.environment
  const at = utcNanos(report.at)
  if (!network || !describeNetwork(report) || !links?.measured || !panel || at === undefined ||
      network.udp6 !== 'no-reply') return []
  const check = utcNanos(network.at)
  if (check === undefined) return []
  const auto = network.udp4 === 'no-reply'
  const result = []
  for (const row of links.rows) {
    if (!row.active || !row.online || !row.name) continue
    const udp = auto && directClue(row, panel, check, at)
    if (udp) result.push(udp)
    const v6 = v6Clue(row, check, at)
    if (v6 && !panel.devices.some(d => d.slot === row.slot && panel.paths.some(p => p.peer === d.key))) result.push(v6)
  }
  return result
}
