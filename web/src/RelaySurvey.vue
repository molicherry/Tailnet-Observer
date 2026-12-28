<script setup lang="ts">
import { computed, ref } from 'vue'
import { ArrowLeftRight, ChartNoAxesCombined, ChevronDown, Download, X } from '@lucide/vue'
import { display } from './preferences'
import { ui } from './locale'
import { parseSurvey, matchSurvey, metric, newPairCode, spread, statusLabel } from './relaySurvey'

const expanded = ref(false)
const code = ref('')
const unavailable = ref(false)
const inputs = ref([parseSurvey(''), parseSurvey('')])
const invalid = ref([false, false])
const result = computed(() => matchSurvey(inputs.value[0], inputs.value[1]))
const command = computed(() =>
  'sudo /opt/observer-full/bin/tailnet-observer survey --confirm --pair=' + code.value + ' RELAY_IPV4')
const download = computed(() => 'data:text/plain;charset=utf-8,' + encodeURIComponent(command.value + '\n'))
const stamp = (at: number) => new Date(at).toLocaleString(display.locale === 'en' ? 'en-GB' : 'zh-CN', {
  year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', second: '2-digit', fractionalSecondDigits: 3, hour12: false,
})
function generate() {
  code.value = newPairCode()
  unavailable.value = !code.value
}
function input(text: string, i: number) {
  inputs.value[i] = parseSurvey(text)
  invalid.value[i] = !inputs.value[i] && text !== ''
}
function onInput(e: Event, i: number) {
  const el = e.target as HTMLTextAreaElement
  input(el.value, i)
  el.value = ''
}
function clear() {
  code.value = ''
  unavailable.value = false
  input('', 0)
  input('', 1)
}
</script>

