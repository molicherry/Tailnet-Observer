#!/bin/bash
# Local inventory review or separate publisher. See deploy/full/WINDOWS-MIGRATION.md.
# Never run programs from the build or take a signing key from an argument.
set -euo pipefail
set -C
umask 077
ulimit -c 0
export LC_ALL=C PATH=/usr/bin:/bin

die() { printf '%s\n' "$1" >&2; exit 1; }
digest() { sha256sum -- "$1" | cut -d ' ' -f 1; }

check_inventory() {
    local kind="$1" list="$2" file
    local expected=(BUILD.txt Go-LICENSE.txt Sys-LICENSE.txt WinIO-LICENSE.txt observer-migrate.exe)
    if [[ "$kind" == Full ]]; then
        expected=(BUILD.txt Desktop-Notices.txt Go-LICENSE.txt Observer-Desktop.exe
            Tailscale-LICENSE.txt Tailscale-Notices.md Tailscale-PATENTS.txt Tailscale-Windows.md
            Wails-LICENSE.txt Wintun-LICENSE.txt observer-agent-full.exe observer-doctor.exe
            tailscale.exe tailscaled.exe wintun.dll)
    fi
    [[ -f "$list" && ! -L "$list" && $(wc -c < "$list") -le 32768 ]] || die 'invalid inventory'
    local line
    {
        for file in "${expected[@]}"; do
            IFS= read -r line || die 'missing member'
            [[ ${#line} == $((66 + ${#file})) && ${line:0:64} =~ ^[0-9a-f]{64}$ && ${line:64} == "  $file" ]] || die 'unexpected member'
            if [[ "$file" == wintun.dll ]]; then
                [[ ${line:0:64} == e5da8447dc2c320edc0fc52fa01885c103de8c118481f683643cacc3220dafce ]] || die 'incorrect driver'
            fi
        done
        if IFS= read -r line || [[ -n "$line" ]]; then die 'trailing data'; fi
    } < "$list"
    # Bash read discards NULs. Require byte-for-byte canonical input.
    [[ $(tr -d '\000' < "$list" | wc -c) == $(wc -c < "$list") ]] || die 'invalid byte'
}

describe() {
    local version="$full_version"
    if [[ "$1" == Recovery ]]; then version='v0.0.0-dev.recovery'; fi
    printf 'Tailnet Observer Windows Full v1\nversion=%s\narch=amd64\nsha256sums=%s\n' "$version" "$2"
}

check_pair() {
    local dir="$1" kind expected actual sum
    for kind in Full Recovery; do
        expected="$2"
        if [[ "$kind" == Recovery ]]; then expected="$3"; fi
        check_inventory "$kind" "$dir/$kind.sha256"
        sum=$(digest "$dir/$kind.sha256")
        actual=$(describe "$kind" "$sum" | sha256sum | cut -d ' ' -f 1)
        [[ "$actual" == "$expected" ]] || die 'manifest disagrees with approved digest'
    done
}

private_path() {
    [[ ! -L "$1" && "$(realpath -e -- "$1")" == "$1" ]] || die 'unexpected path'
    if [[ "$2" == dir ]]; then
        [[ -d "$1" && $(stat -c %u:%g:%a -- "$1") == 0:0:700 ]] || die 'unsafe directory'
    else
        [[ -f "$1" && $(stat -c %u:%g:%a:%h -- "$1") == 0:0:600:1 ]] || die 'unsafe file'
    fi
}

[[ $# == 4 && "$3" =~ ^[a-f0-9]{64}$ && "$4" =~ ^[a-f0-9]{64}$ ]] || die 'expected operation, source and two approved manifest digests'
case "$1" in
    check|sign) full_version='v0.0.0-dev.migration' ;;
    check-preserve|sign-preserve) full_version='v0.0.0-dev.preserve' ;;
    *) die 'unrecognized operation' ;;
esac
if [[ "$1" == check || "$1" == check-preserve ]]; then
    # This mode never accesses publisher state, including on the build host.
    check_pair "$2" "$3" "$4"
    echo 'Inventories and target digests match.'
    exit 0
fi
[[ ( "$1" == sign || "$1" == sign-preserve ) && "$2" =~ ^[a-f0-9]{64}$ && $EUID == 0 ]] || die 'publisher approval required'
[[ $(readlink /proc/self/ns/net) != "$(readlink /proc/1/ns/net)" ]] || die 'isolate network first'
awk 'NR > 2 && $1 != "lo:" {exit 1}' /proc/net/dev || die 'only isolated loopback allowed'
base=/var/lib/tailnet-observer-signing
root="$base/windows-migration"
if [[ "$1" == sign-preserve ]]; then root="$base/windows-preserve"; fi
dir="$root/${4:0:12}"
if [[ "$1" == sign-preserve ]]; then dir="$root/preserve-${3:0:12}-${4:0:12}"; fi
for d in "$base" "$root" "$root/authority" "$dir"; do private_path "$d" dir; done
key="$root/authority/release.key"
pub="$root/authority/release.pub.pem"
for f in "$key" "$pub" "$dir/Full.manifest" "$dir/Recovery.manifest"; do private_path "$f" file; done
fp=$(openssl pkey -pubin -in "$pub" -outform DER | sha256sum | cut -d ' ' -f 1)
[[ "$fp" == "$2" ]] || die 'untrusted public key'
for kind in Full Recovery; do
    path="$dir/$kind.manifest"
    expected="$3"
    if [[ "$kind" == Recovery ]]; then expected="$4"; fi
    [[ $(wc -c < "$path") -le 512 && $(digest "$path") == "$expected" ]] || die 'wrong approved manifest'
    sum=$(sed -n '4s/^sha256sums=//p' "$path")
    [[ "$sum" =~ ^[a-f0-9]{64}$ ]] || die 'invalid digest'
    describe "$kind" "$sum" | cmp -s - "$path" || die 'incorrect target or noncanonical manifest'
done
out="$dir/signed"
mkdir -m 700 -- "$out"
for kind in Full Recovery; do
    expected="$3"
    if [[ "$kind" == Recovery ]]; then expected="$4"; fi
    cp -- "$dir/$kind.manifest" "$out/$kind.manifest"
    [[ $(digest "$out/$kind.manifest") == "$expected" ]] || die 'changed signing input'
    openssl pkeyutl -sign -rawin -inkey "$key" -in "$out/$kind.manifest" -out "$out/$kind.sig"
    openssl pkeyutl -verify -rawin -pubin -inkey "$pub" -in "$out/$kind.manifest" -sigfile "$out/$kind.sig" >/dev/null
    [[ $(wc -c < "$out/$kind.sig") == 64 ]] || die 'invalid signature'
done
for kind in Full Recovery; do
    od -An -v -tx1 "$out/$kind.sig" | tr -d ' \n' > "$dir/$kind.sig.hex"
done
printf '%s\n' "$fp" "$3" "$4" > "$out/verified.sha256"
echo 'Verified both detached migration signatures.'
