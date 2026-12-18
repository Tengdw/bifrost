import { z } from "zod";
import { get } from "./snapshots";

const time = z.iso.datetime({ offset: true }).nullable();
const count = z.number().int().nonnegative();
const run = z.object({
  state: z.string(),
  reason: z.string(),
  lastExecutedAt: time,
  lastSuccessAt: time,
  durationMs: count.nullable(),
  consecutiveFailures: count,
  retryCount: count.nullable(),
  nextRetryAt: time,
});
const phase = z.string().nullable();
const diagnostics = z.object({
  wallets: z.array(
    run.extend({
      batchId: z.uuid(),
      accountId: z.uuid(),
      wallet: z.string(),
      requestPhase: phase,
    }),
  ),
  prices: z.array(
    run.extend({
      instrument: z.string(),
      scope: z.string(),
      targetAt: time,
      requestPhase: phase,
    }),
  ),
  requests: z.array(
    run.extend({
      exchange: z.string(),
      route: z.string(),
      accountId: z.string(),
      lastFailureReason: z.string(),
      retrySkippedReason: z.string().optional(),
    }),
  ),
  closingBackfill: run.omit({ lastExecutedAt: true }).extend({
    reason: z.string().default(""),
    startedAt: time,
    finishedAt: time,
    targetAt: time,
    pending: count,
    filled: count,
    request: z.object({
      requestPhase: phase,
      retryCount: count,
      retryReason: z.string().nullable(),
      nextRetryAt: time,
    }),
  }),
  closingFailures: z.array(
    z.object({
      targetAt: z.iso.datetime({ offset: true }),
      instrument: z.string(),
      scope: z.string(),
      origin: z.enum(["live", "backfill"]),
      attemptedAt: time,
      reason: z.string(),
      recoveredAt: time,
    }),
  ),
});

export type CollectionDiagnostics = z.infer<typeof diagnostics>;
export type CollectionRun = z.infer<typeof run>;
export function readCollectionDiagnostics(signal: AbortSignal) {
  return get("sync/diagnostics", signal, diagnostics);
}
