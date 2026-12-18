import { useId, useState } from "react";
import type { ValuationSource } from "../../api/valuation";
import {
  assetClassLabel,
  equityFallbackLabels,
  equitySessionLabels,
  quantityUnitLabel,
} from "../../shared/assetLabels";
import { orderedScopes, scopeLabel } from "../../shared/accountScopes";
import { MASKED_AMOUNT, useAmountsHidden } from "../../shared/amountPrivacy";
import { useProviderAmountFormatters } from "../../shared/AmountFormattersContext";
import { requestFailureLabels } from "../../shared/requestFailureLabels";
import { displayTime } from "../../shared/displayTime";
import { useDashboardAmounts, percent } from "./format";
import type { AllocationAccount, Amount } from "./model";
import "./valuation.css";

const reasons = new Map([
  ["quantity_attempt_partial", "钱包只返回部分数据"],
  ["quantity_attempt_failed", "钱包采集失败"],
  ["quantity_attempt_interrupted", "钱包采集中断"],
  ["quantity_not_observed_at_target", "本轮未确认数量"],
  ["quantity_never_confirmed", "从未确认数量"],
  ["cross_wallet_distribution_unverified", "跨钱包数量归属待核实"],
  ["price_never_observed", "从未取得可用行情"],
  ["price_not_observed_at_target", "本轮未取得可用行情"],
  ["no_eligible_market_quote", "缺少符合条件的市场报价"],
  ["no_eligible_usd_conversion", "缺少有效的美元换算汇率"],
  ["no_eligible_equity_quote", "缺少符合交易时段的美股行情"],
  ["price_source_failed", "行情读取失败"],
  ["price_source_timeout", "行情读取超时"],
  ["price_source_permission_denied", "行情权限不足"],
  ["equity_session_unverified", "无法核实行情时段"],
  ["equity_session_no_trades", "本时段尚无成交"],
]);

function sourceStatus(source: ValuationSource, at: string) {
  if (source.state === "observed" || source.state === "not_required")
    return null;
  if (source.state === "backfilled")
    return { level: "backfilled", label: "已回补" };
  if (!source.sourceAt) return { level: "unknown", label: "无可用来源" };
  if (source.verifiedClose || source.equityFallback)
    return { level: "carried", label: "沿用" };
  const hours =
    Math.max(0, Date.parse(at) - Date.parse(source.sourceAt)) / 3_600_000;
  const prefix = source.state === "unverified_distribution" ? "待核实" : "沿用";
  if (hours < 1) return { level: "yellow", label: prefix + "不足 1 小时" };
  if (hours <= 24) return { level: "orange", label: prefix + " 1 至 24 小时" };
  return { level: "red", label: prefix + "超过 24 小时" };
}

const quantityFailureLabels = new Map([
  ["okx_flexible_earn_balance_invalid", "OKX 活期简单赚币余额无效"],
  ["okx_fixed_earn_principal_unverified", "OKX 定期简单赚币本金账单待核对"],
]);

function SourceHint({
  source,
  at,
  label,
}: {
  source: ValuationSource;
  at: string;
  label: string;
}) {
  const id = useId();
  const [hover, setHover] = useState(false);
  const [focused, setFocused] = useState(false);
  const [pinned, setPinned] = useState(false);
  const [dismissed, setDismissed] = useState(false);
  const status = sourceStatus(source, at);
  if (!status) return null;
  const failures = (source.failureReasons ?? [source.failureReason ?? ""])
    .map(
      (code) =>
        quantityFailureLabels.get(code) ?? requestFailureLabels.get(code),
    )
    .filter(Boolean);
  const open = !dismissed && (hover || focused || pinned);
  return (
    <div
      className="valuation-source"
      onPointerEnter={(event) => {
        if (event.pointerType === "mouse") {
          setHover(true);
          setDismissed(false);
        }
      }}
      onPointerLeave={() => setHover(false)}
    >
      <button
        type="button"
        data-level={status.level}
        aria-label={label + "来源 · " + status.label}
        aria-expanded={open}
        aria-controls={id}
        onFocus={(event) => {
          if (event.currentTarget.matches(":focus-visible")) {
            setFocused(true);
            setDismissed(false);
          }
        }}
        onBlur={() => setFocused(false)}
        onClick={() => {
          setPinned(!pinned);
          setDismissed(pinned);
        }}
        onKeyDown={(event) => {
          if (event.key === "Escape" && open) {
            event.preventDefault();
            event.stopPropagation();
            setPinned(false);
            setDismissed(true);
          }
        }}
      >
        {status.label}
      </button>
      <span id={id} hidden={!open} className="valuation-source-details">
        来源时间{" "}
        {source.sourceAt ? (
          <time dateTime={source.sourceAt}>{displayTime(source.sourceAt)}</time>
        ) : (
          "—"
        )}
        {source.state === "carried" && source.validBefore && (
          <span>有效至 {displayTime(source.validBefore)}</span>
        )}
        {source.state === "backfilled" && source.receivedAt && (
          <span>回补时间 {displayTime(source.receivedAt)}</span>
        )}
        {source.state !== "backfilled" && (
          <span>
            {reasons.get(source.reason ?? "") ?? "来源待核对"}
            {failures.length > 0 && " · " + failures.join(" · ")}
          </span>
        )}
      </span>
    </div>
  );
}

