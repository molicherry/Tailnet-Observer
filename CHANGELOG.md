[English](CHANGELOG.md) | [简体中文](docs/zh-CN/CHANGELOG.md)

# Changelog

All notable changes to Tailnet Observer will be documented in this file.  
Format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](docs/VERSIONING.md).

---

## [Unreleased]

### Setup and monitoring

- Administrators can remove any collector, including the first paired Lite writer or the last active source. Removal preserves dashboard access, other collectors and retained history. The default view favors recent samples. Back up `collectors.sqlite` and `collectors.bound` together. [Migration notes](docs/adr/0139-peer-collector-grants.md).
- Added a separate [offline ARM64 BusyBox kit](deploy/full/busybox/README.md) for Linux Full. An administrator can install and verify the programs without switching the existing VPN, signing in or enabling collection.
- Added a [managed BusyBox kit](deploy/full/busybox/BUSYBOX.md) for reviewed ARM64 appliances. It reuses a matching offline installation and provides a timed trial, boot recovery and optional background reporting under a dedicated account. Preparation leaves the VPN and boot entry alone.
- The managed kit can now try Full 1.106.6 with the same node on the [verified ARM64 1.106.4 build](docs/adr/0137-busybox-preserve-1064.md). Check eligibility with `plan --preserve`. A sign-in request or an identity mismatch during the trial triggers rollback. Creating another node still requires an explicit choice.
- On older ARM64 kernels the BusyBox watchdog can now [open a connection to the verified receiver](docs/adr/0138-busybox-collector-socket.md) for the unprivileged collector. An existing installation awaiting its first registration can verify connectivity before updating the monitoring components. The VPN stays running.

- The Windows Full 25j private candidate recognizes the signed 25i desktop. [In-place updates](docs/adr/0134-windows-update-readiness.md) allow up to 60 seconds while the same verified service reports startup progress. After a failed switch, setup checks the previous installation and connection independently and reports the reason for stopping separately.
- The [25i private candidate](docs/adr/0133-windows-25i-inventory.md) recognizes both 25h desktop inventories and keeps existing recovery records with their original signed program. The VPN core remains unchanged.
- A [guided Windows setup](docs/adr/0132-guided-setup-sync.md) recommends an action based on the existing installation. Desktop setup, network service changes and optional data sync are separate decisions. Diagnostics stay available on demand.
- Windows Desktop shows a single sync status, the last confirmed delivery and whether sync continues after exit. First launch and navigation never submit a request.
- Administrators can [replace an existing grant](docs/adr/0131-collector-replacement.md) when approving a request for the same device and mode. The change preserves history and rolls back if either step fails. Earlier servers retain the original two-step procedure.

These changes are in source only. The 25h R4 installer is unchanged. Windows sign-off remains pending.

### Private alert center (25m development)

- Private dashboard administrators can review, acknowledge and mute [evidence-based alerts](docs/ALERTS.md). Monitoring runs while the browser is closed. Optional outbound HTTPS sends aggregate counts only and requires host configuration and explicit administrator consent.

### Local path presets (25l development)

