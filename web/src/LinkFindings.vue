<script setup lang="ts">
import { computed } from 'vue'
import { ArrowUpRight, Activity, GitFork, RadioTower } from '@lucide/vue'
import { ui } from './locale'
import { timeText, type Snapshot, type View } from './model'
import { currentCorrelations } from './correlation'

const props = defineProps<{ view: View; snapshot: Snapshot }>()
const result = computed(() => currentCorrelations(props.snapshot, props.view.now))
const names = computed(() => new Map(props.view.nodes.map(node => [node.id, node.name])))
</script>

<template>
  <section class="panel link-findings">
    <div class="heading">
      <h2><Activity/>{{ ui('链路与上报') }}</h2>
      <span class="caption">{{ ui('最近 5 分钟内') }} · {{ result?.version ?? '—' }}</span>
    </div>
    <div class="observation-source">{{ ui('采集节点') }} · {{ view.collectorName }}</div>
    <p v-if="!result" class="hint">{{ ui('暂时没有可核对的关联结果。等待新鲜的 Full 快照后再看。') }}</p>
    <p v-else-if="result.state === 'check_clock'" class="hint">{{ ui('采集端时钟可能偏差过大，已暂停受影响的判断。请先校时。') }}</p>
    <p v-else-if="!result.findings.length" class="hint">{{ ui('还没有足够证据提示多条链路同时转中继，或对端停报后仍有收包。') }}</p>

    <article v-for="item in result?.findings" :key="item.rule + '/' + item.evidence[0].target">
      <div class="heading">
        <h3 v-if="item.rule === 'R01'"><GitFork/>{{ ui('多条直连先后转为 DERP') }}</h3>
        <h3 v-else><RadioTower/>{{ ui('对端停报后仍有入站数据') }}</h3>
        <span class="badge">{{ item.rule }} · {{ item.confidence === 'medium' ? ui('置信度中') : ui('置信度低') }}</span>
      </div>
      <div class="rows">
        <div class="row" v-for="e in item.evidence" :key="e.target">
          <a class="text-link" :href="'#links/' + e.target">{{ names.get(e.target) }}<ArrowUpRight/></a>
          <span v-if="item.rule === 'R01'">{{ ui('直连末次观测') }} {{ timeText(e.start) }} → {{ ui('中继首次观测') }} {{ timeText(e.first_relay) }}</span>
          <span v-else>{{ ui('上报到期') }} {{ timeText(item.start, true) }} · {{ ui('收包区间') }} {{ timeText(e.start) }} – {{ timeText(item.end) }}</span>
        </div>
      </div>
      <p>{{ item.rule === 'R01'
        ? ui('先确认是否手动选择了中继，再对照本机网络、UDP 和代理的变化。切换不代表业务中断。')
        : ui('请核对对端的采集进程、上报地址和授权。收到入站包无法确认反向路径或业务是否可用。') }}</p>
      <details>
        <summary>{{ ui('查看证据与限制') }}</summary>
        <p>{{ timeText(item.start, true) }} – {{ timeText(item.end, true) }} {{ ui('· 有效至') }} {{ timeText(item.until, true) }}</p>
        <p v-if="item.rule === 'R01'">{{ ui('各链路均有直连和中继收发、一次匹配的路径变化，且连续中继观测跨度至少 30 秒。首次中继观测相差不超过 30 秒。采样时间不等于准确切换时刻，缺少接口、UDP、反向路径和选路原因。') }}</p>
        <template v-else>
          <p>{{ item.evidence[0].field === 'receive_heartbeat'
            ? ui('同一采样区间内有入站增量和新的心跳响应。') : ui('同一采样区间内有入站增量和已确认收到的序列。') }}</p>
          <p>{{ ui('收包区间开始于上报到期 30 秒之后。缺少对端进程、上报通路和时钟偏差证据，请同时核对两端时间。') }}</p>
        </template>
      </details>
    </article>
  </section>
</template>

<style scoped>
.link-findings { display: grid; gap: 15px; padding: var(--pad); font-size: 13px; overflow-wrap: anywhere }
.heading, h2, h3 { display: flex; align-items: center; gap: 9px }
.heading { justify-content: space-between; flex-wrap: wrap }
h3 { font-size: 16px }
h2 svg, h3 svg { color: var(--green); width: 19px; height: 19px; flex-shrink: 0 }
.hint, .rows, .badge { background: var(--soft); border-radius: 10px; padding: 12px }
.badge { padding: 4px 9px; color: var(--green); font-weight: 600 }
.observation-source { margin-top: -9px }
article { border-top: 1px solid var(--line); padding-top: 16px; display: grid; gap: 10px; min-width: 0 }
.observation-source, .row span, summary, details p { color: var(--muted) }
.row { display: flex; align-items: center; flex-wrap: wrap; justify-content: space-between; gap: 4px 16px }
.row + .row { border-top: 1px solid var(--line); padding-top: 8px; margin-top: 8px }
a { max-width: 100% }
a svg { flex-shrink: 0 }
summary { cursor: pointer }
details p { margin-top: 6px }
</style>
