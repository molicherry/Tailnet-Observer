<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { AlertTriangle, ArrowRight, ArrowUpRight, ChevronLeft, ChevronRight, ListFilter, Search, X } from '@lucide/vue'
import { activity, activitiesIn } from './activity'
import { changes } from './history'
import { ui } from './locale'
import { modeName, pathLabel, timeText, type Source } from './model'
import { expirations, type NetworkSnapshot } from './network'

const props = defineProps<{data: NetworkSnapshot; now: number}>()
const changesAt = computed(() => expirations(props.data))
const instant = computed(() => changesAt.value.find(t => t <= props.now) ?? props.now)
const timeline = computed(() => activity(props.data, instant.value))
const defaults = { term:'', writer:'', kind:'', severity:'', direction:'' }
const filter = reactive({...defaults})
const page = ref(0)
const size = 12
const result = computed(() => activitiesIn(timeline.value.entries,filter))
const total = computed(() => Math.max(1,Math.ceil(result.value.length / size)))
const visible = computed(() => result.value.slice(page.value*size, (page.value+1)*size))
const filtering = computed(() => Object.values(filter).some(Boolean))
const sources = computed(() => props.data.sources.filter(s => s.registered && !!s.events))
const activeKinds = ['','path.degraded','path.recovered','probe.completed'] as const
const kinds = [...activeKinds,'path.changed','path.selected'] as const
type Kind = typeof kinds[number]
const name = (kind:Kind) => kind === 'probe.completed' ? ui('探测超时') : kind ? changes[kind] : ui('全部事件')
const writerLabels = computed(() => {
  const groups = new Map<string, string[]>()
  const labels = new Map<string,string>()
  for (const s of props.data.sources) {
    const name = modeName(s) + ' · ' + (s.machine_name || s.node_id)
    const ids = groups.get(name) ?? []
    ids.push(s.agent_id)
    groups.set(name,ids)
  }
  for (const [name, ids] of groups) {
    ids.sort().forEach((id, i) => labels.set(id, ids.length > 1 ? name + ' · ' + (i + 1) : name))
  }
  return labels
})
const writer = (s:Source) => writerLabels.value.get(s.agent_id)
const overview = computed(() => {
  const list = activitiesIn(timeline.value.entries, {...filter, kind:''})
  return activeKinds.map(kind=>({kind, count:kind ? list.filter(e=>e.evidence.event===kind).length : list.length}))
})
const direction = computed(() => timeline.value.entries.find(row => row.direction === filter.direction))
watch(filter, () => { page.value = 0 })
watch(total, pages => { page.value=Math.min(page.value, pages-1) })
watch(() => props.data, () => {
  if (filter.writer && !sources.value.some(s => s.agent_id === filter.writer)) filter.writer = ''
  if (filter.direction && !direction.value) filter.direction = ''
})
</script>

