[English](README.md) | [简体中文](docs/zh-CN/README.md)

# Tailnet Observer

On a clean Linux x86_64 systemd host, the [private installer](docs/SYSTEMD.md) prepares Server and Full together by default. Sign in to Tailscale once through Full and pair Server in host mode to share that device and its address. An active system client is preserved. For an existing receiver, an administrator can authorize one local installation and select **Settings → Install Full on this server** in the private dashboard. Starting the VPN and switching an existing receiver are separate operations.

On a new native Linux installation, the [receiver](docs/SERVER-MODES.md) prefers the host's verified Tailscale identity. Use `server-init DIR --mode standalone` for a dedicated node. Existing installations keep their current identity. After pairing the other mode, use `server-mode DIR switch host` or `server-mode DIR switch standalone` and restart the receiver. Accounts, collector approvals and history stay with their respective profiles.

In host mode, an administrator can enable **Settings → Collect on this receiver**. Choose Lite for the stock daemon or Full for the enhanced core. [Traffic by purpose](docs/PRIVATE-RUNTIME.md#用途统计) separates business, monitoring and mixed directions. [Change receiver](docs/SERVER-MODES.md#4-保持原客户端目录并更换接收端) verifies a fresh grant before selecting a new destination and keeps the previous queue available for rollback.

The private [network overview](docs/PRIVATE-RUNTIME.md#网络概览与设置) combines the observations of all authorized collectors. It counts each visible node and active direction once. **Collector overview** keeps each source’s history and diagnostics separate. Open the topology and select a node to filter its links and open a small connection card. Choose **View details** to navigate. Admins can manage viewer accounts and compatible reporting intervals. Each browser controls its refresh rate, language and theme. Probe loss counts timeouts among measured requests, with no estimate for missing samples.

New and migrated installations now share the Observer client on each platform. See [Windows desktop](desktop/README.md#新装与迁移后的客户端) and [Linux desktop and CLI](deploy/full/README.md#打开客户端). On Windows, the tray opens a searchable device list and local VPN controls. Closing the window keeps collection running when the tray is available. Quitting Desktop stops its collector and leaves the VPN service running. A new machine needs official sign-in. A compatible local migration can retain identity and settings after explicit verification. These changes are under development and require separate release checks.

> **Phase 3 development builds.** [Embedded](docs/PHASE3B-EMBEDDED.md) can enroll over the private network and run diagnostics within a fixed budget. The dashboard separates probe results from selected paths.
>
> [Windows Full monitoring](desktop/README.md#在向导或客户端配置监控) can be configured in the single-file installer or in Tailnet Observer Desktop. An existing, verified Full installation can add the desktop client without another migration. Enter the private receiver address and have an administrator verify both IDs and approve the request. The client starts collecting automatically after approval. In [network topology](docs/PRIVATE-RUNTIME.md#全网拓扑), click a node to see which collectors observed it and open each history separately.
>
> Windows Full targets Tailscale 1.106.6. Use the digest for your exact build. The [21h test record](test/phase3c/ENROLLMENT-2026-12-22.md#安装包) applies to that build alone. Review the [compatibility checks](deploy/full/WINDOWS-MIGRATION.md#图形安装与恢复). Update the receiver before switching collectors. The x64 setup detects existing clients, preserves the original files and offers a timed trial with rollback. A [Server 2025 migration](test/phase3c/SETUP-2026-12-21.md#server-2025-正式确认) from 1.104.7 kept the same node and addresses. Existing migrations use their own verified recovery components. The first 1.106.6 build rejected its own snapshot and rolled back.
>
> [Windows Full](desktop/README.md) recognizes Windows 10/11 and Windows Server 2022/2025 x64 with Desktop Experience. Server Core and domain controllers are excluded. An existing Tailscale installation blocks a fresh install. On a standalone Server 2025 host, both [fresh sign-in](test/phase3c/SERVER-2026-12-20.md#真实切换与显式回退) and [same-device migration](test/phase3c/PRESERVE-SERVER-2026-12-20.md) returned to the original client. The second trial kept the node ID and both IP addresses. The first RDP port check after rollback timed out on both addresses. Five subsequent checks succeeded. Full acceptance is pending for each platform.
>
> The [Linux amd64 Full kit](docs/PHASE3A-FULL.md) bundles a patched system VPN, its CLI, a separate optional collector and a [local migration tool](deploy/full/MIGRATION.md) for supported systemd hosts. Matching 1.106.4 file-based installations can try same-device handoff. A separate mode supports signing in again. Verification failure and confirmation timeout trigger rollback. The private dashboard can show selected paths, changes and encrypted bytes and packets by direction. [Local checks](test/phase3a/LOCAL-2026-12-14.md) cover synthetic telemetry and package contents. An [isolated Docker field test](test/phase3a/DOCKER-2026-12-14.md) verified private uploads, separate link histories and traffic counters for direct IPv4 and DERP. Some probes timed out. Direct IPv6, Peer Relay, standalone Linux, migration, rollback and performance still need field tests.
>
> The [private runtime](docs/PRIVATE-RUNTIME.md) pairs one Windows Lite collector with a [Linux systemd service](docs/SYSTEMD.md). It defaults to HTTP over a verified Tailnet path (Scheme A). Optional HTTPS (Scheme C) requires your own domain and a public CA certificate. [Manual pairing and a service restart](test/phase2/PRIVATE-RUNTIME-2026-12-13.md) passed on real hosts. Scheme A also supports first-time pairing through Talus Connect 0.5.0. [Temporary Scheme C nodes](test/phase2/SCHEME-C-2026-12-14.md) passed IPv4 and IPv6 tests with Talus Connect 0.6.0. Initial automated pairing for a persistent node and long-term operation still need verification.
>
> The Linux kit embeds a [private dashboard](web/README.md). Sign in from the paired reader to search by Tailscale machine name, stable ID or IP. Filter online and offline nodes and check key expiry separately from link activity. Update the Server before Lite to receive [these fields](docs/adr/0014-lite-node-presence.md).
> Open **采集器** to [add Windows or Linux Lite devices](docs/PRIVATE-RUNTIME.md#多采集器接入) to the existing service. Approve each writer separately. The paired reader can switch sources, compare the two directions in the [link matrix](docs/adr/0016-private-collectors.md) and open each source’s history. A missing reverse observation stays unknown. Use `lite-collectors` to check coverage and `lite-links` to read one source. Add `--list` to include names and IDs.
>
> Use [diagnostics and history](docs/PRIVATE-RUNTIME.md#基础诊断和自检) to check expired keys, review repeated relay transitions, and compare 24 hours, 7 days or custom time ranges. The [Server upgrade](docs/SYSTEMD.md#更新停止和恢复) keeps retained observations and migrates monitoring data to v4 and collector grants to v3. Back up the complete service state first. Run `go run ./cmd/observer-cli doctor` for a local status check. The [Scheme A field test](test/phase0/SCHEME-A-CROSS-HOST-2026-12-12.md) covers the private data path. See [Scheme C verification](docs/SCHEME-C-FIELD-TEST.md) for public certificate requirements.
>
> [Read-only Web and fallback uploads](docs/TUNNEL.md) are separate opt-ins. Both default to off. The Linux Server needs isolated listeners. Lite clients on Windows and Linux and supported Embedded hosts require a separate, short-lived grant before sending any batch through the public HTTPS route. Embedded also requires host-protected DNS and HTTPS connections. The [public HTTPS test](test/phase2/TUNNEL-2026-12-14.md) used synthetic data and simulated private connection failures. The [v3 upgrade](test/phase2/PRIVATE-UPGRADE-2026-12-14.md) kept the live service private.
>
> The [Phase 2 checklist](docs/PHASE2-EXIT-REVIEW.md) still requires a Scheme A test on a Tailnet with both MagicDNS and HTTPS Certificates disabled.
>
> See the [Phase 0 conditional exit](docs/PHASE0-EXIT-REVIEW.md), [Phase 1 protocol and SDK](docs/adr/0003-phase1-protocol-sdk-freeze.md) and [roadmap](docs/ROADMAP.md).

Tailnet Observer is an open-source, self-hosted, Tailnet-native network observability, fault diagnostics, and DERP infrastructure management platform. Version `v1.0` targets **official Tailscale** (with `ControlPlaneProvider` abstraction reserved for Headscale in `P1`), delivering three agent modes (**Agent Lite**, **Agent Full** including a Windows desktop client, and **Agent Embedded** for Mihomo / FlClash) alongside an optional standalone **DERP Manager / Runner**.

---

## Planned release artifacts

One tag identifies **one version**. Choose your product, then your platform. A new Beta tag starts a read-only preflight. Stable tags need a manual preflight on `main`. Both produce plans. See the [release guide](docs/RELEASING.md) and [download page template](.github/release-template.md).

| I want to… | Product | Choose |
|---|---|---|
| Connect a Windows PC and see traffic by peer | [Windows Full](desktop/README.md) | x64 EXE for a new install or migration |
| Run the enhanced VPN core on Linux | Linux Full | Linux amd64 or arm64, subject to the compatibility matrix included with the release |
| Use a phone with the existing FlClash interface | FlClash Observer | Android arm64-v8a APK |
| Set up a monitoring dashboard | Observer Server | One Linux receiver for the network, with the Web UI included |

**Docker** · The [default Compose deployment](deploy/docker/README.md) shares one isolated Full node with Server. Standalone Server, Lite, and a separate Full collector remain available. A manual [GHCR workflow](.github/workflows/ghcr.yml) can publish four Linux amd64/arm64 development indexes for a verified main commit. Normal CI and release checks stay read-only. Check [deployment requirements](docs/DEPLOYMENT.md) and the signed inventory before production use.

<details>
<summary>Keep an existing VPN, use other tools or verify a download</summary>

- **Lite** collects read-only data from an existing Tailscale client on Linux, Docker or Windows. A standalone Windows **MSI** is for clean Full installs only.
- **Mihomo** uses the existing outbound `tsnet`. The **CLI** provides queries, diagnostics and self-checks.
- **DERP Manager** and **Runner** are planned for independently authorized relay management. Runner belongs only on managed relay hosts.
- Use the signed manifest, checksums, license notices, SBOM and corresponding source archives for the selected release.

</details>

---

## Documentation Index

| Document | Purpose |
|---|---|
| [PRD.md](PRD.md) | **Sole authoritative requirements baseline** (`v1.4`, Chinese; IDs `D01–D10`, `T1–T81`, `AT01–AT35`, `G01–G08`, `A01–A14`) |
| [AGENTS.md](AGENTS.md) | Mandatory rules for AI coding agents & contributors |
| [CONTRIBUTING.md](CONTRIBUTING.md) ([中文](docs/zh-CN/CONTRIBUTING.md)) | Branching, commits, PR review, and doc-sync checklist |
| [SECURITY.md](SECURITY.md) ([中文](docs/zh-CN/SECURITY.md)) | Trust boundaries, A/C & Origin isolation, subscription trust, 24h/7d SLA |
| [CHANGELOG.md](CHANGELOG.md) ([中文](docs/zh-CN/CHANGELOG.md)) | Release and baseline change log |
| [docs/VERSIONING.md](docs/VERSIONING.md) | SemVer, component/protocol/DB compatibility, release signing & rollback rules |
| [docs/RELEASING.md](docs/RELEASING.md) | Beta and stable workflows, package counts, annotated tag templates and changelog examples |
| [docs/DOCS.md](docs/DOCS.md) | Bilingual documentation rules, ID references, and link checks |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | System topology, Go package boundaries, A/C dialers, storage & session matrix |
| [docs/PROTOCOL.md](docs/PROTOCOL.md) | Telemetry envelope (`schema_version`), `T77` clock estimation, `T78` arbitration |
| [docs/DERP.md](docs/DERP.md) | Manager/Runner isolation, HuJSON/ETag publishing, `T80` Dead Man's Switch |
| [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md) | Deployment profiles, Scheme A vs. Scheme C, FlClash subscription config |
| [docs/UPSTREAM.md](docs/UPSTREAM.md) | Four isolated upstream patch tracks & license compliance matrix |
| [docs/TESTING.md](docs/TESTING.md) | `G01–G08`, `AT01–AT35` traceability, test-authoring & coverage rules |
| [docs/ROADMAP.md](docs/ROADMAP.md) | Phase 0–6 roadmap and prioritized Phase 0 execution plan |
| [docs/adr/README.md](docs/adr/README.md) | Architecture Decision Records (ADRs) |

---

## Repository Structure

```text
.
├── PRD.md                    # Sole authoritative PRD (v1.4)
├── AGENTS.md                 # Mandatory engineering & safety red lines
├── CONTRIBUTING.md           # Contribution & PR workflow (English)
├── SECURITY.md               # Security boundaries & vulnerability SLA (English)
├── CHANGELOG.md              # Changelog (English)
├── .golangci.yml             # golangci-lint v2 rules
├── go.mod                    # Root Go module, including SQLite storage
├── integrations/tsnetserver/ # Separate module for the private server and Windows Lite runtime
├── cmd/                      # Binary entrypoints (server, lite, full, manager, runner, cli)
├── pkg/                      # Shared protocol & non-blocking Observer SDK
├── internal/                 # Strictly isolated internal domains
├── web/                      # Embedded private dashboard (Vue 3, TypeScript, Vite, ECharts)
├── desktop/                  # Windows Full desktop client (Wails and Vue)
├── upstream/                 # 4 isolated upstream patch tracks
├── deploy/                   # Docker Compose & systemd templates
├── docs/                     # Engineering specs, ADRs & Chinese docs (docs/zh-CN/)
├── scripts/                  # Doc & CI verification scripts
└── test/                     # Automated boundary tests (arch/) & Phase 0 evidence (phase0/)
```

---

## Local Toolchain & Checks

- The root module requires Go `1.26.1+`. The private runtime uses Go `1.27.4`.
- **Web** builds with Node.js 24 and npm. See the [dashboard guide](web/README.md).
- **Git**: `2.40+`

Run local verification before every commit:

```powershell
gofmt -l .
go vet ./...
go test ./...
go test -race ./...
powershell -ExecutionPolicy Bypass -File scripts/check-docs.ps1
```

---

## License Status (TBD)

Per [PRD.md](PRD.md) (`11.4` and `A10`), the final project license (`MIT` recommended for `pkg/sdk`, `MIT` or `Apache-2.0` for the main repository) and upstream distribution obligations (Tailscale BSD-3-Clause, Mihomo/FlClash GPL-3.0, Windows `wintun.dll`) will be finalized after full dependency and trademark review by the project maintainer before adding `LICENSE` and `NOTICE`.
