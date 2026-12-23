#!/bin/sh
# Invoked by the verified first-install script or the local, one-use socket.
# No paths, commands, credentials or VPN operations come from the dashboard.
set -eu
set -f
PATH=/usr/sbin:/usr/bin:/sbin:/bin
LC_ALL=C
export PATH LC_ALL
unset UNZIP UNZIPOPT
umask 077
fail() { printf '%s\n' "$1" >&2; exit 1; }
offer=/run/observer-full-install
units=/run/systemd/system
socket=observer-full-install.socket
service=observer-full-install@.service
zip=observer-full-linux-amd64.zip
trusted() {
    [ -d "$1" ] && [ ! -L "$1" ] && [ "$(stat -c %u "$1")" = 0 ] || fail 'Unsafe installation directory.'
    mode=$(stat -c %a "$1")
    [ "$((0$mode & 0022))" -eq 0 ] || fail 'Unsafe installation directory mode.'
}
missing() { [ ! -e "$1" ] && [ ! -L "$1" ]; }
full() (
    # Never execute from a client-supplied directory or an unverified archive.
    trusted /opt
    source=$(pwd -P)/$zip
    digest=$(sha256sum -b "$zip")
    grep -Fqx -- "${digest%% *}  $zip" SHA256SUMS || fail 'Full kit integrity check failed.'
    dir=$(mktemp -d /opt/.observer-full.XXXXXXXX)
    trap 'rm -rf -- "$dir"' EXIT
    unzip -q -n "$source" -d "$dir"
    cd "$dir"
    sh ./setup.sh "$1"
)
authorize() {
    for dir in /run /run/systemd "$units"; do trusted "$dir"; done
    missing "$offer" || fail 'An authorization or installation record exists. Inspect it first.'
    for name in "$socket" "$service"; do
        missing "$units/$name" && missing "$units/$name.d" || fail 'Unexpected unit in the runtime directory.'
    done
    for name in "$socket" observer-full-install@check.service; do
        [ "$(systemctl show -p LoadState --value "$name")" = not-found ] &&
            [ -z "$(systemctl show -p DropInPaths --value "$name")" ] || fail 'Unexpected local install unit or override.'
    done
    full check-clean
    # Keep all privileged inputs under root-owned /run. The server group can
    # see the one-use identifier and connect, but cannot change any inputs.
    mkdir -m 0700 "$offer"
    for file in "$zip" install-local-full.sh SHA256SUMS; do
        install -o root -g root -m 0600 "$file" "$offer/$file"
        cmp -s "$file" "$offer/$file" || fail 'Cannot verify staged Full kit.'
    done
    for file in "$socket" "$service"; do
        (set -C; cat "$file" > "$units/$file")
        chmod 0644 "$units/$file"
        cmp -s "$file" "$units/$file" || fail 'Cannot verify staged install unit.'
    done
    od -An -N16 -tx1 /dev/urandom | tr -d '[:space:]' > "$offer/offer"
    [ "$(stat -c %s "$offer/offer")" = 32 ] || fail 'Cannot generate installation identifier.'
    chgrp observer-server "$offer" "$offer/offer"
    chmod 0640 "$offer/offer"
    chmod 0750 "$offer"
    systemctl daemon-reload
    for name in "$socket" observer-full-install@check.service; do
        file=$name
        if [ "$name" != "$socket" ]; then file=$service; fi
        [ "$(systemctl show -p FragmentPath --value "$name")" = "$units/$file" ] &&
            [ -z "$(systemctl show -p DropInPaths --value "$name")" ] || fail 'Unexpected local installation override.'
    done
    systemctl start "$socket"
    printf '%s\n' 'One local installation authorized until use, revocation or reboot. Open private Settings to install Full.' \
        'Revoke before use with systemctl stop observer-full-install.socket'
}
receive() {
    cd "$offer"
    trusted .
    # The bytes are compared, never interpreted. Extra bytes or a stalled
    # sender cannot authorize a request. The client half-closes its stream.
    [ "$(stat -c %s offer)" = 32 ] && timeout 5 cmp -s offer - || exit 1
    mkdir claimed || exit 1
    trap 'mkdir failed' EXIT
    printf 'accepted\n'
    systemctl --no-block stop "$socket"
    server=$(sha256sum -b /usr/local/bin/observer-server)
    grep -Fqx -- "${server%% *}  observer-server" SHA256SUMS || fail 'Server changed after local authorization.'
    full prepare </dev/null >&2
    mkdir done
    trap - EXIT
}
[ "$(id -u)" = 0 ] && [ "$#" = 1 ] || fail 'Use install-server.sh from a verified local kit.'
for tool in unzip mktemp stat install sha256sum cmp timeout; do
    command -v "$tool" >/dev/null || fail "Missing host tool: $tool"
done
case "$1" in
    check) full check-clean ;;
    prepare) full prepare ;;
    offer) authorize ;;
    receive) receive ;;
    *) fail 'Unsupported installer operation.' ;;
esac
