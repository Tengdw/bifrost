const scopeLabels: Readonly<Record<string, string>> = {
  spot: "现货",
  funding: "资金",
  earn: "赚币",
  usdm: "U 本位合约权益",
  trading: "交易账户净权益",
};

export const binanceScopes = ["spot", "funding", "earn", "usdm"];

export function scopeLabel(scope: string) {
  return Object.hasOwn(scopeLabels, scope) ? scopeLabels[scope] : scope;
}

export function orderedScopes(scopes: Iterable<string>) {
  const keys = new Set(scopes);
  const known = Object.keys(scopeLabels).filter((key) => keys.delete(key));
  return [...known, ...keys];
}

export function accountLabel(account: {
  alias: string;
  providerName: string;
  disabledAt: string | null;
}) {
  return (
    account.alias +
    " · " +
    account.providerName +
    (account.disabledAt ? "（已停用）" : "")
  );
}
