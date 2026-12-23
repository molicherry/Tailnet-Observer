<script setup lang="ts">
import { ui } from './locale'
import { display } from './preferences'
import ProbeTrend from '../../ui/ProbeTrend.vue'
import { probeTrend } from '../../ui/measurement'
import { computed } from 'vue'
import { Activity } from '@lucide/vue'
import { outcomes, triggers, rttText, jitterText, type Probe } from './history'
import { paths, timeText } from './model'
import { lossText, type ProbeStats } from './quality'

const props = defineProps<{ samples: Probe[]; limited?: boolean; full: boolean; stats?: ProbeStats; start: string; end: string }>()
const trend = computed(() => probeTrend(props.samples, props.end, props.start))
const recent = computed(() => [...props.samples].reverse())
const measured = computed(() => recent.value.filter(p => p.outcome === 'received'))
const timeouts = computed(() => recent.value.filter(p => p.outcome === 'timeout').length)
</script>

<template>
  <section class="probe-history" :aria-label="ui('主动延迟测量')">
    <header>
      <h3><Activity/>{{ ui('主动延迟测量') }}</h3>
      <span>{{ full ? 'Tailnet ICMP · IPv4' : 'Tailscale Disco Ping' }}</span>
    </header>
    <p v-if="!recent.length" class="hint">{{ ui('此时段没有主动测量记录。无法据此判断对端是否在线。') }}<template v-if="full">{{ ui('可在 Full 客户端选择对端进行低频测量。') }}</template></p>
    <template v-else>
      <div class="summary">
        <div>{{ ui('最近一次有效 RTT') }}<strong>{{ rttText(measured[0]?.rtt_ms ?? null) }}</strong>
          <time v-if="measured.length" :datetime="measured[0].at">{{ timeText(measured[0].at, true) }}</time>
        </div>
        <div>{{ ui('收到回应') }}<strong>{{ measured.length }} {{ ui('次') }}</strong></div>
        <div>{{ ui('超时') }}<strong>{{ timeouts }} {{ ui('次') }}</strong></div>
        <div>{{ ui('探测丢包率') }}<strong>{{ lossText(stats) }}</strong><span v-if="stats">{{ stats.timed_out }} / {{ stats.sent }} {{ ui('次有效请求') }}</span></div>
      </div>
      <template v-if="stats">
        <p class="hint">{{ limited ? ui('仅最近 256 次 · ') : '' }}{{ timeText(stats.first, true) }} – {{ timeText(stats.last, true) }} {{ ui('· 排除') }} {{ stats.excluded }} {{ ui('次未发出、不可用或取消的测量') }}</p>
        <div class="latency" v-for="row in stats.paths" :key="row.path">
          <b>{{ full ? 'ICMP' : paths[row.path].label }} · {{ row.count }} {{ ui('次回应') }}</b>
          <span>P50 {{ rttText(row.p50_ms) }}</span><span>P95 {{ rttText(row.p95_ms) }}</span><span>P99 {{ rttText(row.p99_ms) }}</span>
          <span>{{ ui('RTT 抖动') }} {{ jitterText(row.jitter_ms) }}</span>
        </div>
        <p class="hint" v-if="stats.paths.length">{{ ui('抖动为同类相邻有效 RTT 的平均绝对差，至少需要两次回应。') }}</p>
      </template>
      <ProbeTrend v-if="trend" :key="start" :trend="trend" :english="display.locale === 'en'" :summarized="!!stats"/>
      <p class="hint">{{ ui('探测丢包率仅反映回显请求超时的比例，受防火墙和对端策略影响，不能推算业务丢包。测量可能维持 NAT 映射或改变选路，超时不计入延迟。') }}</p>
      <details>
        <summary>{{ limited ? ui('最近 ') : ui('共 ') }}{{ recent.length }} {{ ui('条尝试记录') }}</summary>
        <ol>
          <li v-for="(p, index) in recent" :key="index">
            <div>
              <time :datetime="p.at">{{ timeText(p.at, true) }}</time>
              <span>{{ triggers[p.trigger] }} {{ ui('· 第') }} {{ p.attempt }} {{ ui('次尝试') }}</span>
            </div>
            <div class="right">
              <b :class="{ muted: p.rtt_ms === null }">{{ p.rtt_ms === null ? outcomes[p.outcome] : rttText(p.rtt_ms) }}</b>
              <span>{{ paths[p.path].label }} {{ ui('· 过去一小时已用') }} {{ p.hourly_session }}{{ ui('/12 次诊断') }}</span>
            </div>
          </li>
        </ol>
      </details>
    </template>
  </section>
</template>

<style scoped>
.probe-history { border-top: 1px solid var(--line); padding-block: 20px 12px; font-size: 13px; font-variant-numeric: tabular-nums }
header, h3, li { display: flex; align-items: center; justify-content: space-between; gap: 8px; flex-wrap: wrap }
h3 { font-size: 15px; margin: 0 }
svg { width: 17px; color: var(--ink) }
.summary { display: grid; grid-template-columns: 2fr 1fr 1fr 1.5fr; gap: 12px; border-radius: 10px; padding: 14px 16px; background: var(--soft); margin-block: 14px 10px }
.latency { display:flex; gap: 6px 20px; align-items:center; flex-wrap:wrap; margin:12px 0 }
strong, b { display: block; color: var(--ink) }
strong { font-size: 19px; margin-block: 5px }
span, time, .summary, .muted { color: var(--muted); font-size: 12px }
time { display: block }
details { margin-top: 14px }
summary { cursor: pointer; font-weight: 600; color: var(--ink) }
ol { padding: 0; max-height: 290px; overflow: auto; margin-top: 12px }
li { padding-block: 10px; border-top: 1px solid var(--line) }
.right { text-align: right }
@media(max-width: 600px) {
  .summary { grid-template-columns: 1fr 1fr }
  li { display: grid }
  .right { text-align: left }
}
</style>
