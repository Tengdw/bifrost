# OKX 资产口径

账号绑定使用 API Key、Secret、Passphrase 和注册地区。服务按地区选择官方域名，通过账户配置核实当前账号 UID 和密钥权限，只接受只读权限，并在采集前复查密钥权限。在「账号管理 → 绑定只读账号」中选择 OKX。Global 使用 openapi.okx.com，美国及澳大利亚注册账号选 US，使用 us.okx.com；欧盟注册账号选 EU，使用 eea.okx.com。换钥时默认沿用账号原地区。每个独立绑定的子账号使用自身 UID。换钥前后必须能核实相同机构与账号。认证信息在服务端加密保存。[OKX 接入说明](https://www.okx.com/docs-v5/zh/#overview)

| 采集范围 | GET 路径 | 数量、计入与核对 |
|---|---|---|
| 资金 funding | /api/v5/asset/balances | 按 ccy 取 bal，availBal 与 frozenBal 用于分解核对。 |
| 交易 trading | /api/v5/account/balance | 按 ccy 保存 eq（含负净权益）。eqUsd 与 totalEq 仅作官方参考。逐币权益已经包含的损益只计一次。 |
| 交易仓位 | /api/v5/account/positions | 保留产品、仓位身份、方向、数量及单位、保证金模式。仓位用于核对风险，市值、名义金额和未实现盈亏不再加总。仓位明细失败时单独报告。 |
| 活期简单赚币 earn | /api/v5/finance/savings/balance | 按 ccy 取非负的 amt 作为持仓数量。loanAmt、pendingAmt 和 earnings 原样保存为明细。 |
| 定期简单赚币 earn | /api/v5/asset/bills-history | 按币种汇总定期本金账单。申购（339）增加本金，失败退款（340）、赎回（341）及本金返还（342）扣减本金。按资金账户变动 balChg 的反向金额计算。普通利息（343）和补偿利息（344）单列于交易所账单，不计入本金。 |
| 账户分项估值 | /api/v5/asset/asset-valuation?ccy=USD | 记录官方总额、对应分项及其时间戳供参考。earn 包含整个金融账户。 |

两个交易所的持仓优先使用本批次的币安现货 USD 估值。币安 USDT、USDC 路径均不可用时，OKX 持仓回退到 OKX 现货币/USDT 买卖一档中间价，乘同批次币安 USDT/USD 直接汇率。盘口与汇率均须在观察时点前五分钟内有效，记录两段来源及两者中较早的时刻。持仓金额按原币数量与 Bifrost 同批报价计算，保留报价来源和观察时间。资金或理财的数量归属存疑时保留原因；缺失完整总额时仍可查看已估值小计。稳定币使用实际汇率。[交易账户](https://www.okx.com/docs-v5/zh/#trading-account-rest-api-get-balance) · [资金账户](https://www.okx.com/docs-v5/zh/#funding-account-rest-api-get-balance) · [简单赚币](https://www.okx.com/docs-v5/zh/#financial-product-simple-earn-flexible-get-saving-balance)

每批每个账号共享一份官方 USD 参考值。持仓完整性按已接入范围的采集状态、原币数量、定期本金账单和本地报价判定。官方金额、官方估值时间及参考接口的可用性均不参与判定。仓位明细请求使用独立超时，已取得的交易权益可单独展示。

定期本金来自资金账单重建。OKX 已下线旧定期订单查询。全历史资金账单覆盖 2021-02-01 起的记录，通常每 30 秒更新一次。每次采集按持仓观察时刻汇总定期本金，与活期余额分别按本批报价估值。历史账单只用于计算本批定期本金。[资金账单历史](https://www.okx.com/docs-v5/en/#funding-account-rest-api-asset-bills-history) · [旧定期接口下线公告](https://www.okx.com/docs-v5/log_zh/#2025-03-03)

正式接入从首次真实采集开始。日历和历史走势的日终口径与[同步流程](./同步流程与异常处理.md)一致：按北京时间当天最后一个完整同批快照取值，零点归属当天。订单成交重放、充提流水和收益覆盖尚未接入 OKX。实盘验收使用主动绑定的只读账号，同一时段核对冻结、逐币净权益和定期本金变动，尤其检查自动赚币、其他理财或模式差异带来的归属缺口。
