# 01: 统一视觉体系、共享组件及导航框架

**What to build:** 固定 07A 视觉基准，让用户在两端使用一致的顶部导航与基础控件，正式工作区继续根据认证和能力显示可访问页面。

**Blocked by:** 无

**Status:** done

[07A 改版规格](../spec.md) · 全局实施决策与视觉基准

## 验收条件

- [x] 修改共享组件前保存原型七页在 1440、1280、768、390px 下的 28 张截图，记录版本、合成输入与可访问位置，后续对照不覆盖基准。
- [x] 引入 Tailwind CSS 4 和统一样式变量，按规格落实白色置顶导航、蓝色交互、A 方案图表色板、数字排版及共享按钮、标签、卡片。无 Logo 和装饰图标，存量控件不受样式重置影响。
- [x] 正式 Web 维护共享展示组件，离线端复用并保留独立数据和单文件构建。两端构建通过，正式端不引入模拟会话、采集或场景切换。
- [x] 正式路径 /、/latest、/accounts、/security 的刷新、前进、后退及原生链接行为正常。离线端 Hash 导航可用，存量页面仍可操作。
- [x] 分别验证 readonly、synthetic、snapshot 的导航与直接访问限制，覆盖未认证、读取中、能力读取失败与重试。

## 复现与验收

仅使用隔离合成数据。按[工程检查与交付](../spec.md#工程检查与交付)运行适用检查，完成前记录可执行命令、输入、预期与实际结果及证据位置。

### 基准与对照证据

- 原型基准为 `e635bbc1377c82ba493a31c4ed42a90f01742f9f`。输入来自该版本的 `ui-preview/src/data.ts`，默认完整场景，重放截图选择主账号 · 币安。共享组件修改前已冻结 28 张 PNG，见 `/private/tmp/bifrost-113e-07a/baseline/`。在 01 工作树中执行 `shasum -a 256 -c ../baseline/SHA256SUMS` 可校验。
- 修改后离线截图在 `01/ui-preview/screenshots/`。28 张截图尺寸与基准一致，逐像素差异为 0.10%–1.09%，浏览器断言七页均无横向溢出。导航和异常截图在 `01/.bifrost/shell-screenshots/`，使用临时回环 HTTP 服务返回的合成响应。
- 这批正式截图核对共用导航、宽度和认证入口。正式页面逐项视觉对照由对应页面票及最后的集成验收完成。

### 复现命令与结果

在 01 工作树执行以下命令。Chrome 可用 `CHROME_BIN` 指定，测试使用合成数据。

```sh
npm --prefix web ci
npm --prefix web run lint
npm --prefix web run format:check
npm --prefix web test
npm --prefix web run build
BIFROST_SHELL_SCREENSHOTS="$PWD/.bifrost/shell-screenshots" npm --prefix web run test:browser:shell
npm --prefix web run test:browser:dashboard
npm --prefix web run test:browser:precision
node web/tests/dashboard-equity-range.browser.mjs
npm --prefix ui-preview ci
npm --prefix ui-preview run build
npm --prefix ui-preview run test:browser
```

- 正式 lint、格式、16 个单测与构建通过。看板、精度及权益区间浏览器回归通过。离线构建仅生成单个 HTML，断网浏览器测试通过原有 Hash 路由、场景、筛选和弹窗断言。
- 导航测试以合成币安账号及空快照、空 Passkey 列表验证 `readonly`、`synthetic`、`snapshot`。四个正式地址直达、刷新、前进后退及原生新标签页均通过。键盘跳转后焦点进入页面主体。Snapshot 直接进入受限地址显示最新采集，未发送账户、采集或重放请求。401、能力读取中、503、重试及退出后后退均通过。
- 真实 Go 服务冒烟测试使用本机一次性 PostgreSQL 17、`synthetic` 模式和临时管理员，执行 `BIFROST_SMOKE_URL=http://localhost:18731 BIFROST_SMOKE_PASSWORD_FILE=<临时密码文件> npm --prefix web run test:browser`。币安合成持仓和采集、OKX 绑定轮换与混选、Passkey 注册登录移除退出均通过。环境准备也可复用仓库的 `BIFROST_PORT=18731 bash scripts/workspace-demo.sh verify-browser`，需本机 PostgreSQL 命令。一次性容器及临时凭据已经清理。

### 后续票接入

- `web/src/shared/ui/components.tsx` 提供 `TopBar({ items, activeHref, onLinkClick, end })`、`Panel({ as, padded, ...props })`、原生 `Button({ variant, ...props })` 和 `Badge({ tone, ...props })`。CSS 与主题变量随组件加载，语义、数据和事件由调用端提供。
- `web/src/shared/ui/chartColors.ts` 提供 A 方案 `chartColors` 和 `otherChartColor`。默认 CSS 变量以 `--bf-` 为前缀。正式入口仅加载 Tailwind theme 和 utilities 两层。
- `web/src/workspaceNavigation.ts` 提供 `useWorkspaceLocation()`、`navigateWorkspace(href)` 和 `followWorkspaceLink`。支持同页查询参数变更。最新采集标签与重放入口由对应页面票接入。资产分析迁移时可移除原内嵌页眉及 `style.css` 中对应隐藏规则。
