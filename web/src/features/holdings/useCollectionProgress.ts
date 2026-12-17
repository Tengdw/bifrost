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
  const [latest, setLatest] = useState<{
    query: string;
    data?: CollectionProgressData;
    error: boolean;
  }>();

  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    const { signal } = controller;
    let timer: ReturnType<typeof setTimeout>;
    async function poll() {
      try {
        const data = await readCollectionProgress(query, signal);
        if (signal.aborted) return;
        if (includePriceDetails && !data.prices.details) {
          setLatest({ query, error: true });
        } else {
          setLatest({ query, data, error: false });
        }
      } catch (error) {
        if (signal.aborted) return;
        if (error instanceof RequestError && error.status === 401) {
          onUnauthorized();
          return;
        }
        setLatest({ query, error: true });
      }
      timer = setTimeout(() => void poll(), 3000);
    }
    void poll();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [enabled, includePriceDetails, query, revision, onUnauthorized]);

  return {
    quantity: latest?.query === query ? latest.data?.quantity : undefined,
    prices: latest?.data?.prices,
    error: latest?.error,
  };
}
