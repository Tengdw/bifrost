import type {
  CollectionCounts,
  CollectionPriceDetail,
  CollectionProgressData,
} from "../../web/src/api/collectionProgress";

export function previewPrices(
  observation: number,
  empty: boolean,
): CollectionProgressData["prices"] {
  const targetAt = new Date(observation - 15 * 60_000).toISOString();
  const previousAt = new Date(observation - 30 * 60_000).toISOString();
  const row = {
    scope: "shared",
    price: null,
    collectedAt: null,
    previousSuccess: null,
    reason: "",
    retryReason: "",
    retryCount: null,
    nextRetryAt: null,
  } as const;
  const details: CollectionPriceDetail[] = empty
    ? []
    : [
        {
          ...row,
          instrument: "legacy:us_equity:MU",
          status: "succeeded",
          collectedAt: targetAt,
          price: {
            priceUsd: "103",
            source: "示例长桥",
            sourceSession: "post_market",
            marketAt: targetAt,
            collectedAt: targetAt,
          },
        },
        {
          ...row,
          instrument: "crypto:BTC",
          status: "failed",
          collectedAt: targetAt,
          reason: "no_eligible_market_quote",
          retryReason: "timeout",
          retryCount: 2,
          previousSuccess: {
            priceUsd: "60000",
            source: "示例币安现货",
            sourceSession: null,
            marketAt: previousAt,
            collectedAt: previousAt,
          },
        },
        {
          ...row,
          instrument: "crypto:ETH",
          status: "waitingRetry",
          retryReason: "rate_limited",
          retryCount: 1,
          nextRetryAt: new Date(observation - 14 * 60_000).toISOString(),
        },
        {
          ...row,
          instrument: "crypto:BTC",
          scope: "okx_usdt_fallback",
          status: "running",
        },
      ];
  const counts = (scope?: CollectionPriceDetail["scope"]): CollectionCounts => {
    const result = {
      total: 0,
      succeeded: 0,
      failed: 0,
      running: 0,
      waitingRetry: 0,
      queued: 0,
      interrupted: 0,
      other: 0,
    };
    for (const row of details) {
      if (scope && row.scope !== scope) continue;
      result.total++;
      result[row.status]++;
    }
    return result;
  };
  return {
    targetAt: empty ? null : targetAt,
    ...counts(),
    shared: counts("shared"),
    okxFallback: counts("okx_usdt_fallback"),
    details,
  };
}
