import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";

const result = await build({
  entryPoints: ["src/api/displayPrecision.ts"],
  bundle: true,
  platform: "node",
  format: "esm",
  write: false,
});
const { displayPrecision } = await import(
  "data:text/javascript;base64," +
    Buffer.from(result.outputFiles[0].text).toString("base64")
);
const precision = {
  cashDigits: { USD: 2, USDT: 2, USDC: 0 },
  holdingQuotePreference: ["USDT", "USDC"],
  markets: {
    spot: { 牛来USDT: ["牛来", "USDT", null, 5] },
    usdm: { BTCUSDT: ["BTC", "USDT", 3, null] },
  },
};

test("precision fetch uses the authenticated same-origin session and bypasses the cache", async (t) => {
  const signal = new AbortController().signal;
  t.mock.method(globalThis, "fetch", async (url, options) => {
    assert.equal(url, "/api/v1/display-precision?exchange=binance");
    assert.deepEqual(options, {
      cache: "no-store",
      credentials: "same-origin",
      signal,
    });
    return Response.json(precision);
  });
  assert.deepEqual(await displayPrecision("binance", signal), precision);
});

test("precision API rejects malformed cash, quote preferences and market tuples", async (t) => {
  const signal = new AbortController().signal;
  const invalid = [
    { ...precision, cashDigits: { USD: 2.5 } },
    { ...precision, cashDigits: { USD: 21 } },
    { ...precision, holdingQuotePreference: [null] },
    { ...precision, markets: { spot: {} } },
    {
      ...precision,
      markets: { spot: {}, usdm: { BTCUSDT: ["BTC", "USDT", 3] } },
    },
    {
      ...precision,
      markets: { spot: {}, usdm: { BTCUSDT: ["BTC", "USDT", 3, -1] } },
    },
  ];
  let payload;
  t.mock.method(globalThis, "fetch", async () => Response.json(payload));
  for (const value of invalid) {
    payload = value;
    await assert.rejects(displayPrecision("binance", signal), {
      name: "ZodError",
    });
  }
});

test("OKX precision accepts published product markets", async (t) => {
  const signal = new AbortController().signal;
  const okx = {
    ...precision,
    markets: {
      spot: {},
      swap: { "BTC-USDT-SWAP": ["BTC", "USDT", 1, 2] },
      futures: {},
      option: {},
      margin: {},
    },
  };
  t.mock.method(globalThis, "fetch", async (url) => {
    assert.equal(url, "/api/v1/display-precision?exchange=okx");
    return Response.json(okx);
  });
  assert.deepEqual(await displayPrecision("okx", signal), okx);
});
