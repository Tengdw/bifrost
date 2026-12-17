import {
  matchesAccount,
  shiftDate,
  symbolGroups,
} from "../../web/src/features/dashboard/model";
import {
  binanceScopes,
  orderedScopes,
  scopeLabel,
} from "../../web/src/shared/accountScopes";
import type { TimePointValuation } from "../../web/src/api/valuation";
import type {
  AllocationGroup,
  Calendar,
  Coverage,
  Daily,
  DashboardSelection,
  HistoryComparison,
  HistoryValuation,
  Overview,
  Performance,
} from "../../web/src/features/dashboard/model";

export type PreviewScenario =
  "complete" | "missing-price" | "missing-flows" | "independent-history";

const firstDate = "2026-08-19";
export const latestDate = "2026-11-16";
const observedAt = latestDate + "T14:30:00+08:00";
export const minMonth = firstDate.slice(0, 7);

const missingPriceDates = [latestDate, "2026-11-12"];
const missingFlowDates = [latestDate, "2026-11-05"];
const stockShares = 2;
export const stockPriceUSD = 103;
const stockValueCents = stockShares * stockPriceUSD * 100;
const missingStockReason = `主账号美股 ${stockShares} 股缺价`;
const missingFlowReason = "策略账号外部资金流水缺失";

const fixtures = [
  {
    id: "0",
    name: "主账号",
    provider: "binance",
    providerName: "币安",
    scopes: binanceScopes,
    initialBalance: 7_500_000,
    weights: { spot: 0.47, funding: 0.095, earn: 0.31 },
    equityCents: stockValueCents,
  },
  {
    id: "1",
    name: "策略账号",
    provider: "okx",
    providerName: "OKX",
    scopes: ["funding", "earn", "trading"],
    initialBalance: 2_850_000,
    weights: { spot: 0.32, funding: 0.08, earn: 0.13 },
    equityCents: 0,
  },
];

export const accounts = fixtures.map(
  ({ id, name, provider, providerName }) => ({
    id,
    name: name + " · " + providerName,
    provider,
    providerName,
  }),
);

// 金额用整数美分。合成外部资金流在日初发生，当日盈亏在其后计入。
const histories = fixtures.map((account, index) => {
  let balance = account.initialBalance;
  let seed = 354 + index * 248;
  const flows: Record<string, number> = {
    "2026-09-30": 125_000,
    "2026-10-27": index === 0 ? 320_000 : 0,
    "2026-11-05": index === 1 ? -110_000 : 0,
    [latestDate]: index === 1 ? 80_000 : 0,
  };

  return Array.from({ length: 90 }, (_, day) => {
    const date = shiftDate(firstDate, day);
    const opening = balance;
    const flow = flows[date] ?? 0;
    seed = (seed * 48_271) % 2_147_483_647;
    const rate =
      0.0015 +
      0.003 * Math.sin(day * 0.52 + index) +
      0.016 * (seed / 2_147_483_647 - 0.46);
    balance += flow + Math.round((opening + flow) * rate);
    return { date, opening, flow, closing: balance };
  });
});

interface Position {
  wallet: string;
  symbol: string;
  cents: number | null;
}

export function positions(
  index: number,
  scenario: PreviewScenario,
): Position[] {
  const { equityCents, weights } = fixtures[index];
  const closing = histories[index].at(-1)!.closing;
  const spot = Math.round(closing * weights.spot);
  const funding = Math.round(closing * weights.funding);
  const earn = Math.round(closing * weights.earn);
  if (fixtures[index].provider === "okx")
    return [
      { wallet: "funding", symbol: "USDT", cents: funding },
      { wallet: "earn", symbol: "ETH", cents: earn },
      {
        wallet: "trading",
        symbol: "交易账户净权益",
        cents: closing - funding - earn,
      },
    ];
  const bnb = Math.round(closing * 0.004);
  return [
    { wallet: "spot", symbol: "BTC", cents: spot - bnb },
    { wallet: "spot", symbol: "BNB", cents: bnb },
    { wallet: "funding", symbol: "USDT", cents: funding - equityCents },
    {
      wallet: "funding",
      symbol: "MU",
      cents: scenario === "missing-price" && index === 0 ? null : equityCents,
    },
    { wallet: "earn", symbol: "ETH", cents: earn },
    {
      wallet: "usdm",
      symbol: "USDT",
      cents: closing - spot - funding - earn,
    },
  ];
}

