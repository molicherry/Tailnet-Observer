// Synthetic records only. Field ordering matches the compact Linux CLI export.
export const testSurvey = (origin = 'a', reverse = false) => {
  const site = (position, ms) => ({
    position, outcome: 'complete', rounds_started: 3,
    verified_rounds_ns: [ms + 1, ms - 2, ms].map(x => x * 1e6), below_clock_resolution: 0,
  })
  return {
    group: 'f'.repeat(32), origin: origin.repeat(32),
    relays: (reverse ? ['2', '1'] : ['1', '2']).map(x => x.repeat(32)),
    observation: {
      method: 'private_derp_pair_v1', consent: 'local_once',
      started_ms: 1780000000000, ended_ms: 1780000001400, status: 'complete',
      sites: reverse ? [site(1, 86), site(2, 32)] : [site(1, 18), site(2, 62)],
    },
  }
}

export function timedSurvey(origin = 'a', reverse = false, attempted = 1) {
  const input = testSurvey(origin, reverse)
  const v = input.observation
  v.ended_ms = v.started_ms + 3500
  v.status = 'partial'
  Object.assign(v.sites[reverse ? 1 : 0], { outcome: 'timeout', verified_rounds_ns: [], rounds_started: attempted })
  return input
}
