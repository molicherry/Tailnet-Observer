<script setup lang="ts">
import { ui } from './locale'
import { computed } from 'vue'
import { ArrowUpRight, ClipboardList, KeyRound, ScanLine, Waypoints } from '@lucide/vue'
import { timeText, type Snapshot, type View } from './model'
import LinkFindings from './LinkFindings.vue'

const props = defineProps<{ view: View; snapshot: Snapshot; full: boolean }>()
const nodes = computed(() => new Map(props.view.nodes.map(node => [node.id, node])))
const state = computed(() => {
  const v = props.view
  if (!v.diagnosis) return ui('服务端未提供可用的诊断结果。')
  if (v.reporting === 'unavailable') return ui('等待采集器恢复上报。请检查设备上的 ') + v.mode + ui(' 进程和上报通路，VPN 状态未知。')
  if (v.stale) return ui('当前采样已过期。等待新快照后再判断节点状态。')
  if (v.diagnosis.state === 'check_clock') return ui('采样时间超前，请核对采集端与服务器的时钟。')
  if (!v.fresh || v.diagnosis.state !== 'observed') return ui('等待当前采集器的第一份有效快照。')
  return ui('本次快照没有触发密钥过期规则。其他网络问题仍需结合链路历史判断。')
})
</script>

<template>
  <div class="diagnosis">
    <div class="findings">
    <LinkFindings v-if="full" :snapshot="snapshot" :view="view"/>
    <section class="panel">
      <div class="panel-head">
        <h2><ClipboardList/>{{ full ? ui('密钥检查') : ui('当前发现') }} <span v-if="view.diagnosis?.state === 'observed' && view.fresh">{{ view.findings.length }}</span></h2>
        <span class="caption">{{ view.diagnosis?.version }}</span>
      </div>
      <p class="exam-source">{{ view.collectorName }} {{ ui('· 采样于') }} {{ timeText(view.c?.sampled_at, true) }}</p>
      <div v-if="view.findings.length" class="diagnostic-list">
        <article v-for="item in view.findings" :key="item.target">
          <KeyRound/>
          <div>
            <a class="text-link" :href="'#nodes/' + item.target">{{ nodes.get(item.target)?.name }}<ArrowUpRight/></a>
            <span v-if="item.monitor" class="caption">{{ nodes.get(item.target)?.link?.traffic_purpose === 'mixed' ? ui('混合链路') : nodes.get(item.target)?.link?.host_receiver ? ui('宿主机链路') : ui('监控链路') }}</span>
            <h3>{{ ui('节点密钥已过期') }}</h3>
            <p>{{ ui('请在该设备上核对登录状态，仍需使用时重新认证。当前证据无法判断网络可达性。') }}</p>
            <details><summary>{{ ui('R15 · 置信度高 · 查看依据') }}</summary>
              <p>{{ timeText(item.start, true) }} {{ ui('的 Tailscale 状态明确标记密钥过期。') }}</p>
              <p>{{ ui('采集节点') }} {{ item.source }} {{ ui('· 受影响节点') }} {{ item.target }} {{ ui('· 有效至') }} {{ timeText(item.until, true) }}</p>
            </details>
          </div>
        </article>
      </div>
      <p v-else class="exam-empty">{{ state }}</p>
    </section>
    </div>
    <aside>
      <section class="panel">
        <h2><Waypoints/>{{ ui('排查链路切换') }}</h2>
        <p>{{ ui('打开某个方向的路径历史。窗口内至少两次从直连切换到中继时，R02 会列出时间和依据。') }}</p>
        <a class="text-link" href="#matrix">{{ ui('选择链路') }}<ArrowUpRight/></a>
      </section>
      <section class="panel">
        <h2><ScanLine/>{{ ui('观测范围') }}</h2>
        <p>{{ view.mode }} {{ ui('被动读取本机状态。采集器失联、对端离线与密钥过期分别判断。') }}</p>
        <p>{{ ui('本页不会发起探测。查看链路详情可以核对已有的时延、质量和路径样本。') }}</p>
      </section>
    </aside>
  </div>
</template>

<style scoped>
.diagnosis .panel { padding: var(--pad) }
.diagnosis .panel-head { padding: 0 }
.diagnosis h2 { display: flex; align-items: center; gap: 9px }
.diagnosis h2 > svg { color: var(--green); width: 19px; height: 19px }
.diagnosis h2 span { font-size: 13px; color: #805018; background: #fff3dc; border-radius: 8px; padding: 1px 8px }
.diagnosis { display: grid; grid-template-columns: minmax(0, 1.9fr) minmax(255px, 1fr); align-items: start; gap: var(--gap); overflow-wrap: anywhere }
aside, .findings { display: grid; gap: var(--gap); min-width: 0; grid-template-columns: minmax(0, 1fr) }
aside p, .exam-source, details p { color: var(--muted); font-size: 13px }
aside p { margin-top: 12px }
aside a { margin-top: 15px }
.exam-source { margin: 6px 0 18px }
article { display: flex; gap: 15px; padding: 20px 0; border-top: 1px solid var(--line) }
article:last-child { padding-bottom: 3px }
article > svg { color: #975016; padding: 9px; width: 37px; height: 37px; background: #fff3dc; border-radius: 12px; flex-shrink: 0 }
article > div { min-width: 0 }
article a { max-width: 100% }
h3 { font-size: 16px; margin: 6px 0 }
summary { font-size: 13px; color: var(--muted); cursor: pointer; margin-top: 12px }
details p { margin-top: 5px }
.exam-empty { background: var(--soft); padding: 16px; border-radius: 10px }
@media (max-width: 830px) { .diagnosis { grid-template-columns: minmax(0, 1fr) } }
</style>
