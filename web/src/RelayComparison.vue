<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { ChartNoAxesColumn, ChevronDown } from '@lucide/vue'
import { ApiError, request, sourceRoute } from './api'
import { ui } from './locale'
import { countText, duration, hour, minute } from './history'
import { timeText } from './model'
import { changesToReview, excluded, latency, portion, reachability, shareChange, usage, validComparison, type Comparison, type Method, type Period } from './relayComparison'

const props = defineProps<{ source: string; target: string; agent: string; now: string; retry: number }>()
const emit = defineEmits<{ unauthorized: []; limited: [] }>()
const open = ref(false)
const hours = ref(1)
const pivot = ref('')
const pending = ref(false)
const note = ref('')
const result = shallowRef<Comparison>()
const columns = computed(() => result.value ? [result.value.before, result.value.after] : [])
const limit = computed(() => Date.parse(props.now))
const span = computed(() => hours.value * hour)
const minimum = computed(() => Math.ceil((limit.value - 168 * hour + span.value) / minute) * minute)
const maximum = computed(() => Math.floor((limit.value - span.value) / minute) * minute)
const stamp = (ms: number) => new Date(ms - new Date(ms).getTimezoneOffset() * minute).toISOString().slice(0, 16)
const selected = computed(() => Date.parse(pivot.value))
const valid = computed(() => selected.value >= minimum.value && selected.value <= maximum.value &&
  selected.value % minute === 0 && stamp(selected.value) === pivot.value)
const signals = computed(() => result.value ? changesToReview(result.value) : [])
const delta = computed(() => result.value ? shareChange(result.value.before, result.value.after) : '—')
const methods = computed(() => (['icmp', 'disco'] as const).filter(method => columns.value.some(p => p.probes.some(v => v.method === method))))
const incomplete = computed(() => columns.value.some(p => p.limited || p.probes_limited))
const reply = (method: Method) => method === 'icmp' ? 'ICMP' : 'Disco'
const formatDate = (ms: number) => timeText(new Date(ms).toISOString(), true)
function windowText(after: boolean) {
  const at = selected.value
  return formatDate(after ? at : at - span.value) + ' – ' + formatDate(after ? at + span.value : at)
}
function volume(p: Period) {
  return p.volume ? countText(p.volume.derp_tx) + ' / ' + countText(p.volume.derp_rx) + ' B' : '—'
}
let inFlight: AbortController | undefined
function clearResult() {
  inFlight?.abort()
  pending.value = false
  result.value = undefined
  note.value = ''
}
function toggle() {
  open.value = !open.value
  if (!open.value) inFlight?.abort()
  pending.value = false
  if (!pivot.value) pivot.value = stamp(maximum.value)
}
watch(hours, () => {
  if (!valid.value) pivot.value = stamp(maximum.value)
  clearResult()
})
watch(pivot, clearResult)
watch(() => [props.agent, props.source, props.target], clearResult)
onBeforeUnmount(() => inFlight?.abort())

async function compare() {
  if (pending.value || props.retry || !valid.value) return
  clearResult()
  const hoursEach = hours.value
  const cut = selected.value / 1000
  const { agent, source, target } = props
  if (!/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/.test(target)) return
  const controller = new AbortController()
  inFlight = controller
  pending.value = true
  try {
    const route = sourceRoute(agent, `links/${target}/history/compare/${cut}/${hoursEach}`)
    const data = await request<Comparison>(route, undefined, undefined, controller.signal)
    if (controller.signal.aborted) return
    if (!validComparison(data, source, target, cut, hoursEach)) throw new ApiError(502)
    result.value = data
  } catch (e) {
    if (controller.signal.aborted) return
    if (e instanceof ApiError && [401, 403].includes(e.status)) { emit('unauthorized'); return }
    if (e instanceof ApiError && e.status === 429) {
      note.value = '历史查询频繁，请稍后重试。'
      emit('limited')
    } else {
      note.value = e instanceof ApiError && e.status === 404 ? '请核对采集端、对端及最近 7 天的时间范围。' : '暂时无法读取对比数据。'
    }
  } finally {
    if (!controller.signal.aborted) pending.value = false
  }
}
</script>

