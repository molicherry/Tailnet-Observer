#!/bin/sh
# Separate UIDs, no host IPC, credentials, capabilities, TUN or network.
# Only the three checked linux/amd64 binaries and a test client are mounted.
set -eu
lab="$PWD/build/relay-check"
mkdir -m 0755 "$lab"
for name in observer-derp observer-derp-manager observer-derp-runner; do
  src="build/image-input/amd64/$name"
  install -m 0555 "$src" "$lab/$name"
  cmp "$src" "$lab/$name"
done
CGO_ENABLED=0 go test -mod=readonly -tags=integration,observer_derp_lab -c -o "$lab/receiver.test" ./test/phase4
chmod 0555 "$lab/receiver.test"
cid=$(docker run -d --rm --pull never --read-only --network none --cap-drop ALL \
  --security-opt no-new-privileges:true --pids-limit 96 --memory 256m --cpus 1 \
  --env GOMAXPROCS=2 --user 10004:10004 \
  --mount "type=bind,src=$lab,dst=/lab,readonly" \
  --tmpfs /var/lib/observer-manager:rw,noexec,nodev,nosuid,uid=10004,gid=10004,mode=0700,size=4m \
  --tmpfs /var/lib/observer-derp:rw,noexec,nodev,nosuid,uid=10006,gid=10006,mode=0700,size=4m \
  --tmpfs /run/observer-manager:rw,noexec,nodev,nosuid,uid=10004,gid=10004,mode=0711,size=1m \
  --tmpfs /run/observer-relay:rw,noexec,nodev,nosuid,uid=10006,gid=10006,mode=0711,size=1m \
  alpine:3.20 /lab/observer-derp-manager serve 10002 10005 primary)
trap 'docker stop --time 10 "$cid" >/dev/null' EXIT
docker exec -d --user 10006:10006 "$cid" /lab/observer-derp serve host primary 10005
docker exec -d --user 10005:10005 "$cid" /lab/observer-derp-runner serve primary
docker exec --user 10002:10002 --env OBSERVER_OFFLINE_LAB=1 "$cid" /lab/receiver.test \
  -test.run '^TestServerCanOnlyPropose$' -test.timeout=35s -test.v

operator() {
  docker exec --user 10004:10004 "$cid" /lab/observer-derp-manager "$@"
}
plan=$(operator status | jq -ce '.data.plans | select(length==1) | .[0] |
  select(.node=="primary" and .action=="preflight" and .phase=="awaiting_approval")')
id=$(printf '%s' "$plan" | jq -er '.id')
digest=$(printf '%s' "$plan" | jq -er '.digest')
# A draft must be resolved before snapshotting, even in a disconnected lab.
if operator control-backup create >/dev/null 2>&1; then
  echo "Manager accepted an unresolved request for backup" >&2
  exit 1
else
  test "$?" -eq 1
fi
operator approve "$id" "$digest" | jq -e --arg id "$id" '
  .audit[1].id==$id and .audit[1].actor=="operator" and .audit[1].phase=="approved"' >/dev/null
# There is no daemon here. A successful health claim would be incorrect.
for i in $(seq 1 25); do
  result=$(operator status)
  if printf '%s' "$result" | jq -e --arg id "$id" '
    .data.nodes[0].state=="unverified" and (.data.nodes[0]|has("endpoint")|not) and
    .data.plans[0].id==$id and .data.plans[0].phase=="failed" and
    ([.audit[].actor] == ["server","operator","runner"])' >/dev/null; then
    saved=$(operator control-backup create)
    snapshot=$(printf '%s' "$saved" | jq -er 'select(.operation=="create" and .plans==1 and .entries==3 and .nodes==1) |
      .id | select(test("^[a-f0-9]{64}$"))')
    operator control-backup verify "$snapshot" | jq -e --arg key "$snapshot" '
      .operation=="verify" and .id==$key and .format=="observer-manager-history-v1"' >/dev/null
    for who in 10002:10002 10005:10005 10006:10006; do
      if docker exec --user "$who" "$cid" /lab/observer-derp-manager control-backup verify "$snapshot" >/dev/null 2>&1; then
        echo "A non-Manager role accessed protected Manager history" >&2
        exit 1
      else
        test "$?" -eq 1
      fi
    done
    operator control-backup restore-copy "$snapshot" | jq -e --arg key "$snapshot" '
      .operation=="restore-copy" and .id==$key' >/dev/null
    if operator control-backup restore-copy "$snapshot" >/dev/null 2>&1; then
      echo "The recovery copy was overwritten" >&2
      exit 1
    else
      test "$?" -eq 1
    fi
    docker exec --user 10004:10004 "$cid" cat "/var/lib/observer-manager/control-$snapshot.restore" |
      jq -e --arg id "$id" '.data.nodes[0].state=="unavailable" and .data.plans[0].id==$id and
        .data.plans[0].phase=="failed" and (.audit|length)==3' >/dev/null
    docker exec --user 10004:10004 "$cid" cat /var/lib/observer-manager/control.json |
      jq -e --arg id "$id" '.data.nodes[0].state=="unverified" and .data.plans[0].id==$id' >/dev/null
    echo "Isolated relay denied forwarding, separated roles and reported failed preflight."
    echo "Manager history required a final decision, private ownership and an unused recovery path."
    exit 0
  fi
  sleep 1
done
echo "Expected a failed preflight acknowledged by the runner" >&2
exit 1
