import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";

const result = await build({
  stdin: {
    contents: `
      export { createAmountFormatters } from "./src/shared/displayAmount";
      export { fallbackAmounts } from "./src/shared/AmountFormattersContext";
    `,
    resolveDir: process.cwd(),
  },
  bundle: true,
  platform: "node",
  format: "esm",
  write: false,
});
const { fallbackAmounts, createAmountFormatters } = await import(
  "data:text/javascript;base64," +
    Buffer.from(result.outputFiles[0].text).toString("base64")
);

test("fallback keeps two cash places and preserves unconfigured asset precision", () => {
  const { assetAmount } = fallbackAmounts;
  for (const asset of ["USD", "usdt", "USDC"]) {
    assert.equal(
      assetAmount("9007199254740993.005", asset),
      "9,007,199,254,740,993.01",
    );
    assert.equal(assetAmount("0", asset), "0.00");
    assert.equal(assetAmount(null, asset), "—");
  }
  assert.equal(
    assetAmount("0.000000000000123000", "UNLISTED"),
    "0.000000000000123",
  );
});

test("configured markets use independent quantity and price scales", () => {
  const f = createAmountFormatters({
    cashDigits: { USD: 0, USDT: 3 },
    holdingQuotePreference: ["USDT", "EUR"],
    markets: {
      spot: {
        BTEUR: ["BT", "EUR", 2, 1],
        BTUSDT: ["BT", "USDT", 5, 8],
        USDTUSD: ["USDT", "USD", 5, 4],
        牛来USDT: ["牛来", "USDT", null, null],
      },
      usdm: { BTUSDT: ["BT", "USDT", 3, 4] },
    },
  });
  assert.equal(f.assetAmount("1.12345678", "BT"), "1.12346");
  assert.equal(f.assetAmount("1.5", "USD"), "2");
  assert.equal(f.marketQuantity("1", "USDTUSD"), "1.000");
  assert.equal(f.marketQuantity("1.12345678", "BTUSDT", "usdm"), "1.123");
  assert.equal(f.marketQuoteAmount("1.1", "BTUSDT", "usdm"), "1.100");
  assert.equal(f.marketPrice("0.000000015", "BTUSDT"), "0.00000002");
  assert.equal(f.marketPrice("0.01009", "BTUSDT", "usdm"), "0.0101");
  assert.equal(f.marketPrice("0.01009000", "牛来usdt"), "0.01009");
  assert.equal(f.assetAmount("1.234567800", "牛来"), "1.2345678");
  assert.equal(f.marketQuantity("-1.234567800", "UNKNOWN"), "-1.2345678");
  assert.equal(fallbackAmounts.assetAmount("1.5", "USD"), "1.50");
});

test("OKX contract lots use product scale and show their original unit", () => {
  const { positionQuantity } = createAmountFormatters({
    cashDigits: { USDT: 2 },
    holdingQuotePreference: ["USDT"],
    markets: {
      spot: { "BTC-USDT": ["BTC", "USDT", 5, 2] },
      swap: { "BTC-USDT-SWAP": ["BTC", "USDT", 1, 2] },
    },
  });
  assert.equal(
    positionQuantity("1.234", "BTC-USDT-SWAP", "contracts"),
    "1.2 张",
  );
  assert.equal(positionQuantity("1.234", "UNKNOWN", "contracts"), "1.234 张");
  assert.equal(
    positionQuantity("-0.123456", "BTC-USDT", "BTC"),
    "-0.12346 BTC",
  );
});
