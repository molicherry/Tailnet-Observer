#!/bin/sh
# First installation only. Verify the archive digest out of band before use.
set -eu
set -f
PATH=/usr/sbin:/usr/bin:/sbin:/bin
LC_ALL=C
export PATH LC_ALL
umask 077

fail() {
    printf '%s\n' "$1" >&2
    exit 1
}

case "$#:${1-}:${2-}" in
    1:--verify:|1:--check:|1:--install:|1:--allow-web-full:|2:--check:--server-only|2:--install:--server-only) ;;
    *) fail 'Usage: sh ./install-server.sh --verify | --check [--server-only] | --install [--server-only] | --allow-web-full' ;;
esac
cd -P -- "$(dirname -- "$0")"

files='SHA256SUMS observer-server observer-server.service install-server.sh'
# Only read named payloads. Never interpret paths from the manifest.
verify() {
    [ -f "$file" ] && [ ! -L "$file" ] && [ -s "$file" ] || fail "Missing or linked file: $file"
    if [ "$file" != SHA256SUMS ]; then
        digest=$(sha256sum -b "$file")
        grep -Fqx -- "${digest%% *}  $file" SHA256SUMS || fail "Checksum mismatch: $file"
    fi
}
for file in $files; do verify; done
# 64-bit little-endian ELF. e_machine is at offset 18.
header=$(od -An -tx1 -N20 observer-server | tr -d '[:space:]')
case "$header" in
    7f454c46020101??????????????????????3e00) arch=x86_64 ;;
    7f454c46020101??????????????????????b700) arch=aarch64 ;;
    *) fail 'Unsupported Linux server binary' ;;
esac
if [ "$arch" = x86_64 ]; then
    extras='observer-full-linux-amd64.zip install-local-full.sh observer-full-install.socket observer-full-install@.service'
    for file in $extras; do verify; done
    files="$files $extras"
elif [ "$1" = --allow-web-full ]; then
    fail 'Linux Full system installation requires x86_64.'
fi
printf 'Linux %s installation files verified.\n' "$arch"
[ "$1" != --verify ] || exit 0

user=observer-server
state=/var/lib/observer-server
binary=/usr/local/bin/observer-server
unit=/etc/systemd/system/observer-server.service
[ "$(uname -s)" = Linux ] && [ "$(uname -m)" = "$arch" ] || fail 'Wrong host OS or CPU'
[ -d /run/systemd/system ] || fail 'System systemd manager required'
for tool in getent useradd nologin systemctl stat mktemp install ln unlink cmp runuser; do
    command -v "$tool" >/dev/null || fail "Missing host tool: $tool"
done
for dir in /etc /etc/systemd /etc/systemd/system /usr /usr/local /usr/local/bin /var /var/lib; do
    [ -d "$dir" ] && [ ! -L "$dir" ] && [ "$(stat -c %u "$dir")" = 0 ] || fail "Untrusted directory: $dir"
    mode=$(stat -c %a "$dir")
    [ "$((0$mode & 0022))" -eq 0 ] || fail "Writable by group or others: $dir"
done
[ -z "$(systemctl show -p DropInPaths --value observer-server.service)" ] ||
    fail 'Existing systemd overrides'
[ "$(id -u)" = 0 ] || fail 'Run in a trusted local root terminal.'
[ "$(stat -c '%u:%a' .)" = '0:700' ] || fail 'Extract into a private root-owned directory (0700)'
for file in $files; do
    [ "$(stat -c '%u:%h' "$file")" = 0:1 ] || fail 'Expected root-owned files without hard links'
    mode=$(stat -c %a "$file")
    [ "$((0$mode & 0022))" -eq 0 ] || fail 'Group or other users can modify installation files'
done

