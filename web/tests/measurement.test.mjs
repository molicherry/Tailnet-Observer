import { test } from 'node:test'
import assert from 'node:assert/strict'
import { probeTrend, trendValue, trendText, latencyStats } from '../../ui/measurement.ts'

const start = '2026-11-30T00:00:00Z'
const end = '2026-12-01T00:00:00Z'
const hit = (at, rtt_ms, path='direct_ipv4') => ({ at, rtt_ms, path, method:'disco', outcome:'received' })
const miss = (at,outcome) => ({...hit(at,null,'unknown'),outcome})

test('actual time bins preserve nanosecond boundaries, path and missing periods', () => {
  const records = [
    hit(start, 3), hit('2026-11-30T00:59:59.999999999Z',7), hit('2026-11-30T01:00:00Z',205,'derp'),
    miss('2026-11-30T01:00:00.000000001Z','canceled'),
    miss('2026-11-30T05:08:30Z','timeout'), hit('2026-11-30T05:15:00Z',15),
    miss('2026-11-30T05:16:00Z','unavailable'), hit('2026-11-30T23:59:59.999999999Z',201,'derp')
  ]
  const data = probeTrend(records,end,start)
  assert.equal(data.slots.length,24)
  assert.equal(data.slots[0].start,Date.parse(start))
  assert.equal(data.slots[23].end,Date.parse(end))
  const at = (i,metric,path='direct_ipv4') => trendValue(data.slots[i],metric,path)
  assert.equal(at(0,'latency'),3)
  assert.equal(at(0,'jitter'),4)
  assert.equal(at(0,'loss'),0)
  assert.equal(at(1,'latency'),null)
  assert.equal(at(1,'latency','derp'),205)
  assert.equal(at(1,'jitter','derp'),null)
  assert.equal(data.slots[1].excluded,1)
  for (const m of ['latency','jitter','loss']) assert.equal(at(2,m), null)
  assert.equal(at(5,'loss'),50)
  assert.equal(at(5,'jitter'),8)
  assert.equal(at(23,'jitter','derp'),4)
  assert.equal(data.series[0].stats.jitter,6)
  assert.equal(data.series[1].stats.jitter,4)
  assert.equal(probeTrend([...records,hit(end,22)],end,start),undefined)
  assert.equal(probeTrend(records.slice().reverse(),end,start),undefined)
  assert.equal(probeTrend([{...records[0], at:'2026-11-31T03:00:00Z'}],end,start),undefined)
})

test('one hour local preview excludes expired samples and never infers a connection path', () => {
  const base = {...hit(end,1,'unknown'),method:'icmp'}
  const rows = [{...base,at:'2026-11-30T23:00:00.000000001Z'},base]
  assert.equal(probeTrend(rows,end).slots.length,12)
  assert.equal(trendValue(probeTrend(rows,end).slots[11],'jitter','unknown'),0)
  for (const bad of [
    {...base,at:'2026-11-30T23:00:00Z'}, {...base,at:'2026-12-01T00:00:00.000000001Z'},
    {...base,path:'derp'}, {...base,method:'other'}, {...base,outcome:'timeout'},
    {...base,rtt_ms:NaN}, {...base,rtt_ms:0}, {...base,rtt_ms:3000.1},
  ]) assert.equal(probeTrend([bad],end),undefined)
  assert.equal(probeTrend([base,base],end),undefined)
  assert.equal(probeTrend([hit(start,7),base],end,start),undefined)
  assert.equal(probeTrend(Array(257).fill(hit(start,1)),end,start),undefined)
  assert.equal(probeTrend([],end),undefined)
})

test('the loss denominator excludes unsent attempts, while a measured zero remains a value', () => {
  const slots = probeTrend([miss(start,'unavailable'),miss(start,'canceled'),miss('2026-11-30T01:00:00Z','timeout')],end,start).slots
  assert.equal(trendValue(slots[0],'loss'), null)
  assert.equal(slots[0].excluded,2)
  assert.equal(trendValue(slots[1],'loss'), 100)
  assert.equal(trendValue(slots[1],'latency','unknown'), null)
  assert.equal(trendText(.004,'latency'),'<0.1 ms')
  assert.equal(trendText(null,'loss'),'—')
  assert.equal(trendText(0,'loss'),'0%')
  assert.equal(trendText(0,'jitter'),'0 ms')
  assert.equal(latencyStats([]),undefined)
  assert.deepEqual(latencyStats([5,55,15]),{ count:3,p50:15,p95:55,p99:55,jitter:45 })
})
