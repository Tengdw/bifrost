import { useEffect, useId, useRef, useState } from "react";
import type { KeyboardEvent, ReactNode } from "react";
import { graphic } from "echarts/core";
import { symbolAllocation } from "../../web/src/features/dashboard/allocation";
import { Chart } from "../../web/src/features/dashboard/Chart";
import type { ChartOption } from "../../web/src/features/dashboard/Chart";
import { numberClass, percent, useDashboardAmounts } from "../../web/src/features/dashboard/format";
import { accountOptions, shiftDate, shiftMonth } from "../../web/src/features/dashboard/model";
import type {
  Amount,
  Calendar,
  Daily,
  Overview as OverviewData,
  Performance,
} from "../../web/src/features/dashboard/model";
import { orderedScopes, scopeLabel } from "../../web/src/shared/accountScopes";
import {
  MASKED_AMOUNT,
  maskDiagnostic,
  setAmountsHidden,
  useAmountsHidden,
} from "../../web/src/shared/amountPrivacy";
import { displayTime } from "../../web/src/shared/displayTime";
import { accounts, latestDate, minMonth, previewData } from "./data";
import type { PreviewScenario } from "./data";
import { chartColors, groupColor } from "./chartColors";
import "./overview.css";

const latestMonth = latestDate.slice(0, 7);
const ranges = [7, 30, 90] as const;
const allocationModes = ["按标的", "按钱包"] as const;
const calendarModes = ["金额", "收益率"] as const;

const calendarSteps: Record<string, number> = {
  ArrowLeft: -1,
  ArrowRight: 1,
  ArrowUp: -7,
  ArrowDown: 7,
};

function Segments<T extends string | number>({
  label,
  options,
  value,
  onChange,
  format = String,
}: {
  label: string;
  options: readonly T[];
  value: T;
  onChange: (value: T) => void;
  format?: (value: T) => string;
}) {
  const name = useId();
  return (
    <div className="overview-segments" role="group" aria-label={label}>
      {options.map((option) => (
        <label key={option}>
          <input type="radio" name={name} checked={option === value} onChange={() => onChange(option)} />
          <span>{format(option)}</span>
        </label>
      ))}
    </div>
  );
}

function Reading({ label, amount, text }: { label: string; amount: Amount; text: string }) {
  return (
    <div>
      <dt className="muted">{label}</dt>
      <dd>
        <strong className={text === MASKED_AMOUNT ? "" : numberClass(amount)}>{text}</strong>
      </dd>
    </div>
  );
}

