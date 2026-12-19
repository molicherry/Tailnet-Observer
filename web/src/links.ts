import type { Activity, Link, NodeRow, PathKind, View } from './model'

export type Peer = NodeRow & { link: Link }
export type Scope = Activity | 'all'
export interface Filters {
  query: string
  scope: Scope | 'auto'
  path: PathKind | 'known' | ''
  status: NodeRow['connection'] | 'expired' | ''
  recent: boolean
}

export function initialFilters(): Filters {
  return { query: '', scope: 'auto', path: '', status: '', recent: false }
}

const pageSize = 6
const byName = new Intl.Collator('en', { numeric: true, sensitivity: 'base' })
const order = { active: 0, idle: 1, unknown: 2 }

// One outgoing row per visible peer, never all pairs. Use only projected
// (already aged) evidence. Monitor traffic is outside every business filter.
export function linkPage(view: View, filters: Filters, page: number) {
  const peers = view.nodes.filter((n): n is Peer => !!n.link)
  const monitor = peers.find(n => n.link.observer_server)
  const counts = { all: 0, active: 0, idle: 0, unknown: 0 }
  const query = filters.query.toLowerCase().trim()
  const autoActive = view.active.length > 0 && !query && !filters.status
  const scope = filters.scope === 'auto' ? (autoActive ? 'active' : 'all') : filters.scope
  const matches = peers.filter(n => {
    const l = n.link
    if (l.observer_server) return false
    counts.all++
    counts[l.activity]++
    if (scope !== 'all' && scope !== l.activity) return false
    if (filters.status === 'expired' ? !n.keyExpired : filters.status && n.connection !== filters.status) return false
    if (query && ![n.name, n.id, ...n.ips].some(value => value.toLowerCase().includes(query))) return false
    if (filters.path) {
      if (l.activity !== 'active') return false
      if (filters.path === 'known' ? l.path === 'unknown' : filters.path !== l.path) return false
    }
    if (filters.recent) {
      if (!l.observed_at) return false
      const elapsed = view.now - Date.parse(l.observed_at)
      if (!(elapsed >= 0 && elapsed <= 30000)) return false
    }
    return true
  }).sort((a, b) => order[a.link.activity] - order[b.link.activity] ||
    byName.compare(a.name, b.name) || byName.compare(a.id, b.id) || a.id.localeCompare(b.id))
  const pages = Math.max(1, Math.ceil(matches.length / pageSize))
  const index = Math.min(Math.max(1, page), pages)
  const offset = (index - 1) * pageSize
  return { rows: matches.slice(offset, offset + pageSize), total: matches.length,
    pages, index, offset, counts, scope, monitor }
}
