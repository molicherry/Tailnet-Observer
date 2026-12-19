<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { ArrowRight, ChevronLeft, ChevronRight, Clock3, Laptop, Monitor, Network, Search, Server, Table2, Waypoints, X } from '@lucide/vue'
import { activities, nodeUrl, timeText, type View } from './model'
import { initialFilters, linkPage, type Peer, type Scope } from './links'
import NodeStatus from './NodeStatus.vue'
import PathBadge from './PathBadge.vue'

const props = defineProps<{ view: View; matrix: boolean }>()
const filters = reactive(initialFilters())
const page = ref(1)
const highlight = ref('')
const scopes: Record<Scope, string> = { all: '全部业务', active: '活跃', idle: '空闲', unknown: '活动未知' }
const result = computed(() => linkPage(props.view, filters, page.value))
const rows = computed(() => result.value.rows)
const monitor = computed(() => result.value.monitor)
const source = computed(() => props.view.nodes[0])
const hasActivity = computed(() => result.value.counts.active + result.value.counts.idle > 0)
watch(filters, () => { page.value = 1 })
watch(() => result.value.index, index => { page.value = index })

function reset() {
  Object.assign(filters, initialFilters(), { scope: 'all' })
  page.value = 1
}

function detail(row: Peer) {
  return (props.matrix ? '#matrix/' : '#links/') + encodeURIComponent(row.id)
}

function curve(index: number) {
  const from = rows.value.length * 50
  const to = index * 100 + 50
  return 'M 0 ' + from + ' C 75 ' + from + ' 75 ' + to + ' 150 ' + to
}
</script>

