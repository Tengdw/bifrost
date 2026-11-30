# OKX 资产口径

账号绑定使用 API Key、Secret、Passphrase 和注册地区。服务按地区选择官方域名，通过账户配置核实当前账号 UID 和密钥权限，只接受只读权限，并在采集前复查密钥权限。在「账号管理 → 绑定只读账号」中选择 OKX。Global 使用 openapi.okx.com，美国及澳大利亚注册账号选 US，使用 us.okx.com；欧盟注册账号选 EU，使用 eea.okx.com。换钥时默认沿用账号原地区。每个独立绑定的子账号使用自身 UID。换钥前后必须能核实相同机构与账号。认证信息在服务端加密保存。[OKX 接入说明](https://www.okx.com/docs-v5/zh/#overview)

| 采集范围 | GET 路径 | 数量、计入与核对 |
|---|---|---|
| 资金 funding | /api/v5/asset/balances | 按 ccy 取 bal，availBal 与 frozenBal 用于分解核对。 |
| 交易 trading | /api/v5/account/balance | 按 ccy 保存 eq（含负净权益）。eqUsd 与 totalEq 用于核对。逐币权益已经包含的损益只计一次。 |
| 交易仓位 | /api/v5/account/positions | 保留产品、仓位身份、方向、数量及单位、保证金模式。仓位用于核对风险，市值、名义金额和未实现盈亏不再加总。仓位明细失败时单独报告。 |
| 活期简单赚币 earn | /api/v5/finance/savings/balance | 按 ccy 取 amt。loanAmt、pendingAmt 用于核对，earnings 只作明细。 |
| 账户分项估值 | /api/v5/asset/asset-valuation?ccy=USD | 按同一时段的 funding、trading、earn 核对各范围，earn 包含整个金融账户。无法解释的资产保留覆盖缺口。 |

两个交易所的持仓优先使用本批次的币安现货 USD 估值。币安 USDT、USDC 路径均不可用时，OKX 持仓回退到 OKX 现货币/USDT 买卖一档中间价，乘同批次币安 USDT/USD 直接汇率。盘口与汇率均须在观察时点前五分钟内有效，记录两段来源及两者中较早的时刻。交易所返回的 USD 金额用作核对证据，保留原始数量、报价来源和观察时间。资金或理财的数量归属存疑时保留原因；缺失完整总额时仍可查看已估值小计。稳定币使用实际汇率。[交易账户](https://www.okx.com/docs-v5/zh/#trading-account-rest-api-get-balance) · [资金账户](https://www.okx.com/docs-v5/zh/#funding-account-rest-api-get-balance) · [简单赚币](https://www.okx.com/docs-v5/zh/#financial-product-simple-earn-flexible-get-saving-balance)

同一批次的一个账号只取一份官方分项估值，并核对分项合计与 totalBal。资金划转造成某个范围重复观察、金额超出分项容限时，保留原币数量，待核对金额从已估值小计中排除。仓位明细请求使用独立超时，及时取得并核对的交易权益可单独展示。

跨接口核对接受两分钟内的观察。采集金额超出官方分项一美分以上时保留归属缺口。采集金额低于官方分项时，差额容限为一美分与分项绝对金额的 1% 取较大值，以容纳小幅报价和观察时差。实盘联调应优先核对产品明细。

正式接入从首次真实采集开始。日终使用北京时间边界批次。订单成交重放、充提流水和收益覆盖尚未接入 OKX。实盘验收使用主动绑定的只读账号，同一时段核对冻结、逐币净权益和金融账户分项，尤其检查自动赚币、其他理财或模式差异带来的归属缺口。