function amount(cents: number | null) {
  return cents === null ? null : (cents / 100).toFixed(2);
}

function sum(values: number[]) {
  return values.reduce((total, value) => total + value, 0);
}

function completeSum(values: (number | null)[]) {
  const known = values.filter((value) => value !== null);
  return known.length === values.length ? sum(known) : null;
}

function pricedSum(values: (number | null)[]) {
  const known = values.filter((value) => value !== null);
  return known.length ? sum(known) : null;
}

function share(value: number | null, total: number | null) {
  return value !== null && total !== null && total > 0
    ? String(value / total)
    : null;
}

function coverage(reasons: string[]): Coverage {
  return {
    quality: reasons.length === 0 ? "complete" : "partial",
    reasons,
  };
}

function priceCoverage(cents: number | null) {
  return coverage(cents === null ? [missingStockReason] : []);
}

function allocation(
  names: Record<string, string>,
  items: Position[],
  total: number | null,
): AllocationGroup[] {
  return Object.entries(names).map(([key, name]) => {
    const value = completeSum(
      items.filter((item) => item.wallet === key).map(({ cents }) => cents),
    );
    return {
      key,
      name,
      valueUsd: amount(value),
      share: share(value, total),
      coverage: priceCoverage(value),
    };
  });
}

function overviewFor(indices: number[], scenario: PreviewScenario): Overview {
  function walletNames(scopes: string[]) {
    return Object.fromEntries(
      orderedScopes(scopes).map((scope) => [scope, scopeLabel(scope)]),
    );
  }

  const byAccount = indices.map((index) => {
    const items = positions(index, scenario);
    const total = completeSum(items.map(({ cents }) => cents));
    return {
      items,
      row: {
        ...accounts[index],
        totalUsd: amount(total),
        wallets: allocation(walletNames(fixtures[index].scopes), items, total),
      },
    };
  });
  const items = byAccount.flatMap((account) => account.items);
  const values = items.map(({ cents }) => cents);
  const total = completeSum(values);
  const subtotal = total ?? pricedSum(values);
  const bySymbol = new Map<string, (number | null)[]>();
  for (const { symbol, cents } of items) {
    const values = bySymbol.get(symbol);
    if (values) values.push(cents);
    else bySymbol.set(symbol, [cents]);
  }
  return {
    observedAt,
    totalUsd: amount(total),
    pricedSubtotalUsd: amount(subtotal),
    coverage: priceCoverage(total),
    wallets: allocation(
      walletNames(indices.flatMap((index) => fixtures[index].scopes)),
      items,
      total,
    ),
    symbols: symbolGroups(
      [...bySymbol]
        .map(([symbol, values]) => ({
          symbol,
          value: completeSum(values),
          priced: pricedSum(values),
        }))
        .sort((left, right) => {
          if (left.priced === null) return right.priced === null ? 0 : 1;
          if (right.priced === null) return -1;
          return right.priced - left.priced;
        })
        .map(({ symbol, value, priced }) => ({
          symbol,
          assetClass: symbol === "MU" ? "us_equity" : "other",
          valueUsd: amount(value),
          share: share(value, total),
          pricedSubtotalUsd: amount(priced),
          pricedShare: share(priced, subtotal),
          coverage: priceCoverage(value),
        })),
    ),
    accounts: byAccount.map(({ row }) => row),
  };
}

function historyFor(indices: number[], scenario: PreviewScenario) {
  const priceGaps =
    scenario === "missing-price" && indices.includes(0)
      ? missingPriceDates
      : [];
  return histories[0].map(({ date }, day) => {
    const selected = indices.map((index) => histories[index][day]);
    const opening = priceGaps.includes(shiftDate(date, -1))
      ? null
      : sum(selected.map((row) => row.opening));
    const closing = priceGaps.includes(date)
      ? null
      : sum(selected.map((row) => row.closing));
    const flow =
      scenario === "missing-flows" &&
      indices.includes(1) &&
      missingFlowDates.includes(date)
        ? null
        : sum(selected.map((row) => row.flow));
    const change =
      opening === null || closing === null ? null : closing - opening;
    const pnl = change === null || flow === null ? null : change - flow;
    const rate =
      pnl === null || opening === null || flow === null
        ? null
        : pnl / (opening + flow);
    const reasons = [
      ...(opening === null ? ["日初" + missingStockReason] : []),
      ...(closing === null
        ? [(date === latestDate ? "今日" : "日终") + missingStockReason]
        : []),
      ...(flow === null ? [missingFlowReason] : []),
    ];
    const daily: Daily = {
      date,
      observedAt: date === latestDate ? observedAt : null,
      openingUsd: amount(opening),
      closingUsd: amount(closing),
      assetChangeUsd: amount(change),
      netFlowUsd: amount(flow),
      pnlUsd: amount(pnl),
      returnRate: rate === null ? null : String(rate),
      coverage: coverage(reasons),
      returnMissingReason: reasons[0] ?? null,
    };
    return { daily, change, flow, pnl, rate };
  });
}

