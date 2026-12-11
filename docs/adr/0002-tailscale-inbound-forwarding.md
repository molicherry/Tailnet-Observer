# ADR-0002: Embedded Tailscale 入站端口转发（`T81` / 方案 A）纳入 v1.0 基线

- **状态**：Accepted（项目负责人已批准纳入 v1.0 P0；Phase 0 `G02`/`G03` 原型验证中，真实 Tailnet 反向访问与 Android 真机 `AT35` 待实测）
- **日期**：2026-12-11
- **关联 PRD ID**：`D04`, `D07`, `T32`, `T33`, `T35`, `T38`, `T44`, `T45`, `T73`, `T81`, `AT08`, `AT09`, `AT33`, `AT35`, `G02`, `G03`

## 1. 背景与问题

截至 [`PRD.md`](../../PRD.md) v1.3.1，增强版 FlClash / Mihomo 内核仅通过 `proxies[].type=tailscale` 提供**出站代理访问**（本机访问 Tailnet 内其他设备）以及只读 `observer` 遥测采集。在实际使用场景中，用户需要在 **FlClash 不增加 Flutter UI、且不额外启动第二套 VPN / 第二个 Tailnet 节点** 的前提下，允许 Tailnet 内其他已授权节点反向访问本机运行的本地服务（如本机调试服务、WebDAV、HTTP/TCP 本地服务等）。

若增加入站能力，必须解决三类产品与安全张力：
1. **订阅信任升级风险（`D07`/`T73`）**：此前取消「订阅来源隔离」的前提是 `observer` 仅只读采集；若允许订阅同时开启端口转发，一旦误用不可信订阅，可能把宿主局域网甚至公网服务直接暴露到 Tailnet。
2. **惰性启动边界（`T32`）与移动端功耗**：原 `tailscale` 出站在首次 `DialContext` 前处于休眠态；入站监听需要随时响应对端建连，因此配置非空 `inbounds` 时需要启动 `tsnet.Server`，同时必须避免阻塞配置加载及在空配置时退化。
3. **单一身份与监控解耦（`T35`/`T44`/`AT08`）**：转发必须复用原出站的 `tsnet.Server`（不得创建第二个节点），且关闭 `observer` 时绝不能中断入站转发；反之未配 `inbounds` 不得影响 `observer`。

## 2. 备选方案

### 方案 A（采纳）：挂载于 `proxies[].type=tailscale` 下的独立 `inbounds` 配置段
- **设计**：在现有 `TailscaleOption` 新增 `inbounds` 切片，与 `observer` 完全独立；复用意图一致的同一个 `tsnet.Server`，在其上调用 `s.Listen("tcp", ":<port>")` 并将入站流量直连转发到显式允许的本机回环目标。
- **优点**：
  - `FlClash v0.9.5` 的 `core/profile_base.go` 已通过 `*yaml.Node` 原样保留并透传 `proxies` 全字段，**零 Flutter UI 修改、零 Dart 模型改动**即可在订阅/本地配置中使用；
  - 天然共享同一个 `tsnet.Server` 生命周期与 `NodeKey`，绝不触发同 `StateDir` 冲突或生成第二个逻辑节点；
  - 入站流量天然经由同一 `magicsock.Conn` 收发，`G01` 观测补丁无需额外修改即可如实统计双向字节与路径；
  - 可在 `upstream/mihomo` 作为独立叠加补丁 `0002-tailscale-inbound-forwarding.patch` 维护。
- **缺点 / 风险**：
  - `inbounds` 非空时该 `tailscale` 出站无法维持完全休眠（会在 `NewTailscale` 阶段异步唤醒 `tsnet.Server`）；
  - 需严格限制转发目标与关闭 Funnel，才能控制订阅直配导致的暴露面。

### 方案 B（否决）：新增 Mihomo 顶层 `listeners: - type: tailscale`
- **缺点 / 风险**：核查 `FlClash` `core/profile_base.go` 发现 `profileBaseSections` 默认仅复制 `proxies`、`proxy-groups`、`sub-rules`，顶层 `listeners` 在订阅合并时会被忽略或迫使改动 `FlClash` 配置核心；同时跨模块共享出站持有的 `tsnet.Server` 易引发初始化时序竞争与重载泄漏。

### 方案 C（否决）：暂不开发，等待 `MetaCubeX/mihomo` 上游原生实现
- **缺点 / 风险**：交付周期与接口形态完全不可控，无法满足当前 v1.0 对增强版 FlClash 双向可达的需求。

## 3. 决策与强制安全护栏

经项目负责人确认，采纳 **方案 A** 并将 Embedded Tailscale 入站 TCP 转发以 **`T81`（P0）**、**`AT35`** 正式纳入 [`PRD.md`](../../PRD.md) v1.4：

