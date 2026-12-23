<script setup lang="ts">
import { computed, ref } from 'vue'
import { trendText, trendValue, type Metric, type ProbePath, type ProbeTrendData } from './measurement'

const props = defineProps<{ trend: ProbeTrendData; english?: boolean; summarized?: boolean }>()
const text = (zh: string, en: string) => props.english ? en : zh
const metric = ref<Metric>('latency')
const filter = ref<ProbePath>()
const chosen = ref<number>()
const hovered = ref<number>()
const currentPath = computed(() => props.trend.series.find(s => s.path === filter.value)?.path ?? props.trend.series[0]?.path)
const pathLabel = (name: ProbePath) => ({
  unknown: text('路径未确认', 'Unverified path'), direct_ipv4: text('直连 IPv4', 'Direct IPv4'),
  direct_ipv6: text('直连 IPv6', 'Direct IPv6'), derp: 'DERP', peer_relay: 'Peer Relay',
})[name]
const stats = computed(() => props.trend.series.find(s => s.path === currentPath.value)?.stats)
const modes = computed(() => [
  { id: 'latency', title: 'RTT · P50' }, { id: 'jitter', title: text('抖动', 'Jitter') },
  { id: 'loss', title: text('探测丢包率', 'Probe loss') },
] as const)
const all = computed(() => props.trend.slots.map(s => trendValue(s, metric.value, currentPath.value)))
const peak = computed(() => {
  if (metric.value === 'loss') return 100
  const max = Math.max(...all.value.map(v => v ?? 0))
  if (max <= 0) return 0
  const step = 10 ** Math.floor(Math.log10(max))
  return Math.ceil(max / step) * step
})
const selected = computed(() => {
  const at = hovered.value ?? chosen.value
  if (at !== undefined && at >= 0 && at < all.value.length) return at
  for (let i = all.value.length - 1; i >= 0; i--) if (all.value[i] != null) return i
  return all.value.length - 1
})
const current = computed(() => props.trend.slots[selected.value]!)
const formatter = computed(() => {
  const s = props.trend.slots
  const long = new Date(s[0]!.start).toDateString() !== new Date(s[s.length - 1]!.end).toDateString()
  return new Intl.DateTimeFormat(props.english ? 'en-GB' : 'zh-CN', {
    month: long ? '2-digit' : undefined, day: long ? '2-digit' : undefined, hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
  })
})
const format = (x: number) => formatter.value.format(x)
const windowText = computed(() => format(current.value.start) + ' – ' + format(current.value.end))
const label = computed(() => {
  const slot = current.value
  if (metric.value === 'loss') {
    const n = slot.received + slot.timeouts
    return n ? text(`超时 ${slot.timeouts} / ${n}`, `Timeouts ${slot.timeouts} / ${n}`) : text('无有效请求', 'No valid requests')
  }
  const data = currentPath.value && slot.byPath[currentPath.value]
  if (metric.value === 'jitter') {
    const n = data?.changes.length ?? 0
    return n ? text(`${n} 组相邻回应`, `${n} adjacent pairs`) : text('缺少可比较的回应', 'No comparable replies')
  }
  const n = data?.samples.length ?? 0
  if (n) return text(`${n} 次回应`, `${n} replies`)
  if (slot.timeouts && !slot.received) return text('仅超时', 'Timeouts only')
  return text('无可用回应', 'No matching replies')
})
const valueText = computed(() => trendText(all.value[selected.value] ?? null, metric.value))
const hasValues = computed(() => all.value.some(v => v !== null))
function selectMetric(next: Metric) {
  metric.value = next
  chosen.value = undefined
  hovered.value = undefined
}
function move(event: KeyboardEvent) {
  const n = all.value.length
  const index = selected.value
  let next: number
  switch (event.key) {
    case 'ArrowLeft': case 'ArrowDown': next = Math.max(0, index - 1); break
    case 'ArrowRight': case 'ArrowUp': next = Math.min(n - 1, index + 1); break
    case 'End': next = n - 1; break
    case 'Home': next = 0; break
    default: return
  }
  event.preventDefault()
  hovered.value = undefined
  chosen.value = next
}
function locate(event: MouseEvent) {
  const r = (event.currentTarget as HTMLElement).getBoundingClientRect()
  const n = all.value.length
  return Math.max(0, Math.min(n - 1, Math.floor((event.clientX - r.left) / r.width * n)))
}
</script>

