// The paired writer may have an older ID. A valid path segment is never
// sufficient authority for an approval, a replacement or a revocation.
export const sourceID = (id: string) => typeof id === 'string' && /^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/.test(id)
export const enrollmentID = (id: string) => /^[lfe]c-[a-f0-9]{32}$/.test(id)

export function sourceLink(id: string, peer: string) {
  if (!sourceID(id) || !sourceID(peer)) return '#topology'
  // Keep reserved words like "node" unambiguous in legacy IDs.
  return '#topology/' + (enrollmentID(id) ? id : 'source/' + id) + '/' + peer
}

export function topologyRoute(hash: string) {
  if (hash === '#topology') return { agent: '', peer: '', node: '' }
  const [base, kind, id, peer, ...extra] = hash.split('/')
  if (base !== '#topology' || extra.length || !sourceID(id)) return null
  if (kind === 'source') return sourceID(peer) ? { agent: id, peer, node: '' } : null
  if (peer !== undefined) return null
  // An old bookmark without a writer ID can only identify the target.
  if (kind === 'node' || kind === 'primary') return { agent: '', peer: id, node: id }
  return enrollmentID(kind) ? { agent: kind, peer: id, node: '' } : null
}
