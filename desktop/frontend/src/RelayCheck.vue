<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ArrowLeftRight, Check, ChevronDown, Clock3, CircleAlert, LoaderCircle, Play, ShieldCheck, X } from '@lucide/vue'
import { metric, refID, spread, statusLabel } from '../../../ui/relaySurvey'
import { requestSurvey, type SurveyAction, type SurveyPanel } from './survey'

const props = defineProps<{ panel: SurveyPanel; busy: boolean; checking: boolean; canceling: boolean; notice: string }>()
const emit = defineEmits<{ start: [action: SurveyAction]; cancel: [] }>()
const first = ref(props.panel.last?.[0] ?? '')
const second = ref(props.panel.last?.[1] ?? '')
const pair = ref(false)
const code = ref('')
const badCode = ref(false)
const choices = computed(() => props.panel.devices.filter(d => d.key !== first.value))
const action = computed(() => requestSurvey(props.panel, first.value, second.value, pair.value, code.value))
const result = computed(() => {
  const p = props.panel
  if (!p.last || props.checking || p.last[0] !== first.value || (p.last[1] ?? '') !== second.value) return
  return p.result
})
const sites = computed(() => result.value?.sites.map((site, i) => ({
  ...site, name: props.panel.devices.find(d => d.key === props.panel.last?.[i])?.name,
  count: site.verified_rounds_ns.length + site.below_clock_resolution,
})))
const time = (ms: number) => new Date(ms).toLocaleTimeString('zh-CN', { hour12: false })
function clearCode() {
  code.value = ''
  badCode.value = false
}
function accept(value: string) {
  const v = value.trim()
  badCode.value = !!v && !refID(v)
  code.value = badCode.value ? '' : v
}
function edit(e: Event) {
  const field = e.currentTarget as HTMLInputElement
  if (!/^[0-9a-f]{0,32}$/.test(field.value)) {
    field.value = ''
    code.value = ''
    badCode.value = true
    return
  }
  code.value = field.value
  badCode.value = false
}
function start() {
  if (props.busy || !action.value) return
  const cmd = action.value
  pair.value = false
  clearCode()
  emit('start', cmd)
}
watch(first, () => {
  if (!first.value || second.value === first.value) second.value = ''
})
watch(pair, clearCode)
watch(() => props.panel.devices, list => {
  if (first.value && !list.some(d => d.key === first.value) || second.value && !list.some(d => d.key === second.value)) {
    first.value = ''
    second.value = ''
    pair.value = false
    clearCode()
  }
})
</script>

<template>
  <section aria-labelledby="relay-check-title" class="relay-check">
    <div class="survey-head">
      <h3 id="relay-check-title"><ArrowLeftRight/>私有中继测量</h3>
      <span><ShieldCheck/>仅本机 · 不切换路径</span>
    </div>
    <p>从在线设备中选择已部署 Observer DERP 的站点。可同时测两台，不能选择监控接收端。</p>
    <div class="selectors">
      <label>候选一
        <select v-model="first" :disabled="busy">
          <option value="">请选择设备</option>
          <option v-for="d in panel.devices" :key="d.key" :value="d.key">{{ d.name }}</option>
        </select>
      </label>
      <label>候选二 <small>可选</small>
        <select v-model="second" :disabled="busy || !first || !choices.length">
          <option value="">仅测第一台</option>
          <option v-for="d in choices" :key="d.key" :value="d.key">{{ d.name }}</option>
        </select>
      </label>
      <button v-if="checking" type="button" :disabled="canceling" @click="emit('cancel')">
        <X/>{{ canceling ? '正在取消' : '取消测量' }}
      </button>
      <button v-else type="button" class="primary" :disabled="busy || !action" @click="start"><Play/>开始测量</button>
    </div>
    <label class="pairing"><input type="checkbox" v-model="pair" :disabled="busy"/>为双端对照生成记录</label>
    <div v-if="pair" class="code">
      <label for="survey-code">本轮对照码</label>
      <input id="survey-code" :value="code" :disabled="busy" type="text" spellcheck="false" autocomplete="off"
        placeholder="粘贴 32 位小写十六进制码" :aria-invalid="badCode || (!!code && !refID(code))"
        @input="edit" @paste.prevent="accept($event.clipboardData?.getData('text/plain') ?? '')" @drop.prevent/>
      <small v-if="badCode || (code && !refID(code))" role="alert">对照码无效。不要在这里填写密钥或登录链接。</small>
      <small>在服务端「私有中继 → 双端中继对比」生成对照码。两端使用同一个码，在 5 分钟内测相同站点。此码只用一轮。</small>
    </div>
    <p class="minor">每站最多 3 轮，同站冷却 5 分钟，与其他测量共用每小时 12 组额度。可能维持 NAT 或改变物理路径。</p>
    <p v-if="checking || notice" role="status" class="status">
      <LoaderCircle v-if="checking" class="spin"/><CircleAlert v-else/>
      {{ checking ? (canceling ? '正在结束测量…' : '等待本机确认或中继回应…') : notice }}
    </p>
    <div v-if="result" role="group" aria-label="中继测量结果" class="out">
      <div class="survey-head">
        <strong>单机往返</strong>
        <span><Clock3/>{{ time(result.started_ms) }} 至 {{ time(result.ended_ms) }}</span>
      </div>
      <div class="sites">
        <div v-for="s in sites" :key="s.position" class="site" :class="{ complete: s.outcome === 'complete' }">
          <div class="survey-head">
            <bdi>{{ s.name }}</bdi>
            <span><Check v-if="s.outcome === 'complete'"/><CircleAlert v-else/>{{ statusLabel[s.outcome] }}</span>
          </div>
          <p>已核实 {{ s.count }}/3 轮 · 已发起 {{ s.rounds_started }}/3 轮</p>
          <b>{{ s.verified_rounds_ns.map(metric).join(' · ') || '暂无可用计时' }}</b>
          <small v-if="s.below_clock_resolution">低于计时精度 × {{ s.below_clock_resolution }}</small>
          <small v-if="s.verified_rounds_ns.length >= 2">最长与最短相差 {{ spread(s) }}</small>
          <small v-if="!s.rounds_started">尚未进入收发。请核对中继服务、访问权限和端口。</small>
          <small v-else-if="s.outcome === 'timeout'">有一轮未及时完成，不计作业务丢包。</small>
        </div>
      </div>
      <p class="minor">单机结果保留 5 分钟，不能推断两端的实际业务延迟或丢包率。</p>
      <details v-if="panel.comparison" class="share">
        <summary>查看双端对照记录<ChevronDown/></summary>
        <p>仅在本轮可关联设备。手动复制到服务端「双端中继对比」，无须发送给其他人。</p>
        <textarea aria-label="本轮对照记录" readonly :value="panel.comparison" rows="4" spellcheck="false"
          @focus="($event.target as HTMLTextAreaElement).select()"></textarea>
      </details>
      <details>
        <summary>测量方法与限制<ChevronDown/></summary>
        <p>每站通过系统隧道建立两条 TCP 33433 连接，每轮双向各传 1024 字节。计时不含首次连接和握手，可能含排队和重传。监控流量总数可能包含测试字节。</p>
        <p>记录仅在主动选择双端对照后生成。不会自动上报或写入诊断摘要。</p>
      </details>
    </div>
  </section>