function Trend({
  performance,
  range,
  onRange,
}: {
  performance: Performance;
  range: (typeof ranges)[number];
  onRange: (range: (typeof ranges)[number]) => void;
}) {
  const hidden = useAmountsHidden();
  const { usd, signedAmount, usdAmount } = useDashboardAmounts();
  const [metricIndex, setMetricIndex] = useState(0);
  const metrics = [
    { label: "资产走势", field: "closingUsd", format: usd },
    { label: "每日资产变化", field: "assetChangeUsd", format: signedAmount },
    { label: "每日收益额", field: "pnlUsd", format: signedAmount },
    { label: "每日收益率", field: "returnRate", format: percent },
  ] as const;
  const metric = metrics[hidden ? metrics.length - 1 : metricIndex];
  const { days } = performance;
  const values = days.map((day) => day[metric.field]);
  const descriptions = days.map((day, index) => {
    const value = values[index];
    const detail = value === null ? day.returnMissingReason || "暂无数据" : metric.format(value);
    const status = day.date === latestDate ? "进行中" : "";
    return [
      `${day.date} · ${metric.label}`,
      hidden ? maskDiagnostic(detail) : detail,
      [status, day.observedAt && displayTime(day.observedAt)].filter(Boolean).join(" · "),
    ].filter(Boolean);
  });
  const points = descriptions.map((description) => description.join(" · "));
  const option: ChartOption = {
    color: [chartColors[0]],
    grid: { left: 4, right: 16, top: 12, bottom: 3, containLabel: true },
    tooltip: {
      trigger: "axis",
      renderMode: "richText",
      confine: true,
      formatter: (params) => {
        const point = Array.isArray(params) ? params[0] : params;
        return descriptions[point?.dataIndex]?.join("\n") ?? "";
      },
    },
    xAxis: {
      type: "category",
      data: days.map(({ date }) => date.slice(5)),
      boundaryGap: false,
      axisTick: { show: false },
      axisLine: { lineStyle: { color: "#E4E4E7" } },
      axisLabel: {
        fontSize: 11,
        color: "#71717A",
        margin: 10,
        interval: Math.ceil(range / 10) - 1,
        showMaxLabel: true,
        hideOverlap: true,
      },
    },
    yAxis: {
      type: "value",
      scale: metric.field === "closingUsd",
      splitNumber: 5,
      axisLabel: {
        fontSize: 11,
        color: "#71717A",
        formatter: (value: number) =>
          metric.field === "returnRate"
            ? percent(String(value), 1, false)
            : usdAmount(String(value)).replace(/\.0+$/, ""),
      },
      splitLine: { lineStyle: { color: "#E4E4E7" } },
    },
    series: [
      {
        type: "line",
        data: values.map((value) => (value === null ? null : Number(value))),
        connectNulls: false,
        showSymbol: values.some((value) => value === null),
        showAllSymbol: true,
        symbolSize: 4,
        lineStyle: { width: 2 },
        areaStyle:
          metric.field === "closingUsd"
            ? {
                color: new graphic.LinearGradient(0, 0, 0, 1, [
                  { offset: 0, color: "rgba(53, 100, 197, 0.15)" },
                  { offset: 1, color: "rgba(53, 100, 197, 0)" },
                ]),
              }
            : undefined,
      },
    ],
  };
  const reason = performance.coverage.reasons.at(-1);

  return (
    <section className="overview-trend">
      <div className="between">
        <h2>资产走势</h2>
        <Segments
          label="走势周期切换"
          options={ranges}
          value={range}
          onChange={onRange}
          format={(days) => `${days}天`}
        />
      </div>
      <div className="overview-metrics row" role="group" aria-label="走势指标">
        {metrics.map(({ label, field }, index) =>
          hidden && field !== "returnRate" ? null : (
            <button
              type="button"
              key={field}
              aria-pressed={metric.field === field}
              onClick={() => setMetricIndex(index)}
            >
              {label === "资产走势" ? "权益" : label}
            </button>
          ),
        )}
      </div>
      <div className="overview-line">
        {values.every((value) => value === null) ? (
          <p className="overview-empty muted">暂无可绘制数据</p>
        ) : (
          <Chart option={option} label={`${metric.label}，最近 ${range} 天`} pointLabels={points} />
        )}
      </div>
      <dl className="overview-returns muted" aria-label={`近 ${range} 天收益摘要`}>
        <Reading label="区间盈亏" amount={performance.pnlUsd} text={signedAmount(performance.pnlUsd)} />
        <Reading label="区间收益率" amount={performance.returnRate} text={percent(performance.returnRate)} />
        <Reading
          label="区间净流入"
          amount={performance.netFlowUsd}
          text={signedAmount(performance.netFlowUsd)}
        />
      </dl>
      {reason && <p className="overview-note muted">{hidden ? maskDiagnostic(reason) : reason}</p>}
    </section>
  );
}

