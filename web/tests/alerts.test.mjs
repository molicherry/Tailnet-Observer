import assert from 'node:assert/strict'
import test from 'node:test'
import {alertLink,bucket,reading,related,explanation,status} from '../src/alerts.ts'

function event(id,from=30000) {
  return {id,subject:id,rule:'sustained_derp',name:{agent:'legacy',target:id},latest:{path:'derp',value:30,through:100000,from,expires:140000}}
}
test('no stale alert becomes a recovery, or crosses a grant',()=>{
  const a=event('a')
  assert.equal(bucket(a,130000),'attention')
  a.ack=112000
  assert.equal(bucket(a,130000),'handled')
  assert.equal(bucket(a,140000),'expired')
  assert.equal(bucket(a,80000),'expired')
  a.closed=140000
  assert.equal(bucket(a,150000),'history')
  a.reason='replaced'
  assert.match(status(a,150000),/观测区间|Observation window/)
  a.reason='recovered'
  assert.doesNotMatch(status(a,150000),/已恢复|Recovered/)
  a.resolution={...a.latest}
  assert.match(status(a,150000),/已恢复|Recovered/)
  assert.equal(alertLink(a),'#topology/source/legacy/a')
  a.name.agent='fc-'+'e'.repeat(32)
  a.name.target='a/b'
  assert.equal(alertLink(a),'#topology')
  a.name.target='a'
  assert.equal(alertLink(a),'#topology/'+a.name.agent+'/a')
  assert.equal(reading('inbound_gaps',{total:100,value:3}),'3.00% · 3 / 100')
  assert.doesNotMatch(reading('inbound_gaps',{value:0}),/0%|NaN/)
  assert.match(explanation('report_silent')[2],/VPN/)
})
test('only overlapping live measurements of one source are related',()=>{
  const a=event('a'), b=event('b',57000), c=event('c',62000), other=event('d')
  other.name.agent='other'
  assert.deepEqual(related(b,[a,b,c,other],100100),[a])
  assert.deepEqual(related(c,[a,b,c],100100),[])
  assert.deepEqual(related(a,[a,b],140000),[])
  b.latest.through++
  assert.deepEqual(related(a,[a,b],100100),[])
  const q=event('q')
  a.rule='heartbeat_rtt'
  q.rule='inbound_gaps'
  q.name.target=a.name.target
  q.subject=a.subject
  a.latest.path=q.latest.path='direct_ipv4'
  assert.deepEqual(related(a,[a,b,q],100100),[q])
  q.latest.path='direct_ipv6'
  assert.deepEqual(related(a,[a,b,q],100100),[])
})
