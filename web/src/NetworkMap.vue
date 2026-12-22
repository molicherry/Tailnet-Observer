<script setup lang="ts">
import { ui } from './locale'
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Focus, Minus, Plus } from '@lucide/vue'
import { paths } from './model'
import type { Edge, Vertex } from './network'
import { layout } from './networkLayout'
import NodePopover from './NodePopover.vue'

const props = defineProps<{ nodes: Vertex[]; edges: Edge[]; focus: string; detail?: string }>()
const emit = defineEmits<{ select: [key: string, keep?: boolean] }>()
const small = window.matchMedia('(max-width: 680px)')
const narrow = ref(small.matches)
function resize() { narrow.value = small.matches }
onMounted(() => small.addEventListener('change', resize))
onUnmounted(() => small.removeEventListener('change', resize))
const plot = computed(() => layout(props.nodes, props.edges, narrow.value))
const canvas = ref<SVGSVGElement>()
const zoom = ref(1)
const ox = ref(0)
const oy = ref(0)
const hovered = ref('')
const peek = ref('')
const keyboard = ref(false)
let trigger: SVGElement | undefined
const point = computed(() => plot.value.points.find(p => p.node.id === peek.value && p.node.id === props.focus))
function close(restore = false) {
  peek.value = ''
  if (restore && trigger?.isConnected) trigger.focus({ preventScroll: true })
  trigger = undefined
}
watch(() => props.detail, () => close())
watch(() => props.focus, k => { if (k !== peek.value) close() })
watch(plot, () => { hovered.value = '' })
const highlight = computed(() => peek.value || hovered.value || props.focus)
const viewBox = computed(() => {
  const w = plot.value.width / zoom.value, h = plot.value.height / zoom.value
  return [ox.value - w / 2, oy.value - h / 2, w, h].join(' ')
})
const nodesLit = computed(() => {
  const lit = new Set([highlight.value])
  for (const e of props.edges) if (related(e)) { lit.add(e.from.id); lit.add(e.to.id) }
  return lit
})
function related(edge: Edge) {
  const key = highlight.value
  return key === edge.id || key === edge.from.id || key === edge.to.id
}
function tone(edge: Edge) {
  if (edge.to.monitor) return 'monitor'
  if (edge.different) return 'different'
  if (!edge.active) return 'quiet'
  return edge.path
}
const tones = ['direct_ipv4', 'direct_ipv6', 'peer_relay', 'derp', 'unknown', 'quiet', 'different', 'monitor']
function label(v: Vertex) {
  const max = narrow.value ? 11 : 17
  const name = v.name.length > max ? v.name.slice(0, max - 1) + '…' : v.name
  return v.duplicate ? name.slice(0, max - 7) + ' · ' + v.id.slice(-5) : name
}
function description(e: Edge) {
  const kind = e.different ? ui('多来源路径不同') : e.active ? paths[e.path].label :
    e.reports.some(r => r.activity === 'idle') ? ui('空闲') : ui('活动未知')
  return e.from.name + ' → ' + e.to.name + ' · ' + kind + ' · ' + e.reports.length + ui(' 份观测')
}
function position(x: number, y: number) {
  const k = (1 - 1 / zoom.value) / 2
  const dx = k * plot.value.width, dy = k * plot.value.height
  ox.value = Math.max(-dx, Math.min(dx, x))
  oy.value = Math.max(-dy, Math.min(dy, y))
}
function scale(factor: number) {
  zoom.value = Math.max(1, Math.min(8, zoom.value * factor))
  position(ox.value, oy.value)
}
function reset() { zoom.value = 1; position(0, 0) }
watch(() => [plot.value.width, plot.value.height].join('/'), reset)
let drag: { id: number; left: number; top: number; x: number; y: number; unit: number } | undefined
let moved = false
function down(event: PointerEvent) {
  if (!event.isPrimary || event.button !== 0) return
  moved = false
  const matrix = canvas.value?.getScreenCTM()
  if (!matrix || zoom.value <= 1) return
  drag = { id: event.pointerId, left: event.clientX, top: event.clientY, x: ox.value, y: oy.value, unit: matrix.a }
}
function move(event: PointerEvent) {
  if (!drag || event.pointerId !== drag.id) return
  const x = event.clientX - drag.left, y = event.clientY - drag.top
  if (!moved && Math.abs(x) + Math.abs(y) < 4) return
  canvas.value?.setPointerCapture(event.pointerId)
  moved = true
  hovered.value = ''
  position(drag.x - x / drag.unit, drag.y - y / drag.unit)
}
function end(event: PointerEvent) {
  if (drag?.id === event.pointerId) drag = undefined
}
function pick(event: MouseEvent, key: string) {
  if (peek.value && !key) return close()
  if (!moved || !event.detail) emit('select', key)
}
function openNode(event: MouseEvent | KeyboardEvent, id: string) {
  if (moved && event.detail) return
  if (event.shiftKey || event instanceof KeyboardEvent && event.key === ' ') {
    close()
    return emit('select', id)
  }
  if (peek.value === id) return close()
  trigger = event.currentTarget as SVGElement
  peek.value = id
  keyboard.value = !event.detail
  emit('select', id, true)
}
</script>

