<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ArrowRight, ChevronLeft, ChevronRight, KeyRound, Laptop, Monitor, Search, Server, SlidersHorizontal, X } from '@lucide/vue'
import { activities, connections, filterNodes, filterStatus, modeName, nodeUrl, statusCounts, timeText, type NodeRow, type View } from './model'
import PathBadge from './PathBadge.vue'
import NodeStatus from './NodeStatus.vue'

const props = defineProps<{ view: View }>()
const scope = ref('all')
const query = ref('')
const kind = ref('')
const connection = ref<NodeRow['connection'] | ''>('')
const expiredOnly = ref(false)
const page = ref(1)
const perPage = 10
const scopes = computed(() => [
  { key: 'all', label: '全部节点', count: props.view.nodes.length },
  { key: 'managed', label: '已接入', count: props.view.managed },
  { key: 'peer', label: '仅对端', count: props.view.nodes.length - props.view.managed },
])
const matching = computed(() => filterNodes(props.view.nodes, query.value, scope.value, kind.value))
const counts = computed(() => statusCounts(matching.value))
const filtered = computed(() => filterStatus(matching.value, connection.value, expiredOnly.value))
const pages = computed(() => Math.max(1, Math.ceil(filtered.value.length / perPage)))
const rows = computed(() => filtered.value.slice((page.value - 1) * perPage, page.value * perPage))
watch([scope, query, kind, connection, expiredOnly], () => { page.value = 1 })
watch(pages, n => { page.value = Math.min(page.value, n) })
function reset() {
  connection.value = ''
  expiredOnly.value = false
  scope.value = 'all'
  query.value = ''
  kind.value = ''
}
</script>
<template>
  <section class="panel nodes">
    <div class="controls">
      <div class="tabs" role="group" aria-label="按接入类型筛选">
        <button v-for="item in scopes" :key="item.key" :aria-pressed="scope === item.key" @click="scope = item.key; kind = ''">
          {{ item.label }}<span>{{ item.count }}</span>
        </button>
      </div>
      <div class="filters">
        <div class="input-shell">
          <Search/><input v-model="query" aria-label="搜索节点" placeholder="名称、ID 或 IP" maxlength="160">
          <button v-if="query" class="icon-button" aria-label="清空搜索" @click="query = ''"><X/></button>
        </div>
        <label class="select"><SlidersHorizontal/>
          <select v-model="kind" :disabled="scope === 'managed'" aria-label="筛选链路">
            <option value="">全部链路</option>
            <option value="active">活跃</option><option value="idle">空闲</option>
            <option value="direct_ipv4">直连 IPv4</option><option value="direct_ipv6">直连 IPv6</option>
            <option value="peer_relay">Peer Relay</option><option v-if="view.mode === 'Full'" value="derp">DERP</option><option value="unknown">未知路径</option>
            <option value="monitor">监控链路</option>
          </select>
        </label>
      </div>
    </div>
    <div class="presence-filters" role="group" aria-label="按节点状态筛选">
      <button :aria-pressed="connection === '' && !expiredOnly" @click="connection = ''; expiredOnly = false">全部状态</button>
      <button v-for="(label, key) in connections" :key="key" :aria-pressed="connection === key"
        @click="connection = connection === key ? '' : key">
        <span class="connection" :data-state="key"><i aria-hidden="true"></i>{{ label }}</span>{{ counts[key] }}
      </button>
      <span class="divider"></span>
      <button class="expiry-filter" :aria-pressed="expiredOnly" :disabled="!counts.expiryKnown && !expiredOnly"
        @click="expiredOnly = !expiredOnly" title="可与在线或离线同时筛选">
        <KeyRound aria-hidden="true"/>密钥已过期 {{ counts.expiryKnown ? counts.expired : '—' }}
      </button>
    </div>
    <div class="list-meta">
      <span>采集端 <b>{{ view.collectorName }}</b> <ArrowRight/> 可见对端</span>
      <span class="divider"></span><span>最近采样 {{ timeText(view.c?.sampled_at, true) }}</span>
    </div>
    <div v-if="rows.length" class="table-wrap">
      <table aria-label="节点清单">
        <thead><tr><th>节点</th><th>Tailnet IP</th><th>节点状态</th><th>接入类型</th><th>链路活动</th><th>选定路径</th><th></th></tr></thead>
        <tbody>
          <tr v-for="node in rows" :key="node.id">
            <td><a class="row-link node-name" :href="nodeUrl(node.id)">
              <span class="icon-tile"><Laptop v-if="!node.link"/><Server v-else-if="node.link.observer_server"/><Monitor v-else/></span>
              <div><b class="truncate" :title="node.name">{{ node.name }}</b><small class="truncate">{{ node.name !== node.id ? node.id : '节点 ID' }}</small></div>
            </a></td>
            <td class="mono"><span class="truncate">{{ node.ips[0] || '未观测' }}</span><small v-if="node.ips.length > 1">共 {{ node.ips.length }} 个地址</small></td>
            <td><NodeStatus :node="node"/></td>
            <td><span v-if="node.managed" :class="['badge', node.sourceFresh ? 'green' : 'gray']">{{ node.link ? modeName(node.source) + ' 已接入' : view.mode + ' 采集端' }}</span>
              <span v-else>{{ node.link?.observer_server ? '监控对端' : node.source ? '已批准 · 待注册' : '仅对端' }}</span></td>
            <td><span v-if="node.link" class="state"><i :class="node.link.activity"></i>{{ activities[node.link.activity] }}</span><span v-else class="subtle">本机采集</span></td>
            <td><PathBadge v-if="node.link" :link="node.link" :fresh="view.fresh"/><span v-else class="subtle">观测源</span></td>
            <td><ChevronRight/></td>
          </tr>
        </tbody>
      </table>
    </div>
    <div v-else class="empty"><Search/>{{ view.nodes.length ? '没有匹配的节点' : '还没有注册节点' }}
      <button v-if="view.nodes.length" class="text-link" @click="reset">清除筛选</button>
    </div>
    <div class="pager">
      <span aria-live="polite">共 {{ filtered.length }} 个节点</span>
      <button class="outline" aria-label="上一页" :disabled="page <= 1" @click="page--"><ChevronLeft/></button>
      <span>{{ page }} / {{ pages }}</span>
      <button class="outline" aria-label="下一页" :disabled="page >= pages" @click="page++"><ChevronRight/></button>
    </div>
  </section>
  <p class="hint">仅对端表示当前服务未收到该设备的有效注册，无法据此判断是否安装软件。在线表示采样时连接到 Tailscale 控制平面。链路空闲时节点也可以在线。密钥过期单独标记，可与在线或离线一起筛选。</p>
</template>
