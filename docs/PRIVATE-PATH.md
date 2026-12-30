[English](PRIVATE-PATH.md) | [简体中文](zh-CN/PRIVATE-PATH.md)

# Prefer direct connections and switch to a private relay when needed

Development preview, off by default. See [PRD](../PRD.md) D04, D06, T23, T26, T40, T45, T46, T67, §9.7 and [ADR-0089](adr/0089-full-private-path.md). Check both endpoints for a build that includes this feature. Older clients, a dashboard update or a relay deployment alone leave application traffic unchanged.

## First connection

Computer A connects to device B. A third device R runs an [Observer private relay](PRIVATE-DERP.md). A and B must already be able to reach each other over the tailnet and connect to R on TCP 33433 from their tailnet addresses. R can share a node with Server.

1. **On B, agree to follow A.** Open A's device details, choose **Assist peer** (配合对端), select R and confirm. Only allow trusted machines that you know run Observer DERP. The list shows visible members. A name in that list does not guarantee a relay service.
2. **On A, choose the policy.** Open B's details, choose **Automatic** (自动择优), select the same R and confirm. To try R immediately, choose **Manual** (手动指定). If both devices choose Assist, neither will initiate a switch.
3. **Verify the result.** Compare the direct and relay probes and check the selected path on each endpoint. Full can show `private/short-name` when the relay is selected. Send data between A and B and check for increasing relay packet counters in both directions. Selection alone does not demonstrate delivery.
4. **Turn it off.** Choose **Default** (默认路径) on each endpoint. Each local change removes the override and stops its probes immediately. The peer falls back on session closure or lease expiry. The normal core can still use an upstream relay when a direct connection is unavailable.

| Platform | Local entry point |
| --- | --- |
| Windows Full | Open 对端连接 and expand a device to select 选择路径, or open 路径选择 on the same page |
| Android Full | 设备 → device details → 连接选路 → 选择连接路径 |
| Linux Full | 设备 → 选路 → 应用选路, or use the local CLI |

Replace each uppercase placeholder below with the member's current tailnet IPv4 address. Use A's address on B and B's address on A.

```sh
# On B
sudo tailnet-observer path A_IP assist R_IP
# On A, choose one
sudo tailnet-observer path B_IP auto R_IP
sudo tailnet-observer path B_IP manual R_IP
# Inspect, then remove the local override
tailnet-observer paths
sudo tailnet-observer path B_IP off
```

## Modes and measurements

| Mode | Outbound behavior |
| --- | --- |
| Default `off` | The upstream core selects a path. No selection probes |
| Automatic `auto` | Compare direct with up to three allowed relays. Move only after sustained degradation and a clear advantage. Prefer direct again once stable |
| Manual `manual` | Prefer one mutually verified relay regardless of ranking. Fall back if unavailable. Resume when verified again |
| Assist peer `assist` | Follow this peer only at an expressly permitted site. Allow up to three |

Two automatic endpoints make independent decisions, so each direction may use a different path. Each core allows up to eight configured peers. A candidate relay cannot itself be a controlled peer. Choices are local to this core session and identity. Select again after a core restart, sign-out or membership invalidation. Closing the desktop window can leave the core running.

**Measurements.** Endpoints first verify a shared choice over the existing PeerAPI. Roughly every two seconds they separately test a known direct endpoint and each paired relay. An unanswered probe times out after 1.5 seconds. For the last ten rounds, RTT is the mean of successful replies. Jitter is the mean absolute difference between adjacent successful RTTs. A timeout breaks adjacency. Unsent probes remain unknown. Probe loss includes timeouts and cannot measure exact application loss or dropped video frames. These additional probes are separate from passive monitoring, collector registration and optional ICMP tests.

**Initial automatic policy.** Lower scores are better. Score = RTT in ms + 2 × jitter in ms + 4 × percentage points of probe loss. For example, 40 ms RTT, 3 ms jitter and 10% loss give 86.

