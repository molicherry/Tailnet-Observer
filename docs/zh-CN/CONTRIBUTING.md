[English](../../CONTRIBUTING.md) | [简体中文](CONTRIBUTING.md)

# Tailnet Observer 贡献指南

感谢参与 Tailnet Observer 的建设。所有代码与文档贡献必须严格遵守根目录唯一权威基线 [PRD.md](../../PRD.md) 与强制开发约束 [AGENTS.md](../../AGENTS.md)。

请按项目的 [MIT 许可证](../../LICENSE)提交原创贡献。引入第三方材料时，请在 PR 中注明来源和许可证，保留原有声明。修改其他项目的代码时，请遵循[上游补丁规范](../UPSTREAM.md)。

---

## 1. 分支模型与 Commit 规范

- **主干分支**：`main`（始终保持可编译、全部检查通过）。
- **开发分支命名**：
  - `feat/<topic>` — 新功能或各 Phase 交付实现
  - `fix/<topic>` — 缺陷修复
  - `docs/<topic>` — 工程规范、ADR 或双语文档更新
  - `test/<topic>` — 单元测试、故障注入或验收用例
  - `chore/<topic>` — 构建脚本、CI 或上游依赖锁定
- **Commit 规范**：采用 **Conventional Commits**：
  - 前缀使用 `feat:`、`fix:`、`docs:`、`test:`、`refactor:`、`chore:`（可附作用域如 `feat(sdk): ...`、`docs(derp): ...`）。
  - 在 PR 说明与 ADR 中明确标注关联的 PRD 编号（`D01–D10`、`T1–T81`、`AT01–AT35`、`G01–G08`）。

---

## 2. 工程、架构与测试合规

1. **包边界守卫**：严禁破坏 `pkg/protocol`、`pkg/sdk`、`internal/server`、`internal/manager`、`internal/runner`、`internal/diagnostics` 之间的隔离边界；[test/arch/boundary_test.go](../../test/arch/boundary_test.go) 会在 `go test` 与 CI 中自动拦截违规导入。
2. **代码质量与 Lint**：
   - 所有 Go 代码必须经过 `gofmt` 格式化。
   - 遵循 [.golangci.yml](../../.golangci.yml) 规则与 [AGENTS.md](../../AGENTS.md) 中的非阻塞锁纪律、`context.Context` 传播与错误包装要求。
   - 生产源码中严禁出现 `InsecureSkipVerify`。
3. **测试隔离与脱敏**：遵循 [docs/TESTING.md](../TESTING.md)：
   - 默认 `go test ./...` 必须离线、确定、快速执行；依赖外部网络/Docker 的集成测试使用 `//go:build integration`，真机端到端测试使用 `//go:build e2e`。
   - 测试固件与日志中严禁出现真实 Token、Auth Key、私钥或未脱敏抓包。
4. **上游补丁独立维护**：对官方 Tailscale、MetaCubeX Tailscale、Mihomo 与 FlClash 的修改必须保留在 `upstream/` 对应独立目录（见 [docs/UPSTREAM.md](../UPSTREAM.md)），**严禁修改 FlClash Flutter UI（`D07`）**。

---

## 3. 文档同步与 ADR 流程

- **ADR 先行**：凡涉及接口冻结、性能预算调整（`12.1`）、上游 commit 锁定或跨边界变更，先在 [docs/adr/](../adr/README.md) 提交 ADR。
- **代码改接口必改文档**：变更协议字段、API 路由、CLI 参数、部署模板或安全策略时，必须在同一 PR 中同步更新对应 `docs/` 文档。
- **双语同步**：修改根目录 `README.md`、`CONTRIBUTING.md`、`SECURITY.md`、`CHANGELOG.md` 时，必须在同一 PR 中同步更新 `docs/zh-CN/` 下对应中文版本（见 [docs/DOCS.md](../DOCS.md)）。

---

## 4. PR 提交前自检清单

提交前请本地执行并确认全部通过：

```powershell
gofmt -l .
go vet ./...
go test -race ./...
powershell -ExecutionPolicy Bypass -File scripts/check-docs.ps1
```

- [ ] 无格式问题、`go vet` 警告或测试失败。
- [ ] 未触碰 `PRD.md` 红线与 `AGENTS.md` 包边界。
- [ ] 双语文档同步更新且通过 `scripts/check-docs.ps1` 断链与成对校验。
- [ ] 面向用户或基线的变更已同步记录到 `CHANGELOG.md` 与 `docs/zh-CN/CHANGELOG.md`。
