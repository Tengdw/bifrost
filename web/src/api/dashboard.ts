import { z } from "zod";
import {
  coverage,
  assetClass,
  decimal,
  get,
  group,
  RequestError,
  selection,
  wallet,
} from "./snapshots";
import type {
  AllocationGroup,
  HistoryAnchor,
  Overview,
} from "../features/dashboard/model";
import { symbolGroups } from "../features/dashboard/model";
import { orderedScopes, scopeLabel } from "../shared/accountScopes";

const amount = decimal.nullable();
const walletValues = z.array(group.extend({ wallet }));
const observedAt = z.iso.datetime({ offset: true }).nullable();
const accountRow = z.object({
  accountId: z.uuid(),
  totalUsd: amount,
  wallets: walletValues,
});
const allocationOverview = z.object({
  totalUsd: amount,
  pricedSubtotalUsd: amount,
  coverage,
  allocation: walletValues,
  symbols: z.array(
    z.object({
      symbol: z.string().min(1),
      assetClass,
      identity: z.string().min(1).optional(),
      market: z.string().optional(),
      instrumentId: z.string().optional(),
      valueUsd: amount,
      share: amount,
      pricedSubtotalUsd: amount,
      pricedShare: amount,
      coverage,
    }),
  ),
});
const displayAccountRow = accountRow.extend({
  pricedSubtotalUsd: amount,
  currentStatus: z.enum(["complete", "partial", "unavailable"]),
  expectedWallets: z.array(wallet),
  observedWallets: z.array(wallet),
  source: z.enum(["current", "fallback", "unavailable"]),
  sourceObservedAt: observedAt,
});
const historyAnchor = z.object({
  targetAt: z.iso.datetime({ offset: true }),
  asOf: z.iso.datetime({ offset: true }),
});
const overviewSchema = allocationOverview.extend({
  batchId: z.uuid(),
  observedAt,
  excludedAccountIds: z.array(z.uuid()).optional(),
  accountRows: z.array(accountRow),
  display: allocationOverview
    .extend({
      collectionObservedAt: observedAt,
      accountRows: z.array(displayAccountRow),
    })
    .optional(),
});
const staleness = z.enum(["under_1h", "1h_to_24h", "over_24h"]).optional();
const valuationPoint = historyAnchor.extend({
  strictTotalUsd: amount,
  availableTotalUsd: amount,
  pricedSubtotalUsd: amount,
  estimated: z.boolean(),
  quantityStaleness: staleness,
  priceStaleness: staleness,
  backfilledPriceSources: z.array(z.string()).optional(),
  manualEstimateAccountIds: z.array(z.uuid()).optional(),
});
const historyComparison = z
  .object({
    openingAt: observedAt,
    closingAt: observedAt,
    comparableAccountIds: z.array(z.uuid()),
    excludedAccounts: z.array(
      z.object({
        accountId: z.uuid(),
        reason: z.enum([
          "outside_opening_scope",
          "outside_closing_scope",
          "wallet_scope_changed",
          "equity_unavailable_at_both",
          "opening_equity_unavailable",
          "closing_equity_unavailable",
        ]),
        openingWallets: z.array(wallet).optional(),
        closingWallets: z.array(wallet).optional(),
      }),
    ),
    estimated: z.boolean(),
  })
  .optional();
const daily = z.object({
  independentSnapshots: z.boolean().optional(),
  comparison: historyComparison,
  openingValuation: valuationPoint.optional(),
  closingValuation: valuationPoint.optional(),
  date: z.iso.date(),
  observedAt: observedAt.default(null),
  openingEstimatedAt: observedAt.optional(),
  closingEstimatedAt: observedAt.optional(),
  equityScopeChanged: z.boolean().optional(),
  newAccountIds: z.array(z.string()).optional(),
  openingUsd: amount,
  closingUsd: amount,
  assetChangeUsd: amount,
  netFlowUsd: amount,
  pnlUsd: amount,
  returnRate: amount,
  coverage,
  returnMissingReason: z.string().nullable(),
});
const window = z.object({
  independentSnapshots: z.boolean().optional(),
  comparison: historyComparison,
  from: z.iso.date(),
  to: z.iso.date(),
  days: z.array(daily),
  pnlUsd: amount,
  netFlowUsd: amount,
  returnRate: amount,
  coverage,
});
const calendar = z.object({
  independentSnapshots: z.boolean().optional(),
  comparison: historyComparison,
  pnlUsd: amount.optional(),
  returnRate: amount.optional(),
  netFlowUsd: amount.optional(),
  month: z.string(),
  days: z.array(daily),
  recordedPnlSumUsd: amount,
  recordedChangeSumUsd: amount,
  pnlDays: z.number().int().nonnegative(),
  changeDays: z.number().int().nonnegative(),
  coverage,
});

