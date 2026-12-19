#!/bin/sh
# Read only. No service transitions, raw state reads, keys or status dumps.
set -eu
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH
fail() { printf '%s\n' "$1" >&2; exit 1; }
[ "$#" -le 1 ] || fail 'Usage: preflight.sh [start]'
case "${1:-audit}" in audit|start) ;; *) fail 'Usage: preflight.sh [start]';; esac
[ "$(uname -s)" = Linux ] && [ "$(uname -m)" = x86_64 ] || fail 'Linux x86_64 is required.'
[ "$(id -u)" = 0 ] || fail 'Run locally as root for a complete read-only host check.'
for tool in systemctl stat sha256sum pgrep ip; do
  command -v "$tool" >/dev/null || fail "Missing program: $tool"
done
[ -d /run/systemd/system ] || fail 'A systemd host is required. Use the isolated Compose instructions for containers.'
[ -c /dev/net/tun ] || fail 'Kernel TUN is unavailable.'
here=$(CDPATH='' cd -P -- "$(dirname -- "$0")" && pwd)
(cd "$here" && sha256sum --quiet -c SHA256SUMS) || fail 'Kit contents differ from the local manifest.'
systemctl show -p Version --value >/dev/null || fail 'Cannot query the service manager.'
if [ -e /var/lib/tailscale/tailscaled.state ] || [ -L /var/lib/tailscale/tailscaled.state ]; then
  printf '%s\n' 'Existing upstream state found. No state was opened or copied. Preserve a private backup and a separate recovery console.'
fi
[ ! -L /run/tailscale ] || fail 'Unexpected socket directory link.'
if [ -e /run/tailscale ]; then
  [ -d /run/tailscale ] && [ "$(stat -c %u /run/tailscale)" = 0 ] || fail 'Unexpected socket directory.'
  case "$(stat -c %a /run/tailscale)" in 755|750|700) ;; *) fail 'Unexpected socket permissions.';; esac
fi
for unit in tailscaled.service tailscaled.socket; do
  load=$(systemctl show "$unit" -p LoadState --value) || fail 'Cannot determine the installed service state.'
  case "$load" in
    not-found|masked) ;;
    loaded)
      active=$(systemctl show "$unit" -p ActiveState --value) || fail 'Cannot determine service activity.'
      case "$active" in inactive|failed) ;; *) fail 'An existing Tailscale service is active. No change made.';; esac
      enabled=$(systemctl show "$unit" -p UnitFileState --value) || fail 'Cannot determine startup policy.'
      case "$enabled" in disabled|masked) ;; *) fail 'Existing Tailscale startup policy may conflict. No change made.';; esac
      ;;
    *) fail 'Unexpected service configuration. No change made.';;
  esac
done
if pgrep -x tailscaled >/dev/null; then
  fail 'Another daemon is running. No change made.'
else
  [ "$?" = 1 ] || fail 'Cannot check for another daemon.'
fi
[ ! -e /run/tailscale/tailscaled.sock ] && [ ! -L /run/tailscale/tailscaled.sock ] || fail 'Existing LocalAPI socket. No change made.'
[ ! -e /sys/class/net/tailscale0 ] || fail 'Existing tailscale0 interface. No change made.'
if [ "${1:-audit}" = start ]; then
  [ "$here" = /opt/observer-full ] || fail 'Unexpected kit location.'
  state=/var/lib/observer-tailscaled
  [ -d "$state" ] && [ ! -L "$state" ] && [ "$(stat -c %u:%g:%a "$state")" = 0:0:700 ] || fail 'Dedicated root-only state directory required.'
  [ ! -L "$state/tailscaled.state" ] || fail 'Linked VPN state is not permitted.'
  if [ -e "$state/tailscaled.state" ]; then
    [ -f "$state/tailscaled.state" ] && [ "$(stat -c %u:%a:%h "$state/tailscaled.state")" = 0:600:1 ] || fail 'Unexpected VPN state permissions.'
  fi
fi
printf '%s\n' 'No active core conflict found. State compatibility and reachability are unverified.'
