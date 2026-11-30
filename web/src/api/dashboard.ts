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
import type { AllocationGroup, Overview } from "../features/dashboard/model";
import { symbolGroups } from "../features/dashboard/model";
import { orderedScopes, scopeLabel } from "../shared/accountScopes";

const amount = decimal.nullable();
const walletValues = z.array(group.extend({ wallet }));
const observedAt = z.iso.datetime({ offset: true }).nullable();
const overviewSchema = z.object({
  batchId: z.uuid(),
  observedAt,
  totalUsd: amount,
  pricedSubtotalUsd: amount,
  coverage,
  excludedAccountIds: z.array(z.uuid()).optional(),
  accountRows: z.array(
    z.object({
      accountId: z.uuid(),
      totalUsd: amount,
      wallets: walletValues,
    }),
  ),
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
const daily = z.object({
  date: z.iso.date(),
  observedAt: observedAt.default(null),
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
  from: z.iso.date(),
  to: z.iso.date(),
  days: z.array(daily),
  pnlUsd: amount,
  netFlowUsd: amount,
  returnRate: amount,
  coverage,
});
const calendar = z.object({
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
      share: entry.share,
      coverage: entry.coverage,
    };
  });
}

export async function latestOverview(
  signal: AbortSignal,
  ids: string[],
  names: Map<string, string>,
): Promise<(Overview & { batchId: string }) | null> {
  const data = await get(
    "overview?" + latestQuery(ids),
    signal,
    overviewSchema,
  ).catch((error: unknown) => {
    if (error instanceof RequestError && error.missingSnapshot) return null;
    throw error;
  });
  if (!data) return null;
  return {
    batchId: data.batchId,
    observedAt: data.observedAt,
    totalUsd: data.totalUsd,
    pricedSubtotalUsd: data.pricedSubtotalUsd,
    coverage: data.coverage,
    excludedAccountIds: data.excludedAccountIds,
    wallets: walletGroups(data.allocation),
    symbols: symbolGroups(data.symbols),
    accounts: data.accountRows.map((account) => ({
      id: account.accountId,
      name: names.get(account.accountId) ?? account.accountId,
      totalUsd: account.totalUsd,
      wallets: walletGroups(account.wallets),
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

export function historyWindow(
  signal: AbortSignal,
  ids: string[],
  range: number,
  batchId?: string,
) {
  const query = latestQuery(ids, batchId);
  query.set("days", String(range));
  return get("performance?" + query, signal, window);
}

export function historyCalendar(
  signal: AbortSignal,
  ids: string[],
  month: string,
  batchId?: string,
) {
  const query = latestQuery(ids, batchId);
  query.set("month", month);
  return get("calendar?" + query, signal, calendar);
}

export function historyDay(
  signal: AbortSignal,
  ids: string[],
  date: string,
  batchId?: string,
) {
  return get(
    "calendar/" + date + "?" + latestQuery(ids, batchId),
    signal,
    daily,
  );
}
