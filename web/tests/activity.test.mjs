import assert from 'node:assert/strict'
import test from 'node:test'
import { activity, activitiesIn } from '../src/activity.ts'
import { transition } from '../../ui/transition.ts'

const end='2026-06-01T11:00:00Z'
const now=Date.parse(end)
const at='2026-06-01T10:59:30.123456788Z'
const direct='direct_ipv4'
const relay='derp'
function source(node,target,letter) {
  return {
    sampled_at:'2026-06-01T10:59:52.234567890Z', fresh_until:'2026-06-01T11:00:48Z',
    reporting_until:'2026-06-01T11:01:20Z',registered:true,mode:'agent-full',primary:false,
    agent_id:'fc-'+letter.repeat(32),node_id:node,machine_name:'shared',
    links:[{target,machine_name:'shared',activity:'idle',path:'unknown',confidence:'unknown'}],
    events:{limited:false,items:[{at,target,previous:direct,current:relay,event:'path.degraded',severity:'warn'}]}
  }
}
const empty={term:'',writer:'',kind:'',severity:'',direction:''}
test('event correlation preserves direction, writer and nanosecond time, even for duplicate labels',()=>{
  const a=source('node-a','node-b','a')
  const b=source('node-b','node-a','b')
  const c=source('node-a','node-b','c')
  const original=a.events.items[0]
  a.primary=true
  a.events.items.push({...original},{...original,at:'2026-06-01T10:59:30.123456789Z'})
  b.events.items.push({target:'node-a',at:'2026-06-01T10:59:31Z',event:'probe.completed',method:'icmp',outcome:'timeout',severity:'info'})
  c.events.limited=true
  const data={server_time:end,sources:[a,b,c]}
  const result=activity(data,now)
  assert.equal(result.entries.length,5)
  assert.equal(result.coverage,3)
  assert.equal(result.incomplete,false)
  assert.deepEqual(result.limited,[c.agent_id])
  assert.equal(result.entries[0].evidence.method,'icmp')
  assert.equal(result.entries[1].stamp-result.entries[2].stamp,1n)
  const forward=activitiesIn(result.entries,{...empty,direction:result.entries[1].direction})
  assert.equal(forward.length,3)
  assert.ok(forward.every(r=>r.to==='shared · node-b'&&r.from==='shared · node-a'))
  assert.equal(forward.find(r=>r.occurrences===2).url,'#topology/primary/node-b')
  assert.equal(activitiesIn(forward,{...empty,term:'NoDe-A',writer:c.agent_id})[0].url,'#topology/'+c.agent_id+'/node-b')
  assert.equal(activitiesIn(result.entries,{...empty,severity:'warn'}).length,4)
  assert.equal(activitiesIn(result.entries,{...empty,kind:'probe.completed'}).length,1)
  assert.equal(activitiesIn(result.entries,{...empty,term:'missing'}).length,0)
})
test('events reject unverified directions, wrong method, report gaps and non-events',()=>{
  const s=source('a','b','a'), first=s.events.items[0]
  s.links.push({target:'monitor',observer_server:true})
  const snapshot={server_time:end,sources:[s]}
  const invalid=[
    {target:'hidden'},{target:'monitor'},{target:'a'},{severity:'info'},{event:'path.recovered'},
    {at:'2026-06-01T10:59:52.234567891Z'},{at:'invalid'},{current:'demo'},{event:'constructor'},
    {event:'path.changed',previous:direct,current:direct,severity:'info'}, {event:'path.selected',severity:'info'},
    {current:undefined},{method:'disco'},{outcome:'timeout'},
    ...['unavailable','canceled','received','timeout'].map(outcome=>({event:'probe.completed',outcome,
       previous:undefined,current:undefined,severity:'info',method:outcome==='timeout'?'disco':'icmp'}))
  ]
  for(const extra of invalid) {
    s.events.items=[{...first,...extra}]
    const r=activity(snapshot,now)
    assert.equal(r.entries.length,0)
    assert.equal(r.incomplete,true)
  }
  s.events.items=Array.from({length:101},()=>first)
  assert.equal(activity(snapshot,now).incomplete,true)
  s.events.items=[{...first,at:'2026-06-01T09:59:59.999999999Z'},{...first,at:'2026-06-01T10:00:00Z'}]
  assert.equal(activity(snapshot,now).entries.length,1)
  s.registered=false
  assert.equal(activity(snapshot,now).entries.length,0)
})
test('live key and report reminders age independently of past events',()=>{
  const s=source('a','b','a')
  s.links[0].presence={online:true,key_expired:true}
  const data={server_time:end,sources:[s]}
  const recent=activity(data,now)
  assert.equal(recent.expired[0].connection,'online')
  assert.equal(recent.silent.length,0)
  const aged=activity(data,now+81000)
  assert.equal(aged.expired.length,0)
  assert.equal(aged.silent.length,1)
  assert.equal(aged.entries.length,1)
  s.registered=false
  assert.equal(activity(data,now+81000).silent.length,0)
})
test('path changes distinguish initial selection, unknown evidence and actual relay transitions',()=>{
  assert.equal(transition('unknown',relay,true),'path.selected')
  assert.equal(transition('unknown',relay),'path.changed')
  assert.equal(transition('direct_ipv6','peer_relay'),'path.degraded')
  assert.equal(transition('peer_relay','direct_ipv6'),'path.recovered')
  assert.equal(transition('derp','peer_relay'),'path.changed')
  assert.equal(transition('direct_ipv4','direct_ipv6'),'path.changed')
  assert.equal(transition('unknown','unknown',true),undefined)
  assert.equal(transition('invalid',direct),undefined)
})
