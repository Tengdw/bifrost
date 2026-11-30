import type { DisplayPrecision, MarketRule } from "./displayPrecision";
import { quantityUnitLabel } from "./assetLabels";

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

  for (const rule of Object.values(markets.spot ?? {})) {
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

  function holdingQuantity(value: string, asset: string) {
    const amount = assetAmount(value, asset);
    if (/^-?0(?:\.0+)?$/.test(amount) && /[1-9]/.test(value)) {
      const code = asset.toUpperCase();
      const digits = cashScale(code) ?? holdings.get(code)?.[2];
      if (digits != null) {
        const unit = digits === 0 ? "1" : "0." + "0".repeat(digits - 1) + "1";
        return value.startsWith("-") ? "> -" + unit : "< " + unit;
      }
    }
    return amount;
  }

  function marketRule(symbol: Decimal, market: string) {
    const key = symbol?.toUpperCase() ?? "";
    const rules = markets[market];
    return rules && Object.hasOwn(rules, key) ? rules[key] : undefined;
  }

  function marketQuantity(value: Decimal, symbol: Decimal, market = "spot") {
    const rule = marketRule(symbol, market);
    const digits = rule && cashScale(rule[0]);
    return display(value, digits ?? rule?.[2], digits !== undefined);
  }

  function marketPrice(value: Decimal, symbol: Decimal, market = "spot") {
    return display(value, marketRule(symbol, market)?.[3]);
  }

  function marketQuoteAmount(value: Decimal, symbol: Decimal, market = "spot") {
    return assetAmount(value, marketRule(symbol, market)?.[1]);
  }

  function positionQuantity(value: Decimal, symbol: string, unit?: string) {
    const candidates =
      unit === "contracts" ? ["swap", "futures", "option"] : ["margin", "spot"];
    const rule = candidates
      .map((market) => marketRule(symbol, market))
      .find((entry) => entry);
    return [display(value, rule?.[2]), quantityUnitLabel(unit)]
      .filter(Boolean)
      .join(" ");
  }

  return {
    assetAmount,
    holdingQuantity,
    marketQuantity,
    marketPrice,
    marketQuoteAmount,
    positionQuantity,
  };
}
