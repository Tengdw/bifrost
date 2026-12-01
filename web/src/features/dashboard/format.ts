import { MASKED_AMOUNT, useAmountsHidden } from "../../shared/amountPrivacy";
import { useAmountFormatters } from "../../shared/AmountFormattersContext";
import type { Amount } from "./model";

function localized(amount: string, options: Intl.NumberFormatOptions) {
  const { format } = new Intl.NumberFormat("en-US", options);
  // ECMA-402 accepts decimal strings. TS 5.9 still omits them from the format overload.
  return (format as unknown as (decimal: string) => string)(amount);
}

function decimals(digits: number) {
  return { minimumFractionDigits: digits, maximumFractionDigits: digits };
}

export function useDashboardAmounts() {
  const hidden = useAmountsHidden();
  const { assetAmount } = useAmountFormatters();

  function usdAmount(value: Amount | undefined) {
    return assetAmount(value, "USD");
  }

  function usd(value: Amount) {
    return value === null ? usdAmount(value) : `$${usdAmount(value)}`;
  }

  function signedAmount(value: Amount) {
    if (value === null) return usdAmount(value);
    const sign = numberClass(value);
    const prefix = sign === "negative" ? "−" : sign === "positive" ? "+" : "";
    return prefix + usdAmount(value.replace(/^-/, ""));
  }

  function signedUsd(value: Amount) {
    return value === null ? signedAmount(value) : `${signedAmount(value)} USD`;
  }

  function masked(value: Amount | undefined) {
    return value == null ? usdAmount(null) : MASKED_AMOUNT;
  }

  return hidden
    ? {
        usdAmount: masked,
        usd: masked,
        signedAmount: masked,
        signedUsd: masked,
      }
    : { usdAmount, usd, signedAmount, signedUsd };
}

export function percent(amount: Amount, digits = 2, sign = true) {
  if (amount === null) return "—";
  const prefix = sign && numberClass(amount) === "positive" ? "+" : "";
  return prefix + localized(amount, { style: "percent", ...decimals(digits) });
}

export function numberClass(amount: Amount) {
  if (amount === null || !/[1-9]/.test(amount)) return "";
  return amount.startsWith("-") ? "negative" : "positive";
}