- Require at least six rounds. Consider switching after two direct timeouts, or a mean RTT of at least 120 ms with at least three slow samples, or mean jitter of at least 25 ms with at least three such jumps. Without a known direct endpoint, keep the native selection. Missing samples never count as probe loss.
- A relay needs fresh two-way responses, RTT at most 180 ms, jitter at most 30 ms and at most 5% loss. For comparable scores it must win by both 20 points and 20% for three successive rounds. If too many sent direct probes time out to compute a complete score, a qualifying relay can still win.
- Hold a healthy selected relay for at least 20 seconds. Prefer direct again after four successive healthy decisions (at most 90 ms RTT, 12 ms jitter and 1% loss) or comparable performance without continued degradation. Three clearly better direct decisions can also trigger failback. Each rule requires its own streak. For example, if two healthy rounds are followed by a round where direct is still poor but scores clearly better than the relay, the new count is 1/3. Re-entry has a 20-second cooldown.
- Repeated missed replies, a closed session, an expired lease, queue overload or local revocation override the hold period. Packets in flight can be lost. Switching cannot guarantee a seamless experience or better performance.

## Understanding one automatic decision

With a compatible Full core and client, the path details or `tailnet-observer paths` show [local decision evidence](adr/0103-path-decision-evidence.md). This needs no monitoring enrollment. Votes stay on the local device. Older cores keep the existing status view.

- **No probe sent** means the window recorded no attempt on that path. A **timeout** requires an actual attempt without a timely valid reply. Jitter needs adjacent successful replies. Neither missing samples nor probe timeouts measure application loss.
- **Sampling 4/6** means at least two more rounds are needed for comparison. A slow sample has an RTT of at least 120 ms. A large change is a difference of at least 25 ms between adjacent replies. A different direct endpoint or relay session starts a new window for that path.
- **Available** describes the connection. **Eligible** means the relay meets the quality limits this round. Two sites may both return all ten replies. A site averaging 700 ms is still an option for manual mode but cannot win this automatic comparison.
- **Confirming 2/3** means two consecutive votes for that path. The switch is still pending. Hold and cooldown seconds are estimates at sample time. Reloading adds no votes and a change in conditions may interrupt confirmation. Check the chosen path and increasing packet counts on both devices.

## Keep a preset on this device

After applying a choice, save it on the connection page in Windows, in the Android device detail, or in the Linux path editor. The preset remembers the mode and relay order for up to 30 days. Each local account and network can keep up to eight presets. Opening the client does not activate them. Fill in a preset, verify the peer and relay names, then explicitly apply it. Both peers must still consent.

On Linux, run `tailnet-observer preset save PEER_IP` as the same local user who runs the desktop. Use `tailnet-observer paths` to review matching presets and the current route. Replace the placeholder with the peer's Tailnet IPv4. The command displayed for each preset is a suggestion. Check the devices again before using the privileged path command above. `tailnet-observer preset clear` removes all presets for this identity without changing any connection. The equivalent action in Android is in Settings, and in Windows it is in the path editor.

An unavailable, renamed or replaced member can make a preset unusable. The original manual controls remain available. When comparable probes exist for the selected relay and direct path, automatic mode shows relay minus direct values for RTT, jitter and timeout percentage points. A decrease describes those probes only. See [ADR-0124](adr/0124-full-path-presets.md).

## Troubleshooting

- **Only the default path appears.** Check both Full cores for [patch 0013](../upstream/tailscale/0013-full-private-path.patch) and compatible controls. Check same-tailnet membership, valid identities, inbound permissions, PeerAPI and relay reachability. Local write access to Full is required. Monitoring enrollment is optional.
- **Waiting for the peer.** Make sure both users selected each other and the same relay. Keep public ports closed, retain the existing policy and never send a key to an operator to diagnose this.
- **The relay is slow too.** A→R and R→B use the existing tailnet. Either leg can traverse another upstream relay. This service needs working connectivity for sign-in and bootstrap. Only encrypted transport data to the selected peer can move. The upstream core handles handshakes, discovery and NAT traversal. Default routes, DNS and the official DERP map stay unchanged.
- **Validation limits.** The [local lab](TESTING.md#full-私有路径切换) uses isolated nodes, real encrypted frames and synthetic impairments. Device, signing and long-running application acceptance remain separate.
