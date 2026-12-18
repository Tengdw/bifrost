import { useEffect, useState } from "react";
import {
  readCollectionProgress,
  type CollectionProgressData,
} from "../../api/collectionProgress";
import { RequestError } from "../../api/snapshots";

const refreshInterval = 3000;
const requestTimeout = 5000;

type ProgressState = Partial<CollectionProgressData> & {
  query: string;
  quantityError?: boolean;
  priceError?: boolean;
};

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
  const [latest, setLatest] = useState<ProgressState>();

  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    const { signal } = controller;
    const timers = new Set<ReturnType<typeof setTimeout>>();

    function update(progress: Partial<ProgressState>) {
      if (signal.aborted) return;
      setLatest((previous) => ({
        prices: previous?.prices,
        priceError: previous?.priceError,
        ...(previous?.query === query ? previous : { query }),
        ...progress,
      }));
    }
    function quantityState(quantity?: CollectionProgressData["quantity"]) {
      return { quantity, quantityError: !pricesOnly && !quantity };
    }
    function priceState(prices?: CollectionProgressData["prices"]) {
      const valid = prices && (!includePriceDetails || prices.details);
      return { prices: valid ? prices : undefined, priceError: !valid };
    }

    async function poll(
      readQuery: string,
      show: (data?: CollectionProgressData) => void,
      splitOnUnavailable = false,
    ) {
      const deadline = AbortSignal.timeout(requestTimeout);
      const requestSignal = AbortSignal.any([signal, deadline]);
      try {
        const data = await readCollectionProgress(readQuery, requestSignal);
        show(data);
      } catch (error) {
        if (signal.aborted) return;
        if (error instanceof RequestError && error.status === 401) {
          controller.abort();
          onUnauthorized();
          return;
        }
        if (
          splitOnUnavailable &&
          (deadline.aborted ||
            (error instanceof RequestError && error.status === 503))
        ) {
          void poll(quantityQuery, (data) =>
            update(quantityState(data?.quantity)),
          );
          void poll(priceQuery, (data) => update(priceState(data?.prices)));
          return;
        }
        show();
      }
      if (signal.aborted) return;
      const timer = setTimeout(() => {
        timers.delete(timer);
        if (!signal.aborted) void poll(readQuery, show, splitOnUnavailable);
      }, refreshInterval);
      timers.add(timer);
    }
    void poll(
      query,
      (data) =>
        update({
          ...quantityState(pricesOnly ? undefined : data?.quantity),
          ...priceState(data?.prices),
        }),
      !pricesOnly,
    );
    return () => {
      controller.abort();
      for (const timer of timers) clearTimeout(timer);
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
