# Phase 0 技术准入验证报告（G08：SQLite WAL 并发、在线备份、留存清理与磁盘预算基准）

- **Gate ID**：`G08`
- **日期**：2026-12-10
- **状态**：`IN_PROGRESS`（SQLite WAL 并发读写、`VACUUM INTO` 在线一致备份、分批留存清理与磁盘预算保护基线已实测完成；三种接入模式 `Lite`/`Full`/`Embedded` 的内存/CPU/吞吐对照及 Android 真机电量对比尚待 `G01–G03` 运行时集成后完成）
- **关联 PRD ID**：`T6`, `T60`, `T64`, `AT25`, `AT26`, `A10`, `PRD 8.7`, `PRD 12.1`

---

## 1. 基准环境与候选存储引擎

| 组件 / 参数 | 实测环境 / 配置 | 备注 |
|---|---|---|
| CPU / 架构 | `Intel(R) Xeon(R) CPU @ 2.30GHz` (`linux/amd64`), 2 vCPU | 共享 DevBox 虚拟机实测 |
| 内存 / OS | 7.8 GiB RAM, Linux `6.18.65`, Go `1.26.1` | 临时库目录使用 `testing.TB.TempDir()` |
| SQLite 驱动候选 | `modernc.org/sqlite v1.64.0`（纯 Go 转译，无 CGo） | **仅作为 Phase 0 基准测试候选，尚未经 ADR 正式冻结（`A10`）**；独立子模块 [go.mod](go.mod) 已直接声明 `require modernc.org/sqlite v1.64.0`（通过 `go mod tidy -diff` 空差异与 `go mod verify`），与根 `go.mod` 严格隔离 |
| SQLite WAL PRAGMA 基线 | `auto_vacuum = INCREMENTAL`、`journal_mode = WAL`、`synchronous = NORMAL`、`busy_timeout = 5000`、`foreign_keys = ON` | 独立写连接池（`MaxOpenConns=1`）+ 读连接池（`MaxOpenConns=4`） |
| 拓扑与写入模型 | 50 逻辑节点、10 活跃客户端 × 10 活跃链路 = 100 条活跃链路；每批 100 条 `link_samples` + 10 条 `events`（共 110 行/事务） | 依据 [PRD.md](../../../PRD.md) 第 `12.1` 节基线与 [ARCHITECTURE.md](../../../docs/ARCHITECTURE.md) §6.1 分表 |

> 依据文档：[PRD.md](../../../PRD.md)（8.7 节、12.1 节、`AT26`）、[TESTING.md](../../../docs/TESTING.md) 第 3 节。

---

## 2. 验证步骤与复现命令

```bash
# 在独立子模块目录执行，不污染仓库根 go.mod
cd test/phase0/g08-benchmarks
gofmt -w sqlite_bench_test.go
go mod tidy -diff
go mod verify
go vet ./...
go test -race -v -count=1 ./...
go test -v -count=1 ./...
go test -bench=BenchmarkSQLiteWALBatchWrite -benchmem -run=^$ ./...
```

---

## 3. 实测数据与原始证据

### 3.1 `BenchmarkSQLiteWALBatchWrite`（非 `-race` 标准基准，110 行/批次）

```text
goos: linux
goarch: amd64
pkg: github.com/molicherry/Tailnet-Observer/test/phase0/g08-benchmarks
cpu: Intel(R) Xeon(R) CPU @ 2.30GHz
BenchmarkSQLiteWALBatchWrite-2   	     183	   7690864 ns/op	        34.99 p95_ms	     14303 rows/s	   61694 B/op	    1174 allocs/op
PASS
ok  	github.com/molicherry/Tailnet-Observer/test/phase0/g08-benchmarks	2.657s
```

- **单批提交均值**：`7.69 ms/batch`（100 条 `link_samples` + 10 条 `events`）
- **p95 提交延迟**：`34.99 ms`
- **持续写入吞吐**：`14,303 rows/s`（约 `130 batches/s`）
- **每次批次分配**：`61,694 B/op`，`1,174 allocs/op`

