# 08 走势、月历、盈亏及收益率重构

Status: in-progress

Blocked by: [06 沿用估值与跨钱包重复计算防护](./06-valuation.md)

[重构规格](../spec.md) · [开发与代码规范](../../../Docs/开发与代码规范.md)

## What to build

让用户在部分账号失败时继续查看趋势和可比收益，并能核实哪些账号参与计算。

## 验收条件

- [ ] 今天各视图固定同一时点，历史按北京时间 23:45 取值并衔接次日期初。用已有实采、沿用及人工回补样本验证，不依赖自动补价任务。
- [ ] 每日及区间各取两端权益可用且钱包范围一致的账号交集，披露纳入与排除范围。A 从 100 到 110、B 未知、C 仅期末 50，已知小计 160，盈亏 10、收益率 10%。
- [ ] 无可比账号两项留空，期初非正收益率留空。保留中间缺口和未扣充提说明，净流入为空，新账号不追溯。
- [ ] 走势、月历、日期明细和区间汇总标明估算，过期按历史目标时点判断。验证查询 API 与桌面、移动端交互，更新契约及共享示例。

## 验收证据

- 测试在本机 Docker PostgreSQL 17 的专用空库 `is_test_08` 上运行。复现时创建空库，通过带引号的 `BIFROST_TEST_DATABASE_URL` 向测试进程提供该库的连接信息。Go 测试应用版本化迁移，写入合成观察、报价和人工回补样本，无需外部 API。
- `go test ./internal/current -run 'Test(IndependentHistory|HistoryUsesLastCompleteBatch)' -count=1`。验证 A 100 → 110、B 未知、C 仅期末有 50。组合小计为 160、完整权益为空，盈亏为 10、收益率为 0.1。数量及价格分别在历史 23:45 计算沿用时长，23:45 后报价只进入下一日，次日期初与前日期末相同。覆盖人工回补优先、无可比账号、期初为零、钱包范围改变、区间中间缺口、净流入为空和无效截止时间拒绝。
- `npm --prefix web run lint`、`npm --prefix web run format:check`、`npm --prefix web test` 和 `npm --prefix web run build` 通过。三个历史 API 共享估值锚点的测试核对了请求参数、比较范围及小计空值。运行 `node web/tests/dashboard-performance-calendar.browser.mjs`，模拟接口下的原路径、日期导航、失败重试、隐私和四种宽度通过。
- `npm --prefix ui-preview run build` 和 `npm --prefix ui-preview run test:browser` 通过。离线切换到「独立快照收益」，在 1440px 和 390px 展开区间范围、查看 23:45 估算日期明细及选区、核对未扣充提说明。OpenAPI YAML 与本地引用校验通过。
- 07 和 12 的衔接点为工作区能力 `independentSnapshots` 与服务端 `current.Service.IndependentSnapshots`。打开读取路径后，走势、月历及今日明细在 `basis=latest` 请求中复用 `/api/v1/valuation` 返回的 `targetAt`、`asOf`。窗口、月度与每日分别以 `comparison` 提供实际纳入账号、排除原因和端点时间。只在开启时返回独立历史字段，月历另外提供基于区间端点的 `pnlUsd`、`returnRate`、`netFlowUsd`。

- 合入集成分支 `b49eba88c24ed8372c79cf7917b9612c9d33f10f` 后，使用全新 `is_test_08` 运行 `go test -p 1 ./... -count=1`，21 个 Go 测试包通过。复用旧库会与固定样本的 `TestPersistedOverview` 冲突。全量复验曾遇到一次既有的 `TestRegisteredBrokerBindingAndRefresh` 写入失败，该测试在集成基线与 08 各单独复跑五次通过，随后新空库全量全部通过。
