export type LocalFullStatus = { state: 'ready'; offer: string } |
  { state: 'unarmed' | 'existing' | 'unsupported' | 'review' | 'installing' | 'installed' }

export function localFullStatus(input: unknown, host: boolean): LocalFullStatus {
  if (input && typeof input === 'object' && 'state' in input) {
    switch (input.state) {
      case 'existing': case 'unsupported': case 'review': case 'installing': case 'installed':
        return { state: input.state }
      case 'unarmed':
        if (!host) return { state: 'unarmed' }
        break
      case 'ready':
        if (!host && 'offer' in input && typeof input.offer === 'string' && /^[a-f0-9]{32}$/.test(input.offer)) {
          return { state: 'ready', offer: input.offer }
        }
    }
  }
  throw new Error('Invalid local installation status')
}

// All commands are constant. Never interpolate the browser's URL, a
// server-supplied path, an offer, an account identifier or a password.
export const authorizeLocalFull = 'sh ./install-server.sh --allow-web-full'
export const connectLocalFull = 'systemctl start observer-tailscaled.service\ntailnet-observer login'
