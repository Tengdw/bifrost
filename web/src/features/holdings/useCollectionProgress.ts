import { useEffect, useState } from "react";
import {
  readCollectionProgress,
  type CollectionProgressData,
} from "../../api/collectionProgress";
import { RequestError } from "../../api/snapshots";

export function useCollectionProgress({
  selected,
  enabled,
  includePriceDetails,
  pricesOnly,
  revision,
  onUnauthorized,
}: {
  selected: readonly string[];
  enabled: boolean;
  includePriceDetails: boolean;
  pricesOnly: boolean;
  revision: number;
  onUnauthorized: () => void;
}) {
  const params = new URLSearchParams();
  if (pricesOnly) params.set("pricesOnly", "true");
  else for (const id of selected) params.append("accountIds", id);
  if (includePriceDetails) params.set("includePriceDetails", "true");
  const query = params.toString();
  const accountQuery = new URLSearchParams();
  for (const id of selected) accountQuery.append("accountIds", id);
  accountQuery.set("quantityOnly", "true");
  const quantityQuery = accountQuery.toString();
  const priceQuery = includePriceDetails
    ? "pricesOnly=true&includePriceDetails=true"
    : "pricesOnly=true";
  const [latest, setLatest] = useState<{
    query: string;
    quantity?: CollectionProgressData["quantity"];
    prices?: CollectionProgressData["prices"];
    quantityError: boolean;
    priceError: boolean;
  }>();

  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    const { signal } = controller;
    let timer: ReturnType<typeof setTimeout>;
    function show(
      quantity?: CollectionProgressData["quantity"],
      prices?: CollectionProgressData["prices"],
    ) {
      if (signal.aborted) return;
      const validPrices = prices && (!includePriceDetails || prices.details);
      setLatest({
        query,
        quantity,
        prices: validPrices ? prices : undefined,
        quantityError: !pricesOnly && !quantity,
        priceError: !validPrices,
      });
    }
    function unauthorized(error: unknown) {
      if (error instanceof RequestError && error.status === 401) {
        if (!signal.aborted) onUnauthorized();
        return true;
      }
      return false;
    }
    async function readSeparately() {
      const [quantity, prices] = await Promise.allSettled([
        readCollectionProgress(quantityQuery, signal),
        readCollectionProgress(priceQuery, signal),
      ]);
      if (signal.aborted) return;
      if (
        (quantity.status === "rejected" && unauthorized(quantity.reason)) ||
        (prices.status === "rejected" && unauthorized(prices.reason))
      )
        return;
      show(
        quantity.status === "fulfilled" ? quantity.value.quantity : undefined,
        prices.status === "fulfilled" ? prices.value.prices : undefined,
      );
    }
    async function poll() {
      try {
        const data = await readCollectionProgress(query, signal);
        show(pricesOnly ? undefined : data.quantity, data.prices);
      } catch (error) {
        if (signal.aborted || unauthorized(error)) return;
        if (
          !pricesOnly &&
          error instanceof RequestError &&
          error.status === 503
        ) {
          await readSeparately();
        } else {
          show();
        }
      }
      if (!signal.aborted) timer = setTimeout(() => void poll(), 3000);
    }
    void poll();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [
    enabled,
    includePriceDetails,
    onUnauthorized,
    priceQuery,
    pricesOnly,
    quantityQuery,
    query,
    revision,
  ]);

  return {
    quantity: latest?.query === query ? latest.quantity : undefined,
    quantityError: latest?.query === query && latest.quantityError,
    prices: latest?.prices,
    error: latest?.priceError,
  };
}
