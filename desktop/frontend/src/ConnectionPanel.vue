<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { ArrowDown, ArrowRight, ArrowUp, ChevronDown, ChevronRight, CircleHelp, Clock3, Laptop, Network, Search, X } from '@lucide/vue'
import { bytes, intervalSummary, moment, moving, rate, recentLinkEvents, routeText, type Connections, type Traffic } from './links'
import RouteBadge from './RouteBadge.vue'
import { stateLabels, type History, type Preview } from './quality'
import PathPanel from './PathPanel.vue'
import { modes, type Panel, type PathAction } from './paths'
import LinkTimeline from './LinkTimeline.vue'
import PassiveQuality from '../../../ui/PassiveQuality.vue'

const props = defineProps<{
  links: Connections
  transport?: Panel
  pathFeedback?: string
  busy?: boolean
  at: string
  history?: History
  previews: Preview[]
  initialChanges?: 'presence' | 'events'
}>()
const emit = defineEmits<{ apply: [action: PathAction] }>()
const pathEditor = ref<InstanceType<typeof PathPanel>>()
const query = ref('')
const which = ref<'recent' | 'active' | 'flow' | 'events' | 'presence'>(props.initialChanges ?? 'recent')
const entries = ref<HTMLElement>()
const expanded = ref('')
const selectedEvent = ref<string>()
const guidance = ref(false)
const pinnedOrder = ref<string[]>([])
const filters = [
  { id: 'recent', label: '全部' }, { id: 'active', label: '活跃' }, { id: 'flow', label: '有收发' },
  { id: 'presence', label: '上下线' }, { id: 'events', label: '路径事件' },
] as const
const rows = computed(() => {
  const ordered = props.links.rows.slice()
  if (expanded.value) {
    const old = new Map(pinnedOrder.value.map((key, i) => [key, i]))
    ordered.sort((a,b) => (old.get(a.slot) ?? 128) - (old.get(b.slot) ?? 128))
  }
  const totals = new Map<string, number>()
  const seen = new Map<string, number>()
  for (const row of ordered) totals.set(row.name, (totals.get(row.name) ?? 0) + 1)
  return ordered.map(row => {
    const n = (seen.get(row.name) ?? 0) + 1
    seen.set(row.name, n)
    const name = row.name || '未命名设备'
    const trace = props.history?.traces.get(row.slot)
    const preview = props.previews.find(p => p.row === row)
    const device = props.transport?.devices.find(d => d.slot === row.slot)
    const policy = props.transport?.paths.find(p => p.peer === device?.key)
    const editable = device && (device.online || policy) && !props.transport?.paths.some(p => p.relays.some(r => r.id === device.key))
    return { row, device, policy, editable, key: row.slot, label: totals.get(row.name)! > 1 ? name + ' · ' + n : name, trace, preview }
  })
})
const searchCurrentPath = computed(() => which.value !== 'events' && which.value !== 'presence')
const visible = computed(() => {
  const term = query.value.trim().toLowerCase()
  return rows.value.filter(({ row, label }) => (which.value === 'active' ? row.active : which.value === 'flow' ? moving(row) : true) &&
    (label.toLowerCase().includes(term) || (searchCurrentPath.value && row.active &&
      routeText(row.path, row.relayName).toLowerCase().includes(term))))
})
const events = computed(() => recentLinkEvents(visible.value, props.at))
const presence = computed(() => visible.value.flatMap(({ key, label, trace }) =>
  trace?.changes.map(change => ({ key, label, ...change })) ?? []
).sort((a, b) => a.stamp === b.stamp ? 0 : a.stamp > b.stamp ? -1 : 1))
const eventTitles = {
  'path.first': '首次建立直连', 'path.direct': '转为直连', 'path.degraded': '转为中继',
  'path.recovered': '恢复直连', 'path.changed': '路径变化', 'path.selected': '路径选择',
}
const details = computed(() => events.value.filter(event => event.slot === expanded.value))
async function showConnection(slot: string, eventAt?: string) {
  if (!visible.value.some(item => item.key === slot)) return
  pinnedOrder.value = rows.value.map(item => item.key)
  selectedEvent.value = eventAt
  expanded.value = slot
  if (which.value === 'events' || which.value === 'presence') which.value = 'recent'
  await nextTick()
  if (expanded.value !== slot) return
  const index = visible.value.findIndex(item => item.key === slot)
  const button = entries.value?.querySelectorAll<HTMLButtonElement>('.link-row')[index]
  button?.focus({ preventScroll: true })
  button?.closest('article')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
}
watch(visible, list => {
  if (expanded.value && !list.some(item => item.key === expanded.value)) {
    expanded.value = ''
    pinnedOrder.value = []
  }
})
async function toggle(key: string, event: MouseEvent) {
  const article = (event.currentTarget as HTMLElement).closest('article')
  selectedEvent.value = undefined
  pinnedOrder.value = rows.value.map(item => item.key)
  expanded.value = expanded.value === key ? '' : key
  if (expanded.value) {
    await nextTick()
    if (expanded.value === key) article?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  }
}
const seconds = computed(() => props.links.seconds ? Math.round(props.links.seconds * 10) / 10 : undefined)
const total = computed(() => intervalSummary(props.links))
const peerCount = computed(() => props.links.rows.length + (props.links.more ?? 0))
const directions = [
  { key: 'sent', icon: ArrowUp, label: '发送', color: 'up' },
  { key: 'received', icon: ArrowDown, label: '接收', color: 'down' },
] as const
const compact = new Intl.NumberFormat('zh-CN', { notation: 'compact', maximumFractionDigits: 1 })
const packetCount = (n: number) => n < 10000 ? String(n) : compact.format(n)
function packetPair(value?: Traffic) {
  return value ? packetCount(value.sent) + ' / ' + packetCount(value.received) + ' 包' : '—'
}
function packetDetail(value?: Traffic) {
  return value ? '发送 ' + value.sent.toLocaleString('zh-CN') + ' 包，接收 ' + value.received.toLocaleString('zh-CN') + ' 包' : '缺少可比的收发包数'
}
function amountDetail(label: string, n?: number) {
  return n === undefined ? label + '量暂无可比数据' : label + ' ' + n.toLocaleString('zh-CN') + ' B'
}
</script>

