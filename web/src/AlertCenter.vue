<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ArrowUpRight, Bell, BellOff, Check, CheckCheck, ChevronDown, CircleHelp, Clock3, Filter, History, Info, Radio, Search, SlidersHorizontal } from '@lucide/vue'
import { ApiError, request } from './api'
import { alertLink, bucket, confidence, explanation, reading, related, status, words as t, type AlertView, type Bucket, type Decision, type Incident, type Policy } from './alerts'
import { display } from './preferences'

const props=defineProps<{ data: AlertView | null; csrf: string; now: number; failed: boolean }>()
const emit=defineEmits<{ reload: []; unauthorized: [] }>()
const tab=ref<Bucket>('attention')
const configuring=ref(false)
const keyword=ref('')
const category=ref('all')
const busy=ref(false)
const notice=ref('')
const draft=ref<Policy>()
const revision=ref(0)
const expanded=ref('')
const visible=ref(25)
const approval=ref<HTMLDialogElement>()
const fingerprint=ref('')
const tabs=computed(()=>[
  {key:'attention',label:t('待处理','Open'),icon:Bell},
  {key:'handled',label:t('已确认或静默','Acknowledged / muted'),icon:CheckCheck},
  {key:'expired',label:t('证据已过期','Stale evidence'),icon:Clock3},
  {key:'history',label:t('历史记录','History'),icon:History}
] as const)
const rules=computed(()=>[
  {key:'derp_seconds',label:t('直连转中继持续时间','Time on DERP after direct'),min:30,max:90,unit:'s'},
  {key:'rtt_ms',label:t('心跳延迟下限','Minimum heartbeat RTT'),min:100,max:5000,unit:'ms'},
  {key:'loss_percent',label:t('入站估算丢包阈值','Inbound gap threshold'),min:1,max:50,unit:'%'},
  {key:'switch_count',label:t('窗口内路径切换次数','Path changes in a window'),min:3,max:8,unit:t('次','times')}
] as const)
const filtered=computed(()=>{
  const q=keyword.value.trim().toLowerCase()
  return (props.data?.events||[]).filter(e=>{
    const kind=e.rule.startsWith('relay_')?'relay':e.rule==='report_silent'||e.rule==='key_expiry'?'device':'link'
    return (category.value==='all'||category.value===kind)&&[e.name.source,e.name.peer,explanation(e.rule)[0]].some(x=>x?.toLowerCase().includes(q))
  })
})
const rows=computed(()=>filtered.value.filter(e=>bucket(e,props.now)===tab.value).sort((a,b)=>(b.closed||b.opened)-(a.closed||a.opened)))
const associations=computed(()=>{
  const selected=rows.value.find(e=>e.id===expanded.value)
  return selected&&props.data ? related(selected,props.data.events,props.now):[]
})
const count=(k:Bucket)=>filtered.value.filter(e=>bucket(e,props.now)===k).length
const pending=computed(()=>!props.data?.last||props.data.last>props.now||props.now-props.data.last>45000)
const stamp=(v: number)=>new Date(v).toLocaleString(display.locale,{month:'2-digit',day:'2-digit',hour12:false,hour:'2-digit',minute:'2-digit',second:'2-digit'})
const isRelay=(e:Incident)=>e.rule.startsWith('relay_')
const disabled=computed(()=>busy.value||props.failed)
const threshold=(e:Incident)=>{
  const p=e.latest
  if (e.rule==='heartbeat_rtt') return '≥ '+(p.threshold||0)/1000+' ms · > 2 × P95'
  if (e.rule==='path_changes') return '≥ '+p.threshold
  if (e.rule==='sustained_derp') return '≥ '+p.threshold+' s'
  if (e.rule==='key_expiry') return t('提前 7 天提醒','7-day reminder window')
  if (e.rule==='relay_usage') return '70% / 90% / 100%'
  if (e.rule==='inbound_gaps') return '≥ '+p.threshold+'%'
  return ''
}
function edit() {
  const v=props.data
  configuring.value=!configuring.value
  notice.value=''
  if(configuring.value&&v) {
    draft.value={...v.policy,watch:[...v.policy.watch]}
    revision.value=v.revision
  }
}
watch([keyword,category,tab],()=>{visible.value=25;expanded.value=''})
watch(()=>props.data?.delivery.fingerprint,()=>approval.value?.close())
async function send(body:object,success:string){
  if(disabled.value)return
  busy.value=true
  notice.value=''
  try {
    await request<void>('alerts',props.csrf,body)
    notice.value=success
    emit('reload')
    return true
  } catch(e) {
    if (e instanceof ApiError&&(e.status===401||e.status===403))emit('unauthorized')
    else if(e instanceof ApiError&&e.status===409){
      notice.value=t('记录已变化，已请求刷新。请重新核对。','The record changed. Refresh requested. Check again.')
      emit('reload')
    } else notice.value=t('未收到保存回执，请刷新核对。','No confirmation received. Refresh to verify.')
    return false
  } finally {busy.value=false}
}
async function decide(e:Incident,action:Decision) {
  if(await send({action,id:e.id,revision:e.revision},t('已保存处理状态。','Incident updated.')))expanded.value=''
}
async function save(){
  if(!draft.value||revision.value!==props.data?.revision)return
  const allowed=new Set(props.data.sources.map(n=>n.subject))
  const watch=draft.value.watch.filter(x=>allowed.has(x)).sort()
  if(await send({action:'policy',revision:revision.value,policy:{...draft.value,watch}},t('已保存规则，下次评估生效。','Rules saved for the next evaluation.')))configuring.value=false
}
function ask(){
  fingerprint.value=props.data?.delivery.fingerprint||''
  approval.value?.showModal()
}
async function changeHook(enable:boolean){
  if(!props.data||enable&&(fingerprint.value!==props.data.delivery.fingerprint||!fingerprint.value))return
  approval.value?.close()
  const success=await send(enable?{action:'enable_hook',fingerprint:fingerprint.value,revision:props.data.revision}:{action:'disable_hook',revision:props.data.revision},
    enable?t('已启用新事件通知。','Notifications enabled for new events.'):t('已关闭站外通知。','External notifications disabled.'))
  if(success)revision.value++
}
</script>

