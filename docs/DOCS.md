# DOCS.md — 文档体系与双语维护规范

> 状态：Phase 0 规范基线  
> 权威依据：[PRD.md](../PRD.md)（第 14、15.3 节）与 [AGENTS.md](../AGENTS.md)

---

## 1. 文档层级与唯一权威原则

1. **唯一权威基线**：仓库根目录 [PRD.md](../PRD.md)（`v1.3.1`）为唯一产品需求权威文件；**禁止在仓库同时保留多个版本化的 PRD 草稿文件**。
2. **规范约束层**：[AGENTS.md](../AGENTS.md)、[SECURITY.md](../SECURITY.md)、[CONTRIBUTING.md](../CONTRIBUTING.md) 与 `docs/*.md` 细化实现架构、协议、测试与发布流程，但不得与 `PRD.md` 中的 `D01–D10` 及第 `15.3` 节红线冲突。
3. **决策记录层**：所有工程待定项冻结、数值阈值调整或边界例外，必须通过 [docs/adr/](adr/README.md) 留档。

---

## 2. 双语文档维护约定

为了同时兼顾 GitHub 开源国际协作与中文研发团队/AI 代理的精确对齐，文档语言分工如下：

| 文档类别 | 根目录（英文主入口） | 中文对应位置（`docs/zh-CN/`） | 互链与同步要求 |
|---|---|---|---|
| **公开项目关键文档** | `README.md`、`CONTRIBUTING.md`、`SECURITY.md`、`CHANGELOG.md` | `docs/zh-CN/README.md`、`docs/zh-CN/CONTRIBUTING.md`、`docs/zh-CN/SECURITY.md`、`docs/zh-CN/CHANGELOG.md` | **必须双向互链**（文首语言切换栏 `[English](...) \| [简体中文](...)`）并在同一 PR 同步更新 |
| **权威需求与 AI 约束** | `PRD.md`、`AGENTS.md`（中文权威，不拆分多份） | — | 直接在根目录维护唯一版本 |
| **工程设计规范** | `docs/*.md`、`docs/adr/*.md`（中文与 PRD 术语完全一致） | — | 引用 `PRD.md` 稳定编号，不混用矛盾术语 |

---

## 3. 文档编写与自动化校验规范

1. **稳定编号引用**：涉及需求与验收约束时，必须引用准确编号（如 `D06`、`T39`、`T76–T80`、`AT23`、`G03`、`A12`）。
2. **禁止虚构已实现状态**：未通过 Phase 0 / 对应验收前，所有接口、配置示例与部署模板必须明确标注「Phase 0 草案 / 拟议接口 / 示意配置」。
3. **Markdown 与 Mermaid 规范**：
   - 使用 UTF-8 编码、LF 换行与成对代码块围栏（`` ``` ``）；
   - Mermaid 节点文本包含括号（`()` / `（）`）或特殊符号时，**必须使用双引号包裹**（例如 `CP["Tailscale 官方 API (v1.0)"]`）；
   - 内部文件引用必须使用相对路径（禁用 `C:\...` 或 `D:\...` 本机绝对路径）。
4. **CI 自动检查**：所有文档变更必须通过 [scripts/check-docs.ps1](../scripts/check-docs.ps1)：
   - 根目录唯一 `PRD.md` 及全部稳定 ID 完整性校验；
   - 代码块围栏配对与 Mermaid 语法隐患扫描；
   - 全部 `.md` 文件内部相对链接断链检查；
   - 双语关键文档成对存在性及双向链接检查。
