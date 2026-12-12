# 08: 账号管理与交易重放联动

**What to build:** 让用户从账号行进入对应账号的交易重放，查询后返回原操作位置。

**Blocked by:** [06 交易重放](06-trade-replay.md)、[07 账号管理](07-accounts.md)

**Status:** done

[07A 改版规格](../spec.md) · US-32、US-39

## 验收条件

- [x] 仅在工作区及账号均支持时提供快捷入口。点击「持仓变动」进入最新采集的交易重放并带入正确账号，无需重复选择。
- [x] 切换账号后不串用前一账号结果。验证刷新、浏览器前进后退、返回账号列表及焦点恢复，能力失效时不发无效查询。
- [x] 移除重复的旧重放展示实现，两个入口使用同一查询流程，直接进入最新采集仍可查询。
- [x] 正式与离线入口复用展示组件，数据和操作隔离。用合成数据补充受影响的交互回归，对照 1440、1280、768、390px 原型，检查键盘、焦点和移动端可达性。

## 复现与验收

仅使用隔离合成数据。按[工程检查与交付](../spec.md#工程检查与交付)运行适用检查，完成前记录可执行命令、输入、预期与实际结果及证据位置。

### 浏览器与请求复现

从 08 工作树根目录执行。使用已安装依赖及 Chrome，可通过 `CHROME_BIN` 指定浏览器。脚本以临时回环 HTTP 服务提供正式构建和合成契约响应，同时用断网浏览器打开离线单文件。

```sh
npm --prefix web run lint
npm --prefix web run format:check
npm --prefix web test
npm --prefix web run build
npm --prefix ui-preview run build
BIFROST_ACCOUNT_REPLAY_SCREENSHOTS=.bifrost/account-replay-08/screenshots node web/tests/account-replay.browser.mjs
node web/tests/accounts.browser.mjs
node web/tests/shared-shell.browser.mjs
node web/tests/trade-replay.browser.mjs
npm --prefix ui-preview run test:browser
```

- 合成工作区含两个支持账号和一个 OKX 账号。正式 readonly 模式只有前两行具有「持仓变动」链接，键盘 Enter 和鼠标可进入对应账号，原生中键可在新标签页打开备用账号。正式与离线快捷入口及返回链接复用展示组件。
- 刷新和历史前进恢复链接预选。浏览器后退、点击「返回账号管理」以及切换到备用账号后返回，均在账号加载后恢复主账号入口的焦点。账号能力撤回后入口消失，显式返回时焦点落在账号管理主区域。
- 合成时钟固定于 `2026-11-16T06:45:00Z`。主账号 BTC 期末为 1.049，备用账号 ETH 起止各为 7。校验请求中的账号、钱包、资产和时间边界。主账号查询延迟返回时，切换到备用账号清空前一账号表单与结果，慢响应释放后仍显示备用账号数据。直接从「最新采集」进入重放标签后选择账号，走同一查询。账号不支持、synthetic 和 snapshot 模式均未发起重放请求。
- 正式 lint、格式检查、16 项单测和两端构建通过。08 独立回归、账号、工作区导航、交易重放和离线浏览器回归通过。离线文件未发送 HTTP 请求，正式构建产物未检出离线示例文案。正式 readonly 行为基于隔离的契约响应验收，本票未运行连接 Go 和 PostgreSQL 的整栈冒烟。

### 四档视觉验收

冻结基准为 [01 票](01-shared-shell.md#基准与对照证据)所记录的 `e635bbc` 原型。校验基准 SHA256 后，对照 1440、1280、768、390px 的账号管理和交易重放。对照图为 `.bifrost/account-replay-08/screenshots/compare-{accounts,replay}-{1440,1280,768,390}.png`，从上到下为冻结原型、离线和正式页面。浏览器日志位于 `.bifrost/account-replay-08/`。

桌面保留账号五列、重放表单和四列摘要。768px 下重放筛选换行。390px 下表单和返回链接可触达，账号与订单宽表在容器内滚动，四档均无页面横向溢出。两端仅从账号快捷入口进入时显示「返回账号管理」。正式页面继续显示覆盖状态、实际观察时间和订单状态行，正式合成证据包含额外的备用账号。