<template>
  <section class="alarms" v-if="data">
    <div v-if="pending || data.limited" class="notice"><Info/><span>{{ pending?t('尚无近期评估。不能据此判断网络正常。','No recent evaluation. Network health is unknown.'):t('部分证据不可用或达到告警容量，当前结果可能不完整。','Some evidence is missing or capacity has been reached. Results may be incomplete.') }}</span></div>
    <div class="alarm-intro">
      <span><Radio/>{{ t('全网 · 私网管理员','Network · Private admin') }}<small v-if="data.last">{{t('最近评估','Evaluated')}} {{ stamp(data.last) }}</small></span>
      <button class="outline" @click="edit"><SlidersHorizontal/>{{configuring?t('返回告警','Back to alerts'):t('规则与通知','Rules & delivery')}}</button>
    </div>
    <p v-if="notice" role="status" class="alarm-note">{{notice}}</p>
    <template v-if="!configuring">
      <div class="alarm-cards">
        <button v-for="item in tabs" :key="item.key" :aria-pressed="tab===item.key" :class="['panel',item.key]" @click="tab=item.key">
          <span><component :is="item.icon"/>{{item.label}}</span><b>{{count(item.key)}}</b>
        </button>
      </div>
      <div class="panel alarm-table">
        <div class="alarm-tools">
          <label><Search/><input type="search" v-model="keyword" :placeholder="t('搜索设备或告警','Search devices or alerts')" :aria-label="t('搜索设备或告警','Search devices or alerts')" maxlength="128"></label>
          <label><Filter/><select v-model="category" :aria-label="t('告警类别','Category')"><option value="all">{{ t('全部类别','All categories') }}</option><option value="link">{{t('业务链路','Data links')}}</option><option value="device">{{t('设备与采集器','Devices & collectors')}}</option><option value="relay">{{t('私有中继','Private relays')}}</option></select></label>
        </div>
        <div class="alarm-empty" v-if="rows.length===0">
          <CircleHelp v-if="pending || data.limited || failed"/><CheckCheck v-else/>
          <strong>{{ keyword||category!=='all'?t('没有匹配的记录','No matches'):pending||failed?t('等待有效评估','Waiting for an evaluation'):tab==='attention'?t('暂无待处理告警','No alerts awaiting attention'):t('此分类暂无记录','No records in this category') }}</strong>
          <p>{{ t('仅统计可核实的证据。没有新样本时，未恢复的告警会转到“证据已过期”。','Only confirmed observations count. Unresolved alerts without new samples move to Stale evidence.') }}</p>
        </div>
        <article class="alarm-item" v-for="e in rows.slice(0,visible)" :key="e.id">
          <button class="alarm-summary" :aria-expanded="expanded===e.id" @click="expanded=expanded===e.id?'':e.id">
            <span class="alarm-what"><strong>{{explanation(e.rule)[0]}}</strong><span>{{e.name.source}}<template v-if="e.name.peer"> → {{e.name.peer}}</template></span></span>
            <span class="alarm-reading">{{reading(e.rule,e.latest)}}</span>
            <span :class="['badge',tab==='attention'?'amber':e.reason==='recovered'?'green':'gray']">{{status(e,now)}}</span>
            <time>{{stamp(e.closed||e.opened)}}</time><ChevronDown/>
          </button>
          <div v-if="expanded===e.id" class="alarm-detail">
            <div>
              <strong>{{t('判断依据','Evidence')}} · {{data.version}} · {{confidence(e)}}</strong>
              <p>{{explanation(e.rule)[1]}} {{threshold(e)}}</p>
              <small>{{stamp(e.latest.from)}}<template v-if="e.latest.from!==e.latest.through"> – {{stamp(e.latest.through)}}</template></small>
              <small v-if="e.ack">{{ t('已确认','Acknowledged') }} · {{stamp(e.ack)}}</small>
              <small v-if="!e.closed && (e.muted_until||0)>now">{{t('静默至','Muted until')}} {{stamp(e.muted_until!)}}</small>
              <small v-if="e.resolution">{{t('恢复时','At recovery')}} · {{reading(e.rule,e.resolution)}}</small>
            </div>
            <div>
              <strong>{{t('建议核对','Next check')}}</strong>
              <p>{{explanation(e.rule)[2]}}</p>
              <a v-if="data.managed || e.name.target || isRelay(e)" class="text-link" :href="alertLink(e)">{{isRelay(e)?t('查看中继','View relay'):e.name.target?t('查看链路详情','Open link'):t('查看采集器','View collectors')}}<ArrowUpRight/></a>
            </div>
            <div v-if="associations.length" class="alarm-related">
              <strong>{{e.rule==='sustained_derp'?t('R01 · 多条链路同期转中继','R01 · Concurrent fallbacks'):t('同一方向的同期信号','Same direction and capture')}}</strong>
              <p v-if="e.rule==='sustained_derp'">{{t('同一采集器的多个方向在 30 秒内首次观测到中继。可优先核对本地 UDP 与网卡，仍需对端证据确认。','Several links from this collector first used a relay within 30 seconds. Check local UDP and interfaces, then compare with the other endpoints.')}}</p>
              <p v-else>{{t('入站缺口和心跳延迟同时异常。它们来自同一采样，不代表一项导致另一项。','Inbound gaps and heartbeat RTT both rose in the same capture. This does not establish causation.')}}</p>
              <a v-for="link in associations" :key="link.id" class="text-link" :href="alertLink(link)">{{link.name.peer}} · {{reading(link.rule,link.latest)}}<ArrowUpRight/></a>
            </div>
            <div v-if="!e.closed" class="alarm-actions">
              <button v-if="!e.ack" class="outline" :disabled="disabled" @click="decide(e,'ack')"><Check/>{{t('确认收到','Acknowledge')}}</button>
              <button v-if="(e.muted_until||0)>now" :disabled="disabled" class="outline" @click="decide(e,'unmute')"><Bell/>{{t('取消静默','Unmute')}}</button>
              <template v-else>
                <button class="outline" :disabled="disabled" @click="decide(e,'mute_hour')"><BellOff/>{{t('静默 1 小时','Mute 1 h')}}</button>
                <button class="outline" :disabled="disabled" @click="decide(e,'mute_day')">{{t('静默 24 小时','Mute 24 h')}}</button>
              </template>
              <small>{{ t('确认或静默仅作用于本次告警，恢复仍需新证据。','Actions apply only to this incident. Recovery requires new evidence.') }}</small>
            </div>
          </div>
        </article>
        <button v-if="rows.length>visible" class="text-link alarm-more" @click="visible+=25">{{t('再显示 25 条','Show 25 more')}}</button>
      </div>
    </template>
    <template v-else-if="draft">
      <form class="panel alarm-form" @submit.prevent="save">
        <h2>{{t('链路与采集规则','Link and reporting rules')}}</h2>
        <p>{{t('只看连续的活跃业务链路。首次协商、监控流量与空闲时段不参与退化判断。','Only consecutive active data links count. Initial negotiation, monitoring traffic and idle time are excluded.')}}</p>
        <div class="alarm-inputs">
          <label v-for="rule in rules" :key="rule.key">{{rule.label}}<span><input type="number" required step="1" :min="rule.min" :max="rule.max" v-model.number="draft[rule.key]">{{rule.unit}}</span><small>{{rule.min}} – {{rule.max}}</small></label>
        </div>
        <h3>{{t('关注常驻采集器','Watch persistent collectors')}}</h3>
        <p>{{t('仅对勾选的设备检查失联。至少等待 120 秒或三个上报周期，取较长者。请勿勾选临时节点。','Silence is checked only for selected collectors after 120 seconds or three reporting periods, whichever is longer. Exclude temporary nodes.')}}</p>
        <div class="alarm-sources">
          <label v-for="n in data.sources" :key="n.subject"><input type="checkbox" v-model="draft.watch" :value="n.subject">{{n.source}}<small>· {{n.subject.slice(0,6)}}</small></label>
          <small v-if="!data.sources.length">{{t('等待首个采集器注册','Waiting for the first collector')}}</small>
        </div>
        <p v-if="data.revision!==revision" role="alert">{{t('规则已变化，请返回后重新打开。','Rules changed. Return and reopen this form.')}}</p>
        <button class="primary" type="submit" :disabled="disabled||data.revision!==revision">{{t('保存规则','Save rules')}}</button>
      </form>
      <section class="panel alarm-form">
        <h2>{{t('站外通知','External notifications')}} <span :class="['badge',data.delivery.enabled?'green':'gray']">{{data.delivery.enabled?t('已启用','On'):t('已关闭','Off')}}</span></h2>
        <p v-if="data.delivery.changed">{{t('目标已变更，尚未授权新目标。','Destination changed. Consent is required again.')}}</p>
        <p v-if="!data.delivery.host">{{t('未预置 HTTPS 接收端。请在服务器本机配置 alert-destination 后重启 Observer，站内告警不受影响。','No HTTPS receiver provisioned. Configure alert-destination on the server and restart Observer. In-app alerts are unaffected.')}}</p>
        <p v-else>{{data.delivery.host}} · {{t('仅发送新增和恢复事件的分类计数，不发送设备名称或地址。','Sends counts of new and resolved alerts, without device names or addresses.')}}</p>
        <p v-if="data.delivery.at">{{stamp(data.delivery.at)}} · {{data.delivery.last==='sent'?t('发送成功','Delivered'):t('最近发送失败，不会补发','Delivery failed. No replay.')}}</p>
        <button v-if="data.delivery.enabled || data.delivery.changed" class="outline" :disabled="disabled" @click="changeHook(false)">{{t('关闭站外通知','Disable notifications')}}</button>
        <button v-if="data.delivery.host && !data.delivery.enabled" class="outline" :disabled="disabled" @click="ask">{{t('核对并启用','Review and enable')}}</button>
        <dialog ref="approval" class="alarm-dialog">
          <h2>{{t('允许向第三方发送通知？','Allow external notifications?')}}</h2>
          <p>{{data.delivery.host}} · {{fingerprint.slice(0,16)}}</p>
          <p>{{t('接收方能看到告警类别、状态、数量、发生的大致时间和服务器网络出口。不会发送节点、账号、密钥或历史记录。可随时在这里关闭。','The destination sees the category, status, count, approximate time and server egress IP. No nodes, accounts, secrets or history are sent. Disable here at any time.')}}</p>
          <div class="alarm-actions"><button class="outline" @click="approval?.close()">{{t('取消','Cancel')}}</button><button class="primary" :disabled="disabled" @click="changeHook(true)">{{t('确认启用','Enable notifications')}}</button></div>
        </dialog>
      </section>
    </template>
  </section>
  <div v-else-if="!failed" class="panel alarm-empty" role="status">{{t('正在读取告警…','Loading alerts…')}}</div>
</template>
