# Tailnet Observer 私网监控面板

Phase 2 首批页面使用 Vue 3、TypeScript、Vite 和 ECharts。依据 [PRD](../PRD.md)
D06、T1、T11、T35、T37、T40、T54、T67、AT04、AT05、AT27、G07 及
[ADR-0012](../docs/adr/0012-private-dashboard.md)。安装与首次登录见
[私网监控面板](../docs/PRIVATE-RUNTIME.md#私网监控面板)。数据语义见[协议说明](../docs/PROTOCOL.md)。

概览从最新 Lite 快照展示采集状态、可见节点数、当前业务链路与路径证据。
节点清单支持按名称、稳定 ID、私网地址、接入类型及链路筛选，详情页明确标出方向与未观测项。
当前仅有一个受管采集端，不能显示完整历史、双向矩阵或未提供的 RTT。页面没有演示数据回退。

## 开发与测试

在本目录使用 Node.js 24、npm 和根模块要求的 Go。Windows 可用 `npm.cmd`。

```sh
npm ci --ignore-scripts
npm test
npm run build
npx --no-install playwright install chromium
npm run test:browser
```

若已安装 Chrome，可跳过 Chromium 下载并为浏览器测试设置环境变量
`OBSERVER_TEST_BROWSER=chrome`。集成测试在本机回环启动临时 Go 服务，使用测试专用的
`observer.test` 名称、模拟的 WhoIs、临时 SQLite 和合成快照。只对独立测试浏览器设置
域名映射。测试覆盖普通 HTTP、首次建号、登录、退出、可见范围、移动布局与暂停刷新时的过期。
截图位于忽略的 `test-results/`。禁止使用真实配置或生产数据作为测试输入。

打包请从仓库根目录执行 `./scripts/build-private-runtime.ps1`。构建脚本只在 Linux
常驻程序中用 `observer_web` 嵌入 `dist/`，不提交编译产物。静态依赖随程序分发，
前端许可与声明可在面板私网说明中查看。无需开发服务器、CDN 或额外宿主端口。

## 关键实现约束

- **非安全上下文兼容（`PRD 8.1.2`, `10.2`, `AT27`）**：方案 A 默认通过 Tailnet `http://<Tailnet-IP>:8080` 访问，浏览器会禁用 `navigator.clipboard`、Service Worker 与 WebAuthn 等仅限安全上下文的 API。
- 所有安装配置、YAML、HuJSON Patch 片段与部署脚本**必须**同时提供文件下载与可选择文本框手动复制降级，不得依赖已弃用的 `document.execCommand('copy')` 或在复制失败时虚报成功。
- 严禁在前端代码中嵌入或模拟高风险 DERP 审批密钥；审批跳转至 Manager 独立 Tailnet HTTPS 页面或提示本机 CLI 操作。
