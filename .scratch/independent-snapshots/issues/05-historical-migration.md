# 05 历史数据迁移、核对及回退机制

Status: done

Blocked by: [01 数量版本存储与钱包采集确认](./01-quantity-versions.md)、[02 独立价格快照与跨账号报价共享](./02-price-observations.md)

[重构规格](../spec.md) · [开发与代码规范](../../../Docs/开发与代码规范.md)

## What to build

把既有历史转换为可追溯的数量版本和价格观察，保留原数据及旧读路径以便核对与回退。

## 验收条件

- [x] 全量转换批次范围、钱包身份、数量变化、成功确认及失败记录。保留清仓、原始权益和报价依据，无证据的字段保留未知。
- [x] 相同口径报价共享，来源冲突可定位。保留人工回补、原始记录及其适用范围，不用后来的余额补早期缺口。
- [x] 隔离库模拟中断、续跑和重复执行，核对按账号、钱包、时点的数量、确认覆盖与报价，重复执行不产生重复项。
- [x] 给出迁移、差异报告与切回旧读取的演练步骤，验证原数据可读。此票不依赖新版估值，不切换正式读取或清理旧数据。

## Comments

- 使用 Docker PostgreSQL 17 的 `is_test_05`，经本机 `127.0.0.1:56483` 连接。测试应用 schema 迁移并生成账号、旧批次、余额和报价。旧日历用例与迁移夹具使用不同日期。完整复现步骤见[历史快照迁移与核对](../../../Docs/历史快照迁移与核对.md)。
- 合入集成分支 `8a605f0de5ebc40699bc143291a87974d49b5bd2` 后，使用 Go 1.25.7 运行 `env -u BIFROST_TEST_DATABASE_URL -u BIFROST_AUTH_TEST_DATABASE_URL go test ./... -count=1` 通过。设置本票隔离库 URL 后，`go test -p 1 ./internal/{historymigration,quantity,priceobservations,valuation,current} -count=2` 通过，共 106 项。另重跑 `go test ./internal/historymigration -count=2`，确认第 06 票估值接口直接读出本票迁移的 20 USD，旧日历仍返回人工回补的 24 USD，原响应逐字一致。
- 构建并执行独立命令。合成两批以 `-limit 1` 先提交一批，`verify` 报一批待处理并返回 3。续跑提交第二批，再跑写入 0 批，报告待处理和差异均为 0。转换前后的 `legacy-read` 输出一致。故意冲突的另一组数据返回 3，明确列出冲突标的、批次、账号、钱包和金额差异。
- 较晚独立观察已存在时，续跑仍保留早期清仓及较晚的钱包状态。报价共享使用正式估值的标的身份，核对通过 `quantity.ReadRecorded` 和 `priceobservations.Store.QuoteAtTarget` 固定原批次及精确时点。期望范围可查 `bifrost.historical_snapshot_batches`。后续正式切换前，以 `verify` 报告作为门槛；人工回补继续按原范围读取。