</template>

<style scoped>
.relay-check { grid-column:1 / -1; min-width:0; container-type:inline-size }
.survey-head,.survey-head span,.pairing,.status { display:flex; align-items:center; gap:7px; flex-wrap:wrap }
.survey-head { justify-content:space-between; gap:5px 12px; margin-bottom:8px }
.survey-head span,small,.minor,.out p { font-size:12px; color:var(--muted); font-weight:400 }
.survey-head svg { color:var(--teal); width:15px }
label { font-size:13px; min-width:0; font-weight:600 }
.selectors { display:grid; grid-template-columns:repeat(2,minmax(0,1fr)) auto; align-items:end; gap:10px; margin:16px 0 12px }
select,.code input,textarea { display:block; width:100%; min-width:0; max-width:100%; height:38px; font:inherit; font-weight:400; color:inherit; background:var(--paper); border:1px solid #b6c7cc; border-radius:9px; padding:0 9px; margin-top:6px }
.pairing { cursor:pointer; width:fit-content }
.pairing input { margin:0; width:16px; height:16px; accent-color:var(--teal) }
.code { margin-top:10px; border-radius:10px; padding:12px; background:#f3f7f7 }
.code input { max-width:375px; font:13px Consolas,monospace }
.code small,.site small { display:block; margin-top:5px }
.code small[role="alert"] { color:var(--amber) }
.minor { margin-top:7px }
.status { margin-top:12px; background:#eff6fa; color:#264c68; border-radius:9px; padding:10px 13px }
.out { margin-top:16px; border-top:1px solid var(--stroke); padding-top:15px }
.sites { display:grid; grid-template-columns:repeat(auto-fit,minmax(min(264px,100%),1fr)); gap:10px }
.site { min-width:0; border-radius:11px; border:1px solid #ebdfc6; padding:14px; background:#fffbf3; color:#814811 }
.site.complete { color:var(--teal); background:#f2faf8; border-color:#cce7df }
.site bdi,.site b { font-size:15px; overflow-wrap:anywhere; min-width:0; font-weight:600 }
.site b { display:block; margin-top:8px; font-variant-numeric:tabular-nums }
.site span,.site span svg { color:inherit }
details { padding:0; margin:11px 0 0; background:none; border:0 }
summary { font-size:13px; color:var(--teal); font-weight:600; padding:0 }
summary svg { width:14px; vertical-align:middle; margin-left:4px }
details[open] svg { transform:rotate(180deg) }
details p { margin-top:6px }
textarea { height:auto; padding:10px; font:12px/1.6 Consolas,monospace; resize:vertical; user-select:text; overflow-wrap:anywhere }
@container (max-width:560px) {
  .selectors { grid-template-columns:1fr 1fr }
  .selectors button { grid-column:1 / -1 }
}
@container (max-width:400px) {
  .selectors { grid-template-columns:minmax(0,1fr) }
}
</style>
