# 06: 交易重放

**What to build:** 在最新采集直接查询单账号的现货或 U 本位合约变动，核对订单、成交与持仓差额。

**Blocked by:** [04 最新采集框架与持仓明细](04-latest-holdings.md)

**Status:** done

[07A 改版规格](../spec.md) · US-25、US-26、US-27、US-28、US-29、US-30、US-31

## 验收条件

- [x] 仅 readonly 且单个账号具备重放能力时可查询。多选、无支持能力或 OKX 未接入时说明原因且不发请求。使用契约一致的隔离响应测试。
- [x] 支持资产、合约交易对及方向，资产目录失败仍可手输。按北京日期验证连续 90 天可查、91 天及无效区间被拦截。
- [x] 展示起点、终点、已解释变化及待核对差额。保留订单状态、成交、手续费与时间线，只有成交按原规则影响持仓，金额和数量遵守显隐及精度规则。
- [x] 区分未覆盖、部分覆盖、无成交、记录过多及失败，展示观察时间和记录范围。切换查询不会显示过期结果，保留原账号管理入口直至 08 联动完成。
- [x] 正式与离线入口复用展示组件，数据和操作隔离。用合成数据补充受影响的交互回归，对照 1440、1280、768、390px 原型，检查键盘、焦点和移动端可达性。

## 复现与验收

仅使用隔离合成数据。按[工程检查与交付](../spec.md#工程检查与交付)运行适用检查，完成前记录可执行命令、输入、预期与实际结果及证据位置。

### 验收命令

Chrome 使用本地安装，必要时通过 `CHROME_BIN` 指定可执行文件。下列命令从本票 worktree 执行，使用已有依赖。Chrome 拦截正式入口的同源请求，按现有契约返回合成数据。

```sh
cd /private/tmp/bifrost-113e-07a/06
npm --prefix web run lint
npm --prefix web run format:check
npm --prefix web test
npm --prefix web run build
npm --prefix ui-preview run build

BIFROST_REPLAY_SCREENSHOTS=.bifrost/replay-06/screenshots \
  BIFROST_REPLAY_REFERENCE=.bifrost/replay-06/reference/ui-preview/dist/index.html \
  node web/tests/trade-replay.browser.mjs
node web/tests/latest-holdings.browser.mjs
node web/tests/accounts.browser.mjs
npm --prefix web run test:browser:precision
npm --prefix ui-preview run test:browser
```

对照用的基准为开工时已确认的 `fc9f65d` 离线原型。省略 `BIFROST_REPLAY_REFERENCE` 时仍可运行正式和离线回归。需要重建基准时先执行以下命令，再运行上面的浏览器脚本。

```sh
cd /private/tmp/bifrost-113e-07a/06
mkdir -p .bifrost/replay-06/reference
git archive fc9f65d web ui-preview | tar -x -C .bifrost/replay-06/reference
ln -sfn "$PWD/web/node_modules" .bifrost/replay-06/reference/web/node_modules
ln -sfn "$PWD/ui-preview/node_modules" .bifrost/replay-06/reference/ui-preview/node_modules
npm --prefix .bifrost/replay-06/reference/ui-preview run build
```

### 验收结果

- **US-25**：合成币安账号带重放能力时可查询。多选、未选择、未知账号、未接入的币安账号及 OKX 均给出原因，且无重放请求。snapshot、synthetic 直达重放地址回到持仓标签，无重放请求。
- **US-26 至 US-28**：现货查询省略仓位方向，合约查询带 `SHORT`，目录失败仍能手输。北京时间 2026-01-01 至 2026-03-31 共 90 天，实际传送 `[2026-01-01T00:00:00+08:00, 2026-04-01T00:00:00+08:00)`。91 天、倒置及空日期均拦截，包含当天时截止于查询时刻。
- **US-29 至 US-31**：合成起点 1 BTC、终点 1.049 BTC。委托 0.1 BTC 留在订单行，成交 0.05 BTC 后推算持仓 1.05 BTC，待核对差额 −0.001 BTC。成交时间、订单状态、3.00 USDT 手续费及观察时刻均可见。隐藏时诊断与成交价保留，持仓、数量和手续费遮蔽。确认零值可见，缺少观察时对应值留空。覆盖不完整、未覆盖、无成交、记录过多、加载和失败各有独立反馈。测试验证重试、查询中重复提交、晚到响应和 401 回登录。
- **工程检查**：正式 lint、格式、16 个单测及构建通过。新增重放浏览器脚本和既有持仓、账号管理旧入口、精度、离线预览回归通过。离线单文件在断网模式运行，正式产物无本票的离线样本和模拟提示。readonly 验收使用契约一致的合成响应。整站隔离服务冒烟及独立评审由 11 票验收。
- **四档截图**：查看 `.bifrost/replay-06/screenshots/compare-{1440,1280,768,390}.png`，顺序为冻结原型、改版离线页、正式页。1440 和 1280 保持四列摘要及完整表头，768 查询项换行，390 单列卡片、双列摘要和整行提交按钮。四档页面均无横向溢出，窄表通过键盘或触控在容器内滚动。正式页保留覆盖状态、分开的起止观察时间、交易所精度和额外的订单状态行。两端使用原生日期控件，日期外观随浏览器区域设置变化。另有 `formal-{loading,partial,uncovered,no-fills,error}.png`。

### 集成复核

合入 05 时只处理了离线 `Collection.tsx` 的导入冲突。仓位专项脚本 `node web/tests/positions.browser.mjs` 在 390 px 测得页面宽度 427 px。以 `eeb1fba` 在本 worktree 内构建独立副本后，同一脚本在第 398 行复现相同结果，日志为 `.bifrost/replay-06/integration-positions.log`。06 的重放四档宽度检查通过，仓位溢出仍属集成验收项。

### 给 08 票的接口

账号行可链接至 `/latest?tab=replay&accountId=<账号 UUID>`。此参数只在 readonly 的重放标签上应用，已知账号显示在共享账号筛选中，具备能力才加载资产目录。链接预选仅作用于重放标签。用户手动修改选区时，地址移除 `accountId`，浏览器后退可回到原链接预选。原账号管理入口继续可用，返回原账号行及焦点由 08 联动。
