export const equitySessionLabels = {
  regular: "常规盘",
  pre_market: "盘前",
  post_market: "盘后",
  overnight: "夜盘",
};

export const equityFallbackLabels = {
  market_closed: "休市沿用",
  session_no_trades: "本时段无成交，沿用前价",
};

const assetClassLabels: Readonly<Record<string, string>> = {
  us_equity: "美股",
  equity: "股票",
  other: "其他资产",
};

export function assetClassLabel(assetClass: string) {
  return Object.hasOwn(assetClassLabels, assetClass)
    ? assetClassLabels[assetClass]
    : assetClass;
}

export function quantityUnitLabel(unit: string | null | undefined) {
  if (unit === "shares" || unit === "share") return "股";
  if (unit === "contracts") return "张";
  if (unit === "currency") return "";
  return unit;
}
