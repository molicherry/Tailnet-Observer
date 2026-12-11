[English](../../CHANGELOG.md) | [简体中文](CHANGELOG.md)

# 变更日志（CHANGELOG）

本文档记录 Tailnet Observer 的所有重要版本与基线变更。  
格式遵循 [Keep a Changelog](https://keepachangelog.com/en/1.1.0/)，版本号遵循 [docs/VERSIONING.md](../VERSIONING.md)。

---

## [Unreleased]

### 新增（Added）
- 确立根目录唯一权威产品需求基线 [PRD.md](../../PRD.md)（`v1.4`，稳定编号 `D01–D10`、`T1–T81`、`AT01–AT35`、`G01–G08`、`A01–A14`），新增 [ADR-0002](../adr/0002-tailscale-inbound-forwarding.md) Embedded Tailscale TCP 回环入站转发（`T81`、`AT35`）及补丁 `upstream/mihomo/0002-tailscale-inbound-forwarding.patch`。
- 建立开发红线 [AGENTS.md](../../AGENTS.md) 及自动化 Go AST 包边界与生产 TLS 校验守卫 [test/arch/boundary_test.go](../../test/arch/boundary_test.go)。
- 搭建工程规范体系：[ARCHITECTURE.md](../ARCHITECTURE.md)、[PROTOCOL.md](../PROTOCOL.md)、[DERP.md](../DERP.md)、[DEPLOYMENT.md](../DEPLOYMENT.md)、[UPSTREAM.md](../UPSTREAM.md)、[TESTING.md](../TESTING.md)、[ROADMAP.md](../ROADMAP.md)、[VERSIONING.md](../VERSIONING.md)、[DOCS.md](../DOCS.md) 与 [adr/](../adr/README.md)。
- 建立根目录英文关键文档与 `docs/zh-CN/` 中文关键文档双向互链（`README.md`、`CONTRIBUTING.md`、`SECURITY.md`、`CHANGELOG.md`）。
- 搭建 Phase 0 Go 模块骨架（`cmd/`、`pkg/`、`internal/`）、`test/phase0/` 报告模板、`.golangci.yml`、`scripts/check-docs.ps1` 与 GitHub Actions CI 工作流。
