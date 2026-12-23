# 原生 systemd 服务

Phase 2 提供 [Server 单元](observer-server.service) 和[首次安装脚本](install-server.sh)。
脚本与部署包的校验清单配套使用。操作步骤和恢复边界见[部署指南](../../docs/SYSTEMD.md)
和 [ADR-0010](../../docs/adr/0010-persistent-lite.md)。安装后仍需显式配对、启用和启动。

按 [ADR-0070](../../docs/adr/0070-host-server.md)，原生 Linux 新安装优先复用可验证的系统 Tailscale 或 Linux Full。服务单元仅声明启动顺序，不会启动、停止或接管宿主 VPN。已有接收端继续使用已配对的身份。双向切换、取消和失败恢复见[接收端模式](../../docs/SERVER-MODES.md)。

接收端也要采集时，按 [ADR-0072](../../docs/adr/0072-local-collection-and-rebind.md) 从私网设置开启[接收端本机采集](../../docs/PRIVATE-RUNTIME.md#接收端本机采集)。同机无需启动第二个上报单元。已向旧身份上报的其他设备使用[客户端重新绑定](../../docs/SERVER-MODES.md#4-保持原客户端目录并更换接收端)。

使用已有 Tailscale 的其他 Linux 设备可单独启用[只写 Lite 单元](observer-agent-lite.service)。
它使用自己的服务账号、配置目录和队列，安装见[多采集器接入](../../docs/PRIVATE-RUNTIME.md#多采集器接入)。
Server 首装脚本不会启用或安装它。

按 [ADR-0071](../../docs/adr/0071-server-full-install.md)，x86_64 新机默认由[本机安装脚本](install-local-full.sh)调用 [Full 安装流程](../full/README.md)准备系统 VPN 与采集器。`--server-only` 可只准备 Server。已装 Server 的主机可由管理员显式预置同版包，在私网设置提交一次安装请求。[套接字](observer-full-install.socket)和[单次安装服务](observer-full-install@.service)只在当前启动期间临时部署。Server 不持有系统管理权限。

以下服务不随接收端安装。

- `observer-derp-manager.service`（独立用户、独立状态目录与独立 Tailnet 身份）
- `observer-derp-runner.service`（仅授权白名单本机受管 DERP 动作与同机验证 `tailscaled`）
