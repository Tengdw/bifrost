# 04: 最新采集框架与持仓明细

**What to build:** 交付最新采集公共框架和持仓明细，支持按范围采集、查看同批结果及追查缺失原因。

**Blocked by:** [01 统一视觉体系、共享组件及导航框架](01-shared-shell.md)

**Status:** done

[07A 改版规格](../spec.md) · US-12、US-13、US-14、US-15、US-16、US-17、US-18、US-19、US-20

## 验收条件

- [x] 默认持仓明细，提供持仓、仓位、重放的标签导航和批次上下文。验证刷新、前进后退与能力限制，仓位和重放内容分别由 05、06 交付。
- [x] 按启用账号计算可采集钱包，切换后过滤失效选择。停用账号或无有效钱包不能发起采集，重新读取不触发新采集。
- [x] 重复采集复用在途任务，展示等待、执行、重试、失败诊断和结束后重读。未参与账号仅提示一次，旧观察单列且不计入本批。
- [x] 用 800 USD 现金加 2 股每股 100 USD 验证总额 1,000 USD。缺报价保留 2 股及 800 USD 小计，完整总额为「—」。区分未观察、已确认零值和失败。
- [x] 按钱包及类别切换分布、筛选同批持仓，展开检查价格证据、汇率、组成和观察时间。直接美股只计一次，OKX 交易账户按净权益展示，显隐覆盖旧观察及展开项。
- [x] 正式与离线入口复用展示组件，数据和操作隔离。用合成数据补充受影响的交互回归，对照 1440、1280、768、390px 原型，检查键盘、焦点和移动端可达性。

## 复现与验收

仅使用隔离合成数据。按[工程检查与交付](../spec.md#工程检查与交付)运行适用检查，完成前记录可执行命令、输入、预期与实际结果及证据位置。

### 复现命令与结果

在 04 worktree 根目录执行下列命令。沿用已准备好的两端依赖，浏览器命令使用本机 Chrome，可用 `CHROME_BIN` 指定。正式浏览器用例在 `http://bifrost.test/latest` 拦截同源 HTTP 请求，以符合前端契约的合成响应测试；离线浏览器用例用断网环境直接打开单文件构建。两者均不需要 API 服务、数据库、个人账号或密钥。

```sh
npm --prefix web run lint
npm --prefix web run format:check
npm --prefix web test
npm --prefix web run build
npm --prefix ui-preview run build
BIFROST_COLLECTION_SCREENSHOTS="$PWD/.bifrost/holdings-screenshots" node web/tests/latest-holdings.browser.mjs
npm --prefix web run test:browser:precision
npm --prefix web run test:browser:shell
npm --prefix web run test:browser:dashboard
node web/tests/dashboard-equity-range.browser.mjs
npm --prefix ui-preview run test:browser
```

- **US-12 至 US-14**：合成币安、OKX 与停用账号。仅有效账号和钱包可提交，切换账号剔除失效钱包，显式选择全部失效时禁止提交。重新读取只发 GET，立即采集发送选区 POST。模拟同批已在执行，显示复用、等待、请求、超时、下次重试和权限失败，任务结束后自动重读；刚跟踪的失败诊断即使本批快照未发布也保留。验证旧账号的慢响应不覆盖新选区。
- **US-15 至 US-20**：800 USD 现金加 2 股每股 100 USD 的美股，显示总额和小计 1,000.00 USD。缺价时数量仍为 2 股，完整总额为「—」，小计为 800.00 USD。确认空钱包显示零，未观察、尚无批次及 503 各有独立内容。核对钱包和类别、股票只占一行、50.00 USD 合成 OKX 交易账户净权益、展开时的时间、汇率、价格来源及余额组成。未参与账号只提示一次，旧观察单列，金额和数量遮蔽后仍可查看诊断。
- **导航**：默认持仓、仓位使用同一选区及批次。键盘进入、刷新、前进后退通过。readonly 显示重放标签，synthetic 不开放重放，snapshot 只开放持仓且直达受限标签不发送账号、采集或仓位请求。仓位内容沿用现有实现，重放面板与账号管理快捷联动分别由 06、08 接入。
- **工程检查**：正式 lint、格式检查、16 个单测及构建通过；既有精度、工作区壳层及新增持仓浏览器测试通过。看板跨页脚本的持仓段沿用原断言，按新明细控件和仓位标签操作。离线构建为单个 HTML，断网验证七页及既有交互通过。11 票负责更新整合冒烟脚本中持仓内嵌仓位和旧分布表的定位。

### 四档截图

- 基准为 `../baseline/holdings-{1440,1280,768,390}.png`；正式截图在 `.bifrost/holdings-screenshots/`，离线截图在 `ui-preview/screenshots/`。正式截图使用 1,000 USD 合成用例，另有缺价、无批次、重试、失败和展开证据。全页截图临时将置顶导航按普通文档流绘制，避免拼接重复；导航交互单独验证。
- 1440 px 和 1280 px 对照标题、左右留白、筛选条、标签、两组双栏、图例和表格对齐。768 px 验证筛选折行和双栏改为单栏。390 px 验证控件、标签、估值及卡片顺序，Tab 可聚焦明细表，窄表格在容器内横向滚动。四档均无页面级横向滚动。
- 正式页按账号展示钱包完整性，并保留双筛选、明细展开、时间秒数及完整权益占比。缺价时完整权益占比留空，离线示例按已估值小计标注示例占比。

### 05、06 接入点

- `web/src/features/holdings/CollectionLayout.tsx` 提供 `CollectionLayout`、`CollectionToolbar`、`CollectionChip` 和可聚焦滚动的 `CollectionTable`。正式和离线入口都在该布局中提供各自的标签链接、内容和事件。05 可沿用 `Latest` 传给 `Positions` 的账号、批次和覆盖信息。
- 06 在 `Workspace` 的 readonly 重放分支为 `Latest.replay` 传入正式面板，可从现有 `items`、`selected`、`onUnauthorized` 和 `location` 取上下文。该内容可独立于最新批次的加载或缺失状态显示。离线入口仍从预览传入其本地重放控件。
