# 08: 全流程联合验收

**What to build:** 从同一组合成行情核对采集、持久化、接口、正式页面及离线示例，记录可复现的验收结果。

**Blocked by:** [04 持仓数量与价格双状态](04-holding-status.md)、[06 标的最近 24 小时采集记录](06-history.md)、[07 跨页面估值与日终回补](07-valuation.md)

**Status:** done

[实施规格](../spec.md) · 用户故事 1–20

- [x] 模拟长桥和隔离 PostgreSQL 覆盖跨账号共用报价、混合轮次、失败重试恢复及历史保护。
- [x] 核对扩展时段、休市、无成交、权限不足及回补在双进度、明细、持仓与分析中的证据一致性。
- [x] 桌面与窄屏验证正式和离线共享交互，检查鉴权、脱敏、空值、精度、显隐及原有诊断。
- [x] 执行项目要求的 Go、前端检查和构建。对照规格逐项记录结果及未验证边界，不以模拟结果声称真实夜盘可用。
- [x] 使用隔离合成数据验证可观察结果，记录验证命令与结果。涉及接口时同步 OpenAPI 和鉴权测试，涉及页面时验证正式与离线共享组件。

## 联合验收记录

基线为 `codex/price-collection` 的 `3b5b4f32b30584f42ba494bbe9ad429606c4d1d3`，01–07 均已完成。测试接缝采用[专项规格的 Testing Decisions](../spec.md#testing-decisions)。

| 验收范围 | 合成输入及可观察结果 |
| --- | --- |
| 共享采集、重试与历史 | `TestSharedEquityCollectionThroughProtectedAPI` 通过模拟长桥 HTTP、实际 Go 采集和 PostgreSQL，验证两个币安合成账号的两条数量任务共用一个 MU 行情任务，单选账号只影响数量计数。休市盘后价 103.000000001 USD 在确认夜盘无成交时继续有效。随后超时轮当前价为空，区分最近成功报价及估值沿用。下一轮一次重试恢复到 104 USD，发现 USD 持仓后增加一条报价任务。重新创建服务后，历史保留四轮及原超时，同时保留两个回退依据、原行情时段和市场时刻。 |
| 数据与访问契约 | `TestProtectedCollectionPriceDetails` 先复现迁移 046 已落库的依据在 API 丢失。修复后读取本轮、最近成功及 24 小时历史，精确保留十进制字符串、原时段、行情时间和取得时间。普通报价和无报价的字段分别按 OpenAPI 表示。覆盖 24 小时边界、同价多轮、回补后原失败、401、503、脱敏和 `no-store`。 |
| 历史与日终 | `TestExtendedQuoteEvidenceSurvivesServiceRestart`、`TestEquityFallbackEvidenceAfterReopen` 和长桥固定日历用例覆盖上线时间两侧、冬夏令时、半日收盘、跨日夜盘、错误标的、未来成交、权限拒绝、不可用、五分钟边界和全部缺价。`TestEquityClosingBackfillUpdatesAllHistoryViewsAcrossActivation` 对照日历、日期详情、走势及估算收益。回补 103.125 USD × 2 股得到 206.25 USD，保留旧实采 200 USD、原失败和补取时间，重复扫描无重复写入。 |
| 正式页面与离线示例 | 浏览器先复现价格明细、持仓和分析遗漏回退依据。修复后于 1440 / 390 px 验证休市和无成交文案、双进度、账号筛选、异常筛选、展开历史、旧响应、加载失败和空态、持仓证据及金额显隐。补跑原有最新采集和诊断交互。 |
| 正式调用路径 | 静态核对 `cmd/bifrost/main.go` 的鉴权包装、`workspace.go` 的只读模式注入和固定生效时点、Go 任务的落库与读取、历史回补接线。仓库 Compose 模板已传入生效时间，使用合成值执行 `docker compose config` 校验映射。已有 Compose 安装需合并此环境映射。 |

真实行情网关、实际行情权限、真实夜盘和已有部署环境均未验证。验收未访问真实服务、数据库、账户，未部署或删除历史。

Go 竞态回归通过 557 项（含子用例）和 22 个包，`go vet`、正式前端 lint、格式检查、17 项前端单测、正式和离线生产构建、OpenAPI YAML 与 Compose 配置检查均通过。合成端到端烟测首次在整刻 5 分钟后暴露报价过期，修复后使用独立合成库及 localhost origin 复验，双账号采集、混合 Binance / OKX 刷新、Passkey 注册与注销均通过。

### 复验命令

在隔离测试机准备 PostgreSQL 18.1 完整工具目录 `PG_BIN`。本机使用 `/private/tmp/bf-price01.Rbll8q/tools/bin`。在 macOS 上，直接以 `require_escalated` 执行包含 `initdb`、`pg_ctl`、`postgres` 或自启数据库迁移测试的命令。一次只运行一个实例，各实例仅监听新的独有 Unix socket。所有库初始为空，Go 用例自行迁移，长桥请求由测试内 HTTP transport 模拟。

```sh
test_dir=$(mktemp -d /private/tmp/bifrost-08.XXXXXX)
mkdir "$test_dir/s"
"$PG_BIN/initdb" -D "$test_dir/db" --no-locale --encoding=UTF8 -U synthetic -A trust
for db in joint cutover history auth details acceptance; do
  printf 'CREATE DATABASE %s;\n' "$db"
done | "$PG_BIN/postgres" --single -D "$test_dir/db" postgres
"$PG_BIN/pg_ctl" -D "$test_dir/db" -l "$test_dir/postgres.log"   -o "-c listen_addresses='' -k $test_dir/s -p 54708" -w start
trap '"$PG_BIN/pg_ctl" -D "$test_dir/db" -m fast -w stop' EXIT
dsn() { printf 'postgresql://synthetic@/%s?host=%s/s&port=54708&sslmode=disable' "$1" "$test_dir"; }
export BIFROST_TEST_DATABASE_URL="$(dsn joint)"
export BIFROST_CUTOVER_TEST_DATABASE_URL="$(dsn cutover)"
export BIFROST_HISTORY_TEST_DATABASE_URL="$(dsn history)"
export BIFROST_AUTH_TEST_DATABASE_URL="$(dsn auth)"
export BIFROST_PRICE_DETAILS_TEST_DATABASE_URL="$(dsn details)"
export BIFROST_PRICE_ACCEPTANCE_TEST_DATABASE_URL="$(dsn acceptance)"
export TZ=Asia/Shanghai
unset BIFROST_UPGRADE_PGBIN
mise x go@1.25.7 -- go test -p 1 -race -count=1 -json ./...
"$PG_BIN/pg_ctl" -D "$test_dir/db" -m fast -w stop
trap - EXIT
BIFROST_UPGRADE_PGBIN="$PG_BIN" mise x go@1.25.7 -- go test -p 1 -race -count=1 -json ./db/migrations
mise x go@1.25.7 -- go vet ./...
npm --prefix web run lint
npm --prefix web run format:check
npm --prefix web test
npm --prefix web run build
npm --prefix ui-preview run build
for suite in web/tests/*.browser.mjs; do node "$suite" || exit; done
npm --prefix ui-preview run test:browser
PGBIN="$PG_BIN" BIFROST_PORT=54808 mise x go@1.25.7 -- bash scripts/workspace-demo.sh verify-browser
git diff --check
```

浏览器使用本机 Chromium，需自定义路径时设置 `CHROME_BIN`。正式页面的 mock 在浏览器内完成，离线示例直接读取本次构建的单文件。

### 2026-12-18 审查修复复验

按专项 Testing Decisions 使用长桥 HTTP mock、隔离库持久化和 API 读回，以及正式页 mock 与离线示例的浏览器交互。修复起点为 `codex/price-collection` 的 `5e521994a07112fef59d792183d168aa637eb06e`。以下覆盖 Standards 与 Spec 本轮全部发现，合并两份审查重复报告的三种持仓失败原因。

| 审查项 | 可观察的回归结果 |
| --- | --- |
| Standards P1 · 夜盘无成交 | `TestEmptyExtendedSessionUsesVerifiedPreviousTrade` 首次复现缺少盘后快照时 103 USD 退成 100 USD。修复后使用逐笔核验的 103 USD 及原盘后时刻，无合格前价时仍覆盖常规收盘回退及完全缺价。 |
| Spec P1 · 目标后成交 | `TestFutureExtendedQuoteUsesLatestEligibleTick` 首次返回缺价。修复后从逐笔选择 04:14:59 的 103 USD，晚于 04:15 目标的 104 USD、错误时段及错误标的均未采纳。实时逐笔查询使用[长桥接口](https://open.longbridge.com/docs/api/list_trades)支持的最近成交范围。 |
| Spec P2 · 实际取得时间 | `TestProtectedCollectionPriceDetails` 覆盖请求开始与实际取得时间不同的本轮、最近成功、24 小时历史及两腿组合报价。成功时间取报价证据，组合报价采用两腿较晚时间，失败仍使用单独的观察记录。 |
| Standards / Spec P2 · 失败原因 | 在同一合成行情任务上对照持仓和价格历史。权限不足、时段未核验和无成交三种原因均可读回，未知上游文本仍脱敏。正式页浏览器核对展开后的权限提示。 |
| Standards P2 · 恢复后的覆盖状态 | 同轮报价恢复后严格金额为 26 USD，价格状态成功，行级覆盖完整。原批次缺价通过 `batchMissingPriceReason` 保留。正式页在桌面和窄屏均可展开核对，显隐开关遮蔽原因中的数量。 |
| Spec P2 · 未请求的钱包 | 只刷新现货时，资金钱包仍显示未采集及实际采用的沿用持仓。严格数量、金额为空，估值保留历史数量来源及本轮价格证据。 |
| Spec P2 · 跨刻钟的非美股实采 | 14:59:50 发起的 14:45 轮手动刷新于 15:00:10 确认 2 单位。持仓返回此前已核验的 26 USD 和真实观察时间，取价规则沿用原口径。 |
| Spec P2 · 默认数量进度 | 停用账号拥有更新的轮次时，默认范围读取当前启用账号，显式选择仍能读取其对应轮次。无启用账号时数量为空，价格继续覆盖整个工作区。 |
| Spec P3 · 离线在途任务 | 1440 / 390 px 验证单选账号的模拟任务从进行中变为成功或失败。计数相互排斥，成功沿用模拟任务的目标时点，价格仍显示自己的时点。 |

复验沿用上节命令。使用本机 PostgreSQL 18.1，直接以 `postgres --single` 初始化六个空库。本轮定向与全量各自创建独有实例和 Unix socket，禁用 PostgreSQL TCP 监听。合成工作区烟测另起自己的临时实例，仅通过 localhost 访问。

- `go test -p 1 -race -count=1 -json ./cmd/... ./db/... ./internal/...` 通过 565 项（含子用例）和 21 个包，2 个包无测试。唯一失败为 `TestIndependentSchedulerSharesSlotAndReusesWallets`。北京时间 01:02 进入用例，12 秒后在 `independent_test.go:280` 报 `missing same-slot quote`，与基线已确认的 00:45–01:14 模拟时槽落在午夜的问题一致。调度代码未纳入本轮修复，后续由用户安排复验。
- `go vet`、变更 Go 文件格式、OpenAPI YAML 及内部引用、合成 Compose 配置和 `git diff --check` 均通过。
- 正式 Web lint、格式检查、17 项单测、正式与离线生产构建均通过。上节六套浏览器检查及 `workspace-demo.sh verify-browser` 均通过，覆盖双账号与混合 Binance / OKX 合成采集、Passkey 和桌面、平板、窄屏交互。
- 仅使用合成输入。真实库、账户、行情权限、夜盘和部署环境均未参与验证。

### 2026-12-18 第二轮审查修复复验

修复从集成分支 `6e426ce701365357ab3b18726f7fa75b6e2a908e` 起步。按专项 Testing Decisions，用长桥 HTTP mock、隔离 PostgreSQL 的 API 读回和桌面及窄屏浏览器交互逐项复现。重复发现合并列示。

| 审查项 | 可观察的回归结果 |
| --- | --- |
| Standards P1、Spec P1 · 休市快照缺少盘后价 | `TestClosedMarketWithoutSnapshotUsesVerifiedTradeEvidence` 验证周六北京时间 23:45，周五常规日 K 为 100 USD 时，实时逐笔与日终分钟线均支持盘后 103 USD。实时保留原成交时间。错误标的、错误时段和未来逐笔均不能替代历史证据。扩展证据均不可得时才使用已核验的常规收盘价。 |
| Standards P1、Spec P1 · 达到目标后跨时段取价 | `TestResolveLiveRetainsTargetSessionAcrossRequestBoundary` 对比同一目标当时请求与稍后独立请求，覆盖夜盘转盘前、盘前转常规盘、盘后跨日、次日同类快照覆盖以及夜盘跨午夜后字段缺失。已核验的 103 USD 进入目标轮，记录实际尝试和取得时间，保留原时段的有效截止。 |
| Spec P1 · 目标早于当前时段首笔成交 | `TestExtendedTargetBeforeFirstTradeUsesPreviousSession` 验证 04:00 盘前目标排除 04:00:01 的 104 USD。逐笔覆盖时段起点时采用 03:58 夜盘 103 USD，保留其成交时间和交易日。只有目标后的逐笔时返回时段未核验。 |
| Standards P2、Spec P2 · 分批刷新遗漏已估值数量 | `TestHoldingSnapshotRetainsQuantitiesFromOtherBatchesAndSelectedAccounts` 只刷新 A 的现货后，选中 A、B 的资金钱包可读回 A 同轮其他批次的 13 USD 与 B 上轮的 17 USD。两行都保留原观察 ID 与时间，本批数量和金额留空，钱包状态为未采集。 |
| Standards P2 · 读取期间同轮价格恢复 | `TestHoldingSnapshotStatusesUseTheBatchRoundAndValuationSources` 在读取价格任务后提交恢复事务。本次读取保持失败、严格金额空、覆盖缺价和原估值 22 USD。下一次读取见成功、严格金额 26 USD、完整覆盖和原批次缺价原因。 |
| Spec P3 · 离线部分刷新抹掉其他账号进度 | `ui-preview/tests/preview.mjs` 在 1440 和 390 px 验证 A 采集完成后 B 仍显示原轮时点和「成功 3」，多账号范围显示有任务的最新轮，价格时点独立。 |

复验使用本机 PostgreSQL 18.1 的 `postgres`、`initdb` 和 `pg_ctl`。隔离实例使用独有的临时目录和 Unix socket，禁用数据库 TCP 监听。全量验收另给调度用例一个空库。合成工作区烟测使用独立临时库与 localhost 服务。

- `go test -p 1 -race -count=1 -json ./cmd/... ./db/... ./internal/...` 通过 582 项（含子用例）和 22 个包，另有 2 个包无测试。`TestIndependentSchedulerSharesSlotAndReusesWallets` 原样参加全量测试，并用独立空库执行 `go test -race -count=1 ./internal/current -run '^TestIndependentSchedulerSharesSlotAndReusesWallets$'`，两次均通过。
- Web lint、格式检查、17 项单测、正式与离线生产构建均通过。前述专项六套浏览器检查通过，`workspace-demo.sh verify-browser` 通过双账号、混合 Binance / OKX 采集及 Passkey 烟测。
- 拓展至全部 16 个正式浏览器套件时，14 套通过。固定审查基线 `d94006191e5d2994570b80a50ae8ab91fa6164c3` 的独立对照通过 `account-replay.browser.mjs:457`，集成候选 `b074736663a805c81bcc0c48619644c48ddc7df4` 失效链接误读 `/api/v1/sync/progress`。两版的 `display-precision.browser.mjs:193` 均因明细折叠而无法看到「暂无成功观察」。
- `go vet`、变更 Go 文件格式、OpenAPI 3.1.0 YAML 与 249 个内部引用、合成 Compose 配置及 `git diff --check` 通过。
- 验证仅覆盖 mock、合成数据及隔离实例。真实库、账户、行情权限、夜盘和部署环境均未参与验证。

### 2026-12-18 第三轮审查修复复验

从 `codex/price-collection` 的 `b074736663a805c81bcc0c48619644c48ddc7df4` 实施。固定审查基线为 `d94006191e5d2994570b80a50ae8ab91fa6164c3`。按专项 Testing Decisions 在长桥 HTTP mock、隔离 PostgreSQL 的受保护 API 和浏览器验证，合并列出 Standards 与 Spec 的共同发现。

| 审查项 | 可观察的回归结果 |
| --- | --- |
| Standards P1、Spec P1 · 常规盘跨收盘取价 | `TestResolveLiveKeepsRegularTargetAfterClose` 在相同美东 15:45 目标比较当时、16:00:01 和次日请求。常规盘已结束分钟的 103 USD 在收盘后仍归入原目标轮。次日分时失去原分钟时，使用核验过的历史分钟，排除目标后分钟。保留实际请求、取得时间和原收盘截止，收盘后的独立估值仍检查有效期。 |
| Spec P1 · 时段外快照 | `TestExtendedTargetBeforeFirstTradeUsesPreviousSession` 保留同一交易日及时段内的目标后证据。常规开盘后时间戳或次日盘前字段均无法单独证明原盘前无成交，只有前夜成交时返回时段未核验。`TestResolveLiveRetainsTargetSessionAcrossRequestBoundary` 继续覆盖夜盘转盘前、盘前转常规盘、盘后跨日、次日快照覆盖以及夜盘快照缺失，有合格逐笔记录时可恢复原目标价格。周末缺盘后字段仍通过实时逐笔及历史分钟分别核验。 |
| Standards P2 · 原批次冻结金额 | `TestHoldingSnapshotRetainsFrozenCryptoActual` 验证跨刻钟、同轮稍后清仓和原批次缺价后同轮恢复。原批 2 单位以合格的 13 USD 得到 26 USD，当前沿用估值可同时反映已确认的清仓。 |
| Standards P2 · 分页期间行集变化 | `TestHoldingSnapshotRetainsQuantitiesFromOtherBatchesAndSelectedAccounts` 验证不变行集可读第二页，清仓改变沿用行集时旧游标收到 HTTP 409 `holding_rows_changed`。第一页重读返回剩余的持仓。正式 `latest-holdings.browser.mjs` 验证丢弃先前页并自动重读。 |
| Spec P2 · 恢复后覆盖与原始原因 | `TestHoldingSnapshotStatusesUseTheBatchRoundAndValuationSources` 在原批实际写入缺价原因，同时验证请求与恢复交错时单次读取一致。恢复后 26 USD 和完整覆盖一致，原批次原因仍可核对，钱包级价格原因不会落到其他行。 |
| Standards P2 · 已展开历史恢复 | `collection-price-details.browser.mjs` 等待同轮明细轮询恢复至 104 USD，展开的历史随后自动更新。手动重新读取时请求当前展开记录，切换标的后过时请求无法更新页面。 |
| Standards P3 · 失效账号链接 | `account-replay.browser.mjs` 保留第 457 行原断言及重新读取断言。失效链接及重读均不会请求全工作区进度，数量和价格区域显示账号不可用。 |
| Spec P3 · 离线默认数量范围 | 离线浏览器停用 A 后默认数量显示启用的 B「成功 3」。显式选择 A 可查历史「成功 4」，价格仍使用独立轮次。 |
| 既有显示精度测试 | `display-precision.browser.mjs` 先打开 `.collection-valuation-details > summary`，再执行原有「暂无成功观察」断言。正式页面的折叠行为保持原有规则。 |

复验沿用上节隔离 PostgreSQL 18.1 命令。每次全量复验为新实例、独有临时目录及 Unix socket，禁用 PostgreSQL TCP。另预备独立初始空库原样复跑 `TestIndependentSchedulerSharesSlotAndReusesWallets`。全部 16 套正式浏览器可用 `for suite in web/tests/*.browser.mjs; do node "$suite" || exit; done` 复跑。

- 最终 `go test -p 1 -race -count=1 -json ./cmd/... ./db/... ./internal/...` 通过 591 项（含子用例）和 22 个包，另有 2 个包无测试。未修改的 `TestIndependentSchedulerSharesSlotAndReusesWallets` 随全量及独立空库单跑均通过。临时 PostgreSQL 已停止。
- 全部 16 套正式浏览器、离线浏览器、17 项 Web 单测、正式与离线生产构建、Web lint 和格式检查均通过。
- 合成工作区烟测通过双账号采集、混合 Binance / OKX 采集、区域绑定与密钥轮换、Passkey。一轮烟测在等待 OKX 绑定响应时超时，另起临时实例完整复跑通过。
- `go vet`、Go 格式、OpenAPI 3.1.0 与 250 个内部引用、合成 Compose 配置和 `git diff --check` 均通过。真实数据库、账户、行情网关及权限、真实夜盘和部署环境均未参与。

### 2026-12-18 第四轮审查修复复验

工作分支 `codex/price-fix4` 从集成分支 `b7607a34a92e452dc208472814265e0e518eaefb` 实施。按 Testing Decisions 先用长桥 HTTP mock 和隔离库受保护 API 复现，再复验正式页面与离线示例。两份审查的共同发现合并列出。

| 审查项 | 回归验证 |
| --- | --- |
| Standards P1 · 排队跨收盘 | `TestResolveLiveKeepsRegularTargetAfterClose` 在美东 15:45 目标、15:59:59 记录请求、分时缺失时采用已核验的 103 USD 历史分钟。对照目标当时、收盘后及次日请求，均返回目标轮合格价格。请求、取得、市场时间及常规收盘有效截止分别保留。 |
| Spec P1 · 同一常规盘内晚发 | 同一用例验证 15:52 的 104 USD 不进入 15:45 目标轮。已结束分钟优先于常规报价，分时缺失时复用历史分钟，再检查常规报价与逐笔证据。排除目标后的分钟、同秒逐笔及错误时段逐笔。对照日终历史取同一目标的 103 USD，生效前的目标仍按旧请求时点取价。现有夜盘转盘前、盘前转常规盘、盘后跨日、次日快照覆盖和缺少快照的回归全部通过。 |
| Standards P2 · 恢复金额随读取时钟消失 | `TestHoldingSnapshotPreservesRecoveredEquityEvidence` 用两个合成账号共享一个报价。确认 2 股的原批次同轮恢复到 13 USD 后，立即和目标后 6 分钟均读回 26 USD 与完整覆盖，动态估值独立判定该报价已过期。 |
| Standards P2、Spec P2 · 清仓后缺少恢复证据 | 同一 API 用例确认随后清仓仍能在原批次读回 26 USD、13 USD、报价来源、常规盘时段及市场时间，原批次缺价原因仍在，动态估值为零。正式 `holding-snapshots.browser.mjs` 验证桌面与窄屏展开可见恢复单价、来源、时间及原缺价原因。 |
| Standards P2 · 跨页混用恢复前后状态 | 同一 API 用例验证报价恢复前游标可继续读取，恢复事务提交后旧游标收到 HTTP 409 `holding_rows_changed`，第一页重读显示恢复状态。正式 `latest-holdings.browser.mjs` 验证现有 409 整页重读流程。 |
| Spec P2 · 两腿换算的市场时间 | `TestProtectedCollectionPriceDetails` 用 08:00 UTC 的 OKX 盘口、07:56 的汇率与 08:00:03 的最后取得时间，核对价格明细及近 24 小时历史返回 07:56 的市场时间及 08:00:03 的实际取得时间。 |

复验沿用本票命令。定向和全量分别用本机 PostgreSQL 18.1 完整服务端工具初始化独有实例及 Unix socket，禁用 TCP 监听。另在全量实例的独立空库单跑调度用例。正式浏览器以 `for suite in web/tests/*.browser.mjs; do node "$suite" || exit; done` 完整复跑。

- `go test -p 1 -race -count=1 -json ./cmd/... ./db/... ./internal/...` 通过 597 项（含子用例）和 22 个包，另有 2 个包无测试。迁移用例通过。未修改的 `TestIndependentSchedulerSharesSlotAndReusesWallets` 随全量通过，并在独立空库执行 `go test -race -count=1 ./internal/current -run '^TestIndependentSchedulerSharesSlotAndReusesWallets$'` 通过。
- 正式浏览器 16/16、离线浏览器、17 项 Web 单测、Web lint 与格式检查、正式及离线生产构建均通过。合成工作区烟测通过双账号采集、混合 Binance / OKX 刷新、区域绑定、密钥轮换及 Passkey。
- `go vet`、变更文件 Go 格式、OpenAPI 3.1.0 和 250 个内部引用、合成 Compose 配置及 `git diff --check` 通过。临时 PostgreSQL 均已停止。
- 验证边界为 mock、隔离合成库和本地合成工作区。真实数据库、账户、行情权限、真实夜盘及部署环境未参与。

### 2026-12-18 第五轮审查修复复验

工作分支 `codex/price-fix5` 从集成分支 `e4a517a1d0bc24defceb06f91c989354e5524042` 实施。按专项 Testing Decisions 在长桥与 OKX mock、隔离 PostgreSQL 的持久化与受保护 API、正式页浏览器边界逐项复现。

| 审查项 | 回归验证 |
| --- | --- |
| Standards P1 · 较早的常规盘分时覆盖历史分钟 | `TestResolveLiveKeepsRegularTargetAfterClose` 在目标 23:45 比较 23:41 的 100 USD 分时和 23:45 的 103 USD 历史分钟，实采与回补都取 103 USD。覆盖同盘晚发、排队跨收盘、次日和分时缺失。无合格分钟时可使用合格常规报价或逐笔，未来、错误时段和超过五分钟的分钟仍排除。生效前按原请求时点取实时价格，旧回补规则保留。 |
| Spec P1 · 休市回补跳过逐笔 | `TestClosedMarketWithoutSnapshotUsesVerifiedTradeEvidence` 在周六 23:45 验证只有盘后逐笔时两入口都取 103 USD，保留同一交易日、时段、行情时间和有效截止。覆盖只有快照、较早快照或逐笔、只有分钟、未来和错误标的或时段。无合格扩展证据且核验请求成功时可取 100 USD 常规日 K。 |
| 美股时段与失败分类回归 | `TestResolveLiveRetainsTargetSessionAcrossRequestBoundary` 比较同一目标当时、跨时段及跨日请求和独立回补。夜盘过纽约午夜、半日市盘后到次日只有历史分钟时仍可取 103 USD，排除目标后的 104 USD。权限不足、超时、空响应及时段未核验用例保留原分类，缺少快照或逐笔覆盖不能证明无成交。 |
| Spec P1 · 非美股恢复采用未来腿 | `TestHoldingSnapshotPriceScopeIsSpecificToTheProvider` 对照 OKX 两腿均截至原余额观察、未来盘口、未来汇率三种实采。两腿合格时 2 单位为 10.2 USD。任一腿晚 30 秒时严格金额留空，后续适用时点的动态估值仍使用 5.1 USD 单价。原入账校验用例继续通过。 |
| Standards P2 · 同轮恢复未计入汇总 | `TestHoldingSnapshotPreservesRecoveredEquityEvidence` 中两账号原批各有 10 USD 现金和 2 股缺价。恢复单价 13 USD 后，两行各 26 USD，最新总览和持仓首屏同为 72 USD。旧游标继续收到 409，读回仍保留原缺价证据；正式页使用同一持仓首屏返回的总览。 |
| Standards P2 · OKX 部分赚币把现金判为缺价 | `TestValuationRetainsBothOKXPartialEarnReasons` 并列保留原 USD 无效／USDT 1 场景及新增 USD 5／USDT 无效场景。两者都验证动态权益保留 5 USD 及两条部分采集原因。新增场景的本批 USD 行返回数量与金额 5、无需报价和部分覆盖，未生成缺价原因。 |
| Spec P2 · 沿用行情时点 | `holding-snapshots.browser.mjs` 在 1440 和 390 px 验证盘口 14:15、汇率 14:11 时，展开显示合成报价行情时间 14:11。 |

用本机 PostgreSQL 18.1 的 `postgres`、`initdb` 和 `pg_ctl`，定向及全量复验各自初始化独有目录和 Unix socket，禁用数据库 TCP 监听。全量包含迁移用例，另用同实例的独立空库单跑原样的调度用例。正式与离线浏览器复用本轮生产构建。

- `go test -p 1 -race -count=1 -json ./cmd/... ./db/... ./internal/...` 通过 609 项（含子用例）和 22 个包，2 个包无测试。原样的 `TestIndependentSchedulerSharesSlotAndReusesWallets` 随全量通过，并在独立空库执行 `go test -race -count=1 -v ./internal/current -run '^TestIndependentSchedulerSharesSlotAndReusesWallets$'` 通过。两种 OKX 部分赚币场景也在定向竞态复验中通过。临时 PostgreSQL 实例已停止。
- Web lint、格式检查、17 项单测、正式与离线生产构建、16 套正式浏览器和离线浏览器均通过。合成工作区烟测通过双账号采集、既有上次观察提示、混合 Binance / OKX 刷新、区域绑定、密钥轮换及 Passkey。
- `go vet`、Go 格式、OpenAPI 3.1.0 与 251 个内部引用、合成 Compose 配置和 `git diff --check` 均通过。验证范围为 mock、隔离合成库和本地合成工作区。真实账户、真实库、实盘行情权限和限流、生产数据规模及部署环境未覆盖。

### 2026-12-18 第六轮审查修复复验

从集成分支 `349e523144c8dc0004aa6bedf0b387201e2c6439` 开始，使用专项 Testing Decisions 定义的长桥 HTTP mock、隔离 PostgreSQL 的采集和 API 回读，以及正式和离线浏览器交互。

| 审查项 | 回归证据 |
| --- | --- |
| Standards P1、Spec P1 · 快照失败阻断日终回补 | `TestClosedMarketWithoutSnapshotUsesVerifiedTradeEvidence` 固定周六北京时间 23:45。快照 403、停牌、超时或标的不符时，实采和历史入口仍选周五盘后合格分钟 103 USD。受保护 API 的 `TestEquityFallbackEvidenceAfterReopen` 对照同样的快照超时，有合格逐笔时采用 103 USD，无独立证据时保留失败。 |
| Standards P1、Spec P1 · 重启后复用同轮报价 | `TestRefreshReusesFrozenEquityAfterServiceRestart` 通过实际刷新和持仓 API 对照首次采集、同进程复用与重启后复用，均读回严格实采 206 USD 和完整覆盖。重启后同一成功轮无重复行情请求。迁移 047 增量保存新报价的截止。实际 046 表结构的合成旧记录升级后保留原价、时段及取得时间，选价截止仍为空。 |
| Spec P1 · 恢复采用余额之后的行情 | `TestHoldingSnapshotRejectsEquityEvidenceAfterBalance` 在生效点两侧验证严格持仓及总览不采用晚于余额观察的美股价。非美股复跑盘口腿、汇率腿各自晚于余额观察，以及两腿合格的原回归。 |
| Spec P2 · 总览当前告警 | 原批以 `partial` 写入时，同轮恢复后的两笔股票各为 26 USD，总览和首屏为 72 USD 且当前缺价告警清除。其他钱包核对原因和原批缺价展开证据保留，确认清仓后仍可核对原批价格。 |
| Spec P2 · 实际取得时间 | `TestExtendedPriceRetainsSelectedSourceReceipt` 对照延迟历史查询，快照和逐笔的取得时间分别落在自己的请求窗口，分钟记录保留自己的取得时间。测试同时覆盖历史接口单独拒绝、超时、标的不符，两个入口仍可采用其他合格证据。 |
| Spec P3 · 文档证据顺序 | 同步流程和资产口径同步记录快照、逐笔、分钟、常规日 K 的资格及顺序，以及来源故障隔离。 |

`TestResolveLiveKeepsRegularTargetAfterClose` 对照同一常规盘目标的即时、盘中晚发、排队跨收盘及次日请求。分时与历史分钟同一结束时刻冲突时采用 103 USD 历史分钟，仅分时可用时采用分时。无合格分钟且逐笔比快照新时采用逐笔，目标后的分钟和成交均排除。原回归继续覆盖五分钟边界、半日市、周末、节假日和跨纽约午夜，字段缺失不推定当时无成交。

复验沿用上节命令，初始化全新的 PostgreSQL 18.1 实例和独有 Unix socket，禁用 TCP 监听。在独立空库再单跑原样的 `TestIndependentSchedulerSharesSlotAndReusesWallets`。正式浏览器使用 `for suite in web/tests/*.browser.mjs; do node "$suite" || exit; done`，另跑离线浏览器及 `workspace-demo.sh verify-browser`。

- Go 全量竞态通过 628 项（含子用例）及 22 个包，另有 2 个包无测试。原样调度用例随全量及初始空库单跑均通过。PostgreSQL 实例均已停止。
- Web lint、格式检查、17 项 Web 单测、正式与离线构建、16 套正式浏览器、离线浏览器全部通过。合成工作区烟测通过双账号、混合 Binance / OKX、区域绑定与密钥轮换、Passkey 和三种视口。
- `go vet`、变更 Go 文件格式、OpenAPI 3.1.0 的 251 个内部引用、合成 Compose 配置及 `git diff --check` 通过。
- 所有验证使用合成数据和 mock。真实数据库、账户、行情权限、真实夜盘及生产规模性能未纳入本轮验收。

### 2026-12-18 第七轮审查修复复验

从 `codex/price-collection` 的 `df1c1734ac4aa2834a964d6156edcf7b5b67c40c` 开始。按专项 Testing Decisions 使用长桥 HTTP mock、隔离 PostgreSQL 和受保护 API。

| 审查项 | 回归证据 |
| --- | --- |
| Standards P1、Spec P1 · 单来源耗尽行情预算 | `TestTargetQuoteRetainsEvidenceWhenASourceTimesOut` 在默认 60 秒预算和单请求名额下覆盖常规盘、盘后与休市。挂起的来源实际等待请求上下文截止。快照或分时超时时，实采及历史入口仍取合格分钟 103 USD。分钟超时时，两入口保留已取到的 103 USD。1 秒退避可重试，53 秒退避超过来源截止时立即让出，保留共享重试上限、执行器的请求启动余量和落库时间。上游取消后不再发起分钟查询。另用真实计时器和缩短的执行器配置验证休市双入口。`TestSharedEquityCollectionThroughProtectedAPI` 验证休市快照耗时达到请求截止后，两账号共享的合格逐笔仍落库，刷新历史及重开服务后均读到 103.000000001 USD 与逐笔来源。 |
| Standards P2 · 旧读总览与首屏不一致 | `TestHoldingSnapshotPreservesRecoveredEquityEvidence` 对照同批和同账号范围。独立模式两处总额都是 72 USD。切回旧读后两处完整总额均为 `null`，小计均为 20 USD，覆盖和原缺价一致。持仓展开仍可核对原批缺价。 |
| Spec P2 · 日终诊断合并失败分类 | `TestClosingBackfillReportsEquityFailureAndRetainsRetry` 对照权限不足、时段未核验、无成交和超时。重启后诊断仍返回四种各自的分类码，退避期间的重复检查未再次请求。 |
| Spec P2 · 逐笔误标为快照 | `TestClosedMarketWithoutSnapshotUsesVerifiedTradeEvidence` 验证快照 403、分钟为空时，两个入口采用 103 USD 盘后逐笔并返回 `longbridge-post-market-trade`。快照成功时仍返回该时段的快照来源。 |
| Standards P3 · 数量进度默认账号范围 | OpenAPI 说明省略 `accountIds` 时取当前启用账号，显式传入停用账号时读取已有数量轮次。`TestCollectionProgressCountsOnlyLatestPriceRound` 复验这两条读取路径。 |

- 定向回归与全量各用新建的 PostgreSQL 18.1 实例及独有 Unix socket，均禁用 TCP。沿用本票复验命令执行 `go test -p 1 -race -count=1 -json ./cmd/... ./db/... ./internal/...`，22 个包共通过 666 项（含子用例），另有 2 个包无测试。空库单跑原样的 `TestIndependentSchedulerSharesSlotAndReusesWallets` 通过。停止全量实例后，指定 `BIFROST_UPGRADE_PGBIN` 单独执行 `go test -race -count=1 -json ./db/migrations`，3 项迁移通过，合计 669 项。临时服务器均已停止。
- Web lint、格式检查、17 项单测、正式与离线生产构建、16 套正式浏览器及离线浏览器全部通过。合成工作区烟测通过双账号采集、混合 Binance / OKX、区域绑定、密钥轮换、Passkey 和三种视口。
- `go vet`、Go 格式、OpenAPI 3.1.0 与 251 个内部引用、合成 Compose 配置及 `git diff --check` 均通过。
- 复验仅使用 mock 和合成数据。真实行情权限、真实限流、真实夜盘、真实账户、生产规模、部署和历史删除均不在本轮验证范围。

### 2026-12-18 第八轮审查修复复验

从 `codex/price-collection` 的 `8581c83a58e4f5061612948b657edc2db0f42310` 开始。沿用专项 Testing Decisions，经长桥 HTTP mock、隔离 PostgreSQL 的受保护 API 及正式和离线浏览器逐项核验。

| 审查项 | 回归证据 |
| --- | --- |
| Standards P1、Spec P1 · 分钟请求提前截断 | 在 60 秒整轮、10 秒单请求下，`TestTargetQuoteRetainsEvidenceWhenASourceTimesOut` 复现日历和币种各耗 9.9 秒、逐笔耗 4 秒，来源挂起或返回 HTTP 408 与 53 秒退避后，合格历史分钟仍被提前取消。修复后，盘前、常规盘、盘后和休市的对应场景实采和历史均可采用 9.5 秒返回的 103 USD。另以真实计时器检验缩短的配置。先保留优先分钟的请求时间，再为可达回退分配余量。常规盘具备两个同级请求槽时两种分钟请求实际重叠。两源同时返回可重试错误时共发送两次初始请求及两次重试。单槽、来源取消、分钟失败后保留已核验报价和落库余量均复验。 |
| Spec P1 · 接口与网关限流 | 同一用例对照常规盘分时、盘后及休市快照。HTTP 429 携带长桥接口级 `429002` 与 `Retry-After: 53` 时，受限接口保持退避，实采和历史仍可使用独立分钟 103 USD。IP 级 `429001`、统一网关 `459101` 与未标明范围的 HTTP 429 继续共享冷却，退避超出窗口时两个入口都不发分钟请求。网关以时长字符串返回 90 秒时，所有行情路由诊断均保留完整 90 秒。适用范围见[长桥错误码](https://open.longbridge.com/docs/error-codes)。 |
| Standards P2、Spec P2 · Legacy 首屏严格实采 | `TestHoldingSnapshotPreservesRecoveredEquityEvidence` 经受保护 API 对照同批两个账号。切回旧读后，独立总览与持仓首屏总额均为空、小计均 20 USD，两笔股票行的严格金额为空并保留原批缺价证据。独立估值证据仍可核对 13 USD 单价，独立读模式两行各 26 USD、总览 72 USD。 |
| Spec P2 · 休市畸形成交 | `TestClosedMarketWithoutSnapshotUsesVerifiedTradeEvidence` 中，盘后快照的价格为 103 USD、市场时间合格、成交量为零。逐笔和分钟均无合格证据时，实采与历史均返回时段未核验，也不查询常规日 K。独立分钟成功时两入口均接受 103 USD。 |
| Spec P3 · 失效账号价格深链接 | `collection-price-details.browser.mjs` 在 1440 和 390 px 验证明示价格页只读取 `pricesOnly=true&includePriceDetails=true`，工作区进度和明细可见，数量仍显示账号不可用。`TestProtectedCollectionPriceDetails` 验证仅价格读取跳过账号和数量范围、保留鉴权及无缓存，并拒绝同时传账号范围。`account-replay.browser.mjs` 原断言原样通过，打开及重新读取普通失效链接只核对账号列表。 |

16 套正式浏览器、离线浏览器、Web lint、格式检查、17 项 Web 单测、正式和离线生产构建全部通过。localhost 合成工作区烟测通过双账号、混合 Binance / OKX、区域绑定与密钥轮换、Passkey 及三种视口。Go vet、变更文件 Go 格式、OpenAPI 3.1.0 与 251 个内部引用、合成 Compose 配置及 diff 空白检查均通过。

本机 SysV 共享内存配额已满。全量使用同一隔离 Linux 虚拟机内的 Go 1.25.7 和 PostgreSQL 18.1，关闭容器网络，使用本轮专属 Unix socket 和六个初始空库。应用烟测从 macOS 经本轮专属 Unix socket 连接隔离容器的 Unix socket，应用只监听 localhost。两条调度用例在固定基线及新代码首次复跑时均在纽约收盘后得到 `no_eligible_equity_quote`。只为这两处 mock 报价补充有效截止，保留既有断言。两条用例在独立空库竞态定向复验通过。

- 最终 `go test -p 1 -race -count=1 -json ./cmd/... ./db/... ./internal/...` 通过 713 项（含子用例）和 22 个包，2 个包无测试。迁移包内需启动独立实例的三项另将同一源码编译为 Linux 测试二进制，在隔离的 PostgreSQL 18.1 容器以 `BIFROST_UPGRADE_PGBIN=/usr/lib/postgresql/18/bin` 运行，三项均通过，合计 716 项。
- 专属临时 PostgreSQL 实例和转发均已停止。验证范围为合成库、合成账号和 mock 行情。真实行情权限、供应商实际限流、夜盘、生产数据与部署环境未参与验证。

### 2026-12-18 第九轮审查修复复验

基线为 `codex/price-collection` 的 `73115c879e66708ce2cf1f28195e2d9035ba7f72`。使用专项 Testing Decisions 已确认的实采、日终回补、受保护 API 和浏览器入口。定向回归先在基线复现，再用修复后的代码通过。

| 审查项 | 回归证据 |
| --- | --- |
| Standards P1、Spec P1 · 常规快照提前取消 | `TestRegularSnapshotGetsFullWindowAfterEmptyMinutes` 使用 60 秒行情预算、10 秒单次请求上限和单请求槽。日历、币种、分时和历史分钟各耗 9.9 秒，两种分钟均为空。原快照窗口约 7.7 秒，实采和回补均缺价。两入口现均收下 9.5 秒返回的 103 USD，并保有至少 5 秒落库余量。窗口优先级和预算不足行为见[执行规则](../../../Docs/同步流程与异常处理.md#独立快照日终行情自动回补)。`TestTargetQuoteRetainsEvidenceWhenASourceTimesOut` 复验盘前、盘后、休市和常规分钟、双槽并发、共享重试、取消、408 长退避和接口级、IP 级及网关限流。 |
| Standards P2、Spec P2 · 休市成交证据与常规日 K | `TestClosedMarketRequiresVerifiableEvidenceBeforeDailyFallback` 在实采和日终回补对照缺时段、时间、价格或成交量的分钟、双向时段冲突的分钟和逐笔、缺价格或时段时间冲突的快照，以及标为盘后的日 K。独立来源也无合格成交时归类 `equity_session_unverified`。合格分钟可独立恢复 103 USD。显式空列表、核验为零成交的分钟和不相关的常规分钟允许回退至 100 USD 常规收盘价，兼容常规日 K 省略时段字段。前轮零成交量畸形快照的定向回归继续通过。 |
| Standards P3、Spec P3 · 失效账号价格进度 | `collection-price-details.browser.mjs` 在 1440 和 390 px 验证默认持仓、显式持仓和明示价格页。账号不可用只提示在数量侧，工作区价格进度可见。持仓只发 `pricesOnly=true`，价格页额外传 `includePriceDetails=true`。`account-replay.browser.mjs` 保留并扩大打开及重读时的账号数据禁止读取断言，仅放行精确的工作区价格查询和页面基础目录。受保护 API 的仅价格模式、鉴权及无缓存回归一并通过。 |

- Go 1.25.7 与 PostgreSQL 18.1 在禁网容器运行。数据库仅使用本轮专属 Unix socket，TCP 监听为空。初跑 UTC 环境下三组现有测试的北京时间序列化断言失败，保留原样断言并将最终运行环境设为 `TZ=Asia/Shanghai`，使用全新初始空库重新运行。
- `go test -p 1 -race -count=1 -json ./cmd/... ./db/... ./internal/...` 在上述环境中通过 765 项（含子用例）、22 个包，2 个包无测试。依赖服务端工具的三项迁移通过 `BIFROST_UPGRADE_PGBIN=/usr/lib/postgresql/18/bin` 在同一隔离容器内另行运行，含从 024 起升级、旧报价保留与并发迁移拒绝，合计 768 项。`TestIndependentSchedulerSharesSlotAndReusesWallets` 在全量和独立空库均通过。
- 16 套正式 Chromium（`for suite in web/tests/*.browser.mjs; do node "$suite" || exit; done`）、离线浏览器及 localhost 合成工作区烟测通过。烟测经本轮专属 Unix socket 转发，覆盖双账号、混合 Binance / OKX、区域绑定与密钥轮换、Passkey 和三种视口。Web lint、Prettier、17 项 Web 单测及正式与离线生产构建均通过。
- `go vet`、Go 格式、OpenAPI 3.1.0 的 251 个内部引用、合成 Compose 配置及 diff 空白检查通过。本轮临时 PostgreSQL 和 localhost 烟测均已停止。验收覆盖合成库、合成账号和 mock 行情。真实行情权限、供应商实际限流、夜盘和生产环境未参与本轮验收。

### 2026-12-18 第十轮审查修复复验

基线为 `codex/price-collection` 的 `84ecc38179a76da2583ac2b9992d0731edaac4bf`。复验沿用专项 Testing Decisions，使用 HTTP mock、受保护 API、隔离 PostgreSQL 和正式、离线浏览器。

| 审查项 | 回归结果 |
| --- | --- |
| Standards P1 · 排队与 HTTP 尝试 | `TestRegularSnapshotGetsFullWindowAfterQueueing` 在 60 秒价格预算下于第 39.6 秒排队，3 秒后发出快照请求。原实采与历史均提前取消。修复后两入口均接受发出后 8 秒返回的 103 USD，仍保留至少 5 秒落库余量。所有受管长桥来源在执行器准入后开始计入 HTTP 时长。前轮优先分钟、双槽、共享重试和接口级、IP 级、网关限频回归一并通过。 |
| Standards P2 · 较新的夜盘证据 | `TestUnverifiedCompletedOvernightCannotUseOlderPostMarketQuote` 复现周一盘前无成交时错误采用周五 103 USD，现返回时段未核验。独立且有效的夜盘分钟可恢复到 104 USD。快照不可用时，覆盖夜盘起点且无冲突的逐笔和有效分钟查询可确认无成交，随后仍可使用周五 103 USD。 |
| Spec P2 · 缺少或不完整的盘后快照 | `TestClosedMarketRequiresVerifiableEvidenceBeforeDailyFallback` 在实采和回补验证缺失子快照、缺成交量、缺时间不能证明零成交。合格的独立分钟仍可恢复 103 USD，明确零成交证据仍可回退到 100 USD 已核验常规日 K。生效前沿用 `d940061` 的收盘价验收继续通过。 |
| Spec P2 · 常规实时分时标签 | `TestRegularIntradayRejectsConflictingSession` 验证 103 USD 的盘后标签被拒绝、两入口继续使用合格的 104 USD 快照，同时对照显式常规标签和省略可选标签时仍采用 103 USD 分钟。 |
| Spec P2 · 日终回补缺口 | `TestClosingBackfillChecksTargetDespiteEarlierMarketClosedPrice` 在隔离库复现 23:30 回退价仍可估出 200 USD，但 23:45 缺报价时调用历史来源零次。修复按报价目标识别缺口。修复后的隔离库复验待完成。 |
| Standards P3 · 数据库时区断言 | `TZ=UTC` 下复现 `TestEquityClosingBackfillUpdatesAllHistoryViewsAcrossActivation` 和 `TestExtendedQuoteEvidenceSurvivesServiceRestart` 的 `Z` 序列化断言。修复后比较解析后的时刻。UTC 定向运行中这两项均通过；同次运行新增的日终缺口用例仍用于复现上述 P2。 |

- 无库 Go 全包通过 640 项（含子用例）、22 个包，2 个包无测试。依赖数据库或迁移工具的 130 项按测试条件跳过。长桥和请求执行器的定向竞态复测、`go vet`、Go 格式、OpenAPI 3.1.0 的 251 个内部引用及 `git diff --check` 通过。
- 正式 Web lint、Prettier、17 项 Web 单测、正式与离线生产构建、16 套正式 Chromium、离线浏览器均通过。
- 定向 PostgreSQL 使用禁网的 18.1 容器及本轮独有 Unix socket。数据库全量竞态、三项升级迁移及本地合成工作区烟测未完成。OrbStack 的虚拟磁盘写入报空间不足后，Docker Unix socket 健康检查持续超时。清理本轮生成的依赖和 Go 缓存后仍无法连接。原生 PostgreSQL 18.1 的备用实例在初始化时因 macOS SysV 共享内存配额耗尽无法启动。
- 全量复验沿用本记录的隔离库命令，设 `TZ=Asia/Shanghai`；两条时区回归另用 `TZ=UTC` 复验。真实库、真实账号、真实行情和部署环境未参与。

### 2026-12-18 集成基线独立复验

以下结果由用户提供，独立复验在主仓集成提交 `da35e3a65db69f2e4f7c5dbebdb781eabc276e6f` 上只读执行，前后工作树干净。

| 验证 | 结果 |
| --- | --- |
| 23:45 日终回补 | `TestClosingBackfillChecksTargetDespiteEarlierMarketClosedPrice` 通过。已有 23:30 休市报价时仍请求 23:45 历史行情，连续扫描两次共请求一次，日终权益从 200 USD 更新为 206 USD。 |
| 全量 Go 竞态 | Go 1.25.7 下运行 `go test -p 1 -race -count=1 -json ./...`，22 个包通过，共 792 项（含子用例）。三个自启数据库的迁移用例另行运行。 |
| 三项迁移 | 停止主测试实例后串行通过从 024 升级、迁移 047 保留原报价及拒绝并发迁移。 |
| 合成应用浏览器烟测 | Chrome 通过双币安账号各四钱包采集、混合 Binance / OKX 刷新、OKX 区域绑定与密钥轮换、Passkey 注册和登录、移除及注销，以及 1440、768、390 px 视口检查。 |

使用隔离 PostgreSQL 18.1、mock 行情和合成账号。一次只运行一个数据库实例，各自仅监听独有 Unix socket。结束后临时应用和数据库均已停止。复验前后 31 个 SysV 共享内存段的 ID 一致，临时目录占用 205 MB。

### 2026-12-18 第十一轮审查修复复验

修复分支 `codex/price-fix11` 已包含 `codex/price-collection` 的 `da35e3a65db69f2e4f7c5dbebdb781eabc276e6f`。下表使用专项 Testing Decisions 确认的行情 HTTP mock、实采、日终回补和受保护读取入口。

| 审查项 | 回归证据 |
| --- | --- |
| Standards P1 · 重试挤占快照 | `TestRegularRetryLeavesTimeForFallbackSnapshot` 在 60 秒价格预算、10 秒单次 HTTP 上限和单请求槽下复现。原分时重试使快照在约第 50 秒发送，剩余不到 5 秒。现在未给后续分钟和快照保留完整窗口时拒绝分时重试。实采和回补均采用快照请求发出 7 秒后返回的 103 USD，并留有至少 5 秒落库余量。既有排队、已发送请求时长、优先分钟、共享重试和接口级及共享限频用例一并复验。 |
| Standards P2 · 权限与退避 | `TestRegularQuoteReportsPermissionFromLaterSource` 验证 503 后收到快照 403 时，实采和回补均分类为权限不足。 `TestClosingQuoteKeepsProviderRetryDeadline` 验证后续 429 的 600 秒，以及较早来源的 900 秒长退避。权限诊断与最晚供应商退避分别保留。 `TestClosingBackfillPersistsProviderDeadlineWithPermissionFailure` 在隔离库重开服务后经诊断 API 核对权限原因、精确退避截止及请求次数。该用例使用执行器的实际时钟及单独的合成交易日。 |
| Spec P2 · 休市日 K | `TestClosedMarketRequiresVerifiableEvidenceBeforeDailyFallback` 验证全零盘后快照加空逐笔、空分钟时两入口均报告时段未核验。合格的独立盘后分钟可恢复 103 USD。逐笔覆盖盘后时段起点且无冲突时，仍可回退到 100 USD 已核验常规日 K。日 K 时段冲突仍被拒绝。生效前沿用 `d940061` 的收盘价回退通过。 |
| Spec P2 · 扩展报价解码 | `TestExtendedPriceRetainsSelectedSourceReceipt` 验证数值状态 `0`、ProtoJSON 状态 `"NORMAL"` 及驼峰名称的 103 USD 盘前成交均可用于实采及历史报价，保留行情时刻和取得时间。缺少价格、时刻、成交量或有效时段的响应继续按原证据规则处理。 |
| Spec P3 · 并行进度 | `TestTargetQuoteRetainsEvidenceWhenASourceTimesOut` 的并行重试场景确认另一来源等待重试时，仍在执行的历史分钟维持标的进行中状态。两来源共用两次重试额度。 |

- 验证代码为 `a5c3c8103e905ba9fd5c659dce08bc0a440fa7ca`。Go 1.25.7、PostgreSQL 18.1 和 `TZ=Asia/Shanghai` 下，`mise x go@1.25.7 -- go test -p 1 -race -count=1 -json ./...` 通过 22 个包、814 项（含子用例）。停止全量数据库后，三个自启库迁移用例串行通过，合计 817 项。另用 `TZ=UTC` 通过 23:45 回补缺口、跨生效点历史读回及重启保留扩展行情时刻三项定向复验。
- 16 套正式 Chromium、离线浏览器、Web lint、Prettier、17 项 Web 单测与正式及离线生产构建通过。localhost 合成烟测通过双账号、混合 Binance / OKX 刷新、OKX 区域绑定与密钥轮换、Passkey 及三种视口。
- `go vet ./...`、Go 格式、OpenAPI 3.1.0 的 251 个内部引用和 `git diff --check` 通过。数据库、迁移及本地合成烟测实例逐个运行，仅使用各自的 Unix socket。测试结束后本轮数据库及本地应用均已停止，前后 31 个 SysV 共享内存段的 ID 一致。

### 2026-12-18 第十二轮审查修复复验

在独立分支 `codex/price-fix12` 从集成提交 `02f82d9b4a883e0b15479a8c0549e00e6c4d66ad` 修复。按专项 Testing Decisions 在实采、日终回补、受保护 API 和桌面及窄屏浏览器验收。共同发现合并列出。

| 审查项 | 回归证据 |
| --- | --- |
| Standards P1、Spec P1 · 时段冲突 | `TestRegularHistoricalMinuteRejectsPostMarketAliases` 在实采和回补验证，蛇形和驼峰字段别名及枚举编码均不会把 999 USD 的盘后分钟用于常规估值，两入口均取得 103 USD 常规快照。`TestEquityEvidenceRequiresMatchingWireSession` 覆盖分时、历史分钟、日 K、逐笔及快照，核对省略、空值、显式常规、未知枚举、重复字段、冲突别名与冲突时段。 |
| Spec P2 · 合格扩展时段证据 | `TestEquityEvidenceRequiresMatchingWireSession` 用合成 103 USD 盘前分钟、逐笔和快照验证 ProtoJSON 驼峰及枚举名称可用。要求显式时段的来源在省略、空值或冲突时不会提供合格报价。 |
| Standards P1 · 末级逐笔窗口 | `TestRegularRetryLeavesTimeForFallbackTrade` 在 60 秒、10 秒单次上限、单请求槽下，对照无重试和首发 408。修复前逐笔仅余约 4.6 秒。修复后保留短重试，两入口仍取得 7 秒后返回的 103 USD，且留有至少 5 秒落库余量。`TestClosedMarketShortMinuteRetryLeavesTimeForRegularClose` 验证盘后分钟短重试后仍能取得近 10 秒才返回的 100 USD 常规日 K。原快照回退、后续 403、供应商 600 秒及更长退避、并行竞态继续通过。 |
| Spec P3 · 双向读取隔离 | `TestProtectedCollectionPriceDetails` 在隔离 PostgreSQL 分别复现数量与价格读取 503。独立请求仍读回工作区价格明细或所选账号的数量成功计数，覆盖 401、互斥参数及 `no-store`。正式 `collection-price-details.browser.mjs` 在 1440 和 390 px 两个视口分别核对失败一侧的错误提示与另一侧的正常展示，同时保留失效账号深链接、旧响应和历史刷新回归。 |

- Go 1.25.7、PostgreSQL 18.1、`TZ=Asia/Shanghai` 下执行 `mise x go@1.25.7 -- go test -p 1 -race -count=1 -json ./...`。通过 22 个包、859 项（含子用例）。先停止全量实例，再直接以 `require_escalated` 运行三项自启库迁移。三项均通过。
- 全部 16 套正式 Chromium、离线浏览器、Web lint、Prettier、17 项 Web 单测及正式与离线生产构建通过。合成应用烟测通过双账号采集、混合 Binance / OKX 刷新、OKX 区域绑定与轮换、Passkey 及 1440、768、390 px 视口。
- `go vet ./...`、Go 格式、OpenAPI 3.1.0 与 251 个内部引用、`git diff --check` 通过。数据库均使用独有 Unix socket，禁用 TCP，一次仅运行一个实例。验证结束后本轮实例和临时应用已停止，前后 31 个 SysV 共享内存段 ID 一致。验收范围为模拟行情与合成账号，真实行情权限及夜盘未实测。


### 2026-12-18 第十三轮审查修复复验

在独立工作树 `codex/price-fix13` 实施。集成分支最新提交 `d81a6ef6315c2d69d5405409ef03424d5adeaeb6` 已包含在本次验证的修复提交 `f2de80ae382384d49aad5e97a16ca38f5b7f0369` 中。使用专项 Testing Decisions 已确认的实采、历史取价、23:45 日终回补、持久化后受保护读取和正式浏览器入口。

| 审查项 | 回归结果 |
| --- | --- |
| Standards P1 · 日历和来源重试准入 | 基线在默认 60 秒预算内，日历首发 HTTP 408 后实采和 23:45 回补均未再请求日历。修复后日历先获得短重试窗口，时段已知后再分配余量。`TestTargetSourcesRetryImmediateTimeoutAndKeepLaterWindows` 逐路由对照日历、USD 币种、常规分时和历史分钟、常规快照与逐笔、扩展币种、快照、逐笔和分钟，以及休市日 K。实采与历史均拾取 103 USD，并可读到耗时 9.5 秒的后续证据，仍为落库保留至少 5 秒。复验单源慢请求、403 归因、供应商 600 秒及更长退避、共享重试额度与并行分钟。 |
| Standards P2 · 常规快照解码 | `TestMalformedRegularSnapshotReportsDecodeFailure` 对照合法零价和对象类型的价格或时间戳。类型错误按无效响应处理，实采可见行情源失败，回补保留无效响应原因。独立逐笔有合格 103 USD 时仍可用于两入口。 |
| Spec P1 · 行情证据截止 | `TestFutureRowsCannotSuppressEligibleTargetEvidence` 覆盖常规和扩展逐笔、实时分时、常规和扩展历史分钟。目标后才完成的分钟和秒级成交在候选字段核验前排除，即使字段畸形或没有时段，仍保留目标前的合格 103 USD。 |
| Spec P1 · 已结束扩展时段 | `TestClosedFallbackRequiresPostMarketSnapshotAndTrades` 在周末实采和 23:45 回补复现仅有常规逐笔及空分钟时误取 100 USD。修复后盘后快照缺失时保留时段未核验，查询常规日 K 的次数为零。全零快照和覆盖盘后起点的逐笔共同确认无成交时，两入口仍采用 100 USD。既有用例复验独立盘后逐笔或分钟可恢复 103 USD，以及未核验夜盘不能被更早的盘后成交覆盖。 |
| Standards P3、Spec P3 · 分读与轮询 | 正式 Chromium 先复现双进度 503 后价格与数量一起卡在加载。修复后数量和价格各自提交结果、限制每次请求为 5 秒、每次完成后独立轮询。对照两个方向的挂起，一侧超时期间另一侧可首次显示并继续刷新，慢侧也可在下次读取恢复。既有单侧 503、过期响应、账号切换和历史读回复验通过。 |

- PostgreSQL 18.1 使用本轮专属 Unix socket，关闭 TCP。Go 1.25.7 和 `TZ=Asia/Shanghai` 下执行 `mise x go@1.25.7 -- go test -p 1 -race -count=1 -json ./cmd/... ./db/... ./internal/...`，22 个包通过，共 907 项（含子用例）。同一隔离实例内另用空库执行三项 UTC 回归。停库后串行通过从 024 升级、047 保留旧观察和拒绝并发迁移。
- 16 套正式 Chromium、离线浏览器、17 项 Web 单测、Web lint、Prettier、正式及离线生产构建通过。本地合成应用烟测通过双币安账号采集、混合 Binance / OKX、区域绑定和密钥轮换、Passkey 及 1440、768、390 px 视口。
- `go vet`、Go 格式、OpenAPI 3.1.0 与 251 个内部引用、Compose YAML 解析和 `git diff --check` 通过。全量测试、迁移和合成烟测一次只运行一个 PostgreSQL 进程树。完成后应用与数据库均已停止，前后 31 个 SysV 共享内存段 ID 一致。验收使用合成账号、隔离库和 mock 行情。真实账户权限及夜盘尚未实测。

### 2026-12-18 第十四轮审查修复复验

在独立分支 `codex/price-fix14` 实施。修复提交 `a8688ad7115df69710678fcae3322a7fc888d58d` 已包含集成分支 `codex/price-collection` 的最新提交 `48c34909b9a5ad36f39bf5e649cadcf99abf1bcf`。复验使用专项 Testing Decisions 确认的长桥 HTTP mock、实采、北京时间 23:45 回补、持久化后受保护读取及正式浏览器入口。

| 审查项 | 回归证据 |
| --- | --- |
| Standards P1 · 日历与币种请求耗尽单次 HTTP 时限 | `TestRequiredSourcesRetryAfterFullRequestTimeout` 在 60 秒预算与 10 秒 HTTP 时限下用真实的请求上下文截止模拟首发失败，覆盖日历首发、日历排队 7 秒后首发，以及币种请求前日历已耗时 9.9 秒。实采和回补都能在退避后重试，随后收下耗时 9.5 秒的 103 USD 快照，且为落库保留至少 5 秒。前轮立即 408、后备来源窗口、共享重试额度及供应商退避回归同时运行。 |
| Spec P1 · 扩展时段起点的逐笔覆盖 | `TestClosedMarketRequiresCalendarVerifiedTradeCoverage` 对照纽约周末、半日市、跨日夜盘、正量和目标截止。标签与实际交易日期或时段冲突、成交字段不足及目标后成交都无法确认无成交。实采和回补保留时段未核验，且不会查询常规日 K。合法的常规、夜盘和半日市盘后逐笔仍可证明覆盖并允许采用 100 USD 常规收盘价。既有分时、快照及逐笔有效证据回归一并通过。 |
| Standards P2 · 坏行情的诊断 | `TestRegularInvalidEvidenceReportsFailureUnlessAnotherSourcePrices` 在实采和回补核对空值快照、对象类型分时价格、常规盘内错误标签逐笔和正常空行情。前两种保留无效响应，错误标签保留时段未核验。分时错误后独立常规逐笔仍可取得 103 USD。 |
| Standards P3、Spec P2 · 双进度请求截止 | 正式 `collection-price-details.browser.mjs` 覆盖合并请求在返回状态码前超时，以及明确返回 503。两种情况下数量或价格任一侧挂起，健康侧均独立展示并继续轮询，超时侧可在下次请求恢复。既有账号切换和迟到响应回归继续通过。 |

- Go 1.25.7、PostgreSQL 18.1 和 `TZ=Asia/Shanghai` 下执行 `mise x go@1.25.7 -- go test -p 1 -race -count=1 -json ./...`，22 个包通过，共 948 项（含子用例）。同一实例的专用空库另通过 3 项 UTC 回归，覆盖 23:45 缺口回补、生效点两侧的历史读回和重启后保留扩展行情时刻。
- 停止全量实例后直接以 `require_escalated` 执行自启库迁移，串行通过从 024 升级、047 保留旧观察和拒绝并发迁移。随后用独立 PostgreSQL 实例执行本地合成应用烟测，双币安账号各四钱包、混合 Binance / OKX、OKX 区域绑定与密钥轮换、Passkey 及 1440、768、390 px 视口均通过。所有测试实例使用独有 Unix socket，关闭 TCP，一次只运行一个 PostgreSQL 实例。应用和数据库均已停止，前后 31 个 SysV 共享内存段的 ID 一致。
- 16 套正式 Chrome、离线浏览器、17 项 Web 单测、Web lint、Prettier、正式与离线生产构建、`go vet ./...`、Go 格式、OpenAPI 3.1.0 及 251 个内部引用、Compose YAML 解析和 `git diff --check` 均通过。验收使用隔离库、mock 行情和合成账号，真实账户行情权限及夜盘待实测。

### 2026-12-18 第十五轮审查修复复验

在独立工作树 `codex/price-fix15` 实施，代码提交 `d9a99be14beec13d52b79f83cbd80cb8d5b93471` 包含 `codex/price-collection` 最新提交 `1b54502b621d59f3347513caaeca754e5a9101ce`。按专项 Testing Decisions 验证 mock 行情、隔离 PostgreSQL 写入和重启读回、API 及正式与离线浏览器。

| 审查项 | 回归证据 |
| --- | --- |
| Standards P1 · 必经来源首发迟到 | `TestRequiredSourcesRetryAfterLateFailure` 在实采与回补复现日历和币种请求 9.5 秒后返回 503、连接中断或 429 时只发送一次。修复从首次可重试失败时刻保留短窗口。两入口均能重试取得 103 USD，且保留至少 5 秒落库余量。2 秒 Retry-After 到期后才发出重试，20 秒 Retry-After 超出短窗口时停止。保留排队、首发耗尽 10 秒 HTTP 时限及后备来源窗口的回归。 |
| Spec P1 · 日终读回实采 | `TestCompletedClosingReadsVerifiedLiveQuoteReceivedAfterTarget` 在隔离库复现 23:45:01 取得的同轮 103 USD 在 23:45 日终被排除，缺口扫描再次取价。修复后重开服务，历史时点估值、日期详情、月历和走势均读到 2 股 × 103 USD，期末权益 206 USD，日收益 6 USD。两次缺口扫描均无需再次取价。今日、固定锚点与稍后提交的 9 股观察仍按原截止读取。`TestCompletedClosingRetainsObservationCutoffs` 对照旧报价缺选价截止、不同截止、较早轮次、目标后市场时间、目标时失效及非美股。 |
| Standards P2 · 分时重复冲突 | `TestRegularInvalidEvidenceReportsFailureUnlessAnotherSourcePrices` 在两入口反转同一分钟 90 和 110 USD 的响应顺序。冲突时不选该分钟，缺少合格来源时保留无效响应。该测试也覆盖同一时段、同一秒不同价的逐笔冲突。 |
| Standards P2 · 分时数组缺失 | 同一回归对照缺少 `lines`、`lines: null` 和 `lines: []`，前两种保留无效响应，空数组保留普通缺价。独立合格逐笔可恢复报价。 |
| Spec P2 · 逐笔时间戳冲突 | `TestDuplicateTradeTimeCannotProveAbsence` 对照唯一且晚于目标的时间戳和同一行重复时间戳。冲突行在两入口均保留时段未核验证据，日 K 请求为零。唯一未来行仍在候选字段核验前排除，合格覆盖可回退到 100 USD。 |
| Spec P2 · 坏分钟与合格分钟共存 | `TestSelectQualifiedMinuteAlongsideEarlierMalformedRow` 在常规盘与周末盘后覆盖早一分钟的对象类型价格，以及更新的 103 USD 合格分钟。实采和回补均保留更新证据。 |
| Spec P3 · 固定批次分页 | Web API 回归先复现第二次 `holding_rows_changed` 终止读取。修复后复用原账号选区及批次，丢弃旧分页行与旧首页证据，经两次退避读回第三版的完整持仓和数量状态。客户端最多从第一页重读三次，视图取消可中止等待。 |

- Go 1.25.7、PostgreSQL 18.1、`TZ=Asia/Shanghai` 下，`mise x go@1.25.7 -- go test -p 1 -race -count=1 -json ./...` 通过 22 个包和 1,000 项测试（含子用例）。换用同一隔离实例中的独立空库，`TZ=UTC` 下通过 4 项日终回补及读回回归（计子用例共 10 项）。
- 停止全量实例后，直接以 `require_escalated` 串行执行自启库迁移。从 024 升级、迁移 047 保留旧观察及拒绝并发迁移均通过。随后独立实例的合成应用烟测通过双币安账号各四钱包、混合 Binance / OKX 刷新、OKX 区域绑定和密钥轮换、Passkey 及 1440、768、390 px 视口。
- 16 套正式 Chrome、离线浏览器、18 项 Web 单测、Web lint、Prettier、正式及离线生产构建、`go vet ./...`、Go 格式、OpenAPI 3.1.0 的 251 个内部引用、Compose YAML 解析及 `git diff --check` 均通过。
- 验收使用隔离库、合成账号和 mock 行情。数据库实例各用独有 Unix socket 并关闭 TCP，一次仅运行一个。全部测试实例及应用已停止，验收前后 31 个 SysV 共享内存段 ID 一致。真实账户行情权限及夜盘待实测。

### 2026-12-18 第十六轮审查修复复验

在独立工作树 `codex/price-fix16` 实施。验证代码提交为 `86d91d7162a9788a0399e8544a74aabebe7aac0d`，包含集成分支 `codex/price-collection` 的 `56ef276cec2db242ddef77dc1ec79f84b5eea407`。测试使用专项 Testing Decisions 确认的实采、北京时间 23:45 回补、持久化后受保护读取及浏览器入口。

| 审查项 | 回归证据 |
| --- | --- |
| Spec P1 · 常规盘末笔 | `TestSpecPriorRegularLastTradeBeforeDailyClose` 在盘后实采、周末实采和周末 23:45 回补先复现误用 100 USD 日 K 或无报价。确认较新时段无成交后，正常交易日和半日市均采用收盘最后一秒内价格无歧义的 103 USD 常规逐笔，保留原成交与取得时间、纽约交易日、常规盘来源和下一常规开盘截止。日 K 有无均通过。较早逐笔、仅有常规快照、同秒冲突和生效前目标继续按适用的日 K 或缺价规则处理。 `TestEquityFallbackEvidenceAfterReopen` 从隔离库经受保护估值读回实际金额、休市依据、常规时段和原成交时刻。 |
| Standards P2 · 字段覆盖 | `TestStandardsEnvelopeEvidence` 在实采与历史取价复现错误标的和重复 `candlesticks` 覆盖。核对重复响应容器（含 SDK 识别的大小写变体）、标的、分时与逐笔数组、行价格、币种和日历。两入口拒绝歧义价格，最近时段的独立合格盘后逐笔仍可恢复 103 USD。重复时间戳、冲突分钟和合格分钟与坏行共存的既有回归一并通过。 |
| Standards P2 · 503 与重试窗口 | `TestStandardsRetryAfterPreservesUpstreamFailure` 用可控时钟让日历首发在 9.5 秒返回 503 与 `Retry-After: 20`。实采和回补都只发送一次，保留上游不可用和 29.5 秒退避截止，请求诊断另有 `retrySkippedReason=window_expired`。既有迟到 503 在预算可用时的重试用例通过。 |
| Spec P2 · 跨生效点沿用 | `TestWeekendCloseCarryRetainsNewFailure` 在隔离库核对旧收盘价仍提供 200 USD 可用金额，来源为沿用，保留本轮超时与尝试时刻、原行情时间和有效截止，到截止后缺价。正式 `independent-valuation.browser.mjs` 在 1440 和 390 px 核对沿用提示、超时原因及有效截止。 |
| Spec P3 · 刷新价格轮次 | `TestRefreshReportsOnlyPersistedWorkspacePriceRound` 在隔离库核对新钱包批次尚无价格任务及跨刻钟复用时，钱包保留原 `targetAt`，价格时点为空。实际价格任务出现后，附上独立的 `priceTargetAt`。价格表短时不可读时，辅助读取受 100 毫秒截止约束，仍返回钱包 HTTP 202 及空价格时点。任务数组结构保持兼容。 |

- Go 1.25.7、PostgreSQL 18.1 与 `TZ=Asia/Shanghai` 下执行 `mise x go@1.25.7 -- go test -p 1 -race -count=1 -json ./...`，通过 22 个包及 1,098 项（含子用例）。同一实例的独立空库在 `TZ=UTC` 下通过 22 项，涵盖 23:45 回补、实采晚到读回、估值截止、重启读回与旧价沿用。
- 停止全量测试实例后，以 `require_escalated` 串行通过三个自启迁移用例，覆盖从 024 升级、047 保留旧观察和拒绝并发迁移。随后启动独立实例执行本地合成应用烟测，双币安账号各四钱包、混合 Binance / OKX 刷新、OKX 区域绑定与密钥轮换、Passkey 和 1440、768、390 px 视口通过。
- 全部 16 套正式 Chrome 浏览器、离线浏览器、18 项 Web 单测、Web lint、Prettier、正式与离线生产构建、`go vet ./...`、Go 格式、OpenAPI 3.1.0 与 251 个内部引用、Compose YAML 解析和 `git diff --check` 通过。
- 验收使用隔离 PostgreSQL、mock 行情和合成账号。数据库一次仅运行一个实例，使用独有 Unix socket 并禁用 TCP。应用与数据库已停止，验收前后 31 个 SysV 共享内存段 ID 一致。真实账户行情权限及夜盘待实测。
