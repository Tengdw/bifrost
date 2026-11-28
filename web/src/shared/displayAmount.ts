import type { DisplayPrecision, Market, MarketRule } from "./displayPrecision";

type Decimal = string | null | undefined;
const formats = new Map<string, Intl.NumberFormat>();
function display(value: Decimal, digits?: number | null, fixed = false) {
  if (value == null) return "—";
  // 无交易规则的资产保留原始有效小数位。
  if (digits == null)
    return value.includes(".")
      ? value.replace(/0+$/, "").replace(/\.$/, "")
      : value;
  const key = digits + "/" + fixed;
  let formatter = formats.get(key);
  if (!formatter) {
    formatter = new Intl.NumberFormat("en-US", {
      maximumFractionDigits: digits,
      minimumFractionDigits: fixed ? digits : 0,
    });
    formats.set(key, formatter);
  }
  // ECMA-402 直接处理十进制字符串，避免大额持仓先转 Number 而损失精度。
  return (formatter.format as unknown as (decimal: string) => string)(value);
}

export function createAmountFormatters({
  cashDigits,
  holdingQuotePreference,
  markets,
}: DisplayPrecision) {
  const holdings = new Map<string, MarketRule>();

  function quoteRank(quote: string) {
    const index = holdingQuotePreference.indexOf(quote);
    return index < 0 ? holdingQuotePreference.length : index;
  }

  for (const rule of Object.values(markets.spot)) {
    const [base, quote] = rule;
    const previous = holdings.get(base);
    if (!previous || quoteRank(quote) < quoteRank(previous[1]))
      holdings.set(base, rule);
  }

  function cashScale(asset: string) {
    return Object.hasOwn(cashDigits, asset) ? cashDigits[asset] : undefined;
  }

  function assetAmount(value: Decimal, asset: Decimal) {
    const code = asset?.toUpperCase() ?? "";
    const digits = cashScale(code);
    return display(
      value,
      digits ?? holdings.get(code)?.[2],
      digits !== undefined,
    );
  }

  function marketRule(symbol: Decimal, market: Market) {
    const key = symbol?.toUpperCase() ?? "";
    return Object.hasOwn(markets[market], key)
      ? markets[market][key]
      : undefined;
  }

  function marketQuantity(
    value: Decimal,
    symbol: Decimal,
    market: Market = "spot",
  ) {
    const rule = marketRule(symbol, market);
    const digits = rule && cashScale(rule[0]);
    return display(value, digits ?? rule?.[2], digits !== undefined);
  }

  function marketPrice(
    value: Decimal,
    symbol: Decimal,
    market: Market = "spot",
  ) {
    return display(value, marketRule(symbol, market)?.[3]);
  }

  function marketQuoteAmount(
    value: Decimal,
    symbol: Decimal,
    market: Market = "spot",
  ) {
    return assetAmount(value, marketRule(symbol, market)?.[1]);
  }

  return { assetAmount, marketQuantity, marketPrice, marketQuoteAmount };
}
