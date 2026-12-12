# 09: 登录页面

**What to build:** 将 07A 登录界面接入正式会话流程，保留 Passkey 优先和用户名密码备选。

**Blocked by:** [01 统一视觉体系、共享组件及导航框架](01-shared-shell.md)

**Status:** done

[07A 改版规格](../spec.md) · US-45、US-46、US-47、US-48、US-49

## 验收条件

- [x] 用虚拟认证器和隔离账号分别验证 Passkey 与密码登录，支持两种方式互切和不支持 Passkey 时的备选操作。
- [x] 验证中避免重复提交。取消、错误密码、限流和其他失败均提供反馈及可行的重试路径。
- [x] 成功后按原访问路径和工作区能力恢复，未认证不暴露资产。能力读取失败可重试，正式认证协议不变。
- [x] 正式与离线入口复用展示组件，数据和操作隔离。用合成数据补充受影响的交互回归，对照 1440、1280、768、390px 原型，检查键盘、焦点和移动端可达性。

## 复现与验收

仅使用隔离合成数据。按[工程检查与交付](../spec.md#工程检查与交付)运行适用检查，完成前记录可执行命令、输入、预期与实际结果及证据位置。

### 复现命令

在 09 工作树根目录运行以下命令。两端使用已准备的本地依赖。Chrome 可用 `CHROME_BIN` 指定。

```sh
npm --prefix web run lint
npm --prefix web run format:check
npm --prefix web test
npm --prefix web run build
npm --prefix ui-preview run build
BIFROST_LOGIN_SCREENSHOTS="$PWD/.bifrost/09-screenshots" node web/tests/login.browser.mjs
npm --prefix web run test:browser:shell
npm --prefix web run test:browser:dashboard
npm --prefix web run test:browser:precision
node web/tests/dashboard-equity-range.browser.mjs
npm --prefix ui-preview run test:browser
```

真实服务流程可用本机 PostgreSQL 和 Go 复现。以下脚本初始化一次性库和随机密码的 `demo` 管理员，启动回环 synthetic 服务，运行正式产物的 Chrome 冒烟测试，并清理服务和临时数据。未配置 `pg_config` 时，用 `PGBIN` 指定包含 `initdb`、`pg_ctl` 的目录。

```sh
BIFROST_PORT=18739 bash scripts/workspace-demo.sh verify-browser
```

本次使用已准备的 PostgreSQL 18 与 Go 1.25.7。09 工作树内的 `.bifrost/09-real-smoke.sh` 将临时库、Socket 和密码文件放在同一工作树的临时目录，执行同一 `npm --prefix web run test:browser` 流程。已关闭服务和数据库，已清理临时目录。

### 验收结果

- 独立 Chrome 回归使用回环 HTTP、合成请求响应和离线构建。US-45/46 覆盖默认 Passkey、键盘双向切换、可见焦点、空白正式输入和能力缺失时直接提供密码表单。US-47 依次复现了同一事件内连续两次表单提交产生两次请求、修复后仅发出一次，以及在途期间禁用提交和切换。US-48 覆盖浏览器边界的 `NotAllowedError`、Passkey 选项服务不可用、密码 401、429、503 及重试。US-49 覆盖未认证期间只读取能力、成功后能力首次 503、重读恢复到 snapshot 允许的页面并保留原 URL。
- 真实 Go 服务与临时 PostgreSQL 通过密码登录后恢复 `/accounts`，以及 Chrome 虚拟认证器注册后退出、Passkey 登录返回 204 并恢复 `/security`、刷新后仍有效。虚拟认证器验证成功流程。取消反馈使用浏览器边界合成，实体认证器未覆盖。
- 正式 lint、格式、16 个单测及生产构建通过。导航、看板、精度和权益区间浏览器回归通过。离线单 HTML 构建及断网回归通过，包含原有 Passkey 模拟和新增密码模拟断言。
- 基准为 [01 票记录](01-shared-shell.md#基准与对照证据)中的冻结原型。1440、1280、768px 的当前离线登录截图与冻结基准逐像素一致。390px 将触控控件提高到 44px，像素差异为 11.12%，横向无溢出。正式两个登录状态均为居中卡片，核对了背景、标题、边框、主按钮、控件间距和焦点。正式页面按选中的认证方式显示表单和按钮，离线保留同时展示两种模拟操作。
- [四档对照图](../../../.bifrost/09-screenshots/login-comparison.png)与原始截图保存在 09 工作树的 `.bifrost/09-screenshots/`，包含正式两种登录状态、离线原型、密码错误、Passkey 取消与能力不支持、能力读取失败。截图未保留正式测试凭据。
