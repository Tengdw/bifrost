import { useId, useState } from "react";
import type { ReactNode } from "react";
import { color, graphic } from "echarts/core";
import palette from "../../ledger.module.css";
import { maskDiagnostic, useAmountsHidden } from "../../shared/amountPrivacy";
import { displayTime } from "../../shared/displayTime";
import { chartColors } from "../../shared/ui/chartColors";
import { Chart } from "./Chart";
import type { ChartOption } from "./Chart";
import { percent, useDashboardAmounts } from "./format";
import { shiftDate } from "./model";
import type { AccountOption, Daily, Performance } from "./model";
import {
  missingDailyReturn,
  missingEquity,
  OverviewReading,
  TodayStatus,
} from "./OverviewReadings";
import {
  comparisonLabel,
  HistoryComparisonDetails,
  valuationLabel,
} from "./HistoryDisclosure";
import { OverviewSegments } from "./OverviewSegments";
import "./performance.css";

const ranges = [7, 30, 90] as const;
const scopeChangeReason = "日初和期末的采集范围不同";

interface Props {
  performance: Performance | null;
  accounts?: AccountOption[];
  historicalSummary?: boolean;
  today?: Daily | null;
  range: number;
  latestDate: string;
  onRange: (range: number) => void;
  formatRange?: (range: number) => string;
  estimateNote?: string;
  notice?: ReactNode;
}

