<script setup lang="ts">
import { ui } from './locale'
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { ArrowDownLeft, ArrowRight, ArrowUpRight, Monitor, Server, X } from '@lucide/vue'
import { activities, modeName, pathTitle } from './model'
import { vertexRole, type Edge, type Vertex } from './network'
import LinkMetrics from './LinkMetrics.vue'

const props = defineProps<{ node: Vertex; edges: Edge[]; keyboard: boolean }>()
const emit = defineEmits<{ close: [restoreFocus: boolean] }>()
const panel = ref<HTMLElement>()
const more = ref<HTMLAnchorElement>()
const related = computed(() => props.edges.filter(e => e.from === props.node || e.to === props.node))
const active = computed(() => related.value.filter(e => e.active).length)
const status = { online: ui('在线'), offline: ui('离线'), expired: ui('密钥已过期'), conflict: ui('状态不一致'), unknown: ui('在线状态未知') }
function away(e: Event) {
  // The map handles a blank click itself, leaving this node selected after dismissal.
  if (e.target instanceof Element && !panel.value?.contains(e.target) && !e.target.closest('.net-stage > svg')) emit('close', false)
}
function escape(e: KeyboardEvent) { if (e.key === 'Escape') emit('close', true) }
onMounted(() => {
  document.addEventListener('pointerdown', away)
  document.addEventListener('keydown', escape)
  if (props.keyboard) more.value?.focus({ preventScroll: true })
})
onUnmounted(() => {
  document.removeEventListener('pointerdown', away)
  document.removeEventListener('keydown', escape)
})
</script>

<template>
  <aside class="node-popover" role="dialog" aria-labelledby="peek-title" ref="panel">
    <header>
      <span class="peek-device"><component :is="node.monitor ? Server : Monitor"/></span>
      <div><h3 id="peek-title" class="truncate" :title="node.name">{{ node.name }}</h3>
        <small><i :class="node.status"/>{{ status[node.status] }} · {{ vertexRole(node) }}</small>
      </div>
      <button class="icon-button" :aria-label="ui('关闭连接概况')" @click="emit('close', true)"><X/></button>
    </header>
    <p v-if="node.duplicate" class="mono hint">{{ node.id }}</p>
    <p class="peek-count">{{ ui('当前筛选下') }} <b>{{ related.length }}</b> {{ ui('个方向 ·') }} <b>{{ active }}</b> {{ ui('个活跃') }}</p>
    <div class="peek-scroll" tabindex="0">
      <div v-if="!related.length" class="hint">{{ ui('暂无可核实的连接记录') }}</div>
      <article v-for="e in related.slice(0, 20)" :key="e.id">
        <div class="peek-pair">
          <ArrowUpRight v-if="e.from === node" :aria-label="ui('本机观测')"/><ArrowDownLeft v-else :aria-label="ui('其他节点观测')"/>
          <b class="truncate">{{ e.from === node ? e.to.name : e.from.name }}</b>
          <span v-if="e.purpose !== 'business'" class="hint">{{ e.purpose === 'mixed' ? ui('宿主机链路') + ' · ' + ui('混合链路') : ui('监控') }}</span>
        </div>
        <div class="peek-reading" v-for="r in e.reports" :key="r.source.agent_id">
          <span>{{ modeName(r.source) }} · {{ r.fresh ? activities[r.activity] : ui('采样已过期') }}</span>
          <strong :class="'net-' + r.path">{{ r.activity === 'active' ? pathTitle(r.path, r.relay_name) : '—' }}</strong>
          <LinkMetrics v-if="r.quality" :data="r.quality" :current-path="r.fresh && r.activity === 'active' ? r.path : 'unknown'" compact/>
        </div>
      </article>
      <div v-if="related.length > 20" class="hint">{{ ui('其余方向可在下方列表查看') }}</div>
    </div>
    <footer>
      <span>{{ ui('按采集端统计 · 最近区间') }}<br>{{ ui('探测丢包统计近一小时') }}</span>
      <a ref="more" class="primary" :href="'#topology/node/' + encodeURIComponent(node.id)" @click="emit('close', false)">{{ ui('查看详情') }}<ArrowRight/></a>
    </footer>
  </aside>
</template>
<style scoped>
.node-popover { position:absolute; z-index:3; top:56px; right:16px; width:min(330px, calc(100% - 24px)); padding:16px; color:var(--ink); background:var(--surface, white); border:1px solid var(--line); box-shadow:0 14px 44px #122e3626,0 3px 7px #122e360c; border-radius:16px; font-size:13px; display:flex; flex-direction:column; max-height:calc(100% - 68px) }
.on-left { left:16px; right:auto; top:16px; max-height:calc(100% - 32px) }
header, .peek-pair, footer, small, .peek-reading, .peek-device { display:flex; align-items:center; gap:8px }
header > div { flex:1; min-width:0 }
h3 { font-size:16px; margin:0 0 2px }
.peek-device { justify-content:center; width:37px; height:37px; color:var(--green); background:var(--faint); border-radius:11px }
small, .peek-count, footer span, .peek-reading { color:var(--muted); font-size:12px }
small { gap:5px }
small i { width:7px; height:7px; border-radius:50%; background:#99a9b0 }
.online { background:#16a674 }
.offline { background:#758791 }
.expired,.conflict { background:#e18e31 }
.peek-count { margin:13px 0 4px }
.peek-count b { color:var(--ink) }
.peek-scroll { overflow:auto; overscroll-behavior:contain; max-height:240px; min-height:0 }
article { border-top:1px solid var(--line); padding:9px 4px 9px 0 }
.peek-pair svg { width:15px; height:15px; color:var(--green) }
.peek-reading { margin:4px 0 0 22px; flex-wrap:wrap; gap:3px 8px; justify-content:space-between }
.peek-reading .link-metrics { flex-basis:100% }
.peek-reading strong { overflow-wrap:anywhere }
footer { padding-top:12px; border-top:1px solid var(--line); justify-content:space-between }
footer span { font-size:11px }
footer .primary { display:inline-flex; gap:6px; align-items:center; font-size:13px; border-radius:9px; white-space:nowrap }
@media(max-width:680px) {
  .node-popover { inset:auto auto 8px 50%; transform:translateX(-50%); max-height:min(365px,70vh); padding:13px; }
}
</style>
