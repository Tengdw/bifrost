# 04: 持仓数量与价格双状态

**What to build:** 从本轮持仓定位数量或报价缺口，保留原有展开证据和诊断入口。

**Blocked by:** [01 数量与价格双进度](01-progress.md)

**Status:** done

[实施规格](../spec.md) · 用户故事 8–9、11–12

- [x] 按账号、钱包、标的、口径和目标时点关联，分别验证数量失败、价格失败、同时失败与成功。
- [x] 展示实际沿用来源和时间，不用最近成功推断。严格实采缺失不补零，真实零可识别。
- [x] 无持仓行时通过钱包说明数量失败，不补造持仓；无需单独报价的权益不误报。
- [x] 验证账号与钱包筛选、金额显隐、展开证据及移动端。
- [x] 使用隔离合成数据验证可观察结果，记录验证命令与结果。涉及接口时同步 OpenAPI 和鉴权测试，涉及页面时验证正式与离线共享组件。

## Comments

### 验收记录

正式持仓页请求 `GET /api/v1/holdings?snapshotStatus=true`，使用总览的批次 ID 固定实采和目标时点。钱包失败且无持仓依据时只返回钱包状态。有实际沿用依据的持仓保留原数量和报价来源，严格实采字段留空。旧批次缺少独立采集目标时点时保留旧批次数据和已有证据。共享报价与 OKX 回退按持仓提供方和目标时点读取。

在独有临时目录初始化 PostgreSQL 18，设置 `listen_addresses=''` 并使用该目录下的 Unix socket。将下面的 `PG_BIN` 指向包含 `initdb`、`pg_ctl` 和 `createdb` 的 PostgreSQL 安装。使用只含隔离合成数据的四个空库。每次完整回归使用新库。

```sh
test_dir=$(mktemp -d /private/tmp/bifrost-p04.XXXXXX)
mkdir "$test_dir/s"
"$PG_BIN/initdb" -D "$test_dir/db" --no-locale --encoding=UTF8 -U synthetic -A trust
"$PG_BIN/pg_ctl" -D "$test_dir/db" -l "$test_dir/postgres.log" -o "-c listen_addresses='' -k $test_dir/s -p 54704" -w start
for db in holdings auth history cutover; do
  "$PG_BIN/createdb" -h "$test_dir/s" -p 54704 -U synthetic "$db"
done
dsn() { printf 'postgresql://synthetic@/%s?host=%s/s&port=54704&sslmode=disable' "$1" "$test_dir"; }
export BIFROST_TEST_DATABASE_URL="$(dsn holdings)"
export BIFROST_AUTH_TEST_DATABASE_URL="$(dsn auth)"
export BIFROST_HISTORY_TEST_DATABASE_URL="$(dsn history)"
export BIFROST_CUTOVER_TEST_DATABASE_URL="$(dsn cutover)"
mise x go@1.25.7 -- go test -race -p 1 ./... -count=1
npm --prefix web run lint
npm --prefix web run format:check
npm --prefix web test
npm --prefix web run build
npm --prefix ui-preview run build
node web/tests/holding-snapshots.browser.mjs
node web/tests/latest-holdings.browser.mjs
npm --prefix ui-preview run test:browser
```

- API 红测最初返回 400，正式页浏览器红测缺少双状态列。通过独立夹具验证未登录返回 401、读取响应不缓存、同轮状态、严格空值、报价恢复、零值和直接 USD 权益。两家机构持有同一合成标的时，币安缺价、OKX 回退后返回单价 `"5.1"`、估值 `"10.2"`，原始自由文本不公开。首次失败的钱包保持无持仓。OpenAPI YAML 和本地引用校验通过。
- 合成正式页与离线示例在 1440 px 和 390 px 通过。正式页覆盖两个账号、钱包筛选、数量或价格单侧失败、同时失败、真实零、展开证据以及金额隐藏后仍显示单价和行情时间。原最新采集和离线四种宽度的浏览器回归通过。
- 合入主线 03 及 05 后，Go 全量竞态测试、Web lint 和格式校验、17 个 Web 单测、正式及离线构建、最新采集和价格明细的浏览器回归通过。复查补测了跨轮查询时已到期的盘中行情，持仓仍保留原批次冻结的实采金额和原价格证据。