export function OverviewTrend({
  performance,
  accounts = [],
  historicalSummary = false,
  today: dailyToday,
  range,
  latestDate,
  onRange,
  formatRange = (days) => `${days} 天`,
  estimateNote,
  notice,
}: Props) {
  const hidden = useAmountsHidden();
  const { usd, signedAmount, signedUsd, usdAmount } = useDashboardAmounts();
  const [metricIndex, setMetricIndex] = useState(0);
  const headingId = useId();
  const metrics = [
    {
      label: "资产走势",
      field: "closingUsd",
      format: usd,
      empty: "暂无权益数据",
    },
    {
      label: "每日资产变化",
      field: "assetChangeUsd",
      format: signedAmount,
      empty: "暂无可比的期初和期末权益",
    },
    {
      label: "每日收益额",
      field: "pnlUsd",
      format: signedAmount,
      empty: "暂无可靠收益数据",
    },
    {
      label: "每日收益率",
      field: "returnRate",
      format: percent,
      empty: "暂无可靠收益数据",
    },
  ] as const;
  const metric = metrics[hidden ? metrics.length - 1 : metricIndex];
  const historyDays = performance?.days ?? [];
  // 今日点和月历复用同一读数。补入今日后，已结束日的摘要不再适用。
  const appendedToday =
    historicalSummary && performance && dailyToday?.date === latestDate
      ? dailyToday
      : null;
  const from = appendedToday
    ? shiftDate(latestDate, 1 - range)
    : performance?.from;
  const to = appendedToday ? latestDate : performance?.to;
  const days =
    appendedToday && from
      ? [
          ...historyDays.filter(
            ({ date }) => date >= from && date < latestDate,
          ),
          appendedToday,
        ]
      : historyDays;
  const summary = appendedToday ? null : performance;
  const pnl = summary?.pnlUsd ?? null;
  const returnRate = summary?.returnRate ?? null;
  const netFlow = summary?.netFlowUsd ?? null;
  const today = days.find((day) => day.date === latestDate);
  const values = days.map((day) => day[metric.field]);
  const pointLabels = days.map((day) => {
    const value = day[metric.field];
    const inProgress = day.date === latestDate;
    const detail =
      value === null
        ? missingPoint(day, metric.field, inProgress)
        : metric.format(value);
    return [
      day.date,
      metric.label,
      hidden ? maskDiagnostic(detail) : detail,
      inProgress && "进行中",
      day.closingValuation ? displayTime(day.closingValuation.targetAt) : null,
      day.closingValuation ? valuationLabel(day.closingValuation) : null,
      metric.field !== "closingUsd" &&
        day.openingValuation &&
        valuationLabel(day.openingValuation) &&
        "期初含估算",
      metric.field !== "closingUsd" &&
        day.comparison &&
        comparisonLabel(day.comparison, accounts),
      !day.independentSnapshots && day.closingEstimatedAt
        ? `期末回补估算 ${displayTime(day.closingEstimatedAt)}`
        : !day.independentSnapshots &&
          day.observedAt &&
          displayTime(day.observedAt),
      !day.independentSnapshots &&
        metric.field !== "closingUsd" &&
        day.openingEstimatedAt &&
        "期初含回补估算",
      !day.independentSnapshots &&
        metric.field === "closingUsd" &&
        (day.equityScopeChanged ??
          day.returnMissingReason === scopeChangeReason) &&
        scopeChangeReason,
    ]
      .filter(Boolean)
      .join(" · ");
  });
  const isEquity = metric.field === "closingUsd";
  const isRate = metric.field === "returnRate";
  const option: ChartOption = {
    color: [chartColors[0]],
    grid: { left: 4, right: 16, top: 12, bottom: 3, containLabel: true },
    tooltip: {
      trigger: "axis",
      renderMode: "richText",
      confine: true,
      formatter: (params) => {
        const point = Array.isArray(params) ? params[0] : params;
        return pointLabels[point?.dataIndex] ?? "";
      },
    },
    xAxis: {
      type: "category",
      data: days.map(({ date }) => date.slice(5)),
      boundaryGap: true,
      axisTick: { show: false },
      axisLine: { lineStyle: { color: palette.border } },
      axisLabel: {
        fontSize: 11,
        color: palette.muted,
        margin: 10,
        interval: Math.ceil(range / 10) - 1,
        showMaxLabel: true,
        hideOverlap: true,
      },
    },
    yAxis: {
      type: "value",
      scale: isEquity,
      boundaryGap: ["5%", "5%"],
      splitNumber: 5,
      axisLabel: {
        fontSize: 11,
        color: palette.muted,
        formatter: (value: number) =>
          isRate
            ? percent(String(value), 1, false)
            : usdAmount(String(value)).replace(/\.0+$/, ""),
      },
      splitLine: { lineStyle: { color: palette.border } },
    },
    series: [
      {
        type: "line",
        data: values.map((value) => (value === null ? null : Number(value))),
        connectNulls: false,
        showSymbol:
          values.length === 1 || values.some((value) => value === null),
        showAllSymbol: true,
        symbolSize: 5,
        lineStyle: { width: 2.8 },
        areaStyle: isEquity
          ? {
              color: new graphic.LinearGradient(0, 0, 0, 1, [
                { offset: 0, color: color.modifyAlpha(chartColors[0], 0.15) },
                { offset: 1, color: color.modifyAlpha(chartColors[0], 0) },
              ]),
            }
          : undefined,
      },
    ],
  };
  const reason = summary?.coverage.reasons.at(-1);

  return (
    <section className="bf-overview-trend" aria-labelledby={headingId}>
      <div className="bf-overview-between">
        <h2 id={headingId}>资产走势</h2>
        <OverviewSegments
          label="时间范围"
          options={ranges}
          value={range}
          format={formatRange}
          onChange={onRange}
        />
      </div>
      <div className="overview-metrics" role="group" aria-label="走势指标">
        {metrics.map(({ label, field }, index) =>
          hidden && field !== "returnRate" ? null : (
            <button
              type="button"
              key={field}
              aria-pressed={metric.field === field}
              onClick={hidden ? undefined : () => setMetricIndex(index)}
            >
              {label}
            </button>
          ),
        )}
        <span>{isRate ? "%" : "USD"}</span>
      </div>
      <div className="overview-line">
        {notice ??
          (values.every((value) => value === null) ? (
            <p className="overview-empty">{performance ? metric.empty : "—"}</p>
          ) : (
            <Chart
              option={option}
              label={`${metric.label}，最近 ${range} 天`}
              pointLabels={pointLabels}
            />
          ))}
      </div>
      {performance && (
        <>
          <dl
            className="overview-returns"
            aria-label={`近 ${range} 天收益摘要`}
          >
            <OverviewReading
              label="区间盈亏"
              value={pnl}
              text={signedUsd(pnl)}
            />
            <OverviewReading
              label="区间收益率"
              value={returnRate}
              text={percent(returnRate)}
            />
            <OverviewReading
              label="区间净流入"
              value={netFlow}
              text={signedUsd(netFlow)}
            />
          </dl>
          {estimateNote && (
            <div className="overview-trend-foot bf-overview-between">
              {today && (
                <TodayStatus
                  observedAt={
                    today.closingValuation?.targetAt ?? today.observedAt
                  }
                />
              )}
              <span>
                {historicalSummary && !appendedToday && "区间摘要 "}
                {from} — {to}
              </span>
            </div>
          )}
          <HistoryComparisonDetails
            comparison={summary?.comparison}
            accounts={accounts}
            label="区间收益范围"
          />
          {appendedToday ? (
            <p className="overview-note">
              总览批次不可用，暂无含今日的区间汇总。
            </p>
          ) : reason ? (
            <p className="overview-note">
              {hidden ? maskDiagnostic(reason) : reason}
            </p>
          ) : pnl === null || returnRate === null ? (
            <p className="overview-note">
              {pnl === null ? "缺少可比的区间权益" : "缺少可比的区间收益率基准"}
            </p>
          ) : null}
        </>
      )}
      {estimateNote && <p className="overview-note">{estimateNote}</p>}
    </section>
  );
}

function missingPoint(
  day: Daily,
  field: "closingUsd" | "assetChangeUsd" | "pnlUsd" | "returnRate",
  inProgress: boolean,
) {
  if (field === "closingUsd") {
    return inProgress ? "暂无今日权益" : "暂无日终权益";
  }
  if (field === "assetChangeUsd") {
    return (
      missingEquity(day, inProgress) ??
      day.returnMissingReason ??
      "缺少可比权益"
    );
  }
  return missingDailyReturn(day, inProgress) ?? "暂无可靠收益数据";
}
