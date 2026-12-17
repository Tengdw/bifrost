import { useState } from "react";
import type {
  CollectionDiagnostics,
  CollectionRun,
} from "../../web/src/api/collectionDiagnostics";
import { CollectionDiagnosticsPanel } from "../../web/src/features/holdings/CollectionDiagnostics";

const at = "2026-11-16T06:30:00Z";
const target = "2026-11-15T15:45:00Z";
const retry = "2026-11-16T06:35:00Z";
const scenarios = {
  limited: "限频",
  circuit: "熔断",
  probe: "恢复探测",
  resumed: "重启后待回补",
  filled: "回补完成",
};
type Scenario = keyof typeof scenarios;
const run: CollectionRun = {
  state: "succeeded",
  reason: "",
  lastExecutedAt: at,
  lastSuccessAt: at,
  durationMs: 842,
  consecutiveFailures: 0,
  retryCount: 0,
  nextRetryAt: null,
};

export function CollectionDiagnosticsExample({
  accountNames,
  selected,
}: {
  accountNames: ReadonlyMap<string, string>;
  selected: string[];
}) {
  const [scenario, setScenario] = useState<Scenario>("limited");
  const filled = scenario === "filled";
  const restarted = scenario === "resumed";
  const probing = scenario === "probe";
  const limited = scenario === "limited" || restarted;
  const data: CollectionDiagnostics = {
    wallets: [
      {
        ...run,
        batchId: "00000000-0000-4000-8000-000000000001",
        accountId: "0",
        wallet: "spot",
        requestPhase: null,
      },
    ],
    prices: [
      {
        ...run,
        state: "failed",
        reason: "no_eligible_market_quote",
        lastSuccessAt: null,
        retryCount: null,
        consecutiveFailures: 1,
        instrument: "crypto:BTC",
        scope: "shared",
        targetAt: target,
        requestPhase: null,
      },
    ],
    requests: [
      {
        ...run,
        accountId: "",
        exchange: "binance",
        route: "/api/v3/klines",
        state: filled
          ? "succeeded"
          : probing
            ? "probing"
            : limited
              ? "rate_limited"
              : "circuit_open",
        reason: filled ? "" : limited ? "rate_limited" : "circuit_open",
        lastFailureReason: limited ? "rate_limited" : "upstream_unavailable",
        lastSuccessAt: filled ? at : null,
        durationMs: probing ? null : run.durationMs,
        consecutiveFailures: scenario === "circuit" || probing ? 5 : 0,
        nextRetryAt: filled || probing ? null : retry,
      },
    ],
    closingBackfill: {
      ...run,
      state: filled ? "complete" : probing ? "running" : "pending",
      reason: filled || probing ? "" : "closing_prices_unavailable",
      startedAt: at,
      finishedAt: probing ? null : at,
      targetAt: target,
      lastSuccessAt: filled ? at : null,
      durationMs: probing ? null : run.durationMs,
      pending: filled ? 0 : 2,
      filled: filled ? 2 : 0,
      consecutiveFailures: filled || probing ? 0 : 1,
      nextRetryAt: filled || probing ? null : retry,
      request: {
        requestPhase: probing ? "requesting" : null,
        retryReason: null,
        retryCount: 0,
        nextRetryAt: null,
      },
    },
    closingFailures: [
      {
        instrument: "crypto:BTC",
        scope: "shared",
        origin: "live",
        targetAt: target,
        attemptedAt: target,
        reason: "no_eligible_market_quote",
        recoveredAt: filled ? at : null,
      },
    ],
  };
  return (
    <CollectionDiagnosticsPanel
      data={data}
      selected={selected}
      accountLabel={(id) => accountNames.get(id) ?? id}
      controls={
        <label className="collection-field">
          <span>诊断示例状态</span>
          <select
            value={scenario}
            onChange={(event) => {
              const choice = event.currentTarget.value;
              if (Object.hasOwn(scenarios, choice))
                setScenario(choice as Scenario);
            }}
          >
            {Object.entries(scenarios).map(([value, label]) => (
              <option key={value} value={value}>
                {label}
              </option>
            ))}
          </select>
        </label>
      }
    />
  );
}
