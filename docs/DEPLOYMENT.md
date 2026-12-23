# DEPLOYMENT.md — 部署拓扑、A/C 模式与 FlClash 接入指南

> Phase 2 实际提供的可选公网入口见[只读 Web 和备用上报](TUNNEL.md)（D06、T53、T76）。
> 两个入口独立授权、默认关闭。需由管理员准备同机专用网络和云端路由。
> 禁止把现有私网监听、初始化接口、Manager 或 Runner 直接接入 Tunnel。

> [私网监控面板](PRIVATE-RUNTIME.md#私网监控面板)随 Linux 常驻试用包构建，使用当前已选的[宿主或独立监听](SERVER-MODES.md)。面板只允许配对的读取节点访问，初次建号需通过本地授权。依据 D06、T1、T11、T54、T67、ADR-0012。

> **Phase 2 常驻试用**可按 [Linux systemd 首装与恢复](SYSTEMD.md)和[私有运行指南](PRIVATE-RUNTIME.md)配对一个 Windows Lite。默认使用方案 A，启用方案 C 需自有域名及公共 CA 证书。[手动配对与服务重启](../test/phase2/PRIVATE-RUNTIME-2026-12-13.md)已通过实测。自动配对实网与长稳验证待完成。
>
> 单次验证见[本地快照](PHASE2-LOCAL.md)、[方案 A 跨主机测试](SCHEME-A-FIELD-TEST.md)及[方案 C 跨主机测试](SCHEME-C-FIELD-TEST.md)。下方规划表与当前已提供的私网 Compose 配置分列。
> 权威依据：[PRD.md](../PRD.md)（`D06`、`D07`、`D10`；第 7.5、8.1、11 节）

---

## 1. 部署组合与 Docker Compose Profile

默认的[合装 Compose](../deploy/docker/compose.yml)使用一个容器内的 Full 节点，接收端复用其身份。独立接收端使用 [compose.server.yml](../deploy/docker/compose.server.yml)。这两种配置均不提供物理宿主机 VPN。要复用物理主机 VPN 或在主机上安装 Full，见[原生部署](SYSTEMD.md)。Server、Lite、Full 的私网配置及双架构构建验证见 [Docker 指南](../deploy/docker/README.md)。生产部署前须有经过签名和实机验收的镜像。Linux Full 开发 ZIP 仍为 amd64。

下表为规划中的组合，来自[架构示例](../deploy/docker/compose.example.yml)。Manager 仍为占位，不能按下表直接启用。已实现的可选公网入口另按[独立部署说明](TUNNEL.md)授权。

| 部署组合 | 启动命令示意 | 说明 |
|---|---|---|
| **规划示例中的独立 Server** | `docker compose -f deploy/docker/compose.example.yml up -d` | 规划的单独接收端使用内嵌 `tsnet` 入网。实际私网独立部署请见上方的 `compose.server.yml` |
| **Server + Manager（自动管理 DERP）** | `docker compose --profile derp up -d` | 启动独立的 `derp-manager` 容器（独立配置/数据库/Tailnet 身份） |
| **可选 Server 公网入口** | `docker compose --profile public-tunnel up -d` | 需同时生成启用 `observer-origin` 隔离网络的 Compose override；**严禁让 `derp-manager` 接入 Origin** |

---

## 2. 方案 A（默认）与方案 C（可选）选择

| 对比项 | 方案 A：Tailnet HTTP（P0 默认） | 方案 C：自有域名公共 CA HTTPS（P0 可选） |
|---|---|---|
| 前置域名 / 证书 | **不需要** | 需要自有域名（DNS-only 解析至 Tailnet IP）+ 公共 CA 证书链/私钥 |
| 官方 HTTPS Certificates / MagicDNS | **不需要** | **不需要** |
| Server 访问地址示例 | `http://100.100.10.20:8080` | `https://observer.example.com` |
| 安全边界 | 依赖 WireGuard 端到端加密与 Tailnet 路由/节点绑定校验；Web 复制提供文件下载与文本框降级 | 在 Tailnet 通道上增加应用层 TLS；**禁止自动降级为 HTTP**；申请公共证书将进入 CT 日志 |
| Manager 高风险审批 | 仅通过主机本机 CLI（`observer-derp-manager approve <plan-id>`） | 可使用 Manager 独立 Tailnet HTTPS 审批页或本机 CLI |

### DNS Rebinding 与 FakeIP 排障说明（C 模式）

- 部分路由器默认启用 DNS Rebinding Protection，会拦截将公网域名解析为 `100.64.0.0/10`（RFC6598）的结果；Mihomo FakeIP 环境下该域名也可能返回 `198.18.0.0/16` 虚拟 IP。
- **SDK / Agent 侧**：可在配置中显式填写 `server_tailnet_ip`（Server 的实际 Tailnet IPv4/IPv6），专用拨号器将直连该地址并校验 `server_node_id`，同时保留原域名作为 HTTP `Host` 与 TLS `SNI` 验证证书链，无需改动全局 DNS/FakeIP。
- **浏览器侧**：在本地路由/Mihomo 中仅针对该自有域名配置 Split DNS、Rebinding 例外或 FakeIP Filter，不建议全局关闭 Rebinding 防护。

---

## 3. FlClash / Mihomo 订阅直配流程（`D07` / `T73` / `T81`）

在用户自己维护或信任的私有订阅/普通 Mihomo 配置的 `tailscale` 出站节点下直接添加 `observer` 与可选 `inbounds` 配置段（**不修改 FlClash Flutter UI，不需要独立本地 Override 或 root**）：

```yaml
proxies:
  - name: Tailscale
    type: tailscale
    hostname: mihomo-1
    state-dir: "tailscale"            # 必须位于 Mihomo C.Path.HomeDir() 内或显式列入 SAFE_PATHS
    auth-key: "<tailscale-auth-key>"
    udp: true
    observer:
      enabled: true
      server: http://100.100.10.20:8080
      server_node_id: "<stable-server-node-id>"
      server_tailnet_ip: ""         # 方案 C 遇到 DNS 拦截时填写 Server 实际 Tailnet IP
      token: "<observer-agent-token>"
      mode: adaptive
      transport: tailnet
      public_fallback_enabled: false
      public_fallback_url: ""
      mobile_battery_adaptive: true
    inbounds:                         # 可选（T81）：默认空（关闭）；仅复用同实例转发至字面回环地址
      - name: local-http
        network: tcp                  # v1.0 仅支持 tcp
        listen: ":8080"               # 仅在 tsnet 内监听，禁用 funnel / allow-lan
        target: "127.0.0.1:8080"      # 强限制为 127.0.0.0/8 或 ::1 字面 IP，拒绝域名与私网
        max-connections: 64
        idle-timeout: 300
```

> **信任与安全边界提示**：
> - `observer.token` 以明文随用户所选订阅分发，订阅托管方与分发链路均可读取该凭据；请务必仅在自行控制或可信的私有订阅中使用，为每个节点签发独立可撤销 Token，切勿将含有效凭据的订阅公开分享；
> - 若在订阅中启用 `inbounds`（`T81`），订阅提供方可决定哪些**本机回环端口**对同 Tailnet 获准设备暴露：仅使用受控私有订阅并配合 Tailscale ACL 限制源对端；配置非空 `inbounds` 时该 `tailscale` 出站会在加载后异步启动 `tsnet.Server`，Android 熄屏/Doze 保活受系统省电策略限制，不替代常驻服务器。
> - 非 Android 桌面环境下，`state-dir` 受 Mihomo `constant/path.IsSafePath` 约束，必须使用相对路径（解析至 `C.Path.HomeDir()`，Linux 默认 `$HOME/.config/mihomo`）、`HomeDir()` 子目录，或在 `SAFE_PATHS` 中显式放行。

---

## 4. 用户选型指引与防装错设计（4 层分流机制）

为避免普通用户在 9 类发布产物中选错，项目采用以下 4 层分流与防误装机制（对应 [PRD.md](../PRD.md) 第 10 节、`T22`、`T75`）：

1. **单一入门入口**：首次安装只需在 1 台长期在线服务器启动 **`observer-server`**（`docker compose up -d`），无需预先理解其余组件。
2. **Server Web 交互式添加向导**：
   - 在 **Agents → 添加设备** 选择目标设备类型（Linux/Docker/Windows/Android FlClash/独立 Mihomo）与接入意图（保留原版 Tailscale → 推荐 `observer-agent-lite`；替换为增强核心 → `observer-agent-full` / `Observer-Setup-x64.exe`），系统直接给出**唯一对应下载链接、SHA-256 校验命令及带 `server_node_id` 的最小配置**；
   - 在 **DERP → 添加候选 VPS** 仅在需要自建中继时提供 `observer-derp-runner` 引导命令。
3. **场景分组 Release 页面**按[模板](../.github/release-template.md)列出四类常用下载和 Docker 入口，其他工具、校验与源码在折叠区域。发布前核对[已签名清单驱动的草稿](RELEASING.md#如何检查发布页)，`observer-derp-runner` 仅用于受管中继主机。
4. **安装器与 `doctor` 冲突预检**：在已运行原版 `tailscaled` 的主机安装或启动 `observer-agent-full` 时，预检机制检测到已有核心即中止自动覆盖，明确提示「无侵入监控请改用 `observer-agent-lite`，或按 `T22` 安全迁移流程备份停旧后再切换」。

