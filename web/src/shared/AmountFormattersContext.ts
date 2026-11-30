import { createContext, useContext } from "react";
import { createAmountFormatters } from "./displayAmount";

// 首次读不到规则时，现金沿用两位小数，其他金额保留有效小数位。
export const fallbackAmounts = createAmountFormatters({
  cashDigits: { USD: 2, USDT: 2, USDC: 2 },
  holdingQuotePreference: [],
  markets: { spot: {}, usdm: {} },
});

export const AmountFormattersContext = createContext(fallbackAmounts);
export const OkxAmountFormattersContext = createContext(fallbackAmounts);

export function useAmountFormatters() {
  return useContext(AmountFormattersContext);
}

export function useProviderAmountFormatters() {
  const binance = useAmountFormatters();
  const okx = useContext(OkxAmountFormattersContext);
  return (provider?: string) => {
    if (!provider || provider === "binance") return binance;
    return provider === "okx" ? okx : fallbackAmounts;
  };
}
