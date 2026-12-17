import { useId, useRef, useState } from "react";
import type { KeyboardEvent, ReactNode } from "react";
import {
  MASKED_AMOUNT,
  maskDiagnostic,
  useAmountsHidden,
} from "../../shared/amountPrivacy";
import { displayTime } from "../../shared/displayTime";
import { Button, Panel } from "../../shared/ui/components";
import { numberClass, percent, useDashboardAmounts } from "./format";
import { shiftDate, shiftMonth } from "./model";
import type { AccountOption, Calendar, Daily } from "./model";
import {
  HistoryComparisonDetails,
  HistoryPointNote,
} from "./HistoryDisclosure";
import { OverviewDialog } from "./OverviewDialog";
import { TodayStatus } from "./OverviewReadings";
import { OverviewSegments } from "./OverviewSegments";
import "./performance.css";

const modes = ["金额", "百分比"] as const;
const calendarSteps: Record<string, number> = {
  ArrowLeft: -1,
  ArrowRight: 1,
  ArrowUp: -7,
  ArrowDown: 7,
};

interface Props {
  calendar: Calendar | null;
  accounts?: AccountOption[];
  today?: Daily | null;
  todayDetailDisabled?: boolean;
  historicalSummary?: boolean;
  month: string;
  minMonth: string;
  latestDate: string;
  selectedDay: string | null;
  onMonth: (month: string) => void;
  onDay: (date: string | null) => void;
  dayNote: string;
  dayDiagnostics: (day: Daily, inProgress: boolean) => string[];
  notice?: ReactNode;
  todayNotice?: ReactNode;
}