export function ValuationAmount({
  value,
  subtotal,
  estimated,
  format,
}: {
  value?: Amount;
  subtotal?: Amount;
  estimated?: boolean;
  format: (value: Amount) => string;
}) {
  return (
    <>
      <span>{format(value ?? subtotal ?? null)}</span>
      {estimated && <small className="valuation-label">估算</small>}
      {value == null && subtotal != null && (
        <small className="valuation-label">已估值小计</small>
      )}
    </>
  );
}

export function ValuationDetails({
  accounts,
  at,
}: {
  accounts: AllocationAccount[];
  at: string;
}) {
  const hidden = useAmountsHidden();
  const formats = useProviderAmountFormatters();
  const { usdAmount } = useDashboardAmounts();
  if (!accounts.length) return <p className="bf-overview-note">暂无估值数据</p>;
  return (
    <div className="valuation-details">
      {accounts.map((account) => {
        const valuation = account.valuation;
        if (!valuation) return null;
        const format = formats(valuation.provider);
        return (
          <section key={account.id} aria-label={account.name}>
            <h3>{account.name}</h3>
            <p>
              <ValuationAmount
                value={account.totalUsd}
                subtotal={account.pricedSubtotalUsd}
                estimated={account.estimated}
                format={usdAmount}
              />
              {" · "}
              {percent(account.share ?? null, 2, false)}
              {account.totalUsd === null && (
                <small className="valuation-label">部分资产未计入</small>
              )}
            </p>
            {orderedScopes(valuation.wallets.map(({ wallet }) => wallet)).map(
              (key) => {
                const wallet = valuation.wallets.find(
                  ({ wallet }) => wallet === key,
                )!;
                const rows = wallet.holdings.filter(
                  ({ present, valueUsd }) => present || valueUsd === null,
                );
                return (
                  <div className="valuation-wallet" key={key}>
                    <h4>{scopeLabel(key)}</h4>
                    <div>
                      <ValuationAmount
                        value={wallet.availableTotalUsd}
                        subtotal={wallet.pricedSubtotalUsd}
                        estimated={wallet.estimated}
                        format={usdAmount}
                      />
                      {wallet.availableTotalUsd === null && (
                        <small className="valuation-label">
                          部分资产未计入
                        </small>
                      )}
                      <SourceHint
                        source={wallet.quantitySource}
                        at={at}
                        label={scopeLabel(key) + "数量"}
                      />
                      {!rows.length && wallet.availableTotalUsd !== null && (
                        <span className="valuation-label">空仓</span>
                      )}
                    </div>
                    {rows.map((row) => {
                      const symbol =
                        row.symbol ?? row.asset.replace(/^EQ_/, "");
                      return (
                        <dl
                          className="valuation-holding"
                          key={row.key}
                          aria-label={symbol}
                        >
                          <div>
                            <dt>持仓</dt>
                            <dd>
                              <strong>{symbol}</strong>
                              <small>{assetClassLabel(row.assetClass)}</small>
                            </dd>
                          </div>
                          <div>
                            <dt>数量</dt>
                            <dd>
                              {row.quantity === null
                                ? "—"
                                : hidden
                                  ? MASKED_AMOUNT
                                  : [
                                      format.holdingQuantity(
                                        row.quantity,
                                        row.asset,
                                      ),
                                      quantityUnitLabel(row.unit),
                                    ]
                                      .filter(Boolean)
                                      .join(" ")}
                              <SourceHint
                                source={row.quantitySource}
                                at={at}
                                label={symbol + "数量"}
                              />
                            </dd>
                          </div>
                          <div>
                            <dt>单价 · USD</dt>
                            <dd>
                              <span>
                                {format.assetAmount(
                                  row.priceUsd,
                                  row.asset === "USD" ? "USD" : null,
                                )}
                              </span>
                              {row.priceSource.equityFallback && (
                                <span className="muted">
                                  {[
                                    row.priceSource.sourceSession &&
                                      equitySessionLabels[
                                        row.priceSource.sourceSession
                                      ],
                                    equityFallbackLabels[
                                      row.priceSource.equityFallback
                                    ],
                                    displayTime(row.priceSource.sourceAt),
                                  ]
                                    .filter(Boolean)
                                    .join(" · ")}
                                </span>
                              )}
                              <SourceHint
                                source={row.priceSource}
                                at={at}
                                label={symbol + "单价"}
                              />
                            </dd>
                          </div>
                          <div>
                            <dt>估值 · USD</dt>
                            <dd>{usdAmount(row.valueUsd)}</dd>
                          </div>
                        </dl>
                      );
                    })}
                  </div>
                );
              },
            )}
          </section>
        );
      })}
    </div>
  );
}
