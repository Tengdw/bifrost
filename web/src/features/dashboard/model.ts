import type { ValuationAccount } from "../../api/valuation";
import { assetClassLabel } from "../../shared/assetLabels";

export type Amount = string | null;

export interface Coverage {
  quality: string;
  reasons: string[];
}

export interface HistoryAnchor {
  targetAt: string;
  asOf: string;
  valuationId?: string;
}

export type HistoryStaleness = "under_1h" | "1h_to_24h" | "over_24h";

export interface HistoryValuation extends HistoryAnchor {
  strictTotalUsd: Amount;
  availableTotalUsd: Amount;
  pricedSubtotalUsd: Amount;
  estimated: boolean;
  quantityStaleness?: HistoryStaleness;
  priceStaleness?: HistoryStaleness;
  backfilledPriceSources?: string[];
  manualEstimateAccountIds?: string[];
}

export type HistoryExclusionReason =
  | "outside_opening_scope"
  | "outside_closing_scope"
  | "wallet_scope_changed"
  | "equity_unavailable_at_both"
  | "opening_equity_unavailable"
  | "closing_equity_unavailable";

export interface HistoryComparison {
  openingAt: string | null;
  closingAt: string | null;
  comparableAccountIds: string[];
  excludedAccounts: {
    accountId: string;
    reason: HistoryExclusionReason;
    openingWallets?: string[];
    closingWallets?: string[];
  }[];
  estimated: boolean;
}

export interface Daily {
  independentSnapshots?: boolean;
  openingValuation?: HistoryValuation;
  closingValuation?: HistoryValuation;
  comparison?: HistoryComparison;
  date: string;
  observedAt: string | null;
  openingEstimatedAt?: string | null;
  closingEstimatedAt?: string | null;
  equityScopeChanged?: boolean;
  newAccountIds?: string[];
  openingUsd: Amount;
  closingUsd: Amount;
  assetChangeUsd: Amount;
  netFlowUsd: Amount;
  pnlUsd: Amount;
  returnRate: Amount;
  coverage: Coverage;
  returnMissingReason: string | null;
}

export interface Performance {
  independentSnapshots?: boolean;
  comparison?: HistoryComparison;
  from: string;
  to: string;
  days: Daily[];
  pnlUsd: Amount;
  netFlowUsd: Amount;
  returnRate: Amount;
  coverage: Coverage;
}

export interface Calendar {
  independentSnapshots?: boolean;
  comparison?: HistoryComparison;
  pnlUsd?: Amount;
  netFlowUsd?: Amount;
  returnRate?: Amount;
  month: string;
  days: Daily[];
  recordedPnlSumUsd: Amount;
  recordedChangeSumUsd: Amount;
  pnlDays: number;
  changeDays: number;
  coverage: Coverage;
}

export interface AllocationGroup {
  key: string;
  name: string;
  valueUsd: Amount;
  pricedSubtotalUsd?: Amount;
  share: Amount;
  estimated?: boolean;
  coverage: Coverage;
}

export interface SymbolGroup extends AllocationGroup {
  pricedSubtotalUsd: Amount;
  pricedShare: Amount;
}

export interface SymbolAllocation {
  symbol: string;
  assetClass: string;
  identity?: string;
  market?: string;
  instrumentId?: string;
  valueUsd: Amount;
  share: Amount;
  pricedSubtotalUsd: Amount;
  pricedShare: Amount;
  coverage: Coverage;
}