<template>
  <section class="events-panel panel" :aria-label="ui('最近一小时的链路事件')">
    <header>
      <div>
        <h2><ListFilter/>{{ ui('最近一小时的链路事件') }}</h2>
        <p>{{ ui('只显示当前可见业务对端的选路事件和探测超时。') }}</p>
      </div>
      <span>{{ ui('有事件采集能力的来源') }} · {{ timeline.coverage }}</span>
    </header>
    <aside v-if="timeline.expired.length || timeline.silent.length" :aria-label="ui('当前状态提醒')">
      <h3><AlertTriangle/>{{ ui('当前状态提醒') }}</h3>
      <div>
        <a v-for="s in timeline.silent" :key="s.agent_id" :href="'#topology/node/'+encodeURIComponent(s.node_id)">
          {{ writer(s) }} · {{ ui('超过上报期限') }} {{ timeText(s.reporting_until,true) }} <ArrowUpRight/>
        </a>
        <a v-for="node in timeline.expired" :key="node.id" :href="'#topology/node/'+encodeURIComponent(node.id)">
          {{ node.name }} <template v-if="node.duplicate">· {{ node.id }}</template> · {{ ui('密钥已过期') }} <ArrowUpRight/>
        </a>
      </div>
      <p v-if="timeline.silent.length">{{ ui('请单独核对 VPN，采集器未上报不能说明设备离线。') }}</p>
    </aside>
    <div class="event-counts">
      <button v-for="item in overview" :key="item.kind" :data-kind="item.kind" :aria-pressed="filter.kind === item.kind"
        @click="filter.kind = filter.kind === item.kind ? '' : item.kind">
        <span>{{ name(item.kind) }}</span>
        <b>{{ timeline.coverage && !timeline.incomplete ? item.count : '—' }}</b>
      </button>
    </div>
    <div class="filters">
      <label class="input-shell"><Search/><input v-model="filter.term" type="search" maxlength="128"
        :placeholder="ui('按设备名或节点标识筛选')" :aria-label="ui('按设备名或节点标识筛选')"></label>
      <select v-model="filter.writer" :aria-label="ui('事件来源')">
        <option value="">{{ ui('全部来源') }}</option>
        <option v-for="s in sources" :key="s.agent_id" :value="s.agent_id" :title="s.agent_id">{{ writer(s) }}</option>
      </select>
      <select v-model="filter.kind" :aria-label="ui('事件类型')">
        <option v-for="kind in kinds" :key="kind" :value="kind">{{ name(kind) }}</option>
      </select>
      <select v-model="filter.severity" :aria-label="ui('事件级别')">
        <option value="">{{ ui('所有级别') }}</option>
        <option value="warn">{{ ui('需关注') }}</option>
        <option value="info">{{ ui('信息') }}</option>
      </select>
    </div>
    <div class="result-line">
      <span role="status">{{ result.length }} {{ ui('条记录') }}</span>
      <button v-if="direction" class="text-link" @click="filter.direction=''" :aria-label="ui('解除方向筛选')">
        {{ direction.from }} → {{ direction.to }} <X/>
      </button>
      <button v-if="filtering" class="text-link" @click="Object.assign(filter,defaults)">{{ ui('清空筛选') }}</button>
    </div>
    <p v-if="timeline.incomplete" role="status" class="warning">{{ ui('部分记录未通过校验，结果可能不完整。') }}</p>
    <p v-if="timeline.limited.length" class="warning">{{ ui('部分来源仅显示最近 100 条记录。') }}</p>
    <template v-if="visible.length">
      <div aria-hidden="true" class="event-grid labels">
        <span>{{ ui('发生时间') }}</span><span>{{ ui('来源与方向') }}</span><span>{{ ui('事件与证据') }}</span>
      </div>
      <ol>
        <li v-for="row in visible" :key="row.key" class="event-grid">
          <div>
            <time :datetime="row.evidence.at" :title="timeText(row.evidence.at,true)">{{ timeText(row.evidence.at) }}</time>
            <small :class="{ warning:row.evidence.severity==='warn' }">{{ row.evidence.severity==='warn' ? ui('需关注') : ui('信息') }}</small>
          </div>
          <div>
            <b>{{ row.from }} <ArrowRight/> {{ row.to }}</b>
            <small :title="row.writer.agent_id">{{ writer(row.writer) }}</small>
          </div>
          <div>
            <b>{{ name(row.evidence.event) }}</b>
            <small v-if="row.evidence.method">{{ row.evidence.method === 'icmp' ? 'ICMP · IPv4' : 'Tailscale Disco Ping' }}</small>
            <small v-else-if="row.evidence.previous && row.evidence.current">
              {{ pathLabel(row.evidence.previous, row.evidence.previous_relay) }} → {{ pathLabel(row.evidence.current, row.evidence.current_relay) }}
            </small>
            <small v-if="row.occurrences>1">{{ ui('时间相同且证据一致，合并显示') }} × {{ row.occurrences }}</small>
          </div>
          <div class="row-actions">
            <button v-if="!filter.direction" class="text-link" @click="filter.direction=row.direction">{{ ui('仅看此方向') }}</button>
            <a class="text-link" :href="row.url">{{ ui('核对详情') }}<ArrowUpRight/></a>
          </div>
        </li>
      </ol>
    </template>
    <div v-else class="events-empty">{{ !timeline.coverage && !timeline.incomplete ? ui('暂无可见的核心事件来源。Lite 不提供路径切换事件。') :
      filtering ? ui('没有符合条件的事件。') : ui('所选时间内没有可见事件。') }}</div>
    <footer>
      <p>{{ ui('事件按采集器和方向记录。首次选路不计为退化，探测超时无法证明业务丢包。') }}</p>
      <div v-if="total>1" class="pages">
        <button class="icon-button" :aria-label="ui('上页事件')" :disabled="page===0" @click="page--"><ChevronLeft/></button>
        {{ page+1 }} / {{ total }}
        <button class="icon-button" :aria-label="ui('下页事件')" :disabled="page+1>=total" @click="page++"><ChevronRight/></button>
      </div>
    </footer>
  </section>
