[English](README.md) | [简体中文](docs/zh-CN/README.md)

# Tailnet Observer

> **Phase 2 is in progress.** The [local walkthrough](docs/PHASE2-LOCAL.md) covers a passive Lite snapshot, SQLite import and querying saved nodes. Windows Lite passed a [cross-host Scheme A test](test/phase0/SCHEME-A-CROSS-HOST-2026-12-12.md) against the [private tsnet server prototype](integrations/tsnetserver/README.md) on an ephemeral Linux node. The persistent server requires a dedicated, previously enrolled identity. The [Scheme C test kit](docs/SCHEME-C-FIELD-TEST.md) supports HTTPS over Tailnet IPv4 and IPv6. Public CA field verification, the dashboard and release packages are pending.
>
> See the [Phase 0 conditional exit](docs/PHASE0-EXIT-REVIEW.md), [Phase 1 protocol and SDK](docs/adr/0003-phase1-protocol-sdk-freeze.md) and [roadmap](docs/ROADMAP.md).

Tailnet Observer is an open-source, self-hosted, Tailnet-native network observability, fault diagnostics, and DERP infrastructure management platform. Version `v1.0` targets **official Tailscale** (with `ControlPlaneProvider` abstraction reserved for Headscale in `P1`), delivering three agent modes (**Agent Lite**, **Agent Full** including a Windows desktop client, and **Agent Embedded** for Mihomo / FlClash) alongside an optional standalone **DERP Manager / Runner**.

---

## Planned release artifacts

Start with **1× `observer-server`**, then follow the Server Web UI (**Agents → Add Device** or **DERP → Add VPS**) for guided downloads and scoped tokens (full template in [.github/release-template.md](.github/release-template.md) and [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md)):

| Scenario / Device | Artifact / Mode | Purpose |
|---|---|---|
| **Control Server (Required, 1 host)** | `docker compose` (`observer-server`) | Monitoring, diagnostics, Web UI (add `--profile derp` for `observer-derp-manager`) |
| **Existing official Tailscale (keep VPN untouched)** | `observer-agent-lite` | Lightweight read-only LocalAPI collector (`Linux` / `Docker` / `Windows`) |
| **Replace official Tailscale (per-peer/path metrics)** | `Observer-Setup-x64.exe` (Windows)<br>`observer-agent-full` (Linux/Docker) | Patched Tailscale core; Windows bundles upstream signed `wintun.dll` |
| **FlClash / Mihomo proxy nodes** | `FlClash-Observer-arm64.apk` (Android)<br>`mihomo-observer` (Linux/Windows/Docker) | Reuses existing outbound `tsnet`; zero FlClash UI changes (`D07`) |
| **Self-hosted DERP VPS only (Optional)** | `observer-derp-runner` | **Only for managed DERP VPS hosts** (never install on regular PCs/phones) |
| **Standalone CLI / `doctor`** | `observer-cli` | Query, diagnostics, and preflight checks (`T75`) |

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
├── go.mod                    # Go module root (minimal dependencies: hujson only; stdlib-only pkg/protocol & pkg/sdk)
├── cmd/                      # Binary entrypoints (server, lite, full, manager, runner, cli)
├── pkg/                      # Shared protocol & non-blocking Observer SDK
├── internal/                 # Strictly isolated internal domains
├── web/                      # Web Dashboard placeholder (Vue 3 + TypeScript + Vite)
├── desktop/                  # Windows Full client placeholder (Wails + signed wintun.dll)
├── upstream/                 # 4 isolated upstream patch tracks
├── deploy/                   # Docker Compose & systemd templates
├── docs/                     # Engineering specs, ADRs & Chinese docs (docs/zh-CN/)
├── scripts/                  # Doc & CI verification scripts
└── test/                     # Automated boundary tests (arch/) & Phase 0 evidence (phase0/)
```

---

## Local Toolchain & Checks

- **Go**: `1.26+` (verified on `go1.26.1`)
- **Node.js / pnpm**: `Node 22+` / `pnpm 11+` (for upcoming `web/` & `desktop/` frontend)
- **Git**: `2.40+`

Run local verification before every commit:

```powershell
gofmt -l .
go vet ./...
go test -race ./...
powershell -ExecutionPolicy Bypass -File scripts/check-docs.ps1
```

---

## License Status (TBD)

Per [PRD.md](PRD.md) (`11.4` and `A10`), the final project license (`MIT` recommended for `pkg/sdk`, `MIT` or `Apache-2.0` for the main repository) and upstream distribution obligations (Tailscale BSD-3-Clause, Mihomo/FlClash GPL-3.0, Windows `wintun.dll`) will be finalized after full dependency and trademark review by the project maintainer before adding `LICENSE` and `NOTICE`.