<template>
  <section class="survey">
    <button type="button" class="survey-toggle" :aria-expanded="expanded" aria-controls="survey-pane" @click="expanded = !expanded">
      <span class="survey-icon"><ChartNoAxesCombined :size="19"/></span>
      <span><strong>{{ ui('双端中继对比') }}</strong><small>{{ ui('在浏览器内对比 Windows 或 Linux Full 的两份转发记录') }}</small></span>
      <ChevronDown :size="18" :class="{ flip: expanded }"/>
    </button>
    <div v-if="expanded" id="survey-pane">
      <div class="survey-setup">
        <p>{{ ui('只使用本轮测量工具的输出。打开此页不会发起探测。粘贴内容只在本页使用，离开后清除。') }}</p>
        <button v-if="!code && !inputs.some(Boolean)" class="outline" type="button" @click="generate">{{ ui('生成本轮指令') }}</button>
        <button v-else type="button" class="outline" @click="clear">{{ ui('清空本轮') }}</button>
      </div>
      <p v-if="unavailable" role="alert" class="survey-error">{{ ui('浏览器无法生成随机码。仍可对比已有记录。') }}</p>
      <div v-if="code" class="survey-instruction">
        <p>{{ ui('两端用同一个对照码，在 5 分钟内分别测量相同的一到两个站点。') }}</p>
        <div class="survey-guides">
          <div>
            <strong>Windows Full</strong>
            <p>{{ ui('在「诊断与版本 → 私有中继测量」选择站点，勾选双端对照，填入下方对照码。') }}</p>
            <textarea :value="code" :aria-label="ui('本轮对照码')" readonly rows="2" spellcheck="false" @focus="($event.target as HTMLTextAreaElement).select()"></textarea>
          </div>
          <div>
            <strong>Linux Full</strong>
            <p>{{ ui('核对并替换 RELAY_IPV4，第二站地址用空格分隔。以管理员身份运行，按 Ctrl+C 取消。') }}</p>
            <textarea :value="command" :aria-label="ui('本机测量指令')" readonly rows="3" spellcheck="false" @focus="($event.target as HTMLTextAreaElement).select()"></textarea>
          </div>
        </div>
        <div class="survey-setup">
          <small>{{ ui('每站最多 3 轮。会占用本机探测额度，可能影响 NAT。对照码只用一次。') }}</small>
          <a :href="download" download="observer-survey.txt" title="Linux Full"><Download :size="15"/>{{ ui('下载指令') }}</a>
        </div>
      </div>
      <div class="survey-sides">
        <div v-for="(item, i) in inputs" :key="i" class="survey-side">
          <header><b>{{ ui('设备') }} {{ i === 0 ? 'A' : 'B' }}</b>
            <time v-if="item">{{ stamp(item.observation.started_ms) }} – {{ stamp(item.observation.ended_ms) }}</time>
            <button v-if="item" type="button" class="survey-clear" :aria-label="ui('清除记录') + (i === 0 ? ' A' : ' B')" @click="input('', i)"><X :size="16"/></button>
          </header>
          <template v-if="!item">
            <textarea :aria-label="ui('粘贴对照记录') + (i === 0 ? ' A' : ' B')" rows="3"
              :placeholder="ui('粘贴客户端生成的单行 JSON。请勿粘贴日志或密钥。')" :aria-invalid="invalid[i]"
              autocomplete="off" autocorrect="off" autocapitalize="off" spellcheck="false"
              @input="onInput($event, i)" @paste.prevent="input($event.clipboardData?.getData('text/plain') || '', i)" @drop.prevent></textarea>
            <p v-if="invalid[i]" class="survey-error" role="alert">{{ ui('格式或数据不符。请重新复制完整的对照记录。') }}</p>
          </template>
          <div v-for="s in item?.observation.sites" :key="s.position" class="survey-result">
            <div><strong>{{ ui('候选') }} {{ s.position }}</strong><span>{{ ui(statusLabel[s.outcome]) }}</span></div>
            <small>{{ ui('已核实轮数') }} {{ s.verified_rounds_ns.length + s.below_clock_resolution }}/3 · {{ ui('已发起') }} {{ s.rounds_started }}/3</small>
            <b>{{ s.verified_rounds_ns.map(metric).join(' · ') || '—' }}</b>
            <small>{{ ui('单机往返极差') }} {{ spread(s) }} <template v-if="s.below_clock_resolution">· {{ ui('低于计时精度') }} × {{ s.below_clock_resolution }}</template></small>
          </div>
        </div>
      </div>
      <div aria-live="polite">
        <p v-if="result.warning" class="survey-error">{{ ui(result.warning) }}</p>
        <div v-else-if="result.pairs.length" class="survey-final">
          <div v-for="pair in result.pairs" :key="pair.a" class="survey-pair">
            <span>A · {{ ui('候选') }} {{ pair.a }} <ArrowLeftRight :size="15"/> B · {{ ui('候选') }} {{ pair.b }}</span>
            <strong>{{ pair.estimate === null ? ui('样本不足') : ui('估算往返') + ' ' + metric(pair.estimate) }}</strong>
            <article v-if="pair.timeout" class="site-clue">
              <header><b>{{ ui('两端在同一候选上超时') }}</b><small>R11 · survey-1 · {{ ui('置信度低') }}</small></header>
              <p>{{ pair.timeout.stage === 'setup' ? ui('两端都未进入首轮，超时发生在建连或本机核验阶段。') : ui('两端都已发起首轮，转发或结果核验超时，没有核实成功的轮次。') }}</p>
              <p>{{ pair.timeout.control ? ui('同轮另一个候选在两端均完成 3 轮。建议先核对当前候选的成员授权、验证服务与两侧到站点的线路。') : ui('缺少两端都完成的对照站点，双方共用的网络、授权和验证服务也可能有影响。') }}</p>
            </article>
          </div>
          <small v-if="result.pairs.some(p => p.timeout)">{{ ui('仅限这两份记录。请校对设备时钟。任务时段有重叠，不能证明同一时刻中继故障或业务丢包。') }}</small>
          <p>{{ ui('每轮包含同机两次相反方向的转发。两端各有 3 个有效用时才将两端中位数相加后除以二。估算假设路径对称，未计入排队和重传差异。') }}</p>
        </div>
        <p v-else-if="inputs.some(Boolean)">{{ ui('仅有单端样本，无法估算双端往返。') }}</p>
      </div>
      <small>{{ ui('记录由用户提供，未验证来源或时钟。不能据此判断业务延迟、丢包率或实际选路。') }}</small>
    </div>
  </section>
