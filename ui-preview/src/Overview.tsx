import { useState } from "react";
import { Panel } from "../../web/src/shared/ui/components";
import { OverviewCalendar } from "../../web/src/features/dashboard/OverviewCalendar";
import { OverviewDistribution } from "../../web/src/features/dashboard/OverviewDistribution";
import {
  OverviewHeading,
  OverviewSummary,
} from "../../web/src/features/dashboard/OverviewSummary";
import { OverviewReading } from "../../web/src/features/dashboard/OverviewReadings";
import { HistoryComparisonDetails } from "../../web/src/features/dashboard/HistoryDisclosure";
import { OverviewTrend } from "../../web/src/features/dashboard/OverviewTrend";
import { useDashboardAmounts } from "../../web/src/features/dashboard/format";
import { valuationOverview } from "../../web/src/features/dashboard/valuationOverview";
import {
  accountOptions,
  matchesAccount,
} from "../../web/src/features/dashboard/model";
import {
  maskDiagnostic,
  useAmountsHidden,
} from "../../web/src/shared/amountPrivacy";
import { displayTime } from "../../web/src/shared/displayTime";
import { accounts, latestDate, minMonth, previewData } from "./data";
import type { PreviewScenario } from "./data";
import { valuationExample } from "./valuationExample";
import "./overview.css";

const latestMonth = latestDate.slice(0, 7);

export function Overview({
  addedAccounts,
  scenario,
  account,
  onAccount,
}: {
  addedAccounts: { id: string; name: string }[];
  scenario: PreviewScenario;
  account: string;
  onAccount: (account: string) => void;
}) {
  const hidden = useAmountsHidden();
  const { signedAmount } = useDashboardAmounts();
  const [range, setRange] = useState(30);
  const [month, setMonth] = useState(latestMonth);
  const [openDay, setOpenDay] = useState<string | null>(null);
  const [valuationMode, setValuationMode] = useState("legacy");
  const [otherExpanded, setOtherExpanded] = useState(false);
  const added = addedAccounts.find((item) => item.id === account);
  if (added)
    return (
      <>
        <div className="between">
          <h1>资产分析</h1>
          <button onClick={() => onAccount("all")}>返回全部账号</button>
        </div>
        <section className="panel blank-state">
          <h2>{added.name}</h2>
          <p className="muted">新绑定的示例账号暂无历史数据。</p>
          <a href="#/holdings">查看最新采集</a>
        </section>
      </>
    );
  const selectedAccounts = accounts.filter((row) =>
    matchesAccount(account, row),
  );
  const currentValuation =
    valuationMode !== "legacy" || scenario === "independent-history"
      ? valuationExample(
          ["0", "1"],
          (id) => selectedAccounts.some((row) => row.id === id),
          valuationMode === "recovered",
        )
      : undefined;
  const {
    overview: legacyOverview,
    today,
    performance,
    calendar,
  } = previewData({ account, range, month }, scenario, currentValuation);
  const overview = currentValuation
    ? valuationOverview(
        currentValuation,
        new Map(accounts.map(({ id, name }) => [id, name])),
      )
    : legacyOverview;
  const estimateNote = today.independentSnapshots
    ? "盈亏和收益率按权益快照估算，未扣除期间充提。"
    : undefined;
  const todayReason =
    today.returnMissingReason &&
    (hidden
      ? maskDiagnostic(today.returnMissingReason)
      : today.returnMissingReason);

  return (
    <div className="overview">
      <div className="hero overview-top">
        <OverviewHeading>
          <select
            aria-label="账户范围"
            value={account}
            onChange={({ currentTarget }) => {
              setOpenDay(null);
              setOtherExpanded(false);
              onAccount(currentTarget.value);
            }}
          >
            {addedAccounts.map((item) => (
              <option value={item.id} key={item.id}>
                {item.name}
              </option>
            ))}
            {accountOptions(accounts).map(({ value, label }) => (
              <option key={value} value={value}>
                {label}
              </option>
            ))}
          </select>
          <select
            aria-label="独立估值示例"
            value={valuationMode}
            onChange={({ currentTarget }) => {
              setOtherExpanded(false);
              setValuationMode(currentTarget.value);
            }}
          >
            <option value="legacy">当前示例</option>
            <option value="carried">数量与价格沿用</option>
            <option value="recovered">采集恢复</option>
          </select>
          {overview.observedAt && (
            <span className="muted">
              北京时间{" "}
              <time dateTime={overview.observedAt}>
                {displayTime(overview.observedAt)}
              </time>
            </span>
          )}
        </OverviewHeading>
        <div className="bf-overview-panels">
          <Panel as="article" padded className="bf-overview-equity">
            <OverviewSummary
              overview={overview}
              showObservedAt={false}
              note={
                <p className="bf-overview-note">
                  今日进行中 ·{" "}
                  {todayReason ?? estimateNote ?? "示例外部资金流按日初计入。"}
                </p>
              }
            >
              <dl className="bf-overview-today">
                <OverviewReading
                  label="今日资产变化"
                  value={today.assetChangeUsd}
                  text={signedAmount(today.assetChangeUsd)}
                />
                <OverviewReading
                  label="净流入"
                  value={today.netFlowUsd}
                  text={signedAmount(today.netFlowUsd)}
                />
                <OverviewReading
                  label="今日盈亏"
                  value={today.pnlUsd}
                  text={signedAmount(today.pnlUsd)}
                />
              </dl>
              <HistoryComparisonDetails
                comparison={today.comparison}
                accounts={accounts}
                label="今日收益范围"
              />
            </OverviewSummary>
            <OverviewTrend
              performance={performance}
              accounts={accounts}
              estimateNote={estimateNote}
              range={range}
              latestDate={latestDate}
              onRange={setRange}
              formatRange={(days) => `${days}天`}
            />
          </Panel>
          <OverviewDistribution
            overview={overview}
            currencySymbol={false}
            expanded={otherExpanded}
            onExpand={() => setOtherExpanded(!otherExpanded)}
          />
        </div>
      </div>
      <OverviewCalendar
        calendar={calendar}
        accounts={accounts}
        month={month}
        minMonth={minMonth}
        latestDate={latestDate}
        selectedDay={openDay}
        onMonth={setMonth}
        onDay={setOpenDay}
        dayNote={estimateNote ?? "金额均以美元计价，示例外部资金流按日初计入。"}
        dayDiagnostics={(day) => day.coverage.reasons}
      />
    </div>
  );
}
