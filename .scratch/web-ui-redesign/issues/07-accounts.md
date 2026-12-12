# 07: 账号管理

**What to build:** 让管理员管理交易所只读账号，完成绑定、改名、凭据轮换和停用。

**Blocked by:** [01 统一视觉体系、共享组件及导航框架](01-shared-shell.md)

**Status:** done

[07A 改版规格](../spec.md) · US-33、US-34、US-35、US-36、US-37、US-38

## 验收条件

- [x] 展示账号、交易所和启用状态，区分空列表、加载、账号或交易所列表失败和重试。保留原有持仓变动入口供 08 联动。
- [x] 按交易所动态呈现采集范围、凭据字段及 API 地区。用隔离输入验证绑定成功、权限不足、轮换沿用原地区及身份冲突。
- [x] 回车或失焦保存别名，失败有反馈。停用可取消，确认后保留历史并禁止新采集。
- [x] 凭据保存后不回显，日志、持久化数据、截图和报告不包含密钥。移动端表单、确认与取消均可达。
- [x] 正式与离线入口复用展示组件，数据和操作隔离。用合成数据补充受影响的交互回归，对照 1440、1280、768、390px 原型，检查键盘、焦点和移动端可达性。

## 复现与验收

仅使用隔离合成数据。按[工程检查与交付](../spec.md#工程检查与交付)运行适用检查，完成前记录可执行命令、输入、预期与实际结果及证据位置。

### 浏览器与请求复现

从 07 工作树根目录运行。依赖已安装。需要 Chrome，必要时用 `CHROME_BIN` 指定可执行文件。

```sh
npm --prefix web run lint
npm --prefix web run format:check
npm --prefix web test
npm --prefix web run build
BIFROST_ACCOUNT_SCREENSHOTS="$PWD/.bifrost/account-screenshots" node web/tests/accounts.browser.mjs
npm --prefix web run test:browser:shell
npm --prefix web run test:browser:dashboard
npm --prefix web run test:browser:precision
node web/tests/dashboard-equity-range.browser.mjs
npm --prefix ui-preview run build
npm --prefix ui-preview run test:browser
```

- 独立账号脚本打开正式构建的 `/accounts`，拦截同源请求，用合成的币安、OKX 账号和交易所能力返回契约响应。US-33/34 的结果为账号与交易所分别显示加载、503 和独立重试，账号成功返回空数组时显示空状态。
- US-35/37 用合成输入验证交易所字段与采集范围、OKX 地区、校验失败和绑定成功。提交期间反复触发键盘操作只产生一次请求。轮换沿用原地区时请求省略 `region`，409 显示身份冲突。成功后凭据输入从页面移除，浏览器持久化数据不含合成凭据。
- US-36 的回车和失焦各产生一次别名更新，失败恢复原值并反馈，Escape 取消。US-38 的首次取消不发送更新请求，确认只发送 `{ enabled: false }`。停用记录在刷新后仍可见，轮换与停用操作隐藏，焦点回到该账号别名。支持重放的账号仍可打开原入口，关闭后焦点回到入口。
- 布局、按钮和标签由两端共享。离线单文件在断网环境通过导航、绑定、停用及采集场景回归。正式构建产物未检出离线绑定和轮换文案。正式 lint、格式、16 项单测、类型检查与构建通过。共享导航、看板、显示精度与权益区间浏览器回归均通过。

### 隔离服务复现

另用 Go 1.25.7 和 PostgreSQL 初始化两份临时数据库。对第一份空库设置 `BIFROST_TEST_DATABASE_URL`，执行如下现有集成测试。账号集成测试应用仓库迁移，使用合成验证器。

```sh
go test -p 1 ./internal/accounts ./internal/current -count=1 \
  -run '^(TestBindRotateDisablePersisted|TestProviderBindingAndRotation|TestRefreshPersistsAndReusesInFlight)$' -v
```

三个用例通过，覆盖身份冲突、地区继承、服务端凭据响应与加密保存、停用保留账号记录和采集校验拒绝。第二份库用于真实 Go HTTP 服务的 `synthetic` 冒烟测试。本次临时库和输入均位于 07 工作树的 `.bifrost/`，进程退出后已清理。使用具备 PostgreSQL 工具的环境可按仓库流程复现。

```sh
BIFROST_PORT=18737 bash scripts/workspace-demo.sh verify-browser
```

冒烟通过币安绑定失败和成功、OKX 绑定及轮换、混选采集、看板与 Passkey 流程。权限与身份冲突界面的浏览器断言使用隔离契约响应。

### 视觉验收

已逐档核对 `../baseline/accounts-*.png` 的冻结原型与正式、离线构建。四档对照图在 `.bifrost/account-screenshots/compare-*.png`，每图从上至下依次为冻结原型、离线构建和正式构建。

- 1440、1280px 的标题、绑定按钮、面板、五列内容、颜色和操作布局与原型一致。正式版保留可编辑别名和保存提示。
- 768px 五列完整可读。390px 页面无横向溢出，账号列表在容器内横向滚动，键盘聚焦和点击可到达操作。正式文本显示真实的采集用途，绑定和轮换弹窗保留完整采集范围文案及正式字段。
- `bind-okx-mobile.png`、`rotate-okx-mobile.png` 和 `disable-mobile.png` 使用 390×600 视口。取消与确认可达，Escape 关闭后恢复焦点。截图全部使用合成列表，凭据弹窗在填值前留图。加载、空数据和读取失败截图同目录。
