# 09 日终行情自动回补与历史指标修正

Status: done

Blocked by: [04 数量和行情独立调度及新增资产补价](./04-independent-scheduling.md)、[08 走势、月历、盈亏及收益率重构](./08-performance.md)

[重构规格](../spec.md) · [开发与代码规范](../../../Docs/开发与代码规范.md)

## What to build

自动补齐缺失的日终报价和汇率，修正受影响的历史指标并保留失败记录。

## 验收条件

- [x] 启动检查遗漏，最近日终每 5 分钟、历史遗留每小时检查。回补不重叠，按标的、口径和目标时点去重，限频退避，中断可恢复。
- [x] 模拟停机跨两个日终，仅补两个北京时间 23:45 点。优先使用 23:30 至 23:45 右端不含的已结束 15 分钟 K 线和历史汇率，遵守美股时段，验证来源能力与缺失处理。
- [x] 即使全天无采集，也只沿用此前完整数量。首次实采前不造历史，不补日内，不使用未来行情，不伪造成功，不覆盖有效实采或人工回补。
- [x] 补齐后重算日末、次日期初、走势、月历和区间收益。价格显示已回补及来源，解除价格告警并保留数量告警。无合格行情时沿用或标未知。
- [x] 验证历史回补卡住不影响正常采集，成功后不重复补取。同步更新调度、历史口径和接口契约。


## 验收证据

- `TestClosingBackfillRepairsTwoDaysFromConfirmedHoldings` 在合成账号停机两日后仅发出两组 23:45 K 线与历史汇率请求。两次日终读回 196 和 245 USD，次日期初承接 196 USD，当日盈亏为 49 USD、收益率为 25%，七日区间重新得到 85 USD、53.125%。再次检查无新请求，首次确认以前无估值，日内值和未来采集的数量没有被写入历史。有效实采、迟到原报价和原价格失败均保留。
- `TestHistoricalClosingPrice` 系列验证实际汇率、未来汇率排除、共享与 OKX 专用范围、OKX 完成状态及市场和汇率来源。`TestHistoricalEquityUsesRegularSessionAndRejectsFutureOrWrongSymbol` 验证常规盘中、冬令时半日收盘、周末、未来行及错标的。行情结构和时段按官方文档核对，所有响应均为合成数据。
- `TestClosingBackfillAtStartupDoesNotBlockRefreshAndResumesAfterCancel` 从正式调度入口触发，历史请求挂起时普通刷新成功，同一轮检查合并，取消后重新读取并补齐。`TestClosingBackfillPersistsProviderCooldown` 验证 429 的退避时间持久化，重建服务后没有提前请求。`TestHistoryUsesLastCompleteBatchWithinBeijingDay` 验证已核对人工估算仍优先。
- 正式日历浏览器用例验证「行情已回补」及来源同时保留数量告警。独立估值浏览器回归覆盖 1440px 和 390px 的正式页面与离线示例。
- 合入 `ff013d9` 后，在本机 Docker 新建的空白 `is_test_09_final` 合成库通过 `go test -p 1 -count=1 ./...`。指定的 `is_test_09` 通过专项验收。复用含样例的库重复跑全量时，固定样例的总览用例会受前轮数据影响。已有券商绑定用例在旧集成基线 `56e7e76` 多次复现失败，合入后的最终空白库回归通过。

按项目 Go 和 Node 版本执行。准备一个同容器的空白 PostgreSQL 合成库并用单引号设置 `BIFROST_TEST_DATABASE_URL`，指向 `127.0.0.1:56483` 的专用库，密码使用临时库配置。运行：

```sh
go test ./internal/current ./internal/exchange ./internal/longbridge -run 'ClosingBackfill|HistoricalClosingPrice|HistoricalEquity|HistoryUsesLastCompleteBatch' -count=1
# 全量回归另用空白合成库
go test -p 1 -count=1 ./...
npm --prefix web run lint
npm --prefix web run format:check
npm --prefix web test
npm --prefix web run build
npm --prefix ui-preview run build
npm --prefix web run test:browser:dashboard
node web/tests/independent-valuation.browser.mjs
```

## 下游接口

任务 10 通过 `current.Service.ClosingPriceBackfillStatus()` 读取运行态、目标时点、本轮已发现的待补数、已补数、最近成功时间、下一次重试时间及执行器请求进度。持久化退避和首次失败依据来自 `price_observation_failures`，回补后仍可追溯。独立历史接口可返回 `backfilledPriceSources`，逐项行情依据见 `/api/v1/valuation` 的 `priceSource`。正式独立读路径的开关交由既有切换任务处理。
