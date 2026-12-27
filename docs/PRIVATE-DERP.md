[English](PRIVATE-DERP.md) | [简体中文](zh-CN/PRIVATE-DERP.md)

# Run a private relay inside one tailnet

This development preview follows [PRD](../PRD.md) D06, D10, T26, T40, T46, T52, T53, T69, T70, T76, T80 and [ADR-0086](adr/0086-derp-product-boundary.md).

**What it does.** Observer can forward DERP frames through an existing encrypted tailnet connection. The relay checks local membership proofs before accepting a session and rejects devices shared in from another network. An administrator can inspect status, sessions and traffic in Server, and request a change. Approval and confirmation belong to a separate Manager process with a local operator.

**Where it fits.** Both endpoints need an existing tailnet path. The private service cannot bootstrap a disconnected tailnet. It leaves Tailscale Policy, the DERP map and existing connections unchanged. To use a private relay for a specific connection, [configure both Full clients](PRIVATE-PATH.md) for manual or quality-based switching. A successful frame test demonstrates private forwarding only. It says nothing about whether another connection used the relay or improved.

## One host

Follow the [Docker guide](../deploy/docker/README.en.md#combined-deployment) to set `images`, `project` and `observer_compose`, pair the reader and start the stack. Sign in once on Full. Server, the primary relay and the optional bridge share that node. They keep separate permissions and application state. Manager and the local runner have no network access. See [ADR-0088](adr/0088-shared-relay-identity.md).

```sh
observer_compose exec manager observer-derp-manager status
```

Check that `primary` reports `running`. Signing out of Full interrupts both forwarding and remote management. Stopping only the forwarding listener leaves management available. For an existing independent relay, see [compatibility deployments](#compatibility-deployments).

| Component | Interface | What to check |
| --- | --- | --- |
| Dashboard | Existing receiver address, administrator access | Open the private relay page at `#derp` |
| Relay | Its verified tailnet IPv4 address only, TCP 33433 | The relay verifies both the peer address and its node key. Limit access to the intended peers in your tailnet policy |
| Manager | Separate local Unix sockets for operators, Server and Runner | Keep Manager state and approval credentials away from Server |
| Optional management bridge | Tailnet IPv4 TCP 33434 | Only pinned remote runners can pull tasks. Requests and replies are signed |

No public DNS name, external certificate, external STUN or published host port is required. Keep this stack away from tunnels, reverse proxies, Docker sockets and public fallbacks. Leave existing DERP regions and their services intact.

### Review a request

1. Find `primary` on the private relay page. A runner polls about every 10 seconds. Reports at least 45 seconds old are historical. If the runner cannot reach the relay process, the node is unavailable. A management outage does not by itself stop forwarding.
2. Request `preflight` first and `healthcheck` second, handling one at a time. Verify the node name, action, configuration digest, request ID and plan digest. These operations check local service state without sending user traffic.
3. In a trusted operator terminal, run the function and first status check below. Compare the request details with the dashboard before setting shell variables `id` and `digest` to the full verified values. Approve only the intended request, or use `operator reject "$id" "$digest"`.

```sh
operator() {
  observer_compose exec manager observer-derp-manager "$@"
}
operator status
operator approve "$id" "$digest"
operator status
```

An unapproved request expires after 10 minutes. Start and stop operations have a separate five-minute confirmation window from approval. Stopping the relay disconnects its sessions. Once you see `awaiting_commit`, verify the result, run `operator commit "$id" "$digest"` within that window and check for `completed`. Without confirmation the relay restores its previous state using its own journal. Restarts preserve the deadline. Manager shows `rolled_back` only after matching the result with the observed state. During `rollback_pending` or `reconciling`, restore communication and check receipts before acting. Do not reapprove or discard state.

### Verify forwarding

On a **different** Linux node running kernel-mode Tailscale in the same tailnet, use a non-root account with read access to the local Tailscale API. Use the verified matching `observer-derp` executable. Set `relay_ipv4` to the relay address checked on the dashboard. This command uses the host LocalAPI and the Tailscale interface. It requires a separate test peer with that interface.

```sh
observer-derp probe "$relay_ipv4:33433"
```

Expect `sessions=2`, `packets=2`, `bytes=2048` and a `round_trip_ns` field. Check the corresponding increase on the dashboard. Two independent sessions on one test device each send one random 1 KiB frame. Received and forwarded bytes each increase by 2048. The number of active sessions can be zero by the next sample. Counters reset on a new listener. Check the listener start time before comparing samples.

`round_trip_ns` measures the combined time for the two sequential transfers and payload checks, in nanoseconds. Timing begins after both sessions are established and includes application processing. Use observations from the actual business connection to assess its latency, loss and path.

## Manage a second relay

This example uses two different Linux hosts. The first keeps the default stack. The second runs just the relay and a runner that pulls approved work. Preload the same verified DERP image on both hosts and set `images` on each. The example assumes standard Linux Docker UID mapping. Check the effective owners on the host for other setups. Use fresh directories and stop if the path already exists. Never clone, open concurrently or reuse an enrollment across roles.

### 1. Management host

Leave `core` running and reuse the first host's project name. These commands create the bridge application identity and print its public pin. The temporary value `unpaired` is only for parsing the configuration. Never start the bridge with it. The directory creation steps here and below apply only to fresh deployments. If a path exists, stop and check it.

```sh
export OBSERVER_BRIDGE_STATE=/var/lib/observer-link/bridge
test ! -e "$OBSERVER_BRIDGE_STATE" &&
  sudo install -d -m 0700 -o 10007 -g 10007 "$OBSERVER_BRIDGE_STATE"
hub() (
  unset OBSERVER_SERVER_IMAGE OBSERVER_DERP_IMAGE
  docker compose --env-file "$images" -p "$project" \
    -f deploy/docker/compose.yml -f deploy/docker/compose.bridge.yml "$@"
)
OBSERVER_RUNNER_PIN=unpaired hub run --pull never --rm --no-deps bridge identity host manager
```

Send the bridge pin on the last line to the remote operator through a trusted channel. Its format is `name@privateIPv4@deviceIDHash@applicationPublicKey`. Verify that the name is `manager`. Both `read` commands below take verified public pins only. Never enter an Auth Key, private key or OAuth credential.

### 2. Sign in once on the remote host

Use a private terminal on the second Linux host. Choose a unique site name such as `west`. Reserve the names `primary` and `manager`. Run up to the `read` line, paste the bridge pin and press Enter, then run the remaining commands. Skip the last login command on an enrolled site.

```sh
export OBSERVER_RELAY_NAME=west
export OBSERVER_PULL_STATE=/var/lib/observer-link/pull
test ! -e "$OBSERVER_PULL_STATE" &&
  sudo install -d -m 0700 -o 10005 -g 10005 "$OBSERVER_PULL_STATE"
site() (
  unset OBSERVER_DERP_IMAGE
  docker compose --env-file "$images" -p observer-west \
    -f deploy/docker/compose.relay.yml "$@"
)
read -r OBSERVER_MANAGER_PIN
export OBSERVER_MANAGER_PIN
site up -d --pull never derp
site exec derp observer-derp login-web "$OBSERVER_RELAY_NAME"
```

Select the same tailnet as the management host in your browser and approve one device. Wait for confirmation in the terminal. Alternatively, replace `login-web` with `login` on first enrollment and enter a dedicated, short-lived, single-use Tailscale Auth Key at the hidden prompt. Choose only one method. Use an unrecorded terminal. Keep URLs and keys out of arguments, environment variables, tickets and images. Revoke exposed keys in the [admin console](https://tailscale.com/admin/settings/keys) and check the devices they enrolled.

When the relay is online, create a separate application identity for the runner. It uses only a local socket to identify the node and has no network access or VPN state. If the relay is still starting, check its enrollment and bridge pin before retrying the public pin command.

```sh
site run --pull never --rm --no-deps pull identity shared \
  "$OBSERVER_RELAY_NAME" "$OBSERVER_MANAGER_PIN"
```

### 3. Pin the runner on the management host

Send the runner pin to the management host. Check the name `west` and verify that the address matches the remote relay. Only allow the remote relay to connect to TCP 33434 on the management host and designated test peers to reach TCP 33433 on the relay within the tailnet. Once all pending operations are complete, paste the runner pin at the `read` prompt on the management host and start the bridge. This briefly recreates Manager.

```sh
read -r OBSERVER_RUNNER_PIN
export OBSERVER_RUNNER_PIN
hub up -d --no-deps --pull never manager bridge
hub exec manager observer-derp-manager status
```

Finally, start the runner on the remote host.

```sh
site up -d --pull never pull
```

Check for fresh reports from both `primary` and `west`, then repeat the forwarding and management checks. If a device, address or application identity changes, investigate before updating pins on either end. A management outage never extends the confirmation deadline.

## Compatibility deployments

For a separately enrolled primary relay use [compose.independent.yml](../deploy/docker/compose.independent.yml) in place of the default stack. For a separately enrolled bridge pair that file with [compose.bridge-independent.yml](../deploy/docker/compose.bridge-independent.yml). Keep [compose.relay-dual.yml](../deploy/docker/compose.relay-dual.yml) for a remote site that already runs two nodes. Its relay and runner keep their own VPN identities and pins and can be revoked separately.

Keep the original project names, volumes, bind directories, logical names and pins. Existing nodes do not need to sign in again. Never mount a dual-node runner's directory into the single-node version. To change modes, finish or roll back any trial, make backups and bind fresh identities in separate directories. Verify operations before deciding whether to revoke old nodes.

## Stop and recover

Resolve pending trials first. Run `site stop pull derp` on the remote host. To withdraw the bridge, run `hub stop bridge` on the first host and restore the original Manager command with the default Compose configuration. Preserve state and history. Stop writers before backing up manager-state, derp-state and the two dedicated link directories. Keep the original owners and mode 0700. Do not restore old Unix sockets. Device removal and data deletion are separate decisions. Check dependencies before decommissioning.
