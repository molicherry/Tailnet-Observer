<script setup lang="ts">
import { ui } from './locale'
import { computed, ref, watch } from 'vue'
import { ArrowRight, ChevronLeft, ChevronRight, KeyRound, Laptop, Monitor, Search, Server, SlidersHorizontal, X } from '@lucide/vue'
import { activities, connections, filterNodes, filterStatus, modeName, nodeUrl, statusCounts, timeText, type NodeRow, type View } from './model'
import PathBadge from './PathBadge.vue'
import NodeStatus from './NodeStatus.vue'

const props = defineProps<{ view: View }>()
const hostReceiver = computed(() => props.view.links.some(link => link.host_receiver))
const scope = ref('all')
const query = ref('')
const kind = ref('')
const connection = ref<NodeRow['connection'] | ''>('')
const expiredOnly = ref(false)
const page = ref(1)
const perPage = 10
const scopes = computed(() => [
  { key: 'all', label: ui('全部节点'), count: props.view.nodes.length },
  { key: 'managed', label: ui('已接入'), count: props.view.managed },
  { key: 'peer', label: ui('仅对端'), count: props.view.nodes.length - props.view.managed },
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
      <div class="tabs" role="group" :aria-label="ui('按接入类型筛选')">
        <button v-for="item in scopes" :key="item.key" :aria-pressed="scope === item.key" @click="scope = item.key; kind = ''">
          {{ item.label }}<span>{{ item.count }}</span>
        </button>
      </div>
      <div class="filters">
        <div class="input-shell">
          <Search/><input v-model="query" :aria-label="ui('搜索节点')" :placeholder="ui('名称、ID 或 IP')" maxlength="160">
          <button v-if="query" class="icon-button" :aria-label="ui('清空搜索')" @click="query = ''"><X/></button>
        </div>
        <label class="select"><SlidersHorizontal/>
          <select v-model="kind" :disabled="scope === 'managed'" :aria-label="ui('筛选链路')">
            <option value="">{{ ui('全部链路') }}</option>
            <option value="active">{{ ui('活跃') }}</option><option value="idle">{{ ui('空闲') }}</option>
            <option value="direct_ipv4">{{ ui('直连 IPv4') }}</option><option value="direct_ipv6">{{ ui('直连 IPv6') }}</option>
            <option value="peer_relay">Peer Relay</option><option v-if="view.mode !== 'Lite'" value="derp">DERP</option><option value="unknown">{{ ui('未知路径') }}</option>
            <option value="monitor">{{ hostReceiver ? ui('宿主机链路') : ui('监控链路') }}</option>
          </select>
        </label>
      </div>
    </div>
    <div class="presence-filters" role="group" :aria-label="ui('按节点状态筛选')">
      <button :aria-pressed="connection === '' && !expiredOnly" @click="connection = ''; expiredOnly = false">{{ ui('全部状态') }}</button>
      <button v-for="(label, key) in connections" :key="key" :aria-pressed="connection === key"
        @click="connection = connection === key ? '' : key">
        <span class="connection" :data-state="key"><i aria-hidden="true"></i>{{ label }}</span>{{ counts[key] }}
      </button>
      <span class="divider"></span>
      <button class="expiry-filter" :aria-pressed="expiredOnly" :disabled="!counts.expiryKnown && !expiredOnly"
        @click="expiredOnly = !expiredOnly" :title="ui('可与在线或离线同时筛选')">
        <KeyRound aria-hidden="true"/>{{ ui('密钥已过期') }} {{ counts.expiryKnown ? counts.expired : '—' }}
      </button>
    </div>
    <div class="list-meta">
      <span>{{ ui('采集端') }} <b>{{ view.collectorName }}</b> <ArrowRight/> {{ ui('可见对端') }}</span>
      <span class="divider"></span><span>{{ ui('最近采样') }} {{ timeText(view.c?.sampled_at, true) }}</span>
    </div>
    <div v-if="rows.length" class="table-wrap">
      <table :aria-label="ui('节点清单')">
        <thead><tr><th>{{ ui('节点') }}</th><th>Tailnet IP</th><th>{{ ui('节点状态') }}</th><th>{{ ui('接入类型') }}</th><th>{{ ui('链路活动') }}</th><th>{{ ui('选定路径') }}</th><th></th></tr></thead>
        <tbody>
          <tr v-for="node in rows" :key="node.id">
            <td><a class="row-link node-name" :href="nodeUrl(node.id)">
              <span class="icon-tile"><Laptop v-if="!node.link"/><Server v-else-if="node.link.observer_server"/><Monitor v-else/></span>
              <div><b class="truncate" :title="node.name">{{ node.name }}</b><small class="truncate">{{ node.name !== node.id ? node.id : ui('节点 ID') }}</small></div>
            </a></td>
            <td class="mono"><span class="truncate">{{ node.ips[0] || ui('未观测') }}</span><small v-if="node.ips.length > 1">{{ ui('共') }} {{ node.ips.length }} {{ ui('个地址') }}</small></td>
            <td><NodeStatus :node="node"/></td>
            <td><span v-if="node.managed" :class="['badge', node.sourceFresh ? 'green' : 'gray']">{{ node.link ? modeName(node.source) + ui(' 已接入') : view.mode + ui(' 采集端') }}</span>
              <span v-else-if="node.link?.host_receiver">{{ ui('宿主机兼接收端') }}</span>
              <span v-else>{{ node.link?.observer_server ? ui('监控对端') : node.source ? ui('已批准 · 待注册') : ui('仅对端') }}</span></td>
            <td><span v-if="node.link" class="state"><i :class="node.link.activity"></i>{{ activities[node.link.activity] }}</span><span v-else class="subtle">{{ ui('本机采集') }}</span></td>
            <td><PathBadge v-if="node.link" :link="node.link" :fresh="view.fresh"/><span v-else class="subtle">{{ ui('观测源') }}</span></td>
            <td><ChevronRight/></td>
          </tr>
        </tbody>
      </table>
    </div>
    <div v-else class="empty"><Search/>{{ view.nodes.length ? ui('没有匹配的节点') : ui('还没有注册节点') }}
      <button v-if="view.nodes.length" class="text-link" @click="reset">{{ ui('清除筛选') }}</button>
    </div>
    <div class="pager">
      <span aria-live="polite">{{ ui('共') }} {{ filtered.length }} {{ ui('个节点') }}</span>
      <button class="outline" :aria-label="ui('上一页')" :disabled="page <= 1" @click="page--"><ChevronLeft/></button>
      <span>{{ page }} / {{ pages }}</span>
      <button class="outline" :aria-label="ui('下一页')" :disabled="page >= pages" @click="page++"><ChevronRight/></button>
    </div>
  </section>
  <p class="hint">{{ ui('仅对端表示当前服务未收到该设备的有效注册，无法据此判断是否安装软件。在线表示采样时连接到 Tailscale 控制平面。链路空闲时节点也可以在线。密钥过期单独标记，可与在线或离线一起筛选。') }}</p>
</template>
