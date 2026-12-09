# web/ — Observer Web Dashboard

> 当前阶段：Phase 0 占位（将于 Phase 2 启动开发）  
> 推荐技术栈：Vue 3 + TypeScript + Vite + ECharts + Cytoscape.js（见 [PRD.md](../PRD.md) 4.4 节）

## 关键实现约束

- **非安全上下文兼容（`PRD 8.1.2`, `10.2`, `AT27`）**：方案 A 默认通过 Tailnet `http://<Tailnet-IP>:8080` 访问，浏览器会禁用 `navigator.clipboard`、Service Worker 与 WebAuthn 等仅限安全上下文的 API。
- 所有安装配置、YAML、HuJSON Patch 片段与部署脚本**必须**同时提供文件下载与可选择文本框手动复制降级，不得依赖已弃用的 `document.execCommand('copy')` 或在复制失败时虚报成功。
- 严禁在前端代码中嵌入或模拟高风险 DERP 审批密钥；审批跳转至 Manager 独立 Tailnet HTTPS 页面或提示本机 CLI 操作。
