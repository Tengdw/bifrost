# 07A 全量验收报告

[系统规格](../../../spec/SPEC.md) · [07A 改版规格](../spec.md) · [11 票](../issues/11-integration-review.md)

## 复现

在 `codex/web-ui-redesign-07a` 的集成工作区执行下列命令。脚本使用已有的两端 Node 依赖、Chrome、Go 1.25.7、预缓存 Go 模块及 PostgreSQL 18。Chrome 与本机回环服务需要在允许启动浏览器和访问回环的环境执行。本机已有工具默认从 `/private/tmp/bifrost-113e-07a/tools` 读取，其他环境可覆盖 `TOOLS`、`PGBIN`、`BIFROST_GO_BIN_DIR`、`CHROME_BIN`、`GOCACHE` 和 `GOMODCACHE`。如需更换主机目录，可指定 `BASELINE_DIR` 和 `EVIDENCE_DIR`。临时服务端口默认 18775。

```sh
cd /Users/tengdw/.codex/worktrees/113e/bifrost
bash .scratch/web-ui-redesign/acceptance/verify.sh
```

一次运行包含 Web lint、格式检查、单元测试及构建，离线构建及断网回归，正式产物隔离，全量 `web/tests/*.browser.mjs`，以及正式工作区 smoke。脚本校验冻结基准 SHA-256，每次生成独立运行目录，保存版本、各项退出码、日志和截图。全部自动化通过后生成[设计对照页](file:///private/tmp/bifrost-113e-07a/evidence/index.html)，可直接打开并切换七页和四档宽度。对照页提供正式、冻结原型和当前离线构建三套截图，冻结基准取自 01 票的 `e635bbc1377c82ba493a31c4ed42a90f01742f9f`。

- 正式页面测试使用 `web/dist`。测试以回环服务或 Playwright 同源请求替换注入合成 HTTP 响应，验证 readonly 特有能力、snapshot 限制、响应竞争和失败。Passkey 的成功注册使用 Chrome 虚拟认证器，异常由已确认的浏览器或 HTTP 边界注入。
- Go 流程使用 `BIFROST_PORT=18775 bash scripts/workspace-demo.sh verify-browser`。现有脚本初始化一次性 PostgreSQL 与临时演示管理员，以 `synthetic` 模式提供同源 API 和正式构建。浏览器使用合成交易所凭据，覆盖写入与读回、币安和 OKX、精度与真实 WebAuthn 服务流程。既有 smoke 少数竞争或失败分支使用脚本内的同源响应替换。服务、数据库和临时凭据退出时清理。
- 离线测试在浏览器断网环境打开 `file://` 下的单个 HTML，记录任何 HTTP 请求和运行错误。产物隔离检查扫描正式构建全部 JavaScript 分块，并验证离线构建仅含一个 HTML。
- 正式及离线入口共享看板摘要、分布、走势与月历，采集布局、持仓、仓位，重放表单与结果，账号展示、登录及登录安全面板。共享代码在 `web/src`，离线场景和模拟操作在 `ui-preview/src`。浏览器接口测试和产物检查验证两端加载各自的数据和操作。整个验收仅使用合成输入。

## US-01 至 US-49

下表保留初验对 49 条故事的测试映射，所列脚本均在最终全量验收中通过。浏览器名称对应运行目录下的日志文件名。带有 `workspace-smoke` 的条目另有同一行为的隔离 Go/PostgreSQL 复核。

| 故事 | 浏览器及请求证据 |
| --- | --- |
| US-01 | `dashboard-overview` 检查全部、单选与多选账号，主卡、分布、历史请求同步更新，迟到的旧选区响应被丢弃。 |
| US-02 | `dashboard` 核对总额、快照时间、采集进度、完整性、旧完整估值回退与无回退时按小计展示。`dashboard-overview` 核对观察时间和选区。 |
| US-03 | `dashboard-overview` 键盘展开账号明细，核对 990.00、10.00、确认零值、缺失份额及关闭焦点恢复。 |
| US-04 | `dashboard` 核对刷新及跨页保留显隐。`dashboard-overview`、`dashboard-performance-calendar`、`latest-holdings`、`positions`、`trade-replay` 核对环图、弹窗、旧观察、表格、重放、读屏内容及百分比/单价保留。 |
| US-05 | `dashboard` 核对走势指标和恢复选择。`dashboard-performance-calendar` 核对 7、30、90 天切换与同批请求参数。 |
| US-06 | `dashboard-equity-range` 校验权益折线缺口、真实零值与统计范围变化。`dashboard-performance-calendar` 核对范围变化使区间留空，稳定范围跨缺日仍保留区间值与每日可比数据。 |
| US-07 | `dashboard-overview` 键盘切换按标的和按钱包，检查图例内容与主卡总额一致。`dashboard` 复核部分估值口径。 |
| US-08 | `dashboard-overview` 确认 1.00% 的 ETH 单列，小于 1% 的 BNB 展开「其他」后可见。Node 单测覆盖精确阈值。 |
| US-09 | `dashboard`、`dashboard-performance-calendar` 核对北京时间切月、金额和收益率切换及显隐后的百分比。 |
| US-10 | `dashboard` 核对期初、期末、净流入「—」与估算披露。`dashboard-performance-calendar` 核对跨月相邻日、当前批次、关闭后焦点回归和非正期初。 |
| US-11 | `dashboard`、`dashboard-performance-calendar` 核对走势、日历、今日明细和摘要的异常。重试只重新读取失败区域，其他区域保持可用。 |
| US-12 | `latest-holdings` 选择币安、OKX 和停用账号，校验钱包随范围生效，无有效钱包时禁用采集。`workspace-smoke` 复核混选。 |
| US-13 | `latest-holdings` 记录重新读取只发 GET、立即采集发选区 POST，验证读写分开。`workspace-smoke` 复核正式派发后的读回。 |
| US-14 | `latest-holdings`、`dashboard` 验证等待、请求、复用、重试、失败与结束后自动重读，并检查任务换批与诊断保留。`workspace-smoke` 复核真实完成。 |
| US-15 | `latest-holdings` 检查 800 USD + 2 股 × 100 USD 得 1,000 USD。缺价仍见 2 股、800 USD 小计和「—」完整总额。 |
| US-16 | `latest-holdings`、`dashboard` 验证确认空仓为零、未采集一次、读取失败单独反馈及逐账号钱包覆盖。 |
| US-17 | `latest-holdings` 检查钱包和类别分布，直接美股计入资金钱包一次且类别单列，OKX 交易账户按净权益。 |
| US-18 | `latest-holdings` 核对钱包和美股类别组合筛选，重读后保持选择。 |
| US-19 | `latest-holdings` 展开 2 股样例，核对北京时间、100.00 USD 价格、报价来源、美元汇率及余额组成。`display-precision` 回归显示精度。 |
| US-20 | `latest-holdings`、`dashboard` 核对旧观察 123.45 单列、未计入 800 USD 小计，保留旧观察与本次采集失败原因。 |
| US-21 | `positions`、`latest-holdings` 核对持仓与仓位导航切换、刷新和历史记录，同账号批次参数及零额外采集 POST。 |
| US-22 | `positions` 核对合约、账号、多仓/空仓/净仓、账户及保证金模式、数量和精度。`display-precision` 回归 OKX 张数与品种精度。 |
| US-23 | `positions` 核对保证金币、未实现盈亏和名义价值。含名义值的夹具仍为 1,050.00 USD 资产总额，隐私偏好遮蔽敏感读数。 |
| US-24 | `positions` 验证确认无仓、明细不完整、未观察、加载、读取失败及重试只读取原批次，同时拒绝旧响应。 |
| US-25 | `trade-replay` 对多选、OKX、无能力、无可用账号、synthetic、snapshot 检查解释或受限界面和零重放请求。 |
| US-26 | `trade-replay` 分别提交现货和 U 本位合约条件，资产目录失败仍可直接输入。 |
| US-27 | `trade-replay` 核对请求使用 BTCUSDT 和指定仓位方向，现货请求不含方向。 |
| US-28 | `trade-replay` 验证北京时间至 UTC 的边界、90 天允许、91 天、倒序和无效日期均拦截。 |
| US-29 | `trade-replay` 核对起点、终点、已解释 +0.05 与待核对 -0.001。精度和遮蔽断言保留。 |
| US-30 | `trade-replay` 检查 0.1 委托与 0.05 成交、3.00 USDT 手续费、订单状态和成交后持仓，只有成交解释变化。 |
| US-31 | `trade-replay` 核对北京时间观察时刻、记录起止、覆盖不完整、未覆盖、无成交、超量及失败。 |
| US-32 | `account-replay` 由账号行带入对应账号，校验刷新、前进后退、原生新标签页、返回焦点、账号选择隔离和慢响应。 |
| US-33 | `accounts` 核对币安、OKX、账号状态、列表加载、失败重试和空列表。`workspace-smoke` 核对正式绑定写入及读回。 |
| US-34 | `accounts` 分开注入账号和交易所列表响应与错误，核对动态交易所、字段和支持的采集范围。 |
| US-35 | `accounts` 验证地区、Passphrase、权限不足、提交去重、绑定成功和表单清空。`workspace-smoke` 复核正式币安和 OKX 绑定。 |
| US-36 | `accounts` 用回车及失焦保存，检查 PATCH、失败回退和 Escape 取消。 |
| US-37 | `accounts` 验证地区继承、身份冲突和成功后清理。`workspace-smoke` 复核 OKX 地区绑定及轮换。 |
| US-38 | `accounts` 取消时无 PATCH，确认后保留停用行、历史提示且刷新延续。`latest-holdings` 明确停用账号不能发起采集。 |
| US-39 | `accounts`、`account-replay` 验证支持的账号行有「持仓变动」，无能力的账号及非 readonly 模式不触发重放。 |
| US-40 | `login-security` 核对 Passkey 列表、加载、空列表、503 重试及 401 失效。 |
| US-41 | `login-security` 校验北京时间显示到秒、尚未使用。`workspace-smoke` 校验最近使用时间在重新加载后保留。 |
| US-42 | `login-security` 用虚拟认证器校验注册请求及去重，覆盖重复、上限、重新认证与过期。`workspace-smoke` 实际注册并写入数据库。 |
| US-43 | `login-security` 验证 Escape 和取消无 DELETE，错误留在确认框，成功只删指定行及焦点恢复。`workspace-smoke` 验证正式移除。 |
| US-44 | `login-security`、`shared-shell` 验证退出、后退、刷新、直达及晚到的受保护响应，保持登录态入口且不展示旧资产。 |
| US-45 | `login` 检查默认 Passkey 入口。`workspace-smoke` 用已注册的虚拟认证器成功登录并在删除后收到 401。 |
| US-46 | `login` 键盘双向切换，验证可见焦点、正式空白输入、无 WebAuthn 时的密码表单。 |
| US-47 | `login` 检查验证进度、在途禁用及同一事件内重复提交只发一个 POST。 |
| US-48 | `login` 验证取消、不支持、选项服务异常及密码 401、429、503 的提示与可用重试。 |
| US-49 | `login`、`shared-shell` 验证未授权只探测能力、登录后能力失败可重读、原始路径及三种工作区路由裁剪。`workspace-smoke` 验证密码与 Passkey 的真实认证路径。 |

## 最终验收

2026-12-12 19:23（北京时间）在集成工作区 `/Users/tengdw/.codex/worktrees/113e/bifrost` 执行全量脚本，源码 HEAD 与集成分支均为 `b978f0d609950f08015c5b1a07bfc2cfa5571d77`。环境为 Node 24.14.0、npm 11.9.0、Go 1.25.7（darwin/arm64）、PostgreSQL 18.7 和 Chrome 158.0.8127.108。

证据目录为 `/private/tmp/bifrost-113e-07a/evidence/run-20261212-192330-aV1Ym4/`。`environment.txt` 记录版本，`checks.tsv` 记录 23 项退出码均为 0。28 张冻结图哈希、Web lint 和格式、16 项单测、两端生产构建和产物隔离、13 个正式浏览器脚本、隔离 Go/PostgreSQL smoke、离线断网和对照页生成均通过。正式构建仍有 Vite 大分块提示，退出码为 0。

对照页及截图另存于集成工作区 `.bifrost/07a/index.html` 和 `.bifrost/07a/screenshots/`，同目录保留对照页引用的运行证据。正式构建展示以合成数据提供本地只读访问，已验证首页 GET 返回 200，写入请求返回 405。 [本地展示](http://127.0.0.1:5189/)

## 实施方初验记录

2026-12-12 初验源码 `aaaa01a2efbe0eb819d4e9c7d7e00b9c4e20348c`，对应布局修复后的集成分支。初验提交 `f80056f` 添加验收脚本和文档。使用 Chrome 158.0.8127.108、Node 26.8.1、npm 11.19.0、Go 1.25.7 和 PostgreSQL 18.7。证据目录为 `/private/tmp/bifrost-113e-07a/evidence/run-20261212-183717-CtFJzJ`。

| 检查 | 结果 |
| --- | --- |
| 冻结基准 | 28 张 SHA-256 全部匹配，原型源见 01 票。 |
| 工程检查 | 正式 ESLint、Prettier、16 项 Node 测试、两端生产构建均通过。 |
| 正式契约浏览器 | 13 个脚本全部通过，包括 09 登录、04 持仓、既有看板、显示精度和权益区间，以及新增页面和导航用例。readonly、synthetic 和 snapshot 权限均在请求边界核对。 |
| 正式服务 | `workspace-smoke.log` 记录 Go + PostgreSQL 流程通过。两个币安账号和四钱包、最新批与日终、今日固定批次、旧观察、OKX 地区与凭据轮换、跨交易所采集、Passkey 注册、登录、重新加载、移除和退出均通过。临时工作目录已清理。 |
| 两端隔离 | `build-isolation.log` 验证离线产物仅有单个 HTML，正式分块缺少离线模拟文案。离线七页四档和导航、场景、弹窗通过，未发出 HTTP 请求。 |
| 设计对照入口 | 28 张正式基础图、28 张冻结基准与 28 张当前离线图。另链接 40 项关键截图，包括加载、空数据、价格缺失、缺流水、失败、确认弹窗和认证异常。Chrome 断网直接打开并逐档切换，链接检查通过，见 `gallery-browser.log`。 |

如需在浏览器手动操作正式合成工作区，可从集成工作区用以下命令临时启动。账号为 `demo`，随机密码从启动输出指向的临时文件读取。用 Ctrl+C 结束。 [临时合成工作区](http://localhost:18775)

```sh
cd /Users/tengdw/.codex/worktrees/113e/bifrost
TOOLS=/private/tmp/bifrost-113e-07a/tools
export PGBIN="$TOOLS/postgres18/native/bin" PATH="$HOME/.local/share/mise/installs/go/1.25.7/bin:$PATH"
export GOCACHE="$TOOLS/go-cache" GOMODCACHE="$TOOLS/go-mod" GOPROXY=off GOTOOLCHAIN=local
BIFROST_PORT=18775 BIFROST_PUBLIC_ORIGIN=http://localhost:18775 bash scripts/workspace-demo.sh
```

## 七页四档视觉核对

逐档将正式图与同宽冻结原型并排核对。七页采用相同的浅灰背景、白色卡片和导航、蓝色主操作与细边框。资产和表格保留等宽数字及相应的金额对齐，错误和状态有可读文字。下表记录影响布局、文字或操作的差异，详情可打开对照页中的原尺寸图和异常图。

| 页面 | 1440px | 1280px | 768px | 390px |
| --- | --- | --- | --- | --- |
| 资产分析 | 走势和分布并排，月历铺满下方。图例色板、金额列、圆环、卡片间距对齐。 | 双栏维持，今日金额与 USD 在同一行。 | 走势、分布、月历纵排，筛选与卡片均能操作。 | 账号筛选与标题同排，环图和七列月历在单栏内，日期弹窗的相邻日和关闭按钮可达。 |
| 持仓明细 | 两组双栏、环图及同批明细表，成功采集折叠为一行，点击可查看详情。 | 页面继续双栏，完整展示钱包小计与右对齐金额。 | 采集操作另起一行，采集、估值和分布卡片重排。 | 账号和钱包各占一行，读取与采集并排，估值单栏。明细宽列通过容器横向滚动访问。 |
| 合约仓位 | 采集控件及标签沿用，同批表格含数量、保证金币、盈亏和名义价值。 | 九列表头和方向选择可达，金额列右对齐。 | 表格可在容器内滚动，页面级宽度稳定。 | 方向筛选换行，键盘聚焦表格后可滚动到末列，已截图核对正负色、零值和未知值。 |
| 交易重放 | 查询条、四项核对和时间线顺序与基准一致。 | 保持紧凑表单和完整时间线，日期选择及查询按钮可达。 | 日期和查询按钮换行，四项核对卡仍同排，时间线可滚动。 | 钱包、资产和日期两列，查询按钮整行，四项核对重排为两列，订单表只在容器内滚动。 |
| 账号管理 | 标题、绑定按钮和五列表格对齐，正式别名可编辑。 | 卡片和表格位置一致，快捷操作有可见焦点。 | 五列可读，绑定和快捷跳转可达。 | 交易所账号在容器内横向滚动。390×600 下核对绑定、轮换和停用确认均有可达的取消和提交。 |
| 登录安全 | Passkey 与当前会话两个卡片，添加、移除和退出的层级与基准一致。 | 表格与卡片完整，日期列显示到秒。 | 时间列可读，移除与退出仍在原卡片。 | 添加按钮另起一行，横向滚动访问表格操作，移除确认与取消可达。 |
| 登录 | 居中白卡片及蓝色主按钮，Passkey 优先。 | 两种认证视图都保持纵横居中。 | 表单、切换及键盘焦点可达。 | 卡片宽 342px，先选认证方式，密码表单的输入和按钮高度为 44px。 |

正式顶栏依能力裁剪，去掉离线场景开关。资产分析新增正式多选、观察时间、覆盖和估算说明，净流入为「—」，合成样本决定曲线和图例占比。采集页正式内容区在窄屏的左右留白比冻结原型各多约 13px，保留逐账号诊断、两项持仓筛选和股票观察证据。首批全部成功默认折叠，历史重试和部分诊断仍可直接查看。仓位正式表格保留精度和无仓覆盖，重放保留正式观察证据。账号管理保留动态凭据和别名编辑，登录安全接口只提供通用 Passkey 名称与会话状态，正式登录将两种认证分成独立视图。与冻结样图的文本和高度差异来自上述行为及不同合成数据。

账号管理 1280px 的账号专项全页截图曾把置顶导航拼接到图尾。正式基础图选用同一次正式构建的账号联动测试截图，截图时将导航放进正常文档流，原有导航与焦点断言继续执行。正式宽度验收没有发现页面级横向溢出，宽表横向滚动在各自容器内。

## 独立审查

两条独立审查均以 `e635bbc` 为基准、`aaaa01a` 为初审候选，最终复核候选为 `b978f0d`。

### Standards

初审至复审核对账号选区在不同页面和请求状态下的传递、失效链接的采集与轮询范围、仓位 401 和读取竞态。`1a27e98` 复审确认 P0/P1 均为零。合入 `a4ac601` 和 `b978f0d` 后，最终独立复核无未解决 P0/P1。相关回归见最终运行的 `account-replay.log`、`latest-holdings.log`、`positions.log` 和 `dashboard-performance-calendar.log`。

### Spec

初审至复审核对账号多选与标签切换、采集范围、固定批次的今日读数、降级区间及金额显隐。`1a27e98` 复审确认 P0/P1 均为零。合入 `a4ac601` 和 `b978f0d` 后，最终独立复核无未解决 P0/P1。相关回归见最终运行的 `dashboard-overview.log`、`dashboard-performance-calendar.log` 和 `dashboard.log`。

| 版本 | 修复与复审记录 |
| --- | --- |
| `763dc5f` | 修复账号多选关闭后无法重开、失效的重放入口扩大采集范围、总览读取失败时今日读数跨批，以及隐藏金额后恢复走势指标的问题。 |
| `dd94712` → `1a27e98` | 合并 `763dc5f` 后复审，修复标签切换丢失选区并扩大读取范围、降级时区间错位，以及今日读取失败时的弹窗反馈。 |
| `a4ac601` | 修复余下 P2，约束失效链接下的采集轮询范围，统一仓位读取遇到 401 时的会话失效处理，并保留日历与今日请求组合故障下的弹窗反馈及重试。 |
| `b978f0d` | 修复账号列表仍在读取或延迟返回 503 时可误开今日格的问题。账号列表重试成功后恢复今日明细。 |

复核真实 Chrome 日志后，撤销对 `web/tests/dashboard-performance-calendar.browser.mjs` 第 640 行 `todayButton.waitFor()` 的疑问。最终运行的 `dashboard-performance-calendar.log` 记录账号列表等待和读取失败时禁用今日格、重试成功后恢复明细，该脚本在 `checks.tsv` 中退出码为 0。[11 票](../issues/11-integration-review.md)已完成。
