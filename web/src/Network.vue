<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ArrowRight, ChevronLeft, ChevronRight, CircleHelp, Radio, Search, Waypoints, X } from '@lucide/vue'
import { activities, modeName, sourceState, timeText } from './model'
import { expirations, filterNetwork, networkURL, projectNetwork, type Filter, type NetworkSnapshot } from './network'
import NetworkMap from './NetworkMap.vue'
import PathBadge from './PathBadge.vue'

const props = defineProps<{ data: NetworkSnapshot; now: number }>()
const boundaries = computed(() => expirations(props.data))
const clock = computed(() => boundaries.value.find(t => t <= props.now) ?? props.now)
const network = computed(() => projectNetwork(props.data, clock.value))
const scope = ref<Filter>('all')
const scopes: Record<Filter, string> = { all: '全部方向', active: '活跃', idle: '空闲', unknown: '活动未知' }
const query = ref('')
const monitor = ref(true)
const focus = ref('')
const page = ref(1)
const size = 8
const visible = computed(() => filterNetwork(network.value, query.value, scope.value, monitor.value))
const active = computed(() => network.value.edges.filter(e => e.active && !e.to.monitor).length)
const node = computed(() => visible.value.nodes.find(v => v.id === focus.value))
const edge = computed(() => visible.value.edges.find(e => e.id === focus.value))
const directions = computed(() => new Set(network.value.edges.map(e => e.id)))
const rows = computed(() => visible.value.edges.filter(e =>
  !focus.value || e === edge.value || e.to === node.value || e.from === node.value))
const pages = computed(() => Math.max(1, Math.ceil(rows.value.length / size)))
const shown = computed(() => rows.value.slice((page.value - 1) * size, page.value * size))
const key = computed(() => edge.value ? edge.value.from.name + ' → ' + edge.value.to.name : node.value?.name)
watch([query, scope, monitor], () => { focus.value = ''; page.value = 1 }, { flush: 'sync' })
watch(visible, () => { if (focus.value && !edge.value && !node.value) focus.value = '' })
watch(pages, n => { page.value = Math.min(n, page.value) })
function select(id: string) {
  focus.value = id === focus.value ? '' : id
  page.value = 1
}
function reset() {
  scope.value = 'all'
  monitor.value = true
  query.value = ''
  select('')
}
</script>

<template>
  <section class="panel net" aria-label="全网链路图">
    <div class="net-summary">
      <span><Radio/>新鲜采样 <strong>{{ network.fresh }} / {{ data.sources.length }}</strong> 个采集器</span>
      <span><strong>{{ network.nodes.length }}</strong> 个节点</span>
      <span><strong>{{ active }}</strong> 条活跃业务方向</span>
      <a class="text-link" href="#links">单采集器视图<ChevronRight/></a>
    </div>
    <div class="net-toolbar">
      <div class="link-switch" role="group" aria-label="全网活动筛选">
        <button v-for="(title, value) in scopes" :key="value" :aria-pressed="scope === value" @click="scope = value">{{ title }}</button>
      </div>
      <label class="input-shell"><Search/><input v-model="query" aria-label="查找拓扑节点" placeholder="查找名称或节点 ID">
        <button v-if="query" aria-label="清空查找" class="icon-button" @click="query = ''"><X/></button>
      </label>
      <label class="link-recent"><input type="checkbox" v-model="monitor">监控链路</label>
      <button class="text-link" @click="reset">清除筛选</button>
    </div>
    <NetworkMap v-if="visible.nodes.length" :nodes="visible.nodes" :edges="visible.edges" :focus="focus" @select="select"/>
    <div v-else class="empty"><Waypoints/>没有匹配的节点或方向<button class="text-link" @click="reset">显示全部</button></div>
    <div class="net-legend">
      <span><i class="net-direct_ipv4"/>直连 IPv4</span><span><i class="net-direct_ipv6"/>直连 IPv6</span>
      <span><i class="net-peer_relay"/>Peer Relay</span><span><i class="net-derp"/>DERP</span>
      <span><i class="net-unknown"/>活跃 · 路径未知</span><span><i class="net-quiet"/>空闲或活动未知</span>
      <span v-if="monitor"><i class="net-monitor"/>监控</span>
      <span v-if="visible.edges.some(e => e.different)"><i class="net-different"/>多来源路径不同</span>
    </div>
    <p class="net-help"><CircleHelp/>箭头从采集端指向对端，无法据此判断谁发起了连接。点选节点或连线查看下方记录，放大后可以拖动画面。</p>
  </section>
  <section class="panel net-list" aria-label="按来源查看链路">
    <header class="net-list-head">
      <h2>方向与观测</h2><span class="caption" aria-live="polite">{{ rows.length }} / {{ network.edges.length }} 个方向</span>
      <button v-if="key" class="net-selection" aria-label="取消选中" @click="select('')"><span class="truncate">{{ key }}</span><X/></button>
      <div v-if="pages > 1" class="link-pager">
        <button class="icon-button" aria-label="上一页观测" :disabled="page === 1" @click="page--"><ChevronLeft/></button>
        <span>{{ page }} / {{ pages }}</span>
        <button class="icon-button" aria-label="下一页观测" :disabled="page === pages" @click="page++"><ChevronRight/></button>
      </div>
    </header>
    <p v-for="s in node?.collectors" :key="s.agent_id" class="net-source-info">
      {{ modeName(s) }} · {{ sourceState(s, now) }} · {{ node?.id }} · 最近采样 {{ timeText(s.sampled_at, true) }}</p>
    <div v-if="!rows.length" class="empty">当前没有可列出的观测方向</div>
    <article v-for="e in shown" :key="e.id" class="net-row">
      <div class="net-pair">
        <button @click="select(e.id)" :aria-pressed="focus === e.id" :title="e.from.id + ' → ' + e.to.id">
          <span>{{ e.from.name }}</span><ArrowRight/><span>{{ e.to.name }}</span>
        </button>
        <span v-if="e.from.duplicate || e.to.duplicate" class="hint">{{ e.from.id }} → {{ e.to.id }}</span>
        <span v-if="e.to.monitor" class="hint">监控链路</span>
        <span v-else-if="!directions.has(e.to.id + '/' + e.from.id)" class="hint">反向未观测</span>
        <button v-else class="text-link" @click="reset(); select(e.to.id + '/' + e.from.id)">查看反向</button>
        <span v-if="e.different" class="badge amber">多来源路径不同</span>
      </div>
      <div class="net-readings">
        <a v-for="r in e.reports" :key="r.source.agent_id" :href="networkURL(r.source, e.to.id)" class="net-reading">
          <span>{{ modeName(r.source) }}</span>
          <span class="state"><i :class="r.activity"/>{{ r.fresh ? activities[r.activity] : r.source.sampled_at ? '采样已过期' : '等待采样' }}</span>
          <PathBadge :link="r" :fresh="r.fresh"/>
          <span class="hint" :title="timeText(r.observed_at || r.source.sampled_at, true)">
            {{ r.observed_at ? '路径观测' : '采样' }} {{ timeText(r.observed_at || r.source.sampled_at) }}
          </span>
          <span class="text-link">详情<ChevronRight/></span>
        </a>
      </div>
    </article>
  </section>
</template>