function independentPoint(
  indices: number[],
  day: number,
  current: TimePointValuation,
) {
  const date = histories[0][day]?.date ?? shiftDate(firstDate, -1);
  if (date === latestDate) {
    const {
      targetAt,
      asOf,
      availableTotalUsd,
      strictTotalUsd,
      pricedSubtotalUsd,
      estimated,
    } = current;
    const valuation: HistoryValuation = {
      targetAt,
      asOf,
      availableTotalUsd,
      strictTotalUsd,
      pricedSubtotalUsd,
      estimated,
      quantityStaleness: estimated ? "1h_to_24h" : undefined,
      priceStaleness: estimated ? "over_24h" : undefined,
    };
    const totals = new Map(
      current.accounts.map((entry) => [
        entry.accountId,
        entry.availableTotalUsd === null
          ? null
          : Math.round(Number(entry.availableTotalUsd) * 100),
      ]),
    );
    return { valuation, totals };
  }
  const targetAt = date + "T23:45:00+08:00";
  const gap = missingPriceDates.includes(date);
  const estimated = indices.includes(0) && date === shiftDate(latestDate, -1);
  // 这套小额估值示例沿用历史曲线的形状，并与主卡使用同一份今日日值。
  const balances = indices.map((index) => {
    const closing =
      histories[index][day]?.closing ?? histories[index][0].opening;
    const latest = histories[index].at(-1)!.closing;
    return Math.round((closing * (index === 0 ? 10_000 : 5_000)) / latest);
  });
  const totals = new Map(
    indices.map((index, position) => [
      fixtures[index].id,
      gap && index === 0 ? null : balances[position],
    ]),
  );
  const available = completeSum([...totals.values()]);
  const subtotal = sum(
    indices.map(
      (index, position) =>
        totals.get(fixtures[index].id) ??
        Math.max(0, balances[position] - 2_000),
    ),
  );
  const valuation: HistoryValuation = {
    targetAt,
    asOf: targetAt,
    strictTotalUsd: estimated ? null : amount(available),
    availableTotalUsd: amount(available),
    pricedSubtotalUsd: amount(subtotal),
    estimated,
    quantityStaleness: estimated ? "1h_to_24h" : undefined,
  };
  return { valuation, totals };
}

function independentComparison(
  open: ReturnType<typeof independentPoint>,
  close: ReturnType<typeof independentPoint>,
) {
  const comparableAccountIds: string[] = [];
  const excludedAccounts: HistoryComparison["excludedAccounts"] = [];
  let start = 0;
  let end = 0;
  for (const [id, initial] of open.totals) {
    const final = close.totals.get(id) ?? null;
    if (initial !== null && final !== null) {
      comparableAccountIds.push(id);
      start += initial;
      end += final;
    } else {
      excludedAccounts.push({
        accountId: id,
        reason:
          initial === null
            ? final === null
              ? "equity_unavailable_at_both"
              : "opening_equity_unavailable"
            : "closing_equity_unavailable",
      });
    }
  }
  const comparison: HistoryComparison = {
    openingAt: open.valuation.targetAt,
    closingAt: close.valuation.targetAt,
    comparableAccountIds,
    excludedAccounts,
    estimated:
      comparableAccountIds.includes("0") &&
      (open.valuation.estimated || close.valuation.estimated),
  };
  const pnl = comparableAccountIds.length ? end - start : null;
  const rate = pnl !== null && start > 0 ? pnl / start : null;
  return { comparison, pnl, rate };
}

