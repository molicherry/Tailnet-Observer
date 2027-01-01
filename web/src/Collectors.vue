<script setup lang="ts">
import { ui } from './locale'
import { computed, ref } from 'vue'
import { ArrowRight, Check, Clock3, Download, Monitor, Plus, Radio, ShieldCheck, X } from '@lucide/vue'
import { age, clientVersion, current, deliveryEvidence, modeName, samplingPeriod, sourceState, timeText, type Source, type View } from './model'
import { observerVersion } from '../../ui/observer'
import ReportDelivery from './ReportDelivery.vue'
import { activeGrant, joinCommand, replacementFor, type Replacement } from './collectors'
import type { Decision } from './api'

const props = defineProps<{ view: View; busy: boolean; message: string }>()
const emit = defineEmits<{ unauthorized: []; dismiss: []; choose: [source: Source]; decide: [action: Decision, agent: string, previous?: Replacement] }>()
const platform = ref<'windows' | 'linux' | 'linux-full' | 'windows-full' | 'embedded'>('windows')
const windows = computed(() => platform.value === 'windows' || platform.value === 'windows-full')
const full = computed(() => platform.value === 'linux-full' || platform.value === 'windows-full')
const confirmID = ref('')
const guide = ref(false)
const showShell = ref(false)
const rebind = ref(false)
const switching = computed(() => rebind.value && platform.value !== 'embedded')
const roster = computed(() => props.view.roster)
const sources = computed(() => roster.value?.sources ?? [])
const requests = computed(() => props.view.pending.map(item => {
  const existing = activeGrant(item, sources.value)
  const received = existing && deliveryEvidence(existing, props.view.now)?.received
  return { ...item, existing, received, pair: replacementFor(item, roster.value) }
}))
const names = computed(() => new Map(props.view.nodes.map(n => [n.id, n.name])))
const fresh = computed(() => sources.value.filter(s => s.registered && current(s.fresh_until, props.view.now)).length)
const command = computed(() => platform.value === 'embedded' ? '' : joinCommand(roster.value?.target, windows.value, full.value))
const steps = computed(() => (['stage', 'apply', 'rollback'] as const).map(action => ({
  action,
  command: joinCommand(roster.value?.target, windows.value, full.value, action),
})))
// Use the same canonical private endpoint validation as the CLI export.
// Neither the dashboard's browser URL nor a public origin is a dial target.
const desktop = computed(() => {
  const t = roster.value?.target
  if (platform.value !== 'windows-full' || !t || !command.value) return
  const pin = t.server_url.startsWith('https://') ? t.server_ip : ''
  return { url: t.server_url, pin, download: t.server_url + '\n' + (pin ? pin + '\n' : '') }
})
function publish(decision: Decision, agent: string, previous?: Replacement) {
  if (decision === 'approve' && !requests.value.some(r => r.agent_id === agent && !r.existing)) return
  confirmID.value = ''
  emit('decide', decision, agent, previous)
}
function review(source: Source) {
  confirmID.value = ''
  const row = document.getElementById('authorized-' + source.agent_id)
  if (!row) return
  const ids = row.querySelector('details')
  if (ids) ids.open = true
  row.focus({ preventScroll: true })
  row.scrollIntoView({ block: 'center' })
}
function minutes(iso: string) {
  return Math.max(1, Math.ceil((Date.parse(iso) - props.view.now) / 60000))
}
</script>