- Full clients on Windows, Android and Linux can save the current peer and relay selection for review after a restart. Applying a preset still requires consent. Automatic mode compares simultaneous direct and selected-relay probes when samples are sufficient. See the [path guide](docs/PRIVATE-PATH.md#keep-a-preset-on-this-device).

### Android Full receiver selection (25k development)

- On first use, look for a private receiver among up to four eligible peers. Discovery sends an anonymous challenge. Registration still requires an explicit choice. After approval, temporary outages can be retried against the original receiver without relaxing checks or redirecting reports. Device testing remains pending. See the [Android guide](docs/ANDROID-FULL.md#可选私网上报).

### Linux Full upgrades (25j development)

- Linux Full now builds from the same 1.106.6 sources as Windows and Android. Deploy a compatible receiver first. A separate, signed authorization binds an installed kit to its replacement. Linux amd64 with systemd can stage a trial, check the existing identity, and revert unconfirmed changes. Live upgrade and reboot validation are pending. See the [operator guide](deploy/full/README.md#试用升级).

### Windows Full update checks (25i development)

- A build can pin an HTTPS channel and a second signing identity. In Diagnostics, check manually or opt in to daily checks, then approve the download and opening the existing setup wizard separately. The desktop verifies the channel, exact version and installer before use. Unconfigured builds stay offline. No production channel has been published. See the [channel contract](docs/VERSIONING.md#windows-full-更新渠道).

### Windows Full background collection (25h development)

- A pending desktop enrollment can resume after a temporary interruption without creating another request or extending the approval window. Both the desktop and the background service respect server retry delays during enrollment.

- Private dashboard administrators can open report details to compare sample and receipt times for up to four retained snapshots. Use this alongside the [Windows service checks](test/phase3c/BACKGROUND-25H.md) to distinguish fresh reports from queued data. It cannot establish a reboot or measure network delay.
- An optional service can report without an open desktop. It needs an updated Windows Full core and unattended mode. Its local read channel cannot select a VPN profile or change preferences. It requires separate approval and keeps its own protected queue. The desktop shows approval, retries and receipt times. [Boot and recovery acceptance](test/phase3c/BACKGROUND-25H.md) is pending.

### Windows Full ownership transfer (25g)

- The installer can [transfer an existing migration](deploy/full/WINDOWS-MIGRATION.md) to an independent installation after confirmation. A new migration can opt in before the trial. The original client is removed only as part of the guarded handoff.
- Pending Windows file operations block conversion before the VPN is stopped. A successful rollback checks the previous service and restores it if necessary. See the [scope of the Server 2025 test](test/phase3c/OWNERSHIP-25G.md).

### Per-peer path selection in Full

- Windows, Linux and standalone Android Full add [manual and automatic private relay selection](docs/PRIVATE-PATH.md). Both endpoints opt in locally. Automatic mode compares round-trip delay, missed probes and jitter, then favors direct again after recovery.
- Clients display candidate measurements and private packet counters. The dashboard cannot change these choices. Device and release acceptance are pending.

### Private relay and client enrollment

- The [default Compose project](deploy/docker/README.en.md) now uses two multi-platform images. Server includes the VPN and collector commands. DERP includes the private forwarder, Manager and Runner.
- Added [private relay management](docs/PRIVATE-DERP.md), local approval and time-limited start/stop trials. Management alone leaves routing, public listeners and control-plane policy unchanged.
- Sign in once per host in the default Docker setup. Full supplies the primary relay and management bridge with a network identity. A remote runner signs its own requests without a VPN profile. Existing independently enrolled roles have separate compatibility files.
- Added interactive node Auth Key enrollment for new Windows, Linux and Android Full clients, containerized Full, first-time standalone Server and private relay identities. Monitoring remains separately authorized.

### Standalone Android preview

- [Android Full](docs/ANDROID-FULL.md) uses the same pinned Tailscale 1.106.6 core as Windows Full. The ARM64 preview adds per-profile network preferences, connection history, optional probes, notifications, account switching, Taildrop, Taildrive and same-signer upgrades. The receiver accepts both Android writer revisions.
- Android Full now stops collection and probes when the receiver revokes access. The VPN stays connected. A new request requires user action and cannot replay the previous grant’s backlog. See the [Android 10 test record](test/android/FULL-24F.md).
- Verified app startup, navigation and VPN consent on Android 10. Reporting tests used an in-memory transport. Live sign-in and tunnel traffic are pending. FlClash development is paused.

### Full connection quality

- Search Windows connections by the current route or relay name. The desktop and dashboard label heartbeat samples separately when their path differs from the current route or multiple paths contributed.
- The Windows connection quality summary now shows each peer's current route alongside interval measurements. Windows and Linux Full identify a confirmed DERP node or peer relay. The private dashboard keeps relay names separate by direction and observation time. Traffic totals remain grouped by path type. See [relay evidence](docs/adr/0081-observed-relays.md).
- The private collector list shows each reporting client's Observer build. Clients show their own version and the receiver version from a verified private receipt. Older clients and reports without a version remain unidentified. See [upgrade order](docs/VERSIONING.md).
- Windows and Linux Full now show estimated inbound tunnel loss, heartbeat RTT and jitter locally. The private dashboard shows these separately from active probe results. Missing evidence stays blank.
- Upgrade the receiver first. It backs up the monitoring database before upgrading to v5. The new Full daemon and collector negotiate passive observations with the receiver. [Compatibility and rollback](docs/VERSIONING.md) apply.
- The signed Windows installer now offers [in-place updates](docs/adr/0077-windows-managed-refresh.md) for supported clean installations and devices that switched from the official client to independent Full. It also retains the [original migration path](docs/adr/0076-windows-full-core-refresh.md). The wizard identifies the installation, prepares the update while the VPN stays online, then asks before interrupting the connection. Verify normal use within 15 minutes to keep the new core. Canceling or leaving the update unconfirmed triggers rollback. A matching core only needs desktop maintenance.

### Licensing

- Adopted the [MIT License](LICENSE) for the project's original code and documentation, including the SDK. Added [attributions](NOTICE) and copies of the [upstream license texts](upstream/README.md).

### Linux receiver

- Added [local collection](docs/PRIVATE-RUNTIME.md#接收端本机采集) under a separate administrator grant, checked the Linux listener and daemon identity, and separated business, monitoring and mixed usage. Collector rebinds verify registration before switching and retain the old profile and queue for rollback.

- [Prepare Server and Full together](docs/SYSTEMD.md) on new native x86_64 hosts. Support an explicit Server-only installation and a one-use, locally authorized Full installation from private settings. An offline Full installation keeps host mode selected during initial setup.

- Prefer the verified host node on a fresh native installation, keep standalone tsnet for isolated deployments and support [switching between paired profiles](docs/SERVER-MODES.md) on restart. Startup checks protect the previous selection. The private dashboard identifies the active mode and labels mixed host traffic.

### CI and release checks

- Added a combined Full and Server Compose project and a [manual GHCR development workflow](.github/workflows/ghcr.yml). Only its publication job can push commit tags for the two verified indexes.

- Grouped the release draft by use case. Signed inventories drive platform links and optional downloads. An unarchived Beta has no download draft.
- Added a [Linux multi-platform image workflow](deploy/docker/README.md) for Server, Lite and the two Full components. CI checks amd64 and arm64 locally on the runner without publishing images. DERP Manager remains a GA requirement.
- Documented the [release procedure](docs/RELEASING.md), the purpose and count of delivery files, and separate annotated tag messages for Beta and stable versions.
- Added a [CI acceptance report](docs/CI.md) that ties the required jobs, targeted Go tests, dependency scans and acceptance matrix to the tested commit. The job summary shows package coverage separately from field acceptance.
- Added separate read-only Beta and stable workflows. Beta plans use Pre-release and never request Latest. Stable plans require a clean scan, independent signature and P0 evidence. Neither workflow creates tags, publishes assets or deploys software.

### Full clients and private dashboard

- Windows Full keeps a [15-minute path timeline](docs/adr/0078-windows-path-timeline.md) in memory while the desktop runs in the tray. Select a minute to inspect brief switches. The client distinguishes a first direct connection from a return to direct and uses a neutral label if the earlier history is incomplete.
- Windows setup verifies all ten desktop files from 24a before an in-place update and keeps that version for rollback. The packaging check rejects older frontend assets that lack the timeline.

- Windows Full shows [connection quality](docs/adr/0074-windows-link-health.md) on the overview and beside the measured peer. Optional ICMP measurements show latency, jitter, timeouts and the number of valid probes. Traffic counters alone cannot establish packet loss. Setup recognizes the signed 23d desktop for upgrade and rollback and includes the project license and notices in the desktop build record.

- The Windows [device directory](docs/adr/0067-inline-device-directory.md) now opens inside the main window. Filter active peers and see their current paths next to their online status. Search, filtering and copying stay in native controls. Refreshes preserve a selection by identity and clear it if the device disappears. Setup can verify and archive the complete signed 23c desktop.

- Windows Full can [alternate probes between two approved peers](docs/adr/0068-paired-focus-and-quality.md) within one shared hourly budget. The desktop and private dashboard show per-direction RTT, jitter and probe loss trends. Gaps stay visible. Passive collection remains the default.

- The private [event view](docs/adr/0069-private-event-evidence.md) lists reported path changes and confirmed probe timeouts from the last hour, grouped by source and direction. Selecting a local path event in Windows Full opens the peer's connection details in the same window. Historical observations do not establish an outage.

- Windows Full can [remember a monitoring choice](docs/adr/0066-windows-monitor-startup.md) for each local user, Tailscale profile, receiver and grant. On launch it checks current authorization before collecting passively. Stopping a session leaves the startup choice intact. The installer now recognizes the signed 23b desktop.

- The Windows sidebar shows the verified local Tailscale device name and keeps it out of diagnostic exports. [Windows setup](docs/adr/0065-windows-independent-install.md) can ask a verified older desktop, including 23a, to exit before updating it. A separate maintenance action checks whether a confirmed migration from the official 1.106.6 x64 MSI can switch to independent installation. Live conversion and recovery still need disposable-host testing.

- Windows Full now opens one page per sidebar item. The overview links to recent traffic and device status. Help explains window behavior and diagnostic results. The installer recognizes the complete signed 22e desktop for an in-place desktop update.

- [Windows Full](desktop/README.md) now shows sent and received bytes and packet counts for each recent peer and the local total over the same sampling interval. Filtering keeps the total intact. Missing samples stay visibly unknown.
- The Connections view links to the full device list when authorized. Its sidebar entry stays visible when the client cannot verify a connection. Local diagnostics remain accessible without exposing stale peer information.
- The [private overview](docs/adr/0058-overview-and-local-ui.md) combines observations from all collectors and keeps per-collector views available separately. Select a topology node to see its connections, then open details from its card.
- [Windows Full](docs/adr/0061-windows-connections-and-sharing.md) shows active and recent peers, observed path changes, traffic rates and optional ICMP results. The sidebar collapses and automatic updates preserve focus and expanded rows. The new searchable measurement picker distinguishes cancellation from errors.
- Windows Full adds personal Taildrop transfers, session-based Taildrive sharing and switching between accounts already signed in by the same Windows user. Switching stops this client's collection and shares. Live cross-device acceptance is still pending.
- The [single-file installer](docs/adr/0060-windows-setup-launch.md) explains startup verification failures and supports updating recognized desktop builds on an existing Full installation without migrating the VPN again.
- New and migrated systems use the same Observer client per platform. Windows gains tray actions and a reversible sign-in shortcut. Linux adds a local CLI, GTK 3 controls and a same-device handoff trial for compatible 1.106.4 installations.
- Added a clickable network preview, node cards that retain the filter, Chinese and English display preferences, themes, refresh options, private reporting intervals and viewer accounts. Back up the private Web database before upgrading from v1 to v2. The public origin keeps its separate v1 database.
- Added encrypted traffic deltas by direction, optional local Full echo measurements, and server-side timeout ratios, RTT percentiles and jitter. Missing or ineligible measurements do not count as losses. See [ADR-0056](docs/adr/0056-private-settings-and-client.md) and [ADR-0057](docs/adr/0057-linux-observer-client.md).

### Fixed

- [Network topology](docs/adr/0050-private-network-topology.md) keeps each collector's observations and history links separate. Dragging the graph no longer opens a node.
- [Windows Full setup](docs/adr/0051-windows-setup-steps.md) now waits for a choice on the installation method page, including after returning from diagnostics. Merely moving focus to a radio button could select a method and enable Next.
- [Windows Full setup and recovery](docs/adr/0054-windows-stock-revision.md) now recognize the verified x64 Tailscale service reporting `1.106.6-1`. If setup previously prepared a supported kit without starting a trial, it can update the idle recovery service with separate consent. This step keeps Tailscale running and preserves both sets of files.
- [Windows Full setup](deploy/full/WINDOWS-MIGRATION.md#只读诊断窗口) combines installation and diagnostics in one executable. The wizard distinguishes a service revision such as `1.106.6-1` from an identity failure and lets users copy redacted findings from all three pages. The installer includes its signed manifest, build record and licenses. Existing recovery programs keep their original compatibility limits.
- [Windows Full setup](deploy/full/WINDOWS-MIGRATION.md#上次检查失败或连接中断) distinguishes a prepared installation from a recorded trial, checks unattended mode before staging and explains why an option is unavailable. The new recovery build covers [14 original versions](docs/adr/0052-windows-prepared-retry.md) in isolated state and rollback tests. Existing recovery programs keep their original limits.

- [Mihomo and FlClash profile reloads](docs/adr/0043-ephemeral-outbound-reload.md) no longer sign out a matching ephemeral Tailscale outbound when the old profile is released, even without inbound rules. In a [Scheme A Android field test](test/phase3b/ANDROID-SUBSCRIPTION-2026-12-17.md#0009-常规-apk-方案-a-实网复测), retries after two HTTP 503 responses preserved all three samples without duplicates.
- [Embedded probes and link history](docs/adr/0040-embedded-sample-clock.md) now use a common sampling time when ordering probes and path changes. This prevents valid probes from disappearing during collection. The server and dashboard also preserve sub-millisecond query boundaries so sample counts and traffic totals agree.
- [Windows Full driver checks](test/phase3c/MSI-READBACK-2026-12-16.md) now distinguish a missing or mismatched file from an untrusted signature or unavailable revocation information. Verification still requires both the expected file hash and a trusted signature in the local cache.

### Changed

- [Windows Full](docs/adr/0049-windows-full-1066-setup.md) now builds against Tailscale 1.106.6. The receiver accepts both Windows revisions while retaining the Linux and Embedded pins. Deploy the receiver first. The [x64 setup](deploy/full/WINDOWS-MIGRATION.md#图形安装与恢复) provides a read-only preview and an independently verified installer for clean hosts, same-device trials and recovery. [Isolated tests](test/phase3c/SETUP-2026-12-21.md) cover three source versions. The corrected recovery tool verified the Windows snapshot revision and [kept the original identity on Server 2025](test/phase3c/SETUP-2026-12-21.md#server-2025-正式确认) after a remote desktop login and application checks. Broader platform acceptance remains open.
- [Windows Full](docs/adr/0046-windows-server-full.md) recognizes Windows Server 2022 and 2025 x64 with Desktop Experience in the installer, migration checks and desktop controls. Domain controllers and Server Core remain outside the compatibility scope. Existing client installations still block a clean install.

- [Android field validation](docs/adr/0042-android-device-eligibility.md) accepts rooted and unrooted devices. Both the original and enhanced apps must run with ordinary app privileges on the same device. Test reports record how each build was installed and which privileges it used.
- [Mihomo and FlClash profile reloads](docs/adr/0035-inbound-profile-handoff.md) can keep a ready, direct Tailscale outbound and its unchanged TCP listeners when the identity, network settings and trust roots match. Changing the rules closes prior forwards. A full restart still requires a fresh connection.

### Added

- [Windows Full](docs/adr/0055-windows-full-enrollment.md) now offers monitoring setup after installation or confirmed migration. Existing installations can add the desktop client from the same installer without switching VPN services. Enter the private server address, match both IDs on the dashboard and approve the request. Collection starts automatically after approval and continues in the tray until the user exits.
- The [Linux Full kit](deploy/full/README.md) now includes a read-only check and an explicit `setup.sh prepare` step for new x86_64 systemd hosts. It installs the files and service units, leaving network activation and collector enrollment to the operator.

- The [private network map](docs/adr/0050-private-network-topology.md) shows the directions reported by all authorized collectors together. Each observation retains its own freshness, path and history. Unobserved reverse directions remain unknown.
- The [Windows Full x64 setup wizard](docs/adr/0051-windows-setup-steps.md) lets first-time users install directly. Eligible existing clients can choose a same-device migration or reopen a recovery record. The read-only preview cannot start installation.

- The [Windows same-device trial](docs/adr/0048-windows-preserve-identity.md) adds `--preserve-identity` for eligible unattended clients on 1.104.7 and 1.106.4. A [signed Server 2025 trial](test/phase3c/PRESERVE-SERVER-2026-12-20.md) kept the original node, addresses, names, account, tags and settings without another sign-in. The recovery service finished rollback after the first attempt returned `recovering`. Both RDP port probes timed out initially and passed in the next five rounds.
- The Windows migration tool recognizes the original client's equivalent four-entry directory permissions. A subsequent CLI change reports failed recovery attempts and can check the same run for up to 30 seconds after an original-client readiness timeout. This follow-up was tested locally and is absent from the field build.

- [Embedded enrollment and measurements](docs/PHASE3B-EMBEDDED.md) support single-use invitations, local references to device credentials, bounded adaptive probes and an independent history view. Protected fallback uploads require a compatible host and a separate grant. Back up all private state before upgrading the Server.
- A separate [Windows x64 migration build](deploy/full/WINDOWS-MIGRATION.md) verifies independently signed payloads and preserves the original installation during a 15-minute trial. A [Server 2025 field test](test/phase3c/SERVER-2026-12-20.md#真实切换与显式回退) verified a fresh login, RDP port connectivity and explicit rollback. Reboot recovery and live timeout tests remain open. The source now lets status and identity checks wait up to two seconds for the writer lock.

- Added [observer-migrate](deploy/full/MIGRATION.md) to the Linux amd64 Full kit for supported systemd installations. It keeps the original client, takes private backups, requires a separate login and restores the original service if checks fail or the trial expires. Live host validation is pending.
- Added a [Linux amd64 Full development kit](docs/PHASE3A-FULL.md) with a pinned core patch, systemd and isolated Compose examples, a read-only local check and a separate private writer. The private Web and CLI show per-path traffic and transitions. Full and Lite need independent grants. Back up the service before migrating monitoring data and collector grants. System VPN operation and migration still need field verification.
- Added independent [Tunnel listeners](docs/TUNNEL.md) for the read-only dashboard and authenticated fallback batches. Both default to off. Registered Lite clients can opt in after a private ACK. Three consecutive verified connection failures trigger HTTPS fallback. See the [isolation checks](test/phase2/TUNNEL-2026-12-14.md) and [private runtime upgrade](test/phase2/PRIVATE-UPGRADE-2026-12-14.md).
- Added [passive diagnostics](docs/adr/0017-lite-diagnostics.md), credential-free private transport checks and a local CLI. The [v3 monitoring database](docs/adr/0018-history-rollups.md) supports weekly and custom ranges, tiered retention and late-sample repair. Back up the entire service state before upgrading. [Scheme C field checks](docs/adr/0019-transient-field-identity.md) can use a dedicated transient Linux identity.
- The [private kit](docs/SYSTEMD.md) now preserves the Linux binary's execute bit when built on Windows. Its offline check verifies Unix file permissions and content hashes.
- The [private Linux service](docs/adr/0016-private-collectors.md) accepts additional writer-only Lite clients on Windows and Linux. Approve, deny and revoke each application from the paired dashboard or service account. The reader can switch sources and compare independent outbound and reverse samples. Back up the new `collectors.sqlite` authorization store with the private state.
- Added a [single-collector topology and directional matrix](docs/adr/0015-lite-link-views.md), private read APIs and the Windows `lite-links` command. Monitoring traffic stays separate from business links. Existing collectors can keep reporting after the server upgrade.
- The private dashboard uses [Tailscale machine names](docs/adr/0014-lite-node-presence.md) and separates online, offline and unknown states from link activity. Expired keys have their own marker and filter. Upgrade Server before Lite. Older snapshots keep their names or ID fallback and show unknown status.
- Added [24-hour directional Lite history](docs/adr/0013-lite-link-history.md), hourly and minute views, coverage, observed path changes and a read-only `lite-history` command. [Server schema v2](docs/SYSTEMD.md) backs up v1 before migration. Older servers require a matching backup. The Web account store is unchanged.
- Embedded a [private dashboard](web/README.md) in the Linux kit. The paired reader can initialize a password account with a time-limited browser approval and view the latest Lite snapshot, node list and directional evidence. Stale paths expire independently of collector contact.
- Added a [private runtime](docs/PRIVATE-RUNTIME.md) for one Windows Lite collector and a [Linux systemd service](docs/SYSTEMD.md). Lite samples every 30 seconds by default, buffers unsent batches in a bounded SQLite queue and retries with the original capture time. [Manual pairing and service restart](test/phase2/PRIVATE-RUNTIME-2026-12-13.md) passed on real hosts. Added an optional Scheme A pairing launcher for Talus Connect 0.5.0.
- Added [Scheme C field checks](docs/SCHEME-C-FIELD-TEST.md) with Linux certificate preflight, explicit HTTPS pairing and direct Tailnet IPv4 or IPv6 dialing. [Both address families passed a public CA field check](test/phase2/SCHEME-C-2026-12-14.md) using HTTP-01 issuance. DNS-01 renewal remains unverified.
- Added [`field-auto` for Scheme A testing](docs/SCHEME-A-FIELD-TEST.md) with the optional Talus Connect SSH adapter. The [Windows Lite to Linux test](test/phase0/SCHEME-A-CROSS-HOST-2026-12-12.md) verified registration, snapshot upload and readback, access control, replay and cleanup. The snapshot persisted after the server reopened its listener and SQLite database.
- Added a [private tsnet server prototype](integrations/tsnetserver/README.md), an opt-in local WhoIs check and a [Windows service host and readiness check](test/phase0/g04-windows-full/LOCAL-SERVICE.md). The Windows `live-check` command uses an ephemeral server node and the existing Lite client to exercise Scheme A. Full VPN support is pending.
- Started Phase 2 with [passive Lite snapshots and local SQLite import](docs/PHASE2-LOCAL.md), node queries and private HTTP tests with simulated peer identity. Added a [read-only Android and Windows build inventory](test/phase0/LOCAL-CHECK.md).
- Added owner-only Windows ACLs for SDK spool files and verification before writes. Unix uses mode `0600`.
- Converged Phase 0 duplicated helpers (`T40` secret redaction, `T77` monotonic/two-way clock estimation, Tailnet IP / FakeIP validation) into pure-stdlib `pkg/protocol` and recorded [ADR-0003](docs/adr/0003-phase1-protocol-sdk-freeze.md).
- Froze Protocol v1 data models, idempotent batch framing, single-Tailnet binding, and decoupled `observer` vs. `proxies[].inbounds` (`T81`) configuration in `pkg/protocol`.
- Implemented non-blocking read-only `pkg/sdk` (`CoreObserverAdapter`, `SystemDial` wrapper, bounded zero-I/O-under-lock memory/disk spool queue, fail-closed Scheme A/C verified dialer, `HTTPUploader`, `ProbeGovernance` `T79`, `TargetIsolatedClient` `T73`), and extended [test/arch/boundary_test.go](test/arch/boundary_test.go) to forbid `(*tsnet.Server).Sys()` coupling in `pkg/sdk`.
- Authoritative product baseline [PRD.md](PRD.md) (`v1.4`, IDs `D01–D10`, `T1–T81`, `AT01–AT35`, `G01–G08`, `A01–A14`), including [ADR-0002](docs/adr/0002-tailscale-inbound-forwarding.md) Embedded Tailscale TCP loopback inbound forwarding (`T81`, `AT35`) and archived patch `upstream/mihomo/0002-tailscale-inbound-forwarding.patch`.
- Mandatory agent and contributor constraints in [AGENTS.md](AGENTS.md) and automated Go AST package boundary & TLS guard in [test/arch/boundary_test.go](test/arch/boundary_test.go).
- Engineering baseline specs: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md), [docs/PROTOCOL.md](docs/PROTOCOL.md), [docs/DERP.md](docs/DERP.md), [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md), [docs/UPSTREAM.md](docs/UPSTREAM.md), [docs/TESTING.md](docs/TESTING.md), [docs/ROADMAP.md](docs/ROADMAP.md), [docs/VERSIONING.md](docs/VERSIONING.md), [docs/DOCS.md](docs/DOCS.md), and [docs/adr/](docs/adr/README.md).
- Bilingual public documentation (`README.md`, `CONTRIBUTING.md`, `SECURITY.md`, `CHANGELOG.md`) with Chinese counterparts under `docs/zh-CN/`.
- Phase 0 Go module & package scaffolds (`cmd/`, `pkg/`, `internal/`), `test/phase0/` template, `.golangci.yml`, `scripts/check-docs.ps1`, and GitHub Actions CI workflow.
