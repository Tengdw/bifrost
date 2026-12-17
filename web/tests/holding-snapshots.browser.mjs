import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";

const origin = "http://holding-snapshots.test";
const a = "00000000-0000-4000-8000-000000000011";
const b = "00000000-0000-4000-8000-000000000012";
const batchId = "00000000-0000-4000-8000-000000000013";
const targetAt = "2026-11-16T06:30:00Z";
const previous = "2026-11-16T06:15:00Z";
const coverage = { quality: "partial", reasons: [] };
const group = (wallet) => ({
  wallet,
  coverage,
  valueUsd: null,
  pricedSubtotalUsd: null,
  share: null,
});
const snapshot = (state, extra = {}) => ({ state, ...extra });
const source = (state, sourceAt, extra = {}) => ({
  state,
  sourceAt,
  targetAt: sourceAt,
  ...extra,
});
const row = (
  accountId,
  wallet,
  asset,
  quantity,
  valueUsd,
  quantityState,
  priceState,
  valuation,
) => ({
  accountId,
  wallet,
  itemKey: asset,
  asset,
  assetClass: "other",
  quantity,
  valueUsd,
  observedAt: quantity === null ? null : targetAt,
  quantitySnapshot: snapshot(quantityState),
  priceSnapshot: snapshot(priceState, { quoteScope: "shared" }),
  coverage,
  valuation,
});
const items = [
  {
    ...row(a, "funding", "MISSING", "2", null, "succeeded", "failed", {
      quantity: "2",
      valueUsd: "246",
      priceUsd: "123",
      quantitySource: source("observed", targetAt),
      priceSource: source("carried", "2026-11-16T06:11:00Z", {
        marketAt: previous,
        fxMarketAt: "2026-11-16T06:11:00Z",
        quoteSource: "合成报价源",
        sourceSession: "post_market",
        equityFallback: "session_no_trades",
      }),
    }),
    priceSnapshot: snapshot("failed", {
      quoteScope: "shared",
      reason: "price_source_permission_denied",
    }),
  },
  row(a, "spot", "BOTH", null, null, "failed", "failed", {
    quantity: "7",
    valueUsd: null,
    priceUsd: null,
    quantitySource: source("carried", previous),
    priceSource: source("unknown", null),
  }),
  row(b, "spot", "ZERO", "0", "0", "succeeded", "not_required"),
  {
    ...row(b, "spot", "FRESH", "3", "9", "succeeded", "succeeded", {
      quantity: "0",
      valueUsd: "0",
      priceUsd: null,
      quantitySource: source("observed", targetAt),
      priceSource: source("not_required", null),
    }),
    price: {
      priceUsd: "3",
      source: "合成恢复报价",
      path: "FRESH/USD",
      pricedAt: targetAt,
      sourceSession: "regular",
    },
    batchMissingPriceReason: "FRESH 3 单位缺价",
    coverage: { quality: "complete", reasons: [] },
  },
];
const accounts = [
  { id: a, alias: "合成甲", wallets: ["spot", "funding", "earn"] },
  { id: b, alias: "合成乙", wallets: ["spot"] },
].map((account) => ({
  ...account,
  provider: "binance",
  enabledFrom: previous,
  disabledAt: null,
}));
const overview = (active) => ({
  batchId,
  asOf: targetAt,
  observedAt: targetAt,
  totalUsd: null,
  pricedSubtotalUsd: null,
  allocation: [...new Set(active.flatMap(({ wallets }) => wallets))].map(group),
  accountRows: active.map(({ id, provider, wallets }) => ({
    accountId: id,
    provider,
    wallets: wallets.map(group),
  })),
  assetClassAllocation: [],
  coverage,
});
const browser = await chromium.launch({
  headless: true,
  executablePath:
    process.env.CHROME_BIN ||
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
});
try {
  const page = await browser.newPage();
  page.setDefaultTimeout(5000);
  await page.route(origin + "/**", async (route) => {
    const url = new URL(route.request().url());
    const selected = url.searchParams.getAll("accountIds");
    const active = accounts.filter(
      ({ id }) => !selected.length || selected.includes(id),
    );
    switch (url.pathname) {
      case "/api/v1/capabilities":
        return route.fulfill({
          json: { mode: "synthetic", independentSnapshots: true },
        });
      case "/api/v1/accounts":
        return route.fulfill({ json: accounts });
      case "/api/v1/overview":
        return route.fulfill({ json: overview(active) });
      case "/api/v1/holdings":
        return route.fulfill({
          json: {
            targetAt,
            overview: {
              ...overview(active),
              pricedSubtotalUsd: active.some(({ id }) => id === b) ? "9" : null,
            },
            nextCursor: null,
            items: items.filter((item) =>
              active.some(({ id }) => id === item.accountId),
            ),
            quantitySnapshots: active.flatMap(({ id, wallets }) =>
              wallets.map((wallet) => ({
                accountId: id,
                wallet,
                state:
                  id === a && wallet !== "funding" ? "failed" : "succeeded",
              })),
            ),
          },
        });
      case "/":
      case "/latest":
        return route.fulfill({
          path: fileURLToPath(new URL("../dist/index.html", import.meta.url)),
          contentType: "text/html",
        });
      default:
        return url.pathname.startsWith("/assets/")
          ? route.fulfill({
              path: fileURLToPath(
                new URL("../dist" + url.pathname, import.meta.url),
              ),
            })
          : route.fulfill({ status: 404 });
    }
  });
  const table = page
    .getByRole("table", { name: "" })
    .filter({ has: page.getByRole("columnheader", { name: "数量快照" }) });
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 920 });
    await page.goto(origin + "/latest");
    await table.getByRole("columnheader", { name: "价格快照" }).waitFor();
    const missing = table.getByRole("row").filter({ hasText: "MISSING" });
    assert.match(await missing.innerText(), /已采集\s+失败/);
    const both = table.getByRole("row").filter({ hasText: "BOTH" });
    assert.match(await both.innerText(), /失败\s+失败/);
    assert.match(
      await table.getByRole("row").filter({ hasText: "ZERO" }).innerText(),
      /0(?:\.00)?\s+0\.00\s+已采集\s+无需报价/,
    );
    assert.match(
      await table.getByRole("row").filter({ hasText: "FRESH" }).innerText(),
      /已采集\s+已采集/,
    );
    await page.getByText(/赚币钱包.*数量快照失败/).waitFor();
    await missing.getByRole("button", { name: "展开 MISSING 持仓" }).click();
    await table
      .getByText(/123\.00 USD.*合成报价源.*14:11.*盘后.*本时段无成交，沿用前价/)
      .waitFor();
    await table.getByText("价格证据", { exact: true }).waitFor();
    await table.getByText("行情权限不足", { exact: true }).waitFor();
    assert.equal(
      await page.locator('dt:text-is("已估值小计（USD）") + dd').textContent(),
      "9.00",
    );
    const fresh = table.getByRole("row").filter({ hasText: "FRESH" });
    await fresh.getByRole("button", { name: "展开 FRESH 持仓" }).click();
    await table.getByText("原批次缺价", { exact: true }).waitFor();
    await table.getByText("FRESH 3 单位缺价", { exact: true }).waitFor();
    await table
      .getByText(/3\.00 USD.*合成恢复报价.*14:30.*FRESH\/USD.*常规盘/)
      .waitFor();
    async function visibility(action) {
      await page.goto(origin + "/");
      await page.getByRole("button", { name: action + "金额和数量" }).click();
      await page.goto(origin + "/latest");
    }
    await visibility("隐藏");
    await missing.getByRole("button", { name: "展开 MISSING 持仓" }).click();
    await table.getByText(/123\.00 USD.*合成报价源/).waitFor();
    await fresh.getByRole("button", { name: "展开 FRESH 持仓" }).click();
    await table.getByText(/FRESH.*缺价/).waitFor();
    assert.equal(
      await table.getByText("FRESH 3 单位缺价", { exact: true }).count(),
      0,
    );
    assert.match(await table.innerText(), /\*\*\*\*/);
    assert.doesNotMatch(await table.innerText(), /246\.00/);
    await visibility("显示");
    await page.getByLabel("持仓钱包").selectOption("earn");
    await table.getByText(/本批持仓未观察或不完整/).waitFor();
    await page.getByLabel("持仓钱包").selectOption("");
    const account = page.getByRole("combobox", { name: "账号范围" });
    await account.click();
    await page
      .locator(".ant-select-dropdown:visible")
      .getByText("合成乙 · 币安", { exact: true })
      .click();
    await account.press("Escape");
    await table.getByText("FRESH", { exact: true }).waitFor();
    assert.equal(await table.getByText("MISSING", { exact: true }).count(), 0);
    assert.equal(
      await page.evaluate(
        () => document.documentElement.scrollWidth - innerWidth,
      ),
      0,
    );
  }

  const offline = new URL(
    "../../ui-preview/dist/index.html#/holdings",
    import.meta.url,
  );
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 920 });
    await page.goto(offline.href);
    await page.reload();
    await table.getByRole("columnheader", { name: "价格快照" }).waitFor();
    await table.getByRole("button", { name: "展开 MU 持仓" }).click();
    await table.getByText("观察时间", { exact: true }).waitFor();
    await table.getByText(/103 USD.*示例长桥.*盘后.*休市沿用/).waitFor();
    assert.equal(
      await page.evaluate(
        () => document.documentElement.scrollWidth - innerWidth,
      ),
      0,
    );
  }
  console.log(
    "Holding snapshots: formal mock and offline preview passed at 1440px and 390px",
  );
} finally {
  await browser.close();
}
