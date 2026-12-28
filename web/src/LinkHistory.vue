<script setup lang="ts">
import { ui } from './locale'
import { computed, onUnmounted, ref, shallowRef, watch } from 'vue'
import { ArrowRight, ChevronLeft, ChevronRight, CircleHelp, History, RefreshCw } from '@lucide/vue'
import { ApiError, historyWaitSeconds, request, sourceRoute } from './api'
import { day, hour, duration, label, metrics, series, validReport, type HistoryReport } from './history'
import { modeName, timeText, type Link } from './model'
import HistoryTrend from './HistoryTrend.vue'
import CoreTraffic from './CoreTraffic.vue'
import RelayComparison from './RelayComparison.vue'
import ProbeHistory from './ProbeHistory.vue'

const props = defineProps<{ source: string; agent: string; sourceName: string; targetName: string; link: Link; refreshed: string }>()
const mode = computed(() => props.link.core ? modeName({ agent_id: props.agent }) : 'Lite')
const emit = defineEmits<{ unauthorized: [] }>()
const report = shallowRef<HistoryReport>()
const busy = ref(false)
const message = ref('')
const page = ref(0)
const size = 5
type Range = 'day' | 'week' | { from: number; until: number }
const range = shallowRef<Range>('day')
const custom = ref(false)
const latest = computed(() => Math.floor(Date.parse(props.refreshed) / hour) * hour)
function inputTime(ms: number) {
  return new Date(ms - new Date(ms).getTimezoneOffset() * 60000).toISOString().slice(0, 16)
}
const since = ref(inputTime(latest.value - 7 * day))
const until = ref(inputTime(latest.value))
const rangeError = ref('')
const period = computed(() => range.value === 'day' ? ui('24 小时') : range.value === 'week' ? ui('7 天') : ui('自定义'))
const width = computed(() => range.value === 'day' ? day : range.value === 'week' ? 7 * day : range.value.until - range.value.from)
const totals = computed(() => metrics(report.value?.totals_ms ?? {}, width.value, props.link.core))
function selectRange(next: Range) {
  custom.value = typeof next !== 'string'
  rangeError.value = ''
  if (range.value === next) return
  report.value = undefined
  message.value = ''
  page.value = 0
  range.value = next
  void refresh()
}
function applyRange() {
  const from = Date.parse(since.value)
  const end = Date.parse(until.value)
  if (!Number.isFinite(from) || !Number.isFinite(end) || from % hour || end % hour || from >= end ||
      end > latest.value || from < latest.value - 365 * day) {
    rangeError.value = ui('请选择最近 365 天内的完整 UTC 小时，开始时间需早于结束时间。')
    return
  }
  selectRange({ from, until: end })
}
const changes = computed(() => report.value?.changes.slice().reverse().slice(page.value * size, (page.value + 1) * size))
const pages = computed(() => Math.ceil((report.value?.changes.length ?? 0) / size))
let current: AbortController | undefined
let retryTimer: number | undefined
const retryIn = ref(0)

function updateRetry() {
  window.clearTimeout(retryTimer)
  retryIn.value = historyWaitSeconds()
  if (retryIn.value) retryTimer = window.setTimeout(updateRetry, 1000)
}

function eventEnd(previous: string, at: string) {
  return timeText(at, new Date(previous).toDateString() !== new Date(at).toDateString())
}

async function refresh() {
  current?.abort()
  const controller = new AbortController()
  current = controller
  busy.value = true
  try {
    const target = props.link.target
    if (!/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/.test(target)) throw new ApiError(404)
    const selected = range.value
    const route = sourceRoute(props.agent, selected === 'day' ? `links/${target}/history`
      : selected === 'week' ? `links/${target}/history/7d`
        : `links/${target}/history/range/${selected.from / 1000}/${selected.until / 1000}`)
    const data = await request<HistoryReport>(route, undefined, undefined, controller.signal)
    if (controller.signal.aborted) return
    if (!validReport(data, props.source, props.link, width.value, typeof selected === 'string' ? undefined : selected.from, mode.value === 'Embedded')) throw new ApiError(502)
    report.value = data
    if (page.value >= pages.value) page.value = 0
    message.value = ''
  } catch (e) {
    if (controller.signal.aborted) return
    const status = e instanceof ApiError ? e.status : 0
    if (status === 429) updateRetry()
    if ([401, 403, 404, 502].includes(status)) report.value = undefined
    if (status === 401 || status === 403) return emit('unauthorized')
    message.value = status === 404 ? ui('当前没有此方向的可用历史。') :
      status === 429 ? ui('历史查询频繁，请稍后重试。') : ui('暂时无法读取历史。')
    if (report.value) message.value += ui(' 以下保留上次读取的结果。')
  } finally {
    if (!controller.signal.aborted) busy.value = false
  }
}
watch(() => props.refreshed, () => { void refresh() }, { immediate: true })
onUnmounted(() => {
  current?.abort()
  window.clearTimeout(retryTimer)
})
</script>

