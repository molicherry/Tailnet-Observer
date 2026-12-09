# Phase 0 技术准入验证报告模板（G0X）

> 使用方式：在对应目录（如 `test/phase0/g01-core-hooks/REPORT.md`）复制本模板并如实填写；严禁使用推测或模拟数据代替实测证据。

- **Gate ID**：`G0X`
- **日期**：YYYY-MM-DD
- **执行人**：
- **关联 PRD ID**：`<例如 T23, T24, AT02>`

---

## 1. 固定上游与构建环境

| 仓库 / 组件 | 仓库 URL / 来源 | 固定 Commit / 版本 | 校验和 / 备注 |
|---|---|---|---|
| `tailscale` | | | |
| `mihomo` / `metacubex-tailscale` | | | |
| `FlClash` | | | |
| 测试硬件 / OS / 网络环境 | （如 CPU/RAM、Linux 内核、Android 机型与系统版本、是否未 root、Windows 版本） | | |

---

## 2. 验证步骤与复现命令

列出可复现的最小验证步骤、命令与脱敏后的配置片段：

```text
# 在此填写可复现命令
```

---

## 3. 实测数据与原始证据

- 关键观测日志 / 指标摘要（必须严格脱敏，禁止包含真实 Auth Key、Token、私钥或真实域名）：
- 性能对照数据（如适用：开启 vs 关闭 SDK 的内存、CPU、吞吐、电量对比）：
- 原始输出 / 截图 / 日志文件归档路径：

---

## 4. 准入结论与遗留风险

- **结论**：`PASS` | `CONDITIONAL_PASS` | `BLOCKED`
- **发现的限制或阻塞项**：
- **后续处理 / 关联 ADR**：（如 `docs/adr/0001-xxx.md`）
