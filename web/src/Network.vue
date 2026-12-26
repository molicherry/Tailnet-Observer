<script setup lang="ts">
import { ui } from './locale'
import { computed, ref, watch } from 'vue'
import { ArrowRight, ChevronLeft, ChevronRight, CircleHelp, Radio, Search, Waypoints, X } from '@lucide/vue'
import { activities, modeName, sourceState, timeText } from './model'
import { expirations, filterNetwork, networkURL, projectNetwork, type Filter, type NetworkSnapshot } from './network'
import NetworkMap from './NetworkMap.vue'
import PathBadge from './PathBadge.vue'
import LinkMetrics from './LinkMetrics.vue'

const props = defineProps<{ data: NetworkSnapshot; now: number; detail?: string }>()
const boundaries = computed(() => expirations(props.data))
const clock = computed(() => boundaries.value.find(t => t <= props.now) ?? props.now)
const network = computed(() => projectNetwork(props.data, clock.value))
const scope = ref<Filter>('all')
const scopes: Record<Filter, string> = { all: ui('全部方向'), active: ui('活跃'), idle: ui('空闲'), unknown: ui('活动未知') }
const query = ref('')
const monitor = ref(true)
const hosted = computed(() => props.data.receiver_mode === 'host')
const receiverLabel = computed(() => hosted.value ? ui('宿主机链路') : ui('监控链路'))
const focus = ref('')
const page = ref(1)
const size = 8
const visible = computed(() => filterNetwork(network.value, query.value, scope.value, monitor.value))
const active = computed(() => network.value.edges.filter(e => e.active && e.purpose === 'business').length)
const node = computed(() => visible.value.nodes.find(v => v.id === focus.value))
// A deep link is resolved against the entire authorized snapshot, never
// against a previous filter or a name shared by multiple devices.
const device = computed(() => network.value.nodes.find(v => v.id === props.detail))
const incoming = computed(() => network.value.edges.filter(e => e.to === device.value))
const outgoing = computed(() => network.value.edges.filter(e => e.from === device.value))
const edge = computed(() => visible.value.edges.find(e => e.id === focus.value))
const directions = computed(() => new Set(network.value.edges.map(e => e.id)))
const rows = computed(() => props.detail ? [...outgoing.value, ...incoming.value] : visible.value.edges.filter(e =>
  !focus.value || e === edge.value || e.to === node.value || e.from === node.value))
const detailPage = ref(1)
const currentPage = computed({
  get: () => props.detail ? detailPage.value : page.value,
  set: n => { if (props.detail) detailPage.value = n; else page.value = n },
})
const pages = computed(() => Math.max(1, Math.ceil(rows.value.length / size)))
const shown = computed(() => rows.value.slice((currentPage.value - 1) * size, currentPage.value * size))
const key = computed(() => edge.value ? edge.value.from.name + ' → ' + edge.value.to.name : node.value?.name)
watch([query, scope, monitor], () => { focus.value = ''; page.value = 1 }, { flush: 'sync' })
watch(visible, () => { if (focus.value && !edge.value && !node.value) focus.value = '' })
watch(() => props.detail, () => { detailPage.value = 1 })
watch([pages, () => props.detail], ([n]) => { currentPage.value = Math.min(n, currentPage.value) })
function select(id: string, keep = false) {
  focus.value = !keep && id === focus.value ? '' : id
  page.value = 1
}
function reset() {
  scope.value = 'all'
  monitor.value = true
  query.value = ''
  select('')
}
function locate(id: string) {
  reset()
  select(id)
  location.hash = '#topology'
}
</script>

