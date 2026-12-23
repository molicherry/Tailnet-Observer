<script setup lang="ts">
import { ui } from './locale'
import { computed } from 'vue'
import { ArrowLeft, ArrowRight, ChevronRight, CircleHelp, Laptop, Monitor, Network, Radio, Server } from '@lucide/vue'
import { activities, caches, modeName, nodeUrl, probeLabel, sourceState, timeText, type Source, type View } from './model'
import PathComparison from './PathComparison.vue'
import PathBadge from './PathBadge.vue'
import NodeStatus from './NodeStatus.vue'
import LinkHistory from './LinkHistory.vue'

const props = defineProps<{ view: View; id: string; agent: string; refreshed: string }>()
const emit = defineEmits<{ unauthorized: []; reverse: [source: Source, peer: string] }>()
const node = computed(() => props.view.nodes.find(n => n.id === props.id))
const link = computed(() => node.value?.link)
const c = computed(() => props.view.c)
const report = computed(() => ({ healthy: ui('近期有上报'), unavailable: ui('采集器失联'), unknown: ui('等待上报') })[props.view.reporting])
</script>
<template>
  <template v-if="node && c">
    <section class="panel identity">
      <span class="icon-tile large"><Laptop v-if="!link"/><Server v-else-if="link.observer_server"/><Monitor v-else/></span>
      <div><h2>{{ node.name }}</h2><p>{{ link ? link.host_receiver ? ui('宿主机兼接收端') : link.observer_server ? ui('监控对端 · 已绑定的 Observer Server') : node.source ? 'Observer ' + modeName(node.source) + ' · ' + sourceState(node.source, view.now) : ui('可见对端 · 仅有单侧观测') : ui('已接入 · Observer ') + view.mode + ' · ' + probeLabel(view.c) }}</p></div>
      <NodeStatus :node="node"/>
      <span :class="['badge', view.fresh ? 'green' : 'gray']"><Radio/>{{ ui('快照') }}{{ view.freshness }}</span>
    </section>
    <div class="detail-grid">
      <section class="panel">
        <div class="panel-head"><h2>{{ ui('节点身份') }}</h2><Network/></div>
        <dl class="properties">
          <div v-if="!link && c.hostname && c.hostname !== node.name"><dt>{{ ui('系统主机名') }}</dt><dd>{{ c.hostname }}</dd></div>
          <div><dt>{{ ui('节点 ID') }}</dt><dd class="mono">{{ node.id }}</dd></div>
          <div><dt>{{ ui('节点密钥到期时间') }}</dt><dd>{{ node.keyExpiry ? timeText(node.keyExpiry, true) : node.keyExpired ? ui('已过期，时间未知') : ui('未知') }}</dd></div>
          <div><dt>Tailnet IP</dt><dd class="mono"><template v-if="node.ips.length"><span v-for="ip in node.ips" :key="ip">{{ ip }}</span></template><template v-else>{{ ui('未观测') }}</template></dd></div>
          <div><dt>{{ ui('系统') }}</dt><dd>{{ !link && c.os || ui('未上报') }}</dd></div>
          <div><dt>Agent ID</dt><dd class="mono">{{ link ? node.source?.agent_id || ui('无本机上报') : c.agent_id }}</dd></div>
          <div><dt>{{ ui('实例 ID') }}</dt><dd class="mono">{{ link ? node.source?.instance_id || ui('未观测') : c.instance_id }}</dd></div>
          <div><dt>{{ ui('设备 ID / 版本') }}</dt><dd>{{ ui('未上报') }}</dd></div>
        </dl>
      </section>
      <section class="panel">
        <div class="panel-head"><h2>{{ link ? ui('观测证据') : ui('采集与上报') }}</h2><Radio/></div>
        <dl class="properties">
          <div><dt>{{ ui('来源') }}</dt><dd><a class="text-link" v-if="link" :href="nodeUrl(c.node_id)">{{ view.collectorName }} · {{ view.mode }} <ChevronRight/></a><span v-else>{{ ui('本机') }} {{ view.mode }} {{ ui('轮询') }}</span></dd></div>
          <div><dt>{{ ui('采样时间') }}</dt><dd>{{ timeText(c.sampled_at, true) }}</dd></div>
          <div><dt>{{ ui('入库时间') }}</dt><dd>{{ c.received_at ? timeText(c.received_at, true) : ui('未收到') }}</dd></div>
          <template v-if="link">
            <div><dt>{{ ui('路径来源') }}</dt><dd>{{ link.source === 'observed' ? ui('单侧实测 · 选定路径') : ui('未知') }}</dd></div>
            <div><dt>{{ ui('路径置信度') }}</dt><dd>{{ link.confidence === 'high' ? ui('高') : link.confidence === 'medium' ? ui('中') : ui('未知') }}</dd></div>
            <div><dt>{{ ui('路径观测时间') }}</dt><dd>{{ timeText(link.observed_at, true) }}</dd></div>
          </template>
          <template v-else>
            <div><dt>{{ ui('采集器上报') }}</dt><dd>{{ report }}</dd></div>
            <div><dt>{{ ui('采样时缓存') }}</dt><dd>{{ caches[c.cache] }}</dd></div>
            <div><dt>{{ ui('采集能力') }}</dt><dd>{{ c.can_read_path ? view.mode !== 'Lite' ? ui('选定路径、切换事件、分路径流量') : ui('读取选定路径') : ui('未上报') }}</dd></div>
          </template>
        </dl>
      </section>
    </div>
    <section v-if="link" class="panel evidence">
      <div class="panel-head"><h2>{{ ui('方向与路径') }}</h2><span class="caption">{{ link.traffic_purpose === 'mixed' ? ui('混合链路') : link.host_receiver ? ui('宿主机链路') : link.observer_server ? ui('监控链路') : ui('业务链路') }}</span></div>
      <div class="directions">
        <div><span>{{ view.collectorName }}</span><ArrowRight/><span>{{ node.name }}</span>
          <span class="state"><i :class="link.activity"></i>{{ activities[link.activity] }}</span><PathBadge :link="link" :fresh="view.fresh"/></div>
        <div><span>{{ view.collectorName }}</span><ArrowLeft/><span>{{ node.name }}</span>
          <template v-if="link.reverse">
            <span class="state"><i :class="link.reverse.activity"></i>{{ activities[link.reverse.activity] }}</span>
            <PathBadge :link="link.reverse" :fresh="node.sourceFresh"/>
          </template>
          <template v-else><span class="subtle">{{ ui('未知') }}</span><span class="subtle">{{ ui('未观测') }}</span></template></div>
      </div>
      <PathComparison v-if="link.selection" :selection="link.selection" :from="view.collectorName" :to="node.name"/>
      <PathComparison v-if="link.reverse?.selection" :selection="link.reverse.selection" :from="node.name" :to="view.collectorName"/>
      <div class="reverse-note" v-if="node.source && link.reverse">
        <span>{{ ui('反向采样') }} {{ timeText(node.source.sampled_at, true) }} · {{ node.sourceFresh ? ui('路径观测 ') + timeText(link.reverse.observed_at) : ui('快照已过期') }}</span>
        <button class="text-link" @click="emit('reverse', node.source, c.node_id)">{{ ui('查看反向历史') }}<ArrowRight/></button>
      </div>
      <p class="chart-note"><CircleHelp/>{{ ui('两个方向按各自的观测时间显示。选定路径无法确认实际业务流量。没有被动 RTT 样本时，延迟留空。主动测量在链路历史中单独显示。') }}</p>
    </section>
    <section v-else class="panel evidence">
      <div class="panel-head"><h2>{{ ui('关联链路 ·') }} {{ view.links.length }}</h2><a class="text-link" href="#links">{{ ui('链路视图') }}<ArrowRight/></a></div>
      <div class="related" v-if="view.preview.length">
        <a v-for="n in view.preview" :key="n.id" :href="nodeUrl(n.id)"><ArrowRight/><span class="truncate">{{ n.name }}</span>
          <PathBadge :link="n.link!" :fresh="view.fresh"/><ChevronRight/></a>
      </div>
      <p class="chart-note">{{ ui('采集端 → 可见对端，优先显示最多 5 条活跃业务链路。完整清单含监控对端。') }}</p>
    </section>
    <LinkHistory v-if="link" :key="agent + '/' + node.id" :source="c.node_id" :agent="agent" :source-name="view.collectorName"
      :target-name="node.name" :link="link" :refreshed="refreshed" @unauthorized="emit('unauthorized')"/>
    <section class="panel limits">
      <h2>{{ ui('状态与可见范围') }}</h2>
      <p>{{ ui('VPN 运行状态') }}{{ !link && view.fresh && c.lifecycle === 'running' ? ui('在最近采样时为运行中。') : ui('未知。') }}
        {{ link && !node.source ? ui('当前服务没有该对端的接入记录。') : ui('采集器失联不代表 VPN 离线。') }}</p>
      <p>{{ ui('在线和离线来自 Tailscale 的控制平面连接状态。密钥到期时间按浏览器本地时区显示。临时节点标记、角色与时钟偏差仍未知。') }}</p>
    </section>
  </template>
  <section v-else class="panel empty"><Monitor/>{{ ui('当前快照中找不到这个节点') }}<a href="#nodes" class="text-link">{{ ui('返回节点列表') }}</a></section>
</template>
