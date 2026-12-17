# 11 新旧数据一致性及故障注入验收

Status: done

Blocked by: [05 历史数据迁移、核对及回退机制](./05-historical-migration.md)、[07 资产分析及持仓明细异常提示](./07-asset-analysis.md)、[08 走势、月历、盈亏及收益率重构](./08-performance.md)、[09 日终行情自动回补与历史指标修正](./09-closing-price-backfill.md)、[10 最新采集页面与任务运行诊断](./10-diagnostics.md)

[重构规格](../spec.md) · [开发与代码规范](../../../Docs/开发与代码规范.md)

## What to build

在切换前验证新路径的结果可以解释，单点故障不会破坏其他任务或后续采集。

## 验收条件

- [x] 隔离 PostgreSQL 与模拟服务覆盖规格全部验收场景，记录版本、命令、预期与实测。按账号、钱包和时点核对数量、报价、确认、人工回补和金额。
- [x] 单列日终时点、沿用及可比范围变化造成的差异。无法解释的差异阻止切换，验证迁移重跑与回退。
- [x] 分别注入交易所整体超时、钱包 panic、单钱包写入失败、行情全失败、429、5xx、慢分页和凭据失效。核对独立成功、预算、限频、探测及恢复。
- [x] 模拟并发刷新、迟到结果、回补卡住、失锁与重启。验证任务不重叠、记录无重复、后续周期正常，多轮结束后 goroutine 和连接无持续增长。
- [x] 通过刷新与查询 API、桌面和移动端核对明细、汇总、收益及诊断。交付验收记录、未决差异和切换结论。

## 验收记录

集成基线为 `92a7e6d6eb9ac43975c75578d312a5a82b702047`。Go 1.25.7、Docker PostgreSQL 17.11、Node 24.22.0、Chrome 159.0.8154.59。数据库、交易所响应、历史 K 线与浏览器夹具均为合成输入。底层 Go 测试经过真实 PostgreSQL 和刷新、查询接口，浏览器测试用固定 API 夹具检查正式构建与离线产物。

### 数据核对与预期差异

| 场景及复现用例 | 实测 |
| --- | --- |
| `TestQuantityConfirmationHistory`、`TestStoreSharesReplaysAndReadsPricesAsOf` | 100 项夹具仅变化项增加版本，未变复采仅确认，真正清仓写零，分页部分结果及失败保留上次确认。同标的和报价口径在同目标时点跨账号复用，等价行情的下一时点仍有新观察。 |
| `TestIndependentRefreshFaultSequenceAndResourceRecovery`、`TestCarryLastCompleteDistributionThroughConsecutiveFailures`、`TestCarriedContractEquityUsesOnlyOriginalEquityAndFX` | 逐批读回 180,000 → 182,000 → 273,000 USD。连续双失败维持 273,000 USD，数量来自第 3 批、报价来自第 2 批，严格实采总额留空。恢复批读回严格实采 368,000 USD。赎回故障期间仅计 1 BTC，健康钱包的实采变化仍可核对。合约失败沿用实采权益并更新汇率。 |
| `TestMigratedCalendarExplainsClosingCutoffAndCanRollBack` | 同一组已迁移钱包，期初 100 USD，23:30 为 110 USD，23:50 为 120 USD。旧日终和盈亏为 120/20 USD，独立读取的北京时间 23:45 日终和盈亏为 110/10 USD，收益率 10%，次日期初 110 USD。切回后旧日历与原响应逐字节一致。 |
| `TestFirstWalletValuationUsesLaterSameSlotPrice`、`TestLegacyRefreshAppliesBalanceCutoffToEachOKXPriceLeg` | 同一刻钟内余额观察后取得的合格报价可用于独立实时估值，首个钱包为 20 USD。旧批次按余额观察时间核查盘口及汇率，晚于截止的价格仍为空。 |
| `TestIndependentHistoryComparesOnlyUsableAccounts`、`TestIndependentHistoryPinsTodayAndComparesPeriodEndpoints`、`TestIndependentHistoryReusesEquityAcrossLateCommit` | A 从 100 到 110 USD，B 两端未知，C 仅期末新增 50 USD，期末已知小计 160 USD，只有 A 可比，盈亏 10 USD、收益率 10%、净流入为空。钱包范围变更和非正期初按规则排除对应比较或收益率。主卡锚点固定已读今日权益，走势、月历与日明细一致，迟交结果在刷新锚点后才生效。 |
| `TestClosingBackfillRepairsTwoDaysFromConfirmedHoldings`、`TestClosingBackfillAtStartupDoesNotBlockRefreshAndResumesAfterCancel`、`TestHistoryUsesLastCompleteBatchWithinBeijingDay` | 停机两日只请求两组日终 K 线及汇率。日终 196 和 245 USD，次日期初 196 USD，第二日盈亏 49 USD、收益率 25%。日内仍 160 USD，排除 23:45 后的 999 USD 行情，保留原始行情、失败和数量沿用。人工回补在新旧历史读取中均为 135 USD，自动任务跳过该人工回补。 |