if [ "$1" = --allow-web-full ]; then
    # Opt-in only, never replace a server or run a kit supplied by the browser.
    for path in "$binary" "$unit"; do
        [ -f "$path" ] && [ ! -L "$path" ] && [ "$(stat -c %u:%h "$path")" = 0:1 ] ||
            fail 'Expected the standard local Server installation.'
        mode=$(stat -c %a "$path")
        [ "$((0$mode & 0022))" -eq 0 ] || fail 'Unsafe Server file permissions.'
    done
    [ "$(systemctl show -p User --value observer-server.service)" = "$user" ] &&
        [ "$(systemctl show -p Group --value observer-server.service)" = "$user" ] &&
        [ "$(systemctl show -p FragmentPath --value observer-server.service)" = "$unit" ] &&
        [ "$(systemctl show -p NeedDaemonReload --value observer-server.service)" = no ] &&
        cmp -s observer-server.service "$unit" && cmp -s observer-server "$binary" ||
        fail 'Upgrade and verify the matching Server and service locally first.'
    case "$(systemctl show -p ActiveState --value observer-server.service)" in
        active)
            pid=$(systemctl show -p MainPID --value observer-server.service)
            case "$pid" in ''|0|*[!0-9]*) fail 'Check the running Server service.' ;; esac
            cmp -s observer-server "/proc/$pid/exe" || fail 'Running Server differs from the kit.'
            ;;
        inactive) ;; # Permit explicit staging immediately after --install --server-only.
        *) fail 'Check the Server service state.' ;;
    esac
    exec sh ./install-local-full.sh offer
fi

for path in "$state" "$binary" "$unit" "$unit.d"; do
    [ ! -e "$path" ] && [ ! -L "$path" ] || fail "Refusing to replace $path"
done
for db in passwd group; do
    if getent "$db" "$user" >/dev/null; then
        fail "Existing $db entry for $user"
    else
        [ "$?" = 2 ] || fail "Cannot query $db"
    fi
done
[ "$(systemctl show -p LoadState --value observer-server.service)" = not-found ] ||
    fail 'Existing unit or unavailable system manager'

plan=server
if [ "$arch" = x86_64 ] && [ "${2-}" != --server-only ]; then
    plan=full
    for service in tailscaled.service observer-tailscaled.service; do
        if systemctl is-active --quiet "$service"; then
            [ "$plan" = full ] || fail 'Multiple active VPN cores. Inspect the host locally.'
            [ -S /run/tailscale/tailscaled.sock ] && [ -d /sys/class/net/tailscale0 ] ||
                fail 'The active VPN is not ready. Check it before installing or explicitly select --server-only.'
            plan=host
        fi
    done
    if [ "$plan" = full ] && [ "$1" = --check ]; then sh ./install-local-full.sh check; fi
fi
case "$plan" in
    full) printf '%s\n' 'Plan: Server + Linux Full. One host node. No VPN start or login during installation.' ;;
    host) printf '%s\n' 'Plan: install Server, keep the active host VPN. Verify at pairing. Migrate stock separately.' ;;
    server) printf '%s\n' 'Plan: Server only. No change to the host VPN.' ;;
esac
[ "$1" = --install ] || exit 0

# A hard link in the same trusted directory publishes a complete file and
# fails if the destination appeared after preflight. Only our temp is removed.
publish() (
    tmp=$(mktemp "$3.tmp.XXXXXXXX")
    trap 'unlink "$tmp"' EXIT
    install -o root -g root -m "$2" -- "$1" "$tmp"
    cmp -s -- "$1" "$tmp" || fail 'Copy verification failed'
    ln -T -- "$tmp" "$3"
)

if [ "$plan" = full ]; then
    sh ./install-local-full.sh prepare
    printf '%s\n' 'Linux Full prepared. If Server setup stops, preserve Full and inspect before retrying.'
fi
useradd --system --user-group --no-create-home --home-dir "$state" --shell "$(command -v nologin)" "$user"
mkdir -m 0700 -- "$state"
chown "$user:$user" "$state"
publish observer-server 0755 "$binary"
publish observer-server.service 0644 "$unit"
systemctl daemon-reload
printf 'Installed without enabling or starting the service. Complete private pairing first.\n'
if [ "$plan" = full ]; then
    printf '%s\n' 'Use a trusted local console during a maintenance window. Start Full and sign in once:' \
        'systemctl start observer-tailscaled.service' 'tailnet-observer login'
fi
if [ "$plan" != server ]; then
    printf '%s\n' 'Share the host node. Pair Observer with your Windows reader:' \
        'runuser -u observer-server -- /usr/local/bin/observer-server server-init /var/lib/observer-server --mode host'
fi
