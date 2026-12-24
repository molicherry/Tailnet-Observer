# ADR-0073 主项目与 SDK 统一采用 MIT 许可证

2026-12-24，经项目负责人确认采纳。依据 [PRD 第 11.4 节](../../PRD.md) 的 A10、T55、T56、AT28，延续[发布清单](0062-ci-release-acceptance.md)和[容器交付](0063-container-platforms.md)的验收要求。

## 背景与选择

主项目和 SDK 需要明确的源代码许可，让用户能在集成、修改和再分发时找到适用的条款。PRD 列出了 [MIT](https://opensource.org/license/mit) 和 [Apache-2.0](https://www.apache.org/licenses/LICENSE-2.0) 两种选择。Apache-2.0 包含明确的专利许可和修改标注条款。负责人选择统一采用 MIT，便于在同一仓库内共享代码和维护一份许可正文。

## 决策

- 根目录 [LICENSE](../../LICENSE) 是本项目原创代码和文档的 MIT 许可正文，包含 `pkg/sdk`。署名为 `Copyright (c) 2026 molicherry and Tailnet Observer contributors`。单独分发 SDK 时一并提供该文件。
- [NOTICE](../../NOTICE) 说明项目署名及第三方材料来源。已有版权、文件级许可和补丁中的上游代码沿用各自条款。[上游许可原文](../../upstream/README.md)按固定版本核对。
- 本次决定仅明确 A10 中的项目许可。商标、驱动再分发、依赖审查、GPL 对应源码和各制品签名仍按原有要求独立核验。

## 影响与验收

本次决定不改变协议、存储格式、网络权限或运行时数据。Linux Full 开发包和 Docker 构建目录在 `licenses/` 下附带两份项目文件。核验时与仓库原文按字节比对。新制品的摘要随内容变化，既有制品及其签名保持原样。

发布时从目标提交取出许可与署名文件，按实际制品另行核对第三方声明、源码、SBOM 和签名，见[发布指南](../RELEASING.md)。