function independentExample(
  indices: number[],
  month: string,
  range: number,
  current: TimePointValuation,
) {
  const points = Array.from({ length: histories[0].length + 1 }, (_, day) =>
    independentPoint(indices, day - 1, current),
  );
  const days = histories[0].map(({ date }, day): Daily => {
    const open = points[day];
    const close = points[day + 1];
    const { comparison, pnl, rate } = independentComparison(open, close);
    return {
      independentSnapshots: true,
      date,
      observedAt: close.valuation.targetAt,
      openingValuation: open.valuation,
      closingValuation: close.valuation,
      comparison,
      openingUsd: open.valuation.availableTotalUsd,
      closingUsd: close.valuation.availableTotalUsd,
      pnlUsd: amount(pnl),
      assetChangeUsd: amount(pnl),
      returnRate: rate === null ? null : String(rate),
      netFlowUsd: null,
      coverage: coverage([]),
      returnMissingReason:
        pnl === null ? "所选账号尚无可比的日初和期末权益" : null,
    };
  });
  const windowDays = days.slice(-range);
  const monthly = days.filter(({ date }) => date.startsWith(month));
  const period = (periodDays: Daily[]) => {
    const first = days.indexOf(periodDays[0]);
    const last = days.indexOf(periodDays.at(-1)!);
    const result =
      first >= 0
        ? independentComparison(points[first], points[last + 1])
        : null;
    return {
      independentSnapshots: true,
      comparison: result?.comparison,
      pnlUsd: amount(result?.pnl ?? null),
      returnRate: result?.rate == null ? null : String(result.rate),
      netFlowUsd: null,
      coverage: coverage([]),
    };
  };
  return {
    overview: overviewFor(indices, "complete"),
    today: days.at(-1)!,
    performance: {
      ...period(windowDays),
      from: windowDays[0].date,
      to: latestDate,
      days: windowDays,
    },
    calendar: {
      ...period(monthly),
      month,
      days: monthly,
      recordedPnlSumUsd: null,
      recordedChangeSumUsd: null,
      pnlDays: monthly.filter(({ pnlUsd }) => pnlUsd !== null).length,
      changeDays: monthly.filter(
        ({ assetChangeUsd }) => assetChangeUsd !== null,
      ).length,
    },
  };
}

type History = ReturnType<typeof historyFor>;

function periodCoverage(rows: History) {
  return coverage([
    ...new Set(rows.flatMap(({ daily }) => daily.coverage.reasons)),
  ]);
}

function performanceFor(rows: History): Performance {
  const rates = rows.map(({ rate }) => rate).filter((rate) => rate !== null);
  return {
    from: rows[0].daily.date,
    to: latestDate,
    days: rows.map(({ daily }) => daily),
    pnlUsd: amount(completeSum(rows.map(({ pnl }) => pnl))),
    netFlowUsd: amount(completeSum(rows.map(({ flow }) => flow))),
    returnRate:
      rates.length === rows.length
        ? String(rates.reduce((growth, rate) => growth * (1 + rate), 1) - 1)
        : null,
    coverage: periodCoverage(rows),
  };
}

function calendarFor(month: string, rows: History): Calendar {
  const pnl = rows.map((row) => row.pnl).filter((value) => value !== null);
  const change = rows
    .map((row) => row.change)
    .filter((value) => value !== null);
  return {
    month,
    days: rows.map(({ daily }) => daily),
    recordedPnlSumUsd: amount(pnl.length ? sum(pnl) : null),
    recordedChangeSumUsd: amount(change.length ? sum(change) : null),
    pnlDays: pnl.length,
    changeDays: change.length,
    coverage: periodCoverage(rows),
  };
}

export function previewData(
  { account, range, month }: DashboardSelection,
  scenario: PreviewScenario,
  currentValuation?: TimePointValuation,
) {
  const indices = accounts.flatMap((option, index) =>
    matchesAccount(account, option) ? [index] : [],
  );
  if (currentValuation)
    return independentExample(indices, month, range, currentValuation);
  const rows = historyFor(indices, scenario);
  return {
    overview: overviewFor(indices, scenario),
    today: rows.at(-1)!.daily,
    performance: performanceFor(rows.slice(-range)),
    calendar: calendarFor(
      month,
      rows.filter(({ daily }) => daily.date.startsWith(month)),
    ),
  };
}
