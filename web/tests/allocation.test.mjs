import assert from "node:assert/strict";
import { test } from "node:test";
import { build } from "esbuild";

const result = await build({
  entryPoints: ["src/features/dashboard/allocation.ts"],
  bundle: true,
  platform: "node",
  format: "esm",
  write: false,
});
const { symbolAllocation } = await import(
  "data:text/javascript;base64," +
    Buffer.from(result.outputFiles[0].text).toString("base64")
);

function symbol(
  name,
  valueUsd,
  share,
  pricedSubtotalUsd = valueUsd,
  pricedShare = share,
) {
  return {
    key: name,
    name,
    valueUsd,
    share,
    pricedSubtotalUsd,
    pricedShare,
    coverage:
      valueUsd === null
        ? { quality: "partial", reasons: ["缺价"] }
        : { quality: "complete", reasons: [] },
  };
}

test("complete valuation uses the exact 1% boundary despite rounded shares", () => {
  const onePercent = symbol("BOUNDARY", "10", "0.01");
  const first = symbol("FIRST", "9.999999999999999999", "0.01");
  const second = symbol("SECOND", "1.1", "0.0011");
  const { groups, other, small, pricedOnly } = symbolAllocation({
    symbols: [onePercent, first, second],
    totalUsd: "1000",
    pricedSubtotalUsd: "1000",
  });
  assert.equal(pricedOnly, false);
  assert.deepEqual(groups, [onePercent, other]);
  assert.deepEqual(small, [first, second]);
  assert.equal(other.valueUsd, "11.099999999999999999");
  assert.equal(other.share, "0.0111");
});

test("partial rows and Others use the priced basis with the same exact threshold", () => {
  const unknown = symbol("UNKNOWN", null, null);
  const onePercent = symbol(
    "BOUNDARY",
    null,
    null,
    "10.000000000000000001",
    "0.01",
  );
  const justBelow = symbol(
    "BELOW",
    null,
    null,
    "10.0000000000000000009",
    "0.01",
  );
  const smallAmount = symbol("SMALL", "0.12", null, "0.12", "0.00012");
  const { groups, other, small, pricedOnly } = symbolAllocation({
    symbols: [onePercent, justBelow, smallAmount, unknown],
    totalUsd: null,
    pricedSubtotalUsd: "1000.0000000000000001",
  });
  assert.equal(pricedOnly, true);
  assert.deepEqual(
    groups.map(({ key }) => key),
    ["BOUNDARY", "UNKNOWN", "其他"],
  );
  assert.equal(groups[0].valueUsd, "10.000000000000000001");
  assert.equal(groups[0].share, "0.01");
  assert.equal(groups[1].valueUsd, null);
  assert.equal(groups[1].share, null);
  assert.deepEqual(
    small.map(({ key }) => key),
    ["BELOW", "SMALL"],
  );
  assert.equal(small[0].valueUsd, "10.0000000000000000009");
  assert.equal(small[0].share, "0.01");
  assert.equal(other.valueUsd, "10.1200000000000000009");
  assert.equal(other.share, "0.01012");
});

test("amounts with no priced share stay separate", () => {
  const symbols = [symbol("SMALL", "0.01", null), symbol("ZERO", "0", null)];
  for (const pricedSubtotalUsd of [null, "0", "-100", "100"]) {
    assert.deepEqual(
      symbolAllocation({ symbols, totalUsd: null, pricedSubtotalUsd }),
      {
        groups: symbols,
        other: null,
        small: [],
        pricedOnly: true,
      },
    );
  }
});
