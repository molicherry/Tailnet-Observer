import type { ProbePath } from './measurement.ts'

// Match protocol.SelectionChange. Unknown, first choices and relay changes
// are never evidence of a direct-to-relay degradation or a recovery.
export type Change = 'path.degraded' | 'path.recovered' | 'path.selected' | 'path.changed'
export function transition(from: ProbePath, to: ProbePath, initial = false): Change | undefined {
  const direct = (path: ProbePath) => path === 'direct_ipv4' || path === 'direct_ipv6'
  const relay = (path: ProbePath) => path === 'derp' || path === 'peer_relay'
  const valid = (path: ProbePath) => direct(path) || relay(path) || path === 'unknown'
  if (!valid(from) || !valid(to) || from === to) return
  if (initial) return from === 'unknown' ? 'path.selected' : undefined
  if (direct(from) && relay(to)) return 'path.degraded'
  if (relay(from) && direct(to)) return 'path.recovered'
  return 'path.changed'
}
