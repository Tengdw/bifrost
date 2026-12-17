# 03 任务隔离、超时、重试、熔断与并发控制

Status: done

Blocked by: None (can start immediately)

[重构规格](../spec.md) · [开发与代码规范](../../../Docs/开发与代码规范.md)

## What to build

让失败、卡住或发生可恢复异常的任务独立结束，其他采集和后续周期仍有资源执行。

## 验收条件

- [x] 默认单请求 10 秒、钱包 90 秒、行情 60 秒、正常整轮 120 秒、回补 5 分钟，均可配置。排队和退避受上层截止时间约束。
- [x] 网络、超时、5xx 仅重试失败请求，最多额外两次，遵守钱包共享预算，指数退避加随机延迟。成功分页不重取，凭据和权限错误直接失败。
- [x] 按交易所、接口和适用账号隔离公私调用。连续失败 5 次熔断 5 分钟，少量探测成功恢复、失败重新冷却。共享 IP、UID、权重、Retry-After 和封禁限制优先。
- [x] 有界并发，正常及手动任务优先，新增报价和最近日终其次，历史最低。正常采集有预留配额和连接，冷却不占请求名额。
- [x] 注入超时和 panic，验证兄弟任务继续、资源释放、迟到结果不覆盖新值。记录脱敏状态和重试信息，更新同步约定。

## 验收证据

- `go test -race -count=1 ./internal/holdingrequest ./internal/longbridge` 覆盖默认请求截止时间、迟到结果、失败分页的共享重试预算、单探测恢复、优先级、IP/UID 权重和容量预留。长桥的模拟网关限频只发一次请求，配置为 20 秒时模拟传输收到 20 秒截止时间。
- 将 `BIFROST_TEST_DATABASE_URL` 指向临时 Docker 隔离库，用 `go test -race -count=1 -p 1 ./internal/current ./internal/holdingrequest` 验证单钱包 panic、钱包超时、独立写入回滚、行情 panic、兄弟钱包与后续刷新成功、恢复中断状态拒绝迟到写入、重试诊断持久化和 418 恢复。仅使用合成账号和模拟响应。
- 合入 `7a5498b` 后，首次 `go test -race -count=1 -p 1 ./...` 通过。重复使用同一个隔离库时，既有 `TestPersistedOverview` 读取到了上轮留下的固定示例；既有 `TestRegisteredBrokerBindingAndRefresh` 的批次请求时间比该合成账号在库中的启用时间早 520.447 毫秒。保留已有测试数据，复跑 `go test -race -count=1 -p 1 -skip '^(TestPersistedOverview|TestRegisteredBrokerBindingAndRefresh)$' ./...` 通过；随后长桥请求配置调整的竞态测试通过。
- `docker compose config --no-interpolate --quiet` 与 `git diff --check` 通过。

## 下游接口

04 共用工作区 `holdingrequest.Executor`，使用 `Timeouts`、`Requests`、`ForkRequests`、`Run` 和 `WithDatabase` 分配任务期限、共享资源及提交结果。回补入口使用 `Backfill` 预算和 `Recent` 或 `Historical` 优先级。诊断可读取 `Progress` 与 `Gate.Circuit`。独立启动、同目标时点去重、失锁恢复与回补调度接线见 04 和 09。
