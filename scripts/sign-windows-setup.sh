#!/bin/bash
# Offline publisher for one MSI or one launcher. No key path or data is
# accepted from the build. The independently reviewed manifest is the input.
set -euo pipefail
set -C
umask 077
ulimit -c 0
export LC_ALL=C PATH=/usr/bin:/bin

die() { printf '%s\n' "$1" >&2; exit 1; }
digest() { sha256sum -- "$1" | cut -d ' ' -f 1; }
safe() {
    [[ ! -L "$1" && "$(realpath -e -- "$1")" == "$1" ]] || die 'unexpected path'
    if [[ "$2" == dir ]]; then
        [[ -d "$1" && $(stat -c %u:%g:%a -- "$1") == 0:0:700 ]] || die 'unsafe directory'
    else
        [[ -f "$1" && $(stat -c %u:%g:%a:%h -- "$1") == 0:0:600:1 ]] || die 'unsafe file'
    fi
}
describe() {
    printf 'Tailnet Observer Windows Full v1\nversion=%s\narch=amd64\nsha256sums=%s\n' "$version" "$1"
}

[[ $# == 4 && "$4" =~ ^[a-f0-9]{64}$ ]] || die 'expected operation, role, inventory or public fingerprint, and manifest digest'
case "$2" in
    setup)
        version=v0.0.0-dev.setup
        files=(BUILD.txt Go-LICENSE.txt Observer-Setup-x64.exe Sys-LICENSE.txt)
        ;;
    msi)
        version=v0.0.0-dev
        files=(BUILD.txt Observer-Setup-x64.cdx.json Observer-Setup-x64.msi)
        ;;
    *) die 'unexpected signing role' ;;
esac

if [[ "$1" == check ]]; then
    # Also works on a build machine with no publisher directories or keys.
    list="$3"
    [[ -f "$list" && ! -L "$list" && $(wc -c < "$list") -le 1024 ]] || die 'invalid inventory'
    {
        for file in "${files[@]}"; do
            IFS= read -r line || die 'missing member'
            [[ ${#line} == $((66 + ${#file})) && ${line:0:64} =~ ^[0-9a-f]{64}$ && ${line:64} == "  $file" ]] || die 'unexpected member'
            printf '%s\n' "$line"
        done
        if IFS= read -r line || [[ -n "$line" ]]; then die 'trailing data'; fi
    } < "$list" | cmp -s - "$list" || die 'inventory mismatch'
    [[ $(describe "$(digest "$list")" | sha256sum | cut -d ' ' -f 1) == "$4" ]] || die 'manifest digest mismatch'
    echo 'Inventory and target digest match.'
    exit 0
fi

[[ "$1" == sign && "$3" =~ ^[a-f0-9]{64}$ && $EUID == 0 ]] || die 'publisher approval required'
net=$(readlink /proc/self/ns/net)
host=$(readlink /proc/1/ns/net)
[[ -n "$net" && -n "$host" && "$net" != "$host" ]] || die 'isolate network first'
awk 'NR>2 {if ($1!="lo:") exit 1; seen++} END {if(seen!=1) exit 1}' /proc/net/dev || die 'isolated loopback required'
base=/var/lib/tailnet-observer-signing
root="$base/windows-$2"
dir="$root/$2-${4:0:16}"
for d in "$base" "$root" "$root/authority" "$dir"; do safe "$d" dir; done
key="$root/authority/release.key"
pub="$root/authority/release.pub.pem"
for f in "$key" "$pub" "$dir/$2.manifest"; do safe "$f" file; done
fp=$(openssl pkey -pubin -in "$pub" -outform DER | sha256sum | cut -d ' ' -f 1)
[[ "$fp" == "$3" ]] || die 'untrusted public key'
path="$dir/$2.manifest"
[[ $(wc -c < "$path") -le 512 && $(digest "$path") == "$4" ]] || die 'wrong approved manifest'
sum=$(sed -n '4s/^sha256sums=//p' "$path")
[[ "$sum" =~ ^[a-f0-9]{64}$ ]] || die 'invalid digest'
describe "$sum" | cmp -s - "$path" || die 'incorrect target or noncanonical manifest'
out="$dir/signed"
mkdir -m 700 -- "$out"
cp -- "$path" "$out/$2.manifest"
[[ $(digest "$out/$2.manifest") == "$4" ]] || die 'changed signing input'
openssl pkeyutl -sign -rawin -inkey "$key" -in "$out/$2.manifest" -out "$out/$2.sig"
openssl pkeyutl -verify -rawin -pubin -inkey "$pub" -in "$out/$2.manifest" -sigfile "$out/$2.sig" >/dev/null
[[ $(wc -c < "$out/$2.sig") == 64 ]] || die 'invalid signature'
od -An -v -tx1 "$out/$2.sig" | tr -d ' \n' > "$dir/$2.sig.hex"
printf '%s\n' "$fp" "$4" > "$out/verified.sha256"
echo 'Verified the detached signature.'
