export type Amount = string | null;

export interface Coverage {
  quality: string;
  reasons: string[];
}

export interface Daily {
  date: string;
  observedAt: string | null;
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
  from: string;
  to: string;
  days: Daily[];
  pnlUsd: Amount;
  netFlowUsd: Amount;
  returnRate: Amount;
  coverage: Coverage;
}

export interface Calendar {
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
  share: Amount;
  coverage: Coverage;
}

export interface SymbolAllocation {
  symbol: string;
  assetClass: "us_equity" | "other";
  valueUsd: Amount;
  share: Amount;
  coverage: Coverage;
}

export function symbolGroups(entries: SymbolAllocation[]): AllocationGroup[] {
  const counts = new Map<string, number>();
  for (const { symbol } of entries)
    counts.set(symbol, (counts.get(symbol) ?? 0) + 1);

  return entries.map(({ symbol, assetClass, ...values }) => ({
    key: assetClass + ":" + symbol,
    name:
      counts.get(symbol) === 1
        ? symbol
        : symbol + (assetClass === "us_equity" ? "（美股）" : "（其他资产）"),
    ...values,
  }));
}

export interface AllocationAccount {
  id: string;
  name: string;
  totalUsd: Amount;
  wallets: AllocationGroup[];
}

export interface Overview {
  observedAt: string | null;
  totalUsd: Amount;
  pricedSubtotalUsd: Amount;
  coverage: Coverage;
  wallets: AllocationGroup[];
  symbols: AllocationGroup[];
  accounts: AllocationAccount[];
}

export interface AccountOption {
  id: string;
  name: string;
}

export interface DashboardSelection {
  account: string;
  range: number;
  month: string;
}

export const wallets = {
  spot: "现货",
  funding: "资金",
  earn: "赚币",
  usdm: "U 本位合约权益",
};

export const allAccounts = "all";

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
