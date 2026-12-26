// Keep display metadata on the same allowlists as pkg/protocol. The
// optional region/node form is only valid for an observed DERP selection.
export function observerVersion(raw: unknown): string {
  return typeof raw === 'string' && raw.length <= 32 &&
    /^([1-9][0-9]{1,3}[a-z]|v(0|[1-9][0-9]{0,3})(\.(0|[1-9][0-9]{0,3})){2}(-(alpha|beta|rc)\.[1-9][0-9]{0,3})?)$/.test(raw) ? raw : ''
}

export const relayed = (path: string) => path === 'derp' || path === 'peer_relay'

const label = /^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$/
export function relayName(path: string, raw: unknown): string {
  if (!relayed(path) || typeof raw !== 'string' || raw.length > 80 || /tskey-/i.test(raw)) return ''
  const parts = raw.split('/')
  if (parts.length !== 1 && (parts.length !== 2 || path !== 'derp' || parts[0].length > 16)) return ''
  return parts.every(p => label.test(p)) ? raw : ''
}

export function withRelay(text: string, path: string, raw: unknown): string {
  const name = relayName(path, raw)
  return name ? text + ' · ' + name : text
}

export function validRelay(path: string, raw: unknown): boolean {
  return raw === undefined || raw === '' || relayName(path, raw) === raw
}
