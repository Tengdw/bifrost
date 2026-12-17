import { useState } from "react";
import type { ReactNode } from "react";
import { ConfigProvider } from "antd";
import { bifrostTheme } from "../../theme";
import { useDashboardAmounts } from "./format";
import { Panel } from "../../shared/ui/components";
import { AccountRange } from "./AccountRange";
import { OverviewCalendar } from "./OverviewCalendar";
import {
  missingDailyReturn,
  missingEquity,
  OverviewReading,
} from "./OverviewReadings";
import { HistoryComparisonDetails } from "./HistoryDisclosure";
import { OverviewTrend } from "./OverviewTrend";
import { OverviewDistribution } from "./OverviewDistribution";
import { OverviewHeading, OverviewSummary } from "./OverviewSummary";
import type { CoverageAccount } from "../../shared/coverageMessages";
import type {
  AccountOption,
  Calendar,
  Daily,
  DashboardSelection,
  Overview,
  Performance,
} from "./model";
import "./dashboard.css";

export { bifrostTheme };

function newAccountNote(daily: Daily | null, accounts: AccountOption[]) {
  if (!daily?.newAccountIds?.length || daily.independentSnapshots) return null;
  const names = daily.newAccountIds.map(
    (id) => accounts.find((account) => account.id === id)?.name,
  );
  const label = names.every((name) => name)
    ? names.join("、")
    : `${names.length} 个账号`;
  return `新增账号 ${label} 暂未计入当日资产变化和盈亏，从绑定次日起有可比数据时计入。`;
}

interface Props {
  selection: DashboardSelection;
  onSelect: (selection: DashboardSelection) => void;
  accounts: AccountOption[];
  coverageAccounts?: ReadonlyMap<string, CoverageAccount>;
  overview: Overview | null;
  overviewMissing?: boolean;
  excludedAccountNames?: string[];
  today: Daily | null;
  todayDetailDisabled?: boolean;
  historicalSummaries?: boolean;
  performance: Performance | null;
  calendar: Calendar | null;
  minMonth: string;
  latestDate: string;
  notices?: ReactNode;
  todayNotice?: ReactNode;
  performanceNotice?: ReactNode;
  calendarNotice?: ReactNode;
}

export function Dashboard({
  selection,
  onSelect,
  accounts,
  coverageAccounts,
  overview,
  overviewMissing = false,
  excludedAccountNames = [],
  today,
  todayDetailDisabled,
  historicalSummaries = false,
  performance,
  calendar,
  minMonth,
  latestDate,
  notices,
  todayNotice,
  performanceNotice,
  calendarNotice,
}: Props) {
  const { signedUsd } = useDashboardAmounts();
  const { account, range, month } = selection;
  const allAccountsExcluded =
    excludedAccountNames.length > 0 && overview?.accounts.length === 0;
  const todayAccountNote = newAccountNote(today, accounts);
  const [selectedDay, setSelectedDay] = useState<string | null>(null);
  const [otherExpanded, setOtherExpanded] = useState(false);

  return (
    <ConfigProvider theme={bifrostTheme}>
      <main className="frame dashboard">
        <OverviewHeading>
          <AccountRange
            accounts={accounts}
            account={account}
            onChange={(value) => {
              setSelectedDay(null);
              setOtherExpanded(false);
              onSelect({ ...selection, account: value });
            }}
          />
        </OverviewHeading>
        {notices}
        <div className="bf-overview-panels">
          <Panel as="article" padded className="bf-overview-equity">
            <OverviewSummary
              overview={overview}
              excludedAccountNames={excludedAccountNames}
              coverageAccounts={coverageAccounts}
              overviewMissing={overviewMissing}
            >
              <p className="today-status">
                今日 · 进行中{today?.openingEstimatedAt && " · 期初为回补估算"}
                {today?.comparison?.estimated && " · 含估算权益"}
              </p>
              <dl className="bf-overview-today">
                <OverviewReading
                  label="资产变化"
                  value={today?.assetChangeUsd ?? null}
                  text={signedUsd(today?.assetChangeUsd ?? null)}
                  missing={
                    today
                      ? (missingEquity(today, true) ??
                        today.returnMissingReason ??
                        "暂无当日资产变化")
                      : null
                  }
                />
                <OverviewReading
                  label="净流入"
                  value={today?.netFlowUsd ?? null}
                  text={signedUsd(today?.netFlowUsd ?? null)}
                  missing={null}
                />
                <OverviewReading
                  label="盈亏"
                  value={today?.pnlUsd ?? null}
                  text={signedUsd(today?.pnlUsd ?? null)}
                  missing={
                    today
                      ? (missingDailyReturn(today, true) ?? "暂无可靠当日盈亏")
                      : null
                  }
                />
              </dl>
              <HistoryComparisonDetails
                comparison={today?.comparison}
                accounts={accounts}
                label="今日收益范围"
              />
              {todayNotice}
              {todayAccountNote && (
                <p className="hero-reason">{todayAccountNote}</p>
              )}
            </OverviewSummary>
            <OverviewTrend
              performance={performance}
              accounts={accounts}
              historicalSummary={historicalSummaries}
              today={today}
              range={range}
              latestDate={latestDate}
              onRange={(range) => onSelect({ ...selection, range })}
              estimateNote="盈亏和收益率按权益快照估算，未扣除期间充提。"
              notice={performanceNotice}
            />
          </Panel>
          <OverviewDistribution
            overview={overview}
            allAccountsExcluded={allAccountsExcluded}
            expanded={otherExpanded}
            onExpand={() => setOtherExpanded((value) => !value)}
          />
        </div>
        <OverviewCalendar
          calendar={calendar}
          accounts={accounts}
          historicalSummary={historicalSummaries}
          today={today}
          todayDetailDisabled={todayDetailDisabled}
          month={month}
          minMonth={minMonth}
          latestDate={latestDate}
          selectedDay={selectedDay}
          onMonth={(month) => onSelect({ ...selection, month })}
          onDay={setSelectedDay}
          notice={calendarNotice}
          todayNotice={todayNotice}
          dayNote="金额均以美元计价。盈亏和收益率按权益快照估算，尚未扣除期间充提。"
          dayDiagnostics={(day, inProgress) => {
            const missing =
              missingDailyReturn(day, inProgress) ??
              (day.pnlUsd === null || day.returnRate === null
                ? "暂无可靠收益数据"
                : null);
            return [newAccountNote(day, accounts), missing].filter(
              (reason): reason is string => reason !== null,
            );
          }}
        />
      </main>
    </ConfigProvider>
  );
}
