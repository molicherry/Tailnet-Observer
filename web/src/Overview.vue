<script setup lang="ts">
import { ui } from './locale'
import { computed, defineAsyncComponent } from 'vue'
import { Activity, ArrowRight, ArrowUpRight, ChevronRight, CircleHelp, Clock3, Cpu, Laptop, Network, Radio, Radar, Route, Server, Unplug } from '@lucide/vue'
import { activities, age, caches, nodeUrl, percent, probeLabel, samplingPeriod, timeText, type View } from './model'
import PathBadge from './PathBadge.vue'
import NodeStatus from './NodeStatus.vue'

const PathChart = defineAsyncComponent(() => import('./PathChart.vue'))
const props = defineProps<{ view: View; error: boolean }>()
const v = computed(() => props.view)
const activityAvailable = computed(() => v.value.fresh && v.value.directions.some(l => l.activity !== 'unknown'))
const activeLabel = computed(() => activityAvailable.value ? v.value.active.length : '—')
const report = computed(() => ({ healthy: ui('上报正常'), unavailable: ui('采集器失联'), unknown: ui('等待上报') })[v.value.reporting])
const monitor = computed(() => v.value.nodes.find(n => n.link?.observer_server))
</script>

<template>
  <section class="metrics" :aria-label="ui('当前快照指标')">
    <a class="metric panel" href="#nodes">
      <div><span class="icon-tile"><Network/></span>{{ v.stale ? ui('上次可见节点') : ui('可见节点') }}<ArrowUpRight class="end-icon"/></div>
      <strong>{{ v.c?.received_at ? v.nodes.length : '—' }}</strong>
      <p v-if="v.c?.received_at && (v.counts.online || v.counts.offline)" class="presence-summary">
        {{ ui('在线') }} {{ v.counts.online }} {{ ui('· 离线') }} {{ v.counts.offline }}<template v-if="v.counts.unknown">{{ ui(' · 未知') }} {{ v.counts.unknown }}</template>
      </p>
      <p v-else>{{ v.c ? ui('在线状态未知') : ui('等待设备接入') }}</p>
      <p v-if="v.counts.expired" class="expiry-summary">{{ v.counts.expired }} {{ ui('台密钥已过期') }}</p>
    </a>
    <a class="metric panel" href="#links">
      <div><span class="icon-tile blue"><Activity/></span>{{ ui('活跃链路') }}<ArrowUpRight class="end-icon"/></div>
      <strong>{{ activeLabel }}</strong>
      <p>{{ v.fresh ? ui(v.local ? '混合方向共 ' : '业务方向共 ') + v.directions.length + ui(' 条') : ui('缺少当前观测') }}</p>
    </a>
    <section class="metric panel">
      <div><span class="icon-tile violet"><Route/></span>{{ ui('已知路径比例') }}</div>
      <strong>{{ percent(v.known, v.active.length) }}</strong>
      <p>{{ v.active.length ? v.known + ' / ' + v.active.length + ui(' 条活跃链路') : ui('暂无活跃路径样本') }}</p>
    </section>
    <section class="metric panel">
      <div><span class="icon-tile amber"><Radar/></span>{{ ui('节点采集覆盖率') }}</div>
      <strong>{{ v.c?.received_at ? percent(v.covered, v.nodes.length) : '—' }}</strong>
      <p>{{ v.c?.received_at ? v.covered + ' / ' + v.nodes.length + ui(' 台有新鲜本机快照') : ui('尚无可见快照') }}</p>
    </section>
  </section>
  <div class="summary-grid">
    <section class="panel distribution">
      <div class="panel-head">
        <h2>{{ ui('活跃路径分布') }}</h2>
        <span class="caption"><Clock3/>{{ timeText(v.c?.sampled_at) }}</span>
      </div>
      <div class="chart-body">
        <div class="ring">
          <PathChart :groups="v.groups"/>
          <div><strong>{{ activeLabel }}</strong><span>{{ ui('活跃链路') }}</span></div>
        </div>
        <ul :aria-label="ui('路径图例')">
          <li v-for="group in v.groups" :key="group.key">
            <i :class="group.key"></i><span>{{ group.label }}</span><b>{{ activityAvailable ? group.count : '—' }}</b>
            <span>{{ percent(group.count, v.active.length) }}</span>
          </li>
        </ul>
      </div>
      <div class="chart-note"><CircleHelp/>
        <span v-if="v.local">{{ ui('接收端复用宿主机。与宿主机的混合链路不计入业务统计。') }}</span>
        <span v-else-if="v.active.length">{{ v.mode }} {{ ui('→ 业务对端，按本次选定路径计数。无法确认的中继归入未知。') }}</span>
        <span v-else-if="monitor?.link?.host_receiver">{{ ui('接收端复用宿主机。与宿主机的混合链路不计入业务统计。') }}</span>
        <span v-else>{{ ui('暂无可统计的活跃业务链路。空闲和监控链路未计入。') }}</span>
      </div>
    </section>
    <section class="panel collector">
      <div class="panel-head">
        <h2>{{ ui('采集状态') }}</h2>
        <span :class="['badge', v.reporting === 'healthy' ? 'green' : 'gray']"><span class="dot"></span>{{ report }}</span>
      </div>
      <template v-if="v.c">
        <a class="source" :href="nodeUrl(v.c.node_id)">
          <span class="icon-tile"><Laptop/></span>
          <div><strong>{{ v.collectorName }}</strong><p>{{ v.mode }} · {{ v.c.os || ui('系统未知') }} · {{ probeLabel(v.c) }}</p></div>
          <NodeStatus :node="v.nodes[0]!"/><ChevronRight/>
        </a>
        <dl class="status-lines">
          <div><dt><Radio/>{{ ui('最近采样') }}</dt><dd :title="timeText(v.c.sampled_at, true)">{{ age(v.c.sampled_at, v.now) }} <span>· {{ v.freshness }}</span></dd></div>
          <div v-if="v.mode !== 'Embedded'"><dt><Clock3/>{{ ui('本次采样周期') }}</dt><dd>{{ samplingPeriod(v.c) || ui('尚未确认') }}</dd></div>
          <div><dt><Cpu/>{{ ui('采样时缓存') }}</dt><dd>{{ caches[v.c.cache] }}</dd></div>
          <div v-if="v.mode === 'Embedded'"><dt><Network/>{{ ui('底层拨号') }}</dt><dd>
            <template v-if="v.underlay">{{ ui('出站累计') }} {{ v.underlay.total_dials }} {{ ui('次 · 失败') }} {{ v.underlay.failed_dials }} {{ ui('次') }}</template>
            <template v-else>{{ ui('暂无当前统计') }}</template>
          </dd></div>
          <div><dt><Server/>Observer Server</dt><dd>{{ error ? ui('读取失败') : ui('上次读取成功') }}</dd></div>
          <div><dt><Unplug/>DERP Manager</dt><dd class="subtle">{{ ui('未接入') }}</dd></div>
        </dl>
      </template>
      <div v-else class="empty"><Radio/>{{ ui('等待采集器注册') }}</div>
    </section>
  </div>
  <section class="panel preview">
    <div class="panel-head"><h2>{{ ui(v.local ? '混合链路' : '业务链路') }}</h2><a class="text-link" href="#nodes">{{ ui('全部节点') }}<ArrowRight/></a></div>
    <div v-if="v.preview.length" class="table-wrap">
      <table :aria-label="ui(v.local ? '混合方向' : '单向业务链路')">
        <thead><tr><th>{{ ui('采集端') }}</th><th class="direction"></th><th>{{ ui('目标节点') }}</th><th>{{ ui('节点状态') }}</th><th>{{ ui('链路活动') }}</th><th>{{ ui('选定路径') }}</th><th>{{ ui('路径观测时间') }}</th><th></th></tr></thead>
        <tbody>
          <tr v-for="node in v.preview" :key="node.id">
            <td class="from"><span class="truncate">{{ v.collectorName }}</span></td>
            <td class="direction"><ArrowRight/></td>
            <td><a class="row-link" :href="nodeUrl(node.id)"><b class="truncate">{{ node.name }}</b><small>{{ node.ips[0] || ui('地址未知') }}</small></a></td>
            <td><NodeStatus :node="node"/></td>
            <td><span class="state"><i :class="node.link!.activity"></i>{{ activities[node.link!.activity] }}</span></td>
            <td><PathBadge :link="node.link!" :fresh="v.fresh"/></td>
            <td class="mono">{{ timeText(node.link!.observed_at) }}</td>
            <td><ChevronRight/></td>
          </tr>
        </tbody>
      </table>
    </div>
    <div v-else class="empty"><Route/>{{ ui(v.local ? '当前快照没有可见的混合链路' : '尚未看到业务对端') }}</div>
    <div v-if="v.preview.length" class="table-foot">{{ ui('单侧观测 · 优先展示活跃链路，共') }} {{ v.preview.length }} / {{ v.business.length }} {{ ui('条') }}</div>
  </section>
  <a v-if="monitor?.link" class="monitor-row" :href="nodeUrl(monitor.id)"><Server/>
    <div>{{ monitor.link?.host_receiver ? ui('宿主机链路') : ui('监控链路') }} <span>{{ v.collectorName }} → {{ monitor.name }} {{ ui('· 不计入业务统计') }}</span></div>
    <NodeStatus :node="monitor"/><PathBadge :link="monitor.link" :fresh="v.fresh"/><ChevronRight/>
  </a>
</template>
