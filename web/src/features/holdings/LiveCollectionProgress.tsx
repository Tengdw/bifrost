import { useEffect, useState } from "react";
import {
  readCollectionProgress,
  type CollectionProgressData,
} from "../../api/collectionProgress";
import { RequestError } from "../../api/snapshots";
import { CollectionProgress } from "./CollectionProgress";

export function LiveCollectionProgress({
  selected,
  quantityUnavailable,
  revision,
  onUnauthorized,
}: {
  selected: readonly string[];
  quantityUnavailable: boolean;
  revision: number;
  onUnauthorized: () => void;
}) {
  const query = new URLSearchParams(
    selected.map((id) => ["accountIds", id]),
  ).toString();
  const [latest, setLatest] = useState<{
    query: string;
    data?: CollectionProgressData;
    error: boolean;
  }>();

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    let timer: ReturnType<typeof setTimeout>;
    async function poll() {
      try {
        const data = await readCollectionProgress(query, signal);
        if (signal.aborted) return;
        setLatest({ query, data, error: false });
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
  }, [query, revision, onUnauthorized]);

  return (
    <CollectionProgress
      quantity={latest?.query === query ? latest.data?.quantity : undefined}
      prices={latest?.data?.prices}
      error={latest?.error}
      quantityUnavailable={quantityUnavailable}
    />
  );
}
