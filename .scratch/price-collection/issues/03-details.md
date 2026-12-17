# 03: 工作区价格明细与异常筛选

**What to build:** 在持仓明细之后打开价格明细，核对摘要所在轮次的报价及失败证据。

**Blocked by:** [01 数量与价格双进度](01-progress.md)

**Status:** done

[实施规格](../spec.md) · 用户故事 3–9、12

- [x] 受保护读取与顶部计数同范围同轮次。切换账号不改变列表，异常筛选可恢复。
- [x] 显示标的、口径、USD 单价、来源、时段、市场时间、实际采集时间和状态，缺失字段不臆造。
- [x] 失败显示横线、脱敏原因、重试信息及此前同口径最近成功价格和时间。从未成功留空，正常行不重复。
- [x] 最近成功与实际沿用分开。验证刷新竞态、空态、读取失败、金额显隐和窄屏交互。
- [x] 使用隔离合成数据验证可观察结果，记录验证命令与结果。涉及接口时同步 OpenAPI 和鉴权测试，涉及页面时验证正式与离线共享组件。

## Comments

### 验收记录

`GET /api/v1/sync/progress?includePriceDetails=true` 在受保护响应中同时返回整个工作区价格计数和明细。每次从同一轮任务读取，账号条件只影响数量。异常筛选涵盖失败、中断和等待重试。此前同标的同口径的成功实采仅供参考，估值沿用由持仓证据单独表达。

用全新 PostgreSQL 18.1 实例验收。将 `PG_BIN` 指向含初始化目录及运行库的完整 PostgreSQL 工具安装。三份数据库均为合成测试专用，监听私有 Unix socket。测试不需要交易所账号、密钥或行情。

```sh
test_dir=$(mktemp -d /private/tmp/bifrost-price03.XXXXXX)
mkdir "$test_dir/socket"
"$PG_BIN/initdb" -D "$test_dir/data" --no-locale --encoding=UTF8 -U synthetic -A trust
printf 'CREATE DATABASE price_test;\nCREATE DATABASE cutover_test;\nCREATE DATABASE price_details_test;\n' |
  "$PG_BIN/postgres" --single -D "$test_dir/data" postgres
"$PG_BIN/pg_ctl" -D "$test_dir/data" -l "$test_dir/postgres.log" \
  -o "-c listen_addresses='' -k $test_dir/socket -p 54703" -w start
export BIFROST_TEST_DATABASE_URL="postgresql://synthetic@/price_test?host=$test_dir/socket&port=54703&sslmode=disable"
export BIFROST_CUTOVER_TEST_DATABASE_URL="postgresql://synthetic@/cutover_test?host=$test_dir/socket&port=54703&sslmode=disable"
export BIFROST_PRICE_DETAILS_TEST_DATABASE_URL="postgresql://synthetic@/price_details_test?host=$test_dir/socket&port=54703&sslmode=disable"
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

- HTTP 测试先因未支持明细读取而失败，实施后通过。合成数据中本轮四个任务分别覆盖共享报价失败、OKX 回退成功、运行中和股票失败。核对未登录 401、非法参数 400、空列表、503、响应不缓存、脱敏原因和重试次数。股票的前轮价格保持 `103.000000001`，同轮回补保留为独立证据，失败行无本轮价格。OKX 回退用实际合成汇率换算为 `102.00000000102`。Go 全量竞态检查通过。
- 浏览器测试先复现缺少标签页，实施后通过。正式 mock 与离线示例在 1440 和 390 px 核对标签、账号切换、异常筛选、当前与此前成功报价及金额显隐。正式 mock 另核对迟到响应、空列表与读取失败。最新采集和共享外壳的既有浏览器回归通过，离线现有四种宽度的回归通过。
- Web lint、Prettier、17 个单测、正式与离线生产构建及 OpenAPI YAML 本地引用检查通过。
