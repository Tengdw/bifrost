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
