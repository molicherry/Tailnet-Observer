<script setup lang="ts">
import { ui } from './locale'
import { computed, defineAsyncComponent, onMounted, onUnmounted, ref, toRef } from 'vue'
import { ArrowUpRight, Waypoints, ArrowRight, ChevronRight, ChartNoAxesCombined,
  Network, Activity, Route, Radar, Radio, CircleHelp, AlertTriangle } from '@lucide/vue'
import { edgePath, expirations, networkURL, projectNetwork, type Edge, type NetworkSnapshot } from './network'
import { modeName, sourceState, samplingPeriod, percent, age } from './model'
import { networkOverview } from './networkOverview'
const PathChart = defineAsyncComponent(() => import('./PathChart.vue'))
import LinkMetrics from './LinkMetrics.vue'
import PathBadge from './PathBadge.vue'
import TrafficUsage from './TrafficUsage.vue'
import { layout } from './networkLayout'

const props = defineProps<{ snapshot?: NetworkSnapshot; now: number; error: boolean; admin: boolean }>()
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
const summary = computed(() => graph.value && networkOverview(graph.value, instant.value))
const eligible = computed(() => summary.value?.active ?? [])
const activeLabel = computed(() => summary.value?.available ? eligible.value.length : '—')
const sources = computed(() => summary.value?.sources ?? [])
const direct = computed(() => eligible.value.filter(e => !e.different && e.path.startsWith('direct')).length)
const relay = computed(() => eligible.value.filter(e => !e.different && (e.path === 'derp' || e.path === 'peer_relay')).length)
const issues = computed(() => graph.value?.edges.filter(e => !e.from.monitor && !e.to.monitor && e.reports.some(r => r.quality?.probes?.timed_out)).length ?? 0)
// Rank observations independently, never add counters from two writers or
// from the reverse direction. Keep quiet, measured zeroes distinct from gaps.
const measurements = computed(() => graph.value?.edges.flatMap(e => e.from.monitor || e.to.monitor ? [] :
  e.reports.flatMap(r => {
    if (!r.quality) return []
    const t = r.quality.traffic
    const rate = t ? (Number(t.rx_bytes) + Number(t.tx_bytes)) / t.covered_ms : 0
    return [{ e, r, quality: r.quality, rate, gaps: r.quality.passive?.loss_percent ?? 0, loss: r.quality.probes?.loss_percent ?? 0 }]
  })).sort((a, b) => b.loss - a.loss || b.gaps - a.gaps || b.rate - a.rate).slice(0, 4) ?? [])
function tone(e: Edge) {
  return 'net-' + (e.purpose !== 'business' ? 'monitor' : e.different ? 'different' : e.active ? e.path : 'quiet')
}
</script>