function Distribution({
  data,
  expanded,
  onExpand,
  onDetails,
}: {
  data: OverviewData;
  expanded: boolean;
  onExpand: () => void;
  onDetails: () => void;
}) {
  const { usd, usdAmount } = useDashboardAmounts();
  const [mode, setMode] = useState<(typeof allocationModes)[number]>("按标的");
  const smallListId = useId();
  const symbols = symbolAllocation(data);
  const bySymbol = mode === "按标的";
  const pricedOnly = bySymbol && symbols.pricedOnly;
  const groups = bySymbol ? symbols.groups : data.wallets;
  const entries = groups.map((group) => ({
    ...group,
    color:
      group !== symbols.other && group.share !== null
        ? groupColor(bySymbol ? group.name : group.key, bySymbol)
        : "#A1A1AA",
  }));
  const slices = entries.filter(({ share }) => share !== null);
  const anyNegative = entries.some(({ share, valueUsd }) =>
    [share, valueUsd].some((value) => numberClass(value) === "negative"),
  );
  const drawable =
    !anyNegative &&
    (pricedOnly || slices.length === groups.length) &&
    slices.some(({ share }) => numberClass(share) === "positive");
  const donut: ChartOption = {
    tooltip: {
      trigger: "item",
      renderMode: "richText",
      confine: true,
      formatter: (params) => {
        const slice = slices[Array.isArray(params) ? params[0]?.dataIndex : params.dataIndex];
        return slice ? `${slice.name}\n${usd(slice.valueUsd)} · ${percent(slice.share, 2, false)}` : "";
      },
    },
    series: [
      {
        type: "pie",
        radius: ["63%", "88%"],
        label: { show: false },
        itemStyle: { borderWidth: 1, borderColor: "#FFFFFF" },
        data: slices.map(({ key, name, share, color }) => ({
          id: key,
          name,
          value: Number(share),
          itemStyle: { color },
        })),
      },
    ],
  };

  return (
    <article className="panel padded overview-distribution">
      <div className="between">
        <h2>资产分布</h2>
        <Segments label="持仓维度切换" options={allocationModes} value={mode} onChange={setMode} />
      </div>
      {pricedOnly && (
        <p className="overview-note muted">按已估值范围 · 本批小计 {usd(data.pricedSubtotalUsd)}</p>
      )}
      <div className="overview-ring">
        {drawable ? (
          <>
            <Chart option={donut} label={pricedOnly ? "按标的的已估值范围占比" : `${mode}的美元估值占比`} />
            <div className="overview-ring-total">
              <span className="muted">{pricedOnly ? "已估值范围" : "持仓总额"}</span>
              <strong>{usdAmount(pricedOnly ? data.pricedSubtotalUsd : data.totalUsd)}</strong>
              <span className="muted">USD</span>
            </div>
          </>
        ) : (
          <p className="overview-empty muted">
            {anyNegative
              ? "含负值，见分组明细"
              : !pricedOnly && data.totalUsd === null
                ? "占比待完整估值"
                : "暂无可绘制占比"}
          </p>
        )}
      </div>
      <ul className="overview-legend" role="list" aria-label="分组金额与占比">
        {entries.map(({ key, name, valueUsd, share, color }) => {
          const other = bySymbol && key === symbols.other?.key;
          return (
            <li key={key} className="overview-legend-entry">
              <i aria-hidden="true" style={{ backgroundColor: color }} />
              {other ? (
                <button type="button" aria-expanded={expanded} aria-controls={smallListId} onClick={onExpand}>
                  其他
                </button>
              ) : (
                <span>{name}</span>
              )}
              <em className="muted">{percent(share, 2, false)}</em>
              <b>{usdAmount(valueUsd)}</b>
              {other && (
                <ul id={smallListId} className="overview-other" hidden={!expanded}>
                  {symbols.small.map((item) => (
                    <li className="overview-legend-entry" key={item.key}>
                      <span>{item.name}</span>
                      <em className="muted">{percent(item.share, 2, false)}</em>
                      <b>{usdAmount(item.valueUsd)}</b>
                    </li>
                  ))}
                </ul>
              )}
            </li>
          );
        })}
      </ul>
      <div className="overview-detail-link">
        <button type="button" className="link" aria-label="查看账号分布" onClick={onDetails}>
          查看账号明细
        </button>
      </div>
    </article>
  );
}