<template>
  <section v-show="!detail" class="panel net" :aria-label="ui('全网链路图')">
    <div class="net-summary">
      <span><Radio/>{{ ui('新鲜采样') }} <strong>{{ network.fresh }} / {{ data.sources.length }}</strong> {{ ui('个采集器') }}</span>
      <span><strong>{{ network.nodes.length }}</strong> {{ ui('个节点') }}</span>
      <span><strong>{{ active }}</strong> {{ ui('条活跃业务方向') }}</span>
      <a class="text-link" href="#links">{{ ui('单采集器视图') }}<ChevronRight/></a>
    </div>
    <div class="net-toolbar">
      <div class="link-switch" role="group" :aria-label="ui('全网活动筛选')">
        <button v-for="(title, value) in scopes" :key="value" :aria-pressed="scope === value" @click="scope = value">{{ title }}</button>
      </div>
      <label class="input-shell"><Search/><input v-model="query" :aria-label="ui('查找拓扑节点')" :placeholder="ui('查找名称或节点 ID')">
        <button v-if="query" :aria-label="ui('清空查找')" class="icon-button" @click="query = ''"><X/></button>
      </label>
      <label class="link-recent"><input type="checkbox" v-model="monitor">{{ receiverLabel }}</label>
      <button class="text-link" @click="reset">{{ ui('清除筛选') }}</button>
    </div>
    <NetworkMap v-if="visible.nodes.length" :nodes="visible.nodes" :edges="visible.edges" :focus="focus" :detail="detail" @select="select"/>
    <div v-else class="empty"><Waypoints/>{{ ui('没有匹配的节点或方向') }}<button class="text-link" @click="reset">{{ ui('显示全部') }}</button></div>
    <div class="net-legend">
      <span><i class="net-direct_ipv4"/>{{ ui('直连 IPv4') }}</span><span><i class="net-direct_ipv6"/>{{ ui('直连 IPv6') }}</span>
      <span><i class="net-peer_relay"/>Peer Relay</span><span><i class="net-derp"/>DERP</span>
      <span><i class="net-unknown"/>{{ ui('活跃 · 路径未知') }}</span><span><i class="net-quiet"/>{{ ui('空闲或活动未知') }}</span>
      <span v-if="monitor"><i class="net-monitor"/>{{ hosted ? ui('宿主机兼接收端') : ui('监控') }}</span>
      <span v-if="visible.edges.some(e => e.different)"><i class="net-different"/>{{ ui('多来源路径不同') }}</span>
    </div>
    <p class="net-help"><CircleHelp/>{{ ui('点击节点预览并筛选连接，点「查看详情」进入节点页。Shift 点击或空格仅筛选。箭头表示观测方向，收发量按该采集器最近连续区间统计，探测丢包按近一小时统计。') }}</p>
  </section>
  <section v-if="detail && device" class="panel net-detail" :aria-label="ui('全网节点信息')">
    <header>
      <div><h2>{{ device.name }}</h2><span class="mono">{{ device.id }}</span></div>
      <button class="text-link" @click="locate(device.id)"><Waypoints/>{{ ui('在图中定位') }}</button>
    </header>
    <div class="net-summary">
      <span><Radio/>{{ ui('本机采集器') }} <strong>{{ device.collectors.length }}</strong></span>
      <span>{{ ui('本机观测') }} <strong>{{ outgoing.length }}</strong> {{ ui('个方向') }}</span>
      <span>{{ ui('其他节点观测') }} <strong>{{ incoming.length }}</strong> {{ ui('个方向') }}</span>
    </div>
    <p v-if="hosted && device.monitor" class="net-peer-note">{{ ui('宿主机兼接收端') }} · {{ ui('上报和业务可能共用此链路，不计入纯业务统计。') }}</p>
    <p v-else-if="!device.collectors.length" class="net-peer-note">{{ device.monitor ? ui('监控服务') : ui('仅对端') }} {{ ui('· 暂无本机采集记录。下方只列出其他采集器观测到的方向。') }}</p>
    <div v-for="s in device.collectors" :key="s.agent_id" class="net-local">
      <div><strong>{{ modeName(s) }}{{ s.primary ? ui(' · 主采集器') : '' }}</strong> · {{ sourceState(s, now) }}
        <div class="hint">{{ s.agent_id }} · {{ s.sampled_at ? ui('采样 ') + timeText(s.sampled_at, true) : ui('等待首次采样') }}</div>
      </div>
      <a v-if="s.registered && s.sampled_at" class="text-link" :href="networkURL(s, device.id)">{{ ui('本机详情') }}<ChevronRight/></a>
    </div>
  </section>
  <section v-else-if="detail" class="panel empty" role="status">
    {{ ui('当前拓扑已没有此节点，或你无法查看它。') }}<a class="text-link" href="#topology">{{ ui('查看现有节点') }}</a>
  </section>
  <section v-if="!detail || device" class="panel net-list" :aria-label="ui('按来源查看链路')">
    <header class="net-list-head">
      <h2>{{ ui('方向与观测') }}</h2><span class="caption" aria-live="polite">{{ rows.length }} / {{ network.edges.length }} {{ ui('个方向') }}</span>
      <button v-if="!detail && key" class="net-selection" :aria-label="ui('取消选中')" @click="select('')"><span class="truncate">{{ key }}</span><X/></button>
      <div v-if="pages > 1" class="link-pager">
        <button class="icon-button" :aria-label="ui('上一页观测')" :disabled="currentPage === 1" @click="currentPage--"><ChevronLeft/></button>
        <span>{{ currentPage }} / {{ pages }}</span>
        <button class="icon-button" :aria-label="ui('下一页观测')" :disabled="currentPage === pages" @click="currentPage++"><ChevronRight/></button>
      </div>
    </header>
    <p v-for="s in detail ? [] : node?.collectors" :key="s.agent_id" class="net-source-info">
      {{ modeName(s) }} · {{ sourceState(s, now) }} · {{ node?.id }} {{ ui('· 最近采样') }} {{ timeText(s.sampled_at, true) }}</p>
    <div v-if="!rows.length" class="empty">{{ ui('当前没有可列出的观测方向') }}</div>
    <article v-for="e in shown" :key="e.id" class="net-row">
      <div class="net-pair">
        <a v-if="detail" class="net-other" :href="'#topology/node/' + encodeURIComponent(e.from.id === detail ? e.to.id : e.from.id)">
          <span>{{ e.from.name }}</span><ArrowRight/><span>{{ e.to.name }}</span>
        </a>
        <button v-else @click="select(e.id)" :aria-pressed="focus === e.id" :title="e.from.id + ' → ' + e.to.id">
          <span>{{ e.from.name }}</span><ArrowRight/><span>{{ e.to.name }}</span>
        </button>
        <span v-if="e.from.duplicate || e.to.duplicate" class="hint">{{ e.from.id }} → {{ e.to.id }}</span>
        <span v-if="e.purpose !== 'business'" class="hint">{{ e.purpose === 'mixed' ? ui('混合链路') : receiverLabel }}</span>
        <span v-else-if="!directions.has(e.to.id + '/' + e.from.id)" class="hint">{{ ui('反向未观测') }}</span>
        <button v-else-if="!detail" class="text-link" @click="reset(); select(e.to.id + '/' + e.from.id)">{{ ui('查看反向') }}</button>
        <span v-if="e.different" class="badge amber">{{ ui('多来源路径不同') }}</span>
      </div>
      <div class="net-readings">
        <a v-for="r in e.reports" :key="r.source.agent_id" :href="networkURL(r.source, e.to.id)" class="net-reading">
          <span>{{ modeName(r.source) }}</span>
          <span class="state"><i :class="r.activity"/>{{ r.fresh ? activities[r.activity] : r.source.sampled_at ? ui('采样已过期') : ui('等待采样') }}</span>
          <PathBadge :link="r" :fresh="r.fresh"/>
          <span class="hint" :title="timeText(r.observed_at || r.source.sampled_at, true)">
            {{ r.observed_at ? ui('路径观测') : ui('采样') }} {{ timeText(r.observed_at || r.source.sampled_at) }}
          </span>
          <span class="text-link">{{ ui('详情') }}<ChevronRight/></span>
          <LinkMetrics v-if="r.quality" :data="r.quality" :current-path="r.fresh && r.activity === 'active' ? r.path : 'unknown'"/>
        </a>
      </div>
    </article>
  </section>
</template>
