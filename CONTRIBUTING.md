[English](CONTRIBUTING.md) | [简体中文](docs/zh-CN/CONTRIBUTING.md)

# Contributing to Tailnet Observer

Thank you for contributing to Tailnet Observer. Every contribution MUST respect the authoritative product baseline in [PRD.md](PRD.md) and the mandatory boundaries in [AGENTS.md](AGENTS.md).

Please submit original contributions under the [MIT License](LICENSE). If you include third-party material, identify its source and license in the pull request and preserve its notices. Follow the [upstream patch guide](docs/UPSTREAM.md) for changes to other projects.

---

## 1. Branching & Commit Conventions

- **Default branch**: `main` (protected by CI checks; always keep `main` green).
- **Topic branches**: Use descriptive prefixes:
  - `feat/<topic>` — new features or Phase implementations
  - `fix/<topic>` — bug fixes
  - `docs/<topic>` — specification, ADR, or bilingual documentation updates
  - `test/<topic>` — unit, fault-injection, or acceptance tests
  - `chore/<topic>` — tooling, CI, or dependency pinning
- **Commit messages**: Follow **Conventional Commits**:
  - `feat:`, `fix:`, `docs:`, `test:`, `refactor:`, `chore:` (with optional scope, e.g., `feat(sdk): ...`, `docs(derp): ...`).
  - Reference PRD IDs (`D01–D10`, `T1–T81`, `AT01–AT35`, `G01–G08`) in PR descriptions and ADRs.

---

## 2. Engineering, Architecture & Test Compliance

1. **Architecture Boundaries**: Never violate package isolation (`pkg/protocol`, `pkg/sdk`, `internal/server`, `internal/manager`, `internal/runner`, `internal/diagnostics`). Automated AST rules in [test/arch/boundary_test.go](test/arch/boundary_test.go) fail CI immediately on violation.
2. **Code Quality & Linting**:
   - Format all Go code with `gofmt`.
   - Follow `.golangci.yml` rules (`golangci-lint run` when installed) and non-blocking / context propagation rules in [AGENTS.md](AGENTS.md).
   - Never add `InsecureSkipVerify` in non-test production code.
3. **Testing Standards**: Follow [docs/TESTING.md](docs/TESTING.md):
   - Default `go test ./...` MUST stay fast, offline, and deterministic (no live Tailnet or real device required).
   - Tag network/Docker integration tests with `//go:build integration` and physical device tests with `//go:build e2e`.
   - Never commit real tokens, Tailscale Auth Keys, private keys, or unredacted captures.
4. **Upstream Patches**: Maintain changes to Tailscale, MetaCubeX Tailscale, Mihomo, and FlClash in their respective `upstream/` patch tracks per [docs/UPSTREAM.md](docs/UPSTREAM.md); NEVER modify FlClash Flutter UI (`D07`).

---

## 3. Documentation Synchronization & ADRs

- **ADRs**: Interface freezes, quantitative threshold changes (`12.1`), upstream commit pinning, or cross-boundary changes require an ADR under [docs/adr/](docs/adr/README.md) first.
- **Doc Sync**: Any PR modifying protocols, APIs, CLI flags, deployment profiles, or security boundaries MUST update the affected `docs/` files in the same PR.
- **Bilingual Sync**: When updating `README.md`, `CONTRIBUTING.md`, `SECURITY.md`, or `CHANGELOG.md`, update the matching file under `docs/zh-CN/` in the same PR (see [docs/DOCS.md](docs/DOCS.md)).

---

## 4. Pre-PR Verification Checklist

Run these checks locally before pushing or opening a PR:

```powershell
gofmt -l .
go vet ./...
go test -race ./...
powershell -ExecutionPolicy Bypass -File scripts/check-docs.ps1
```

Confirm:
- [ ] Zero unformatted files, vet warnings, or test failures.
- [ ] `PRD.md` red lines and `AGENTS.md` package boundaries intact.
- [ ] Bilingual root/Chinese docs updated in sync and verified by `scripts/check-docs.ps1`.
- [ ] `CHANGELOG.md` and `docs/zh-CN/CHANGELOG.md` updated for user-visible or baseline changes.
