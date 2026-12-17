# 06: 标的最近 24 小时采集记录

**What to build:** 在价格明细展开单个标的，按报价口径核对最近 24 小时的采集结果。

**Blocked by:** [03 工作区价格明细与异常筛选](03-details.md)

**Status:** done

[实施规格](../spec.md) · 用户故事 6–10

- [x] 按目标时点倒序，验证滚动窗口边界、跨日、口径隔离和同价多轮。
- [x] 逐轮显示时间、价格、来源、状态和失败原因。缺价轮可见，重试不制造重复轮次。
- [x] 回补保留原失败，最近成功时间与行情时间可区分。
- [x] 验证无记录、读取失败、快速切换标的、收起重开和窄屏。
- [x] 使用隔离合成数据验证可观察结果，记录验证命令与结果。涉及接口时同步 OpenAPI 和鉴权测试，涉及页面时验证正式与离线共享组件。

## Comments

### 验收记录

`GET /api/v1/sync/price-history?instrument=…&scope=…` 通过受保护的工作区接口读取。服务端以查询时点为截止，包含最近 24 小时窗口的两个端点，按采集目标时点倒序。共享行情与 OKX 回退分别查询。重试证据归入对应轮次，同价轮次独立保留。回补后，实采失败轮仍显示空价格、脱敏分类和重试证据。

- HTTP 红灯为有效历史请求返回 `400 invalid_batch`。实现后通过工作区鉴权、重复和非法参数、跨日窗口内外、起止边界、同价多轮、口径隔离、脱敏标的、回补保留原失败、精确十进制、独立行情与采集时间、空记录和 503 验证。
- 浏览器红灯为缺少「最近 24 小时采集记录」展开入口。正式 mock 和离线示例在 1440 / 390 px 通过展开、收起及历史展示验收。正式 mock 另覆盖迟到响应、空记录、读取失败、重开、单价显隐和重复报价。
- 五个合成数据库均在本票新建的 PostgreSQL 实例内，经私有 Unix socket 连接。通过 Go 全量竞态检查、前端 lint / Prettier / 单测、正式与离线生产构建、浏览器回归及 OpenAPI YAML 引用检查。

在完整 PostgreSQL 安装的工具目录设置 `PG_BIN`，可用以下命令复验。

```sh
test_dir=$(mktemp -d /private/tmp/bifrost-price06.XXXXXX)
mkdir "$test_dir/socket"
"$PG_BIN/initdb" -D "$test_dir/data" --no-locale --encoding=UTF8 -U synthetic -A trust
printf 'CREATE DATABASE price_test;\nCREATE DATABASE cutover_test;\nCREATE DATABASE price_details_test;\nCREATE DATABASE auth_test;\nCREATE DATABASE history_test;\n' |
  "$PG_BIN/postgres" --single -D "$test_dir/data" postgres
"$PG_BIN/pg_ctl" -D "$test_dir/data" -l "$test_dir/postgres.log" \
  -o "-c listen_addresses='' -k $test_dir/socket -p 54706" -w start
socket_query="host=$test_dir/socket&port=54706&sslmode=disable"
export BIFROST_TEST_DATABASE_URL="postgresql://synthetic@/price_test?$socket_query"
export BIFROST_CUTOVER_TEST_DATABASE_URL="postgresql://synthetic@/cutover_test?$socket_query"
export BIFROST_PRICE_DETAILS_TEST_DATABASE_URL="postgresql://synthetic@/price_details_test?$socket_query"
export BIFROST_AUTH_TEST_DATABASE_URL="postgresql://synthetic@/auth_test?$socket_query"
export BIFROST_HISTORY_TEST_DATABASE_URL="postgresql://synthetic@/history_test?$socket_query"
mise x go@1.25.7 -- go test -race -p 1 ./... -count=1
npm --prefix web run lint
npm --prefix web run format:check
npm --prefix web test
npm --prefix web run build
npm --prefix ui-preview run build
node web/tests/collection-price-details.browser.mjs
node web/tests/latest-holdings.browser.mjs
npm --prefix web run test:browser:shell
npm --prefix ui-preview run test:browser
"$PG_BIN/pg_ctl" -D "$test_dir/data" -m fast -w stop
```

### 合并复验

合并 `codex/price-collection` 的 `d5f617cc729936c8465de91ff9c22e66ca36d507` 后，保留系统规格中的持仓状态与价格历史约定。以合并提交 `1866c4584acf7d0c3b7190bbd69647741c33a20e` 在另一个新建的隔离实例中复跑 Go 全量竞态测试，全部通过。

合并后的浏览器用例先复现无成交原因显示为通用异常。补齐无成交、权限不足与时段不可核实的文案后，以上前端和 OpenAPI 检查全部通过。同期加入的持仓快照回归 `node web/tests/holding-snapshots.browser.mjs` 也通过。浏览器通过 `CHROME_BIN` 使用本地缓存的 Chrome for Testing。
