# 10: 登录安全页面

**What to build:** 让管理员查看和管理已绑定的 Passkey，并安全退出当前会话。

**Blocked by:** [01 统一视觉体系、共享组件及导航框架](01-shared-shell.md)

**Status:** done

[07A 改版规格](../spec.md) · US-40、US-41、US-42、US-43、US-44

## 验收条件

- [x] 展示绑定列表、添加和最近使用时间，验证空列表、加载、失败重试与浏览器能力检测。
- [x] 使用虚拟认证器验证新增、取消移除和确认移除。覆盖重新认证要求、重复绑定、绑定上限和会话失效。
- [x] 退出后刷新、后退或直达受保护路径均不显示旧资产，验证在途响应不能恢复旧会话。
- [x] 正式与离线入口复用展示组件，数据和操作隔离。用合成数据补充受影响的交互回归，对照 1440、1280、768、390px 原型，检查键盘、焦点和移动端可达性。

## 复现与验收

仅使用隔离合成数据。按[工程检查与交付](../spec.md#工程检查与交付)运行适用检查，完成前记录可执行命令、输入、预期与实际结果及证据位置。

### 本票复现记录

从第 10 票 worktree 根目录运行，沿用两端已有的 Node 依赖。本机需要 Chrome，默认使用 macOS 应用目录中的 Chrome，也可设置 `CHROME_BIN`。浏览器脚本在随机回环端口提供正式构建产物，并在同源请求边界注入合成响应；离线入口直接打开单文件构建。

```sh
npm --prefix web run lint
npm --prefix web run format:check
npm --prefix web test
npm --prefix web run build
npm --prefix ui-preview run build
BIFROST_SECURITY_SCREENSHOTS=.bifrost/security-10/current node web/tests/login-security.browser.mjs
```

| 验收内容 | 合成输入与实际结果 |
| --- | --- |
| US-40、US-41 列表与时间 | 使用两条绑定，分别提供上次使用时间及 `null`。正式表格把 UTC 时间转换为北京时间并标明「尚未使用」。覆盖延迟加载、503 后重试到空列表、401 失效及浏览器缺少 WebAuthn 能力。 |
| US-42 新增 | Chrome 虚拟 CTAP2 认证器生成凭据。核对 POST 选项与注册请求的类型、challenge 和 origin，接收 204 后重读列表。合成 428、两处 409 及 401 分别触发原有反馈或返回登录；重复点击只开启一次注册。 |
| US-43 移除 | 390px 使用键盘到达可横向滚动的列表。确认框初始焦点在「取消」，Escape 和取消按钮均保留原行且无 DELETE，失败反馈出现在确认框内；确认成功只移除选中项，并将焦点移到列表。 |
| US-44 注销 | 从含合成账号别名的受保护页进入安全页，挂起 Passkey 列表 GET，POST 注销后后退再放行旧响应。正式页面保持登录入口；刷新及直达四个受保护地址只探测会话，工作台导航与旧账号均未出现。 |
| 视觉与产物 | 对照改动前 1440、1280、768、390px 原型截图。标题、卡片边距、表格和按钮位置对齐；390px 只在表格内横向滚动，主要按钮、移除和弹窗操作具备至少 44px 触控尺寸。正式时间保留到秒，设备名称展示通用「Passkey」。正式会话卡仅展示会话状态，接口未提供登录方式、时间和设备名。离线新增、取消、移除、退出在断网时可用，正式 JS 不含离线示例文案。 |

基线截图在 `.bifrost/security-10/baseline/`，验收截图在 `.bifrost/security-10/current/`，包括两端四档画面以及正式页加载、空列表、请求失败、浏览器能力、确认框、重新认证、冲突和退出后退。浏览器先在旧正式页复现缺少「最近使用」表头，实施后验收通过。两端构建、正式 ESLint、Prettier 和 16 项 Node 测试通过。

### 合入后的正式 API 验收

上面的脚本默认使用合成 HTTP 响应，覆盖异常与响应时序。另用独立临时 PostgreSQL 17、Go 的 `synthetic` 服务和新建的演示管理员重复认证主流程。Go 服务通过相同的正式 WebAuthn 接口验证虚拟认证器，实际完成注册、取消移除、注销后退、Passkey 登录、最近使用时间更新和确认移除。退出态直接读 Passkey 返回 401。

具备本机 PostgreSQL 工具时，先用已有脚本在独立临时库启动合成服务。第二条命令的密码文件填写启动输出中的临时路径。

```sh
BIFROST_PORT=18080 BIFROST_PUBLIC_ORIGIN=http://localhost:18080 bash scripts/workspace-demo.sh
BIFROST_SMOKE_URL=http://localhost:18080 BIFROST_SMOKE_PASSWORD_FILE=/path/to/demo-password node web/tests/login-security.browser.mjs --synthetic-service
```

本次使用本机已有 `postgres:17-alpine` 镜像和临时容器，证据见 `.bifrost/security-10/synthetic-auth.log`。合入后复跑共享导航、看板、显示精度、权益区间及七页离线浏览器检查。完整工作区 smoke 在持仓资金钱包 USDT 单元格 `100.00` 处超时，未运行到认证段，日志见 `.bifrost/security-10/synthetic-smoke.log`。登录页在集成基线 `fc9f65d` 上也复现 390px 卡片宽度为 316px、断言为 342px，见 `.bifrost/security-10/control-login.browser.log`。
