import { z } from "zod";
import { get } from "./snapshots";

const count = z.number().int().nonnegative();
const counts = z.object({
  total: count,
  succeeded: count,
  failed: count,
  running: count,
  waitingRetry: count,
  queued: count,
  interrupted: count,
  other: count,
});
const round = counts.extend({
  targetAt: z.iso.datetime({ offset: true }).nullable(),
});
const progress = z.object({
  quantity: round,
  prices: round.extend({ shared: counts, okxFallback: counts }),
});

export type CollectionCounts = z.infer<typeof counts>;
export type CollectionProgressData = z.infer<typeof progress>;

export function readCollectionProgress(query: string, signal: AbortSignal) {
  return get("sync/progress" + (query ? "?" + query : ""), signal, progress);
}