function PnlCalendar({
  calendar,
  onMonth,
  onDay,
}: {
  calendar: Calendar;
  onMonth: (month: string) => void;
  onDay: (date: string) => void;
}) {
  const hidden = useAmountsHidden();
  const { signedAmount, signedUsd } = useDashboardAmounts();
  const [mode, setMode] = useState<(typeof calendarModes)[number]>("金额");
  const [focusedDay, setFocusedDay] = useState<string | null>(null);
  const noteId = useId();
  const { month } = calendar;
  const [year, monthNumber] = month.split("-").map(Number);
  const firstDate = `${month}-01`;
  const weekdayOffset = (new Date(`${firstDate}T00:00:00Z`).getUTCDay() + 6) % 7;
  const lastDate = shiftDate(`${shiftMonth(month, 1)}-01`, -1);
  const dayCount = Number(lastDate.slice(-2));
  const cellCount = Math.ceil((weekdayOffset + dayCount) / 7) * 7;
  const daysByDate = new Map(calendar.days.map((day) => [day.date, day]));
  const latestObservation = daysByDate.get(latestDate)?.observedAt;
  const tabbableDay = focusedDay !== null && daysByDate.has(focusedDay) ? focusedDay : calendar.days[0]?.date;
  const showAmount = !hidden && mode === "金额";

  function moveDay(event: KeyboardEvent<HTMLButtonElement>, date: string) {
    const step = calendarSteps[event.key];
    if (!step || event.altKey || event.ctrlKey || event.metaKey) return;
    event.preventDefault();
    for (
      let next = shiftDate(date, step);
      next >= firstDate && next <= lastDate;
      next = shiftDate(next, step)
    ) {
      if (!daysByDate.has(next)) continue;
      event.currentTarget.parentElement?.querySelector<HTMLButtonElement>(`[data-date="${next}"]`)?.focus();
      return;
    }
  }

  return (
    <section className="panel overview-calendar">
      <div className="overview-calendar-head between">
        <div className="row">
          <h2>每日盈亏日历</h2>
          <div className="row overview-month">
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
        <Segments
          label="每日盈亏显示方式"
          options={hidden ? ["收益率"] : calendarModes}
          value={hidden ? "收益率" : mode}
          onChange={setMode}
        />
      </div>
      <div
        className="overview-calendar-grid"
        role="group"
        aria-label={`${year} 年 ${monthNumber} 月`}
        aria-describedby={noteId}
      >
        {Array.from("一二三四五六日", (day) => (
          <span className="overview-weekday muted" key={day}>
            周{day}
          </span>
        ))}
        {Array.from({ length: cellCount }, (_, index) => {
          const dayNumber = index - weekdayOffset + 1;
          if (dayNumber < 1 || dayNumber > dayCount)
            return <span className="overview-day-blank" key={index} aria-hidden="true" />;
          const date = `${month}-${String(dayNumber).padStart(2, "0")}`;
          const day = daysByDate.get(date);
          const value = (showAmount ? day?.pnlUsd : day?.returnRate) ?? null;
          const text = showAmount ? signedAmount(value) : percent(value);
          const inProgress = date === latestDate;
          const reading = value === null ? "无数据" : showAmount ? signedUsd(value) : text;
          return (
            <button
              type="button"
              className="overview-day"
              key={index}
              data-date={date}
              aria-current={inProgress ? "date" : undefined}
              disabled={!day}
              tabIndex={date === tabbableDay ? 0 : -1}
              onFocus={() => setFocusedDay(date)}
              onKeyDown={(event) => moveDay(event, date)}
              onClick={() => onDay(date)}
              aria-label={`${date} ${showAmount ? "每日盈亏" : "当日收益率"} ${reading}${inProgress ? " 进行中" : ""}`}
            >
              <span>{date.slice(5)}</span>
              <strong className={value === null ? "muted" : numberClass(value)}>{text}</strong>
            </button>
          );
        })}
      </div>
      <div className="overview-calendar-foot between muted">
        <span id={noteId}>按北京时间结算。使用方向键选择日期，按回车查看明细。</span>
        {latestObservation && (
          <span>
            今日进行中 · <time dateTime={latestObservation}>{displayTime(latestObservation)}</time>
          </span>
        )}
        {showAmount && (
          <span>
            已记录日合计{" "}
            <b className={numberClass(calendar.recordedPnlSumUsd)}>{signedUsd(calendar.recordedPnlSumUsd)}</b>
          </span>
        )}
      </div>
    </section>
  );
}

