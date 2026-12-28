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

1. Find `primary` on the private relay page. The runner polls about every 10 seconds. Compare **Last heartbeat** with **Last relay check**. Both must be less than 45 seconds old. A missing check or one more than five seconds ahead of receipt cannot authorize an action or settle a trial. Check both hosts’ clocks if this persists. The meter keeps previous totals and starts a new interval with the next valid reading. See [ADR-0115](adr/0115-relay-check-time.md). If the runner cannot reach the relay process, the node is unavailable. A management outage does not by itself stop forwarding.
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

If the local relay cannot save a rollback, it requests the previous state and retries the journal write before accepting another operation. Restore the private volume's space and permissions. Keep the process running if possible. An unwritten rollback decision exists only in memory. After a restart, check the last saved trial, its original deadline and observed service state. A failed write supplies no rollback receipt. See [ADR-0114](adr/0114-runner-rollback-write.md).

### Verify forwarding

On a **different** Linux node running kernel-mode Tailscale in the same tailnet, use a non-root account with read access to the local Tailscale API. Use the verified matching `observer-derp` executable. Set `relay_ipv4` to the relay address checked on the dashboard. This command uses the host LocalAPI and the Tailscale interface. It requires a separate test peer with that interface.

```sh
observer-derp probe "$relay_ipv4:33433"
```

Expect `sessions=2`, `packets=2`, `bytes=2048` and a `round_trip_ns` field. Check the corresponding increase on the dashboard. Two independent sessions on one test device each send one random 1 KiB frame. Received and forwarded bytes each increase by 2048. The number of active sessions can be zero by the next sample. Counters reset on a new listener. Check the listener start time before comparing samples.

`round_trip_ns` measures the combined time for the two sequential transfers and payload checks, in nanoseconds. Timing begins after both sessions are established and includes application processing. Use observations from the actual business connection to assess its latency, loss and path.

### Compare private relays from two Full clients

This local development feature works on Windows and Linux, including mixed pairs. Both clients need the system tunnel. Choose only devices independently verified to run Observer DERP. Opening the page sends no probes. The server cannot run a survey for you.

1. In **Private relays → Compare relays from both endpoints**, choose **Generate survey command**. The browser creates a one-use code locally. Select the text or download the Linux template.
2. Within five minutes, use the same code at both ends and choose the same one or two sites. Never paste a key or login link.
   - **Windows Full** requires an approved desktop collector to be running. In **Diagnostics and version → Private relay check**, select the sites, enable the paired record and enter the code. Start the test and confirm the devices in the Windows prompt. Expand the comparison record within five minutes. Cancel or leave the page to stop an ongoing test. Monitoring continues. See [the Windows design](adr/0099-windows-private-survey.md).
   - **Linux Full** requires a confirmed installation and a configured collector. Replace `RELAY_IPV4` in the generated command with a verified tailnet IPv4 address. Append a second address if needed. Run as administrator. Press Ctrl+C to cancel.
3. Paste the two JSON records into the comparison boxes. For Linux use the final output line. Matching uses per-comparison references, so reversing the order of candidates is fine. The browser does not upload or persist records. They link devices within this comparison and do not authenticate the sender or the clock. Clear the view and use a new code next time.

For a local test only, leave the paired record off on Windows or use `sudo /opt/observer-full/bin/tailnet-observer survey --confirm RELAY_IPV4` on Linux. The device itself, the monitoring receiver, special addresses, hostnames, arbitrary ports and offline peers are ineligible. Only the existing tunnel on TCP 33433 is used. An administrator can disable Full surveys, focus echo and peer checks with the marker `%ProgramData%\Tailnet Observer\no-probes` on Windows or `/etc/tailnet-observer.no-probes` on Linux. Tests can keep NAT mappings alive or change the underlying path. They do not select a route.

Each candidate consumes one session in the shared echo ledger, even if interrupted. Limits are two concurrent sessions, twelve per hour and five minutes between uses of the same target. Within nine seconds each site gets one pair of connections and up to three rounds. Each round verifies two 1024-byte payloads in opposite directions between two sessions **on one device**. Timings exclude handshake and verification overhead. Timeouts, missing answers and sub-tick completions do not count as measured packet loss or zero RTT.

With three valid timings at both ends, the estimate is half the sum of the two medians. It assumes symmetric paths and ignores differences in queuing and retransmission. It is neither a business measurement nor proof that either device uses that relay. See [ADR-0092](adr/0092-local-relay-survey.md) for limits and validation status.

