# 11: 全量集成、视觉验收及独立审查

**What to build:** 对照冻结基准和正式业务规则完成两端集成验收，给出可复现的交付证据。

**Blocked by:** [03 收益走势、日历及日期详情](03-performance-calendar.md)、[05 合约仓位](05-positions.md)、[08 账号管理与交易重放联动](08-account-replay.md)、[09 登录页面](09-login.md)、[10 登录安全页面](10-login-security.md)

**Status:** done

[07A 改版规格](../spec.md) · 全部 49 条用户故事

## 验收条件

- [x] 将全部 49 条用户故事逐项关联到测试及结果，覆盖三种工作区模式、跨页显隐、异常处理、数据精度、权限、并发切换和导航回归。
- [x] 执行规格列出的两端工程检查及新增用例。验证原型单文件断网运行、展示组件共享、正式产物不包含离线模拟逻辑。区分契约模拟和隔离服务验证结果。
- [x] 七页四档宽度至少输出 28 张正式基础截图，逐张对照 01 冻结基准。补充弹窗、加载、空数据、缺价、缺流水、请求失败和认证异常截图，解释必要差异。
- [x] 独立 reviewer 分 Standards 和 Spec 审查，记录基准和候选版本、问题、修复及复审证据。未解决 P0/P1 为零，P2 及以下记录影响和建议。
- [x] 提供本地验收地址、可复现命令、合成输入、结果及对照报告。发现接口不足单列影响等待确认，不改后端或发布生产。

## 复现与验收

仅使用隔离合成数据。按[工程检查与交付](../spec.md#工程检查与交付)运行适用检查，完成前记录可执行命令、输入、预期与实际结果及证据位置。

实施方在 `aaaa01a` 完成初验，已核对全部 49 条故事、七页四档与关键异常。独立审查以 `e635bbc` 为基准、`aaaa01a` 为初审候选。`1a27e98` 复审时 Standards 和 Spec 均已清零 P0/P1，后续修复后两轴对 `b978f0d` 最终复核均无未解决 P0/P1。修复过程见[验收报告](../acceptance/report.md#独立审查)。

在 `codex/web-ui-redesign-07a` 的集成工作区根目录运行全量验收。脚本读取冻结原型和合成输入，并为 Go 服务创建一次性 PostgreSQL 数据库。

```sh
cd /Users/tengdw/.codex/worktrees/113e/bifrost
bash .scratch/web-ui-redesign/acceptance/verify.sh
```

最终验收在该集成工作区对 `b978f0d` 执行，23 项检查退出码均为 0。版本与结果见 `/private/tmp/bifrost-113e-07a/evidence/run-20261212-192330-aV1Ym4/` 下的 `environment.txt` 和 `checks.tsv`。本地留存 `.bifrost/07a/index.html` 和 `.bifrost/07a/screenshots/`。正式构建的[本地展示](http://127.0.0.1:5189/)已验证为合成只读，首页返回 200，写入返回 405。
