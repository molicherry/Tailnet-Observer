[English](ALERTS.md) | [简体中文](zh-CN/ALERTS.md)

# Private alerts

This page describes local development following [ADR-0125](adr/0125-private-alert-center.md) and [PRD](../PRD.md) D06, T14, T37, T40, T50, T67 and AT22. It requires the updated Linux private dashboard. Older receivers have an event timeline but do not serve the alert API.

## Respond to an alert

Open **Alerts** as a private administrator. The worker evaluates observations about every 15 seconds even with the browser closed. Refresh changes only the view. Open a row to compare the observation window, threshold, evidence, confidence and limitations. Follow a link to its history, collector or private relay.

- **Open** lists current issues. Acknowledge handles one incident. A one-hour or one-day mute expires automatically. Neither action can restore service or suppress a new incident after recovery.
- **Stale evidence** keeps unresolved incidents separate from confirmed recoveries. A gap, inactivity, an offline source or a missing reading cannot prove recovery. A partial evaluation is labelled.
- **History** distinguishes recovery, rule changes and a new observation window. A new collector generation, a different direct address family or a gap in latency samples requires a new latency baseline. Once there is enough fresh evidence, previous acknowledgements and mute deadlines stay with the archived incident. Repeated reads do not create incidents. The dashboard resolves names only from authorized sources. It drops inaccessible rows after a grant is revoked.
- **Rules & delivery** controls the four thresholds and a watch list. Only select persistent collectors. Missing reports cannot establish whether a VPN is online. Device key expiry is evaluated separately.

| Check | Default evidence |
| --- | --- |
| Sustained DERP | Known active direct traffic followed by a matched transition and at least 30 s of continuous DERP traffic. Excludes first negotiation and idle time. |
| Frequent transitions | At least 3 journal-matched changes in the latest continuous suffix of up to 12 frames over at most 5 min. Recovery requires 90 s without transitions. |
| Heartbeat RTT | Three consecutive direct heartbeats of at least 100 ms, each exceeding twice the same-path P95 of ≥12 preceding readings. A running incident retains its reference. |
| Inbound gaps | At least 2% of ≥100 settled sequence positions across three continuous, same-path inbound intervals. This estimates tunnel gaps, not application loss. |
| Key health | Current reported expiry within seven days or an explicit expired flag. No expiry data means unknown. |
| Report silence | Only after a first receipt, at least 120 s or three sample periods, whichever is longer. |
| Private relays | Current Manager failure indications, stale runner reports and verified cycle usage at 70%, 90% or 100%. A deliberately stopped service and missing evidence are not treated as a forwarding outage. Counters may differ from provider billing. |

Link rules require fresh Full evidence. They exclude monitoring and mixed traffic, clock warnings, discontinuous generations, unverified changes and incomplete intervals. Concurrent observations can suggest where to look. No diagnosis changes paths, VPN settings or access policy. The private Manager view does not currently supply certificate or STUN findings to this page.

## State and optional outbound notifications

The receiver owns a separate `alerts.sqlite` in its private profile. Preserve its SQLite side files when making a consistent offline backup. The store is bound to the receiver and approved reader. No main schema change is needed. It holds up to 512 open incidents and 512 historical records, expiring after 30 days without an update. A storage failure does not block telemetry. Readers and public origins cannot use these endpoints.

Outbound notifications are **off by default**. Web administrators cannot set the destination. If needed, the service operator must provide an ordinary, single-link file named `alert-destination` in the active private profile, owned by the service user with mode `0600`. It contains exactly two lines, a lowercase DNS hostname and a fixed public IPv4 address. Do not include a scheme, port, path, credential or query. Reload by restarting the receiver in a maintenance window. Check the host and fingerprint under **Rules & delivery** before enabling delivery separately. A different target requires new consent.

The worker posts a single bounded HTTPS request to `/observer/events` on TCP 443 for new unsuppressed openings and recoveries, using the configured address and a certificate verified for the hostname. It does not use DNS, an HTTP proxy, redirects, response content, a retry queue or backfill. The destination sees source egress, approximate time and aggregate counts by rule and state. No node, name, address, measurement or credential is in the JSON body. An example payload for a synthetic incident is shown below.

```json
{"version":"local-1","counts":[{"rule":"inbound_gaps","state":"opened","count":2}]}
```

Check delivery status in the same panel. Turn delivery off there before removing the file. Keep transactions that were already in flight in mind. Delivery failures are separate from local evidence.