<template>
  <div class="link-heading">
    <div class="scope">
      <h3><Network/>对端连接 <span class="total">近期 {{ peerCount }}</span></h3>
      <slot/>
    </div>
    <div class="period">
      <Clock3/>{{ seconds ? '收发统计 · 最近 ' + seconds + ' 秒' : links.measured ? '收发统计等待连续采样' : '仅连接状态' }}
      <button class="explain" aria-label="连接数据说明" :aria-expanded="guidance" @click="guidance = !guidance"><CircleHelp/></button>
    </div>
  </div>
  <div class="interval" role="group" aria-label="本机区间收发">
    <div class="coverage">
      <strong>本机收发</strong>
      <span v-if="total">已计入 {{ total.peers }} / {{ peerCount }} 个对端</span>
      <span v-else>{{ !links.measured ? '计数不可用' : !seconds ? '等待连续计数' : '暂无可比数据' }}</span>
    </div>
    <div v-for="dir in directions" :key="dir.key" :class="dir.color" :title="amountDetail(dir.label, total?.bytes?.[dir.key])">
      <span><component :is="dir.icon"/>{{ dir.label }}</span>
      <strong>{{ bytes(total?.bytes?.[dir.key]) }}</strong>
    </div>
    <div class="pair" :title="packetDetail(total?.packets)">
      <span>包数 · 发 / 收</span>
      <strong>{{ packetPair(total?.packets) }}</strong>
    </div>
  </div>
  <p v-if="guidance" class="guide">
    这里只显示本机活跃、最近 15 分钟有握手或发送记录、或本次区间有流量的设备。其他可见设备和地址请看「网络设备」。在线由控制服务报告，活跃由本机核心报告。
    发送和接收以本机为准，均速按实际采样时长计算。合计包含筛选前所有具有连续计数的对端，包括超过列表上限的部分。
    缺少连续计数的不计入，包数不完整时不显示包数合计。横线表示未知。当前路径可能与区间收发路径不同。刷新不会发起探测。
    <span v-if="!transport">「路径选择」需要双方使用支持此功能的 Full 核心。请核对本机控制权限、入站设置和网络状态。</span>
    时间条从左到右，每格一分钟。多色按观察顺序排列，颜色宽度不表示持续时间。展开设备可逐格查看。隐藏到托盘后继续记录，完全退出会释放本机缓存。
  </p>
  <slot name="quality"/>
  <PathPanel v-if="transport" ref="pathEditor" :panel="transport" :feedback="pathFeedback" :busy="!!busy" @apply="emit('apply', $event)"/>
  <div class="link-tools">
    <div class="pills" role="group" aria-label="筛选对端">
      <button v-for="f in filters" :key="f.id" :aria-pressed="which === f.id" @click="which = f.id">{{ f.label }}</button>
    </div>
    <div class="search">
      <Search/><input aria-label="搜索连接设备" v-model="query" maxlength="80" spellcheck="false" autocomplete="off"
        :placeholder="searchCurrentPath ? '搜索设备或当前路径' : '搜索设备'" />
      <button v-if="query" aria-label="清空搜索" @click="query = ''"><X/></button>
    </div>
  </div>
  <template v-if="which === 'presence'">
    <p class="event-scope">近 15 分钟 · 每台最多 12 条。这里记录本机发现状态变化的时间，无法确定中断时长。</p>
    <div v-if="presence.length" class="entries" role="group" aria-label="本机近期上下线记录">
      <button v-for="event in presence" :key="event.key + event.at" class="status-event" @click="showConnection(event.key)">
        <time :datetime="event.at">{{ moment(at, event.at) }}</time>
        <strong :title="event.label">{{ event.label }}</strong>
        <span :class="event.online ? 'back' : 'away'">{{ event.online ? '重新上线' : '转为离线' }}</span>
        <ChevronRight class="expand" aria-hidden="true"/>
      </button>
    </div>
    <p v-else class="empty">{{ query ? '符合搜索条件的设备没有近期上下线记录。' : '近 15 分钟内尚未观察到设备上下线。' }}</p>
  </template>
  <template v-else-if="which === 'events'">
    <p class="event-scope">近 15 分钟 · 每台最近 3 条。箭头从原路径指向当时选中的路径。点击记录查看当前连接。</p>
    <div v-if="events.length" class="entries" role="group" aria-label="本机近期路径事件">
      <button v-for="event in events" :key="[event.slot,event.stamp,event.from,event.to,event.kind,event.fromRelay,event.toRelay].join('|')"
        class="event-row" @click="showConnection(event.slot, event.at)">
        <time :datetime="event.at" :title="event.at">{{ moment(at, event.at) }}</time>
        <strong :title="event.label">{{ event.label }}</strong>
        <span class="event-kind" :class="{ worse: event.kind === 'path.degraded', better: event.kind === 'path.recovered' || event.kind === 'path.first' }">
          {{ eventTitles[event.kind] }}<span v-if="event.repeats > 1"> ×{{ event.repeats }}</span>
        </span>
        <span class="event-route">
          <template v-if="event.from !== 'unknown'">
            <RouteBadge :path="event.from" :relay="event.fromRelay"/>
            <ArrowRight aria-label="切换为"/>
          </template>
          <RouteBadge :path="event.to" :relay="event.toRelay"/>
        </span>
        <ChevronRight class="expand" aria-hidden="true"/>
      </button>
    </div>
    <p v-if="events.length" class="event-scope meaning">曾经直连、经过中继再连回才算恢复。缺少早期记录时只标「转为直连」。</p>
    <p v-else class="empty">{{ query ? '符合搜索条件的设备没有近期路径记录。' : '本机近期没有可核实的路径切换记录。' }}</p>
  </template>
  <template v-else>
  <div v-if="visible.length && history" class="state-key">
    <span title="左侧较早，每格一分钟，右侧最近。展开设备查看每格详情。">近 15 分钟</span>
    <span v-for="(text, state) in stateLabels" :key="state"><i :class="state"/>{{ text }}</span>
  </div>
  <div class="columns caption" aria-hidden="true">
    <span>设备 / 状态</span><span>当前路径</span><span class="speed up"><ArrowUp/>发送</span><span class="speed down"><ArrowDown/>接收</span>
    <span>包数 · 发 / 收</span><span class="last">最近握手</span>
  </div>
  <div v-if="visible.length" ref="entries" class="entries">
    <article v-for="{ row, key, label, trace, preview, editable, policy } in visible" :key="key">
      <button class="columns link-row" :aria-expanded="expanded === key" @click="toggle(key, $event)">
        <span class="device">
          <span class="avatar" :class="{ live: row.online }"><Laptop/></span>
          <span class="identity">
            <strong :title="label">{{ label }}</strong>
            <small><i :class="{ live: row.online }"/>{{ row.online ? '在线' : '离线' }} · {{ row.active ? '活跃' : moving(row) ? '区间有收发' : '近期联系' }}{{ row.exit ? ' · 出口' : '' }}</small>
          </span>
        </span>
        <RouteBadge current :path="row.path" :relay="row.relayName" :inactive="row.active ? undefined : '当前未活跃'"/>
        <span v-for="dir in directions" :key="dir.key" class="volume" :class="dir.color"
          :title="amountDetail(dir.label, row.delta?.[dir.key])">
          <span class="speed"><component :is="dir.icon"/><span class="sr-only">{{ dir.label }}</span>{{ bytes(row.delta?.[dir.key]) }}</span>
          <small>{{ rate(row.delta?.[dir.key], links.seconds) }}</small>
        </span>
        <span class="pair" :title="packetDetail(row.packets)">
          <span class="sr-only">{{ packetDetail(row.packets) }}</span>
          <span aria-hidden="true">{{ packetPair(row.packets) }}</span>
        </span>
        <span class="last">{{ moment(at, row.handshake) }}</span>
        <ChevronDown class="expand"/>
        <span v-if="trace || preview || row.passive" class="state-line">
          <LinkTimeline v-if="trace" :trace="trace" :at="at" @pick="showConnection(key, $event)"/>
          <span v-if="trace?.changes.length" :class="trace.changes[0].online ? 'back' : 'away'">
            {{ moment(at, trace.changes[0].at) }} {{ trace.changes[0].online ? '重新上线' : '转为离线' }}
          </span>
          <PassiveQuality v-if="row.passive" :data="row.passive" :current-path="row.active ? row.path : 'unknown'" class="passive-row"/>
          <span v-if="preview?.data" class="quality-line">
            <span :class="{ away: preview.data.trailingTimeouts }">最近探测 {{ preview.data.last.at }} · <b>{{ preview.data.last.value }}</b></span>
            <span>抖动 <b>{{ preview.data.jitter }}</b></span>
            <span :class="{ away: preview.data.timeouts }">探测丢包率 <b>{{ preview.data.valid ? preview.data.loss : '—' }}</b>
              {{ preview.data.valid ? ' (' + preview.data.timeouts + '/' + preview.data.valid + ' 超时)' : '无有效样本' }}</span>
          </span>
          <span v-else-if="preview">等待本轮 ICMP 样本</span>
          <span v-else-if="previews.length && !row.passive" class="unmeasured">暂无测量结果</span>
        </span>
      </button>
      <div v-if="expanded === key" class="inspection">
        <div class="peer-tools">
          <h4>{{ label }}</h4>
          <button v-if="editable" class="select-route" :disabled="busy" @click="pathEditor?.edit(key)">
            {{ policy ? modes[policy.mode] + ' · 更改路径' : '选择路径' }}<ChevronRight/>
          </button>
        </div>
        <p v-if="row.active && (row.path === 'peer_relay' || row.path === 'derp') && !row.relayName">当前中继名称未确认。需要支持该功能的 Full 核心和实际转发记录。</p>
        <LinkTimeline v-if="trace && row.timeline" :trace="trace" :at="at" :focus-at="selectedEvent" detail @pick="selectedEvent = $event"/>
        <div v-if="row.passive" class="passive-detail">
          <PassiveQuality :data="row.passive" detail/>
          <p>入站为这台设备发往本机的隧道流量。序号缺口可能包含迟到包和发送端丢弃。心跳 RTT 取中位数，至少两次同路径回应才能计算抖动。</p>
        </div>
        <p v-else-if="links.measured">本区间没有可核实的被动质量样本。</p>
        <p v-if="preview?.data" class="quality-detail">
          近 1 小时 ICMP · RTT 中位数 {{ preview.data.median }}，P95 {{ preview.data.p95 }}。回包 {{ preview.data.received }} 次，超时 {{ preview.data.timeouts }} 次。
          <span v-if="preview.data.received < 2">抖动至少需要两次回包。</span>
          <span v-if="preview.data.trailingTimeouts > 1">最近连续 {{ preview.data.trailingTimeouts }} 次超时。</span>
        </p>
        <div class="facts">
          <span>最近握手 <b>{{ moment(at, row.handshake) }}</b></span><span>最近发送 <b>{{ moment(at, row.lastSend) }}</b></span>
          <span>累计发送 <b>{{ bytes(row.bytes?.sent) }}</b></span><span>累计接收 <b>{{ bytes(row.bytes?.received) }}</b></span>
        </div>
        <template v-if="row.transfers?.length">
          <p>最近 {{ seconds }} 秒实际收发路径</p>
          <div v-for="part in row.transfers" :key="part.path" class="transfer">
            <RouteBadge aggregate :path="part.path"/>
            <span class="speed up"><ArrowUp/>{{ bytes(part.bytes.sent) }}</span>
            <span class="speed down"><ArrowDown/>{{ bytes(part.bytes.received) }}</span>
          </div>
        </template>
        <p v-else>{{ row.delta ? '本次采样区间未记录到字节增量。' : '缺少连续可比的计数，暂时无法计算速率。' }}</p>
        <p v-if="row.packets">本次区间发送 {{ row.packets.sent.toLocaleString('zh-CN') }} 包，接收 {{ row.packets.received.toLocaleString('zh-CN') }} 包。收发计数无法推算丢包率。</p>
        <div v-if="details.length" class="changes">
          <h5>最近路径事件 <span>近 15 分钟，最多 3 条</span></h5>
          <div v-for="(change, i) in details" :key="i">
            <time>{{ moment(at, change.at) }}</time>
            <b>{{ eventTitles[change.kind] }}{{ change.repeats > 1 ? ' ×' + change.repeats : '' }}</b>
            <template v-if="change.from !== 'unknown'">
              <RouteBadge :path="change.from" :relay="change.fromRelay"/>
              <ArrowRight aria-label="切换为"/>
            </template>
            <RouteBadge :path="change.to" :relay="change.toRelay"/>
          </div>
        </div>
        <p v-if="row.bytes">累计值从本轮核心计数开始，服务重启或计数重置后重新计算。</p>
      </div>
    </article>
  </div>
  <p class="empty" v-else-if="query">没有名称匹配的设备。</p>
  <p class="empty" v-else-if="which === 'flow'">{{ seconds ? '本次没有确认发生收发的设备。' : '尚无两次可比采样，无法判断区间流量。' }}</p>
  <p class="empty" v-else-if="which === 'active'">当前列表中没有活跃对端。</p>
  <p class="empty" v-else>本机暂无可核实的近期通信。这里显示活跃、有区间收发或最近 15 分钟内有握手或发送记录的对端。</p>
  </template>
  <p v-if="links.more" class="limited">另有 {{ links.more }} 条连接未展示，筛选只适用于当前列表。</p>
