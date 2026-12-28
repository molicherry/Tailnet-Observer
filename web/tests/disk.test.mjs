import test from 'node:test'
import assert from 'node:assert/strict'
import { diskState, validReading } from '../src/disk.ts'

const reading = {
  read_at: 900, measured_at: 890, last_full_at: 0, attempt_failed: false, paused: false,
  database_bytes: 10 * 1048576, reusable_bytes: 8192, main_file_bytes: 256,
  wal_file_bytes: 16 * 1048576, wal_pending_bytes: 0, database_limit_mib: 64, wal_threshold_mib: 8,
}

test('database view distinguishes empty, older, failed and invalid readings', () => {
  const empty = { ...reading, measured_at: 0, main_file_bytes: 0, database_bytes: 0, reusable_bytes: 0, wal_file_bytes: 0 }
  assert.equal(validReading(empty), true)
  assert.equal(diskState(empty, 0), 'waiting')
  assert.equal(diskState({ ...empty, attempt_failed: true }, 0), 'failed')
  for (const raw of [null, 'ok', {}, [], {...reading, paused: true}, {...reading, measured_at: 0},
    {...reading, wal_threshold_mib: 1}, {...reading, database_limit_mib: 1.1}, {...reading, last_full_at: -1},
    {...reading, wal_pending_bytes: 8 * 1048576}, {...reading, reusable_bytes: 2 ** 30},
    {...reading, wal_file_bytes: Number.MAX_SAFE_INTEGER + 1}]) assert.equal(validReading(raw), false)
  assert.equal(diskState(reading, 20), 'caughtUp')
  assert.equal(diskState(reading, 21), 'stale')
  assert.equal(diskState({...reading, read_at: 880}, 0), 'stale')
})

test('uncheckpointed pages, logical space and the retained WAL are independent', () => {
  const p = {...reading, wal_pending_bytes: 8 * 1048576, paused: true}
  assert.equal(validReading(p), true)
  assert.equal(diskState(p, 0), 'paused')
  assert.equal(diskState({...p, attempt_failed: true}, 0), 'failed')
  assert.equal(diskState({...p, wal_threshold_mib: 0, paused: false}, 0), 'backlog')
  assert.equal(diskState({...reading, last_full_at: 886}, 0), 'caughtUp')
  assert.equal(diskState({...reading, database_bytes: 64 * 1048576}, 0), 'caughtUp')
  assert.equal(diskState({...reading, database_bytes: 64 * 1048576, reusable_bytes: 0}, 0), 'limit')
})
