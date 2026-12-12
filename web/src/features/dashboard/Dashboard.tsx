import {
  MASKED_AMOUNT,
  maskDiagnostic,
  useAmountsHidden,
} from "../../shared/amountPrivacy";
import { useId, useState } from "react";
import type { KeyboardEvent, ReactNode } from "react";
import { Button, ConfigProvider, Modal, Segmented } from "antd";
import { color, graphic } from "echarts/core";
import type { LineSeriesOption } from "echarts/charts";
import { bifrostTheme, ledgerColors } from "../../theme";
import { displayTime } from "../../shared/displayTime";
import { Chart } from "./Chart";
import type { ChartOption } from "./Chart";
import { numberClass, percent, useDashboardAmounts } from "./format";
import { shiftDate, shiftMonth } from "./model";
import { Panel } from "../../shared/ui/components";
import { AccountRange } from "./AccountRange";
import { OverviewDistribution } from "./OverviewDistribution";
import { OverviewHeading, OverviewSummary } from "./OverviewSummary";
import type { CoverageAccount } from "../../shared/coverageMessages";
import type {
  AccountOption,
  Amount,
  Calendar,
  Daily,
  DashboardSelection,
  Overview,
  Performance,
} from "./model";
import "./dashboard.css";

export { bifrostTheme };

const calendarShortcuts: Record<string, number> = {
  ArrowLeft: -1,
  ArrowRight: 1,
  ArrowUp: -7,
  ArrowDown: 7,
};

function newAccountNote(daily: Daily | null, accounts: AccountOption[]) {
  if (!daily?.newAccountIds?.length) return null;
  const names = daily.newAccountIds.map(
    (id) => accounts.find((account) => account.id === id)?.name,
  );
  const label = names.every((name) => name)
    ? names.join("、")
    : `${names.length} 个账号`;
  return `新增账号 ${label} 暂未计入当日资产变化和盈亏，从绑定次日起有可比数据时计入。`;
}

function missingEquity(daily: Daily, inProgress: boolean) {
  if (daily.assetChangeUsd !== null) return null;
  if (daily.newAccountIds?.length && daily.returnMissingReason)
    return daily.returnMissingReason;
  if (daily.closingUsd === null)
    return inProgress ? "今日权益不完整" : "日终权益不完整";
  if (daily.openingUsd === null) return "日初权益不完整";
  return null;
}