隔离迁移命令使用空库 `is_test_11_migration`。先使用 `TestInterruptedMigrationResumesIntoLaterObservations` 注入中断、清仓和较晚实采。命令读回 2 批、2 次确认、1 条已核对报价、0 个待办及 0 个差异，重跑转换 0 批，`legacy-read` 比对一致。再用 `TestMigrationReconcilesSharedPricesFailuresAndOriginalHistory` 注入同一时点、标的和口径的冲突。报告定位到合成账号、spot 钱包和北京时间 23:30，报价 11 与共享报价 10 造成 22 → 20 USD，分别报 `quote_conflict` 和 `observed_amount_mismatch`，退出码 3。另一批分别保留缺报价依据和未观察钱包。人工回补计数 2，旧日历为 24 USD，原始估值 20 USD。以上四条均由夹具刻意产生并可追溯，移交时没有未解释的合成差异。

### 故障注入与资源

- `TestIndependentRefreshFaultSequenceAndResourceRecovery` 经 `POST /api/v1/refresh` 同轮采集 Binance spot 与 OKX 三个钱包。分别注入 Binance 数量超时、OKX 整体超时、全行情失败，并验证健康一侧独立成功。用批次观察诊断定位数量和价格结果，用时点估值逐批核对金额及两种来源。每组跑 8 轮连续双失败并完成恢复。预热固定 6 条测试连接，每轮等待恢复 6/6 空闲。启用竞态检测重复 5 组共 60 轮，轮次结束后的采样均为 3 个 goroutine、6/6 条空闲连接。
- `TestRefreshIsolatesPanicTimeoutAndWalletWriteFailure` 通过刷新接口验证钱包 panic、超时、归属错误和兄弟钱包提交。`TestQuantityWriteFailureRollsBackOnlyItsWallet` 额外以真实 PostgreSQL 22003 注入写入失败，原 2 BTC 不被部分提交覆盖，健康钱包成功，重试只新增一次确认与版本。
- `TestHoldingSyncAPIPersistsRetryDiagnostics`、`TestHoldingReadersRetryWireFailureButNotDeliveredInvalidJSON`、`TestEarnRetryThenPreviousAccountSnapshot`、`TestFixedEarnDeadlineKeepsVerifiedFlexibleBalance`、`TestWalletSharesRetryBudgetAcrossPages`、`TestRequestDiagnosticsFollowRateLimitCircuitAndProbe` 等用例覆盖 429 重试时间、5xx、凭据无权限、慢分页、钱包共享重试预算、单探测和成功恢复。已成功的 Earn 活期页取 1 次，失败定期页共取 2 次。受保护诊断保留页码、原因和真实次数，并对凭据、签名与合成账单内容脱敏。
- `TestRefreshPersistsAndReusesInFlight`、`TestSchedulerCollectsAfterManualRefreshCrossesSlot`、`TestSchedulerReacquiresLockAfterDatabaseDisconnect`、`TestIndependentStartupRecoversInterruptedTasksWithAutomaticSyncDisabled`、`TestPriceClaimRejectsResultFromDisplacedCollector` 和日终回补用例覆盖并发刷新共享批次、跨刻钟补采、杀掉锁连接后重连、启动恢复遗留状态、接管后拒绝迟到报价、挂起回补去重且不阻塞正常刷新。报价接管仅保留新执行者的 22 USD。
- 指定用例 `TestRegisteredBrokerBindingAndRefresh` 基线失败，测试库的绑定时间约比应用进程快 0.9 秒。同一根因也使应用观察时间早于启用判断，首轮旧批次和独立数量写入均可能失败。新绑定从应用时钟记录 `enabledFrom`，重绑沿用原启用时间。回归连续 20 次成功，首次供旧详情查询与独立估值读取的金额均为 1 USD。另将直接插库的 Earn 夹具改用应用时钟，5xx 恢复后的首批仍为 80 USD。

