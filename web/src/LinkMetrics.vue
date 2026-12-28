<script setup lang="ts">
import { computed } from 'vue'
import { ui } from './locale'
import { ArrowUp, ArrowDown, Activity } from '@lucide/vue'
import { byteText, lossText, type Quality, type ProbeCount } from './quality'
import { jitterText, rttText } from './history'
import { timeText } from './model'
import { display } from './preferences'
import PassiveQuality from '../../ui/PassiveQuality.vue'
const props = defineProps<{ data: Quality; compact?: boolean; currentPath?: string; groupActivity?: ProbeCount }>()
const interval = computed(() => props.data.interval_probes ?? props.groupActivity)
</script>

<template>
  <span class="link-metrics" :class="{ compact }">
    <template v-if="data.traffic">
      <span class="metric-window" :title="timeText(data.traffic.start) + ' — ' + timeText(data.traffic.end)">
        {{ Number((data.traffic.covered_ms / 1000).toFixed(1)) }} s
      </span>
      <span :title="ui('发送 ') + data.traffic.tx_bytes + ' B · ' + data.traffic.tx_packets + ui(' 个包')"><ArrowUp/>{{ byteText(data.traffic.tx_bytes) }}</span>
      <span :title="ui('接收 ') + data.traffic.rx_bytes + ' B · ' + data.traffic.rx_packets + ui(' 个包')"><ArrowDown/>{{ byteText(data.traffic.rx_bytes) }}</span>
      <span v-if="!compact">{{ data.traffic.tx_packets }} / {{ data.traffic.rx_packets }} {{ ui('包') }}</span>
      <span v-if="interval" class="interval-activity"
        :title="ui('仅列出此区间内完成并上报的探测。探测超时不代表业务丢包。')">
        {{ ui('同一时段') }} {{ interval.method === 'icmp' ? 'ICMP' : 'Disco' }}
        · {{ interval.received }} {{ ui('次回应') }}
        · {{ interval.timed_out }} {{ ui('次超时') }}
      </span>
    </template>
    <PassiveQuality v-if="data.passive" :data="data.passive" :current-path="currentPath" :english="display.locale === 'en'"/>
    <span v-if="data.probes" :class="{ 'has-loss': data.probes.timed_out > 0 }"
      :title="ui('最近一小时 · ') + data.probes.method.toUpperCase() + ui(' · 排除 ') + data.probes.excluded + ui(' 次')">
      <Activity/>{{ ui('近 1 小时') }} · {{ ui('探测丢包') }} {{ lossText(data.probes) }} ({{ data.probes.timed_out }}/{{ data.probes.sent }}){{ data.probes.limited ? ui(' · 截断') : '' }}
    </span>
    <span v-if="data.probes?.paths.length === 1">{{ data.probes.method.toUpperCase() }} P50 {{ rttText(data.probes.paths[0].p50_ms) }}</span>
    <span v-if="!compact && data.probes?.paths.length === 1 && data.probes.paths[0].jitter_ms != null">{{ ui('RTT 抖动') }} {{ jitterText(data.probes.paths[0].jitter_ms) }}</span>
  </span>
</template>
<style scoped>
.link-metrics, .link-metrics > span:not(.passive-metrics, .interval-activity) { display: inline-flex; align-items: center; gap: 3px }
.link-metrics .passive-metrics { flex-basis: 100%; }
.link-metrics { grid-column: 1/-1; max-width:100%; flex-wrap:wrap; gap: 4px 12px; font-size:12px; color:var(--muted); line-height:1.55 }
.link-metrics span { overflow-wrap:anywhere; min-width:0 }
.link-metrics .interval-activity { color:var(--green); white-space:normal; max-width:100% }
.link-metrics .has-loss { color:var(--warn, #a45614); font-weight:600 }
.link-metrics svg { width:13px; height:13px; color:var(--green) }
.link-metrics.compact { gap: 3px 8px }
</style>
