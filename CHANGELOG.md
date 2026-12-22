[English](CHANGELOG.md) | [简体中文](docs/zh-CN/CHANGELOG.md)

# Changelog

All notable changes to Tailnet Observer will be documented in this file.  
Format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](docs/VERSIONING.md).

---

## [Unreleased]

### Fixed

- [Mihomo and FlClash profile reloads](docs/adr/0043-ephemeral-outbound-reload.md) no longer sign out a matching ephemeral Tailscale outbound when the old profile is released, even without inbound rules. In a [Scheme A Android field test](test/phase3b/ANDROID-SUBSCRIPTION-2026-12-17.md#0009-常规-apk-方案-a-实网复测), retries after two HTTP 503 responses preserved all three samples without duplicates.
- [Embedded probes and link history](docs/adr/0040-embedded-sample-clock.md) now use a common sampling time when ordering probes and path changes. This prevents valid probes from disappearing during collection. The server and dashboard also preserve sub-millisecond query boundaries so sample counts and traffic totals agree.
- [Windows Full driver checks](test/phase3c/MSI-READBACK-2026-12-16.md) now distinguish a missing or mismatched file from an untrusted signature or unavailable revocation information. Verification still requires both the expected file hash and a trusted signature in the local cache.

### Changed

- [Windows Full](docs/adr/0046-windows-server-full.md) recognizes Windows Server 2022 and 2025 x64 with Desktop Experience in the installer, migration checks and desktop controls. Domain controllers and Server Core remain outside the compatibility scope. Existing client installations still block a clean install.

- [Android field validation](docs/adr/0042-android-device-eligibility.md) accepts rooted and unrooted devices. Both the original and enhanced apps must run with ordinary app privileges on the same device. Test reports record how each build was installed and which privileges it used.
- [Mihomo and FlClash profile reloads](docs/adr/0035-inbound-profile-handoff.md) can keep a ready, direct Tailscale outbound and its unchanged TCP listeners when the identity, network settings and trust roots match. Changing the rules closes prior forwards. A full restart still requires a fresh connection.

### Added

- The [Windows same-device trial](docs/adr/0048-windows-preserve-identity.md) adds `--preserve-identity` for eligible unattended clients on 1.104.7 and 1.106.4. A [signed Server 2025 trial](test/phase3c/PRESERVE-SERVER-2026-12-20.md) kept the original node, addresses, names, account, tags and settings without another sign-in. The recovery service finished rollback after the first attempt returned `recovering`. Both RDP port probes timed out initially and passed in the next five rounds.
- The Windows migration tool recognizes the original client's equivalent four-entry directory permissions. A subsequent CLI change reports failed recovery attempts and can check the same run for up to 30 seconds after an original-client readiness timeout. This follow-up was tested locally and is absent from the field build.

- [Embedded enrollment and measurements](docs/PHASE3B-EMBEDDED.md) support single-use invitations, local references to device credentials, bounded adaptive probes and an independent history view. Protected fallback uploads require a compatible host and a separate grant. Upgrade the Server first and back up all private state before the collector store moves to v3.
- A separate [Windows x64 migration build](deploy/full/WINDOWS-MIGRATION.md) verifies independently signed payloads and preserves the original installation during a 15-minute trial. A [Server 2025 field test](test/phase3c/SERVER-2026-12-20.md#真实切换与显式回退) verified a fresh login, RDP port connectivity and explicit rollback. Reboot recovery and live timeout tests remain open. The source now lets status and identity checks wait up to two seconds for the writer lock.

- Added [observer-migrate](deploy/full/MIGRATION.md) to the Linux amd64 Full kit for supported systemd installations. It keeps the original client, takes private backups, requires a separate login and restores the original service if checks fail or the trial expires. Live host validation is pending.
- Added a [Linux amd64 Full development kit](docs/PHASE3A-FULL.md) with a pinned core patch, systemd and isolated Compose examples, a read-only local check and a separate private writer. The private Web and CLI show per-path traffic and transitions. Full and Lite need independent grants. Back up the service before migrating monitoring data to v4 and collector grants to v3. System VPN operation and migration still need field verification.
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