export function OverviewCalendar({
  calendar,
  accounts = [],
  today,
  todayDetailDisabled = false,
  historicalSummary = false,
  month,
  minMonth,
  latestDate,
  selectedDay,
  onMonth,
  onDay,
  dayNote,
  dayDiagnostics,
  notice,
  todayNotice,
}: Props) {
  const hidden = useAmountsHidden();
  const { signedAmount, signedUsd } = useDashboardAmounts();
  const [mode, setMode] = useState<(typeof modes)[number]>("金额");
  const [focusedDay, setFocusedDay] = useState<string | null>(null);
  const noteId = useId();
  const headingId = useId();
  const heading = useRef<HTMLHeadingElement>(null);
  const grid = useRef<HTMLDivElement>(null);
  const latestMonth = latestDate.slice(0, 7);
  const [year, monthNumber] = month.split("-").map(Number);
  const firstDate = month + "-01";
  const weekdayOffset =
    (new Date(firstDate + "T00:00:00Z").getUTCDay() + 6) % 7;
  const lastDate = shiftDate(shiftMonth(month, 1) + "-01", -1);
  const dayCount = Number(lastDate.slice(-2));
  const cellCount = Math.ceil((weekdayOffset + dayCount) / 7) * 7;
  const daysByDate = new Map(
    calendar?.days
      .filter(
        ({ date }) =>
          date >= firstDate && date <= lastDate && date <= latestDate,
      )
      .map((day) => [day.date, day]),
  );
  if (
    today &&
    month === latestMonth &&
    (historicalSummary || !daysByDate.has(latestDate))
  ) {
    daysByDate.set(latestDate, today);
  }
  const latestDay = daysByDate.get(latestDate);
  const latestObservation =
    latestDay?.closingValuation?.targetAt ?? latestDay?.observedAt;
  const detailDates = new Set(daysByDate.keys());
  if (todayDetailDisabled) detailDates.delete(latestDate);
  else if (todayNotice && month === latestMonth) detailDates.add(latestDate);
  const tabbableDay =
    focusedDay && detailDates.has(focusedDay)
      ? focusedDay
      : [...detailDates].sort()[0];
  const selectedToday = selectedDay === latestDate;
  // 已结束日月历中的今日占位只用于日期导航。
  const calendarDay =
    selectedDay && !(selectedToday && historicalSummary)
      ? daysByDate.get(selectedDay)
      : undefined;
  const activeDay = (selectedToday ? today : null) ?? calendarDay;
  const detailNotice = selectedToday ? todayNotice : null;
  const previous = selectedDay ? shiftDate(selectedDay, -1) : null;
  const next = selectedDay ? shiftDate(selectedDay, 1) : null;
  const canGoBack = previous !== null && previous >= minMonth + "-01";
  const canGoForward =
    next !== null &&
    next <= latestDate &&
    !(next === latestDate && todayDetailDisabled);
  const showAmount = !hidden && mode === "金额";
  const independent = calendar?.independentSnapshots;
  const monthly =
    (independent ? calendar?.pnlUsd : calendar?.recordedPnlSumUsd) ?? null;
  const monthlyRate = calendar?.returnRate ?? null;

  function moveDay(event: KeyboardEvent<HTMLButtonElement>, date: string) {
    const step = calendarSteps[event.key];
    if (!step || event.altKey || event.ctrlKey || event.metaKey) return;
    event.preventDefault();
    for (
      let target = shiftDate(date, step);
      target >= firstDate && target <= lastDate;
      target = shiftDate(target, step)
    ) {
      if (!detailDates.has(target)) continue;
      grid.current
        ?.querySelector<HTMLButtonElement>(`[data-date="${target}"]`)
        ?.focus();
      return;
    }
  }

  function openAdjacent(date: string) {
    const targetMonth = date.slice(0, 7);
    if (targetMonth !== month) onMonth(targetMonth);
    onDay(date);
  }

  function closeDetail() {
    onDay(null);
    const returnDate =
      focusedDay && detailDates.has(focusedDay)
        ? focusedDay
        : selectedDay && detailDates.has(selectedDay)
          ? selectedDay
          : tabbableDay;
    const returnDay = grid.current?.querySelector<HTMLButtonElement>(
      `[data-date="${returnDate}"]:enabled`,
    );
    (returnDay ?? heading.current)?.focus();
  }

  return (
    <Panel
      as="article"
      className="calendar overview-calendar"
      aria-labelledby={headingId}
    >
      <div className="overview-calendar-head bf-overview-between">
        <div className="overview-calendar-title">
          <h2 id={headingId} ref={heading} tabIndex={-1}>
            每日盈亏日历
          </h2>
          <div className="overview-month">
            <button
              type="button"
              aria-label="上个月"
              disabled={month <= minMonth}
              onClick={() => onMonth(shiftMonth(month, -1))}
            >
              上月
            </button>
            <span aria-live="polite">
              {year}年{monthNumber}月
            </span>
            <button
              type="button"
              aria-label="下个月"
              disabled={month >= latestMonth}
              onClick={() => onMonth(shiftMonth(month, 1))}
            >
              下月
            </button>
          </div>
        </div>
        <OverviewSegments
          label="每日盈亏显示方式"
          options={hidden ? ["百分比"] : modes}
          value={hidden ? "百分比" : mode}
          onChange={setMode}
        />
      </div>
      {(!selectedDay || activeDay) && notice}
      <div
        className="overview-calendar-grid"
        ref={grid}
        role="group"
        aria-label={`${year} 年 ${monthNumber} 月`}
        aria-describedby={noteId}
      >
        {Array.from("一二三四五六日", (day) => (
          <span className="overview-weekday" key={day}>
            周{day}
          </span>
        ))}
        {Array.from({ length: cellCount }, (_, index) => {
          const dayNumber = index - weekdayOffset + 1;
          if (dayNumber < 1 || dayNumber > dayCount) {
            return (
              <span
                className="overview-day-blank"
                key={index}
                aria-hidden="true"
              />
            );
          }
          const date = `${month}-${String(dayNumber).padStart(2, "0")}`;
          const day = daysByDate.get(date);
          const value = (showAmount ? day?.pnlUsd : day?.returnRate) ?? null;
          const text = showAmount ? signedAmount(value) : percent(value);
          const inProgress = date === latestDate;
          const reading =
            value === null ? "无数据" : showAmount ? signedUsd(value) : text;
          const estimated = day?.comparison?.estimated && value !== null;
          return (
            <button
              type="button"
              className="overview-day"
              key={date}
              data-date={date}
              aria-current={inProgress ? "date" : undefined}
              disabled={!detailDates.has(date)}
              tabIndex={date === tabbableDay ? 0 : -1}
              onFocus={() => setFocusedDay(date)}
              onKeyDown={(event) => moveDay(event, date)}
              onClick={() => {
                setFocusedDay(date);
                onDay(date);
              }}
              aria-label={`${date} ${showAmount ? "每日盈亏" : "当日收益率"} ${reading}${estimated ? " 含估算" : ""}${inProgress ? " 进行中" : ""}`}
            >
              <span>
                {date.slice(5)}
                {estimated && <small> 估</small>}
              </span>
              <strong
                className={
                  value === null ? "overview-muted" : numberClass(value)
                }
              >
                {text}
              </strong>
            </button>
          );
        })}
      </div>
      <div className="overview-calendar-foot bf-overview-between">
        <span id={noteId}>
          {independent ? "历史日按北京时间 23:45 估值。" : "按北京时间结算。"}
          使用方向键选择日期，按回车查看明细。
        </span>
        {latestObservation && (
          <span>
            今日
            <TodayStatus observedAt={latestObservation} />
          </span>
        )}
        {independent && !showAmount && (
          <span>
            月度估算收益率{" "}
            <strong className={numberClass(monthlyRate)}>
              {percent(monthlyRate)}
            </strong>
          </span>
        )}
        {showAmount && (
          <span>
            {independent
              ? "月度估算盈亏"
              : historicalSummary && month === latestMonth
                ? "已结束日合计"
                : "已记录日合计"}{" "}
            <strong className={numberClass(monthly)}>
              {signedUsd(monthly)}
            </strong>
          </span>
        )}
      </div>
      <HistoryComparisonDetails
        comparison={calendar?.comparison}
        accounts={accounts}
        label="月度收益范围"
      />
      {selectedDay && (
        <OverviewDialog
          title={<span aria-live="polite">{selectedDay} · 每日明细</span>}
          onClose={closeDetail}
        >
          <div
            className="overview-day-navigation"
            role="group"
            aria-label="切换日期"
          >
            <Button
              aria-disabled={!canGoBack}
              onClick={() => canGoBack && openAdjacent(previous)}
            >
              前一天
            </Button>
            <Button
              aria-disabled={!canGoForward}
              onClick={() => canGoForward && openAdjacent(next)}
            >
              后一天
            </Button>
          </div>
          {detailNotice}
          {activeDay ? (
            <OverviewDayReadings
              daily={activeDay}
              accounts={accounts}
              inProgress={selectedToday}
              note={dayNote}
              diagnostics={dayDiagnostics(activeDay, selectedToday)}
            />
          ) : (
            !detailNotice &&
            (notice ?? <p className="overview-note">当日暂无明细</p>)
          )}
        </OverviewDialog>
      )}
    </Panel>
  );
}