### 3.2 功能与并发压测明细（`sqlite_bench_test.go`）

| 测试用例 | 非 `-race` 实测结果 | `-race` 竞态检测结果 | 关键结论 |
|---|---|---|---|
| `TestSQLiteWALConcurrentWriteAndLongRead` | 100 批（11,000 行）耗时 `589 ms`，吞吐 `18,690.0 rows/s`，`p50=4.15 ms`，`p95=14.29 ms`，`db=716,800 B`，`wal=31,011,272 B` | 100 批耗时 `15.24 s`，吞吐 `721.8 rows/s`，`p50=147.64 ms`，`p95=229.45 ms` | 并发长读快照（5,000 历史行全聚合）期间 **0 次 `SQLITE_BUSY`**，快照隔离一致；长读事务会阻塞 WAL 帧回卷直至读事务提交，生产需对长读设置查询超时与分页。 |
| `TestSQLiteWALOnlineBackupVACUUMInto` | 并发写入下 `VACUUM INTO` 耗时 `66 ms`，备份 `716,800 B`（`samples=5100, events=510`），`PRAGMA integrity_check` = `ok` | 耗时 `1.241 s`，备份 `708,608 B`（`samples=5050, events=505`），`integrity=ok` | 在线快照备份与持续并发写入完全兼容，无需停机或锁死写入，禁止直接拷贝 `-wal` 文件组合。 |
| `TestSQLiteWALBatchedRetentionVacuumCheckpoint` | 16 批（每批 500 行）共删除 `8,000` 条过期样本，保留 `4,000` 条近期样本；`db` 由 `1,323,008 B` 降至 `589,824 B`（`-55.4%`）；最终 `wal_checkpoint(PASSIVE)` 返回 `busy=0, log=725, moved=725` | 同样零错误通过，`db` 由 `1,323,008 B` 降至 `589,824 B`，`chkpt=(busy=0,log=989,moved=989)` | 小事务分批删除 + `incremental_vacuum(100)` 在并发读取下不阻塞；`PASSIVE` checkpoint 可全量回写页面，但仅在 `TRUNCATE` 时收缩 `-wal` 物理文件大小。 |
| `TestSQLiteDiskBudgetGuard` | 512 KiB（`524,288 B`）预算下触发 `8` 次有界淘汰，最终 DB+WAL 占用 `464,992 B`；保留全部 `100` 条高优先级样本并写入 `8` 条 `audit_logs`（`telemetry.budget_drop`） | 同上，全部通过（`final_footprint=464,992 B < 524,288 B`） | 满载超预算时优先淘汰低优先级/最旧遥测并记录缺口审计，不崩溃、不阻塞数据面。 |

---

## 4. 准入结论与遗留风险

- **结论**：`IN_PROGRESS`
- **已验证基线**：单核/双核环境下 `modernc.org/sqlite` 在 WAL 模式下可稳定支撑 `14,303–18,690 rows/s` 批量写入（远超 50 节点 × 100 活跃链路基线需求），并完整验证并发长读零 `SQLITE_BUSY`、`VACUUM INTO` 一致在线热备、500 行分批留存清理与磁盘预算保护（`AT26`）。
- **尚未完成的 `G08` 正式退出项（阻塞 `G08` 标记为 `PASS`）**：
  1. `Agent Lite`、`Agent Full`、`Agent Embedded`（开启 vs 关闭 SDK 对照组）在受控负载下的常驻内存（`≤ 30 MiB` / `≤ 15 MiB`）、稳态 CPU（`≤ 1%`）与加密隧道吞吐损耗（`≤ 3%`）实测（依赖 `G01–G03` 运行时补丁集成）；
  2. 在同一台 Android 真机上以普通应用权限运行 `FlClash`，对照测量前后台与息屏省电心跳功耗；
  3. 正式数据库引擎最终选型（`modernc.org/sqlite` vs `mattn/go-sqlite3` 等）及 `PRD 12.1` 量化基线仍待通过独立 ADR（`A10`）正式冻结。
