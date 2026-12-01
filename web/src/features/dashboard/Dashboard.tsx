import {
  MASKED_AMOUNT,
  maskDiagnostic,
  setAmountsHidden,
  useAmountsHidden,
} from "../../shared/amountPrivacy";
import { useId, useState } from "react";
import type { KeyboardEvent, ReactNode } from "react";
import { Button, ConfigProvider, Modal, Segmented, Select, Table } from "antd";
import { color, graphic } from "echarts/core";
import type { LineSeriesOption } from "echarts/charts";
import { bifrostTheme, ledgerColors } from "../../theme";
import { displayTime } from "../../shared/displayTime";
import { symbolAllocation } from "./allocation";
import { Chart } from "./Chart";
import type { ChartOption } from "./Chart";
import { numberClass, percent, useDashboardAmounts } from "./format";
import { accountOptions, shiftDate, shiftMonth } from "./model";
import { orderedScopes, scopeLabel } from "../../shared/accountScopes";
import { coverageMessages } from "../../shared/coverageMessages";
import type { CoverageAccount } from "../../shared/coverageMessages";
import type {
  AccountCollection,
  AccountOption,
  AllocationGroup,
  Amount,
  Calendar,
  Daily,
  DashboardSelection,
  Overview,
  Performance,
} from "./model";
import brand from "./brand.png";
import "./dashboard.css";

export { bifrostTheme };

const { tones } = ledgerColors;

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

