#!/bin/sh
# Opt-in integration fixture for a disposable, offline, diskless systemd guest.
# Run in a new guest for each case. Never run on a deployed server.
set -eu
export PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin HOME=/root LC_ALL=C
[ "$(id -u)" = 0 ] && [ "$(cat /run/observer-disposable-lab)" = offline-v1 ] &&
    [ "$(ls /sys/class/net)" = lo ] && [ -c /dev/net/tun ] &&
    [ -x /setup.test ] && [ -d /bundle ] || exit 2
cd /bundle
attempt() { sh ./install-server.sh "$@"; }
as_receiver() (
    cd /
    HOME=/var/lib/observer-server
    export HOME
    exec setpriv --reuid=observer-server --regid=observer-server --clear-groups --no-new-privs "$@"
)
# Exercise the real permission and mount restrictions in a test-only unit.
# Keep the packaged unit unchanged. No test process serves network traffic.
probe() (
    case "$1" in PreparedFull|FullSocket|RevokedFull|HostAPI) ;; *) exit 2 ;; esac
    unit=observer-setup-probe-$1.service
    set -C
    {
        sed -e 's/^Type=exec$/Type=oneshot/' -e '/^ExecStart=/d' -e '/^Restart=/d' -e '/^\[Install\]/,$d' observer-server.service
        printf 'ExecStart=/setup.test -test.run=^TestOffline%s$ -test.v -test.timeout=55s\n' "$1"
        printf '%s\n' StandardOutput=file:/var/lib/observer-server/probe.log StandardError=inherit
    } > "/run/systemd/system/$unit"
    systemctl daemon-reload
    rc=0
    systemctl start "$unit" || rc=$?
    systemctl show -p Result -p ExecMainStatus -p ExecMainCode "$unit"
    cat /var/lib/observer-server/probe.log
    [ "$rc" -eq 0 ]
    grep -Fq -- "--- PASS: TestOffline$1 " /var/lib/observer-server/probe.log
    [ "$(systemctl show -p Result --value "$unit")" = success ]
)
refuse() {
    if attempt "$@" >/tmp/refusal 2>&1; then echo "Expected refusal: $*"; exit 1; fi
}
check_idle() {
    for unit in observer-server observer-tailscaled observer-agent-full; do
        [ "$(systemctl show -p ActiveState --value "$unit.service")" = inactive ]
        [ "$(systemctl show -p UnitFileState --value "$unit.service")" = disabled ]
    done
    [ ! -e /sys/class/net/tailscale0 ]
    [ ! -e /run/tailscale/tailscaled.sock ]
    [ ! -e /var/lib/observer-server/tsnet ]
    [ ! -e /var/lib/observer-server/config.json ]
    [ -z "$(ls -A /var/lib/observer-tailscaled)" ]
    [ "$(stat -c %U:%a /var/lib/observer-agent-full)" = observer-full:700 ]
    [ "$(stat -c %U:%a /var/lib/observer-server)" = observer-server:700 ]
    [ "$(stat -c %U:%a /var/lib/observer-tailscaled)" = root:700 ]
    (cd /opt/observer-full && sha256sum --quiet -c SHA256SUMS)
    cmp -s /usr/local/bin/observer-server observer-server
}
systemctl start dbus.socket dbus.service
sha256sum --quiet --strict -c SHA256SUMS
attempt --verify
refuse --install --force
refuse --allow-web-full --server-only
case "${1-}" in
    joint)
        mkdir -m 0700 /var/lib/tailscale
        refuse --check
        refuse --install
        [ ! -e /opt/observer-full ]
        [ ! -e /var/lib/observer-server ]
        rmdir /var/lib/tailscale
        attempt --check
        [ ! -e /opt/observer-full ]
        [ ! -e /var/lib/observer-server ]
        attempt --install
        check_idle
        refuse --install
        refuse --allow-web-full
        [ ! -e /run/observer-full-install ]
        probe PreparedFull
        [ -d /var/lib/observer-server/host ]
        [ ! -e /var/lib/observer-server/tsnet ]
        systemctl start observer-tailscaled.service
        sleep 2
        systemctl is-active --quiet observer-tailscaled.service
        [ -e /sys/class/net/tailscale0 ]
        [ -S /run/tailscale/tailscaled.sock ]
        /usr/local/bin/tailnet-observer status | grep -q NeedsLogin
        probe HostAPI
        [ ! -e /var/lib/observer-server/tsnet ]
        systemctl stop observer-tailscaled.service
        ;;
    host)
        sh ./install-local-full.sh prepare
        systemctl start observer-tailscaled.service
        sleep 2
        pid=$(systemctl show -p MainPID --value observer-tailscaled.service)
        [ "$pid" -gt 1 ]
        attempt --check
        attempt --install
        [ "$(systemctl show -p MainPID --value observer-tailscaled.service)" = "$pid" ]
        [ "$(systemctl show -p ActiveState --value observer-server.service)" = inactive ]
        [ -S /run/tailscale/tailscaled.sock ]
        [ -e /sys/class/net/tailscale0 ]
        /usr/local/bin/tailnet-observer status | grep -q NeedsLogin
        # After verifying the live process, simulate an offline restart.
        # The probe requires the original, loopback-only network state.
        systemctl stop observer-tailscaled.service
        [ ! -e /sys/class/net/tailscale0 ]
        probe PreparedFull
        [ -d /var/lib/observer-server/host ]
        [ ! -e /var/lib/observer-server/tsnet ]
        as_receiver /setup.test -test.run='^TestHost(CaptureTransport|ModeFreshAndLegacy|TransportReadsOnly|GuardProofAndDrift|SwitchIsolationAndRecovery|PrivatePairing)$' -test.v -test.timeout=65s
        as_receiver /setup.test -test.run='^TestReceiver(MoveGuards|RebindAndRollback|HostRoster)$' -test.v -test.timeout=40s
        ;;
    web|conflict|tamper|revoked)
        attempt --check --server-only
        attempt --install --server-only
        [ ! -e /opt/observer-full ]
        [ ! -e /run/observer-full-install ]
        attempt --allow-web-full
        refuse --allow-web-full
        dir=/run/observer-full-install
        [ -S "$dir/request.sock" ]
        [ "$(stat -c %U:%G:%a "$dir/request.sock")" = root:observer-server:660 ]
        [ "$(as_receiver id -un)" = observer-server ]
        if as_receiver test -w "$dir"; then exit 1; fi
        if as_receiver test -r "$dir/observer-full-linux-amd64.zip"; then exit 1; fi
        if [ "$1" = web ]; then
            probe FullSocket
            [ -d "$dir/done" ]
            [ ! -e "$dir/failed" ]
            check_idle
        elif [ "$1" = revoked ]; then
            systemctl stop observer-full-install.socket
            probe RevokedFull
            [ ! -d "$dir/claimed" ]
            [ ! -e /opt/observer-full ]
        else
            if [ "$1" = conflict ]; then
                mkdir -m 0700 /var/lib/tailscale
            else
                printf x >> "$dir/observer-full-linux-amd64.zip"
            fi
            as_receiver python3 -I -B - <<'PY'
import socket
with socket.socket(socket.AF_UNIX) as s:
    s.settimeout(7)
    s.connect('/run/observer-full-install/request.sock')
    with open('/run/observer-full-install/offer', 'rb') as f:
        s.sendall(f.read())
    s.shutdown(socket.SHUT_WR)
    if s.recv(32) != b'accepted\n':
        raise RuntimeError('no claim receipt')
PY
            for n in $(seq 1 30); do
                if [ -d "$dir/failed" ]; then break; fi
                sleep 1
            done
            [ -d "$dir/failed" ]
            [ ! -e "$dir/done" ]
            [ ! -e /opt/observer-full ]
            [ ! -e /var/lib/observer-tailscaled ]
            if [ "$1" = conflict ]; then [ -z "$(ls -A /var/lib/tailscale)" ]; fi
        fi
        [ ! -S "$dir/request.sock" ]
        refuse --allow-web-full
        ;;
    *) exit 2 ;;
esac
printf 'OFFLINE_PASS %s\n' "$1"
