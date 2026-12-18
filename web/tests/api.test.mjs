import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
const result = await build({
  entryPoints: ["src/api/snapshots.ts"],
  bundle: true,
  platform: "node",
  format: "esm",
  write: false,
});
const api = await import(
  "data:text/javascript;base64," +
    Buffer.from(result.outputFiles[0].text).toString("base64")
);
const id = "00000000-0000-4000-8000-000000000001",
  batch = "00000000-0000-4000-8000-000000000010";
const coverage = { quality: "partial", reasons: ["缺价"] };
const overview = {
  batchId: batch,
  asOf: "2026-01-02T02:00:00Z",
  totalUsd: null,
  pricedSubtotalUsd: "800",
  allocation: [],
  assetClassAllocation: [],
  coverage,
};
test("account selection stays on overview and fixed-batch details; unknown amount survives", async () => {
  const requests = [];
  globalThis.fetch = async (url) => {
    requests.push(url);
    return Response.json(
      requests.length === 1 ? overview : { items: [], nextCursor: null },
    );
  };
  const data = await api.latest(new AbortController().signal, [id]);
  assert.equal(data.overview.totalUsd, null);
  assert.equal(data.overview.pricedSubtotalUsd, "800");
  assert.match(requests[0], new RegExp("accountIds=" + id));
  assert.match(requests[1], new RegExp("accountIds=" + id));
  assert.match(requests[1], new RegExp("batchId=" + batch));
});
test("invalid decimal from server is rejected before rendering", async () => {
  globalThis.fetch = async () => Response.json({ ...overview, totalUsd: 800 });
  await assert.rejects(api.latest(new AbortController().signal));
});
test("account mutation sends JSON without persisting credentials in storage", async () => {
  let request;
  globalThis.fetch = async (url, init) => {
    request = { url, init };
    return Response.json({
      id,
      alias: "A",
      exchange: "binance",
      enabledFrom: "2026-01-02T02:00:00Z",
      disabledAt: null,
    });
  };
  await api.bindAccount({
    alias: "A",
    apiKey: "synthetic",
    apiSecret: "synthetic",
  });
  assert.equal(request.init.method, "POST");
  assert.equal(request.url, "/api/v1/accounts");
  assert.deepEqual(JSON.parse(request.init.body), {
    alias: "A",
    apiKey: "synthetic",
    apiSecret: "synthetic",
  });
});

test("batch_running remains a distinct retryable state", async () => {
  globalThis.fetch = async () =>
    Response.json({ code: "batch_running" }, { status: 409 });
  await assert.rejects(
    api.latest(new AbortController().signal),
    (e) => e instanceof api.RequestError && e.code === "batch_running",
  );
});
test("stale wallet and quote evidence are preserved separately from totals", async () => {
  const stale = {
    accountId: id,
    wallet: "funding",
    batchId: batch,
    observedAt: "2026-01-01T02:00:00Z",
    valueUsd: "1000",
    reason: "采集失败",
    items: [
      {
        asset: "EQ_MU",
        assetClass: "us_equity",
        quantity: "2",
        valueUsd: "200",
        itemKey: "EQ_MU",
      },
    ],
    positions: [],
  };
  let count = 0;
  globalThis.fetch = async () =>
    Response.json(
      ++count === 1
        ? { ...overview, staleWallets: [stale] }
        : { items: [], nextCursor: null },
    );
  const result = await api.latest(new AbortController().signal);
  assert.equal(result.overview.totalUsd, null);
  assert.equal(result.overview.staleWallets[0].valueUsd, "1000");
});