function OverviewDayReadings({
  daily,
  accounts,
  inProgress,
  note,
  diagnostics,
}: {
  daily: Daily;
  accounts: AccountOption[];
  inProgress: boolean;
  note: string;
  diagnostics: string[];
}) {
  const hidden = useAmountsHidden();
  const { usd, signedAmount } = useDashboardAmounts();
  const values = [
    ["期初资产", usd(daily.openingUsd)],
    ["净流入", signedAmount(daily.netFlowUsd)],
    ["资产变化", signedAmount(daily.assetChangeUsd)],
    ["当日盈亏", signedAmount(daily.pnlUsd), numberClass(daily.pnlUsd)],
    ["当日收益率", percent(daily.returnRate), numberClass(daily.returnRate)],
    [
      inProgress && !daily.independentSnapshots ? "截至采集时资产" : "期末资产",
      usd(daily.closingUsd),
    ],
  ];
  return (
    <>
      {inProgress && (
        <p className="overview-note">
          <TodayStatus
            observedAt={daily.closingValuation?.targetAt ?? daily.observedAt}
          />
        </p>
      )}
      <p className="overview-note">{note}</p>
      <HistoryPointNote label="期初" point={daily.openingValuation} />
      <HistoryPointNote label="期末" point={daily.closingValuation} />
      {!daily.independentSnapshots && daily.openingEstimatedAt && (
        <p className="overview-note">
          期初采用 {displayTime(daily.openingEstimatedAt)} 的回补估算。
        </p>
      )}
      {!daily.independentSnapshots && daily.closingEstimatedAt && (
        <p className="overview-note">
          期末按 {displayTime(daily.closingEstimatedAt)}{" "}
          的历史行情和停采前持仓估算，合约已计入成交和资金费。
        </p>
      )}
      <dl className="overview-daily-detail">
        {values.map(([label, text, tone]) => (
          <div className="kv bf-overview-between" key={label}>
            <dt>{label}</dt>
            <dd>
              <b className={text === MASKED_AMOUNT ? undefined : tone}>
                {text}
              </b>
            </dd>
          </div>
        ))}
      </dl>
      <HistoryComparisonDetails
        comparison={daily.comparison}
        accounts={accounts}
      />
      {diagnostics.map((diagnostic) => (
        <p key={diagnostic} className="overview-note">
          {hidden ? maskDiagnostic(diagnostic) : diagnostic}
        </p>
      ))}
    </>
  );
}
