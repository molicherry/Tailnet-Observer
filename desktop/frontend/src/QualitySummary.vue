<script setup lang="ts">
import { computed } from 'vue'
import { Activity, ChevronRight, Radio } from '@lucide/vue'
import type { monitorView } from './model'
import { measurementHint, readingText, type Preview } from './quality'
import type { Connections } from './links'
import RouteBadge from './RouteBadge.vue'
import PassiveQuality from '../../../ui/PassiveQuality.vue'

const props = defineProps<{
  previews: Preview[]
  monitor: ReturnType<typeof monitorView>
  busy: boolean
  inline?: boolean
  links?: Connections
}>()
defineEmits<{ select: []; details: []; connections: [] }>()
const passive = computed(() => props.links?.rows.flatMap(row => row.passive
  ? [{ name: row.name || '未命名设备', slot: row.slot, data: row.passive, row }] : []) ?? [])
// On the connections page, show matched results beside the actual traffic.
// An inactive target outside the recent rows still needs a visible reading.
const shown = computed(() => props.inline ? props.previews.filter(p => !p.row) : props.previews)
</script>

<template>
  <div class="quality" :class="{ inline }">
    <div class="card-head">
      <h3><Activity/>连接质量<span v-if="previews.length" class="tag">ICMP · 近 1 小时</span></h3>
      <slot/>
      <button v-if="monitor?.canProbe" class="select" :disabled="busy" @click="$emit('select')">
        <Radio/>选择测量对端
      </button>
      <button v-else class="page-link" @click="$emit('details')">
        {{ previews.length ? '查看测量趋势' : '查看采集状态' }}<ChevronRight/>
      </button>
    </div>
    <template v-if="links && !inline">
      <div v-if="passive.length" class="passive-list">
        <div class="passive-title">
          <span>当前路径 · 近 {{ Number(links.seconds?.toFixed(1)) }} 秒内 {{ passive.length }} 台设备有被动样本</span>
          <button class="page-link" @click="$emit('connections')">全部连接<ChevronRight/></button>
        </div>
        <div v-for="peer in passive.slice(0, 4)" :key="peer.slot" class="passive-peer">
          <div class="peer-identity">
            <strong :title="peer.name">{{ peer.name }}</strong>
            <RouteBadge current :path="peer.row.path" :relay="peer.row.relayName"
              :inactive="peer.row.active ? undefined : peer.row.online ? '当前未活跃' : '离线'"/>
          </div>
          <PassiveQuality :data="peer.data" :current-path="peer.row.active ? peer.row.path : 'unknown'"/>
        </div>
      </div>
      <p v-else-if="links.measured" class="footnote">{{ links.seconds ? '本区间暂无可用的被动样本。' : '等待下一次采样。' }} 支持被动统计的 Full 会自动显示入站估算丢包和心跳质量。</p>
    </template>
    <p v-if="!previews.length" class="footnote">{{ measurementHint(monitor) }}</p>
    <div v-for="{ name, row, data } in shown" :key="name" class="quality-reading">
      <div class="target">
        <strong :title="name">{{ name }}</strong>
        <small>{{ row ? readingText(row) : '未匹配近期连接' }}</small>
      </div>
      <template v-if="data">
        <div>
          <small>最近探测 · {{ data.last.at }}</small>
          <strong :class="{ warn: data.trailingTimeouts }">{{ data.trailingTimeouts > 1 ? '连续 ' + data.trailingTimeouts + ' 次超时' : data.last.value }}</strong>
        </div>
        <div>
          <small>RTT 中位数</small>
          <strong>{{ data.median }}</strong>
        </div>
        <div>
          <small>抖动</small>
          <strong :title="data.received < 2 ? '至少需要两次有效回包' : undefined">{{ data.jitter }}</strong>
        </div>
        <div>
          <small>探测丢包率</small>
          <strong :class="{ warn: data.timeouts }">{{ data.valid ? data.loss : '—' }}
            <span v-if="data.valid">{{ data.timeouts }}/{{ data.valid }} 超时</span>
            <span v-else>无有效样本</span>
          </strong>
        </div>
      </template>
      <p v-else>等待本轮 ICMP 样本，仅在对端在线、授权及频率条件满足时测量。</p>
    </div>
    <p v-if="previews.length && !inline" class="footnote">路径显示当前状态。探测丢包率只统计本机发出的有效 ICMP 请求，无法据此判断业务丢包率。</p>
  </div>
</template>

<style scoped>
.quality { container-type: inline-size; }
.card-head { gap: 4px 10px; }
.card-head button { min-height: 30px; font-size: 12px; color: var(--teal); }
.select { padding: 5px 10px; background: #f3fbf8; border-color: #c2e1d8; }
.card-head button svg { width: 15px; height: 15px; }
.inline { margin-top: 13px; }
.passive-list { margin: 8px 0; }
.passive-title, .passive-peer { display: flex; align-items: center; justify-content: space-between; gap: 6px 14px; flex-wrap: wrap; }
.passive-title { font-size: 12px; color: var(--muted); }
.passive-title button { min-height: 26px; font-size: 12px; }
.passive-peer { border-top: 1px solid #e8eff0; padding-block: 9px; }
.passive-peer strong { font-size: 13px; max-width: 100%; overflow-wrap: anywhere; }
.peer-identity { display: flex; flex: 1 1 210px; min-width: 0; flex-wrap: wrap; gap: 5px 12px; align-items: center; }
.peer-identity strong { min-width: min(clamp(86px, 15cqi, 115px), 100%); }
.passive-peer :deep(.latency:has(.sample-path)) {
  display: inline-grid; grid-template-columns: repeat(2, minmax(0, max-content)); row-gap: 1px;
}
.passive-peer :deep(.sample-path) { grid-area: 2 / 1 / 3 / -1; }
.quality-reading .target small { overflow-wrap: anywhere; }
.inline h3 { font-size: 14px; }
.quality p { margin-top: 5px; }
.inline p, .footnote { font-size: 12px; }
.quality-reading {
  display: grid; grid-template-columns: minmax(0,1.4fr) 1.12fr .87fr .75fr 1.12fr; align-items: center;
  gap: 8px; padding: 12px 0 6px; margin-top: 6px; border-top: 1px solid #e8eff0;
}
.quality-reading > div { min-width: 0; }
.quality-reading small { display: block; color: var(--muted); font-size: 12px; }
.quality-reading strong { color: #154451; font-size: 16px; font-weight: 620; overflow-wrap: anywhere; }
.quality-reading .target strong { display: block; color: #173842; font-size: 15px; }
.quality-reading .warn { color: var(--amber); }
.quality-reading strong span { font-size: 11px; font-weight: 500; color: var(--muted); white-space: nowrap; }
.quality-reading p { grid-column: 2 / -1; margin: 0; }
@container (max-width: 660px) {
  .quality-reading { grid-template-columns: 1.35fr 1fr 1fr 1.2fr; }
  .target { grid-column: 1 / -1; display: flex; flex-wrap: wrap; align-items: center; gap: 3px 10px; }
  .quality-reading p { grid-column: 1 / -1; }
}
@container (max-width: 445px) {
  .quality-reading { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .quality-reading strong { font-size: 14px; }
}
</style>
