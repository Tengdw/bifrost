# 02: 资产分析总览与资产分布

**What to build:** 让用户筛选账号，核对总额、账号明细、观察时间与资产分布，并控制金额的可见性。

**Blocked by:** [01 统一视觉体系、共享组件及导航框架](01-shared-shell.md)

**Status:** done

[07A 改版规格](../spec.md) · US-01、US-02、US-03、US-04、US-07、US-08

## 验收条件

- [x] 全部、单选及多选账号切换后主卡、账号明细和分布来源一致，快速切换不会被较早响应覆盖。
- [x] 本批不完整时按账号回退至符合范围的最近完整快照，标明时间、来源和进度。无完整快照的账号仍列出，可观察部分只计入小计，零值与未知分开。
- [x] 默认按标的汇总，按钱包切换不改变资产归属。占比低于 1% 的标的可从「其他」展开，验证 1% 边界和空数据。
- [x] 显隐偏好跨页及刷新后保留，隐藏时明细、环图提示与读屏文本不泄露金额，保留占比和缺失状态。
- [x] 正式与离线入口复用展示组件，数据和操作隔离。用合成数据补充受影响的交互回归，对照 1440、1280、768、390px 原型，检查键盘、焦点和移动端可达性。

## 复现与验收

仅使用隔离合成数据。按[工程检查与交付](../spec.md#工程检查与交付)运行适用检查，完成前记录可执行命令、输入、预期与实际结果及证据位置。

### 复现命令与结果

在 02 工作树执行以下命令。正式浏览器用例按现有契约拦截请求，离线用例打开构建后的单 HTML。使用本机 Chrome，可用 `CHROME_BIN` 指定路径。

```sh
npm --prefix web run lint
npm --prefix web run format:check
npm --prefix web test
npm --prefix web run build
npm --prefix ui-preview run build
BIFROST_OVERVIEW_SCREENSHOTS="$PWD/.bifrost/overview" node web/tests/dashboard-overview.browser.mjs
npm --prefix web run test:browser:dashboard
npm --prefix web run test:browser:precision
node web/tests/dashboard-equity-range.browser.mjs
npm --prefix web run test:browser:shell
npm --prefix ui-preview run test:browser
BIFROST_PORT=18742 bash scripts/workspace-demo.sh verify-browser
```

- lint、格式、16 个单测和两端构建通过。正式工作区冒烟使用本机 PostgreSQL 17.6、Go 1.25.7 和临时回环服务的 `synthetic` 模式。未配置在 PATH 的 PostgreSQL 可用 `PGBIN` 指定二进制目录。临时数据库和认证输入由脚本清理。
- 新脚本用 990 USD 现货、10 USD 资金和一个已确认空仓的合成账号验证全选、混选和单选。勾选币安与 OKX 后，主卡和两条明细与按钱包分布吻合，三条历史请求带相同账号 ID 及固定批次。扣住旧单选响应后切到另一个账号，旧请求被取消，新主卡、分布和明细保留。恰好 1% 的 ETH 单列，0.90% 的 BNB 归入「其他」。空仓钱包显示 `0.00`，无匹配观察的资金钱包显示「—」。
- 新脚本同时检查键盘切换标的和钱包的可见焦点、账号弹窗的 Escape 关闭与焦点恢复、隐藏时环图提示与读屏快照，以及重载后的偏好。已有看板回归继续覆盖跨页显隐、空快照、回退来源与时间、更新进度、部分估值及失败重试。
- 原型基准见 `../baseline/dashboard-{1440,1280,768,390}.png`，校验和与 01 票记录一致。正式和离线对照见 `.bifrost/overview/{formal,preview}-{1440,1280,768,390}.png`，移动端明细及隐藏状态见 `.bifrost/overview/formal-{dialog,hidden-dialog}-390.png`。1440/1280 双栏、768/390 卡片纵排，页面无横向溢出。正式布局保留观察时点、估值口径、独立的多选入口及业务提示，离线保留示例场景按钮和合成资金流。

## Comments

### 03 票交接

- `Dashboard.tsx` 的收益走势段在左列主卡下方，日历和日期详情仍由各入口原有组件实现。03 可从 `Dashboard.tsx` 及 `ui-preview/src/Overview.tsx` 中提取走势、日历和日详情的共用视图，保留现有数据、口径、键盘和隐私断言。正式移动端现有日历金额换行与原型的样式差异由 03 一并核对。
- `DashboardPage.tsx` 保留请求、终止控制、同批次和覆盖处理。账号条件支持原有全部、交易所组、单个账号及显式 ID 列表。03 的独立状态和重试可继续从这里接入。共享 `OverviewSummary` 的今日指标内容由入口传入，分布中的账号明细已经共享。
- 02 已移除 Dashboard 内嵌 Masthead 和品牌资源，由工作区 TopBar 提供导航。入口公共文件中的兼容参数与旧页眉隐藏规则可由集成方一并清理。
