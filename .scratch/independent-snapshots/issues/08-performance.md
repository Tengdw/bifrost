# 08 走势、月历、盈亏及收益率重构

Status: done

Blocked by: [06 沿用估值与跨钱包重复计算防护](./06-valuation.md)

[重构规格](../spec.md) · [开发与代码规范](../../../Docs/开发与代码规范.md)

## What to build

让用户在部分账号失败时继续查看趋势和可比收益，并能核实哪些账号参与计算。

## 验收条件

- [x] 今天各视图固定同一时点，历史按北京时间 23:45 取值并衔接次日期初。用已有实采、沿用及人工回补样本验证，不依赖自动补价任务。
- [x] 每日及区间各取两端权益可用且钱包范围一致的账号交集，披露纳入与排除范围。A 从 100 到 110、B 未知、C 仅期末 50，已知小计 160，盈亏 10、收益率 10%。
- [x] 无可比账号两项留空，期初非正收益率留空。保留中间缺口和未扣充提说明，净流入为空，新账号不追溯。
- [x] 走势、月历、日期明细和区间汇总标明估算，过期按历史目标时点判断。验证查询 API 与桌面、移动端交互，更新契约及共享示例。

## 验收证据

- 合并提交 `b2de8052667b2b3f3cb835a35b06f41bc8e760c6` 已包含 07 和验收时的集成头 `ccb53e2ab541068e5c58d6f83f98d7ceac922241`，并保留 08 原提交 `1e5eda0`。
- 使用 Go 1.25.7 和本机 Docker PostgreSQL 17。复现时创建专用空库 `is_test_08`，将带引号的 `BIFROST_TEST_DATABASE_URL` 指向该库。从仓库根目录运行 `go test -p 1 ./... -count=1`，最终合并结果在空库通过 25 个包、402 项。用例自动应用迁移，只写合成观察、报价和人工回补样本，外部接口使用模拟服务。
- `go test ./internal/current -run 'Test(IndependentHistory|HistoryUsesLastCompleteBatch)' -count=1` 的 4 项通过。验证 A 从 100 到 110、B 未知、C 仅期末 50，组合完整权益为空、小计 160、盈亏 10、收益率 10%。覆盖次日期初承接前日 23:45、排除较晚报价、人工回补优先、不追溯新增账号、无可比账号、期初为零、钱包范围变化、中间缺口、空净流入和无效截止时间。回归用例先复现了今日少计本刻钟新绑定账号，以及沿用时效跨过 1 小时阈值时与主卡不一致。修复后今日按共享的 `asOf` 判定，历史按该日 23:45 判定。
- 使用 Node 24.22.0 运行 `npm --prefix web run lint`、`npm --prefix web run format:check`、`npm --prefix web test`、`npm --prefix web run build` 和 `npm --prefix ui-preview run build`。Web 单测 17 项通过。OpenAPI 3.1 YAML 可解析，201 项本地引用可解析。
- 运行 `node web/tests/independent-valuation.browser.mjs`。1440px 和 390px 的正式页面（拦截请求）及离线文件均通过。确认主卡与走势、月历、今日详情共用估值目标和截止时间，筛选后选区一致，且持仓来源的悬停、键盘、触摸、金额显隐、恢复、能力开关均通过。
- 运行 `npm --prefix ui-preview run test:browser`、`node web/tests/dashboard-performance-calendar.browser.mjs` 和 `node web/tests/dashboard-overview.browser.mjs`。验证四种宽度下的离线导航和旧读取路径，含固定批次、日期导航、读取失败重试和隐私。离线「独立快照收益」场景验证今日明细与主卡小计相同，历史 23:45 的估算和沿用提示、收益范围以及未扣充提说明可核对。

## 下游接口

- UI 从 `GET /api/v1/valuation?basis=latest` 的响应取得服务端确定的 `targetAt` 和 `asOf`，以及 `valuationId`。走势 `GET /api/v1/performance`、月历 `GET /api/v1/calendar` 和今日日期明细 `GET /api/v1/calendar/{date}` 随 `basis=latest` 及同一账号选区传回这三个值。锚点失效时由重试按钮重新读取最新估值，再更新同屏视图。
- 独立历史返回 `independentSnapshots`、`comparison` 及逐日的 `openingValuation`、`closingValuation`。比较范围包含纳入账号、排除原因和端点时刻。月历另提供基于端点的 `pnlUsd`、`returnRate`、`netFlowUsd`，逐日合计字段仍可供旧客户端使用。
- 09 可沿用历史 23:45 估值入口接入行情回补。12 通过服务端 `current.Service.IndependentSnapshots` 和受保护能力接口的 `independentSnapshots` 切换读取。当前能力仍默认关闭。
