import { sourceID } from './source.ts'

export interface Session {
  viewer?: boolean
  read_only?: boolean
  state: 'waiting' | 'setup' | 'login' | 'authenticated'
  username?: string
  csrf: string
  fingerprint?: string
  expires_in: number
}

export class ApiError extends Error {
  status: number
  constructor(status: number) {
    super('Private request failed')
    this.status = status
  }
}

// The private server applies one history budget across all sources. Keep
// the deadline in memory for this tab only. Snapshots and authorization
// actions have separate budgets and must stay available.
let historyDeadline = 0
export function historyWaitSeconds(): number {
  return Math.max(0, Math.ceil((historyDeadline - performance.now()) / 1000))
}

export type Decision = 'approve' | 'deny' | 'revoke' | 'replace'
type ViewRoute = 'snapshot' | 'receipts' | `links/${string}/history/compare/${number}/${number}` | `links/${string}/history` | `links/${string}/history/7d` | `links/${string}/history/range/${number}/${number}`
type Route = 'session' | 'login' | 'setup' | 'logout' | 'topology' | 'events' | 'settings' | 'alerts' | 'accounts' | 'local-full' | 'host-collector' | 'derp' | 'derp-usage' | ViewRoute | `collectors/${string}/${ViewRoute}` | `collectors/${Decision}`

export function sourceRoute(agent: string, path: ViewRoute): Route {
  if (!agent) return path
  if (!sourceID(agent)) throw new ApiError(404)
  return `collectors/${agent}/${path}`
}

export async function request<T>(route: Route,
  csrf?: string, body?: object, signal?: AbortSignal, projection?: 'overview' | 'diagnostics'): Promise<T> {
  const history = route.includes('/history') || route.endsWith('receipts')
  if (history && historyWaitSeconds()) throw new ApiError(429)
  const headers: Record<string, string> = { 'X-Observer-Web': '1' }
  if (projection === 'overview' && route.endsWith('snapshot')) headers['X-Observer-Overview'] = '1'
  if (projection === 'diagnostics' && route.endsWith('/snapshot')) headers['X-Observer-Diagnostics'] = '1'
  if (body) {
    headers['Content-Type'] = 'application/json'
    headers['X-CSRF-Token'] = csrf ?? ''
  }
  const controller = new AbortController()
  const cancel = () => controller.abort()
  if (signal?.aborted) cancel()
  signal?.addEventListener('abort', cancel, { once: true })
  const timeout = window.setTimeout(() => controller.abort(), 12000)
  try {
    const response = await fetch('/api/web/v1/' + route, {
      credentials: 'same-origin', mode: 'same-origin', cache: 'no-store', redirect: 'error',
      method: body ? 'POST' : 'GET', headers, body: body ? JSON.stringify(body) : undefined,
      signal: controller.signal,
    })
    if (history && response.status === 429) {
      const seconds = response.headers.get('Retry-After') || ''
      if (/^[1-9]\d{0,3}$/.test(seconds)) {
        historyDeadline = Math.max(historyDeadline, performance.now() + Number(seconds) * 1000)
      }
    }
    if (!response.ok) throw new ApiError(response.status)
    if ((route === 'local-full' || route === 'host-collector') && body) {
      if (response.status !== 202) throw new ApiError(502)
      return undefined as T
    }
    return response.status === 204 ? undefined as T : await response.json()
  } finally {
    clearTimeout(timeout)
    signal?.removeEventListener('abort', cancel)
  }
}