function walletGroups(
  entries: z.infer<typeof walletValues>,
): AllocationGroup[] {
  const byScope = new Map(entries.map((entry) => [entry.wallet, entry]));
  return orderedScopes(byScope.keys()).map((key) => {
    const entry = byScope.get(key)!;
    return {
      key,
      name: scopeLabel(key),
      valueUsd: entry.valueUsd,
      pricedSubtotalUsd: entry.pricedSubtotalUsd,
      share: entry.share,
      coverage: entry.coverage,
    };
  });
}

export async function latestOverview(
  signal: AbortSignal,
  ids: string[],
  names: Map<string, string>,
): Promise<
  (Overview & { batchId: string; historyAnchor?: HistoryAnchor }) | null
> {
  const query = latestQuery(ids);
  query.set("accountFallback", "true");
  const data = await get("overview?" + query, signal, overviewSchema).catch(
    (error: unknown) => {
      if (error instanceof RequestError && error.missingSnapshot) return null;
      throw error;
    },
  );
  if (!data) return null;
  const display = data.display ?? data;
  return {
    batchId: data.batchId,
    observedAt: data.display
      ? data.display.collectionObservedAt
      : data.observedAt,
    totalUsd: display.totalUsd,
    pricedSubtotalUsd: display.pricedSubtotalUsd,
    coverage: display.coverage,
    excludedAccountIds: data.display ? undefined : data.excludedAccountIds,
    wallets: walletGroups(display.allocation),
    symbols: symbolGroups(display.symbols),
    accounts: display.accountRows.map((account) => ({
      id: account.accountId,
      name: names.get(account.accountId) ?? account.accountId,
      totalUsd: account.totalUsd,
      wallets: walletGroups(account.wallets),
      collection: "source" in account ? account : undefined,
    })),
  };
}

function latestQuery(ids: string[], batchId?: string) {
  const query = selection(ids);
  query.set("basis", "latest");
  if (ids.length === 0) query.set("excludeUnhealthy", "true");
  if (batchId) query.set("batchId", batchId);
  return query;
}

function historyQuery(ids: string[], batchId?: string, anchor?: HistoryAnchor) {
  if (anchor) {
    const query = selection(ids);
    query.set("basis", "latest");
    query.set("targetAt", anchor.targetAt);
    query.set("asOf", anchor.asOf);
    if (anchor.valuationId) query.set("valuationId", anchor.valuationId);
    return query;
  }
  if (batchId) return latestQuery(ids, batchId);
  // 无法固定批次时，只有今日明细自动选批；区间和月历只读取已结束日。
  const query = selection(ids);
  query.set("basis", "day_close");
  return query;
}

export function historyWindow(
  signal: AbortSignal,
  ids: string[],
  range: number,
  batchId?: string,
  anchor?: HistoryAnchor,
) {
  const query = historyQuery(ids, batchId, anchor);
  query.set("days", String(range));
  return get("performance?" + query, signal, window);
}

export function historyCalendar(
  signal: AbortSignal,
  ids: string[],
  month: string,
  batchId?: string,
  anchor?: HistoryAnchor,
) {
  const query = historyQuery(ids, batchId, anchor);
  query.set("month", month);
  return get("calendar?" + query, signal, calendar);
}

export function historyDay(
  signal: AbortSignal,
  ids: string[],
  date: string,
  batchId?: string,
  anchor?: HistoryAnchor,
) {
  return get(
    "calendar/" +
      date +
      "?" +
      (anchor ? historyQuery(ids, batchId, anchor) : latestQuery(ids, batchId)),
    signal,
    daily,
  );
}
