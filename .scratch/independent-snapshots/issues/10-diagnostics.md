# 10 最新采集页面与任务运行诊断

Status: done

Blocked by: [04 数量和行情独立调度及新增资产补价](./04-independent-scheduling.md)、[09 日终行情自动回补与历史指标修正](./09-closing-price-backfill.md)

[重构规格](../spec.md) · [开发与代码规范](../../../Docs/开发与代码规范.md)

## What to build

让管理员在最新采集页区分实际失败、正在恢复和已补齐的任务。

## 验收条件

- [x] 逐任务展示最近执行、最近成功、耗时、状态、原因、连续失败、重试次数及下次重试时间。未知时间留空。
- [x] 模拟限频、熔断、探测恢复和回补重启，核对状态、待补数量与进度，回补后仍能追溯原始失败。
- [x] 诊断接口、界面和日志均脱敏，不输出凭据、签名请求或真实账单。交易重放继续使用实采。
- [x] 更新 OpenAPI 和看板约定，用共享组件验证桌面、移动端和离线示例的状态变化及金额隐藏。

## 验收证据

- 在集成基线 `65c0269fa391a30e99a085e772d935f09ab854d9` 上使用本机 Docker 的空白 `is_test_10` 合成库执行全量 Go 测试，通过 436 项、25 个包。数据库应用迁移 `039_collection_diagnostics.sql`，调度迁移 `038` 随集成分支合入。
- `TestRequestDiagnosticsFollowRateLimitCircuitAndProbe` 使用虚拟时钟模拟 429、失败达到熔断阈值、探测期间和探测成功。确认未知成功时间为空，探测成功恢复失败计数，保留最近一次失败分类。请求执行器竞态测试通过 17 项。
- `TestHoldingSyncAPIPersistsRetryDiagnostics` 验证真实执行进度和重载后可见的重试记录。`TestCollectionDiagnosticsRedactsRejectedRequest` 向合成请求注入凭证、签名和账单标记，核对接口和日志只提供脱敏信息。
- `TestClosingBackfillAtStartupDoesNotBlockRefreshAndResumesAfterCancel` 在模拟历史请求挂起时仍完成普通采集。重建服务后补齐缺价，日终估值读回 204 USD，诊断保留原始失败和实际补取时间。`TestClosingBackfillPersistsProviderCooldown` 验证重建服务后遵守已保存的退避。
- Web lint、格式检查、17 项单元测试和正式／离线构建通过。正式浏览器使用模拟 API 验证 1440px 与 390px 的限频、熔断、探测和已回补状态、未知时间、金额显隐和原失败追溯。离线用例验证同样的共享组件以及重启待补场景，离线四档宽度通过。交易重放浏览器回归通过。
- OpenAPI YAML 与诊断结构引用校验通过。没有使用真实配置、数据库或交易所。

使用项目指定的 Go 和 Node 版本。为首次或全量测试准备空白临时 PostgreSQL 库，用单引号设置 `BIFROST_TEST_DATABASE_URL` 指向专用合成库。浏览器脚本的 API 请求均由合成场景拦截或直接使用离线文件。

```sh
go test -p 1 -count=1 ./...
go test -race ./internal/holdingrequest -count=1
npm --prefix web run lint
npm --prefix web run format:check
npm --prefix web test
npm --prefix web run build
npm --prefix ui-preview run build
node web/tests/latest-holdings.browser.mjs
npm --prefix ui-preview run test:browser
node web/tests/trade-replay.browser.mjs
```

## 下游接口

- 受保护的 `GET /api/v1/sync/diagnostics` 提供 `wallets`、`prices`、`requests`、`closingBackfill`、`closingFailures`。最近执行和成功时间、耗时及重试时间允许为 `null`。已有 `GET /api/v1/sync/{batchId}/observations` 可按原批次继续核对独立观察。
- `holdingrequest.Executor.RequestStatuses()` 提供当前进程请求的固定作用域及实际执行状态。该诊断会随进程重启重新积累；已有封禁恢复和日终退避按原持久化规则恢复。日终运行态继续从 `current.Service.ClosingPriceBackfillStatus()` 读取。最近 100 条日终失败带上适用的补取时间，持久化原始记录继续保留。
- 正式与离线入口共用 `CollectionDiagnosticsPanel`。工作区账号筛选作用于钱包和私有请求，共享行情与回补按工作区展示。金额隐藏始终作用于持仓和成交金额及数量，运行时间和任务计数仍可见。