export function symbolGroups(entries: SymbolAllocation[]): SymbolGroup[] {
  const symbols = new Map<string, SymbolAllocation[]>();
  for (const entry of entries) {
    const group = symbols.get(entry.symbol);
    if (group) group.push(entry);
    else symbols.set(entry.symbol, [entry]);
  }

  return entries.map((entry) => {
    const {
      identity,
      symbol,
      assetClass,
      market,
      instrumentId,
      valueUsd,
      share,
      pricedSubtotalUsd,
      pricedShare,
      coverage,
    } = entry;
    const group = symbols.get(symbol) ?? [];
    const label = market || assetClassLabel(assetClass);
    const sameLabel = group.filter(
      (candidate) =>
        (candidate.market || assetClassLabel(candidate.assetClass)) === label,
    );
    let detail = label;
    if (sameLabel.length > 1) {
      const uniqueInstrument =
        instrumentId &&
        sameLabel.filter((candidate) => candidate.instrumentId === instrumentId)
          .length === 1;
      const discriminator = uniqueInstrument ? instrumentId : identity;
      if (discriminator) detail += " · " + discriminator;
    }
    return {
      key:
        identity ?? JSON.stringify([assetClass, symbol, market, instrumentId]),
      name: group.length > 1 ? symbol + "（" + detail + "）" : symbol,
      valueUsd,
      share,
      pricedSubtotalUsd,
      pricedShare,
      coverage,
    };
  });
}

export interface AllocationAccount {
  id: string;
  name: string;
  totalUsd: Amount;
  wallets: AllocationGroup[];
  collection?: AccountCollection;
  valuation?: ValuationAccount;
  pricedSubtotalUsd?: Amount;
  estimated?: boolean;
  share?: Amount;
}

export interface AccountCollection {
  pricedSubtotalUsd: Amount;
  currentStatus: "complete" | "partial" | "unavailable";
  expectedWallets: string[];
  observedWallets: string[];
  source: "current" | "fallback" | "unavailable";
  sourceObservedAt: string | null;
}

export interface Overview {
  observedAt: string | null;
  totalUsd: Amount;
  pricedSubtotalUsd: Amount;
  coverage: Coverage;
  wallets: AllocationGroup[];
  symbols: SymbolGroup[];
  accounts: AllocationAccount[];
  excludedAccountIds?: string[];
  independent?: HistoryAnchor & {
    estimated: boolean;
    classes: AllocationGroup[];
  };
}

export interface AccountOption {
  id: string;
  name: string;
  provider: string;
  providerName: string;
}

export type AccountSelection = string | string[];

export interface DashboardSelection {
  account: AccountSelection;
  range: number;
  month: string;
}

export const allAccounts = "all";

const providerPrefix = "provider:";

export function matchesAccount(
  selection: AccountSelection,
  account: Pick<AccountOption, "id" | "provider">,
) {
  if (Array.isArray(selection)) return selection.includes(account.id);
  return (
    selection === allAccounts ||
    selection === account.id ||
    selection === providerPrefix + account.provider
  );
}

export function selectedAccountIds(
  selection: AccountSelection,
  accounts: Pick<AccountOption, "id" | "provider">[] | null,
) {
  if (Array.isArray(selection)) return selection;
  if (selection === allAccounts) return [];
  if (!selection.startsWith(providerPrefix)) return [selection];
  const ids = accounts
    ?.filter((account) => matchesAccount(selection, account))
    .map(({ id }) => id);
  return ids?.length ? ids : null;
}

export function accountOptions(accounts: AccountOption[]) {
  const providers = new Map<string, { name: string; count: number }>();
  for (const { provider, providerName } of accounts) {
    const group = providers.get(provider);
    if (group) group.count++;
    else providers.set(provider, { name: providerName, count: 1 });
  }
  const institutionOptions =
    providers.size > 1
      ? Array.from(providers).flatMap(([provider, { name, count }]) =>
          count > 1
            ? [{ value: providerPrefix + provider, label: name + "全部账号" }]
            : [],
        )
      : [];
  return [
    { value: allAccounts, label: "全部账号" },
    ...institutionOptions,
    ...accounts.map(({ id, name }) => ({ value: id, label: name })),
  ];
}

export function shanghaiDate(date = new Date()) {
  return new Intl.DateTimeFormat("sv-SE", { timeZone: "Asia/Shanghai" }).format(
    date,
  );
}

export function shiftDate(date: string, days: number) {
  const utc = new Date(date + "T00:00:00Z");
  utc.setUTCDate(utc.getUTCDate() + days);
  return utc.toISOString().slice(0, 10);
}

export function shiftMonth(month: string, months: number) {
  const utc = new Date(month + "-01T00:00:00Z");
  utc.setUTCMonth(utc.getUTCMonth() + months);
  return utc.toISOString().slice(0, 7);
}
