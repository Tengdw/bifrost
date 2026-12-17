# 04 数量和行情独立调度及新增资产补价

Status: done

Blocked by: [01 数量版本存储与钱包采集确认](./01-quantity-versions.md)、[02 独立价格快照与跨账号报价共享](./02-price-observations.md)、[03 任务隔离、超时、重试、熔断与并发控制](./03-fault-isolation.md)

[重构规格](../spec.md) · [开发与代码规范](../../../Docs/开发与代码规范.md)

## What to build

让数量与行情在每个北京时间刻钟独立启动和落库，新资产当轮即可取价。

## 验收条件

- [x] 用可控时钟验证每 15 分钟共享目标时点及预期范围。行情阻塞时数量先完成，钱包失败时仍为已有持仓取价。
- [x] 新标的当轮补价，相同请求合并。手动、绑定和定时刷新相遇时复用在途钱包，并保留各自结果。
- [x] 启动检查当前时段，遵守自动同步开关及单实例锁。失锁暂停自动触发，恢复时不重复采集。重启可处理遗留运行状态。
- [x] 通过刷新和查询 API 核验独立结果、执行耗时及失败原因。同步更新调度文档和变化的接口契约。

## 验收证据

使用临时 Docker PostgreSQL 17，数据库连接通过 `BIFROST_TEST_DATABASE_URL` 传入。测试自行应用迁移并写入合成账号、持仓和报价，不需要工作区配置或交易所访问。命令在 04 worktree 中运行。

```sh
export PATH=$HOME/.local/share/mise/installs/go/1.25.7/bin:$HOME/.local/share/mise/installs/node/24.22.0/bin:$PATH
go test -race ./internal/current -run 'TestRefreshCommitsQuantityWhilePricesAreBlocked|TestIndependent' -count=2 -v
go test -race -count=1 -p 1 ./...
git diff --check
```

- 04 专项在 `is_test_04` 连续通过两轮。阻塞行情后，HTTP 查询仍读到已确认的 2 单位数量、数量耗时和在途行情，行情结束后报告 `price_source_failed` 及耗时。
- 可控时钟覆盖连续两个北京时间刻钟。两个账号三个钱包在同一刻钟共用目标及预期范围。失败钱包的已有标的仍取得报价。另一个账号的两个钱包同时发现同一标的，每刻钟只取价一次。手动刷新返回原批次，绑定触发复用在途钱包。强制终止锁会话后重新持锁，保留在途任务并检查当前时段，两轮共执行 6 个钱包任务。
- 自动同步关闭时仍持有单实例锁，普通手动刷新可以完成。模拟重启保留已经提交的数量，并把遗留钱包和行情任务标记为中断。历史转换和核对跳过已独立采集的批次。
- 全量竞态套件在临时容器内新建的空库 `is_test_04_full_0dc8cb1` 通过，包括需要空库的旧总览夹具。使用额外连接参数的认证测试和 PostgreSQL 024 升级演练按既有条件跳过。OpenAPI YAML 及新增路由和响应模型通过解析检查。

## 下游接口

- `POST /api/v1/refresh` 与 `GET /api/v1/sync/{batchId}` 保持数组响应。独立采集项提供 `targetAt`，复用时随原 `batchId` 返回。
- `GET /api/v1/sync/{batchId}/observations` 返回 `expectedScopes`、`quantities`、`prices`。数量按实际批次关联，行情按目标时点共享，OKX 回退有独立状态和原因。旧批次返回空的独立结果。
- 内部估值继续通过 01 的数量存储及 02 的价格存储读入本票产生的确认与报价，标的沿用 `holdings.Item.InstrumentKey`。历史转换先应用 034 和 035，再按旧批次运行。