<template>
  <a href="#topology" class="panel overview-map" :aria-label="ui('打开全网拓扑')">
    <div class="preview-copy">
      <h2><Waypoints/>{{ ui('全网拓扑') }}<ArrowUpRight/></h2>
      <template v-if="graph && summary">
        <div class="preview-total"><b>{{ graph.nodes.length }}</b> {{ ui('个节点') }} <span>·</span> <b>{{ activeLabel }}</b> {{ ui('个活跃方向') }}</div>
        <div v-if="summary.available" class="tiny-key"><span><i class="net-direct_ipv4"/>{{ direct }} {{ ui('直连') }}</span><span><i class="net-derp"/>{{ relay }} {{ ui('中继') }}</span><span><i class="net-unknown"/>{{ eligible.length - direct - relay }} {{ ui('待确认') }}</span></div>
        <div class="preview-foot">{{ graph.fresh }} / {{ snapshot?.sources.length }} {{ ui('个采集器有新鲜采样') }}</div>
        <div v-if="issues" class="probe-alert">{{ issues }} {{ ui('个方向最近一小时出现探测超时') }}</div>
      </template>
      <span v-else class="hint">{{ ui('缺少全网快照，请刷新或打开全网拓扑。') }}</span>
    </div>
    <div class="preview-plot" aria-hidden="true">
      <svg v-if="plot?.points.length" :viewBox="[-plot.width / 2, -plot.height / 2, plot.width, plot.height].join(' ')">
        <path v-for="{edge, d} in plot.lines" :key="edge.id" :d="d" :class="tone(edge)" stroke="currentColor" fill="none"
          :stroke-width="edge.active ? 3.5 : 1.7" :stroke-dasharray="edge.active && edge.purpose === 'business' ? undefined : '6 5'">
          <title>{{ edge.from.name }} → {{ edge.to.name }} · {{ edgePath(edge) }}</title>
        </path>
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
  <div v-if="summary?.silent || summary?.presence.conflict || summary?.conflicting" class="notice" role="status">
    <AlertTriangle/>
    <div>
      <p v-if="summary.silent">{{ summary.silent }} {{ ui('个采集器失联。仅凭失联无法判断设备是否离线。') }}</p>
      <p v-if="summary.presence.conflict">{{ summary.presence.conflict }} {{ ui('台设备的状态观测不一致') }}</p>
      <p v-if="summary.conflicting">{{ summary.conflicting }} {{ ui('个方向的路径观测不一致，已计入未知路径。') }}</p>
    </div>
  </div>
  <section class="metrics" :aria-label="ui('全网指标')">
    <a class="metric panel" href="#topology">
      <div><span class="icon-tile"><Network/></span>{{ summary?.seen && !graph?.fresh ? ui('上次可见节点') : ui('可见节点') }}<ArrowUpRight class="end-icon"/></div>
      <strong>{{ summary?.seen ? graph?.nodes.length : '—' }}</strong>
      <p v-if="summary?.seen && graph?.fresh" class="presence-summary">
        {{ ui('在线') }} {{ summary.presence.online }} {{ ui('· 离线') }} {{ summary.presence.offline }}<template v-if="summary.presence.unknown">{{ ui(' · 未知') }} {{ summary.presence.unknown }}</template>
      </p>
      <p v-else>{{ ui('在线状态未知') }}</p>
      <p v-if="summary?.presence.expired" class="expiry-summary">{{ summary.presence.expired }} {{ ui('台密钥已过期') }}</p>
    </a>
    <a class="metric panel" href="#topology">
      <div><span class="icon-tile blue"><Activity/></span>{{ ui('活跃方向') }}<ArrowUpRight class="end-icon"/></div>
      <strong>{{ activeLabel }}</strong>
      <p>{{ summary?.available ? summary.business.length + ui(' 个业务方向') : ui('缺少当前观测') }}</p>
    </a>
    <section class="metric panel">
      <div><span class="icon-tile violet"><Route/></span>{{ ui('已知路径比例') }}</div>
      <strong>{{ summary ? percent(summary.known, eligible.length) : '—' }}</strong>
      <p>{{ eligible.length ? summary?.known + ' / ' + eligible.length + ui(' 个活跃方向') : ui('暂无活跃路径样本') }}</p>
    </section>
    <section class="metric panel">
      <div><span class="icon-tile amber"><Radar/></span>{{ ui('节点采集覆盖率') }}</div>
      <strong>{{ summary?.seen && graph ? percent(summary.covered, graph.nodes.length) : '—' }}</strong>
      <p>{{ summary?.seen ? summary.covered + ' / ' + graph?.nodes.length + ui(' 台有新鲜本机快照') : ui('尚无可见快照') }}</p>
    </section>
  </section>
  <div v-if="summary && graph" class="summary-grid">
    <section class="panel distribution">
      <div class="panel-head">
        <h2><Route/>{{ ui('活跃路径分布') }}</h2>
        <a class="text-link" href="#topology">{{ ui('查看方向') }}<ArrowRight/></a>
      </div>
      <div class="chart-body">
        <div class="ring">
          <PathChart :groups="summary.groups"/>
          <div><strong>{{ activeLabel }}</strong><span>{{ ui('活跃方向') }}</span></div>
        </div>
        <ul :aria-label="ui('路径图例')">
          <li v-for="group in summary.groups" :key="group.key">
            <i :class="group.key"></i><span>{{ group.label }}</span><b>{{ summary.available ? group.count : '—' }}</b>
            <span>{{ percent(group.count, eligible.length) }}</span>
          </li>
        </ul>
      </div>
      <div class="chart-note"><CircleHelp/>{{ snapshot?.receiver_mode === 'host' ? ui('接收端复用宿主机。与宿主机的混合链路不计入业务统计。') : ui('同一方向只计一次。反向单独统计，监控链路不计入业务。') }}</div>
    </section>
    <section class="panel collector fleet">
      <div class="panel-head">
        <h2><Radio/>{{ ui('采集状态') }}</h2>
        <a v-if="admin && snapshot?.managed" class="text-link" href="#collectors">{{ ui('管理采集器') }}<ArrowRight/></a>
      </div>
      <p v-if="error" class="fleet-error">{{ ui('读取失败') }}</p>
      <ul v-if="sources.length" class="writers">
        <li v-for="s in sources" :key="s.agent_id">
          <a :href="'#topology/node/' + encodeURIComponent(s.node_id)">
            <div><b class="truncate">{{ s.machine_name || s.node_id }}</b><small>{{ modeName(s) }}</small></div>
            <span class="truncate">{{ age(s.sampled_at, now) }}<template v-if="modeName(s) !== 'Embedded'"> · {{ ui('本次采样周期') }} {{ samplingPeriod(s) || ui('尚未确认') }}</template></span>
            <span :class="['writer-state', { healthy: s.registered && s.fresh_until && Date.parse(s.fresh_until) > now && s.reporting_until && Date.parse(s.reporting_until) > now }]">
              <i></i>{{ sourceState(s, now) }}
            </span>
          </a>
        </li>
      </ul>
      <div v-else-if="snapshot && !error" class="empty">{{ ui('暂无已授权的采集器。') }}</div>
      <a v-if="sources.length" class="text-link drill" href="#source">{{ ui('单机概览') }}<ArrowRight/></a>
    </section>
  </div>
  <TrafficUsage v-if="snapshot && graph" :snapshot="snapshot" :now="now"/>
  <section v-if="measurements.length" class="panel observation-highlights">
    <div class="panel-head">
      <h2><ChartNoAxesCombined/>{{ ui('通信质量') }}</h2>
      <a class="text-link" href="#topology">{{ ui('全网拓扑') }}<ArrowRight/></a>
    </div>
    <p class="hint">{{ ui('最近区间的流量与被动质量，另列近一小时的主动探测。入站指右侧设备发往左侧采集端。优先显示隧道缺口和探测超时。') }}</p>
    <a v-for="{ e, r, quality } in measurements" :href="networkURL(r.source, e.to.id)"
       :key="e.id + '/' + r.source.agent_id" class="highlight">
      <span class="flow"><b class="truncate">{{ e.from.name }}</b><ArrowRight/><b class="truncate">{{ e.to.name }}</b><small>{{ modeName(r.source) }}</small>
        <span class="flow-path"><PathBadge :link="r" :fresh="r.fresh"/></span>
      </span>
      <LinkMetrics :data="quality" :current-path="r.fresh && r.activity === 'active' ? r.path : 'unknown'" compact/>
      <ChevronRight/>
    </a>
  </section>
</template>

<style scoped>
.writers { padding:0 var(--pad); max-height:270px; overflow:auto; flex:1; list-style:none }
.writers li + li { border-top:1px solid var(--line) }
.writers a { display:grid; grid-template-columns:minmax(0,1fr) auto; padding:13px 0; align-items:center; gap:4px 12px; color:var(--ink) }
.writers a:hover b { color:var(--green) }
.writers a div,.writer-state { display:flex; align-items:center; gap:7px }
.writers a div b { min-width:0 }
.writers small { font-size:11px; color:var(--muted); background:var(--soft); padding:1px 6px; border-radius:4px }
.writers span { color:var(--muted); font-size:12px }
.writer-state { grid-column:2; grid-row:1/3 }
.writer-state i { width:7px; height:7px; border-radius:50%; background:currentColor }
.writer-state.healthy { color:var(--green) }
.drill,.fleet-error { margin:12px var(--pad) 16px; align-self:flex-start }
.fleet-error { color:var(--warn,#a14e18) }
@media(max-width:480px){
  .writers a { grid-template-columns:minmax(0,1fr) }
  .writer-state { grid-column:auto; grid-row:auto }
}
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
.flow-path { grid-column: 1/-1; min-width: 0 }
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
