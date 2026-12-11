[English](CHANGELOG.md) | [简体中文](docs/zh-CN/CHANGELOG.md)

# Changelog

All notable changes to Tailnet Observer will be documented in this file.  
Format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](docs/VERSIONING.md).

---

## [Unreleased]

### Added
- Authoritative product baseline [PRD.md](PRD.md) (`v1.4`, IDs `D01–D10`, `T1–T81`, `AT01–AT35`, `G01–G08`, `A01–A14`), including [ADR-0002](docs/adr/0002-tailscale-inbound-forwarding.md) Embedded Tailscale TCP loopback inbound forwarding (`T81`, `AT35`) and archived patch `upstream/mihomo/0002-tailscale-inbound-forwarding.patch`.
- Mandatory agent and contributor constraints in [AGENTS.md](AGENTS.md) and automated Go AST package boundary & TLS guard in [test/arch/boundary_test.go](test/arch/boundary_test.go).
- Engineering baseline specs: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md), [docs/PROTOCOL.md](docs/PROTOCOL.md), [docs/DERP.md](docs/DERP.md), [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md), [docs/UPSTREAM.md](docs/UPSTREAM.md), [docs/TESTING.md](docs/TESTING.md), [docs/ROADMAP.md](docs/ROADMAP.md), [docs/VERSIONING.md](docs/VERSIONING.md), [docs/DOCS.md](docs/DOCS.md), and [docs/adr/](docs/adr/README.md).
- Bilingual public documentation (`README.md`, `CONTRIBUTING.md`, `SECURITY.md`, `CHANGELOG.md`) with Chinese counterparts under `docs/zh-CN/`.
- Phase 0 Go module & package scaffolds (`cmd/`, `pkg/`, `internal/`), `test/phase0/` template, `.golangci.yml`, `scripts/check-docs.ps1`, and GitHub Actions CI workflow.
