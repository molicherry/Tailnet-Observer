<script setup lang="ts">
import { ui } from './locale'
import { computed, onMounted, onUnmounted, ref, toRef } from 'vue'
import { ArrowUpRight, Waypoints, ArrowRight, ChevronRight, ChartNoAxesCombined } from '@lucide/vue'
import { expirations, networkURL, projectNetwork, type Edge, type NetworkSnapshot } from './network'
import { modeName } from './model'
import LinkMetrics from './LinkMetrics.vue'
import { layout } from './networkLayout'

const props = defineProps<{ snapshot?: NetworkSnapshot; now: number }>()
const snapshot = toRef(props, 'snapshot')
const changes = computed(() => snapshot.value ? expirations(snapshot.value) : [])
const instant = computed(() => changes.value.find(t => t <= props.now) ?? props.now)
const graph = computed(() => snapshot.value && projectNetwork(snapshot.value, instant.value))
const media = window.matchMedia('(max-width: 940px)')
const narrow = ref(media.matches)
const resize = () => { narrow.value = media.matches }
onMounted(() => media.addEventListener('change', resize))
onUnmounted(() => media.removeEventListener('change', resize))
const plot = computed(() => graph.value && layout(graph.value.nodes, graph.value.edges, false, !narrow.value))
const eligible = computed(() => graph.value?.edges.filter(e => !e.to.monitor && e.active) ?? [])
const direct = computed(() => eligible.value.filter(e => !e.different && e.path.startsWith('direct')).length)
const relay = computed(() => eligible.value.filter(e => !e.different && (e.path === 'derp' || e.path === 'peer_relay')).length)
const issues = computed(() => graph.value?.edges.filter(e => !e.to.monitor && e.reports.some(r => r.quality?.probes?.timed_out)).length ?? 0)
// Rank observations independently, never add counters from two writers or
// from the reverse direction. Keep quiet, measured zeroes distinct from gaps.
const measurements = computed(() => graph.value?.edges.flatMap(e => e.to.monitor ? [] :
  e.reports.flatMap(r => {
    if (!r.quality) return []
    const t = r.quality.traffic
    const rate = t ? (Number(t.rx_bytes) + Number(t.tx_bytes)) / t.covered_ms : 0
    return [{ e, r, quality: r.quality, rate, loss: r.quality.probes?.loss_percent ?? 0 }]
  })).sort((a, b) => b.loss - a.loss || b.rate - a.rate).slice(0, 4) ?? [])
function tone(e: Edge) {
  return 'net-' + (e.to.monitor ? 'monitor' : e.different ? 'different' : e.active ? e.path : 'quiet')
}
</script>

<template>
  <a href="#topology" class="panel overview-map" :aria-label="ui('打开全网拓扑')">
    <div class="preview-copy">
      <h2><Waypoints/>{{ ui('全网拓扑') }}<ArrowUpRight/></h2>
      <template v-if="graph">
        <div class="preview-total"><b>{{ graph.nodes.length }}</b> {{ ui('个节点') }} <span>·</span> <b>{{ eligible.length }}</b> {{ ui('个活跃方向') }}</div>
        <div class="tiny-key"><span><i class="net-direct_ipv4"/>{{ direct }} {{ ui('直连') }}</span><span><i class="net-derp"/>{{ relay }} {{ ui('中继') }}</span><span><i class="net-unknown"/>{{ eligible.length - direct - relay }} {{ ui('待确认') }}</span></div>
        <div class="preview-foot">{{ graph.fresh }} / {{ snapshot?.sources.length }} {{ ui('个采集器有新鲜采样') }}</div>
        <div v-if="issues" class="probe-alert">{{ issues }} {{ ui('个方向最近一小时出现探测超时') }}</div>
      </template>
      <span v-else class="hint">{{ ui('暂时无法读取全网拓扑，点击重试') }}</span>
    </div>
    <div class="preview-plot" aria-hidden="true">
      <svg v-if="plot?.points.length" :viewBox="[-plot.width / 2, -plot.height / 2, plot.width, plot.height].join(' ')">
        <path v-for="{edge, d} in plot.lines" :key="edge.id" :d="d" :class="tone(edge)" stroke="currentColor" fill="none"
          :stroke-width="edge.active ? 3.5 : 1.7" :stroke-dasharray="edge.active && !edge.to.monitor ? undefined : '6 5'"/>
        <g v-for="{node, radius, x, y, side} in plot.points" :key="node.id" :transform="'translate(' + x + ' ' + y + ')'"
          :class="{ reporter: node.collectors.length, receiver: node.monitor }">
          <circle v-if="node.collectors.length" :r="radius + 10" fill="currentColor" opacity=".13"/>
          <circle :r="radius + 2" fill="currentColor" stroke-width="3" stroke="var(--surface,white)"/>
          <circle v-if="node.collectors.length" r="5" fill="var(--surface,white)"/>
          <text v-if="!side || plot.points.length <= 10" :x="side * (radius + 12)" :y="side ? 7 : radius + 31"
            :text-anchor="side === 0 ? 'middle' : side === 1 ? 'start' : 'end'">{{ node.name.length > 13 ? node.name.slice(0, 12) + '…' : node.name }}</text>
        </g>
      </svg>
      <span v-else-if="graph" class="hint">{{ ui('暂无可展示的节点') }}</span>
    </div>
  </a>
  <section v-if="measurements.length" class="panel observation-highlights">
    <div class="panel-head">
      <h2><ChartNoAxesCombined/>{{ ui('通信质量') }}</h2>
      <a class="text-link" href="#topology">{{ ui('全网拓扑') }}<ArrowRight/></a>
    </div>
    <p class="hint">{{ ui('最近采样区间的加密收发量与近一小时的探测结果。优先显示探测超时和流量较大的观测，各来源分开统计。') }}</p>
    <a v-for="{ e, r, quality } in measurements" :href="networkURL(r.source, e.to.id)"
       :key="e.id + '/' + r.source.agent_id" class="highlight">
      <span class="flow"><b class="truncate">{{ e.from.name }}</b><ArrowRight/><b class="truncate">{{ e.to.name }}</b><small>{{ modeName(r.source) }}</small></span>
      <LinkMetrics :data="quality" compact/>
      <ChevronRight/>
    </a>
  </section>
