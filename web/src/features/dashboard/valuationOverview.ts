import type {
  TimePointValuation,
  ValuationGroup,
  ValuationTotals,
} from "../../api/valuation";
import { assetClassLabel } from "../../shared/assetLabels";
import { orderedScopes, scopeLabel } from "../../shared/accountScopes";
import { symbolGroups, type Overview } from "./model";

function coverage(row: ValuationTotals) {
  return { quality: row.quality, reasons: [] };
}

function allocation(row: ValuationGroup, name: string) {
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
      valuationId: result.valuationId,
      estimated: result.estimated,
      classes: distribution.classes.map((row) =>
        allocation(row, assetClassLabel(row.key)),
      ),
    },
  };
}
