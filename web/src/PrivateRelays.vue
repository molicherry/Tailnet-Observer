<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { ArrowDownLeft, ArrowUpRight, Check, CircleAlert, Clock3, LockKeyhole, Network, Server, ShieldCheck } from '@lucide/vue'
import { request, ApiError } from './api'
import { ui } from './locale'
import { display } from './preferences'
import RelayMeter from './RelayMeter.vue'
import RelaySurvey from './RelaySurvey.vue'
import { actions, findMonth, fresh, heartbeat, labels, openPlan, permitted, phases, reportLabel, size, type RelayDraft, type Relays } from './derp'

const props = defineProps<{ value: Relays | null; failed: boolean; csrf: string; now: number; fetched: number }>()
const emit = defineEmits<{ reload: []; unauthorized: [] }>()
const busy = ref(false)
const note = ref('')
const review = ref<RelayDraft | null>(null)
const abort = new AbortController()
onBeforeUnmount(() => abort.abort())
const data = computed(() => props.value?.data)
const rows = computed(() => data.value?.nodes ?? [])
const cards = computed(() => rows.value.map(node => ({ node, month: findMonth(props.value, node) })))
const plans = computed(() => [...(data.value?.plans ?? [])].reverse())
const clock = computed(() => (data.value?.now ?? 0) + Math.max(0, Math.floor((props.now - props.fetched) / 1000)))
const live = computed(() => rows.value.filter(n => !props.failed && n.state === 'running' && fresh(n, clock.value)))
const choose = (item: RelayDraft) => { review.value = item; note.value = '' }
const current = computed(() => {
  const v = review.value
  const n = rows.value.find(r => r.node === v?.node && r.revision === v?.revision)
  return !props.failed && !!v && !!n && permitted(n, v.action, clock.value, plans.value)
})
const stamp = (sec?: number) => sec ? new Date(sec * 1000).toLocaleString(display.locale === 'en' ? 'en-GB' : 'zh-CN', {
  month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', second: '2-digit',
}) : '—'
async function propose() {
  if (!current.value || busy.value || !review.value) return
  busy.value = true
  note.value = ''
  try {
    await request<Relays>('derp', props.csrf, review.value, abort.signal)
    if (abort.signal.aborted) return
    note.value = ui('已提交草案。请在 Manager 主机核对并审批。')
  } catch (e) {
    if (abort.signal.aborted) return
    if (e instanceof ApiError && [401, 403].includes(e.status)) { emit('unauthorized'); return }
    note.value = ui('提交未确认。请先刷新任务记录，避免重复提交。')
  } finally {
    busy.value = false
    review.value = null
    if (!abort.signal.aborted) emit('reload')
  }
}
</script>

