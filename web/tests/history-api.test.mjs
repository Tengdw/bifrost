import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";

const { outputFiles } = await build({
  stdin: {
    contents:
      'export * from "./src/api/dashboard.ts"; export * from "./src/api/valuation.ts";',
    resolveDir: process.cwd(),
  },
  bundle: true,
  platform: "node",
  format: "esm",
  write: false,
});
const api = await import(
  "data:text/javascript;base64," +
    Buffer.from(outputFiles[0].text).toString("base64")
);

test("performance, calendar and date detail use the same server valuation anchor", async () => {
  const included = "00000000-0000-4000-8000-000000000001";
  const excluded = "00000000-0000-4000-8000-000000000002";
  const batch = "00000000-0000-4000-8000-000000000010";
  const date = "2026-05-10";
  const anchor = {
    targetAt: "2026-05-10T09:45:00+08:00",
    asOf: "2026-05-10T09:46:00+08:00",
    valuationId: "00000000-0000-4000-8000-000000000011",
  };
  const coverage = { quality: "partial", reasons: ["部分资产未计入"] };
  const comparison = {
    openingAt: "2026-05-09T23:45:00+08:00",
    closingAt: anchor.targetAt,
    comparableAccountIds: [included],
    excludedAccounts: [
      { accountId: excluded, reason: "closing_equity_unavailable" },
    ],
    estimated: true,
  };
  const config = {
    independentSnapshots: true,
    coverage,
    comparison,
    pnlUsd: "10",
    returnRate: "0.1",
    netFlowUsd: null,
  };
  const day = {
    ...config,
    date,
    observedAt: anchor.asOf,
    openingUsd: "100",
    closingUsd: null,
    assetChangeUsd: "10",
    returnMissingReason: null,
    closingValuation: {
      ...anchor,
      strictTotalUsd: null,
      availableTotalUsd: null,
      pricedSubtotalUsd: "160",
      estimated: true,
      priceStaleness: "under_1h",
    },
  };
  const requests = [];
  const oldFetch = globalThis.fetch;
  globalThis.fetch = async (input) => {
    const url = new URL(input, "https://bifrost.test");
    requests.push(url);
    if (url.pathname.endsWith("/valuation")) {
      return Response.json({
        ...anchor,
        strictTotalUsd: null,
        availableTotalUsd: null,
        pricedSubtotalUsd: "160",
        quality: "partial",
        estimated: true,
        accounts: [],
        distribution: { accounts: [], wallets: [], classes: [], symbols: [] },
      });
    }
    if (url.pathname.endsWith("/performance")) {
      return Response.json({
        ...config,
        from: "2026-05-04",
        to: date,
        days: [day],
      });
    }
    if (url.pathname.endsWith("/calendar")) {
      return Response.json({
        ...config,
        month: "2026-05",
        days: [day],
        recordedPnlSumUsd: null,
        recordedChangeSumUsd: null,
        pnlDays: 1,
        changeDays: 1,
      });
    }
    return Response.json(day);
  };
  try {
    const signal = new AbortController().signal;
    const ids = [included, excluded];
    const overview = await api.latestValuation(signal, ids, new Map());
    const latest = requests.shift();
    assert.equal(latest.searchParams.get("basis"), "latest");
    assert.equal(latest.searchParams.has("targetAt"), false);
    assert.equal(latest.searchParams.has("asOf"), false);
    const responses = await Promise.all([
      api.historyWindow(signal, ids, 7, batch, overview.independent),
      api.historyCalendar(signal, ids, "2026-05", batch, overview.independent),
      api.historyDay(signal, ids, date, batch, overview.independent),
    ]);
    for (const request of requests) {
      assert.equal(request.searchParams.get("targetAt"), anchor.targetAt);
      assert.equal(request.searchParams.get("asOf"), anchor.asOf);
      assert.equal(request.searchParams.get("valuationId"), anchor.valuationId);
      assert.equal(request.searchParams.get("basis"), "latest");
      assert.equal(request.searchParams.has("batchId"), false);
      assert.deepEqual(request.searchParams.getAll("accountIds"), ids);
    }
    assert.deepEqual(responses[0].days[0], responses[2]);
    assert.deepEqual(responses[1].days[0], responses[2]);
    assert.equal(responses[2].closingUsd, null);
    assert.equal(responses[2].closingValuation.pricedSubtotalUsd, "160");
    assert.deepEqual(responses[2].comparison, comparison);
  } finally {
    globalThis.fetch = oldFetch;
  }
});
