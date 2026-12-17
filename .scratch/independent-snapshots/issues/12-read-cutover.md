# 12 正式读取切换与完整回归验收

Status: done

Blocked by: [11 新旧数据一致性及故障注入验收](./11-integration-acceptance.md)

[重构规格](../spec.md) · [开发与代码规范](../../../Docs/开发与代码规范.md)

## What to build

将正式应用默认读取切换至已验证的新快照路径，保留可用的回退方案。

## 验收条件

- [x] 确认 11 已通过且无未解释差异。在隔离环境演练切换、切回和再次切换，核对切换期间新增观察可追溯，保留旧数据及人工回补。
- [x] 从正式应用入口复验正常采集、故障沿用、恢复、日终回补、可比收益和诊断，核对交易重放仍只读实采。
- [x] 按规范运行后端、前端和受影响示例的检查与构建，复验桌面和移动端，记录版本、命令、结果和回退步骤。
- [x] 同步系统规格、专项文档、OpenAPI 和部署指引，消除旧口径冲突。不得清理旧数据，自动验收只使用合成数据。

## 验收记录

集成基线 `ed6d03b4475ba55aec8d367c5b7b895022a31d95`，包含 11 票的通过记录。Go 1.25.7、Docker PostgreSQL 17.11、Node 24.22.0 和 Chrome 159.0.8154.59。所有观察、账户、行情和凭据均为合成夹具，演练只连接本票隔离数据库。

| 验收项 | 实测 |
| --- | --- |
| 启动门禁 | 默认正式入口拒绝含未转换批次的库，包括请求时刻为 2099 年的旧批次。转换后重新核对 4 批、2 次数量确认、3 条报价、1 条人工回补，通过时待转换和差异均为 0。已通过启动的库在注入金额差异后再次启动，正式嵌入版二进制退出 1，报告 `pending=0 differences=1`。同一库的独立核对命令退出 3，定位到旧批次和金额。 |
| 切换、沿用、回退和恢复 | 通过正式应用装配和受保护路由登录、绑定合成币安账户并发起刷新。首次采到 2 BTC，数量接口故障后保留 40 USD 小计，诊断显示一次失败。切回旧读后独立估值返回 404，旧日历响应逐字节一致。旧读期间重新采得 4 BTC，再切换后独立估值读到 80 USD，失败和恢复批次都能用原 UUID 查询，观察响应保留钱包状态、观察时间和行情目标时点。 |
| 日终、收益和重放 | 启动调度从合成 15 分钟 K 线及实际汇率补出前一日日终 50 USD。次日人工回补期末仍为 30 USD，盈亏由 10 USD 更新为 −20 USD，收益率由 50% 更新为 −40%。单一可比账号和空净流入得到保留。交易重放前后响应逐字节一致，使用实际观察锚点。 |
| 构建、回归及浏览器 | Go 全量 21 个测试包 441 项通过，含 024 升级和切换演练，零跳过。单独运行切换用例的竞态检测通过。Web lint、格式、17 项单测、类型与生产构建通过。正式 Go 嵌入构建与历史工具构建通过。正式与离线在 1440/390px 核对同屏锚点、读路径回退、来源提示、显隐、筛选和恢复；最新采集、收益月历、交易重放及离线七页通过四档宽度检查。OpenAPI 可解析，Compose 默认值和回退覆盖均通过配置展开验证。 |

### 复现

在票据 worktree 执行。将 `BIFROST_TEST_DATABASE_URL`、`BIFROST_AUTH_TEST_DATABASE_URL` 和 `BIFROST_CUTOVER_TEST_DATABASE_URL` 分别设为本票全新空合成库。切换测试自行生成配置和主密钥夹具，阻断真实交易所调用，最后保留它主动注入的金额差异。全量使用 `is_test_12`、`is_test_12_auth`、`is_test_12_cutover_final`。竞态使用另一空库 `is_test_12_cutover_race`。旧版本升级使用 `BIFROST_UPGRADE_PGBIN` 指定原生 PostgreSQL bin 目录。

```sh
go test -p 1 -count=1 -v ./cmd/... ./db/... ./internal/...
go test -race -count=1 ./cmd/bifrost -run '^TestReadonlySnapshotCutover$' -v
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

嵌入构建将 `web/dist` 的内容放到 `cmd/bifrost/frontend-dist` 后执行 `go build -tags embed_frontend ./cmd/bifrost`。编译 `go build ./cmd/bifrost-history`，把 `BIFROST_HISTORY_DATABASE_URL` 指向刚完成切换测试的隔离库，执行 `bifrost-history verify -through 2100-01-01T00:00:00Z` 应输出 `observed_amount_mismatch` 并退出 3。

### 下游接口与回退

- `GET /api/v1/capabilities` 的 `independentSnapshots` 决定页面读路径。正式默认需通过全量启动核对。以 `BIFROST_SNAPSHOT_READ_MODE=legacy` 重启同一应用可回退，清除覆盖后重新按门禁启动。详见[部署指南](../../../Docs/部署指南.md#独立快照正式读入口)和[切换与回退](../../../Docs/历史快照迁移与核对.md#正式读取切换与回退)。
- 独立模式用 `GET /api/v1/valuation?basis=latest` 取得 `valuationId`、`targetAt`、`asOf`，连同相同账号选区传给 `/api/v1/performance`、`/api/v1/calendar` 和 `/api/v1/calendar/{date}`。旧读维持原批次参数。
- `/api/v1/sync/diagnostics` 与 `/api/v1/sync/{batchId}/observations` 在两种模式下可核对执行状态。采集继续双写，人工回补和真实观察历史继续保留。全量核对耗时会随旧批次规模增长，本票验证了合成库，未测量真实库启动耗时。
