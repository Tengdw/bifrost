import { displayTime } from "../../shared/displayTime";
import { scopeLabel } from "../../shared/accountScopes";
import { useDashboardAmounts } from "./format";
import type {
  AccountOption,
  HistoryComparison,
  HistoryExclusionReason,
  HistoryStaleness,
  HistoryValuation,
} from "./model";

const exclusionReasons: Record<HistoryExclusionReason, string> = {
  outside_opening_scope: "期初未纳入",
  outside_closing_scope: "期末未纳入",
  wallet_scope_changed: "期初与期末的钱包范围不同",
  equity_unavailable_at_both: "两端权益均不可用",
  opening_equity_unavailable: "期初权益不可用",
  closing_equity_unavailable: "期末权益不可用",
};

const staleLabels = {
  under_1h: "沿用不足 1 小时",
  "1h_to_24h": "沿用 1 至 24 小时",
  over_24h: "沿用超过 24 小时",
} as const;

function accountName(accounts: AccountOption[], id: string) {
  return accounts.find((account) => account.id === id)?.name ?? id;
}

export function comparisonLabel(
  comparison: HistoryComparison,
  accounts: AccountOption[],
) {
  const included = comparison.comparableAccountIds.map((id) =>
    accountName(accounts, id),
  );
  return included.length ? "可比账号 " + included.join("、") : "无可比账号";
}

export function HistoryComparisonDetails({
  comparison,
  accounts,
  label = "收益计算范围",
}: {
  comparison?: HistoryComparison;
  accounts: AccountOption[];
  label?: string;
}) {
  if (!comparison) return null;
  return (
    <details className="overview-history-disclosure">
      <summary>
        {label} · {comparison.comparableAccountIds.length} 个纳入
        {comparison.excludedAccounts.length > 0 &&
          `，${comparison.excludedAccounts.length} 个排除`}
      </summary>
      <p>{comparisonLabel(comparison, accounts)}</p>
      {comparison.openingAt && comparison.closingAt && (
        <p>
          期初 {displayTime(comparison.openingAt)} · 期末{" "}
          {displayTime(comparison.closingAt)}
          {comparison.estimated && " · 含估算权益"}
        </p>
      )}
      {comparison.excludedAccounts.length > 0 && (
        <ul>
          {comparison.excludedAccounts.map((entry) => (
            <li key={entry.accountId}>
              {accountName(accounts, entry.accountId)} ·{" "}
              {exclusionReasons[entry.reason]}
              {entry.reason === "wallet_scope_changed" &&
                `（${entry.openingWallets?.map(scopeLabel).join("、")} → ${entry.closingWallets?.map(scopeLabel).join("、")}）`}
            </li>
          ))}
        </ul>
      )}
    </details>
  );
}

export function valuationLabel(point: HistoryValuation) {
  return [
    point.estimated && "估算",
    point.manualEstimateAccountIds?.length && "含人工回补",
    point.backfilledPriceSources?.length && "行情已回补",
    point.quantityStaleness && `数量${staleLabels[point.quantityStaleness]}`,
    point.priceStaleness && `价格${staleLabels[point.priceStaleness]}`,
  ]
    .filter(Boolean)
    .join(" · ");
}

const shortAge: Record<HistoryStaleness, string> = {
  under_1h: "<1h",
  "1h_to_24h": "1–24h",
  over_24h: ">24h",
};

export function HistoryValuationDetails({
  opening,
  closing,
}: {
  opening?: HistoryValuation;
  closing?: HistoryValuation;
}) {
  const { usd } = useDashboardAmounts();
  const points = [
    ...(opening ? [{ label: "期初", point: opening }] : []),
    ...(closing ? [{ label: "期末", point: closing }] : []),
  ];
  if (!points.length) return null;
  return (
    <div className="overview-history-disclosure">
      {points.map(({ label, point }) => {
        const time = displayTime(point.targetAt);
        return (
          <div className="overview-history-point" key={label}>
            <time dateTime={point.targetAt} title={time}>
              {label} {time === "—" ? time : time.slice(5, 16)}
            </time>
            {point.estimated && <span>估算</span>}
            {!!point.manualEstimateAccountIds?.length && (
              <span>含人工回补</span>
            )}
            {!!point.backfilledPriceSources?.length && <span>行情已回补</span>}
            {point.quantityStaleness && (
              <span data-staleness={point.quantityStaleness}>
                数量沿用 {shortAge[point.quantityStaleness]}
              </span>
            )}
            {point.priceStaleness && (
              <span data-staleness={point.priceStaleness}>
                价格沿用 {shortAge[point.priceStaleness]}
              </span>
            )}
            {point.availableTotalUsd === null &&
              point.pricedSubtotalUsd !== null && (
                <div>
                  已知小计 {usd(point.pricedSubtotalUsd)}（部分资产未计入）
                </div>
              )}
          </div>
        );
      })}
      <details>
        <summary>查看估值依据</summary>
        {points.map(({ label, point }) => (
          <div key={label}>
            <p>
              {label}估值时点 {displayTime(point.targetAt)}（北京时间）
            </p>
            {point.quantityStaleness && (
              <p>数量{staleLabels[point.quantityStaleness]}</p>
            )}
            {point.priceStaleness && (
              <p>价格{staleLabels[point.priceStaleness]}</p>
            )}
            {!!point.backfilledPriceSources?.length && (
              <>
                <p>回补行情来源</p>
                <ul>
                  {point.backfilledPriceSources.map((source) => (
                    <li key={source}>{source}</li>
                  ))}
                </ul>
              </>
            )}
          </div>
        ))}
      </details>
    </div>
  );
}