<template>
  <section v-if="!roster" class="panel empty"><Radio/>{{ ui('此服务未启用多采集器接入') }}</section>
  <template v-else>
    <div v-if="message" class="decision-message" role="status"><ShieldCheck/>{{ message }}</div>
    <section class="panel requests" v-if="view.pending.length">
      <div class="panel-head"><h2>{{ ui('待审批 ·') }} {{ view.pending.length }}</h2><span class="caption"><Clock3/>{{ ui('10 分钟有效') }}</span></div>
      <p>{{ ui('请核对采集模式、完整申请 ID 和节点 ID。设备名仅供参考。') }}</p>
      <div class="request-row" :class="{ 'has-replacement': item.pair }" v-for="item in requests" :key="item.agent_id + ':' + (item.existing?.agent_id || '')">
        <div class="source-identity">
          <b>{{ names.get(item.node_id) || item.node_id }}</b>
          <span>{{ modeName(item) }} · {{ modeName(item) === 'Embedded' ? ui('出站选路、分路径计数与底层拨号统计') : modeName(item) === 'Full' ? ui('核心选路与分路径计数') : ui('本机状态与选定路径') }}</span>
          <span>{{ ui('节点 ID') }} <code>{{ item.node_id }}</code></span>
          <span>{{ ui('申请 ID') }} <code>{{ item.agent_id }}</code></span>
          <span class="request-time">{{ ui('约') }} {{ minutes(item.expires_at) }} {{ ui('分钟后失效 ·') }} {{ timeText(item.expires_at) }}</span>
          <div v-if="item.existing && !item.pair" class="grant-conflict">
            <strong>{{ ui('同一节点已有此模式的授权') }}</strong>
            <p>{{ ui('要保留原采集器，请拒绝新申请。确需更换时，先核对并停止旧采集器，再单独撤销旧授权，最后批准本次申请。') }}</p>
            <button class="text-link" @click="review(item.existing)">{{ ui('核对原授权') }}<ArrowRight/></button>
          </div>
        </div>
        <div v-if="item.pair && item.existing" class="grant-conflict replacement">
          <strong>{{ ui('这台设备已有同步授权，要改用新申请吗？') }}</strong>
          <div class="previous-grant">
            <b>{{ item.existing.machine_name || names.get(item.node_id) || item.node_id }}</b>
            <span>{{ modeName(item.existing) }}<template v-if="item.received"> · {{ clientVersion(item.existing, view.now) }}</template></span>
            <span v-if="item.received">{{ ui('最后收到数据') }}　{{ timeText(item.received, true) }}</span>
            <span v-else>{{ ui('暂无可核实的接收时间') }}</span>
          </div>
          <p>{{ ui('原授权 ID') }} <code>{{ item.pair.previous_agent_id }}</code></p>
          <p>{{ ui('替换会立即撤销原授权并保留历史。拒绝新申请会保留原授权。') }}</p>
          <div class="source-actions">
            <button class="outline" :disabled="busy" @click="publish('deny', item.agent_id)">{{ ui('拒绝新申请') }}</button>
            <button class="primary" :disabled="busy" @click="publish('replace', item.agent_id, item.pair)">{{ ui('替换并批准') }}</button>
          </div>
        </div>
        <div v-else class="source-actions">
          <button class="outline" :disabled="busy" @click="publish('deny', item.agent_id)">{{ ui('拒绝') }}</button>
          <button class="primary" :disabled="busy || !!item.existing" @click="publish('approve', item.agent_id)"><Check/>{{ ui('批准') }}</button>
        </div>
      </div>
    </section>
    <section class="panel enroll">
      <div class="enroll-intro">
        <span class="icon-tile large"><Radio/></span>
        <div><h2>{{ ui('接入设备') }}</h2><p>{{ ui('在设备上申请监控，在这里核对并批准。') }}</p></div>
        <button class="primary" :aria-expanded="guide" aria-controls="join-guide" @click="guide = !guide">
          <X v-if="guide"/><Plus v-else/>{{ guide ? ui('收起步骤') : ui('添加采集器') }}
        </button>
      </div>
      <div v-if="guide" id="join-guide">
        <p class="hint">{{ ui('Lite 复用已有客户端，Full 读取配套核心，Embedded 随对应出站运行。每个采集器只写入自己的数据。') }}</p>
        <div class="platform" role="group" :aria-label="ui('新设备系统')">
          <button :aria-pressed="platform === 'windows'" @click="platform = 'windows'">Windows</button>
          <button :aria-pressed="platform === 'linux'" @click="platform = 'linux'">Linux</button>
          <button :aria-pressed="platform === 'linux-full'" @click="platform = 'linux-full'">Linux Full</button>
          <button :aria-pressed="platform === 'windows-full'" @click="platform = 'windows-full'">Windows Full</button>
          <button :aria-pressed="platform === 'embedded'" @click="platform = 'embedded'">Embedded</button>
        </div>
        <div v-if="platform !== 'embedded'" class="platform" role="group" :aria-label="ui('接入方式')">
          <button :aria-pressed="!switching" @click="rebind = false">{{ ui('首次接入') }}</button>
          <button :aria-pressed="switching" @click="rebind = true">{{ ui('切换接收端') }}</button>
        </div>
        <ol v-if="platform === 'embedded'">
          <li>{{ ui('确认使用支持 Observer 的 Mihomo 内核，核对已登录的 Tailscale 出站和稳定节点 ID。') }}</li>
          <li>{{ ui('由服务端管理员在服务器本机通过 embedded-issue 签发独立配置。仅将配置交给受信的订阅或本地配置维护方。此页面不接收令牌。') }}</li>
          <li>{{ ui('将 observer 配置放入对应的 Tailscale 出站，核对本页的完整申请 ID 和节点 ID 后批准。重新加载配置并使用该出站后查看上报状态。') }}</li>
        </ol>
        <ol v-else-if="!switching">
          <template v-if="platform === 'windows-full'">
            <li>{{ ui('在开始菜单打开') }} <b>Tailnet Observer Desktop</b>{{ ui('，连接到与服务器相同的 Tailscale 网络。') }}
              <details class="join-help">
                <summary>{{ ui('尚未安装？') }}</summary>
                <p class="hint">{{ ui('用完整安装包按推荐操作继续。全新安装无需预装 Tailscale。已有原版时会检查能否保留节点迁移，切换前请准备备份和独立控制台。') }}</p>
              </details>
            </li>
            <li>{{ ui('进入「监控同步」，点「开启同步」，确认找到的是这台服务器。') }}
              <details class="join-help">
                <summary>{{ ui('用的是旧版客户端？') }}</summary>
                <div class="collection-modes">
                  <p><b>{{ ui('桌面采集') }}</b>{{ ui('点击「启动采集」查找接收端。也可在「配置监控」填写下方地址。隐藏到托盘仍可上报，退出桌面程序会停止。') }}</p>
                  <p><b>{{ ui('开机后台采集') }}</b>{{ ui('需要支持此功能的 Full 核心，并已开启无人值守。先停止桌面采集，再点「开启开机采集」，由本机管理员确认。关掉窗口后仍能上报。') }}</p>
                </div>
              </details>
              <details class="join-help">
                <summary>{{ ui('找不到服务器或需要填写地址？') }}</summary>
                <p>{{ ui('打开「同步设置 → 手动填写服务器地址」。旧版请打开「配置监控」。') }}</p>
                <div v-if="desktop" class="desktop-target">
                  <label>{{ ui('Observer 服务器地址') }}<textarea readonly rows="1" :value="desktop.url"></textarea></label>
                  <label v-if="desktop.pin">{{ ui('HTTPS 的 Tailnet IP') }}<textarea readonly rows="1" :value="desktop.pin"></textarea></label>
                  <a class="text-link" :href="'data:text/plain;charset=utf-8,' + encodeURIComponent(desktop.download)"
                    download="observer-windows-server.txt"><Download/>{{ ui('下载服务器地址') }}</a>
                </div>
                <p v-else class="error">{{ ui('私网地址未通过检查，请核对服务端配置。') }}</p>
              </details>
            </li>
            <li>{{ ui('在客户端点击「查看申请编号」（旧版为「核对申请」）。核对设备和完整编号后，在 10 分钟内批准。如需更换同一设备的授权，核实原授权后点「替换并批准」。') }}</li>
          </template>
          <li v-else-if="full">{{ ui('确认 Linux Full 套件的系统服务已登录同一 Tailnet。使用独立的非 root 账号，在套件的 bin 目录打开终端。下方命令只申请私网上报权限，不能替换或迁移原客户端。') }}</li>
          <li v-else>{{ ui('在新设备上确认已登录同一 Tailnet，并解压可信的运行包。') }}
            {{ windows ? ui('在程序目录打开 PowerShell。') : ui('用独立的非 root 账号，在程序目录打开终端。需有可写的私有主目录和 tailscale0 接口。') }}</li>
        </ol>
        <template v-else>
          <p v-if="platform === 'windows'" class="hint">{{ ui('以下命令只申请上报权限。面板访问需要单独配对。') }}</p>
          <div v-if="platform === 'windows-full' && desktop" class="desktop-target">
            <p>{{ ui('仅在使用客户端时同步的设备，先暂停同步，在「同步设置 → 手动填写服务器地址」填写新地址。旧版请打开「配置监控」。核对并批准申请，新服务器确认注册后自动切换。切回时填原地址，不勾选「重新申请」。') }}</p>
            <label>{{ ui('Observer 服务器地址') }}<textarea readonly rows="1" :value="desktop.url"></textarea></label>
            <label v-if="desktop.pin">{{ ui('HTTPS 的 Tailnet IP') }}<textarea readonly rows="1" :value="desktop.pin"></textarea></label>
            <a class="text-link" :href="'data:text/plain;charset=utf-8,' + encodeURIComponent(desktop.download)"
              download="observer-windows-server.txt"><Download/>{{ ui('下载服务器地址') }}</a>
          </div>
          <p v-if="!command" class="error">{{ ui('目标参数不完整或格式异常，请检查服务端的私网配置。') }}</p>
        </template>
        <button v-if="platform === 'windows-full'" type="button" class="text-link"
          :aria-expanded="showShell" @click="showShell = !showShell">{{ showShell ? ui('收起 PowerShell 步骤') : ui('改用 PowerShell 接入') }}</button>
        <template v-if="switching && command && (platform !== 'windows-full' || showShell)">
          <p class="hint">{{ ui('仅供新版命令行采集器。使用原运行账号和目录，示例目录与实际不同时请替换。服务托管的采集器也要填写原状态目录。') }}</p>
          <ol>
            <li v-for="step in steps" :key="step.action">
              <template v-if="step.action === 'stage'">{{ ui('先申请新授权。旧采集可继续，核对本页的申请 ID 和节点后批准。') }}</template>
              <template v-else-if="step.action === 'apply'">{{ ui('获批后暂停旧采集，确认待切换申请无误再应用。按原方式启动采集并检查首报。') }}</template>
              <template v-else>{{ ui('仅需回退时使用。恢复原服务并暂停采集，确认原授权仍有效后切回，再启动采集。') }}</template>
              <textarea class="command" rows="3" readonly :aria-label="ui('切换命令') + ' ' + step.action" :value="step.command"></textarea>
              <a class="text-link" :href="'data:text/plain;charset=utf-8,' + encodeURIComponent(step.command + '\n')"
                :download="'observer-' + step.action + '-' + platform + '.txt'"><Download/>{{ ui('下载命令文本') }} · {{ step.action }}</a>
            </li>
          </ol>
          <p class="hint">{{ ui('两个目标的授权和待发队列分开保存。检查失败时保留当前选择。更换设备或账号请重新接入。') }}</p>
        </template>
        <ol v-if="!switching && platform !== 'embedded' && (platform !== 'windows-full' || showShell)" :start="platform === 'windows-full' ? 1 : 2">
          <li>
            <template v-if="platform === 'windows-full'">{{ ui('确认桌面和后台服务均未采集，再用当前用户在 Windows Full 安装目录打开 PowerShell。') }}</template>
            {{ ui('运行下方命令，保持窗口打开。命令只包含目标参数，凭据由新设备自行生成。') }}
            <template v-if="command">
              <textarea class="command" rows="4" readonly :aria-label="ui('采集器接入命令')" :value="command"></textarea>
              <a class="text-link" :href="'data:text/plain;charset=utf-8,' + encodeURIComponent(command + '\n')"
                :download="'observer-join-' + platform + '.txt'"><Download/>{{ ui('下载命令文本') }}</a>
            </template>
            <p v-else class="error">{{ ui('目标参数不完整或格式异常，请检查服务端的私网配置。') }}</p>
          </li>
          <li>{{ ui('在本页核对新设备和终端显示的完整申请 ID，10 分钟内批准。首次上报后即可切换视角。') }}</li>
        </ol>
        <p class="hint" v-if="!switching && platform !== 'embedded' && (platform !== 'windows-full' || showShell)">{{ ui('关闭终端会停止前台采集。原配对设备无需再次申请。更换接收端请使用切换步骤。') }}</p>
        <p class="hint" v-if="platform === 'linux-full'">{{ ui('如同机也运行新版 Linux Lite，可在它的 lite-run 命令后加 --match-core 比较同一核心的选路。两个模式需分别批准并使用独立目录，比较时仅走私网。') }}</p>
      </div>
    </section>
    <section class="panel source-list">
      <div class="panel-head">
        <h2>{{ ui('已授权 ·') }} {{ sources.length }}</h2>
        <span class="caption server-version">{{ ui('服务端版本') }} <b>{{ observerVersion(roster?.server_version) || ui('未提供') }}</b></span>
        <span v-if="sources.length" class="caption"><Radio/>{{ ui('新鲜采样') }} · {{ fresh }} / {{ sources.length }}</span>
      </div>
      <p v-if="!sources.length" class="empty">{{ ui('暂无已授权的采集器。') }} {{ ui('新设备提交申请后，可在此页审批。') }}</p>
      <div v-for="s in sources" :key="s.agent_id" :id="'authorized-' + s.agent_id" tabindex="-1" class="source-row">
        <span class="icon-tile blue"><Monitor/></span>
        <div class="source-identity">
          <div><b>{{ s.machine_name || names.get(s.node_id) || s.node_id }}</b>
            <span :class="['badge', modeName(s) !== 'Lite' ? 'green' : 'gray']">{{ modeName(s) }}</span>
            <span v-if="s.local" class="badge green">{{ ui('接收端本机采集') }}</span>
          </div>
          <span class="client-version">{{ ui('客户端版本') }} <b>{{ clientVersion(s, view.now) }}</b></span>
          <details>
            <summary>{{ ui('查看标识') }}</summary>
            <span>Agent ID <code>{{ s.agent_id }}</code></span>
            <span>{{ ui('节点 ID') }} <code>{{ s.node_id }}</code></span>
            <span>{{ ui('实例 ID') }} <code>{{ s.instance_id }}</code></span>
          </details>
        </div>
        <div class="source-last">
          <span :class="['state', { late: s.reporting_until && !current(s.reporting_until, view.now) }]">
            <i :class="{ active: current(s.fresh_until, view.now) }"></i>{{ sourceState(s, view.now) }}
          </span>
          <span class="hint" :title="timeText(s.sampled_at, true)">{{ s.sampled_at ? ui('采样于 ') + age(s.sampled_at, view.now) : ui('暂无采样') }}
            <template v-if="samplingPeriod(s)"> · {{ ui('本次采样周期') }} {{ samplingPeriod(s) }}</template>
          </span>
        </div>
        <div class="source-actions">
          <button class="text-link" :disabled="busy" @click="emit('choose', s)">{{ ui('查看详情') }}<ArrowRight/></button>
          <button v-if="confirmID !== s.agent_id" class="revoke" :disabled="busy" @click="emit('dismiss'); confirmID = s.agent_id">{{ ui('移除') }}</button>
        </div>
        <ReportDelivery :source="s" :now="view.now" @unauthorized="emit('unauthorized')"/>
        <div v-if="confirmID === s.agent_id" class="revoke-confirm">
          <p><strong>{{ ui('移除') }} {{ s.machine_name || names.get(s.node_id) || s.node_id }} · {{ modeName(s) }}?</strong>
            <span v-if="s.machine_name || names.get(s.node_id)">{{ ui('节点 ID') }} <code>{{ s.node_id }}</code></span>
            {{ ui('仅撤销这项上报授权。保留历史数据，不影响 VPN、面板登录或其他采集器。') }}</p>
          <button class="text-link" @click="confirmID = ''">{{ ui('取消') }}</button>
          <button class="outline revoke" :disabled="busy" @click="publish('revoke', s.agent_id)">{{ ui('确认移除') }}</button>
        </div>
      </div>
    </section>
    <p v-if="sources.length" class="hint">{{ ui('各采集模式分别授权和撤销。采集器失联仅表示未收到上报，设备的 VPN 状态需查看节点列表。') }}</p>
  </template>
</template>
