import { z } from "zod";
import { decimal, get, selection, wallet } from "./snapshots";
import { assetClassLabel } from "../shared/assetLabels";
import { orderedScopes, scopeLabel } from "../shared/accountScopes";
import { symbolGroups, type Overview } from "../features/dashboard/model";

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

export type ValuationSource = z.infer<typeof source>;
export type ValuedHolding = z.infer<typeof holding>;
export type ValuationAccount = z.infer<typeof accountValuation>;
export type TimePointValuation = z.infer<typeof valuation>;

function coverage(row: z.infer<typeof totals>) {
  return { quality: row.quality, reasons: [] };
}

function allocation(row: z.infer<typeof group>, name: string) {
  return {
    key: row.key,
    name,
    valueUsd: row.availableTotalUsd,
    pricedSubtotalUsd: row.pricedSubtotalUsd,
    share: row.share,
    estimated: row.estimated,
    coverage: coverage(row),
  };
}

export function valuationOverview(
  result: TimePointValuation,
  names: ReadonlyMap<string, string>,
): Overview {
  const { distribution } = result;
  const wallets = new Map(distribution.wallets.map((row) => [row.key, row]));
  const accounts = new Map(distribution.accounts.map((row) => [row.key, row]));
  const estimates = new Map(
    distribution.symbols.map(({ key, estimated }) => [key, estimated]),
  );
  return {
    observedAt: null,
    totalUsd: result.availableTotalUsd,
    pricedSubtotalUsd: result.pricedSubtotalUsd,
    coverage: coverage(result),
    wallets: orderedScopes(wallets.keys()).map((key) =>
      allocation(wallets.get(key)!, scopeLabel(key)),
    ),
    symbols: symbolGroups(
      distribution.symbols.map((row) => ({
        ...row,
        identity: row.key,
        valueUsd: row.availableTotalUsd,
        pricedShare: row.share,
        coverage: coverage(row),
      })),
    ).map((row) => ({ ...row, estimated: estimates.get(row.key) })),
    accounts: result.accounts.map((account) => {
      const totals = accounts.get(account.accountId);
      return {
        id: account.accountId,
        name: names.get(account.accountId) ?? account.accountId,
        totalUsd: account.availableTotalUsd,
        pricedSubtotalUsd: account.pricedSubtotalUsd,
        estimated: account.estimated,
        share: totals?.share,
        wallets: account.wallets.map((row) =>
          allocation(
            { ...row, key: row.wallet, share: null },
            scopeLabel(row.wallet),
          ),
        ),
        valuation: account,
      };
    }),
    independent: {
      targetAt: result.targetAt,
      asOf: result.asOf,
      estimated: result.estimated,
      classes: distribution.classes.map((row) =>
        allocation(row, assetClassLabel(row.key)),
      ),
    },
  };
}

export async function latestValuation(
  signal: AbortSignal,
  ids: string[],
  names: ReadonlyMap<string, string>,
  asOf = new Date(),
): Promise<Overview> {
  const interval = 15 * 60 * 1000;
  const targetAt = new Date(Math.floor(asOf.getTime() / interval) * interval);
  const query = selection(ids);
  query.set("targetAt", targetAt.toISOString());
  query.set("asOf", asOf.toISOString());
  return valuationOverview(
    await get("valuation?" + query, signal, valuation),
    names,
  );
}
