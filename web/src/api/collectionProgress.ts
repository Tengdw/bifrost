import { z } from "zod";
import { equityFallback, equityQuoteSession } from "./equityQuote";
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
const time = z.iso.datetime({ offset: true }).nullable();
const taskPrice = z.object({
  priceUsd: z.string().regex(/^\d+(?:\.\d+)?$/),
  source: z.string().nullable(),
  sourceSession: equityQuoteSession.nullable(),
  equityFallback: equityFallback.nullish(),
  marketAt: time,
  collectedAt: time,
});
const priceEvidence = z.object({
  instrument: z.string(),
  scope: z.enum(["shared", "okx_usdt_fallback"]),
  status: z.enum([
    "succeeded",
    "failed",
    "running",
    "waitingRetry",
    "queued",
    "interrupted",
    "other",
  ]),
  collectedAt: time,
  price: taskPrice.nullable(),
  reason: z.string(),
  retryReason: z.string(),
  retryCount: count.nullable(),
  nextRetryAt: time,
});

const priceDetail = priceEvidence.extend({
  previousSuccess: taskPrice.nullable(),
});
const dateTime = z.iso.datetime({ offset: true });
const priceHistory = z.object({
  asOf: dateTime,
  rows: z.array(priceEvidence.extend({ targetAt: dateTime })),
});

const round = counts.extend({
  targetAt: time,
});
const progress = z.object({
  quantity: round,
  prices: round.extend({
    shared: counts,
    okxFallback: counts,
    details: z.array(priceDetail).optional(),
  }),
});

export type CollectionPriceDetail = z.infer<typeof priceDetail>;
export type CollectionCounts = z.infer<typeof counts>;
export type CollectionProgressData = z.infer<typeof progress>;

export function readCollectionProgress(query: string, signal: AbortSignal) {
  return get("sync/progress" + (query ? "?" + query : ""), signal, progress);
}

export type CollectionPriceHistory = z.infer<typeof priceHistory>;

export function readCollectionPriceHistory(
  instrument: string,
  scope: CollectionPriceDetail["scope"],
  signal: AbortSignal,
) {
  const query = new URLSearchParams({ instrument, scope });
  return get("sync/price-history?" + query, signal, priceHistory);
}