<template>
  <section class="relay-compare" :aria-label="ui('DERP 前后对比')">
    <button class="review-toggle" :aria-expanded="open" @click="toggle">
      <ChartNoAxesColumn :size="18"/><strong>{{ ui('DERP 前后对比') }}</strong>
      <span>{{ ui('同一方向 · 只读历史') }}</span><ChevronDown :size="16"/>
    </button>
    <div v-if="open" class="review-content">
      <p>{{ ui('选择部署或调整中继的时间。只比较最近 7 天内前后等长的原始记录，不发起探测。') }}</p>
      <form @submit.prevent="compare">
        <label>{{ ui('分界时间（本地）') }}<input v-model="pivot" required type="datetime-local" :min="stamp(minimum)" :max="stamp(maximum)"></label>
        <label>{{ ui('前后各取') }}<select v-model.number="hours">
          <option v-for="n in [1, 3, 6, 12, 24, 72]" :key="n" :value="n">{{ n }}{{ ui(' 小时') }}</option>
        </select></label>
        <button type="button" class="outline" @click="pivot = stamp(maximum)">{{ ui('最近时段') }}</button>
        <button type="submit" class="primary" :disabled="pending || retry > 0 || !valid">{{ pending ? ui('读取中…') : ui('对比时段') }}</button>
      </form>
      <p v-if="!valid" class="review-warning">{{ ui('前后两个时段都需在最近 7 天内，并且已经结束。') }}</p>
      <p v-if="note" role="alert">{{ ui(note) }} <span v-if="retry">{{ retry }} {{ ui('秒后可重试。') }}</span></p>
      <template v-if="result">
        <div class="review-dates">
          <div><b>{{ ui('调整前') }}</b> {{ windowText(false) }}</div>
          <div><b>{{ ui('调整后') }}</b> {{ windowText(true) }}</div>
        </div>
        <div class="review-result" role="status">
          <strong>{{ usage(result.after.volume).observed ? ui('调整后有 DERP 收发') : ui('调整后尚未验证 DERP 使用') }}</strong>
          <span v-if="delta !== '—'">{{ ui('DERP 字节占比变化') }} {{ delta }} {{ ui('个百分点') }}</span>
          <p>{{ ui('单站点效果未验证。计数覆盖所有 DERP，选路名称不能证明某台中继承载了这些字节。') }}</p>
          <p v-if="incomplete" class="review-warning">{{ ui('样本数量达到上限，仅显示已读取的部分。') }}</p>
        </div>
        <aside v-if="signals.length" class="compare-clues">
          <strong>{{ ui('值得复查的变化') }}</strong><span>R12 · compare-1 · {{ ui('置信度低') }}</span>
          <p>{{ source }} → {{ target }} · {{ windowText(false) }} / {{ windowText(true) }}</p>
          <div v-for="item in signals" :key="item.method + item.metric">
            <b>{{ item.metric === 'derp_p95' ? ui('DERP Disco 往返时间 P95 上升') : reply(item.method) + ui(' 回应率下降') }}</b>
            {{ item.before }} → {{ item.after }}
          </div>
          <p>{{ ui('仅比较前后各至少 5 次的同类样本。分界由你选择，尚未核实部署、负载与对照线路，超时也无法定位到中继。建议对照双端选路和同一时段的其他链路。') }}</p>
        </aside>
        <table>
          <thead><tr><th scope="col">{{ ui('观测指标') }}</th><th scope="col">{{ ui('调整前') }}</th><th scope="col">{{ ui('调整后') }}</th></tr></thead>
          <tbody>
            <tr><th scope="row">{{ ui('DERP 字节占比') }}</th><td v-for="(p,i) in columns" :key="i" class="emphasis">{{ usage(p.volume).label }}</td></tr>
            <tr><th scope="row">{{ ui('DERP 发送 / 接收') }}</th><td v-for="(p,i) in columns" :key="i">{{ volume(p) }}</td></tr>
            <tr><th scope="row">{{ ui('收发计数覆盖率') }}</th><td v-for="(p,i) in columns" :key="i">{{ portion(p.covered_ms, span) }} · {{ duration(p.covered_ms) }}</td></tr>
            <tr><th scope="row">{{ ui('DERP 选路时长占比') }}</th><td v-for="(p,i) in columns" :key="i">{{ portion(p.derp_ms,p.known_ms) }}</td></tr>
            <tr><th scope="row">{{ ui('未知时长（含缺口）') }}</th><td v-for="(p,i) in columns" :key="i">{{ duration(p.unknown_ms) }}</td></tr>
            <tr><th scope="row">{{ ui('计数中断 / 事件缺口') }}</th><td v-for="(p,i) in columns" :key="i">{{ p.breaks }} / {{ p.event_gaps }}</td></tr>
            <template v-for="method in methods" :key="method">
              <tr><th scope="row">{{ reply(method) }} {{ ui('回应率') }}</th><td v-for="(p,i) in columns" :key="i">{{ reachability(p,method) }}</td></tr>
              <tr><th scope="row">{{ reply(method) }} P50 / P95</th><td v-for="(p,i) in columns" :key="i">{{ latency(p,method) }}</td></tr>
            </template>
            <tr><th scope="row">DERP Disco P50 / P95</th><td v-for="(p,i) in columns" :key="i">{{ latency(p,'disco',true) }}</td></tr>
            <tr v-if="columns.some(excluded)"><th scope="row">{{ ui('排除的测量') }}</th><td v-for="(p,i) in columns" :key="i">{{ excluded(p) }}</td></tr>
          </tbody>
        </table>
        <p>{{ ui('字节占比按已覆盖区间全部收发计算，选路占比只看已知活跃时长。缺口和不同时段的负载会影响结果。') }}</p>
        <p>{{ ui('回应率只统计回复和超时。中继 RTT 汇总所有明确经过 DERP 的 Disco 回复，未记录每次的区域。ICMP 和直连心跳不计入。横线表示证据不足。') }}</p>
      </template>
    </div>
  </section>