function DetailDialog({
  title,
  onClose,
  children,
  wide = false,
}: {
  title: string;
  onClose: () => void;
  children: ReactNode;
  wide?: boolean;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const titleId = useId();

  useEffect(() => {
    dialog.current?.showModal();
  }, []);

  return (
    <dialog
      className={wide ? "overview-dialog overview-dialog-wide" : "overview-dialog"}
      ref={dialog}
      aria-labelledby={titleId}
      onCancel={onClose}
      onClick={(event) => {
        if (event.target === event.currentTarget) {
          event.currentTarget.close();
          onClose();
        }
      }}
    >
      <div className="padded overview-dialog-content">
        <div className="between">
          <h2 id={titleId}>{title}</h2>
          <button
            aria-label="Close"
            autoFocus
            onClick={() => {
              dialog.current?.close();
              onClose();
            }}
          >
            关闭
          </button>
        </div>
        {children}
      </div>
    </dialog>
  );
}

function AccountDetails({ data }: { data: OverviewData }) {
  const { usdAmount } = useDashboardAmounts();
  const columns = orderedScopes(data.accounts.flatMap(({ wallets }) => wallets.map(({ key }) => key)));

  return (
    <div
      className="table-scroll overview-account-table"
      tabIndex={0}
      role="region"
      aria-label="各账号钱包明细"
    >
      <table>
        <thead>
          <tr>
            <th scope="col">账号</th>
            {columns.map((key) => (
              <th scope="col" key={key}>
                {scopeLabel(key)}
              </th>
            ))}
            <th scope="col">总值</th>
          </tr>
        </thead>
        <tbody>
          {data.accounts.map(({ id, name, wallets, totalUsd }) => (
            <tr key={id}>
              <th scope="row">{name}</th>
              {columns.map((key) => (
                <td key={key}>{usdAmount(wallets.find((wallet) => wallet.key === key)?.valueUsd)}</td>
              ))}
              <td>{usdAmount(totalUsd)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function DailyDetails({ daily }: { daily: Daily }) {
  const hidden = useAmountsHidden();
  const { usd, signedAmount } = useDashboardAmounts();
  const inProgress = daily.date === latestDate;
  const values = [
    { label: "期初资产", text: usd(daily.openingUsd) },
    { label: "净流入", text: signedAmount(daily.netFlowUsd) },
    { label: "资产变化", text: signedAmount(daily.assetChangeUsd) },
    { label: "当日盈亏", text: signedAmount(daily.pnlUsd), tone: numberClass(daily.pnlUsd) },
    { label: "当日收益率", text: percent(daily.returnRate), tone: numberClass(daily.returnRate) },
    { label: inProgress ? "截至采集时资产" : "期末资产", text: usd(daily.closingUsd) },
  ];

  return (
    <>
      {inProgress && (
        <p className="overview-note muted">
          进行中
          {daily.observedAt && (
            <>
              {" "}
              · <time dateTime={daily.observedAt}>{displayTime(daily.observedAt)}</time>
            </>
          )}
        </p>
      )}
      <p className="overview-note muted">金额均以美元计价，示例外部资金流按日初计入。</p>
      <dl className="overview-daily-detail">
        {values.map(({ label, text, tone }) => (
          <div className="between" key={label}>
            <dt>{label}</dt>
            <dd className={text === MASKED_AMOUNT ? undefined : tone}>{text}</dd>
          </div>
        ))}
      </dl>
      {daily.coverage.reasons.length > 0 && (
        <p className="overview-note muted">
          {daily.coverage.reasons.map((reason) => (hidden ? maskDiagnostic(reason) : reason)).join("；")}
        </p>
      )}
    </>
  );
}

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
  const { usd, signedAmount } = useDashboardAmounts();
  const [range, setRange] = useState<(typeof ranges)[number]>(30);
  const [month, setMonth] = useState(latestMonth);
  const [openDay, setOpenDay] = useState<string | null>(null);
  const [showAccounts, setShowAccounts] = useState(false);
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
  const { overview, today, performance, calendar } = previewData({ account, range, month }, scenario);
  const activeDay = calendar.days.find(({ date }) => date === openDay);
  const partial = overview.totalUsd === null && overview.pricedSubtotalUsd !== null;
  const action = hidden ? "显示" : "隐藏";
  const todayReason =
    today.returnMissingReason &&
    (hidden ? maskDiagnostic(today.returnMissingReason) : today.returnMissingReason);

  return (
    <div className="overview">
      <div className="hero overview-top">
        <div className="between overview-heading">
          <h1>资产分析</h1>
          <div className="row overview-filters">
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
            {overview.observedAt && (
              <span className="muted">
                北京时间 <time dateTime={overview.observedAt}>{displayTime(overview.observedAt)}</time>
              </span>
            )}
          </div>
        </div>
        <div className="overview-panels">
          <article className="panel padded overview-equity" aria-label="最新采集摘要">
            <div className="overview-equity-summary">
              <div>
                <h2 className="overview-worth-label muted">{partial ? "已估值小计" : "最新权益"}</h2>
                <div className="row overview-worth-row">
                  <strong className="worth">{usd(overview.totalUsd ?? overview.pricedSubtotalUsd)}</strong>
                  <span className="muted">USD</span>
                  <button
                    type="button"
                    aria-label={`${action}金额和数量`}
                    aria-pressed={hidden}
                    onClick={() => setAmountsHidden(!hidden)}
                  >
                    {action}
                  </button>
                </div>
              </div>
              <dl className="overview-today">
                <Reading
                  label="今日资产变化"
                  amount={today.assetChangeUsd}
                  text={signedAmount(today.assetChangeUsd)}
                />
                <Reading label="净流入" amount={today.netFlowUsd} text={signedAmount(today.netFlowUsd)} />
                <Reading label="今日盈亏" amount={today.pnlUsd} text={signedAmount(today.pnlUsd)} />
              </dl>
            </div>
            <p className="overview-note muted">今日进行中 · {todayReason ?? "示例外部资金流按日初计入。"}</p>
            <Trend performance={performance} range={range} onRange={setRange} />
          </article>
          <Distribution
            data={overview}
            expanded={otherExpanded}
            onExpand={() => setOtherExpanded(!otherExpanded)}
            onDetails={() => setShowAccounts(true)}
          />
        </div>
      </div>
      <PnlCalendar calendar={calendar} onMonth={setMonth} onDay={setOpenDay} />
      {showAccounts && (
        <DetailDialog title="账号资产分布 · USD" wide onClose={() => setShowAccounts(false)}>
          <AccountDetails data={overview} />
        </DetailDialog>
      )}
      {activeDay && (
        <DetailDialog title={`${activeDay.date} · 每日明细`} onClose={() => setOpenDay(null)}>
          <DailyDetails daily={activeDay} />
        </DetailDialog>
      )}
    </div>
  );
}
