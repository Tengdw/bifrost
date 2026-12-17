import type {
  TimePointValuation,
  ValuationSource,
  ValuedHolding,
} from "../../web/src/api/valuation";

export const exampleAt = "2026-11-16T06:30:00Z";
type Totals = Pick<
  TimePointValuation,
  | "strictTotalUsd"
  | "availableTotalUsd"
  | "pricedSubtotalUsd"
  | "estimated"
  | "quality"
>;

function totals(
  value: string | null,
  estimated = false,
  partial = false,
): Totals {
  return {
    strictTotalUsd: estimated || partial ? null : value,
    availableTotalUsd: partial ? null : value,
    pricedSubtotalUsd: value,
    estimated,
    quality:
      value === null
        ? "unknown"
        : partial
          ? "partial"
          : estimated
            ? "estimated"
            : "complete",
  };
}

const observed = {
  state: "observed",
  sourceAt: exampleAt,
} satisfies ValuationSource;
const missing = {
  state: "unknown",
  sourceAt: null,
  reason: "quantity_attempt_failed",
  failureReason: "permission_denied",
} satisfies ValuationSource;

function carried(sourceAt: string, reason: string): ValuationSource {
  return { state: "carried", sourceAt, reason };
}

export function valuationExample(
  ids: readonly [string, string],
  includes: (id: string) => boolean,
  recovered: boolean,
): TimePointValuation {
  const [main, secondary] = ids;
  const hasMain = includes(main);
  const hasSecondary = includes(secondary);
  const estimated = !recovered && hasMain;
  const partial = !recovered && hasSecondary;
  const btc: ValuedHolding = {
    key: "BTC",
    asset: "BTC",
    assetClass: "other",
    present: true,
    quantity: "2.5",
    priceUsd: "8",
    valueUsd: "20",
    quantitySource: recovered
      ? observed
      : {
          ...carried("2026-11-16T05:30:00Z", "quantity_attempt_failed"),
          failureReason: "timeout",
        },
    priceSource: recovered
      ? observed
      : carried("2026-11-15T06:29:59Z", "price_source_timeout"),
  };
  const eth: ValuedHolding = {
    key: "ETH",
    asset: "ETH",
    assetClass: "other",
    present: true,
    quantity: "3",
    priceUsd: "10",
    valueUsd: "30",
    quantitySource: recovered
      ? observed
      : carried("2026-11-16T05:30:01Z", "quantity_attempt_partial"),
    priceSource: recovered
      ? observed
      : carried("2026-11-15T06:30:00Z", "no_eligible_market_quote"),
  };
  const stock: ValuedHolding = {
    key: "EQ_MU",
    asset: "EQ_MU",
    symbol: "MU",
    assetClass: "us_equity",
    present: true,
    unit: "share",
    quantity: "2",
    priceUsd: "25",
    valueUsd: "50",
    quantitySource: observed,
    priceSource: {
      ...observed,
      sourceAt: "2026-11-14T00:00:00Z",
      sourceSession: "post_market",
      equityFallback: "market_closed",
    },
  };
  const primary = {
    accountId: main,
    provider: "binance",
    ...totals("100", estimated),
    wallets: [
      {
        wallet: "spot",
        ...totals("20", estimated),
        quantitySource: btc.quantitySource,
        holdings: [btc],
      },
      {
        wallet: "earn",
        ...totals("30", estimated),
        quantitySource: eth.quantitySource,
        holdings: [eth],
      },
      {
        wallet: "funding",
        ...totals("50"),
        quantitySource: observed,
        holdings: [stock],
      },
      {
        wallet: "usdm",
        ...totals("0"),
        quantitySource: observed,
        holdings: [],
      },
    ],
  };
  const strategy = {
    accountId: secondary,
    provider: "okx",
    ...totals(recovered ? "0" : null),
    wallets: ["funding", "trading", "earn"].map((wallet) => ({
      wallet,
      ...totals(recovered ? "0" : null),
      quantitySource: recovered ? observed : missing,
      holdings: [],
    })),
  };
  const share = (value: string) => (hasMain ? value : null);
  function group(key: string, value: string, ratio: string, estimate = false) {
    return { key, ...totals(value, estimate, partial), share: share(ratio) };
  }
  return {
    targetAt: exampleAt,
    asOf: exampleAt,
    ...totals(
      hasMain ? "100" : hasSecondary && recovered ? "0" : null,
      estimated,
      partial,
    ),
    accounts: [primary, strategy].filter(({ accountId }) =>
      includes(accountId),
    ),
    distribution: {
      accounts: [
        ...(hasMain
          ? [{ key: main, ...totals("100", estimated), share: "1" }]
          : []),
        ...(hasSecondary
          ? [
              {
                key: secondary,
                ...totals(recovered ? "0" : null),
                share: recovered ? share("0") : null,
              },
            ]
          : []),
      ],
      wallets: [
        ...(hasMain
          ? [
              {
                ...group("spot", "20", "0.2", estimated),
                ...totals("20", estimated),
              },
              group("earn", "30", "0.3", estimated),
              group("funding", "50", "0.5"),
              { ...group("usdm", "0", "0"), ...totals("0") },
            ]
          : []),
        ...(hasSecondary
          ? strategy.wallets
              .filter(({ wallet }) => !hasMain || wallet === "trading")
              .map((row) => ({
                key: row.wallet,
                ...totals(row.availableTotalUsd),
                share: recovered ? share("0") : null,
              }))
          : []),
      ],
      classes: [
        ...(hasMain
          ? [
              group("other", "50", "0.5", estimated),
              group("us_equity", "50", "0.5"),
            ]
          : []),
        ...(hasSecondary && !hasMain
          ? ["other", "us_equity"].map((key) => ({
              key,
              ...totals(recovered ? "0" : null),
              share: null,
            }))
          : []),
      ],
      symbols: hasMain
        ? [
            {
              ...group("crypto:BTC", "20", "0.2", estimated),
              symbol: "BTC",
              assetClass: "other",
            },
            {
              ...group("crypto:ETH", "30", "0.3", estimated),
              symbol: "ETH",
              assetClass: "other",
            },
            {
              ...group("instrument:MU", "50", "0.5"),
              symbol: "MU",
              assetClass: "us_equity",
            },
          ]
        : [],
    },
  };
}
