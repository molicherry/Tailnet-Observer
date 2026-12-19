#!/bin/sh
# First installation only. Verify the archive digest out of band before use.
set -eu
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH
umask 077

fail() {
    printf '%s\n' "$1" >&2
    exit 1
}

case "$#:${1-}" in
    1:--verify|1:--check|1:--install) ;;
    *) fail 'Usage: sh ./install-server.sh --verify | --check | --install' ;;
esac
cd -P -- "$(dirname -- "$0")"

# Only read the three named payloads. Never interpret paths from the manifest.
for file in SHA256SUMS observer-server observer-server.service install-server.sh; do
    [ -f "$file" ] && [ ! -L "$file" ] && [ -s "$file" ] || fail "Missing or linked file: $file"
    if [ "$file" != SHA256SUMS ]; then
        digest=$(sha256sum -b "$file")
        grep -Fqx -- "${digest%% *}  $file" SHA256SUMS || fail "Checksum mismatch: $file"
    fi
done
# 64-bit little-endian ELF. e_machine is at offset 18.
header=$(od -An -tx1 -N20 observer-server | tr -d '[:space:]')
case "$header" in
    7f454c46020101??????????????????????3e00) arch=x86_64 ;;
    7f454c46020101??????????????????????b700) arch=aarch64 ;;
    *) fail 'Unsupported Linux server binary' ;;
esac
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
[ -z "$(systemctl show -p DropInPaths --value observer-server.service)" ] ||
    fail 'Existing systemd overrides'
printf 'Host preflight passed.\n'
[ "$1" = --install ] || exit 0

[ "$(id -u)" = 0 ] || fail 'First install needs administrator privileges'
[ "$(stat -c '%u:%a' .)" = '0:700' ] || fail 'Extract into a private root-owned directory (0700)'
for file in SHA256SUMS observer-server observer-server.service install-server.sh; do
    [ "$(stat -c '%u:%h' "$file")" = 0:1 ] || fail 'Expected root-owned files without hard links'
    mode=$(stat -c %a "$file")
    [ "$((0$mode & 0022))" -eq 0 ] || fail 'Group or other users can modify installation files'
done

# A hard link in the same trusted directory publishes a complete file and
# fails if the destination appeared after preflight. Only our temp is removed.
publish() (
    tmp=$(mktemp "$3.tmp.XXXXXXXX")
    trap 'unlink "$tmp"' EXIT
    install -o root -g root -m "$2" -- "$1" "$tmp"
    cmp -s -- "$1" "$tmp" || fail 'Copy verification failed'
    ln -T -- "$tmp" "$3"
)

useradd --system --user-group --no-create-home --home-dir "$state" --shell "$(command -v nologin)" "$user"
mkdir -m 0700 -- "$state"
chown "$user:$user" "$state"
publish observer-server 0755 "$binary"
publish observer-server.service 0644 "$unit"
systemctl daemon-reload
printf 'Installed without enabling or starting the service. Complete private pairing first.\n'
