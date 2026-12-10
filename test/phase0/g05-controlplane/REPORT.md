# Phase 0 技术准入验证报告（G05：官方控制平面 HuJSON / ETag / 412 / OAuth 原型）

> 依据模板：[TEMPLATE.md](../TEMPLATE.md)  
> 权威基线：[PRD.md](../../../PRD.md)（第 7.6、8.1.2、9.5、9.7、13.1 节；`D02`、`D06`、`D10`、`T47`、`T49`、`T54`、`T58`、`T72`、`T80`、`AT01`、`AT20`、`AT21`、`AT32`）

- **Gate ID**：`G05`
- **日期**：2026-12-10
- **状态**：`IN_PROGRESS`（local HuJSON/ETag/412/OAuth prototype verified; live Tailscale Tailnet login, Scheme A/C with MagicDNS/HTTPS off, and live OAuth scope confirmation pending live Tailnet credentials）
- **关联 PRD ID**：`D02`, `D06`, `D10`, `T40`, `T47`, `T49`, `T54`, `T58`, `T72`, `T80`, `AT01`, `AT20`, `AT21`, `AT32`

---

## 1. 固定上游与构建环境

| 仓库 / 组件 | 仓库 URL / 来源 | 固定 Commit / 版本 | 校验和 / 备注 |
|---|---|---|---|
| `tailscale` | `https://github.com/tailscale/tailscale.git` | `v1.106.4`（参考 `client/tailscale/acl.go`、`tailcfg/derpmap.go`） | 本阶段基于固定版本协议契约构建离线本地 Mock 与 `httptest` 验证；未连接真实 Tailnet |
| `github.com/tailscale/hujson` | `go.mod` 锁定依赖 | `v0.0.0-20261208193648-91791f591629` | 直接用于 HuJSON AST 解析、RFC 6902 `Value.Patch` 局部修改与 `Standardize` 语义校验 |
| 本地原型源码 | `test/phase0/g05-controlplane/` | [hujson_derp.go](hujson_derp.go)、[oauth_client.go](oauth_client.go)、[controlplane_test.go](controlplane_test.go) | 包名 `g05controlplane`；接口骨架对齐 [ARCHITECTURE.md](../../../docs/ARCHITECTURE.md) §5 与 [DERP.md](../../../docs/DERP.md) §3 |
| 测试硬件 / OS / Go 环境 | Linux `amd64` 远程开发容器 | Go `go1.26.1 linux/amd64` | 全程离线执行，零 `InsecureSkipVerify`，所有测试数据使用 RFC 5737 / `.example.com` / 合成脱敏凭据 |

---

## 2. 验证步骤与复现命令

### 2.1 原型设计与关键工程发现

1. **HuJSON 局部保留与 `hujson` 克隆/标准化边界验证**（[hujson_derp.go](hujson_derp.go)）：
   - `ManagedDERPNode`（仅暴露 `Name`、`RegionID`、`HostName`、`IPv4`、`IPv6`、`STUNPort`、`DERPPort`，刻意省略 `InsecureForTests`）与 `ManagedDERPRegion`（严格校验 `900 <= RegionID <= 999`、合法域名且拒绝纯 IPv4/IPv6 作为 `HostName`、显式端口 `1..65535`）。
   - `PatchManagedDERPRegion` 与 `RemoveManagedDERPRegion` 通过 `hujson.Value.Patch`（RFC 6902 JSON Patch）仅定位/创建/更新/移除 `derpMap.regions.<id>`，并调用 `VerifyUnmanagedPreserved` 对 `hujson.Standardize` 后的剩余全策略（`acls`、`grants`、`groups`、`tagOwners`、`nodeAttrs`、`tests`、`omitDefaultRegions`、未受管 Region）做 `reflect.DeepEqual` 语义校验及受管条目外全部 `//` 与 `/* */` 注释一致性检查。
   - **Phase 0 实测关键发现**：实测发现上游 `hujson.Value.Clone()` 内部 `copyBytes([]byte{})` 在复制非 `nil` 空切片时因 `append([]byte(nil), b...)` 返回 `nil`，导致所有对象/数组的尾随逗号（`AfterExtra = []byte{}`）丢失；同时 `hujson.Standardize(b)` 会就地改写别名字节切片中的注释。原型通过 `hujson.Parse(bytes.Clone(rawHuJSON))` 与标准化前显式 `bytes.Clone` 彻底规避上述两处副作用，确保所有非受管尾随逗号与注释原样保留。
   - `ExportDERPPatch` 在通过 `VerifyUnmanagedPreserved` 校验后输出只读 HuJSON 片段与标准行级 Unified Diff，供 `AwaitingManualPublish` / GitOps 场景使用，不发起写请求。

