# 01: 数量与价格双进度

**What to build:** 顶部直接显示所选账号的钱包进度及整个工作区同一目标轮的行情进度，允许两个时点不同。

**Blocked by:** None (can start immediately)

**Status:** done

[实施规格](../spec.md) · 用户故事 1–4、12

- [x] 无须打开诊断。切换账号仅改变数量范围，价格标明整个工作区。
- [x] 按标的、口径、目标时点去重，共享与实际触发的回退分开，重试不重复计数。
- [x] 跨轮成功不混入当前轮。新增标的、仅刷新钱包、迟到响应、无任务与读取失败均有测试。
- [x] 成功、失败、进行中和等待重试分别统计，状态恢复后计数与任务一致。
- [x] 使用隔离合成数据验证可观察结果，记录验证命令与结果。涉及接口时同步 OpenAPI 和鉴权测试，涉及页面时验证正式与离线共享组件。

## Comments

### 验收记录

两类进度分别使用所选账号最近有数量任务的轮次与整个工作区最近有实采行情任务的轮次。兼容旧批次时，数量使用批次请求时间。刷新响应保留原钱包批次的 `targetAt`，同批观察继续使用该时点定位行情。

使用全新 PostgreSQL 18.1 合成实例、私有 Unix socket 和独立的回归库及鉴权切换库。准备时将 `PG_BIN` 设为完整 PostgreSQL 安装的 `bin` 目录。

```sh
test_dir=$(mktemp -d /tmp/bifrost-price01.XXXXXX)
mkdir "$test_dir/socket"
"$PG_BIN/initdb" -D "$test_dir/data" --no-locale --encoding=UTF8 -U synthetic -A trust
"$PG_BIN/pg_ctl" -D "$test_dir/data" -l "$test_dir/postgres.log"   -o "-c listen_addresses='' -k $test_dir/socket -p 54701" -w start
"$PG_BIN/createdb" -h "$test_dir/socket" -p 54701 -U synthetic progress_test
"$PG_BIN/createdb" -h "$test_dir/socket" -p 54701 -U synthetic cutover_test
export BIFROST_TEST_DATABASE_URL="postgresql://synthetic@/progress_test?host=$test_dir/socket&port=54701&sslmode=disable"
export BIFROST_CUTOVER_TEST_DATABASE_URL="postgresql://synthetic@/cutover_test?host=$test_dir/socket&port=54701&sslmode=disable"
mise x go@1.25.7 -- go test -race -p 1 ./... -count=1
npm --prefix web run lint
npm --prefix web run format:check
npm --prefix web test
npm --prefix web run build
node web/tests/latest-holdings.browser.mjs
npm --prefix web run test:browser:shell
npm --prefix ui-preview run build
npm --prefix ui-preview run test:browser
```

- Go 全量竞态检查通过。两个合成账号共享一个标的，模拟 429 后等待再成功，价格总数保持为一项，重建服务后读到已成功。合成同轮新增标的、实际 OKX 回退、跨轮迟到、钱包单独推进、恢复中断和关闭连接池均按约定返回。
- 通过受保护入口验证未登录时 401，已登录时可读空状态及同轮实采进度，响应为 `no-store`。非法筛选返回 400。OpenAPI YAML 和本地引用校验通过。
- Web lint、格式、17 个单测、构建和两套 mock 浏览器验收通过。正式页无需展开诊断，切换账号时延迟的旧响应不覆盖数量或价格轮次，空任务与读取失败分别显示。离线构建及 1280、1440、768、390 px 浏览器验收通过，桌面及手机切换账号只更新数量。验收使用隔离合成库及 mock。