</template>

<style scoped>
.survey { border: 1px solid var(--line); border-radius: var(--radius); background: var(--surface); min-width: 0; overflow-wrap: anywhere; font-size: 14px }
.survey-toggle, .survey-clear { display: flex; align-items: center; justify-content: center; gap: 12px; text-align: left; color: var(--ink); border: 0; background: none; cursor: pointer; font: inherit }
.survey-toggle { width: 100%; padding: var(--pad) }
.survey-toggle strong { display: block; font-size: 17px; letter-spacing: -.35px }
.survey-toggle svg { flex: none; color: var(--accent) }
.survey-toggle > svg { margin-left: auto }
.survey-icon { display: grid; place-items: center; background: var(--soft); border-radius: 11px; width: 38px; height: 38px; flex: none }
.survey-toggle:hover strong, .survey-clear:hover, a { color: var(--accent) }
.flip { transform: rotate(180deg) }
#survey-pane, .survey-side, .survey-final, .survey-result, .survey-instruction { display: grid; gap: 12px; min-width: 0 }
#survey-pane { padding: 0 var(--pad) var(--pad); gap: 16px }
.survey-guides > div { display: grid; grid-template-rows:auto 1fr auto; gap:7px; min-width:0 }
.survey-guides p { font-size:13px }
.survey-guides textarea { min-height:5.5em }
.survey-guides, .survey-sides { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(315px, 100%), 1fr)); gap: 12px }
.survey-side, .survey-instruction, .survey-final { border: 1px solid var(--line); border-radius: 14px; background: var(--soft); padding: 14px; align-content: start }
.survey-result { border-top: 1px solid var(--line); padding-top: 10px; gap: 4px }
.survey-result span { font-size: 12px; color: var(--muted) }
.survey-result b, .survey-final strong { color: var(--accent) }
header, .survey-final > div, .survey-result > div, .survey-setup, a, .survey-final span { display: flex; align-items: center; flex-wrap: wrap; gap: 6px 10px; justify-content: space-between }
.survey-clear { padding: 5px; margin-left: auto }
.survey-setup > :first-child { flex: 1 1 255px }
textarea { resize: vertical; width: 100%; min-width: 0; color: var(--ink); background: var(--surface); padding: 10px; border: 1px solid var(--line); border-radius: 9px; font: inherit; line-height: 1.5; overflow-wrap: anywhere }
textarea[readonly] { font-family: ui-monospace, monospace; font-size: 13px; min-height: 64px; field-sizing: content; word-break: break-all }
@media (max-width: 480px) { textarea[readonly] { min-height: 152px } }
.survey p, .survey small, .survey time { color: var(--muted); font-size: 13px; line-height: 1.6 }
.survey small { display: block; font-size: 12px }
.survey .survey-error { color: var(--warn) }
.survey-final { background: var(--faint) }
.survey-side time { flex: 1 1 14em; min-width: 0; font-variant-numeric: tabular-nums }
.site-clue { flex: 1 0 100%; min-width: 0; padding: 11px 14px; background: var(--surface); border-inline-start: 3px solid var(--warn); border-radius: 6px }
.site-clue header { color: var(--warn) }
.site-clue p { margin: 4px 0 0; color: var(--ink) }
.site-clue small { color: var(--warn) }
</style>