test("accounts discover credential fields and use regional OKX rotation payloads", async (t) => {
  const provider = {
    provider: "okx",
    displayName: "OKX",
    wallets: ["funding", "trading", "earn"],
    credentialFields: ["apiKey", "apiSecret", "passphrase", "region"],
    features: { tradeReplay: false },
  };
  const credentials = {
    apiKey: "synthetic-api-key",
    apiSecret: "synthetic-api-secret",
    passphrase: "synthetic-api-passphrase",
    region: "eu",
  };
  const account = {
    id,
    alias: "示例 OKX",
    provider: provider.provider,
    providerName: provider.displayName,
    exchange: provider.provider,
    wallets: provider.wallets,
    features: provider.features,
    enabledFrom: overview.asOf,
    disabledAt: null,
  };
  const fetch = t.mock.method(globalThis, "fetch", async (url) =>
    Response.json(url.endsWith("/providers") ? [provider] : account),
  );
  assert.deepEqual(await api.accountProviders(new AbortController().signal), [
    provider,
  ]);
  assert.deepEqual(await api.rotateAccount(id, credentials), account);
  assert.equal(
    fetch.mock.calls[1].arguments[0],
    "/api/v1/accounts/" + id + "/credentials",
  );
  assert.equal(fetch.mock.calls[1].arguments[1].method, "PUT");
  assert.deepEqual(
    JSON.parse(fetch.mock.calls[1].arguments[1].body),
    credentials,
  );
});

test("OKX position metadata and coverage survive independently of nullable amounts", async (t) => {
  const [first, second] = ["pos1", "pos2"].map((positionId) => ({
    positionId,
    accountId: id,
    provider: "okx",
    wallet: "trading",
    symbol: "BTC-USDT-SWAP",
    side: "long",
    quantity: "0.25",
    quantityUnit: "contracts",
    marginMode: "isolated",
    marginAsset: "USDT",
    entryPrice: null,
    markPrice: null,
    unrealized: null,
    notional: null,
    observedAt: overview.asOf,
  }));
  const issue = {
    accountId: id,
    provider: "okx",
    wallet: "trading",
    quality: "partial",
    reason: "部分仓位明细读取失败",
    observedAt: overview.asOf,
  };
  t.mock.method(globalThis, "fetch", async (url) => {
    const query = new URL(url, "http://bifrost.test").searchParams;
    assert.equal(query.get("batchId"), batch);
    assert.equal(query.get("accountIds"), id);
    const cursor = query.get("cursor");
    return Response.json({
      items: [cursor ? second : first],
      nextCursor: cursor ? null : "page-2",
      positionCoverage: [issue],
    });
  });
  const result = await api.positions(new AbortController().signal, [id], batch);
  assert.deepEqual(result.items, [first, second]);
  assert.deepEqual(result.coverage, [issue]);
});

test("holding pagination restarts the same batch after two changes", async () => {
  let pageVersion = 0;
  let overviewReads = 0;
  const holding = (itemKey) => ({
    accountId: id,
    wallet: "spot",
    itemKey,
    asset: itemKey,
    assetClass: "other",
    quantity: "1",
    valueUsd: null,
    coverage,
  });
  globalThis.fetch = async (input) => {
    const url = new URL(input, "https://bifrost.test");
    if (url.pathname.endsWith("/overview")) {
      overviewReads++;
      return Response.json(overview);
    }
    assert.equal(url.searchParams.get("batchId"), batch);
    assert.equal(url.searchParams.get("accountIds"), id);
    const cursor = url.searchParams.get("cursor");
    if (cursor === null) {
      pageVersion++;
      return Response.json({
        ...(pageVersion === 1
          ? { overview: { ...overview, pricedSubtotalUsd: "999" } }
          : {}),
        items: [holding("first" + pageVersion)],
        quantitySnapshots: [
          { accountId: id, wallet: "spot", state: "v" + pageVersion },
        ],
        nextCursor: "cursor" + pageVersion,
      });
    }
    assert.equal(cursor, "cursor" + pageVersion);
    if (pageVersion <= 2) {
      return Response.json({ code: "holding_rows_changed" }, { status: 409 });
    }
    return Response.json({ items: [holding("last")], nextCursor: null });
  };
  const result = await api.latest(new AbortController().signal, [id]);
  assert.equal(overviewReads, 1);
  assert.equal(pageVersion, 3);
  assert.deepEqual(
    result.items.map((item) => item.itemKey),
    ["first3", "last"],
  );
  assert.equal(result.quantitySnapshots[0].state, "v3");
  assert.equal(result.overview.pricedSubtotalUsd, "800");
});
