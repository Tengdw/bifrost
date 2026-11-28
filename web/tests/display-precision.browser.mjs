import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";

const origin = "http://bifrost.test";
const path = "/api/v1/display-precision?exchange=binance";
const day = 24 * 60 * 60_000;
const batchId = "00000000-0000-4000-8000-000000000001";
const coverage = { quality: "complete", reasons: [] };
const browser = await chromium.launch({
  headless: true,
  executablePath:
    process.env.CHROME_BIN ||
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
});

try {
  const page = await browser.newPage();
  page.setDefaultTimeout(10_000);
  await page.clock.install();
  await page.route(origin + "/**", (route) => {
    const { pathname } = new URL(route.request().url());
    switch (pathname) {
      case "/api/v1/capabilities":
        return route.fulfill({ json: { mode: "snapshot" } });
      case "/api/v1/overview":
        return route.fulfill({
          json: {
            batchId,
            asOf: "2026-01-02T02:00:00Z",
            totalUsd: "1000.5",
            pricedSubtotalUsd: "1000.5",
            allocation: [],
            assetClassAllocation: [],
            coverage,
          },
        });
      case "/api/v1/holdings":
        return route.fulfill({
          json: {
            items: [
              {
                accountId: batchId,
                wallet: "spot",
                itemKey: "BTC",
                asset: "BTC",
                assetClass: "other",
                quantity: "1.123456",
                valueUsd: "1000.5",
                coverage,
              },
            ],
            nextCursor: null,
          },
        });
      case "/latest":
        return route.fulfill({
          path: fileURLToPath(new URL("../dist/index.html", import.meta.url)),
        });
      default:
        return pathname.startsWith("/assets/")
          ? route.fulfill({
              path: fileURLToPath(
                new URL("../dist" + pathname, import.meta.url),
              ),
            })
          : route.fulfill({ status: 404 });
    }
  });

  let requests = 0;
  let available = false;
  let cashDigits = 3;
  let quantityDigits = 5;
  await page.route(origin + path, (route) => {
    requests++;
    return available
      ? route.fulfill({
          json: {
            cashDigits: { USD: cashDigits, USDT: 2, USDC: 2 },
            holdingQuotePreference: ["USDT"],
            markets: {
              spot: { BTCUSDT: ["BTC", "USDT", quantityDigits, 2] },
              usdm: {},
            },
          },
        })
      : route.fulfill({ status: 503, json: { code: "unavailable" } });
  });

  const precisionResponse = () =>
    page.waitForResponse((response) => response.url() === origin + path);
  const total = page.locator('dt:text-is("组合总额（USD）") + dd');
  const quantity = (name) =>
    page
      .getByRole("region", { name: "同批持仓明细" })
      .getByRole("cell", { name, exact: true });
  const activate = () =>
    page.evaluate(() => {
      document.dispatchEvent(new Event("visibilitychange"));
      window.dispatchEvent(new Event("online"));
    });

  const initialFailure = precisionResponse();
  await page.goto(origin + "/latest");
  assert.equal((await initialFailure).status(), 503);
  await total.filter({ hasText: /^1,000\.50$/ }).waitFor();
  await quantity("1.123456").waitFor();

  available = true;
  const initialRecovery = precisionResponse();
  await page.clock.fastForward(61_000);
  assert.equal((await initialRecovery).status(), 200);
  await total.filter({ hasText: /^1,000\.500$/ }).waitFor();
  await quantity("1.12346").waitFor();

  available = false;
  await page.clock.fastForward(day - 60_000);
  await activate();
  await activate();
  await page.clock.runFor(100);
  assert.equal(
    requests,
    2,
    "Activation must not fetch rules before they are due",
  );
  const refreshFailure = precisionResponse();
  await page.clock.fastForward(61_000);
  const failed = await refreshFailure;
  assert.equal(failed.status(), 503);
  await failed.finished();
  await page.clock.runFor(100);
  assert.equal(await total.textContent(), "1,000.500");
  assert.equal(await quantity("1.12346").count(), 1);

  available = true;
  cashDigits = 4;
  quantityDigits = 3;
  await page.clock.fastForward(day - 60_000);
  await activate();
  await page.clock.runFor(100);
  assert.equal(
    requests,
    3,
    "Failed refresh must keep the daily cadence when rules are cached",
  );
  const recovery = precisionResponse();
  await page.clock.fastForward(61_000);
  assert.equal((await recovery).status(), 200);
  await total.filter({ hasText: /^1,000\.5000$/ }).waitFor();
  await quantity("1.123").waitFor();
  assert.equal(requests, 4);

  const preview = await browser.newPage({ offline: true });
  const remoteRequests = [];
  preview.on("request", (request) => {
    if (/^https?:/.test(request.url())) remoteRequests.push(request.url());
  });
  await preview.goto(
    new URL("../../ui-preview/dist/index.html", import.meta.url).href,
  );
  const worth = preview.locator(".worth");
  await worth.filter({ hasText: /^\$[\d,]+\.\d{2}$/ }).waitFor();
  await preview.getByText("缺价", { exact: true }).click();
  await worth.filter({ hasText: /^—$/ }).waitFor();
  assert.deepEqual(remoteRequests, []);
  console.log(
    "Precision fallback, daily refresh, recovery, and offline preview passed.",
  );
} finally {
  await browser.close();
}