function missingDailyReturn(daily: Daily, inProgress: boolean) {
  if (daily.pnlUsd !== null && daily.returnRate !== null) return null;
  return (
    missingEquity(daily, inProgress) ?? (daily.returnMissingReason || null)
  );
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
  performance: Performance | null;
  calendar: Calendar | null;
  minMonth: string;
  latestDate: string;
  notices?: ReactNode;
  preview?: boolean;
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
  performance,
  calendar,
  minMonth,
  latestDate,
  notices,
  preview = false,
}: Props) {
  const hidden = useAmountsHidden();
  const { usdAmount, usd, signedAmount, signedUsd } = useDashboardAmounts();
  const metrics = [
    { label: "资产走势", key: "closingUsd", format: usd },
    { label: "每日资产变化", key: "assetChangeUsd", format: signedAmount },
    { label: "每日收益额", key: "pnlUsd", format: signedAmount },
    { label: "每日收益率", key: "returnRate", format: percent },
  ] as const;
  const { account, range, month } = selection;
  const allAccountsExcluded =
    excludedAccountNames.length > 0 && overview?.accounts.length === 0;
  const todayAccountNote = newAccountNote(today, accounts);
  const periodReason = performance?.coverage.reasons.at(-1);
  const maxMonth = latestDate.slice(0, 7);
  const [selectedMetric, setMetric] = useState(0);
  const [calendarMode, setCalendarMode] = useState<"金额" | "百分比">("金额");
  const [selectedDay, setSelectedDay] = useState<string | null>(null);
  const [focusedDay, setFocusedDay] = useState<string | null>(null);
  const [otherExpanded, setOtherExpanded] = useState(false);
  const calendarNoteId = useId();

  const metric = hidden ? metrics.length - 1 : selectedMetric;
  const showAmount = !hidden && calendarMode === "金额";
  const monthly = calendar?.recordedPnlSumUsd ?? null;
  const [year, monthNumber] = month.split("-").map(Number);
  const monthStart = new Date(month + "-01T00:00:00Z");
  const offset = (monthStart.getUTCDay() + 6) % 7;
  const daysInMonth = Number(
    shiftDate(shiftMonth(month, 1) + "-01", -1).slice(-2),
  );
  const days = new Map(calendar?.days.map((row) => [row.date, row]));
  if (today && !days.has(latestDate)) days.set(latestDate, today);
  const active =
    selectedDay === latestDate
      ? (today ?? days.get(latestDate))
      : selectedDay
        ? days.get(selectedDay)
        : undefined;
  const calendarDays = Array.from({ length: daysInMonth }, (_, index) => {
    const date = month + "-" + String(index + 1).padStart(2, "0");
    return { date, row: date <= latestDate ? days.get(date) : undefined };
  });
  const tabbableDay =
    calendarDays.find(({ date, row }) => row && date === focusedDay)?.date ??
    calendarDays.find(({ row }) => row)?.date;
  const view = metrics[metric];
  const points = performance?.days ?? [];
  const todayPoint = points.find(({ date }) => date === latestDate);
  const dates = points.map(({ date }) => date.slice(5).replace("-", "/"));
  const values = points.map((row) => row[view.key]);
  const scopeChangeReason = "日初和期末的采集范围不同";
  const scopeChanges = points.map(
    (row) =>
      view.key === "closingUsd" &&
      (row.equityScopeChanged ?? row.returnMissingReason === scopeChangeReason),
  );
  const pointLabels = points.map((row, index) => {
    const value = row[view.key];
    const inProgress = row.date === latestDate;
    const pointDetail =
      value !== null
        ? view.format(value)
        : view.key === "closingUsd"
          ? inProgress
            ? "暂无今日权益"
            : "暂无日终权益"
          : view.key === "assetChangeUsd"
            ? (missingEquity(row, inProgress) ??
              row.returnMissingReason ??
              "缺少可比权益")
            : (missingDailyReturn(row, inProgress) ?? "暂无可靠收益数据");
    const detail = hidden ? maskDiagnostic(pointDetail) : pointDetail;
    const status = inProgress
      ? " · 进行中" +
        (row.observedAt ? " · " + displayTime(row.observedAt) : "")
      : "";
    const scope = scopeChanges[index] ? " · " + scopeChangeReason : "";
    return row.date + " · " + view.label + " · " + detail + status + scope;
  });

  const lineData = values.map((value) =>
    value === null ? null : Number(value),
  );
  const equityLine: LineSeriesOption = {
    type: "line",
    connectNulls: false,
    data: lineData,
    symbolSize: 5,
    showAllSymbol: true,
    showSymbol: values.length === 1 || values.some((value) => value === null),
    lineStyle: { width: 2.8 },
    areaStyle:
      view.key === "closingUsd"
        ? {
            color: new graphic.LinearGradient(0, 0, 0, 1, [
              {
                offset: 0,
                color: color.modifyAlpha(ledgerColors.primary, 0.19),
              },
              {
                offset: 1,
                color: color.modifyAlpha(ledgerColors.primary, 0),
              },
            ]),
          }
        : undefined,
  };
  const line: ChartOption = {
    color: [ledgerColors.primary],
    grid: { left: 5, top: 16, bottom: 3, right: 14, containLabel: true },
    tooltip: {
      trigger: "axis",
      renderMode: "richText",
      confine: true,
      formatter: (params) => {
        const first = Array.isArray(params) ? params[0] : params;
        const index = first?.dataIndex;
        if (index === undefined) return "";
        return pointLabels[index] ?? "";
      },
    },
    xAxis: {
      type: "category",
      boundaryGap: false,
      data: dates,
      axisLine: { show: false },
      axisTick: { show: false },
      axisLabel: {
        color: ledgerColors.muted,
        fontSize: 11,
        margin: 12,
        interval: Math.ceil(range / 5) - 1,
        showMaxLabel: true,
        hideOverlap: true,
      },
    },
    yAxis: {
      type: "value",
      scale: metric === 0,
      splitNumber: 4,
      axisLabel: {
        color: ledgerColors.muted,
        fontSize: 10,
        formatter: (value: number) =>
          view.key === "returnRate"
            ? percent(String(value), 1, false)
            : usdAmount(String(value)),
      },
      splitLine: { lineStyle: { type: "dashed", color: ledgerColors.border } },
    },
    series: [equityLine],
  };

  function moveMonth(delta: number) {
    setSelectedDay(null);
    onSelect({ ...selection, month: shiftMonth(month, delta) });
  }

  function moveDay(event: KeyboardEvent<HTMLButtonElement>, index: number) {
    const step = calendarShortcuts[event.key];
    if (!step || event.altKey || event.ctrlKey || event.metaKey) return;
    event.preventDefault();
    for (
      let target = index + step;
      target >= 0 && target < daysInMonth;
      target += step
    ) {
      if (!calendarDays[target].row) continue;
      const button =
        event.currentTarget.parentElement?.querySelector<HTMLButtonElement>(
          `[data-date="${calendarDays[target].date}"]`,
        );
      button?.focus();
      return;
    }
  }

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
              <p className="today-status">今日 · 进行中</p>
              <dl className="bf-overview-today">
                <SummaryItem
                  label="资产变化"
                  value={today?.assetChangeUsd ?? null}
                  format={signedUsd}
                  missing={
                    today
                      ? (missingEquity(today, true) ??
                        today.returnMissingReason ??
                        "暂无当日资产变化")
                      : null
                  }
                />
                <SummaryItem
                  label="净流入"
                  value={today?.netFlowUsd ?? null}
                  format={signedUsd}
                  missing={null}
                />
                <SummaryItem
                  label="盈亏"
                  value={today?.pnlUsd ?? null}
                  format={signedUsd}
                  missing={
                    today
                      ? (missingDailyReturn(today, true) ?? "暂无可靠当日盈亏")
                      : null
                  }
                />
              </dl>
              {todayAccountNote && (
                <p className="hero-reason">{todayAccountNote}</p>
              )}
            </OverviewSummary>
            <section className="trends bf-overview-trend">
              <div className="sectionHead">
                <h2>收益表现</h2>
                <Segmented
                  aria-label="时间范围"
                  value={range}
                  onChange={(value) => onSelect({ ...selection, range: value })}
                  options={[7, 30, 90].map((value) => ({
                    value,
                    label: value + " 天",
                  }))}
                />
              </div>
              <dl className="trend-periods">
                <SummaryItem
                  label={`近 ${range} 天收益额`}
                  value={performance?.pnlUsd ?? null}
                  format={signedUsd}
                  missing={
                    performance ? (periodReason ?? "缺少可比的区间权益") : null
                  }
                />
                <SummaryItem
                  label="区间收益率"
                  value={performance?.returnRate ?? null}
                  format={percent}
                  missing={
                    performance?.pnlUsd != null
                      ? (periodReason ?? "缺少可比的区间收益率基准")
                      : null
                  }
                />
                <SummaryItem
                  label="区间净流入"
                  value={performance?.netFlowUsd ?? null}
                  format={signedUsd}
                  missing={null}
                />
              </dl>
              {!preview && (
                <p className="metric-reason">
                  盈亏和收益率按权益快照估算，未扣除期间充提。
                </p>
              )}
              <div className="metricTabs" role="group" aria-label="走势指标">
                {metrics.map(({ label, key }, index) =>
                  hidden && key !== "returnRate" ? null : (
                    <button
                      key={label}
                      aria-pressed={metric === index}
                      className={metric === index ? "active" : ""}
                      onClick={() => setMetric(index)}
                    >
                      {label}
                    </button>
                  ),
                )}
                <span>{view.key === "returnRate" ? "%" : "USD"}</span>
              </div>
              <div className="line">
                {values.every((value) => value === null) ? (
                  <div className="chart-empty">
                    {performance
                      ? metric === 0
                        ? "暂无权益数据"
                        : view.key === "assetChangeUsd"
                          ? "暂无可比的期初和期末权益"
                          : "暂无可靠收益数据"
                      : "—"}
                  </div>
                ) : (
                  <Chart
                    option={line}
                    label={view.label + "，最近 " + range + " 天"}
                    pointLabels={pointLabels}
                  />
                )}
              </div>
              <div className="lineFoot">
                {todayPoint && <TodayStatus daily={todayPoint} />}
                {performance && (
                  <span>
                    {performance.from} — {performance.to}
                  </span>
                )}
              </div>
            </section>
          </Panel>
          <OverviewDistribution
            overview={overview}
            allAccountsExcluded={allAccountsExcluded}
            expanded={otherExpanded}
            onExpand={() => setOtherExpanded((value) => !value)}
          />
        </div>
        <article className="panel calendar">
          <div className="sectionHead">
            <h2>每日盈亏日历</h2>
            <Segmented
              aria-label="每日盈亏显示方式"
              size="small"
              value={hidden ? "百分比" : calendarMode}
              onChange={setCalendarMode}
              options={hidden ? ["百分比"] : ["金额", "百分比"]}
            />
          </div>
          <div className="monthbar">
            <div>
              <Button
                size="small"
                aria-label="上个月"
                disabled={month <= minMonth}
                onClick={() => moveMonth(-1)}
              >
                ‹
              </Button>
              <b>
                {year} 年 {monthNumber} 月
              </b>
              <Button
                size="small"
                aria-label="下个月"
                disabled={month >= maxMonth}
                onClick={() => moveMonth(1)}
              >
                ›
              </Button>
            </div>
            {showAmount && (
              <span>
                已记录日合计{" "}
                <strong className={numberClass(monthly)}>
                  {signedUsd(monthly)}
                </strong>
              </span>
            )}
          </div>
          <div
            className="days"
            role="group"
            aria-label={`${year} 年 ${monthNumber} 月`}
            aria-describedby={calendarNoteId}
          >
            {"一二三四五六日".split("").map((week) => (
              <div className="weekday" key={week}>
                周{week}
              </div>
            ))}
            {Array.from({ length: offset }, (_, index) => (
              <div key={"blank" + index} />
            ))}
            {calendarDays.map(({ date, row }, index) => {
              const value =
                (showAmount ? row?.pnlUsd : row?.returnRate) ?? null;
              const displayValue = showAmount
                ? signedAmount(value)
                : percent(value);
              const inProgress = date === latestDate;
              return (
                <button
                  key={date}
                  data-date={date}
                  className={
                    "day " + (value === null ? "empty" : numberClass(value))
                  }
                  disabled={!row}
                  tabIndex={date === tabbableDay ? 0 : -1}
                  onFocus={() => setFocusedDay(date)}
                  onKeyDown={(event) => moveDay(event, index)}
                  onClick={() => setSelectedDay(date)}
                  aria-label={
                    date +
                    " " +
                    (showAmount ? "每日盈亏" : "当日收益率") +
                    " " +
                    (value === null
                      ? "无数据"
                      : showAmount
                        ? signedUsd(value)
                        : displayValue) +
                    (inProgress ? " 进行中" : "")
                  }
                >
                  <span>{index + 1}</span>
                  {inProgress && <span className="today-status">进行中</span>}
                  <b>{displayValue}</b>
                </button>
              );
            })}
          </div>
          <p className="note" id={calendarNoteId}>
            按北京时间结算。可用方向键移动焦点，按 Enter 查看明细。
          </p>
          {month === maxMonth && days.get(latestDate)?.observedAt && (
            <p className="note">
              今日 <TodayStatus daily={days.get(latestDate)} />
            </p>
          )}
        </article>
      </main>
      <Modal
        className="dashboard-day-detail"
        open={Boolean(active)}
        title={active ? active.date + " · 每日明细" : ""}
        footer={null}
        onCancel={() => setSelectedDay(null)}
      >
        {active && (
          <DailyDetail
            daily={active}
            accountNote={newAccountNote(active, accounts)}
            inProgress={active.date === latestDate}
            preview={preview}
          />
        )}
      </Modal>
    </ConfigProvider>
  );
}

