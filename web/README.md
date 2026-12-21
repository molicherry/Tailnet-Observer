# Tailnet Observer 私网监控面板

私网 Full 与 Embedded 在链路详情中区分路径选择、切换记录、有效计数区间及缺口。Embedded 另列仍然新鲜的底层拨号统计。同一设备的多份新鲜快照只计一次覆盖。同源观测冲突保留独立证据。公网只读入口仅投影 Lite。

Phase 2 首批页面使用 Vue 3、TypeScript、Vite 和 ECharts。依据 [PRD](../PRD.md)
D06、T1、T11、T35、T37、T40、T54、T67、AT04、AT05、AT27、G07 及
[ADR-0012](../docs/adr/0012-private-dashboard.md)。安装与首次登录见
[私网监控面板](../docs/PRIVATE-RUNTIME.md#私网监控面板)。数据语义见[协议说明](../docs/PROTOCOL.md)。

可选[公网只读面板](../docs/TUNNEL.md)（T53、T76）使用独立 HTTPS 域名和账户。
会话返回 `read_only: true` 时只显示登录和监控视图，隐藏首次设置、接入目标、待审请求
和采集器管理操作。服务端另有独立的路由和权限校验。浏览器回归见
[origin.spec.mjs](tests/browser/origin.spec.mjs)。

概览从最新 Lite 快照展示采集状态、可见节点数、当前业务链路与路径证据。
节点清单支持按名称、稳定 ID、私网地址、接入类型及链路筛选，详情页明确标出方向与未观测项。
按 [ADR-0014](../docs/adr/0014-lite-node-presence.md) 优先显示 Tailscale 机器名，
本机排在首位，对端按名称排序。在线、离线、状态未知与密钥已过期可组合筛选。
沿用稳定 ID 关联改名前后的记录。暂停刷新后，60 秒窗口到期即隐藏当前在线与密钥结论。
旧版 Lite 缺少状态时显示未知。详见[升级与核对](../docs/PRIVATE-RUNTIME.md#节点名称和状态)。
依据 T3、T68、T77 与 [ADR-0013](../docs/adr/0013-lite-link-history.md)，可见对端的详情页还显示
24 小时、7 天或自选整小时窗口的覆盖率、路径时长分布、末尾一小时分钟视图和路径切换区间。
长窗口按天翻页。超过 90 天或缺少分钟汇总时关闭分钟视图。图表支持点击、方向键和
文字读数。刷新时间依据服务端时钟，退出时清除视图。页面没有演示数据回退。

`#diagnostics` 显示当前视角的新鲜密钥过期证据、有效期及核查建议。单向详情展示历史窗口内的
反复转中继提示。旧版服务缺少诊断时显示不可用。参见[诊断说明](../docs/PRIVATE-RUNTIME.md#基础诊断和自检)。

按 T15 与 [ADR-0015](../docs/adr/0015-lite-link-views.md)，`#links` 展示一对多拓扑，
`#matrix` 按对端列出采集端到对端和反向两列。优先显示活跃方向，监控服务单列。
支持节点、活动、连接状态、密钥到期、路径类型和近期证据筛选，每页最多 6 个业务方向。
切换视图和翻页复用当前快照。点击对端才读取单条链路的历史。只有一个采集端时，
反向未观测，不能计算非对称路径、实际流量或缺失的 RTT。见[操作说明](../docs/PRIVATE-RUNTIME.md#链路拓扑和方向矩阵)。

按 T1、T2、T11、T15、T37、T67 和 [ADR-0050](../docs/adr/0050-private-network-topology.md)，
私网 `#topology` 从 `GET /api/web/v1/topology` 获取一次完整授权投影。响应包含服务器时间、
采集器管理是否可用及各来源的单向观测，不含申请信息与业务计数。按稳定 ID 合并节点，按有序节点对
分组。未观测的方向留空，同向多来源的证据和时效分别保留。详情地址使用主来源标记或已核对的
采集器标识和目标 ID，历史沿用原有访问检查与限流。公网只读面板不提供该接口。
参见[全网拓扑](../docs/PRIVATE-RUNTIME.md#全网拓扑)。

按 T2、T35、T54、T66、T78 和 [ADR-0016](../docs/adr/0016-private-collectors.md)，
`#collectors` 提供只写 Lite、[Linux Full](../docs/PHASE3A-FULL.md) 和 [Windows Full 测试套件](../desktop/README.md) 的接入命令下载、可选文本、申请审批、撤销和上报状态。Windows Full 的 PowerShell 命令仅适用于已登录的增强核心，使用独立的用户目录。切换到 [Embedded](../docs/PHASE3B-EMBEDDED.md) 时移除上一平台的命令和下载链接，提示从服务端本机签发私有配置。网页不展示敏感配置。切换视角会清空旧快照和历史。
每个视角独立显示可见集合与覆盖率，反向证据必须来自对端自己的快照。两个方向可分别点开历史。
服务端对同一面板的各个来源共用历史查询限额。收到 429 和有效的 `Retry-After` 秒数后，
当前标签页会显示倒计时，暂停额外的历史读取，切换来源不会沿用上一来源的历史。
等待时仍可刷新快照、批准和撤销采集器。倒计时结束可重新读取。
已授权但未登记、未首报、样本过期和采集器失联分别显示。未接入本服务不能证明设备未安装软件。
详见[多采集器接入](../docs/PRIVATE-RUNTIME.md#多采集器接入)。

## 开发与测试

在本目录使用 Node.js 24、npm 和根模块要求的 Go。Windows 可用 `npm.cmd`。

```sh
npm ci --ignore-scripts
npm test
npm run build
npx --no-install playwright install chromium
npm run test:browser
```

浏览器测试使用临时 SQLite 和合成设备。多采集器场景会实际等待服务端返回的
60 秒限流窗口，单独检查等待期间不重复请求、恢复查询和后续心跳。

若已安装 Chrome，可跳过 Chromium 下载并为浏览器测试设置环境变量
`OBSERVER_TEST_BROWSER=chrome`。集成测试在本机回环启动临时 Go 服务，使用测试专用的
`observer.test` 名称、模拟的 WhoIs、临时 SQLite 和合成快照。只对独立测试浏览器设置
域名映射。测试覆盖普通 HTTP、首次建号、登录、退出、可见范围、移动布局、暂停刷新时的过期、
合成 24 小时时间窗的趋势切换、键盘选取、切换记录翻页、拓扑和矩阵的分页与方向、
历史按需读取、监控链路隔离、空状态和失败重试。多采集器用四个独立申请检查拒绝、
批准与撤销的对象和落库状态，并核对同节点三种采集模式的视角、反向路径、分路径流量与底层统计。
全网图另核对同向合并、反向分离、详情来源、过期、撤销时切页以及窄屏缩放。测试中用同一对端的不同
模式验证来源隔离。截图位于忽略的 `test-results/`。禁止使用真实配置或生产数据作为测试输入。

打包请从仓库根目录执行 `./scripts/build-private-runtime.ps1`。构建脚本只在 Linux
常驻程序中用 `observer_web` 嵌入 `dist/`，不提交编译产物。静态依赖随程序分发，
前端许可与声明可在面板私网说明中查看。无需开发服务器、CDN 或额外宿主端口。

## 关键实现约束

- **非安全上下文兼容（`PRD 8.1.2`, `10.2`, `AT27`）**：方案 A 默认通过 Tailnet `http://<Tailnet-IP>:8080` 访问，浏览器会禁用 `navigator.clipboard`、Service Worker 与 WebAuthn 等仅限安全上下文的 API。
- 所有安装配置、YAML、HuJSON Patch 片段与部署脚本**必须**同时提供文件下载与可选择文本框手动复制降级，不得依赖已弃用的 `document.execCommand('copy')` 或在复制失败时虚报成功。
- 严禁在前端代码中嵌入或模拟高风险 DERP 审批密钥；审批跳转至 Manager 独立 Tailnet HTTPS 页面或提示本机 CLI 操作。
