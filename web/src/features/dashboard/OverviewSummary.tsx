import { useEffect, useState, type ReactNode } from "react";
import {
  maskDiagnostic,
  setAmountsHidden,
  useAmountsHidden,
} from "../../shared/amountPrivacy";
import { coverageMessages } from "../../shared/coverageMessages";
import type { CoverageAccount } from "../../shared/coverageMessages";
import { displayTime } from "../../shared/displayTime";
import { Button } from "../../shared/ui/components";
import { useDashboardAmounts } from "./format";
import { shanghaiDate, shiftDate, type Overview } from "./model";
import "./overview.css";

export function OverviewHeading({ children }: { children: ReactNode }) {
  return (
    <div className="bf-overview-between bf-overview-heading">
      <h1>资产分析</h1>
      <div className="bf-overview-filters">{children}</div>
    </div>
  );
}

function ObservationTime({ observedAt }: { observedAt: string }) {
  const [today, setToday] = useState(shanghaiDate);
  const stale = Date.parse(observedAt) < Date.parse(today + "T00:00:00+08:00");

  useEffect(() => {
    if (stale) return;
    const midnight = Date.parse(shiftDate(today, 1) + "T00:00:00+08:00");
    const timer = window.setTimeout(
      () => setToday(shanghaiDate()),
      midnight - Date.now(),
    );
    return () => window.clearTimeout(timer);
  }, [today, stale]);

  return (
    <p className="stamp bf-overview-note" data-stale={stale}>
      {stale && (
        <>
          <strong aria-hidden="true">! </strong>
          <span className="dashboard-visually-hidden">今日尚未更新，</span>
        </>
      )}
      观察时间 <time dateTime={observedAt}>{displayTime(observedAt)}</time>
    </p>
  );
}

export function OverviewSummary({
  overview,
  coverageAccounts = new Map(),
  excludedAccountNames = [],
  overviewMissing = false,
  showObservedAt = true,
  children,
  note,
}: {
  overview: Overview | null;
  coverageAccounts?: ReadonlyMap<string, CoverageAccount>;
  excludedAccountNames?: string[];
  overviewMissing?: boolean;
  showObservedAt?: boolean;
  children: ReactNode;
  note?: ReactNode;
}) {
  const hidden = useAmountsHidden();
  const { usd } = useDashboardAmounts();
  const action = hidden ? "显示" : "隐藏";
  const independent = overview?.independent;
  const allAccountsExcluded =
    excludedAccountNames.length > 0 && overview?.accounts.length === 0;
  const hasFallback =
    overview?.accounts.some((row) => row.collection?.source === "fallback") ??
    false;
  const affectedAccounts = overview?.accounts.filter(
    (row) =>
      row.collection &&
      (row.collection.source === "fallback" || row.totalUsd === null),
  );
  const partialEquity =
    overview?.totalUsd === null && overview.pricedSubtotalUsd !== null;
  const equityTitle = partialEquity
    ? "已估值小计"
    : hasFallback && overview?.totalUsd != null
      ? "组合权益（含上次估值）"
      : "最新权益";
  const {
    notices: coverageNotices,
    diagnostics,
    hasObservedPartialEarn,
  } = coverageMessages(
    (overview?.coverage.reasons ?? []).map((reason) =>
      hidden ? maskDiagnostic(reason) : reason,
    ),
    coverageAccounts,
  );

  return (
    <section className="bf-overview-summary" aria-label="最新采集摘要">
      <div className="bf-overview-equity-summary">
        <div className="bf-overview-worth-block">
          <h2>{equityTitle}</h2>
          <div className="bf-overview-worth-row">
            <strong className="worth">
              {usd(overview?.totalUsd ?? overview?.pricedSubtotalUsd ?? null)}
            </strong>
            <span>USD</span>
            <Button
              className="bf-overview-visibility"
              variant="link"
              aria-label={action + "金额和数量"}
              aria-pressed={hidden}
              onClick={() => setAmountsHidden(!hidden)}
            >
              {action}
            </Button>
          </div>
          {independent && (
            <>
              <p className="bf-overview-note">
                估值时点{" "}
                <time dateTime={independent.targetAt}>
                  {displayTime(independent.targetAt)}
                </time>
                {independent.estimated && " · 估算"}
              </p>
              {overview.totalUsd === null && overview.accounts.length > 0 && (
                <p className="bf-overview-note">部分资产未计入</p>
              )}
              {overview.accounts.some(
                (row) => row.estimated || row.totalUsd === null,
              ) && (
                <ul className="bf-overview-sources" aria-label="账号估值来源">
                  {overview.accounts
                    .filter((row) => row.estimated || row.totalUsd === null)
                    .map((row) => (
                      <li key={row.id}>
                        <strong>{row.name}</strong>
                        {" · "}
                        {row.totalUsd === null ? "部分资产未计入" : "估算"}
                        {row.totalUsd === null && row.estimated && " · 含估算"}
                      </li>
                    ))}
                </ul>
              )}
            </>
          )}
          {showObservedAt && overview?.observedAt && (
            <ObservationTime observedAt={overview.observedAt} />
          )}
          {partialEquity && hasFallback && (
            <p className="bf-overview-note">含上次估值</p>
          )}
          {hasFallback && !overview?.observedAt && (
            <p className="bf-overview-note">本批暂无成功观察</p>
          )}
          {affectedAccounts && affectedAccounts.length > 0 && (
            <ul className="bf-overview-sources" aria-label="账号估值来源">
              {affectedAccounts.map(({ id, name, collection }) => (
                <li key={id}>
                  <strong>{name}</strong>
                  {" · "}
                  {collection?.source === "fallback"
                    ? "沿用估值"
                    : collection?.pricedSubtotalUsd != null
                      ? "估值不全"
                      : "估值未知"}
                  {collection?.sourceObservedAt && (
                    <>
                      {" "}
                      <time dateTime={collection.sourceObservedAt}>
                        {displayTime(collection.sourceObservedAt)}
                      </time>
                    </>
                  )}
                </li>
              ))}
            </ul>
          )}
          {!independent &&
            overview?.totalUsd === null &&
            !allAccountsExcluded && (
              <>
                {!overview.observedAt &&
                  !hasObservedPartialEarn &&
                  !hasFallback && (
                    <p className="bf-overview-note">暂无成功观察</p>
                  )}
                {(coverageNotices.length > 0 || overview.observedAt) && (
                  <p className="bf-overview-note">
                    {coverageNotices.join("；") || "暂无完整估值"}
                  </p>
                )}
                {diagnostics.length > 0 && (
                  <details className="bf-overview-note">
                    <summary>采集诊断</summary>
                    <div>{diagnostics.join("；")}</div>
                  </details>
                )}
              </>
            )}
          {excludedAccountNames.length > 0 && (
            <p className="bf-overview-note">
              已排除账号 {excludedAccountNames.join("、")}
            </p>
          )}
          {overviewMissing && <p className="bf-overview-note">暂无采集快照</p>}
        </div>
        <div className="bf-overview-daily">{children}</div>
      </div>
      {note}
    </section>
  );
}
