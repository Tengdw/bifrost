# 02 独立价格快照与跨账号报价共享

Status: done

Blocked by: None (can start immediately)

[重构规格](../spec.md) · [开发与代码规范](../../../Docs/开发与代码规范.md)

## What to build

让同一时点的多个账号共用适用的报价，并可核对价格及汇率的实际来源。

## 验收条件

- [x] 按标的、报价口径和目标时点去重。同价跨周期保留两次观察，同周期多账号只保存一份适用报价。
- [x] 记录市场、来源、计价币、换算路径、汇率、市场时刻和取得时间。币安与 OKX 的受限价格路径不会串用，不假定 USDT 等于 USD。
- [x] 用合成行情覆盖部分标的缺价、汇率缺失和美股休市。正常报价独立可读，失败留原因，未知不能写成零。
- [x] 隔离库验证重放幂等、按历史时点查询不读未来价格。更新数据模型与报价口径，保留旧读取路径。

## 验收证据

- `env -u BIFROST_TEST_DATABASE_URL go test ./... -count=1` 通过。模拟币安与 OKX 现货盘口、非 1 的美元汇率、部分标的和汇率缺失、长桥盘中及休市行情。测试保留市场时间和实际取得时间，缺价仅返回原因。
- 在一次性隔离 PostgreSQL 中设置 `BIFROST_TEST_DATABASE_URL`，运行 `go test ./internal/priceobservations -run 'TestStoreSharesReplaysAndReadsPricesAsOf|TestResolveLive' -count=2 -v`。两轮均通过。每轮用独立合成标的和模拟报价，迁移连续执行两次成功。币安和 OKX 在共享口径对同一时点的 BTC 只写一次，重放不新增，同价下一时点另存。历史时点早于任一换算腿时继续返回此前价格。仅 OKX 可读第三时点的专用回退，另查仍保留原缺价原因。
- 迁移 033 只新增独立价格观察和失败记录表。正式查询继续从原采集路径读取。

## 下游接口

- Issue 04 调用 `priceobservations.ResolveLive`。为同一标的传相同的统一身份及 `TargetAt`，用 `AsOf` 限定取价时刻。通过 `NewStore(pool).Write` 保存返回的每条观察。已有钱包采集入口无需改动。
- Issue 05 可传入事务，写入来源为 `Legacy` 的可追溯报价。只有旧美元单价和可核对市场时刻时，可省略缺失的原报价和汇率依据。`Write` 返回本次是否插入或提升来源优先级。
- Issue 06 调用 `LatestQuoteForProvider` 选择机构适用的最近报价。已知口径时可调用 `LatestQuote`，可用 `LatestFailure` 独立读取该口径的失败记录。报价为空表示未知，查询错误单独返回。
