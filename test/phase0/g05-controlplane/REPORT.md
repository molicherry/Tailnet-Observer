# Phase 0 技术准入验证报告（G05：官方控制平面 HuJSON / ETag / 412 / OAuth 原型）

> 依据模板：[TEMPLATE.md](../TEMPLATE.md)  
> 权威基线：[PRD.md](../../../PRD.md)（第 7.6、8.1.2、9.5、9.7、13.1 节；`D02`、`D06`、`D10`、`T47`、`T49`、`T54`、`T58`、`T72`、`T80`、`AT01`、`AT20`、`AT21`、`AT32`）

- **Gate ID**：`G05`
- **2026-12-14 补充**　[自有域名公共 CA 实测](../../phase2/SCHEME-C-2026-12-14.md)已通过 IPv4 与 IPv6 直拨、读回、重开和清理。
- **2026-12-13 补充**　[方案 C 预检](../SCHEME-C-LOCAL-2026-12-13.md)覆盖域名绑定、证书验证、IPv4 与 IPv6 双栈直拨。自有域名公共 CA 实网验收仍待完成。
- **2026-12-12 补充**　Windows Lite 在[同机双节点](../SCHEME-A-2026-12-12.md)和[跨主机连接 Linux 临时节点](../SCHEME-A-CROSS-HOST-2026-12-12.md)两次方案 A 实测中均通过入网、注册、上报、读回与重连检查。
- **日期**：2026-12-10（2026-12-11 增补真实 `api.tailscale.com` 条件写入与回滚实测）
- **状态**　`IN_PROGRESS`（HuJSON/ETag/412/OAuth 离线原型与真实 `api.tailscale.com` 最小三 scope/ETag/`If-Match`/`412`/注释保留/回滚实测均已通过，见 3.3。`oauth_client.go` 已同步加固强制 HTTP/1.1 与非空 HuJSON 对象预检。方案 A 专门环境与 DNS-01 续期仍待验证。）
- **关联 PRD ID**：`D02`, `D06`, `D10`, `T40`, `T47`, `T49`, `T54`, `T58`, `T72`, `T80`, `AT01`, `AT20`, `AT21`, `AT32`

---

## 1. 固定上游与构建环境

| 仓库 / 组件 | 仓库 URL / 来源 | 固定 Commit / 版本 | 校验和 / 备注 |
|---|---|---|---|
| `tailscale` | `https://github.com/tailscale/tailscale.git` | `v1.106.4`（参考 `client/tailscale/acl.go`、`tailcfg/derpmap.go`） | 3.1/3.2 基于固定版本协议契约构建离线本地 Mock 与 `httptest` 验证；3.3 已对真实 `api.tailscale.com` 执行条件写入实测 |
| `github.com/tailscale/hujson` | `go.mod` 锁定依赖 | `v0.0.0-20261208193648-91791f591629` | 直接用于 HuJSON AST 解析、RFC 6902 `Value.Patch` 局部修改与 `Standardize` 语义校验 |
| 本地原型源码 | `test/phase0/g05-controlplane/` | [hujson_derp.go](hujson_derp.go)、[oauth_client.go](oauth_client.go)、[controlplane_test.go](controlplane_test.go) | 包名 `g05controlplane`；接口骨架对齐 [ARCHITECTURE.md](../../../docs/ARCHITECTURE.md) §5 与 [DERP.md](../../../docs/DERP.md) §3 |
| 测试硬件 / OS / Go 环境 | Linux `amd64` 远程开发容器 | Go `go1.26.1 linux/amd64` | 单元测试全离线执行，零 `InsecureSkipVerify`，测试数据使用 RFC 5737 / `.example.com` / 合成脱敏凭据；3.3 真实控制平面实测见正文脱敏记录 |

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

### 3.3 真实控制平面 API 实测（2026-12-11）

前一节的全部结论建立在本地原型上。本节用独立 OAuth Client 对真实 `api.tailscale.com` 执行完整的条件写入周期。

**凭据与 scope**（token 响应的 `scope` 字段原文）：`devices:core:read devices:posture_attributes policy_file` — 与 `PRD` 第 9.5 节要求的三项逐一对应，无多余授权。

**验证矩阵**：

| 用例 | 请求 | 结果 |
|---|---|---|
| token 交换 | `POST /api/v2/oauth/token` | `200`，`expires_in=3600`，scope 精确匹配三项 |
| 读取 ACL 与 ETag | `GET /api/v2/tailnet/-/acl` | `200`，`content-type: application/hujson`，`etag` 响应头可得 |
| 过期 ETag 写入 | `POST /api/v2/tailnet/-/acl` + `If-Match: <stale>` | **`412`**，`{"message":"precondition failed, invalid old hash"}`，ACL 零改动（ETag 与字节数均不变） |
| 正确 ETag 写入 | `POST /api/v2/tailnet/-/acl` + `If-Match: <current>` | `200`，ETag 轮转 |
| HuJSON 注释保留 | 首行插入 `// g05-huJSON-comment-preservation-test` 后写入 | 回读 `1118 B`（原 `1078` + 注释 `39` + 换行 `1`），注释、自定义 `derpMap` 与 `tagOwners` 全部保留 |
| 回滚 | `POST /api/v2/tailnet/-/acl` + `If-Match: <新 ETag>`，body 为写入前备份 | `200`，ETag 回到写入前取值，`cmp` 与备份逐字节一致 |