<template>
  <section class="relays">
    <div v-if="!value" class="relay-empty" role="status">{{ failed ? ui('无法读取中继状态') : ui('正在读取中继状态') }}</div>
    <div v-else-if="value.status !== 'ready' || !data" class="relay-empty">
      <Network/><h2>{{ ui('尚未连接 Manager') }}</h2>
      <p>{{ ui('请检查本机 Manager 服务和受限套接字。管理连接中断不会停止中继。') }}</p>
    </div>
    <template v-else>
      <div class="relay-summary">
        <div class="relay-shield"><LockKeyhole/></div>
        <div><h2>{{ ui('仅限本 Tailnet') }}</h2>
          <p>{{ ui('每条连接都核验来源设备。由 Full 客户端选择路径，中继管理不会改变选路。') }}</p>
        </div>
        <div class="relay-count"><strong>{{ failed ? '—' : live.length }}</strong> / {{ rows.length }} <span>{{ ui('中继监听中') }}</span></div>
      </div>
      <div v-if="!rows.length" class="relay-empty"><Network/><h2>{{ ui('等待首份节点状态') }}</h2><p>{{ ui('Manager 已连接。请确认 Runner 已配对且能读取本机中继。') }}</p></div>
      <div v-else class="relay-grid">
        <article class="relay-node" v-for="{ node: n, month } in cards" :key="n.node + n.revision">
          <header><Server/><h2>{{ n.node }}</h2>
            <span class="relay-state" :class="{ good: live.includes(n) }">{{ failed ? ui('上次记录') : ui(reportLabel(n, clock)) }}</span>
          </header>
          <div class="relay-endpoint">{{ n.endpoint || '—' }} <span>{{ n.version }}</span></div>
          <div v-if="!heartbeat(n, clock)" class="relay-warn">{{ ui('无法确认当前服务是否可用。下方是最后一次报告。') }}</div>
          <div v-else-if="n.state === 'unavailable'" class="relay-warn">{{ ui('Runner 可达。请检查中继进程、入网状态和本机套接字。') }}</div>
          <div v-else-if="!fresh(n, clock)" class="relay-warn">{{ ui('已收到心跳，正在等待新的中继检查结果。若持续出现，请核对两端时钟。') }}</div>
          <div v-else-if="n.state === 'unverified'" class="relay-warn">{{ ui('无法核对本机所属网络，已停止接收连接。') }}</div>
          <div v-else-if="n.state === 'conflict'" class="relay-warn">{{ ui('请核对内网地址、接口绑定和端口占用。') }}</div>
          <dl class="relay-stats">
            <div><dt><Network/>{{ ui(live.includes(n) ? '当前会话' : '上次会话数') }}</dt><dd>{{ n.counters?.clients ?? '—' }}</dd></div>
            <div><dt><ArrowDownLeft/>{{ ui('中继接收') }}</dt><dd>{{ size(n.counters?.received_bytes) }}</dd></div>
            <div><dt><ArrowUpRight/>{{ ui('中继转发') }}</dt><dd>{{ size(n.counters?.sent_bytes) }}</dd></div>
          </dl>
          <dl class="relay-info">
            <div><dt>{{ ui('接收 / 转发包数') }}</dt><dd>{{ n.counters?.received_packets ?? '—' }} / {{ n.counters?.sent_packets ?? '—' }}</dd></div>
            <div><dt>{{ ui('拒绝的会话') }}</dt><dd>{{ n.counters?.denied ?? '—' }}</dd></div>
            <div><dt>{{ ui('本轮统计开始') }}</dt><dd>{{ stamp(n.since) }}</dd></div>
            <div><dt>{{ ui('最近心跳') }}</dt><dd>{{ stamp(n.seen) }}</dd></div>
            <div><dt>{{ ui('最近检查') }}</dt><dd>{{ stamp(n.checked) }}</dd></div>
          </dl>
          <RelayMeter v-if="month" :month="month" :clock="clock" :csrf="csrf"
            :stale="failed || !live.includes(n)" :editable="!openPlan(plans, n.node)"
            @reload="emit('reload')" @unauthorized="emit('unauthorized')"/>
          <p v-else class="relay-small">{{ value.usage ? ui('等待本期首份读数') : ui('本期用量暂不可读') }}</p>
          <div v-if="openPlan(plans, n.node)" class="relay-plan"><Clock3/>{{ ui(phases[openPlan(plans, n.node)!.phase]) }}</div>
          <div v-else class="relay-actions">
            <template v-for="action in actions" :key="action">
              <button v-if="permitted(n, action, clock, plans)" class="outline" :disabled="busy || failed"
                @click="choose({ node: n.node, revision: n.revision, action })">{{ ui(labels[action]) }}</button>
            </template>
          </div>
        </article>
      </div>
      <p class="relay-small">{{ ui('进程计数从本次监听开始，周期用量单独累计。中继流量含选路探测。网卡流量和供应商账单未知，没有对端证据时无法评价收益。') }}</p>
      <RelaySurvey/>
      <section class="relay-log">
        <h2><ShieldCheck/>{{ ui('操作申请') }}</h2>
        <p>{{ ui('这里仅提交申请。管理员在独立 Manager 上核对目标和摘要，启停后还需在期限内确认。') }}</p>
        <div role="status" v-if="note" class="relay-plan">{{ note }}</div>
        <form v-if="review" class="relay-review" @submit.prevent="propose">
          <strong>{{ review.node }} · {{ ui(labels[review.action]) }}</strong>
          <span v-if="!current">{{ ui('状态已变化，请重新选择。') }}</span>
          <span v-else-if="review.action === 'stop'" class="relay-warn"><CircleAlert/>{{ ui('获批执行时将断开此中继上的会话。') }}</span>
          <button class="outline" type="button" :disabled="busy" @click="review = null">{{ ui('取消') }}</button>
          <button class="primary" :disabled="!current || busy"><Check/>{{ ui('提交申请') }}</button>
        </form>
        <p v-if="!plans.length && !review" class="relay-small">{{ ui('尚无操作申请') }}</p>
        <details v-for="p in plans" :key="p.id">
          <summary><span>{{ p.node }} · {{ ui(labels[p.action]) }}</span><time>{{ stamp(p.issued) }}</time><b>{{ ui(phases[p.phase]) }}</b></summary>
          <dl class="relay-info">
            <div><dt>{{ ui('申请 ID') }}</dt><dd><code>{{ p.id }}</code></dd></div>
            <div><dt>{{ ui('计划摘要') }}</dt><dd><code>{{ p.digest }}</code></dd></div>
            <div><dt>{{ ui('配置摘要') }}</dt><dd><code>{{ p.revision }}</code></dd></div>
            <div><dt>{{ p.deadline ? ui('确认截止') : ui('审批截止') }}</dt><dd>{{ stamp(p.deadline || p.expires) }}</dd></div>
          </dl>
        </details>
      </section>
    </template>
  </section>
</template>

<style scoped src="./relays.css"></style>