export function Masthead({
  children,
  homeHref = "/",
}: {
  children?: ReactNode;
  homeHref?: string;
}) {
  return (
    <header className="masthead">
      <div className="frame mast">
        <a className="brand" href={homeHref} aria-label="Bifrost 资产工作台">
          <img src={brand} alt="" />
          Bifrost
          <span className="divider" />
          <span className="workspace">资产工作台</span>
        </a>
        {children}
      </div>
    </header>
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
  navigation?: ReactNode;
  preview?: boolean;
}

export function Dashboard({
  selection,
  onSelect,
  accounts,
  coverageAccounts = new Map(),
  overview,
  overviewMissing = false,
  excludedAccountNames = [],
  today,
  performance,
  calendar,
  minMonth,
  latestDate,
  notices,
  navigation,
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
  const hasFallback =
    overview?.accounts.some((row) => row.collection?.source === "fallback") ??
    false;
  const affectedAccounts = overview?.accounts.filter(
    (row) =>
      row.collection &&
      (row.collection.source === "fallback" || row.totalUsd === null),
  );
  const hasCollectionDetails = overview?.accounts.some((row) => row.collection);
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
  const periodReason = performance?.coverage.reasons.at(-1);
  const maxMonth = latestDate.slice(0, 7);
  const visibilityAction = hidden ? "显示金额和数量" : "隐藏金额和数量";
  const [selectedMetric, setMetric] = useState(0);
  const [calendarMode, setCalendarMode] = useState<"金额" | "百分比">("金额");
  const [selectedDay, setSelectedDay] = useState<string | null>(null);
  const [focusedDay, setFocusedDay] = useState<string | null>(null);
  const [accountDetails, setAccountDetails] = useState(false);
  const [allocationMode, setAllocationMode] = useState<"按标的" | "按钱包">(
    "按标的",
  );
  const [otherExpanded, setOtherExpanded] = useState(false);
  const otherId = useId();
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

  const symbols = symbolAllocation(overview);
  const bySymbol = allocationMode === "按标的";
  const groups: AllocationGroup[] = bySymbol
    ? symbols.groups
    : (overview?.wallets ?? []);
  const pricedDistribution = bySymbol && symbols.pricedOnly;
  const accountScopes = orderedScopes(
    overview?.accounts.flatMap((row) => row.wallets.map(({ key }) => key)) ??
      [],
  );
  const hasNegativeGroup = groups.some(
    ({ share, valueUsd }) =>
      numberClass(share) === "negative" || numberClass(valueUsd) === "negative",
  );
  const chartGroups = groups.flatMap((group, index) =>
    group.share === null
      ? []
      : [{ group, share: group.share, color: tones[index % tones.length] }],
  );
  const hasDistribution =
    (pricedDistribution || chartGroups.length === groups.length) &&
    !hasNegativeGroup &&
    chartGroups.some(({ share }) => numberClass(share) === "positive");
  const allocationEmpty = hasNegativeGroup
    ? "含负值，见分组明细"
    : !pricedDistribution && overview?.totalUsd === null
      ? "占比待完整估值"
      : "暂无可绘制占比";
  const donut: ChartOption = {
    tooltip: {
      trigger: "item",
      renderMode: "richText",
      confine: true,
      formatter: (params) => {
        const entry =
          chartGroups[
            Array.isArray(params) ? params[0].dataIndex : params.dataIndex
          ];
        return entry
          ? entry.group.name +
              "\n" +
              usd(entry.group.valueUsd) +
              " · " +
              percent(entry.share, 2, false)
          : "";
      },
    },
    series: [
      {
        type: "pie",
        radius: ["75%", "96%"],
        label: { show: false },
        itemStyle: {
          borderWidth: 3,
          borderColor: ledgerColors.surface,
          borderRadius: 4,
        },
        data: chartGroups.map(({ group, share, color }) => ({
          id: group.key,
          name: group.name,
          value: Number(share),
          itemStyle: { color },
        })),
      },
    ],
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
      <Masthead homeHref={preview ? "./index.html" : "/"}>
        {preview ? (
          <span className="demo">
            <i />
            示例数据
          </span>
        ) : (
          navigation
        )}
      </Masthead>
      <main className="frame dashboard">
        <div className="intro">
          <div>
            <h1>资产分析</h1>
          </div>
          <div className="filters">
            <label>
              账户范围
              <Select
                aria-label="账户范围"
                value={account}
                onChange={(value) => {
                  setSelectedDay(null);
                  setOtherExpanded(false);
                  onSelect({ ...selection, account: value });
                }}
                options={accountOptions(accounts)}
              />
            </label>
            <span>
              计价币种 <b>USD</b>
            </span>
          </div>
        </div>
        {notices}
        <section className="hero" aria-label="最新采集摘要">
          <div className="hero-equity">
            <h2>{equityTitle}</h2>
            {overview?.observedAt && (
              <p className="stamp">
                观察时间{" "}
                <time dateTime={overview.observedAt}>
                  {displayTime(overview.observedAt)}
                </time>
              </p>
            )}
            <div className="worth-row">
              <strong className="worth">
                {usd(overview?.totalUsd ?? overview?.pricedSubtotalUsd ?? null)}
              </strong>
              <button
                type="button"
                className="amount-visibility"
                title={visibilityAction}
                aria-label={visibilityAction}
                onClick={() => setAmountsHidden(!hidden)}
              >
                <svg
                  aria-hidden="true"
                  width="18"
                  height="18"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="1.7"
                  strokeLinecap="round"
                  strokeLinejoin="round"
                >
                  {hidden ? (
                    <path d="m3 3 18 18M10.6 5.1A12 12 0 0 1 22 12a17 17 0 0 1-3.2 4.2M6.4 6.4A17 17 0 0 0 2 12s3.6 7 10 7c1.6 0 3.1-.4 4.5-1.1" />
                  ) : (
                    <>
                      <path d="M2 12s3.6-7 10-7 10 7 10 7-3.6 7-10 7S2 12 2 12Z" />
                      <circle cx="12" cy="12" r="3" />
                    </>
                  )}
                </svg>
              </button>
            </div>
            {partialEquity && hasFallback && (
              <p className="hero-reason">含上次估值</p>
            )}
            {hasFallback && !overview?.observedAt && (
              <p className="hero-reason">本批暂无成功观察</p>
            )}
            {affectedAccounts && affectedAccounts.length > 0 && (
              <ul className="hero-account-sources" aria-label="账号估值来源">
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
            {overview?.totalUsd === null && !allAccountsExcluded && (
              <>
                {!overview.observedAt &&
                  !hasObservedPartialEarn &&
                  !hasFallback && <p className="hero-reason">暂无成功观察</p>}
                {(coverageNotices.length > 0 || overview.observedAt) && (
                  <p className="hero-reason">
                    {coverageNotices.join("；") || "暂无完整估值"}
                  </p>
                )}
                {diagnostics.length > 0 && (
                  <details className="hero-reason">
                    <summary>采集诊断</summary>
                    <div>{diagnostics.join("；")}</div>
                  </details>
                )}
              </>
            )}
            {excludedAccountNames.length > 0 && (
              <p className="hero-reason">
                已排除账号 {excludedAccountNames.join("、")}
              </p>
            )}
            {overviewMissing && <p className="hero-reason">暂无采集快照</p>}
          </div>
          <div>
            <p className="today-status">今日 · 进行中</p>
            <dl className="hero-periods">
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
          </div>
        </section>
        <div className="dashboard-charts">
          <article className="panel trends">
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
          </article>
          <article className="panel allocation">
            <div className="sectionHead">
              <h2>资产分布</h2>
              <Segmented
                size="small"
                aria-label="资产分布分组"
                value={allocationMode}
                onChange={setAllocationMode}
                options={["按标的", "按钱包"]}
              />
            </div>
            {(pricedDistribution || hasFallback) && (
              <p className="allocation-basis">
                {pricedDistribution && "按已估值范围"}
                {pricedDistribution &&
                  overview?.pricedSubtotalUsd != null &&
                  ` · ${hasFallback ? "小计" : "本批小计"} ${usd(overview.pricedSubtotalUsd)}`}
                {hasFallback &&
                  (pricedDistribution ? " · 含上次估值" : "含上次估值")}
              </p>
            )}
            <div className="ring">
              {hasDistribution ? (
                <Chart
                  option={donut}
                  label={
                    pricedDistribution
                      ? "按标的的已估值范围占比"
                      : allocationMode + "的美元估值占比"
                  }
                />
              ) : (
                <div className="ring-empty">
                  <span>
                    {overview && !allAccountsExcluded ? allocationEmpty : "—"}
                  </span>
                </div>
              )}
            </div>
            <ul className="allocation-legend" aria-label="分组金额与占比">
              {groups.map((group, index) => (
                <li className="legend" key={group.key}>
                  <i
                    aria-hidden="true"
                    style={{ background: tones[index % tones.length] }}
                  />
                  {group === symbols.other ? (
                    <button
                      className="legend-toggle"
                      aria-expanded={otherExpanded}
                      aria-controls={otherId}
                      onClick={() => setOtherExpanded((value) => !value)}
                    >
                      其他{" "}
                      <span aria-hidden="true">
                        {otherExpanded ? "▴" : "▾"}
                      </span>
                    </button>
                  ) : (
                    <span className="legend-name">{group.name}</span>
                  )}
                  <b>
                    <AllocationAmount
                      value={group.valueUsd}
                      subtotal={bySymbol ? undefined : group.pricedSubtotalUsd}
                      format={usd}
                    />
                  </b>
                  <em>{percent(group.share, 2, false)}</em>
                  {group === symbols.other && (
                    <ul
                      className="other-symbols"
                      id={otherId}
                      hidden={!otherExpanded}
                    >
                      {symbols.small.map((item) => (
                        <li className="legend" key={item.key}>
                          <span className="legend-name">{item.name}</span>
                          <b>{usd(item.valueUsd)}</b>
                          <em>{percent(item.share, 2, false)}</em>
                        </li>
                      ))}
                    </ul>
                  )}
                </li>
              ))}
            </ul>
            {!allAccountsExcluded && (
              <button
                className="detail"
                onClick={() => setAccountDetails(true)}
              >
                查看账号分布 <span>↗</span>
              </button>
            )}
          </article>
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
        <footer>
          <span>Bifrost / 资产分析</span>
          <span>{preview ? "示例估值 · " : ""}USD · UTC+8</span>
        </footer>
      </main>
      <Modal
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
      <Modal
        open={accountDetails}
        title="账号资产分布 · USD"
        footer={null}
        width={hasCollectionDetails ? 860 : 760}
        onCancel={() => setAccountDetails(false)}
      >
        <Table
          pagination={false}
          size="small"
          scroll={{ x: hasCollectionDetails ? 780 : 600 }}
          rowKey="id"
          dataSource={overview?.accounts ?? []}
          locale={{ emptyText: "暂无采集数据" }}
          columns={[
            { title: "账号", dataIndex: "name" },
            ...(hasCollectionDetails
              ? [
                  {
                    title: "本批更新",
                    key: "collection",
                    render: (_: unknown, row: Overview["accounts"][number]) =>
                      row.collection && (
                        <AccountUpdate collection={row.collection} />
                      ),
                  },
                ]
              : []),
            ...accountScopes.map((key) => ({
              title: scopeLabel(key),
              key,
              align: "right" as const,
              render: (_: unknown, row: Overview["accounts"][number]) => {
                const wallet = row.wallets.find((wallet) => wallet.key === key);
                return (
                  <AllocationAmount
                    value={wallet?.valueUsd}
                    subtotal={wallet?.pricedSubtotalUsd}
                    format={usdAmount}
                  />
                );
              },
            })),
            {
              title: "总值",
              dataIndex: "totalUsd",
              align: "right",
              render: (total: Amount, row: Overview["accounts"][number]) => (
                <AllocationAmount
                  value={total}
                  subtotal={row.collection?.pricedSubtotalUsd}
                  format={usdAmount}
                />
              ),
            },
          ]}
        />
      </Modal>
    </ConfigProvider>
  );
}

function AllocationAmount({
  value,
  subtotal,
  format,
}: {
  value?: Amount;
  subtotal?: Amount;
  format: (value: Amount) => string;
}) {
  return (
    <>
      <span>{format(value ?? subtotal ?? null)}</span>
      {value == null && subtotal != null && (
        <small className="allocation-subtotal">已估值小计</small>
      )}
    </>
  );
}

function AccountUpdate({ collection }: { collection: AccountCollection }) {
  const {
    currentStatus,
    expectedWallets,
    observedWallets,
    source,
    sourceObservedAt,
  } = collection;
  const missing = orderedScopes(
    expectedWallets.filter((wallet) => !observedWallets.includes(wallet)),
  );
  const updated = expectedWallets.length - missing.length;
  const label =
    currentStatus === "complete"
      ? "已更新"
      : currentStatus === "unavailable"
        ? "未更新"
        : missing.length
          ? `部分更新 ${updated}/${expectedWallets.length}`
          : "已采集估值不全";
  return (
    <div className="account-collection" data-status={currentStatus}>
      <strong>{label}</strong>
      {missing.length > 0 && (
        <div className="account-collection-note">
          缺失钱包 {missing.map(scopeLabel).join("、")}
        </div>
      )}
      {source === "fallback" && sourceObservedAt && (
        <div className="account-collection-note">
          沿用估值{" "}
          <time dateTime={sourceObservedAt}>
            {displayTime(sourceObservedAt)}
          </time>
        </div>
      )}
    </div>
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