### 复现命令与下游

所有命令从 11 worktree 执行。Go 集成用例按旧演示夹具要求使用空库，每次全量复现使用新空库。设置 `BIFROST_TEST_DATABASE_URL` 为 11 票空合成库 URL，`BIFROST_AUTH_TEST_DATABASE_URL` 为另一空合成库，`BIFROST_UPGRADE_PGBIN` 指向本地 PostgreSQL 的原生 bin。故障竞态回归可使用原 11 专用库，动态账号与标的避免污染。全量复验使用 `is_test_11_final`，认证使用 `is_test_11_auth`。此前重复对已包含「缺价演示」的数据库跑全量时，`TestPersistedOverview` 因固定夹具读到第二批而失败。该演示用例需要从空库开始。最终 Go 全量通过 21 个测试包中的 440 项（含子测试），无跳过，包含从 024 升级及重跑。

```sh
go test -p 1 -count=1 -v ./cmd/... ./db/... ./internal/...
go test -race -p 1 -count=5 -v ./internal/current -run '^TestIndependentRefreshFaultSequenceAndResourceRecovery$'
go test ./cmd/bifrost -count=20 -run '^TestRegisteredBrokerBindingAndRefresh$'
npm --prefix web run lint
npm --prefix web run format:check
npm --prefix web test
npm --prefix web run build
npm --prefix ui-preview run build
node web/tests/independent-valuation.browser.mjs
node web/tests/latest-holdings.browser.mjs
node web/tests/dashboard-performance-calendar.browser.mjs
node web/tests/trade-replay.browser.mjs
npm --prefix ui-preview run test:browser
```

从另一空库复现 CLI 时，将 `BIFROST_TEST_DATABASE_URL` 和 `BIFROST_HISTORY_DATABASE_URL` 设置为该库。运行中断恢复用例、编译命令并以当前时间为 `CUTOFF`，从该夹具取原 180,000 USD 行对应的批次 UUID 为 `BATCH`。运行冲突用例后重复 `verify` 应退出 3。

```sh
go test ./internal/historymigration -count=1 -run '^TestInterruptedMigrationResumesIntoLaterObservations$'
mkdir -p coverage/is11
go build -o coverage/is11/bifrost-history ./cmd/bifrost-history
coverage/is11/bifrost-history legacy-read -batch "$BATCH" > coverage/is11/legacy-before.json
coverage/is11/bifrost-history verify -through "$CUTOFF"
coverage/is11/bifrost-history migrate -through "$CUTOFF"
coverage/is11/bifrost-history legacy-read -batch "$BATCH" > coverage/is11/legacy-after.json
cmp coverage/is11/legacy-before.json coverage/is11/legacy-after.json
go test ./internal/historymigration -count=1 -run '^TestMigrationReconcilesSharedPricesFailuresAndOriginalHistory$'
coverage/is11/bifrost-history verify -through "$CUTOFF"
```

正式构建 1440px 与移动 390px 验证独立数量/价格提示、休市正常状态、隐藏金额、账号筛选、回补后提示与一致的历史锚点。最新采集覆盖四档宽度、故障、在途复用及重新读取。收益月历覆盖北京跨月、区间、日明细和局部重试。交易重放与离线七个页面的四档宽度也通过。Web 单测 17 项通过，lint、格式检查、类型检查及两套构建通过。

12 票从受保护的 `GET /api/v1/capabilities` 启用 `independentSnapshots`。资产分析读 `GET /api/v1/valuation?basis=latest`，将相同选区及 `valuationId`、`targetAt`、`asOf` 传给走势、月历和日期明细。运行诊断读 `/api/v1/sync/diagnostics`，批次观察读 `/api/v1/sync/{batchId}/observations`。沿用现有契约及旧批次回退。正式切换仍由 12 票执行，在目标数据出现待转换批次、未解释差异或 `verify` 返回 3 时暂停切换。
