export interface DiskReading {
  read_at: number
  measured_at: number
  last_full_at: number
  attempt_failed: boolean
  paused: boolean
  database_bytes: number
  reusable_bytes: number
  main_file_bytes: number
  wal_file_bytes: number
  wal_pending_bytes: number
  database_limit_mib: number
  wal_threshold_mib: number
}
const size = (x: number) => Number.isSafeInteger(x) && x >= 0
const time = (x: number) => size(x) && x <= 253402300799

export function validReading(raw: unknown): raw is DiskReading {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return false
  const x = raw as DiskReading
  if (!time(x.read_at) || !x.read_at || !time(x.measured_at) || !time(x.last_full_at) ||
      typeof x.attempt_failed !== 'boolean' || typeof x.paused !== 'boolean' ||
      ![x.database_bytes, x.reusable_bytes, x.main_file_bytes, x.wal_file_bytes,
        x.wal_pending_bytes, x.database_limit_mib, x.wal_threshold_mib].every(size)) return false
  if (x.reusable_bytes > x.database_bytes || (x.database_limit_mib &&
      (x.database_limit_mib < 64 || x.database_limit_mib > 1048576)) ||
      (x.wal_threshold_mib && (x.wal_threshold_mib < 8 || x.wal_threshold_mib > 4096))) return false
  if (!x.measured_at) return !x.database_bytes && !x.wal_pending_bytes && !x.wal_file_bytes && !x.main_file_bytes && !x.paused
  return x.database_bytes > 0 && x.main_file_bytes > 0 &&
    x.paused === (x.wal_threshold_mib > 0 && x.wal_pending_bytes >= x.wal_threshold_mib * 1048576)
}

// Compare server clocks to each other. Browser wall time can be unrelated.
// No stale sample is evidence of current admission or disk exhaustion.
export function diskState(x: DiskReading, elapsedSeconds: number) {
  if (x.attempt_failed) return 'failed'
  if (!x.measured_at) return 'waiting'
  if (x.read_at < x.measured_at || !Number.isFinite(elapsedSeconds) || elapsedSeconds < 0 ||
    x.read_at - x.measured_at + elapsedSeconds > 30) return 'stale'
  if (x.paused) return 'paused'
  if (x.database_limit_mib && x.database_bytes - x.reusable_bytes >= x.database_limit_mib * 1048576) return 'limit'
  if (x.wal_pending_bytes) return 'backlog'
  return 'caughtUp'
}
