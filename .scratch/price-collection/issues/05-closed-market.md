# 05: 休市与扩展时段无成交回退

**What to build:** 休市保留最近有效交易价格，扩展时段尚无成交时展示可核验的此前行情与实际来源。

**Blocked by:** [02 美股扩展时段成交与生效边界](02-extended-trades.md)

**Status:** done

[实施规格](../spec.md) · 用户故事 15–18

- [x] 周五常规收盘 100、盘后最后成交 103，周末和下一扩展时段尚无成交时取 103，新成交 104 后更新。
- [x] 此前时段最后成交无法核实时回退至最近已核验常规收盘价，均无则保留股数、估值留空。
- [x] 无成交、超时、权限缺失与时段不可核验分别处理。保留原交易时间，不把轮询结果冒充时段最后成交。
- [x] 验证节假日、恢复交易、半日市与旧记录。正常有效价不误报过期，失败沿用不算实采成功。
- [x] 使用隔离合成数据验证可观察结果，记录验证命令与结果。涉及接口时同步 OpenAPI 和鉴权测试，涉及页面时验证正式与离线共享组件。

## 验收记录

- 基线为 `codex/price-collection` 的 `d6e33f87a15b3b8e8efac66a92d176558d1835f6`，包含已验收的 02 票。迁移 046 独立保存回退依据，旧观察保持空值。生效点继续使用 02 票的固定配置。
- TDD 先复现半日市盘后 103 在周末被换成日 K 的 100、确认无成交的请求无法回退以及失败分类和回退依据无法从受保护接口读回，再验证修复。模拟长桥响应覆盖周末、感恩节、半日收盘、跨午夜、夜盘首笔成交 104、盘前继续使用 104、常规开盘停止沿用、无前时段证据回退到 100，以及全部缺价。零值报价须有同标的最近逐笔成交佐证。见[长桥报价](https://open.longbridge.com/docs/quote/pull/quote)与[逐笔成交](https://open.longbridge.com/docs/quote/pull/trade)。
- `go test ./internal/longbridge -run 'Test(ClosedMarket|EmptyExtendedSession|EmptyPremarket|EquityFallbackEvidence|ExtendedQuoteEvidence)' -count=1` 通过。旧轮盘后轮询价在时段结束后失效。隔离库读回保留股数、USD 十进制字符串、原时间和原时段。正常回退显示 `observed`，超时、权限拒绝与时段未核实时保留对应原因，有效前价显示 `carried`，钱包严格金额为空。无价时 `priceUsd` 为 `null`。合成会话访问返回 200，未鉴权返回 401。回退证据及原因同步至 OpenAPI。
- 使用完整的 PostgreSQL 18 工具，在独有 `mktemp -d /private/tmp/bifrost-p05-db.XXXXXX` 下建 `socket` 目录。用 `initdb -A trust -U postgres --no-locale --encoding=UTF8 -D "$pgdir/data"` 初始化，在同目录以 `pg_ctl -D "$pgdir/data" -l "$pgdir/postgres.log" -o "-h '' -k $pgdir/socket" -w start` 仅开启 Unix socket。新建两个空库，将 `BIFROST_TEST_DATABASE_URL` 和 `BIFROST_AUTH_TEST_DATABASE_URL` 分别指向各自的库。测试自动应用迁移，行情与账号输入全部合成。
- `go test -p 1 -count=1 ./...`、`go vet ./...`、OpenAPI YAML 解析与 `git diff --check` 通过。2026-11-27 半日市、2026-11-28 周末和 2026-11-30 恢复交易均为固定时间的 mock 场景。