function SummaryItem({
  label,
  value,
  format,
  missing,
}: {
  label: string;
  value: Amount;
  format: (value: Amount) => string;
  missing: string | null;
}) {
  const hidden = useAmountsHidden();
  const displayValue = format(value);
  return (
    <div className="period">
      <dt>{label}</dt>
      <dd>
        <strong
          className={
            displayValue === MASKED_AMOUNT ? undefined : numberClass(value)
          }
        >
          {displayValue}
        </strong>
        {value === null && missing && (
          <p className="metric-reason">
            {hidden ? maskDiagnostic(missing) : missing}
          </p>
        )}
      </dd>
    </div>
  );
}

function TodayStatus({ daily }: { daily?: Daily }) {
  return (
    <span className="today-status">
      进行中
      {daily?.observedAt && (
        <>
          {" "}
          ·{" "}
          <time dateTime={daily.observedAt}>
            {displayTime(daily.observedAt)}
          </time>
        </>
      )}
    </span>
  );
}

function DailyDetail({
  daily,
  accountNote,
  inProgress,
  preview,
}: {
  daily: Daily;
  accountNote: string | null;
  inProgress: boolean;
  preview: boolean;
}) {
  const hidden = useAmountsHidden();
  const { usd, signedAmount } = useDashboardAmounts();
  const missing =
    missingDailyReturn(daily, inProgress) ??
    (daily.pnlUsd === null || daily.returnRate === null
      ? "暂无可靠收益数据"
      : null);
  const values = [
    ["期初资产", usd(daily.openingUsd)],
    ["净流入", signedAmount(daily.netFlowUsd)],
    ["资产变化", signedAmount(daily.assetChangeUsd)],
    ["当日盈亏", signedAmount(daily.pnlUsd), numberClass(daily.pnlUsd)],
    ["当日收益率", percent(daily.returnRate), numberClass(daily.returnRate)],
    [inProgress ? "截至采集时资产" : "期末资产", usd(daily.closingUsd)],
  ];
  return (
    <>
      {inProgress && (
        <p className="modalNote">
          <TodayStatus daily={daily} />
        </p>
      )}
      <p className="modalNote">
        {preview
          ? "金额均以美元计价，本日外部资金流按日初发生。"
          : "金额均以美元计价。"}
      </p>
      {accountNote && <p className="modalNote">{accountNote}</p>}
      {values.map(([label, value, tone]) => (
        <div className="kv" key={label}>
          <span>{label}</span>
          <b className={value === MASKED_AMOUNT ? undefined : tone}>{value}</b>
        </div>
      ))}
      {missing && (
        <p className="modalNote">
          {hidden ? maskDiagnostic(missing) : missing}
        </p>
      )}
    </>
  );
}
