import type { Edge, Vertex } from './network'

export interface Point {
  x: number
  y: number
  radius: number
  side: -1 | 0 | 1
  node: Vertex
}

// Place the collectors and their busiest shared endpoints in the middle.
// Outer labels face away from the lines. No force simulation, pairwise
// distance matrix or network requests are needed when filtering a fleet.
export function layout(nodes: Vertex[], edges: Edge[], narrow = false, preview = false) {
  const points = new Map<Vertex, Point>()
  const degree = new Map<Vertex, number>()
  for (const e of edges) {
    if (!e.active || e.to.monitor || e.from.monitor) continue
    degree.set(e.from, (degree.get(e.from) ?? 0) + 1)
    degree.set(e.to, (degree.get(e.to) ?? 0) + 1)
  }
  const priority = (v: Vertex) => (v.collectors.length ? 100000 : 0) + (degree.get(v) ?? 0)
  const sorted = nodes.slice().sort((a, b) => priority(b) - priority(a))
  const limit = narrow ? 3 : 6
  const count = nodes.length <= limit ? nodes.length : Math.min(limit, nodes.filter(v => priority(v) > 0).length)
  const middle = sorted.slice(0, count)
  const outer = sorted.slice(count)
  const rows = Math.ceil(outer.length / 2)
  const dense = rows > 26
  const columns = dense ? Math.ceil(Math.sqrt(rows / 12)) : 1
  const perColumn = Math.ceil(rows / columns)
  const spacing = outer.some(v => v.collectors.length) ? 44 : narrow ? 38 : 30
  const spread = Math.max(count > 3 ? 222 : 178, (perColumn - 1) * spacing / 2)
  const stretch = preview && !narrow && !dense ? (rows ? 1.5 : 1.3) : 1
  const width = ((narrow ? 420 : !rows ? (count < 3 ? 580 : 670) : 1040) + (columns - 1) * 184) * stretch
  const height = !rows ? (count < 3 ? 270 : count === 3 ? 360 : 444) : spread * 2 + 86
  function place(node: Vertex, x: number, y: number, side: Point['side']) {
    const radius = node.collectors.length ? 16 : node.monitor || degree.has(node) ? 12 : 7
    points.set(node, { node, x: Math.round(x * stretch), y: Math.round(y), side, radius })
  }
  middle.forEach((node, i) => {
    if (narrow && rows) {
      place(node, 0, (i - (count - 1) / 2) * 130 - 10, 0)
      return
    }
    // For two collectors observing one peer, put the peer at the top.
    const a = count === 3 ? (i + 1) * 2 * Math.PI / 3 - Math.PI / 2 : i * 2 * Math.PI / count + Math.PI
    const wide = narrow ? 104 : count === 2 ? 134 : count <= 4 ? 165 : 192
    place(node, count === 1 ? 0 : Math.cos(a) * wide,
      count < 3 ? 0 : Math.sin(a) * (count === 3 ? 133 : 155) + (count === 3 ? 18 : -10), 0)
  })
  for (let i = 0; i < outer.length; i++) {
    const side = i % 2 === 0 ? -1 : 1
    const column = Math.floor(i / (2 * perColumn))
    const n = Math.min(perColumn, (side === -1 ? rows : outer.length - rows) - column * perColumn)
    const row = Math.floor(i / 2) % perColumn
    const slot = row % 2 === 0 ? Math.floor((n - 1) / 2) - row / 2 : Math.floor((n - 1) / 2) + (row + 1) / 2
    const t = n <= 1 ? 0 : 2 * slot / (n - 1) - 1
    const arc = Math.sqrt(Math.max(0, 1 - t * t))
    const x = ((narrow ? 73 + 16 * arc : 230 + 127 * arc) + column * 92) * side
    place(outer[i]!, x, t * spread, side)
  }
  const directions = new Set(edges.map(e => e.id))
  const center = middle.map(node => points.get(node)!)
  const lines = edges.map(edge => {
    const from = points.get(edge.from)!
    const to = points.get(edge.to)!
    const reciprocal = directions.has(edge.to.id + '/' + edge.from.id)
    const dx = to.x - from.x, dy = to.y - from.y
    const distance = Math.hypot(dx, dy) || 1
    // Test a bounded number of curves against the inner nodes. A line
    // through a third device could otherwise look like a relay.
    const clearance = (bend: number) => {
      let free = 0
      for (const p of center) {
        if (p === from || p === to) continue
        const px = p.x - from.x, py = p.y - from.y
        const t = (px * dx + py * dy) / (distance * distance)
        if (t <= 0 || t >= 1) continue
        const cross = (py * dx - px * dy) / distance
        free = Math.min(free, Math.abs(cross - 2 * t * (1 - t) * bend) - p.radius - 13)
      }
      return free
    }
    let bend = reciprocal ? Math.min(48, distance * .19) : 0
    let best = clearance(bend)
    if (best < 0) {
      for (const alt of reciprocal ? [75, 120, 180] : [68, -68, 110, -110, 160, -160]) {
        const score = clearance(alt)
        if (score > best) { best = score; bend = alt }
        if (best === 0) break
      }
    }
    const cx = (from.x + to.x) / 2 - dy * bend / distance
    const cy = (from.y + to.y) / 2 + dx * bend / distance
    function end(p: Point, gap: number) {
      const f = Math.min(.75, (p.radius + gap) / (Math.hypot(cx - p.x, cy - p.y) || 1))
      return (p.x + (cx - p.x) * f).toFixed(1) + ' ' + (p.y + (cy - p.y) * f).toFixed(1)
    }
    return { edge, d: 'M' + end(from, 3) + ' Q' + cx.toFixed(1) + ' ' + cy.toFixed(1) + ' ' + end(to, 6) }
  })
  // Muted lines behind observed links, so that shared endpoints stay legible.
  lines.reverse()
  return { points: [...points.values()], lines, width, height, dense }
}
