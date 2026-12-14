<script setup lang="ts">
import { computed, onUnmounted, ref, shallowRef, watch } from 'vue'
import { ArrowRight, ChevronLeft, ChevronRight, CircleHelp, History, RefreshCw } from '@lucide/vue'
import { ApiError, request, sourceRoute } from './api'
import { duration, label, metrics, series, validReport, type HistoryReport } from './history'
import { timeText, type Link } from './model'
import HistoryTrend from './HistoryTrend.vue'

const props = defineProps<{ source: string; agent: string; sourceName: string; targetName: string; link: Link; refreshed: string }>()
const emit = defineEmits<{ unauthorized: [] }>()
const report = shallowRef<HistoryReport>()
const busy = ref(false)
const message = ref('')
const page = ref(0)
const size = 5
const totals = computed(() => metrics(report.value?.totals_ms ?? {}))
const changes = computed(() => report.value?.changes.slice().reverse().slice(page.value * size, (page.value + 1) * size))
const pages = computed(() => Math.ceil((report.value?.changes.length ?? 0) / size))
let current: AbortController | undefined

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
    const data = await request<HistoryReport>(sourceRoute(props.agent, `links/${target}/history`), undefined, undefined, controller.signal)
    if (controller.signal.aborted) return
    if (!validReport(data, props.source, props.link)) throw new ApiError(502)
    report.value = data
    if (page.value >= pages.value) page.value = 0
    message.value = ''
  } catch (e) {
    if (controller.signal.aborted) return
    const status = e instanceof ApiError ? e.status : 0
    if ([401, 403, 404, 502].includes(status)) report.value = undefined
    if (status === 401 || status === 403) return emit('unauthorized')
    message.value = status === 404 ? '当前没有此方向的可用历史。' :
      status === 429 ? '历史查询频繁，请稍后重试。' : '暂时无法读取历史。'
    if (report.value) message.value += ' 以下保留上次读取的结果。'
  } finally {
    if (!controller.signal.aborted) busy.value = false
  }
}
watch(() => props.refreshed, () => { void refresh() }, { immediate: true })
onUnmounted(() => current?.abort())
</script>

<template>
  <section class="panel link-history" aria-labelledby="history-title" :aria-busy="busy">
    <div class="panel-head">
      <h2 id="history-title"><History/>路径历史 <span>最近 24 小时</span></h2>
      <span v-if="report" class="caption">{{ report.samples }} 个样本</span>
    </div>
    <p v-if="message" class="history-message" role="alert">{{ message }}
      <button class="text-link" :disabled="busy" @click="refresh"><RefreshCw/>重新读取</button></p>
    <p v-if="!report && busy" class="history-message" role="status">正在读取单侧记录…</p>
    <template v-if="report">
      <div class="history-context">
        <span>{{ link.observer_server ? '监控链路' : '业务链路' }} · Lite 单侧采样</span>
        <span class="history-endpoints">{{ sourceName }} <ArrowRight/> {{ targetName }}</span>
        <span>{{ timeText(report.start, true) }} – {{ timeText(report.end, true) }}</span>
      </div>
      <dl class="history-totals">
        <div><dt>24 小时覆盖率</dt><dd>{{ totals.coverage }}</dd><span>连续观测 <span>{{ duration(totals.covered || undefined) }}</span></span></div>
        <div><dt>活跃路径已知比例</dt><dd>{{ totals.knownShare }}</dd><span>活跃 <span>{{ duration(totals.active || undefined) }}</span></span></div>
        <div><dt>直连时间占比</dt><dd>{{ totals.directShare }}</dd><span>已知活跃 <span>{{ duration(totals.known || undefined) }}</span></span></div>
        <div><dt>DERP 时间占比</dt><dd>{{ totals.derpShare }}</dd><span>Lite <span>无法确认 DERP</span></span></div>
      </dl>
      <HistoryTrend v-if="totals.covered" :report="report"/>
      <div v-else class="history-empty">
        <History/><strong>暂无连续观测区间</strong>
        <p>累计时长需要同一会话内至少两个连续样本。升级前的记录无法从最新快照还原。</p>
      </div>
      <dl class="history-legend" aria-label="24 小时路径时长">
        <div v-for="s in series" :key="s.key">
          <dt><svg width="11" height="11" aria-hidden="true"><rect x="0.5" y="0.5" width="10" height="10" rx="2" :fill="s.color"/></svg>
            {{ s.label }}</dt>
          <dd v-if="(s.key === 'derp' || s.key === 'mixed') && !report.totals_ms[s.key]" class="unavailable">未提供</dd>
          <dd v-else>{{ duration(report.totals_ms[s.key]) }}</dd>
        </div>
      </dl>
      <div class="history-events">
        <div class="event-head">
          <h3>路径切换 <span>{{ report.change_count }} 次</span></h3>
          <div v-if="pages > 1" class="trend-nav">
            <button class="icon-button" aria-label="上一页切换记录" :disabled="page === 0" @click="page--"><ChevronLeft/></button>
            {{ page + 1 }} / {{ pages }}
            <button class="icon-button" aria-label="下一页切换记录" :disabled="page + 1 >= pages" @click="page++"><ChevronRight/></button>
          </div>
        </div>
        <p v-if="report.change_count > report.changes.length" class="hint">仅列出最近 {{ report.changes.length }} 次变化。</p>
        <ul v-if="report.change_count">
          <li v-for="e in changes" :key="e.at">
            <div><b>{{ label(e.from) }}</b><ArrowRight/><b>{{ label(e.to) }}</b></div>
            <span>{{ timeText(e.previous, true) }} – {{ eventEnd(e.previous, e.at) }}</span>
            <span v-if="e.return_after_ms !== null" class="return-time">约 {{ duration(e.return_after_ms) }} 后恢复直连</span>
          </li>
        </ul>
        <p v-else class="hint">尚未从连续采样中确认路径切换。</p>
      </div>
      <details class="history-notes">
        <summary><CircleHelp/>统计口径与时间质量</summary>
        <p>按同一方向相邻的有效采样近似累计，每段间隔小于 60 秒。无连续观测的时段保留空缺。横线表示数据不足或未记到该类时长。</p>
        <p>覆盖率按连续观测时长除以 24 小时计算。活跃路径已知比例按路径已知的活跃时长除以全部活跃时长计算。直连与 DERP 占比仅以路径已知的活跃时长为分母。</p>
        <p>轮询仅反映选定路径。切换发生在列出的两次采样之间，恢复时间按首次观察到中继至再次观察到直连估算。无法推断反向路径或实际流量。</p>
        <p v-if="report.clock_lead">{{ report.clock_lead }} 帧的采样时间晚于接收时间。时钟偏差未知，领先超过 30 秒的样本已隔离。</p>
      </details>
      <p v-if="report.limited || report.excluded" class="history-message" role="status">
        {{ report.limited ? '已达查询上限，仅统计最近 4,096 帧。' : '' }}
        {{ report.excluded ? '有 ' + report.excluded + ' 帧因时间异常或数据过大未纳入统计。' : '' }}
      </p>
    </template>
  </section>
</template>