1. **协议与端口范围（v1.0 首版）**：
   - 首版仅支持 `network: tcp`（UDP 入站留作 P1 扩展）；
   - `listen` 仅允许 `:<port>`（`1..65535`，仅监听在 `tsnet` 用户态接口内，不绑定宿主物理网卡），禁止同一出站内出现重复端口，单出站规则数上限 `16`；
   - 单规则有界并发连接上限默认 `64`（最大 `512`），空闲超时默认 `300s`（最大 `3600s`）；超并发上限立即拒绝新连接并关闭句柄，严禁无界派生 Goroutine。
2. **强制字面回环目标限制（`T81` 安全核心）**：
   - `target` 必须为 `<literal-loopback-ip>:<port>`（仅允许 `127.0.0.0/8` 或 `::1`）；
   - **明确拒绝**：任何域名/主机名（含 `localhost`，防止 DNS Rebinding / FakeIP 劫持）、局域网私网 IP（`10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16`）、CGNAT（`100.64.0.0/10`）、FakeIP（`198.18.0.0/15`）、未指定地址（`0.0.0.0`/`::`）、链路本地与公网 IP；
   - **显式拒绝扩展暴露字段**：配置 `allow-lan: true` 或 `funnel: true` 时在 `ParseProxy` / `Validate()` 阶段直接报错拒绝；严禁调用 `tsnet.Server.ListenFunnel`。
3. **独立直连回环拨号，严禁走代理链或 TUN**：
   - 本地回环连接必须通过独立的 `&net.Dialer{Timeout: 5 * time.Second}` 拨向 `127.0.0.1` / `::1`，严禁经由 Mihomo 路由、`dialer-proxy` 或 Android TUN 接口，彻底杜绝流量回环（`T39`/`AT09`）。
4. **惰性豁免条件与异步零泄漏生命周期**：
   - 当 `inbounds` 为空时，必须 100% 保留 `T32` 惰性语义（`NewTailscale` 绝不启动 `tsnet.Server`）；
   - 当 `inbounds` 非空时，`NewTailscale` 必须以异步 Goroutine（受 `wg` 追踪）启动同一 `tsnet.Server` 并建立监听，绝不阻塞 `ParseProxy` 或配置重载流程；
   - `Close()` 时必须同步取消上下文、关闭全部 `net.Listener` 与活跃转发连接并等待全部 Goroutine 退出，实现多轮重载零句柄/零 Goroutine 泄漏（`T38`）。
   - 若多个出站共享同一 `StateDir`，仅应在其中单个出站声明 `inbounds`，不得在多出站重复声明冲突监听端口（`T35`/`AT08`）。
5. **与 `observer` 彻底解耦（`T44`）**：
   - `observer.enabled: false` 或完全移除 `observer` 配置段时，`inbounds` 转发必须继续正常运行；反之，未配置 `inbounds` 时不影响 `observer` 采集。
6. **订阅信任与移动端可用性披露（`T73`）**：
   - 部署与安全文档必须向用户明确披露：信任订阅若携带 `inbounds`，意味着允许订阅定义哪些**本机回环端口**对同 Tailnet 获准设备可见；禁止使用不可信/公开订阅，并建议配合 Tailscale ACL 限制入站源节点；
   - Android 熄屏/Doze 下系统可能限制后台网络保活，增强版 FlClash 入站监听不承诺替代长期在线服务器节点。

## 4. 影响与合规核查

- **受影响文档**：[`PRD.md`](../../PRD.md)（升版至 `v1.4`）、[`AGENTS.md`](../../AGENTS.md)、[`scripts/check-docs.ps1`](../../scripts/check-docs.ps1)、[`SECURITY.md`](../../SECURITY.md)、[`docs/zh-CN/SECURITY.md`](../zh-CN/SECURITY.md)、[`docs/DEPLOYMENT.md`](../DEPLOYMENT.md)、[`docs/UPSTREAM.md`](../UPSTREAM.md)、[`docs/TESTING.md`](../TESTING.md)、[`docs/ROADMAP.md`](../ROADMAP.md)、[`CHANGELOG.md`](../../CHANGELOG.md)、[`docs/zh-CN/CHANGELOG.md`](../zh-CN/CHANGELOG.md) 与 `G02`/`G03` 报告。
- **上游补丁与许可合规**：新增独立补丁 [`upstream/mihomo/0002-tailscale-inbound-forwarding.patch`](../../upstream/mihomo/0002-tailscale-inbound-forwarding.patch) 仅新增/修改 `adapter/outbound/` 与 `adapter/` 测试，不触碰 `go.mod`/`go.sum`、`FlClash` Flutter UI（严格遵守 `D07`），不引入 `InsecureSkipVerify`（GPL-3.0 随 `mihomo-observer`/`FlClash-Observer` 一并公开源码）。
- **对应验收测试更新**：在 [`PRD.md`](../../PRD.md) 与 [`docs/TESTING.md`](../TESTING.md) 新增 `T81` 与 `AT35`，并在 `G02` 补齐离线并发/重载/拦截单测、`G03` 补齐 `Clash.Meta @ fea29264` 应用性与 `android/arm64` 交叉编译；真实 Tailnet 反向访问与未 root Android 真机实测仍保留为 `IN_PROGRESS` 待测项。