<template>
  <div class="net-stage" :class="{ zoomed: zoom > 1 }">
    <div class="net-controls" role="group" :aria-label="ui('拓扑缩放')">
      <button class="icon-button" :aria-label="ui('缩小拓扑')" :disabled="zoom <= 1" @click="scale(1/1.5)"><Minus/></button>
      <button class="icon-button" :aria-label="ui('适应画面')" @click="reset"><Focus/></button>
      <button class="icon-button" :aria-label="ui('放大拓扑')" :disabled="zoom >= 8" @click="scale(1.5)"><Plus/></button>
    </div>
    <svg ref="canvas" :viewBox="viewBox" :width="plot.width" :height="plot.height" role="group" :aria-label="ui('全部采集器的有向链路')"
      @pointerdown="down" @pointermove="move" @pointerup="end" @pointercancel="end"
      @pointerleave="end" @click.self="pick($event, '')">
      <defs>
        <marker v-for="kind in tones" :id="'arrow-' + kind" :key="kind" viewBox="0 0 8 8" refX="7" refY="4"
          markerWidth="8" markerHeight="8" orient="auto" markerUnits="userSpaceOnUse">
          <path d="M0 0 L8 4 L0 8 L2 4Z" :class="'net-' + kind" fill="currentColor"/>
        </marker>
      </defs>
      <g v-for="{ edge, d } in plot.lines" :key="edge.id" class="net-edge"
        :class="['net-' + tone(edge), { faded: highlight && !related(edge), lit: related(edge) }]"
        :aria-label="description(edge)" role="button" :aria-pressed="focus === edge.id"
        :tabindex="edges.length <= 60 ? 0 : -1" @mouseenter="hovered = edge.id" @mouseleave="hovered = ''"
        @click="pick($event, edge.id)" @keydown.enter.prevent="emit('select', edge.id)" @keydown.space.prevent="emit('select', edge.id)">
        <title>{{ description(edge) }}</title>
        <path :d="d" class="net-ink" :marker-end="'url(#arrow-' + tone(edge) + ')'"/>
        <path :d="d" class="net-hit"/>
      </g>
      <g v-for="{node, x, y, radius, side} in plot.points" :key="node.id" class="net-node" :data-node="node.id"
        role="button" aria-haspopup="dialog" :aria-expanded="node.id === peek" :aria-pressed="node.id === focus"
        :tabindex="0" :aria-label="node.name + ' · ' + node.id + ui(' · 连接概况')"
        :transform="'translate(' + x + ' ' + y + ')'"
        :class="{ collector: node.collectors.length, observer: node.monitor, lit: highlight === node.id, faded: highlight && !nodesLit.has(node.id) }"
        @mouseenter="hovered = node.id" @mouseleave="hovered = ''" @click="openNode($event, node.id)"
        @keydown.enter.prevent="openNode($event, node.id)" @keydown.space.prevent="openNode($event, node.id)">
        <title>{{ node.name }} · {{ node.id }} · {{ node.collectors.length ? node.collectors.length + ui(' 个采集器') : node.monitor ? ui('监控服务') : ui('仅对端') }}</title>
        <circle class="net-halo" :r="radius + 4"/>
        <circle class="net-disc" :r="radius"/>
        <path v-if="node.collectors.length" d="M-7 -5H7V4H-7Z M0 4V7 M-4 7H4" stroke="white" fill="none" stroke-width="1.6" stroke-linejoin="round"/>
        <circle v-else :r="radius * .38" fill="currentColor"/>
        <text v-if="!plot.dense || !side || zoom > 1.4 || highlight === node.id" :x="side * (radius + 9)" :y="side ? 5 : radius + 21"
          :text-anchor="side === 0 ? 'middle' : side === 1 ? 'start' : 'end'">{{ label(node) }}</text>
        <circle v-if="node.status !== 'unknown'" :class="'status-pin ' + node.status" :cx="radius * .74" :cy="-radius * .74" r="4.4"/>
      </g>
    </svg>
    <NodePopover v-if="point && !detail" :key="point.node.id" :node="point.node" :edges="edges"
      :class="{ 'on-left': point.x > ox }" :keyboard="keyboard" @close="close"/>
  </div>
</template>