<template>
  <section class="panel link-view" aria-label="有向链路">
    <header class="link-heading">
      <div class="link-switch" role="group" aria-label="显示方式">
        <a href="#links" :aria-current="!matrix ? 'page' : undefined"><Network/>链路拓扑</a>
        <a href="#matrix" :aria-current="matrix ? 'page' : undefined"><Table2/>方向矩阵</a>
      </div>
      <span class="caption"><Clock3/>最近采样 {{ timeText(view.c?.sampled_at) }}</span>
    </header>
    <template v-if="source && view.c?.sampled_at">
      <div class="link-scopes" role="group" aria-label="业务链路活动">
        <button v-for="(label, key) in scopes" :key="key" :aria-pressed="result.scope === key"
          @click="filters.scope = key">{{ label }}<span>{{ !hasActivity && (key === 'active' || key === 'idle') ? '—' : result.counts[key] }}</span></button>
      </div>
      <div class="link-search">
        <label class="input-shell">
          <Search/><input v-model="filters.query" aria-label="搜索业务对端" placeholder="搜索对端名称、ID 或 IP">
          <button v-if="filters.query" class="icon-button" aria-label="清空搜索" @click="filters.query = ''"><X/></button>
        </label>
        <label class="select"><select v-model="filters.status" aria-label="对端状态">
          <option value="">全部状态</option><option value="online">在线</option><option value="offline">离线</option>
          <option value="unknown">状态未知</option><option value="expired">密钥已过期</option>
        </select></label>
        <label class="select"><select v-model="filters.path" aria-label="选定路径">
          <option value="">全部路径</option><option value="known">活跃 · 路径已知</option>
          <option value="direct_ipv4">直连 IPv4</option><option value="direct_ipv6">直连 IPv6</option>
          <option value="peer_relay">Peer Relay</option><option v-if="view.mode === 'Full'" value="derp">DERP</option><option value="unknown">活跃 · 路径未知</option>
        </select></label>
        <label class="link-recent"><input type="checkbox" v-model="filters.recent">近 30 秒有路径观测</label>
        <button class="text-link" @click="reset">清除筛选</button>
      </div>
      <div class="link-results">
        <span aria-live="polite">业务方向 <strong>{{ result.total ? (result.offset + 1) + '–' + (result.offset + rows.length) : 0 }}</strong> / {{ result.total }}</span>
        <div class="link-pager" v-if="result.pages > 1">
          <button class="icon-button" :disabled="result.index === 1" aria-label="上一页" @click="page = result.index - 1"><ChevronLeft/></button>
          <span>{{ result.index }} / {{ result.pages }}</span>
          <button class="icon-button" :disabled="result.index === result.pages" aria-label="下一页" @click="page = result.index + 1"><ChevronRight/></button>
        </div>
      </div>
      <div v-if="!rows.length" class="empty link-empty">
        <Waypoints/>{{ result.counts.all ? '没有符合筛选条件的业务方向' : '当前快照没有可见的业务对端' }}
        <button v-if="result.counts.all" class="text-link" @click="reset">查看全部业务链路<ArrowRight/></button>
      </div>
      <div v-else-if="!matrix" class="link-map" role="group" aria-label="从采集端到业务对端">
        <a class="link-source" :href="nodeUrl(source.id)">
          <span><Laptop/>{{ view.mode }} 采集端</span>
          <strong class="truncate" :title="source.name">{{ source.name }}</strong>
          <span class="truncate mono">{{ source.ips[0] || source.id }}</span>
          <NodeStatus :node="source"/>
        </a>
        <div class="link-wires" aria-hidden="true">
          <svg :viewBox="'0 0 150 ' + 100 * rows.length" preserveAspectRatio="none" fill="none">
            <path v-for="(peer, i) in rows" :key="peer.id" :d="curve(i)" vector-effect="non-scaling-stroke"
              :class="[peer.link.path, { emphasized: highlight === peer.id }]"/>
          </svg>
        </div>
        <div class="link-targets">
          <a v-for="peer in rows" :key="peer.id" :href="detail(peer)" class="link-target" :data-path="peer.link.path"
            @mouseenter="highlight = peer.id" @mouseleave="highlight = ''" @focus="highlight = peer.id" @blur="highlight = ''">
            <span class="icon-tile"><Monitor/></span>
            <span class="link-peer">
              <strong class="truncate" :title="peer.name">{{ peer.name }}</strong>
              <span class="truncate mono">{{ peer.ips[0] || peer.id }}</span>
            </span>
            <NodeStatus :node="peer"/>
            <span class="link-choice">
              <PathBadge :link="peer.link" :fresh="view.fresh"/>
              <span v-if="peer.link.activity !== 'idle'">{{ scopes[peer.link.activity] }}</span>
            </span>
            <ChevronRight/>
          </a>
        </div>
      </div>
      <div v-else class="link-matrix">
        <a class="matrix-source" :href="nodeUrl(source.id)"><Laptop/>采集端 <strong class="truncate" :title="source.name">{{ source.name }}</strong></a>
        <div class="matrix-grid matrix-head" aria-hidden="true">
          <span>业务对端</span><span>链路活动</span><span>采集端 → 对端</span><span>对端 → 采集端</span>
        </div>
        <a class="matrix-grid matrix-row" v-for="peer in rows" :key="peer.id" :href="detail(peer)">
          <span class="link-peer">
            <strong class="truncate" :title="peer.name">{{ peer.name }}</strong>
            <span class="truncate mono">{{ peer.ips[0] || peer.id }}</span>
            <NodeStatus :node="peer"/>
          </span>
          <span class="state"><i :class="peer.link.activity"></i>{{ activities[peer.link.activity] }}</span>
          <span class="matrix-forward">
            <span class="matrix-label">采集端 → 对端</span>
            <PathBadge :link="peer.link" :fresh="view.fresh"/>
            <span v-if="peer.link.observed_at" class="hint">观测于 {{ timeText(peer.link.observed_at) }}</span>
          </span>
          <span class="matrix-reverse">
            <span class="matrix-label">对端 → 采集端</span>
            <template v-if="peer.link.reverse">
              <PathBadge :link="peer.link.reverse" :fresh="peer.sourceFresh"/>
              <span v-if="peer.link.reverse.observed_at" class="hint">观测于 {{ timeText(peer.link.reverse.observed_at) }}</span>
              <span v-else-if="!peer.sourceFresh" class="hint">反向快照已过期</span>
            </template>
            <template v-else>未观测</template>
          </span>
          <ChevronRight/>
        </a>
      </div>
      <div class="link-note">
        <p v-if="!matrix"><span class="line-key"></span>已观测路径<span class="line-key dashed"></span>暂无路径证据</p>
        <p>{{ matrix ? '反向仅采用对端自己的采样，两个方向分别过期。' : '拓扑按当前采集端展示，方向矩阵可对照反向。' }}选定路径不能证明实际流量。点击对端查看详情和历史。</p>
      </div>
    </template>
    <div v-else class="empty"><Network/>等待首份链路快照</div>
  </section>
  <section v-if="monitor" class="panel link-monitor">
    <div><h2>监控链路</h2><span class="caption">不计入业务统计</span></div>
    <a :href="detail(monitor)">
      <Server/><span class="truncate" :title="monitor.name">{{ monitor.name }}</span>
      <PathBadge :link="monitor.link" :fresh="view.fresh"/><ChevronRight/>
    </a>
  </section>
</template>
