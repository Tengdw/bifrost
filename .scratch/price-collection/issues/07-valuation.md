# 07: 跨页面估值与日终回补

**What to build:** 对同一目标时点统一最新采集、资产分析、权益走势、收益日历和日终选价，保留各处原有实采与估算边界。

**Blocked by:** [05 休市与扩展时段无成交回退](05-closed-market.md)

**Status:** done

[实施规格](../spec.md) · 用户故事 13–20

- [x] 采用同一覆盖范围核对价格、来源、金额及状态。常规盘边界和非美股估值保持原样。
- [x] 北京时间 23:45 回补使用目标时点可核验行情，拒绝未来成交，区分市场时间和补取时间。
- [x] 按目标时间区分生效前后，跨界查询及重启后旧结果不变，不追溯重算。
- [x] 重复回补幂等，不覆盖原始失败、实采和交易重放。验证看板、日历与受影响指标。
- [x] 使用隔离合成数据验证可观察结果，记录验证命令与结果。涉及接口时同步 OpenAPI 和鉴权测试，涉及页面时验证正式与离线共享组件。

## 验收记录

- 开工基线为 `codex/price-collection` 的 `5b7fd7401d6aa038fac93a92dd1f77e08c6887e6`，05 票已完成。测试范围以专项规格 Testing Decisions 为准，使用独有 Unix socket 和新建的合成 PostgreSQL 库。
- 长桥模拟 HTTP 红灯复现了生效后常规盘仍请求 15 分钟 K 线、周末将盘后价替换成日 K。另一个红灯复现了旧收盘价阻止新规则日终回补。修复后，23:45 常规盘只选截至目标最近结束的有成交分钟，恰好五分钟可用，未来和超时分钟均被拒绝。周末选已核验的盘后分钟价格。市场时点记录分钟结束时间，补取时间独立保留。
- `TestEquityClosingBackfillUpdatesAllHistoryViewsAcrossActivation` 在回补前后和服务重新打开后读回接口。上线前实采持仓保留 2 股、100 USD 单价和 200 USD 金额；上线后回补价 103.125 USD、可用权益 206.25 USD，严格实采金额为空。日期、月历和走势均为期末 206.25 USD、估算盈亏 6.25 USD、收益率 0.03125，披露盘后分钟线来源。重复扫描只请求一次，原失败分类、时间与实采持仓响应保留。
- `go test -p 1 -count=1 ./...`、`go vet ./...`、OpenAPI YAML 解析和 `git diff --check` 通过。正式前端 `npm run lint`、`npm run format:check`、`npm test`、`npm run build`、`npm run test:browser:dashboard` 通过。离线示例 `npm run build`、`npm run test:browser` 通过，覆盖 390、768、1280、1440 px。