<template>
  <div role="region" class="probe-trend" :data-mode="metric" :aria-label="text('探测趋势', 'Probe trends')">
    <div class="trend-head">
      <div class="switches" role="group" :aria-label="text('趋势指标','Metric')">
        <button v-for="m in modes" type="button" :key="m.id" :aria-pressed="metric === m.id" @click="selectMetric(m.id)">{{ m.title }}</button>
      </div>
      <select v-if="metric !== 'loss' && trend.series.length > 1" :aria-label="text('测量路径','Probe path')"
        :value="currentPath" @change="filter = ($event.target as HTMLSelectElement).value as ProbePath; chosen = undefined">
        <option v-for="line in trend.series" :key="line.path" :value="line.path">{{ pathLabel(line.path) }}</option>
      </select>
      <span v-else-if="metric === 'loss'">{{ text('全部有效请求','All valid requests') }}</span>
      <span v-else-if="trend.method === 'icmp'">ICMP · IPv4</span>
      <span v-else-if="currentPath">{{ pathLabel(currentPath) }}</span>
    </div>
    <div v-if="hasValues">
      <div class="readout">
        <span>{{ windowText }}</span>
        <strong>{{ valueText }}</strong>
        <span>{{ label }}</span>
        <span v-if="current.excluded">{{ text('已排除','Excluded') }} {{ current.excluded }}</span>
      </div>
      <div class="trend-plot" role="slider" tabindex="0" :aria-label="text('逐时段查看','Inspect time intervals')"
        :aria-valuenow="selected + 1" :aria-valuemin="1" :aria-valuemax="all.length"
        :aria-valuetext="windowText + ' · ' + valueText + ' · ' + label"
        @keydown="move" @pointermove="hovered = locate($event)" @pointerleave="hovered = undefined" @click="chosen = locate($event)">
        <div v-for="(value,i) in all" :key="i" class="bucket" :class="{ current: i === selected }" aria-hidden="true">
          <i v-if="value !== null" class="level" :class="{ zero: value === 0 }"
            :style="{ height: peak ? Math.min(100,100 * value / peak) + '%' : '0%' }"></i>
          <i v-else class="missing"></i>
        </div>
      </div>
      <div class="axis"><span>{{ format(trend.slots[0]!.start) }}</span><span v-if="peak">{{ text('上限','Scale') }} {{ trendText(peak, metric) }}</span><span>{{ format(trend.slots[trend.slots.length-1]!.end) }}</span></div>
    </div>
    <div v-else class="absent">{{ metric === 'jitter' ? text('同一路径至少需要两次有效回应。','Jitter requires two replies on the same path.') :
      metric === 'loss' ? text('此时段无有效请求。','No valid requests in this range.') : text('此时段无有效回应。','No valid replies in this range.') }}</div>
    <div v-if="stats && !summarized && metric !== 'loss'" class="trend-stats">
      <span>{{ trend.method === 'icmp' ? text('本轮','This session') : text('所选路径','Selected path') }} · {{ stats.count }} {{ text('次回应','replies') }}</span>
      <span>P50 <b>{{ trendText(stats.p50,'latency') }}</b></span>
      <span>P95 <b>{{ trendText(stats.p95,'latency') }}</b></span>
      <span>P99 <b>{{ trendText(stats.p99,'latency') }}</b></span>
      <span>{{ text('抖动','Jitter') }} <b>{{ trendText(stats.jitter,'jitter') }}</b></span>
    </div>
    <small v-if="metric === 'jitter'">{{ text('抖动取同类相邻有效回应的 RTT 绝对差均值，按后一次回应的时间归入时段。','Mean absolute RTT change between consecutive comparable replies, grouped by the later reply.') }}</small>
    <small v-else-if="metric === 'loss'">{{ text('仅计算有效请求中的超时比例，无法推算业务丢包。','Timeouts among valid requests only. Application packet loss is unknown.') }}</small>
  </div>
</template>

<style scoped>
.probe-trend { --t-accent:var(--green,var(--teal)); --t-line:var(--line,var(--stroke)); --t-ink:var(--ink,#142f36);
  min-width:0; padding:14px 0 0; border-top:1px solid var(--t-line); margin-top:14px; font-size:12px; line-height:1.5;
  font-variant-numeric:tabular-nums; color:var(--muted); container-type:inline-size }
.probe-trend[data-mode=loss] { --t-accent:var(--warn,#ac5318) }
.probe-trend[data-mode=jitter] { --t-accent:#607aca }
.trend-head,.readout,.trend-stats,.axis,.switches { display:flex; align-items:center; gap:6px 14px; flex-wrap:wrap }
.trend-head,.axis { justify-content:space-between }
.switches { border:1px solid var(--t-line); padding:3px; border-radius:10px; gap:2px; background:var(--soft,#f5faf9) }
.switches button,.trend-head select { background:transparent; border:0; border-radius:7px; padding:5px 10px;
  min-height:28px; font:inherit; cursor:pointer; color:var(--muted); white-space:nowrap; box-shadow:none }
.trend-head select { color:var(--t-ink); border:1px solid var(--t-line); background:var(--soft,#fff) }
.switches button[aria-pressed=true] { color:var(--t-ink); font-weight:650; background:var(--surface,var(--paper,#fff)); box-shadow:0 1px 3px #172c3222 }
.switches button:hover { color:var(--t-ink) }
.readout { margin:12px 0 8px }
.readout strong { font-size:14px; color:var(--t-ink); min-width:4em }
.trend-plot { display:flex; min-height:76px; height:76px; align-items:stretch; position:relative; touch-action:pan-y;
  cursor:crosshair; background:repeating-linear-gradient(to top,var(--t-line),var(--t-line) 1px,transparent 1px,transparent 25px) }
.trend-plot:focus-visible { outline:2px solid var(--t-accent); outline-offset:3px }
.bucket { flex:1; display:flex; align-items:end; justify-content:center; border-radius:5px 5px 0 0 }
.bucket.current { background:color-mix(in srgb,var(--t-accent) 11%,transparent) }
.bucket i { display:block; width:64%; max-width:32px; border-radius:4px 4px 0 0; background:var(--t-accent); min-height:3px; opacity:.65 }
.bucket.current i { opacity:1 }
.bucket .zero { height:3px }
.bucket .missing { min-height:0; height:3px; width:3px; border-radius:50%; margin-bottom:4px; background:var(--muted); opacity:.45 }
.axis { margin-top:6px; font-size:11px; gap:4px }
.trend-stats { margin-top:10px; gap:4px 15px }
.trend-stats b { color:var(--t-ink); font-weight:600; margin-left:3px }
.absent { padding:18px 0; text-align:center }
small { display:block; font-size:12px; margin-top:9px; color:var(--muted) }
@container (max-width:400px) {
  .switches button { padding:4px 7px }
  .readout { gap:4px 10px }
  .axis span:nth-child(2):not(:last-child) { display:none }
}
@media (forced-colors:active) {
  .bucket.current { outline:1px solid Highlight }
  .bucket .level { border:1px solid CanvasText }
  .switches button[aria-pressed=true] { outline:1px solid Highlight }
}
</style>