</template>

<style scoped>
.relay-compare { margin-top: 18px; border: 1px solid var(--line); border-radius: 12px; overflow: hidden; color: var(--ink); font-variant-numeric: tabular-nums }
.review-toggle { width: 100%; padding: 13px 15px; text-align: left; font-size: 14px; display: flex; align-items: center; color: inherit; gap: 8px; background: var(--soft); border: 0; cursor: pointer }
.review-toggle:focus-visible { outline-offset: -3px }
.review-toggle svg { flex: none; color: var(--green) }
.review-toggle svg:last-child { margin-left: auto }
.review-toggle[aria-expanded=true] svg:last-child { transform: rotate(180deg) }
.review-toggle span { color: var(--muted); font-size: 12px; margin-inline-start: 5px }
.review-content { padding: 10px 16px 16px; font-size: 13px }
.review-content p { color: var(--muted); font-size: 12px; line-height: 1.6; margin-top: 7px }
.review-content form { display: flex; align-items: end; flex-wrap: wrap; gap: 10px; margin: 13px 0 6px }
.review-content label { font-size: 12px; display: grid; gap: 5px; min-width: 0; flex: 1 1 118px; color: var(--muted) }
.review-content label:first-child { flex: 2 1 222px }
.review-content input, .review-content select { font: inherit; font-size: 13px; color: var(--ink); width: 100%; min-width: 0; background: var(--surface); border: 1px solid var(--line); min-height: 38px; border-radius: 8px; padding: 6px 8px; box-sizing: border-box }
.review-content .review-warning, .review-content [role=alert] { color: var(--warn) }
.review-content table { width: 100%; table-layout: fixed; border-collapse: collapse; margin-bottom: 12px; font-size: 13px; color: inherit }
.review-content td, .review-content th { border-bottom: 1px solid var(--line); padding: 10px 6px; text-align: right; overflow-wrap: anywhere }
.review-content th:first-child { width: 35%; text-align: left }
.review-content tbody th { color: var(--muted); font-weight: 400 }
.review-content .emphasis { color: var(--green); font-size: 17px; font-weight: 640 }
.review-dates { display: flex; flex-wrap: wrap; font-size: 12px; gap: 6px 24px; margin: 16px 0 10px; overflow-wrap: anywhere }
.review-result { padding: 12px; margin: 8px 0; background: var(--soft); border-radius: 10px }
.compare-clues { background: var(--soft); border-inline-start: 3px solid var(--warn); border-radius: 6px; padding: 11px 13px; overflow-wrap: anywhere }
.compare-clues span { font-size: 12px; color: var(--muted); display: inline-block; margin-inline-start: 9px }
.compare-clues div { margin-top: 7px; display: flex; justify-content: space-between; flex-wrap: wrap; gap: 3px 14px }
.review-result span { display: inline-block; margin-inline-start: 12px }
@media (max-width: 620px) {
  .review-toggle span { display: none }
  .review-content { padding: 8px 10px 12px }
  .review-content label { flex: 1 1 100% }
  .review-content table { font-size: 12px }
  .review-content td, .review-content th { padding: 9px 3px }
  .review-result span { display: block; margin: 6px 0 0 }
}
</style>