</template>

<style scoped>
.peer-tools { display:flex; align-items:center; justify-content:space-between; gap:8px; flex-wrap:wrap }
.peer-tools .select-route { color:var(--teal); min-height:30px; padding:4px 9px; font-size:12px }
.link-heading, .link-tools, .period, .pills, .search, .speed, .device, .transfer, small {
  display: flex; align-items: center; gap: 7px;
}
.link-heading, .link-tools { justify-content: space-between; flex-wrap: wrap; }
.scope { display: flex; gap: 5px 12px; align-items: center; flex-wrap: wrap; }
.total { padding: 0 7px; font-size: 12px; border-radius: 6px; background: #edf3f4; color: #435e69; }
.period { color: var(--muted); font-size: 12px; gap: 4px; }
.period > svg { width: 13px; height: 13px; }
.interval {
  display: grid; grid-template-columns: minmax(136px, 1.3fr) repeat(2, minmax(90px, 1fr)) minmax(142px, 1.3fr);
  align-items: center; gap: 0; padding: 12px 0; margin-top: 12px; background: #f4f8f9; border-radius: 10px;
}
.interval > div { padding: 0 clamp(10px, 2cqi, 22px); }
.interval > div + div { border-left: 1px solid #dbe6e9; }
.interval span { display: flex; align-items: center; gap: 3px; color: var(--muted); font-size: 12px; }
.interval svg { width: 14px; height: 14px; stroke-width: 2.4; }
.interval strong { line-height: 1.45; font-size: 16px; overflow: visible; white-space: normal; overflow-wrap: anywhere; }
.interval .coverage strong { font-size: 14px; margin-bottom: 2px; }
.interval .up strong { color: #225eac; }
.interval .down strong { color: #067258; }
.interval .pair strong { font-size: 14px; margin-top: 2px; }
.explain, .search button { min-height: 25px; width: 25px; padding: 0; border: 0; background: transparent; color: var(--muted); }
.explain svg, .search svg { width: 15px; height: 15px; }
.guide { background: #eef6f5; padding: 10px 12px; border-radius: 8px; margin-top: 10px; }
.link-tools { margin: 13px 0 11px; }
.pills { gap: 2px; padding: 3px; background: #edf2f4; border-radius: 9px; }
.pills button { min-height: 28px; padding: 3px 15px; background: transparent; border: none; border-radius: 7px; font-size: 12px; color: #4a626f; font-weight: 500; }
.pills button:hover { color: var(--teal); }
.pills button[aria-pressed=true] { background: white; box-shadow: 0 1px 4px #1a3a4820; color: var(--teal); font-weight: 650; }
.search { border: 1px solid #d5e1e5; border-radius: 8px; padding: 0 7px 0 10px; color: #68818b; width: clamp(150px, 27%, 280px); height: 34px; }
.search:focus-within { outline: 2px solid var(--teal); outline-offset: 1px; }
input { border: 0; min-width: 0; flex: 1; font: inherit; font-size: 13px; color: inherit; background: transparent; outline: none; }
input::placeholder { color: #667a84; }
.entries { max-height: clamp(380px, 100dvh - 410px, 720px); overflow-y: auto; scrollbar-width: thin; }
.event-scope { font-size: 12px; margin: 0 0 9px; color: var(--muted); }
.meaning { margin-top: 10px; }
.status-event {
  display: grid; grid-template-columns: auto minmax(0, 1fr) auto 15px; gap: 10px;
  width: 100%; padding: 10px; text-align: left; border: 0; border-top: 1px solid #eaf0f2; border-radius: 0;
}
.status-event time { font-size: 12px; color: var(--muted); font-weight: 500; }
.status-event:focus-visible { outline-offset: -3px; }
.state-key, .state-line, .quality-line {
  display: flex; flex-wrap: wrap; gap: 4px 12px; align-items: center; font-size: 12px; color: var(--muted);
}
.state-key { margin-bottom: 9px; font-size: 11px; }
.state-key span { display: inline-flex; gap: 4px; align-items: center; }
.state-line { grid-column: 1 / -1; margin-top: 7px; }
.passive-row { margin-left: auto; }
.passive-detail { padding: 12px; margin: 9px 0; border-radius: 9px; background: #f1f7f7; }
.passive-detail p { font-size: 12px; }
.state-key i { display: block; width: 8px; height: 8px; border-radius: 2px; }
i.direct { background: #14826b; }
i.relay { background: #c17c19; }
i.switched { background: linear-gradient(90deg, #c17c19 45%, white 45% 55%, #14826b 55%); }
i.unknown { background: #7b72b6; }
i.idle { background: #85a2b1; }
i.offline { background: #c35b49; }
i.missing { background: #ecf1f3; border: 1px solid #dce6e8; }
.back { color: #036b53; }
.away { color: #a54926; }
.quality-line { margin-left: auto; color: #385561; }
.quality-line b { font-weight: 650; }
.unmeasured { margin-left: auto; font-size: 11px; }
.inspection .quality-detail { color: #215866; margin: 0 0 9px; }
.event-row {
  display: grid; grid-template-columns: 68px minmax(0, 1fr) 98px minmax(195px, 1.2fr) 15px;
  align-items: center; gap: 10px; width: 100%; padding: 12px 10px; text-align: left;
  color: #203d49; border: 0; border-top: 1px solid #eaf0f2; border-radius: 0; font-size: 12px;
}
.event-row:hover { background: #f2f8f7; }
.event-row:focus-visible { outline-offset: -3px; }
.event-row time, .event-route svg { color: var(--muted); font-weight: 500; }
.event-kind { color: #445f70; }
.event-kind.worse { color: #93530b; }
.event-kind.better { color: #036b53; }
.event-route { display: flex; min-width: 0; align-items: center; gap: 7px; }
.event-route svg { width: 14px; height: 14px; flex: none; }
article { border-top: 1px solid #eaf0f2; }
.columns { display: grid; grid-template-columns: minmax(140px, 1.9fr) minmax(90px, 1.1fr) repeat(2, minmax(80px, 1fr)) minmax(105px, 1.2fr) minmax(65px, .9fr) 15px; align-items: center; column-gap: 9px; }
.caption { font-size: 12px; color: var(--muted); padding: 7px 10px; background: #f5f8f9; border-radius: 6px; }
.link-row { border: 0; text-align: left; width: 100%; font-weight: 500; font-size: 13px; padding: 11px 10px; border-radius: 6px; color: #203d49; }
.link-row:hover, .link-row[aria-expanded=true] { background: #f2f8f7; color: #203d49; }
.link-row:focus-visible { outline-offset: -3px; }
.device, .identity { min-width: 0; }
.device { gap: 11px; }
.avatar { display: grid; place-items: center; width: 34px; height: 34px; border-radius: 10px; background: #eef2f5; color: #687d88; flex: none; }
.avatar.live { background: #e9f6f2; color: var(--teal); }
.avatar svg { width: 19px; height: 19px; }
strong, small { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
strong { display: block; font-size: 14px; font-weight: 620; }
small { color: var(--muted); font-size: 11px; gap: 5px; }
i { width: 6px; height: 6px; border-radius: 50%; flex: none; background: #8c9ba9; }
i.live { background: #15a17a; }
.speed { white-space: nowrap; gap: 3px; font-size: 12px; }
.up svg { color: #276ec7; }
.down svg { color: #088663; }
.speed svg { width: 13px; height: 13px; stroke-width: 2.3; }
.sr-only { position: absolute; width: 1px; height: 1px; clip-path: inset(50%); overflow: hidden; }
.volume { min-width: 0; }
.volume .speed { font-size: 13px; font-weight: 620; }
.link-row .pair { font-size: 12px; overflow-wrap: anywhere; }
.link-row .speed svg { display: none; }
.last, .expand { color: var(--muted); font-size: 12px; }
.expand { width: 15px; height: 15px; }
.link-row[aria-expanded=true] .expand { transform: rotate(180deg); }
.inspection { font-size: 12px; padding: 14px; background: #f7fafb; border-radius: 0 0 8px 8px; }
h4 { overflow-wrap: anywhere; margin: 0 0 8px; font-size: 13px; }
.facts { display: grid; grid-template-columns: repeat(4, 1fr); gap: 8px; color: var(--muted); }
.facts b { display: block; color: #254754; font-size: 13px; font-weight: 600; }
.transfer { margin: 6px 0; gap: 16px; flex-wrap: wrap; }
.transfer span { min-width: 82px; }
.changes { padding-top: 10px; margin-top: 10px; border-top: 1px solid var(--stroke); }
.changes h5 { margin: 0; font-weight: 600; font-size: 13px; }
.changes h5 span { font-size: 12px; font-weight: 400; color: var(--muted); margin-left: 6px; }
.changes div { margin: 5px 0; display: flex; flex-wrap: wrap; align-items: center; gap: 6px; }
.changes time { color: var(--muted); margin-right: 6px; }
.changes svg { color: var(--muted); width: 14px; height: 14px; }
.inspection p, .limited { font-size: 12px; }
.empty { padding: 22px 8px; text-align: center; }
@container (max-width: 710px) {
  .quality-line { margin-left: 0; }
  .pills button { padding-inline: 10px; }
  .columns { grid-template-columns: minmax(125px, 1.8fr) minmax(82px, 1fr) repeat(2,minmax(72px, 1fr)) minmax(85px, 1.2fr) 15px; gap: 6px; padding-inline: 5px; }
  .device { gap: 7px; }
  .last { display: none; }
  .route { padding-inline: 6px; }
  .facts { grid-template-columns: repeat(2, 1fr); }
}
@container (max-width: 528px) {
  .passive-row { margin-left: 0; }
  .state-line { margin-top: 0; }
  .status-event { gap: 6px; padding-inline: 4px; }
  .event-row { grid-template-columns: minmax(0,1fr) auto 15px; gap: 6px; padding: 10px 5px; }
  .event-row time { grid-area: 1 / 2; }
  .event-kind { grid-area: 2 / 2; }
  .event-row .expand { grid-area: 1 / 3 / 3 / 4; }
  .event-route { grid-area: 2 / 1; gap: 4px; }
  .interval { grid-template-columns: repeat(2,minmax(0,1fr)) minmax(95px,1.25fr); padding-top: 8px; }
  .interval .coverage { grid-column: 1/-1; display: flex; align-items: baseline; justify-content: space-between; margin-bottom: 6px; }
  .interval > div { padding: 0 7px; }
  .interval .up { border: none; }
  .interval strong, .interval .pair strong { font-size: 13px; }
  .interval span { font-size: 11px; }
  .caption { display: none; }
  .columns { grid-template-columns: 1fr 1fr minmax(48px,1fr) 15px; gap: 7px 4px; }
  .device { grid-column: 1 / 3; }
  .link-row .volume { grid-row: 2; }
  .volume .speed { font-size: 12px; }
  .link-row .speed svg { display: block; }
  .link-row .route { justify-self: end; }
  .link-row .pair { grid-area: 2 / 3 / 3 / 5; text-align: right; }
  .link-row .pair::before { content: '发 / 收'; display: block; font-size: 11px; color: var(--muted); }
  .link-row .expand { grid-column: 4; grid-row: 1; }
  .avatar { display: none; }
  .pills button { padding-inline: 10px; }
  .search { flex: 1 1 140px; min-width: 0; }
}
@container (max-width: 330px) {
  .pills { flex: 1 0 100%; }
  .pills button { flex: 1 1 auto; padding-inline: 3px; }
  .event-route { grid-area: 3 / 1 / 4 / 4; }
  .event-kind { grid-area: 2 / 1 / 3 / 3; }
}
</style>
