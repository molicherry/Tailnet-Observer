export const underlayFixture = sample => {
  const v = structuredClone(sample)
  v.at = '2026-12-01T07:16:33Z'
  v.environment = { at: '2026-12-01T07:16:18Z', udp4: 'no-reply', regions4: 0,
    udp6: 'no-reply', regions6: 0, mapping: 'unknown', pmp: 'detected', upnp: 'unknown', pcp: 'unknown' }
  const rows = v.connections.rows
  rows[0].ipv6 = {
    start: '2026-12-01T07:15:36Z', direct: '2026-12-01T07:15:59Z', reply: '2026-12-01T07:14:15Z',
    switch: '2026-12-01T07:16:12Z', since: '2026-12-01T07:16:16Z', confirmed: '2026-12-01T07:16:31Z',
    noReply: v.environment.at,
  }
  rows[0].changes = [{ from: 'direct_ipv6', to: 'direct_ipv4', at: rows[0].ipv6.switch }]
  rows[2].relayName = 'private/home-nas'
  const relay = 'b'.repeat(32)
  v.transport = {
    devices: rows.slice(0, 3).map(({ slot, name }, i) => ({ slot, name, key: 'abc'[i].repeat(32), online: true })),
    paths: [{ mode: 'auto', peer: 'c'.repeat(32), relay, reason: 'better_relay', sent: 26, received: 18,
      updated: Date.parse(v.at) / 1000 - 1, direct: { sent: 8, replies: 0, loss_pct: 100 },
      relays: [{ id: relay, state: 'ready', quality: { sent: 9, replies: 9, loss_pct: 0, rtt_ms: 33, jitter_ms: 4 } }] }],
  }
  return v
}