A [low-confidence R11 clue](adr/0097-paired-site-timeouts.md) appears if both survey windows overlap and the same site times out on both devices before the first round or during its verification. Check local clocks and the two intervals. If another site completes three rounds on both devices, check access, verification and network paths to the affected site first. Without that comparison, shared access or network conditions could also explain both timeouts. A survey cannot establish a site outage.

### Check usage for the billing period

Private dashboard administrators can set a GiB limit, direction, monthly start day and fixed UTC offset in **Private relays → Set quota**. By default the dashboard counts outbound forwarding from the first of each UTC month. A limit of zero turns reminders off. Short months use their last day and the original setting applies again the following month. Changing the settings recalculates the period from retained observations. Notices at 70%, 90% and 100% neither stop forwarding nor create a Manager request.

The standard Linux server with the private dashboard reads the local Manager every 20 seconds even when no browser is open. Only successive readings for the same node and configuration revision count. A listener restart, a decreasing counter, a known interruption or an interval over 90 seconds establishes a new baseline. A sample crossing the period boundary is never prorated, so usage in the first seconds of a new period can be missed. Coverage uses elapsed time in this period. A dash means no consecutive readings. An old reading is historical only. Check the quota again after a configuration revision changes.

- The top counters cover the current listener lifetime. Period totals include path probes. Bidirectional accounting adds received and forwarded bytes separately. Interface overhead and provider billing remain unknown. Reconcile these with your provider separately.
- The receiver's private `relay-usage.sqlite` holds settings and 15-minute increments for 35 days. Include it in a backup for the same receiver scope. Without it accounting starts again from a new baseline. Link history cannot reconstruct site totals. If readings are unavailable, check the Manager socket and file permissions. Forwarding continues independently.

See [ADR-0091](adr/0091-private-relay-usage.md) and [PRD](../PRD.md) T50 and AT22.

### Compare a link before and after a change

On the private dashboard, go to the node, open path history for a business link and select **DERP before and after**. Pick the local minute when the change happened, then choose 1, 3, 6, 12, 24 or 72 hours on each side. Both periods must fit inside the most recent seven days. The server reads both periods together for the same collector and peer.

Check coverage before comparing the two sides. A break in the counters, a reset or an interval that straddles the change cannot be split between them. The selected-path share uses known time. The traffic share uses measured bytes across **all** DERP sites. It cannot prove that one specific relay carried those bytes or caused an improvement.

Only Disco replies marked DERP contribute to relay RTT. The probe records do not include the region of each reply. A preferred region or an adjacent path snapshot cannot fill this gap. Even a simultaneous increase on several links is insufficient for R05 in [PRD §6.7](../PRD.md). ICMP and passive heartbeats are separate. A dash means there is insufficient evidence.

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

The private relay waits up to one minute for the first login page. The eight-minute limit for browser enrollment includes that minute. A shorter caller deadline takes precedence. A result received at the deadline is too late. If the terminal reports a timeout, check the device list and local enrollment status before starting another attempt. An approval in the browser can outlive a failed local attempt.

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

## Back up Manager history

On Linux, use the dedicated Manager account and the `operator` command above. First resolve open requests, trials and rollback checks. These local commands run without a network connection. They cannot be called by the dashboard or a Runner.

```sh
operator control-backup create
```

Save the returned 64-character `id` separately as `snapshot_id`. Preserve the corresponding `history-<id>.json` in the Manager state volume and keep a protected copy elsewhere. Keep the directory at 0700 and the file at 0600 under the Manager account. The ID checks content integrity. Whoever controls both the file and its ID can replace them.

```sh
operator control-backup verify "$snapshot_id"
operator control-backup restore-copy "$snapshot_id"
```

The second command writes a new `control-<id>.restore` in `/var/lib/observer-manager`. It never replaces `control.json`. Existing output names stop the operation. Keep a verified copy and its ID instead of repeating a completed write. If a write or readback fails, inspect the outputs before proceeding.

The copy retains terminal plans and the bounded audit history. Endpoints, counters and old health reports are discarded. Each site must report again and new actions require independent approval. Before considering activation, stop the writers and independently reconcile the current Manager, Runner and relay journals. If there is an outstanding trial or uncertainty, leave the live state intact. A history snapshot cannot restore identities, configuration, replay protection, pending rollback records or the Server database. See [ADR-0108](adr/0108-manager-history-backup.md) for the recovery boundary.

## Stop and recover

Resolve pending trials first. Run `site stop pull derp` on the remote host. To withdraw the bridge, run `hub stop bridge` on the first host and restore the original Manager command with the default Compose configuration. Preserve state and history. Stop writers before backing up manager-state, derp-state and the two dedicated link directories. Keep the original owners and mode 0700. Do not restore old Unix sockets. Device removal and data deletion are separate decisions. Check dependencies before decommissioning.