**由此确认**：`ETag` 获取、`If-Match` 条件写入、`412` 冲突中止、HuJSON 注释保留与格式守恒四项均已在真实 API 上成立，`T49` / `T72` 的「禁止无条件覆盖」前提具备可执行证据。

**两条必须写入实现规范的工程发现**：

1. **`POST /api/v2/tailnet/-/acl` 在 HTTP/2 下会挂起**。同一请求在 curl 默认的 HTTP/2 上反复超时：TCP 与 TLS 均正常建立、请求已发出，但等不到响应；改为 `--http1.1` 后单次通过。危险之处在于「超时」并不等于「未生效」，若不强制 HTTP/1.1，调用方会在重试中反复写入。`internal/manager` 的 `PutPolicyHuJSONIfMatch` 实现必须显式固定 HTTP/1.1（`g05controlplane` 原型已通过克隆传输层强制 HTTP/1.1），并对超时后的状态做回读确认，不能假定失败。
2. **服务端对空或无效 body 不报错，而是套用默认 ACL 模板**。一次 payload 文件未成功生成的情况下，`--data-binary @file` 仍发出请求，服务端返回 `200` 并把整个 tailnet ACL 替换为官方示例模板，自定义 `derpMap` 与 `tagOwners` 随之丢失。这意味着「返回 200」不能作为写入成功的判据，必须在写入后回读比对关键字段；写入前亦须校验 payload 存在且为非空 HuJSON 对象（`g05controlplane` 原型已加客户端预检拦截空体与 `{}`）。

**事故与恢复记录**：上述第二条在一次实测中真实发生，影响窗口约 6 分钟（自定义 `derpMap` 与 `tagOwners` 短暂丢失，客户端可能回退至官方 DERP）。恢复依赖写入前留存的完整备份加 `If-Match` 条件写入，恢复后 ETag 与字节数均回到事故前取值。该事件已作为生产操作红线记入本节，后续任何 ACL 写入流程都必须先落盘 payload、校验字节数、再提交，且预先准备恢复命令。

## 4. 准入结论与遗留风险

- **结论**　`IN_PROGRESS`。真实控制平面的 OAuth scope、`ETag` 获取、`If-Match` 条件写入、`412` 冲突中止与 HuJSON 注释保留已全部实测通过（见 3.3）。方案 A 仍需在同时关闭官方 HTTPS Certificates 和 MagicDNS 的环境中验证，方案 C 仍需实网验证。
- **已完成验证（真实控制平面 API，2026-12-11）**：
  - OAuth client 实测 scope 恰为 `policy_file` + `devices:core:read` + `devices:posture_attributes`，无多余授权；
  - `GET /api/v2/tailnet/-/acl` 返回 `application/hujson` 与可用 `etag`；
  - 过期 `ETag` 写入返回 `412 precondition failed` 且 ACL 零改动；正确 `ETag` 写入返回 `200` 并轮转 `ETag`；
  - 首行注入注释后写入，回读注释与自定义 `derpMap` / `tagOwners` 全部保留；回滚后与备份逐字节一致；
  - 两条工程红线已记录并同步加固至 [oauth_client.go](oauth_client.go)：`POST /api/v2/tailnet/-/acl` 在 HTTP/2 下挂起须强制 HTTP/1.1；服务端对空/`{}` body 返回 `200` 并套用默认 ACL 模板，须预检拦截并写后回读。
- **已完成验证（本地离线原型）**：
  - `hujson.Value.Patch` 局部维护受管 Region `900–999` 且保持全策略其余键值、尾随逗号及 `//`/`/* */` 注释完整；
  - `ETag` / `If-Match` 强制校验、`HTTP 412` 冲突无重试中止、条件回滚与只读 Patch 导出；
  - Tailscale OAuth 最小 scope 约束与全路径凭据脱敏；
  - `ControlPlaneReadProvider` / `ControlPlaneWriteProvider` 与 `HeadscaleStubProvider` P1 抽象验证。
- **进入 `PASS` 前的待验证项**
  - [ ] 在关闭官方 HTTPS Certificates 与 MagicDNS 的 Tailnet 上验证方案 A，并实测方案 C（自有域名公共 CA，含 `server_tailnet_ip` 专用直拨与 CT 披露，见 [ROADMAP.md](../../../docs/ROADMAP.md) Step P0-3 / `AT01`）。
  - [ ] 推进 Phase 1 时结合 [ARCHITECTURE.md](../../../docs/ARCHITECTURE.md) §5 与 ADR 冻结 `internal/controlplane` 正式接口签名，将本原型能力迁入生产包，并把 3.3 的两条工程红线写入该实现。
