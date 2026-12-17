# 07 资产分析及持仓明细异常提示

Status: done

Blocked by: [06 沿用估值与跨钱包重复计算防护](./06-valuation.md)

[重构规格](../spec.md) · [开发与代码规范](../../../Docs/开发与代码规范.md)

## What to build

让用户在具体持仓旁看出数量或单价哪项失败，并在汇总中辨认沿用范围。

## 验收条件

- [x] 主卡、账号、钱包、类别和标的分布共享来源与分母。首次失败保留账号行，部分缺失提示「部分资产未计入」，全未知显示「—」。
- [x] 数量与价格各自支持悬停、点按和键盘查看来源时间与脱敏原因。汇总标估算，正常无提示，金额显隐不泄露数量。
- [x] 不足 1 小时黄、1 至 24 小时橙、超过 24 小时红，辅以文字。测试 1 小时和 24 小时边界、无历史与美股正常休市。
- [x] 正式与离线示例复用组件，以合成数据验证桌面和移动端、筛选和恢复正常后的显示，更新看板约定。

## 验收证据

- 在临时 Docker PostgreSQL 的专用空库 `is_test_07`（本机 `127.0.0.1:56483`）设置 `BIFROST_TEST_DATABASE_URL` 后，运行 `go test ./internal/valuation -count=1`。9 项通过。测试应用迁移并写入合成钱包和行情。新增 HTTP 用例先复现分布字段缺失，再验证资金钱包 800 USD 现金加 200 USD 沿用美股，组合已知分母为 1,000 USD，现金标的与其他资产类别均为 80%。股票清仓、BTC 缺价后分母为 800 USD，现金占 100%，已清仓美股退出分布。第二个 HTTP 用例验证当前刻钟内首次失败的账号仍列为未知，历史查询在绑定前不纳入。
- 使用 Go 1.25.7 和 Node 24.22.0。从仓库根目录运行 `npm --prefix web run lint`、`npm --prefix web run format:check`、`npm --prefix web test`、`npm --prefix web run build`、`npm --prefix ui-preview run build`。Web 单测 16 项通过。
- 构建两端后运行 `node web/tests/independent-valuation.browser.mjs`。1440px 和 390px 的正式页面（请求拦截）及离线文件均通过。合成账户包含 59 分 59 秒、恰好 1 小时、恰好 24 小时和超过 24 小时 1 秒的沿用来源，覆盖有效美股休市收盘价、首次失败、已确认零、鼠标悬停、键盘、触摸、金额显隐、筛选、恢复正常和关闭能力开关。浏览器无需访问交易所。
- `node web/tests/dashboard-overview.browser.mjs` 与 `npm --prefix ui-preview run test:browser` 回归旧看板选择、分布、遮蔽、四种宽度、离线导航与弹层。OpenAPI YAML 和 183 项内部引用校验通过。

- 最终合入集成分支 `b49eba88c24ed8372c79cf7917b9612c9d33f10f`，包含 04 独立采集。在同一临时 Docker 实例新建空库 `is_test_07_full_6273862`，运行 `go test -p 1 ./... -count=1`，25 个包 399 项通过。此前在复用库中观察到既有合成券商时序和固定快照夹具失败，券商用例单独连续 3 次通过，最终在空库全量运行时两个用例均通过。原测试库保留。

## 下游接口

- `GET /api/v1/valuation` 保留 06 的 `targetAt`、`asOf`、`accountIds` 与严格、可用和小计字段，新增按账号、钱包、类别、标的分组的 `distribution`。`share` 共用组合已估值小计作为分母。持仓的 `present` 区分仍存在的持仓和保留供追溯的清仓版本。
- 08 从 `Overview.independent` 取得 `valuationId`、`targetAt` 和 `asOf`，以复用主卡已读到的今日估值。最新资产分析由服务端确定请求时刻和该时刻所在的北京时间 15 分钟目标。当前资产分析传 `basis=latest`，按 `asOf` 确定账号范围，以纳入本刻钟内首次失败的账号。历史净值、收益指标及其走势和月历由 08 接线。
- 正式客户端仅读取受保护 `GET /api/v1/capabilities` 返回的布尔开关 `independentSnapshots`。服务端目前返回 `false`，供 12 票在完整验收后负责切换。关闭开关继续使用原 `/overview` 路径。