</template>

<style scoped>
.events-panel { padding:var(--pad); overflow-wrap:anywhere; container-type:inline-size; font-variant-numeric:tabular-nums }
header, .result-line, footer, .pages, aside h3, aside div { display:flex; align-items:center; gap:10px; flex-wrap:wrap }
header, footer { justify-content:space-between }
p, header > span, small, .labels, .result-line, footer { font-size:12px; color:var(--muted) }
header p, small { display:block; margin-top:4px }
aside { margin-top:16px; padding:12px 16px; background:var(--soft); border-radius:12px }
aside h3, .warning { color:var(--warn) }
aside h3 { margin:0 0 5px; font-size:14px }
aside a { color:var(--ink); font-size:13px; text-decoration:underline; text-underline-offset:3px }
aside div { overflow:auto; max-height:128px; align-items:start; gap:5px 20px }
svg { width:15px; height:15px; vertical-align:middle; flex:none }
.event-counts, .filters, .event-grid { display:grid; align-items:center; gap:12px }
.event-counts { grid-template-columns:repeat(4,minmax(0,1fr)); margin:20px 0 16px }
.event-counts button { display:flex; justify-content:space-between; align-items:center; gap:6px; background:var(--soft); border:1px solid transparent; border-radius:12px; padding:12px 16px; text-align:left; font-size:13px; color:var(--muted) }
.event-counts b { display:block; font-size:24px; color:var(--ink); font-weight:600 }
.event-counts button:hover, .event-counts button[aria-pressed=true] { background:var(--faint); border-color:var(--green); color:var(--green) }
.filters { grid-template-columns:1.8fr 1.25fr 1fr 1fr }
.filters > *, input { min-width:0; width:100% }
.filters .input-shell { width:100%; max-width:none }
select { background:var(--surface); color:var(--ink); height:39px; padding:0 10px; border:1px solid var(--line); border-radius:9px }
.result-line { margin:12px 0; min-height:22px }
.result-line span { margin-right:auto }
.event-grid { grid-template-columns:85px 1.4fr 1fr auto; padding:14px 4px; font-size:13px; border-top:1px solid var(--line) }
.event-grid.labels { font-size:12px; padding-block:8px; grid-template-columns:85px 1.4fr 1fr 115px }
ol { padding:0; margin:0 }
li > div { min-width:0 }
.row-actions { display:grid; gap:5px; justify-items:end; min-width:115px }
.text-link { font-size:12px }
.events-empty { padding:36px 10px; background:var(--soft); text-align:center; border-radius:12px; color:var(--muted) }
footer { margin-top:14px; border-top:1px solid var(--line); padding-top:14px }
footer p { flex:1 1 320px }
@container(max-width:760px) {
  .event-counts, .filters { grid-template-columns:repeat(2,minmax(0,1fr)); gap:8px }
  .labels { display:none }
  .event-grid { grid-template-columns:76px minmax(0,1fr); align-items:start; gap:6px }
  li > div:first-child { grid-row:span 3 }
  .row-actions { display:flex; justify-content:space-between; gap:8px; flex-wrap:wrap }
  .event-counts button { padding:8px 12px }
}
@container(max-width:400px) {
  .filters { grid-template-columns:minmax(0,1fr) }
  .event-grid { grid-template-columns:minmax(0,1fr) }
  li > div:first-child { grid-row:auto; display:flex; align-items:baseline; gap:10px }
}
</style>
