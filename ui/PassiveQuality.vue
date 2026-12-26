<script setup lang="ts">
import { passiveLoss, passiveTime, type PassiveQuality, type HeartbeatPath } from './passive'

const props = defineProps<{ data: PassiveQuality; english?: boolean; detail?: boolean; currentPath?: string }>()
const t = (zh: string, en: string) => props.english ? en : zh
function pathName(p: HeartbeatPath) {
  return { direct_ipv4: t('直连 IPv4', 'Direct IPv4'), direct_ipv6: t('直连 IPv6', 'Direct IPv6'), peer_relay: t('设备中继', 'Peer Relay') }[p]
}
function number(n: number) { return n.toLocaleString(props.english ? 'en-US' : 'zh-CN') }
</script>

<template>
  <span class="passive-metrics" :class="{ detailed: detail }">
    <span class="origin">{{ t('被动', 'Passive') }}</span>
    <span class="measure" :class="{ loss: data.missing }"
      :title="t('对端到采集端的隧道序号缺口，非业务丢包率', 'Inbound tunnel gaps at the collector, not application loss')">
      {{ t('入站估算丢包', 'Est. inbound loss') }} <b>{{ passiveLoss(data.loss_percent) }}</b>
    </span>
    <span v-if="detail && data.positions" class="measure">
      {{ t('缺口', 'Gaps') }} {{ number(data.missing) }} / {{ number(data.positions) }}
    </span>
    <span v-if="!data.paths.length" class="no-rtt">{{ t('心跳 RTT — · 抖动 —', 'Heartbeat RTT — · Jitter —') }}</span>
    <span v-for="p in data.paths" :key="p.path" class="latency"
      :title="pathName(p.path) + ' · ' + p.count + t(' 次心跳回应', ' heartbeat replies')">
      <span v-if="detail" class="path">{{ pathName(p.path) }} · {{ p.count }} {{ t('次心跳回应', 'replies') }}</span>
      <span v-else-if="data.paths.length > 1 || (currentPath && currentPath !== p.path)" class="sample-path"
        :title="t('心跳按采样期间的路径分类，当前路径可能已变化', 'Heartbeats are grouped by the path at sampling time. The current path can differ.')">
        {{ t('样本来自 ', 'Samples via ') + pathName(p.path) }}
      </span>
      <span class="measure">{{ detail ? 'P50' : t('心跳 RTT', 'Heartbeat RTT') }} <b>{{ passiveTime(p.p50_ms) }}</b></span>
      <template v-if="detail">
        <span class="measure">P95 <b>{{ passiveTime(p.p95_ms) }}</b></span>
        <span class="measure">P99 <b>{{ passiveTime(p.p99_ms) }}</b></span>
      </template>
      <span class="measure">{{ t('抖动', 'Jitter') }} <b>{{ passiveTime(p.jitter_ms) }}</b></span>
    </span>
    <span v-if="data.limited" class="limited">{{ t('部分心跳样本', 'Partial RTT samples') }}</span>
  </span>
</template>

<style scoped>
.passive-metrics, .latency {
  display: inline-flex; flex-wrap: wrap; min-width: 0; max-width: 100%; gap: 5px 13px; align-items: center;
  color: var(--muted); font-size: 12px; line-height: 1.55; font-variant-numeric: tabular-nums;
}
.origin { color: var(--green, var(--teal)); background: color-mix(in srgb, currentColor 8%, transparent);
  padding: 1px 6px; border-radius: 5px; font-size: 11px; font-weight: 620; }
.measure { display: inline-flex; gap: 4px; align-items: baseline; flex-wrap: wrap; overflow-wrap: anywhere; }
.measure b { color: var(--ink, inherit); font-weight: 640; white-space: nowrap; }
.loss b, .limited { color: var(--warn, var(--amber)); }
.detailed { display: flex; gap: 9px 14px; }
.detailed .latency { width: 100%; }
.path { font-weight: 560; }
.sample-path { font-size: 11px; font-weight: 550; }
@media (max-width: 540px) { .path { width: 100% } }
</style>
