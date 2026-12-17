# 02: 美股扩展时段成交与生效边界

**What to build:** 在有有效成交的盘前、盘后和夜盘保存对应时段报价，并从持仓证据核对生效时点前后的结果。

**Blocked by:** None (can start immediately)

**Status:** done

[实施规格](../spec.md) · 用户故事 6、13–15、20

- [x] 按纽约日历覆盖夏令时、半日市和跨日夜盘。保留目标、实际采集、市场时间、交易日和来源时段。
- [x] 检查长桥夜盘启用条件。核实标的、币种、价格、时段，拒绝未来成交和无权限响应。
- [x] 同一扩展时段超过五分钟的最新成交有效。常规盘原有分钟优先、报价回退及五分钟边界不变。
- [x] 按目标时间选择新旧规则，重启读取不改变旧结果。未完成整体验收前不在真实工作区切换。
- [x] 使用隔离合成数据验证可观察结果，记录验证命令与结果。涉及接口时同步 OpenAPI 和鉴权测试，涉及页面时验证正式与离线共享组件。

## 验收记录

- 基线为 `codex/price-collection` 的 `d94006191e5d2994570b80a50ae8ab91fa6164c3`。扩展时段开关默认为关闭，`BIFROST_EQUITY_EXTENDED_TRADES_EFFECTIVE_AT` 是固定的 RFC3339 生效点，按采集目标判断。迁移 `045_equity_quote_source_session.sql` 保留报价时段，旧观察维持空值。
- 在独有临时目录用 PostgreSQL `initdb -A trust -U postgres --no-locale --encoding=UTF8` 初始化空库。通过 `pg_ctl` 仅开启该目录的独有 Unix socket，设 `listen_addresses=''`。将 `BIFROST_TEST_DATABASE_URL` 指向该实例的空库，测试自动执行迁移；无需行情凭据或账户。
- `go test -p 1 -count=1 ./...` 通过。合成长桥响应覆盖夏令时、冬令时、半日市、周日夜盘和跨纽约午夜、假日前夜、周末、错交易时段、错标的与币种、无权限、空字段、全零行情及未来成交。常规盘继续验证分时优先、常规报价回退和五分钟边界。
- `go test ./internal/longbridge -run TestExtendedQuoteEvidenceSurvivesServiceRestart -count=1` 在同类独立空库通过。模拟长桥报价经正式选价写入 PostgreSQL，重建服务后旧目标读到 100 USD，新目标读到 103.123456789012345678 USD。2 股按十进制得 206.246913578024691356 USD，持仓证据包含盘前时段、交易日、行情时间、目标及实际取得时间。无会话读取返回 401，合成登录后读取返回 200。
- TDD 先复现持仓重读错误地沿用 100 USD 和扩展时段历史目标错误地读取常规日 K，再验证修复后的结果。 `go vet ./...`、OpenAPI YAML 解析和 `git diff --check` 通过。
- 夜盘字段及启用方式核对[长桥行情接口](https://open.longbridge.com/docs/quote/pull/quote)与[长桥 FAQ](https://open.longbridge.com/docs/qa/broker)。行情窗口核对[长桥夜盘说明](https://longbridge.com/us/en/support/articles/15946934012815)与[半日市规则](https://longbridge.com/sg/support/topics/Stocksandetfs/UStradingrules)。休市、无成交回退及扩展时段历史回补由 05、07 票继续实施。覆盖和权限均为合成验证。