2. **Tailscale v1.106.4 ACL/ETag/412 与 OAuth 最小权限原型**（[oauth_client.go](oauth_client.go)）：
   - 定义供应商无关的 `ControlPlaneReadProvider` 与 `ControlPlaneWriteProvider`（对齐 [ARCHITECTURE.md](../../../docs/ARCHITECTURE.md) §5），并通过 `HeadscaleStubProvider` 验证 P1 接口可扩展性且不泄漏 Tailscale 专有类型。
   - `TailscalePolicyClient` 实现 `GET /api/v2/tailnet/{tailnet}/acl?details=1`（`Accept: application/hujson`，兼容 `{"acl": <base64-bytes>, "warnings": [...]}` 封装与直接 `application/hujson` 响应）及 `POST /api/v2/tailnet/{tailnet}/acl`（`Content-Type: application/hujson`、`Accept: application/hujson`、强制 `If-Match: <etag>`）。
   - 强制守卫：空 `ETag` 在发起 HTTP 请求前即返回 `ErrMissingETag`；遇到 `HTTP 412 Precondition Failed` 立即包装返回 `ErrPolicyConflict` 且**零重试**；`RollbackManagedDERP` 重新读取最新策略与 `ETag` 进行条件补偿回滚，遇 `412` 同样中止；非环回 `http://` 端点与 HTTP 重定向均被拒绝。
   - `FetchOAuthToken` 校验最小权限 scope 集合（`policy_file`、`devices:core:read`、`devices:posture_attributes`），拒绝空 scope、缺项及 `all`/`*`/`auth_keys`/`devices:core` 等越权 scope，并对 `clientSecret`、`accessToken` 在错误文本、`String()`、`GoString()`、`LogValue()`、`MarshalJSON()` 与 `RedactedSummary()` 中执行全路径脱敏（`T40`）。

```mermaid
flowchart TD
    G["GET /acl?details=1 + ETag"] --> P["PatchManagedDERPRegion (900..999)"]
    P --> V{"VerifyUnmanagedPreserved"}
    V -->|"非受管字段或注释变更"| A["中止写入并报错"]
    V -->|"通过且仅导出模式"| E["ExportDERPPatch (AwaitingManualPublish)"]
    V -->|"通过且自动写入"| C{"ETag 非空?"}
    C -->|"空"| ME["客户端直接拒绝 (ErrMissingETag)"]
    C -->|"非空"| POST["POST /acl + If-Match"]
    POST -->|"HTTP 412"| CF["中止并要求重读/重规划/重审批 (ErrPolicyConflict)"]
    POST -->|"HTTP 200"| OK["返回 newETag 供后续提交确认"]
```

### 2.2 复现命令

```bash
gofmt -l test/phase0/g05-controlplane/
go vet ./test/phase0/g05-controlplane/...
go test -race -v -count=1 ./test/phase0/g05-controlplane/...
go test ./...
```

---

## 3. 实测数据与原始证据

### 3.1 单元测试与故障注入实测摘要（全量本地确定性测试，[TESTING.md](../../../docs/TESTING.md) §5.1）