<template>
  <section class="panel link-history" aria-labelledby="history-title" :aria-busy="busy">
    <div class="panel-head">
      <h2 id="history-title"><History/>{{ ui('路径历史') }} <span>{{ typeof range === 'string' ? ui('最近 ') + period : period }}</span></h2>
      <span v-if="report" class="caption">{{ report.samples }} {{ ui('个样本') }}</span>
    </div>
    <div class="history-options">
      <div class="trend-range" role="group" :aria-label="ui('历史查询范围')">
        <button :aria-pressed="!custom && range === 'day'" @click="selectRange('day')">{{ ui('最近 24 小时') }}</button>
        <button :aria-pressed="!custom && range === 'week'" @click="selectRange('week')">{{ ui('最近 7 天') }}</button>
        <button :aria-pressed="custom" @click="custom = true">{{ ui('自定义') }}</button>
      </div>
      <span v-if="report?.aggregated" class="caption">{{ ui('来自小时汇总 · 无数据时保留缺口') }}</span>
    </div>
    <form v-if="custom" class="history-options" @submit.prevent="applyRange">
      <label>{{ ui('从') }} <input v-model="since" type="datetime-local" :aria-label="ui('开始时间')" required></label>
      <label>{{ ui('到') }} <input v-model="until" type="datetime-local" :aria-label="ui('结束时间')" required></label>
      <button class="outline" type="submit">{{ ui('查询') }}</button>
      <span class="caption">{{ ui('浏览器本地时间 · 按 UTC 整点查询') }}</span>
      <span v-if="rangeError" role="alert">{{ rangeError }}</span>
    </form>
    <p v-if="message" class="history-message" role="alert">{{ message }}
      <span v-if="retryIn">{{ retryIn }} {{ ui('秒后可重试。') }}</span>
      <button class="text-link" :disabled="busy || retryIn > 0" @click="refresh"><RefreshCw/>{{ ui('重新读取') }}</button></p>
    <p v-if="!report && busy" class="history-message" role="status">{{ ui('正在读取单侧记录…') }}</p>
    <template v-if="report">
      <div class="history-context">
        <span>{{ link.traffic_purpose === 'mixed' ? ui('混合链路') : link.host_receiver ? ui('宿主机链路') : link.observer_server ? ui('监控链路') : ui('业务链路') }} · {{ mode }} {{ ui('单侧采样') }}</span>
        <span class="history-endpoints">{{ sourceName }} <ArrowRight/> {{ targetName }}</span>
        <span>{{ timeText(report.start, true) }} – {{ timeText(report.end, true) }}</span>
      </div>
      <div v-if="report.finding?.version === 'lite-1' && report.finding.rule === 'R02' &&
        report.finding.source === source && report.finding.target === link.target && report.finding.evidence.length >= 2" class="notice">
        <div>
          <strong>{{ ui('反复从直连转为中继 · R02 · 置信度中') }}</strong>
          <p>{{ ui('本窗口至少记录了') }} {{ report.finding.evidence.length }} {{ ui('次切换。请结合两端同一时段的网络变化核查 NAT 和 UDP 状态。单侧采样无法确认原因。') }}</p>
          <details><summary>{{ ui('查看依据 ·') }} {{ report.finding.version }}</summary>
            <p v-for="e in report.finding.evidence" :key="e.at">{{ timeText(e.at, true) }} {{ ui('· 直连转为') }} {{ e.field === 'direct_to_peer_relay' ? 'Peer Relay' : 'DERP' }}</p>
          </details>
        </div>
      </div>
      <dl class="history-totals">
        <div><dt>{{ period }}{{ ui('覆盖率') }}</dt><dd>{{ totals.coverage }}</dd><span>{{ ui('连续观测') }} <span>{{ duration(totals.covered || undefined) }}</span></span></div>
        <div><dt>{{ ui('活跃路径已知比例') }}</dt><dd>{{ totals.knownShare }}</dd><span>{{ ui('活跃') }} <span>{{ duration(totals.active || undefined) }}</span></span></div>
        <div><dt>{{ ui('直连时间占比') }}</dt><dd>{{ totals.directShare }}</dd><span>{{ ui('已知活跃') }} <span>{{ duration(totals.known || undefined) }}</span></span></div>
        <div><dt>{{ ui('DERP 时间占比') }}</dt><dd>{{ totals.derpShare }}</dd><span v-if="link.core">{{ ui('已知活跃时长内') }}</span><span v-else>Lite <span>{{ ui('无法确认 DERP') }}</span></span></div>
      </dl>
      <HistoryTrend v-if="totals.covered" :key="width + ':' + report.minutes_ms.length" :report="report"/>
      <div v-else class="history-empty">
        <History/><strong>{{ ui('暂无连续观测区间') }}</strong>
        <p>{{ ui('累计时长需要同一会话内至少两个连续样本。升级前的记录无法从最新快照还原。') }}</p>
      </div>
      <dl class="history-legend" :aria-label="period + ui('路径时长')">
        <div v-for="s in series" :key="s.key">
          <dt><svg width="11" height="11" aria-hidden="true"><rect x="0.5" y="0.5" width="10" height="10" rx="2" :fill="s.color"/></svg>
            {{ s.label }}</dt>
          <dd v-if="s.key === 'derp' && link.core && totals.known">{{ duration(report.totals_ms.derp ?? 0) }}</dd>
          <dd v-else-if="(s.key === 'derp' || s.key === 'mixed') && !report.totals_ms[s.key]" class="unavailable">{{ ui('未提供') }}</dd>
          <dd v-else>{{ duration(report.totals_ms[s.key]) }}</dd>
        </div>
      </dl>
      <RelayComparison v-if="link.core && !link.observer_server && link.traffic_purpose === 'business' && agent"
        :source="source" :target="link.target" :agent="agent" :now="Date.parse(report.end) > Date.parse(refreshed) ? report.end : refreshed" :retry="retryIn"
        @limited="updateRetry" @unauthorized="emit('unauthorized')"/>
      <CoreTraffic v-if="report.traffic" :key="report.start" :mode="mode" :traffic="report.traffic" :monitor="link.observer_server || link.traffic_purpose === 'mixed'"/>
      <ProbeHistory v-if="link.core && !link.observer_server && !report.aggregated" :full="mode === 'Full'" :stats="report.probe_stats"
        :start="report.start" :end="report.end" :samples="report.probes ?? []" :limited="report.probes_limited"/>
      <p v-else-if="link.core && report.aggregated" class="history-message">{{ ui('小时汇总只保留选路时长。查看分路径流量和核心事件，请选择最近 7 天内的原始记录。') }}</p>
      <div class="history-events">
        <div class="event-head">
          <h3>{{ link.core ? ui('相邻采样的路径变化') : ui('路径切换') }} <span>{{ report.change_count }} {{ ui('次') }}</span></h3>
          <div v-if="pages > 1" class="trend-nav">
            <button class="icon-button" :aria-label="ui('上一页切换记录')" :disabled="page === 0" @click="page--"><ChevronLeft/></button>
            {{ page + 1 }} / {{ pages }}
            <button class="icon-button" :aria-label="ui('下一页切换记录')" :disabled="page + 1 >= pages" @click="page++"><ChevronRight/></button>
          </div>
        </div>
        <p v-if="report.change_count > report.changes.length" class="hint">{{ ui('仅列出最近') }} {{ report.changes.length }} {{ ui('次变化。') }}</p>
        <ul v-if="report.change_count">
          <li v-for="e in changes" :key="e.at">
            <div><b>{{ label(e.from) }}</b><ArrowRight/><b>{{ label(e.to) }}</b></div>
            <span>{{ timeText(e.previous, true) }} – {{ eventEnd(e.previous, e.at) }}</span>
            <span v-if="e.return_after_ms !== null" class="return-time">{{ ui('约') }} {{ duration(e.return_after_ms) }} {{ ui('后恢复直连') }}</span>
          </li>
        </ul>
        <p v-else class="hint">{{ ui('尚未从连续采样中确认路径切换。') }}</p>
      </div>
      <details class="history-notes">
        <summary><CircleHelp/>{{ ui('统计口径与时间质量') }}</summary>
        <p>{{ ui('按同一方向相邻的有效采样近似累计，每段间隔小于 60 秒。无连续观测的时段保留空缺。横线表示数据不足或未记到该类时长。') }}</p>
        <p>{{ ui('覆盖率按连续观测时长除以所选窗口长度计算。活跃路径已知比例按路径已知的活跃时长除以全部活跃时长计算。直连与 DERP 占比仅以路径已知的活跃时长为分母。') }}</p>
        <p>{{ ui('轮询仅反映选定路径。切换发生在列出的两次采样之间，恢复时间按首次观察到中继至再次观察到直连估算。无法推断反向路径或实际流量。') }}</p>
        <p v-if="report.clock_lead">{{ report.clock_lead }} {{ ui('帧的采样时间晚于接收时间。时钟偏差未知，领先超过 30 秒的样本已隔离。') }}</p>
      </details>
      <p v-if="report.limited || report.excluded" class="history-message" role="status">
        {{ report.limited ? ui('查询达到上限或部分汇总缺失，仅统计可验证的区间。') : '' }}
        {{ report.excluded ? ui('有 ') + report.excluded + ui(' 帧因时间异常或数据过大未纳入统计。') : '' }}
      </p>
    </template>
  </section>
</template>