</template>

<style scoped>
.overview-map { display:grid; grid-template-columns:minmax(275px, 31%) minmax(0, 1fr); background:var(--surface,white); color:var(--ink); isolation:isolate; overflow:hidden; transition:border-color .18s, box-shadow .18s }
.overview-map:hover { border-color:#6ebea3; box-shadow:0 4px 18px #154e420c }
.preview-copy { padding:22px var(--pad); align-self:center }
h2,.preview-total,.tiny-key,.tiny-key span { display:flex; align-items:center; gap:8px }
h2 svg { color:var(--green) }
h2 svg:last-child { margin-left:2px; transition:transform .2s }
.overview-map:hover h2 svg:last-child { transform: translate(2px,-2px) }
.preview-total { margin:11px 0 8px; color:var(--muted); font-size:13px; flex-wrap:wrap; gap:6px }
.preview-total b { color:var(--ink); font-size:25px; font-weight:650; line-height:1.25 }
.preview-total span { margin-inline:4px }
.tiny-key { margin:11px 0; flex-wrap:wrap; gap:5px 15px; font-size:12px }
.tiny-key i { width:7px; height:7px; background:currentColor; border-radius:50% }
.preview-foot, .probe-alert { font-size:12px; color:var(--muted) }
.probe-alert { color:var(--warn,#a14e18); margin-top:5px }
.preview-plot { display:grid; place-items:center; min-width:0; background-color:var(--plot,#f5faf8); background-image:radial-gradient(var(--grid,#d8e6df) .9px, transparent 1px); background-size:16px 16px; border-left:1px solid var(--line) }
.preview-plot svg { width:100%; height:clamp(196px,17vw,265px); padding:8px }
.preview-plot g { color:#81979a }
.preview-plot .receiver { color:#608adb }
.preview-plot .reporter { color:var(--green) }
text { font-size:25px; font-weight:600; paint-order:stroke; fill:var(--ink); stroke:var(--plot,#f5faf8); stroke-width:6px; stroke-linejoin:round }
.observation-highlights p { padding:0 var(--pad) 14px }
.highlight { display:grid; grid-template-columns:minmax(0, 2fr) minmax(0,3fr) 17px; align-items:center; gap:12px; padding:14px var(--pad); border-top:1px solid var(--line); font-size:13px }
.highlight:hover { background:var(--soft) }
.highlight .link-metrics { grid-column:auto }
.flow { display:grid; grid-template-columns:minmax(0,1fr) 17px minmax(0,1fr) auto; align-items:center; gap:8px }
.flow small { color:var(--muted); padding:2px 7px; background:var(--soft); border-radius:6px }
.flow svg { color:var(--green) }
.highlight > svg { color:var(--muted) }
@media(max-width:1050px) {
  .highlight { grid-template-columns:minmax(0,1fr) 17px; gap:8px }
  .highlight > svg { grid-column:2; grid-row:1/3 }
}
@media(max-width:760px) {
  .overview-map { grid-template-columns:1fr }
  .preview-copy { padding:16px var(--pad) }
  .preview-plot { border-left:0; border-top:1px solid var(--line) }
  .preview-plot svg { height:165px }
  .preview-total b { font-size:20px }
}
</style>