| 测试用例 | 覆盖需求 | 实测结果 | 关键断言证据 |
|---|---|---|---|
| `TestManagedDERPNode_NoInsecureForTestsField` | `T49`, `T54` | PASS | 反射确认 `ManagedDERPNode` 未暴露 `InsecureForTests` |
| `TestValidateManagedDERPRegion_Table`（21 个子用例） | `T49`, `PRD 9.3/9.5` | PASS | 接受 `900/950/999`；拒绝 `<900` / `>999`、纯 IPv4/IPv6 `HostName`、带端口/scheme/单标签域名、端口 `0`/`-1`/`65536`、空节点与 `RegionID` 不一致 |
| `TestPatchAndRemoveManagedDERPRegion_PreservesCommentsAndUnmanaged` | `T49`, `AT20` | PASS | 插入/更新/删除 Region `901` 全流程保留全量 `//`、`/* */`、尾随逗号、`omitDefaultRegions: false`、Region `900` 及 `acls`/`grants`/`groups`/`tagOwners`/`nodeAttrs`/`tests` |
| `TestPatchManagedDERPRegion_CreatesMissingDerpMapOrRegions` | `T49` | PASS | 无 `derpMap` 或仅有 `derpMap.omitDefaultRegions` 时按需创建 `regions` 且通过 `VerifyUnmanagedPreserved` |
| `TestRemoveManagedDERPRegion_PrecedingManagedPreservesFollowingUnmanagedComment` | `T49` | PASS | 移除先序受管 Region `901` 后保留后续未受管 Region `900` 前置注释 |
| `TestVerifyUnmanagedPreserved_CatchesTampering`（7 个子用例） | `T49`, `AT20` | PASS | 篡改 ACL、`omitDefaultRegions`、Region `900` 或删改/注入外部注释均触发 `ErrUnmanagedPolicyModified` |
| `TestPutPolicyHuJSONIfMatch_RejectsMissingETagBeforeHTTP` | `T49`, `AT20` | PASS | 空/空白 `ETag` 在 HTTP 请求前返回 `ErrMissingETag`（服务端请求计数 `== 0`） |
| `TestTailscalePolicyClient_ProtocolAnd412Conflict`（3 个子用例） | `T49`, `T54`, `AT20` | PASS | TLS mock 验证 `?details=1` base64 封装与直返 `application/hujson`；`HTTP 412` 返回 `ErrPolicyConflict`、`POST` 次数 `== 1`（零重试）且服务端策略未被覆盖；拒绝非环回 `http://` |
| `TestRollbackManagedDERP`（4 个子用例） | `T49`, `T72`, `T80`, `AT21`, `AT32` | PASS | 重读最新策略与 `ETag` 条件回滚（移除新增或恢复旧版）；并发冲突返回 `ErrPolicyConflict`；缺失时幂等空转 |
| `TestExportDERPPatch_ReadOnlyNoWriteCalls` | `T49`, `AT20` | PASS | 输出只读 HuJSON 片段与 Unified Diff，服务端写请求次数 `== 0` |
| `TestOAuthScopesAndSecretRedaction`（11 个子用例） | `T40`, `PRD 9.5/9.7` | PASS | 校验 `policy_file` + `devices:core:read` + `devices:posture_attributes`；拒绝空、`all`、`*`、`devices:core`、`auth_keys` 及服务端越权响应；所有错误/摘要/`slog`/JSON 输出均不含合成 `clientSecret` 或 `accessToken` |
| `TestControlPlaneInterfacesAndHeadscaleStub` | `D02`, `T47` | PASS | 验证 `ControlPlaneReadProvider`/`ControlPlaneWriteProvider` 与 `HeadscaleStubProvider` P1 占位隔离 |
| `TestNewTailscalePolicyClientWithOAuth_AndRedirectBlock` | `T49`, `T54`, `8.1.2` | PASS | 端到端 TLS OAuth 换票 + 读取 + Patch + `If-Match` 写入通过；非法 HuJSON 客户端拦截；HTTP 重定向被 `ErrRedirectBlocked` 阻断 |

### 3.2 原始命令输出摘要

