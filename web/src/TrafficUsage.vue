<script setup lang="ts">
import { computed, ref } from 'vue'
import { ArrowRight, ChartNoAxesColumn, CloudUpload } from '@lucide/vue'
import { ui } from './locale'
import { modeName, timeText } from './model'
import type { NetworkSnapshot, Purpose } from './network'
import { byteText } from './quality'
import { usageRows, uploadRows } from './usage'
import LinkMetrics from './LinkMetrics.vue'

const props = defineProps<{ snapshot: NetworkSnapshot; now: number }>()
const filter = ref<Purpose | 'all'>('all')
const kinds = ['all', 'business', 'monitoring', 'mixed'] as const
const titles = computed(() => ({ all: ui('全部'), business: ui('业务链路'), monitoring: ui('监控专用'), mixed: ui('混合链路') }))
const rows = computed(() => usageRows(props.snapshot, props.now))
// Keep capable writers above Lite without reordering on every sample.
const visible = computed(() => rows.value.filter(r => filter.value === 'all' || r.purpose === filter.value)
  .sort((a, b) => Number(modeName(a.source) === 'Lite') - Number(modeName(b.source) === 'Lite')))
const uploads = computed(() => uploadRows(props.snapshot, props.now))
</script>

<template>
  <section class="panel traffic-usage" aria-labelledby="usage-title">
    <header class="panel-head">
      <h2 id="usage-title"><ChartNoAxesColumn/>{{ ui('按用途查看流量') }}</h2>
      <div class="usage-tabs" role="group" :aria-label="ui('流量用途')">
        <button v-for="k in kinds" :key="k" :aria-pressed="filter === k" @click="filter = k">{{ titles[k] }}</button>
      </div>
    </header>
    <p class="hint">{{ ui('每行取一个采集器最近的连续区间。覆盖数为具有计数的方向数，双端观测不相加。') }}</p>
    <div class="usage-list">
      <a v-for="r in visible" :key="r.source.agent_id + r.purpose" class="usage-line"
        :href="'#topology/node/' + encodeURIComponent(r.source.node_id)">
        <span class="usage-source"><b class="truncate">{{ r.source.machine_name || r.source.node_id }}</b><small>{{ modeName(r.source) }}</small></span>
        <span class="label" :class="r.purpose">{{ titles[r.purpose] }}</span>
        <span class="hint">{{ ui('覆盖') }} {{ r.measured ?? '—' }} / {{ r.directions }}</span>
        <span v-if="r.traffic" class="usage-metrics">
          <LinkMetrics :data="{ traffic: r.traffic }" :group-activity="r.interval"/>
        </span>
        <span v-else class="hint">{{ modeName(r.source) === 'Lite' ? ui('Lite 无流量计数') : ui('暂无连续区间') }}</span>
        <ArrowRight class="arrow"/>
      </a>
      <p v-if="!visible.length" class="hint no-data">{{ ui('尚无这类链路的观测。') }}</p>
    </div>
    <div class="usage-note">
      <span>{{ ui('混合链路同时涉及宿主机和接收端，无法拆分的字节单列。业务链路可能包含主动测量。') }}</span>
      <p v-if="visible.some(r => r.interval)">{{ ui('同一时段仅统计完成并上报的探测。未标记不代表没有探测，探测次数不折算成字节。') }}</p>
      <details>
        <summary><CloudUpload/>{{ ui('私网上报量') }} · {{ ui('最近 5 分钟内') }}</summary>
        <p>{{ ui('仅统计本次启动后成功接收的请求体，按接收时大小计，含成功重传。无网络传输的本机采集不计入，不从链路流量扣减。') }}</p>
        <div v-for="u in uploads" :key="u.source.agent_id" class="usage-upload">
          <span class="truncate">{{ u.source.machine_name || u.source.node_id }} · {{ modeName(u.source) }}</span>
          <span>{{ timeText(u.start) }} – {{ timeText(u.end) }}</span>
          <span>{{ u.requests }} {{ ui('次上报') }}</span><b>{{ byteText(u.bytes) }}</b>
        </div>
        <p v-if="!uploads.length">{{ ui('暂无已确认的私网上报。') }}</p>
      </details>
    </div>
  </section>
</template>

<style scoped>
.traffic-usage { padding:0 var(--pad); overflow:hidden }
.traffic-usage h2 { display:flex; align-items:center; gap:8px }
.traffic-usage h2 svg { color:var(--green); width:18px; height:18px }
.traffic-usage .panel-head { padding:18px 0 8px; flex-wrap:wrap; gap:12px }
.usage-tabs, .usage-source, summary { display:flex; align-items:center; gap:6px; min-width:0 }
.usage-tabs { flex-wrap:wrap; gap:4px }
.usage-tabs button { color:var(--muted); padding:6px 10px; border:1px solid transparent; border-radius:8px; font-size:13px }
.usage-tabs button[aria-pressed=true] { color:var(--green); border-color:var(--green); font-weight:600 }
.usage-list { margin-top:12px; max-height:310px; overflow:auto }
.usage-line, .usage-upload { display:grid; grid-template-columns:minmax(100px,1fr) minmax(88px,.54fr) minmax(92px,.6fr) minmax(0,2fr) 18px; align-items:center; gap:12px; padding:14px 0; border-top:1px solid var(--line); color:var(--ink); font-size:13px }
.usage-metrics { min-width:0 }
.usage-line:hover .usage-source, .arrow, summary { color:var(--green) }
.usage-source small, .usage-note, .usage-upload { color:var(--muted); font-size:12px }
.usage-source small { background:var(--surface-alt, transparent); border:1px solid var(--line); font-size:11px; border-radius:5px; padding:1px 5px; flex-shrink:0 }
.label { border-left:3px solid var(--green); padding-left:9px; font-weight:600 }
.label.mixed { border-color:#d6972d }
.label.monitoring { border-color:#6695d0 }
.no-data { padding:12px 0 }
.usage-note { line-height:1.7; padding:12px 0 16px; border-top:1px solid var(--line) }
summary { cursor:pointer; font-size:13px; font-weight:600; margin:6px 0 }
summary svg,.arrow { width:16px; height:16px }
.usage-upload { grid-template-columns:minmax(0,1fr) auto auto auto; padding:8px 0; margin-top:8px }
@media (max-width:1000px) {
  .usage-line, .usage-upload { grid-template-columns:minmax(0,1fr) auto; gap:9px }
  .usage-line > :nth-child(3) { grid-column:2; grid-row:2; font-size:12px }
  .usage-line > :nth-child(4) { grid-column:1; grid-row:2 }
  .usage-line > :nth-child(2), .usage-line > :nth-child(3) { justify-self:end }
  .usage-upload > :nth-child(2) { grid-column:1 / -1; grid-row:2 }
  .arrow {display:none}
  .usage-tabs button {padding:5px 6px}
}
@media (max-width:480px) {
  .usage-line > :nth-child(3) { grid-column:1; justify-self:start }
  .usage-line > :nth-child(4) { grid-column:1 / -1; grid-row:3 }
}
</style>
