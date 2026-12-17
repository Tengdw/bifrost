import { z } from "zod";
import { decimal, get, selection, wallet } from "./snapshots";
import type { Overview } from "../features/dashboard/model";
import { valuationOverview } from "../features/dashboard/valuationOverview";

const dateTime = z.iso.datetime({ offset: true });
const amount = decimal.nullable();
const totals = z.object({
  strictTotalUsd: amount,
  availableTotalUsd: amount,
  pricedSubtotalUsd: amount,
  quality: z.enum(["complete", "estimated", "partial", "unknown"]),
  estimated: z.boolean(),
});
const source = z.object({
  state: z.enum([
    "observed",
    "carried",
    "unverified_distribution",
    "backfilled",
    "unknown",
    "not_required",
  ]),
  sourceAt: dateTime.nullable(),
  reason: z.string().optional(),
  receivedAt: dateTime.optional(),
  verifiedClose: z.boolean().optional(),
});
const holding = z.object({
  key: z.string(),
  asset: z.string(),
  symbol: z.string().optional(),
  market: z.string().optional(),
  unit: z.string().optional(),
  assetClass: z.string(),
  present: z.boolean(),
  quantity: amount,
  priceUsd: amount,
  valueUsd: amount,
  quantitySource: source,
  priceSource: source,
});
const walletValuation = totals.extend({
  wallet,
  quantitySource: source,
  holdings: z.array(holding),
});
const accountValuation = totals.extend({
  accountId: z.uuid(),
  provider: z.string(),
  wallets: z.array(walletValuation),
});
const group = totals.extend({ key: z.string(), share: amount });
const valuation = totals.extend({
  targetAt: dateTime,
  asOf: dateTime,
  accounts: z.array(accountValuation),
  distribution: z.object({
    accounts: z.array(group),
    wallets: z.array(group),
    classes: z.array(group),
    symbols: z.array(
      group.extend({
        symbol: z.string(),
        assetClass: z.string(),
        market: z.string().optional(),
        instrumentId: z.string().optional(),
      }),
    ),
  }),
});

export type ValuationTotals = z.infer<typeof totals>;
export type ValuationGroup = z.infer<typeof group>;
export type ValuationSource = z.infer<typeof source>;
export type ValuedHolding = z.infer<typeof holding>;
export type ValuationAccount = z.infer<typeof accountValuation>;
export type TimePointValuation = z.infer<typeof valuation>;

export async function latestValuation(
  signal: AbortSignal,
  ids: string[],
  names: ReadonlyMap<string, string>,
  asOf = new Date(),
): Promise<Overview> {
  const interval = 15 * 60 * 1000;
  const targetAt = new Date(Math.floor(asOf.getTime() / interval) * interval);
  const query = selection(ids);
  query.set("basis", "latest");
  query.set("targetAt", targetAt.toISOString());
  query.set("asOf", asOf.toISOString());
  return valuationOverview(
    await get("valuation?" + query, signal, valuation),
    names,
  );
}