```text
$ gofmt -l test/phase0/g05-controlplane/
(empty)

$ go vet ./test/phase0/g05-controlplane/...
(exit 0)

$ go test -race -v -count=1 ./test/phase0/g05-controlplane/...
=== RUN   TestManagedDERPNode_NoInsecureForTestsField
--- PASS: TestManagedDERPNode_NoInsecureForTestsField (0.00s)
=== RUN   TestValidateManagedDERPRegion_Table
--- PASS: TestValidateManagedDERPRegion_Table (0.01s)
=== RUN   TestPatchAndRemoveManagedDERPRegion_PreservesCommentsAndUnmanaged
--- PASS: TestPatchAndRemoveManagedDERPRegion_PreservesCommentsAndUnmanaged (0.06s)
=== RUN   TestPatchManagedDERPRegion_CreatesMissingDerpMapOrRegions
--- PASS: TestPatchManagedDERPRegion_CreatesMissingDerpMapOrRegions (0.01s)
=== RUN   TestRemoveManagedDERPRegion_PrecedingManagedPreservesFollowingUnmanagedComment
--- PASS: TestRemoveManagedDERPRegion_PrecedingManagedPreservesFollowingUnmanagedComment (0.00s)
=== RUN   TestVerifyUnmanagedPreserved_CatchesTampering
--- PASS: TestVerifyUnmanagedPreserved_CatchesTampering (0.04s)
=== RUN   TestPutPolicyHuJSONIfMatch_RejectsMissingETagBeforeHTTP
--- PASS: TestPutPolicyHuJSONIfMatch_RejectsMissingETagBeforeHTTP (0.00s)
=== RUN   TestTailscalePolicyClient_ProtocolAnd412Conflict
--- PASS: TestTailscalePolicyClient_ProtocolAnd412Conflict (0.06s)
=== RUN   TestRollbackManagedDERP
--- PASS: TestRollbackManagedDERP (0.08s)
=== RUN   TestExportDERPPatch_ReadOnlyNoWriteCalls
--- PASS: TestExportDERPPatch_ReadOnlyNoWriteCalls (0.02s)
=== RUN   TestOAuthScopesAndSecretRedaction
--- PASS: TestOAuthScopesAndSecretRedaction (0.04s)
=== RUN   TestControlPlaneInterfacesAndHeadscaleStub
--- PASS: TestControlPlaneInterfacesAndHeadscaleStub (0.01s)
=== RUN   TestNewTailscalePolicyClientWithOAuth_AndRedirectBlock
--- PASS: TestNewTailscalePolicyClientWithOAuth_AndRedirectBlock (0.04s)
PASS
ok  	github.com/molicherry/Tailnet-Observer/test/phase0/g05-controlplane	1.435s
```

- 无任何真实 Token、Auth Key、私钥或真实域名入库（全部使用 RFC 5737 `192.0.2.x`、`2001:db8::/32`、`.example.com` 与 `tskey-auth-test-REDACTED` / `tskey-api-test-REDACTED`）。

---

## 4. 准入结论与遗留风险

- **结论**：`IN_PROGRESS` — local HuJSON/ETag/412/OAuth prototype verified; live Tailscale Tailnet login, Scheme A/C with MagicDNS/HTTPS off, and live OAuth scope confirmation pending live Tailnet credentials.
- **已完成验证（本地离线原型）**：
  - `hujson.Value.Patch` 局部维护受管 Region `900–999` 且保持全策略其余键值、尾随逗号及 `//`/`/* */` 注释完整；
  - `ETag` / `If-Match` 强制校验、`HTTP 412` 冲突无重试中止、条件回滚与只读 Patch 导出；
  - Tailscale OAuth 最小 scope 约束（`policy_file`、`devices:core:read`、`devices:posture_attributes`）与全路径凭据脱敏；
  - `ControlPlaneReadProvider` / `ControlPlaneWriteProvider` 与 `HeadscaleStubProvider` P1 抽象验证。
- **待实测阻塞项（进入 `PASS` 前必测，需真实 Tailnet 凭据与测试环境）**：
  - [ ] 使用真实官方 Tailscale 测试 Tailnet 验证控制平面登录、关闭官方 HTTPS Certificates 与 MagicDNS 时方案 A（Tailnet HTTP）及自有域名公共 CA 方案 C（含 `server_tailnet_ip` 专用直拨与 CT 风险提示，见 [ROADMAP.md](../../../docs/ROADMAP.md) Step P0-3 / `AT01`）；
  - [ ] 对照官方 `v1.106.4` 真实 SaaS 控制平面实测 `OAuth Client` 仅授予 `policy_file` + `devices:core:read` + `devices:posture_attributes` 时 `GET /api/v2/tailnet/-/acl?details=1` 与 `POST /api/v2/tailnet/-/acl` 的实际响应头（`ETag` 强/弱格式）、412 冲突错误体及 `warnings` 返回字段；
  - [ ] 推进到 Phase 1 时结合 [ARCHITECTURE.md](../../../docs/ARCHITECTURE.md) §5 与 ADR 冻结 `internal/controlplane` 正式接口签名，将本原型能力迁入生产包。
