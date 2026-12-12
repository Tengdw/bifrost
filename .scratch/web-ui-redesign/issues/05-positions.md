# 05: 合约仓位

**What to build:** 让用户在最新采集中切换到同批合约仓位，核对敞口与盈亏。

**Blocked by:** [04 最新采集框架与持仓明细](04-latest-holdings.md)

**Status:** done

[07A 改版规格](../spec.md) · US-21、US-22、US-23、US-24

## 验收条件

- [x] 来回切换标签保留账号范围和批次，不触发新采集。
- [x] 展示账号、合约、多空或净仓方向、账户及保证金模式、数量、保证金币、未实现盈亏与名义价值。名义价值不进入权益。
- [x] 分别验证确认无仓位、明细不完整、未观察及读取失败，不能把未知呈现为零。
- [x] 隐藏数量、盈亏与名义价值，保持精度及缺失标识。窄屏可在表格内访问所有列。
- [x] 正式与离线入口复用展示组件，数据和操作隔离。用合成数据补充受影响的交互回归，对照 1440、1280、768、390px 原型，检查键盘、焦点和移动端可达性。

## 复现与验收

仅使用隔离合成数据。按[工程检查与交付](../spec.md#工程检查与交付)运行适用检查，完成前记录可执行命令、输入、预期与实际结果及证据位置。

### 命令和前置条件

在 `/private/tmp/bifrost-113e-07a/05` 工作树根目录执行。依赖已准备，浏览器脚本使用本机 Chrome，可用 `CHROME_BIN` 指定。正式用例拦截 `http://bifrost.test` 的同源请求并返回合成响应，离线用例断网打开 `ui-preview/dist/index.html`。无需数据库、真实服务、交易所凭据或个人账号。

```sh
npm --prefix web run lint
npm --prefix web run format:check
npm --prefix web test
npm --prefix web run build
npm --prefix ui-preview run build
BIFROST_POSITIONS_SCREENSHOTS="$PWD/.bifrost/positions-screenshots" node web/tests/positions.browser.mjs
node web/tests/latest-holdings.browser.mjs
npm --prefix web run test:browser:dashboard
npm --prefix web run test:browser:precision
npm --prefix web run test:browser:shell
node web/tests/dashboard-equity-range.browser.mjs
npm --prefix ui-preview run test:browser
```

### 合成输入与验收结果

- **US-21**：选中合成币安账号，通过键盘在持仓和仓位间切换，再用浏览器历史返回。观察时间相同，每个仓位请求都带原账号 ID 与原批次 ID，切换不重读总览或发起采集。方向筛选仅改变当页行数和行内容。两页仓位响应合并后，分页请求仍携带同一批次。切换到合成 OKX 账号后，晚到的币安响应未覆盖结果。
- **US-22、US-23**：合成币安 `LONG`、`SHORT`、`BOTH` 分别展示为多仓、空仓、净仓，合成 OKX `net` 保留净仓与张数。逐仓、全仓与缺失分别可见。币安输入 `0.012345` 显示 `0.0123`，OKX 输入 `-12.345` 显示 `-12.3 张`，名义价值 `1210.75` 显示 `1,210.75 USD`。切回持仓仍显示 `1,050.00 USD` 权益。启用隐藏后，数量、已知盈亏、已知名义价值和诊断中的数量从页面及可访问文本遮蔽，未知保留「—」，恢复后精度一致。
- **US-24**：验证确认空仓、返回部分仓位、未观察、账号本批未采集、读取等待及 HTTP 503。部分覆盖仍显示可用仓位。未提供观察时间与原因时显示未观察。503 可沿同一账号和原批次重试，焦点返回仓位标题。390px 下空仓和未确认状态直接显示在卡片内，Tab 可访问方向筛选及宽表，左右键可滚到名义价值列，页面无横向滚动。
- **构建与回归**：正式 lint、格式检查、16 个单测、两端构建及上述浏览器脚本通过。离线构建为单文件，断网访问与筛选通过。正式产物查无本票离线场景文案与测试数据。04 票记录的整合冒烟脚本旧定位与真实 synthetic 服务验收由 11 处理，本次使用合成 HTTP 响应验收。
- **视觉证据**：冻结版本 `e635bbc1377c82ba493a31c4ed42a90f01742f9f` 的 `../baseline/positions-{1440,1280,768,390}.png`，与 `.bifrost/positions-screenshots/` 中的 `web-positions-*`、`preview-positions-*` 对照。两个 `comparison-*.png` 汇总四档。1440px、1280px 均保留卡片标题、方向筛选、完整表头和右对齐金额。768px 同批筛选换行，390px 表格在卡片内滚动且可达最后一列。正式样例多一个净仓，保留真实接口模式代码、数量单位、观察时间的秒数及未返回项的缺失标志。异常截图涵盖加载、空仓、部分覆盖、未观察、读取失败和显隐。
