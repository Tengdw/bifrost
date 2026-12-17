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
  let observedAt = "2026-01-02T02:15:33Z";
  await page.route(origin + "/**", (route) => {
    const { pathname, searchParams } = new URL(route.request().url());
    switch (pathname) {
      case "/api/v1/capabilities":
        return route.fulfill({ json: { mode: "snapshot" } });
      case "/api/v1/overview":
        assert.equal(searchParams.get("basis"), "latest");
        return route.fulfill({
          json: {
            batchId,
            asOf: "2026-01-02T02:00:00Z",
            observedAt,
            totalUsd: "1000.5",
            pricedSubtotalUsd: "1000.5",
            allocation: [],
            assetClassAllocation: [],
            coverage,
          },
        });
      case "/api/v1/holdings":
        assert.equal(searchParams.get("batchId"), batchId);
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
              ...[
                ["OKB", "0.44547137"],
                ["ZETA", "0.000019"],
                ["ZERO", "0.0000"],
              ].map(([asset, quantity]) => ({
                accountId: batchId,
                provider: "okx",
                wallet: "funding",
                itemKey: asset,
                asset,
                assetClass: "other",
                quantity,
                valueUsd: null,
                coverage,
              })),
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

  await page.route(origin + "/api/v1/display-precision?exchange=okx", (route) =>
    route.fulfill({
      json: {
        cashDigits: { USD: 2 },
        holdingQuotePreference: ["USDT", "USDC"],
        markets: {
          spot: {
            "OKB-USDC": ["OKB", "USDC", 2, 5],
            "OKB-USDT": ["OKB", "USDT", 6, 2],
            "ZETA-USDT": ["ZETA", "USDT", 3, 5],
          },
        },
      },
    }),
  );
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
  await page.getByText("2026-01-02 10:15:33", { exact: true }).waitFor();
  await quantity("1.123456").waitFor();
  await quantity("0.445471").waitFor();
  await quantity("< 0.001").waitFor();
  assert.equal(await quantity("ZERO").count(), 0);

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
  observedAt = null;
  await page.reload();
  await page.locator(".collection-valuation-details > summary").click();
  await page.getByText("暂无成功观察", { exact: true }).waitFor();
  assert.equal(
    await page.getByText("2026-01-02 10:00:00", { exact: true }).count(),
    0,
  );

  const preview = await browser.newPage({
    offline: true,
    viewport: { width: 1440, height: 1000 },
  });
  const remoteRequests = [];
  preview.on("request", (request) => {
    if (/^https?:/.test(request.url())) remoteRequests.push(request.url());
  });
  await preview.goto(
    new URL("../../ui-preview/dist/index.html", import.meta.url).href,
  );
  const worth = preview.locator(".worth");
  await worth.filter({ hasText: /^\$[\d,]+\.\d{2}$/ }).waitFor();
  await preview
    .locator(".hero time")
    .filter({ hasText: "2026-11-16 14:30:00" })
    .waitFor();
  const legend = preview.getByRole("list", { name: "分组金额与占比" });
  await legend.getByText("BTC", { exact: true }).waitFor();
  const other = legend.getByRole("button", { name: "其他", exact: true });
  assert.equal(await other.getAttribute("aria-expanded"), "false");
  await other.press("Enter");
  assert.equal(await other.getAttribute("aria-expanded"), "true");
  await legend.getByText("MU", { exact: true }).waitFor();
  await legend.getByText("BNB", { exact: true }).waitFor();
  await other.press("Enter");
  assert.equal(await other.getAttribute("aria-expanded"), "false");
  await preview.getByText("按钱包", { exact: true }).click();
  await legend.getByText("资金", { exact: true }).waitFor();
  await legend.getByText("交易账户净权益", { exact: true }).waitFor();
  await preview.getByText("按标的", { exact: true }).click();
  await preview.getByRole("button", { name: /查看账号分布/ }).click();
  const table = preview.getByRole("dialog", { name: "账号资产分布 · USD" });
  await table.getByRole("row").filter({ hasText: "主账号" }).waitFor();
  await table
    .getByRole("columnheader", { name: "交易账户净权益" })
    .first()
    .waitFor();
  await table.getByRole("button", { name: "Close" }).click();

  const recentDay = preview.getByRole("button", {
    name: /^2026-11-16 每日盈亏.*进行中/,
  });
  await recentDay.press("Enter");
  const recent = preview.getByRole("dialog", { name: "2026-11-16 · 每日明细" });
  await recent.getByText("2026-11-16 14:30:00", { exact: true }).waitFor();
  await recent.getByText("截至采集时资产", { exact: true }).waitFor();
  await recent.getByRole("button", { name: "Close" }).click();
  await preview
    .getByRole("button", { name: /^2026-11-15 每日盈亏/ })
    .press("Enter");
  const historical = preview.getByRole("dialog", {
    name: "2026-11-15 · 每日明细",
  });
  await historical.getByText("期末资产", { exact: true }).waitFor();
  assert.equal(
    await historical.getByText("进行中", { exact: true }).count(),
    0,
  );
  await historical.getByRole("button", { name: "Close" }).click();

  const series = preview.getByRole("group", { name: "资产走势，最近 30 天" });
  await series.press("End");
  await series
    .getByRole("status")
    .filter({ hasText: "进行中 · 2026-11-16 14:30:00" })
    .waitFor();
  await preview.getByRole("heading", { name: "资产分析" }).click();
  if (process.env.BIFROST_PREVIEW_SCREENSHOT) {
    await preview.screenshot({
      path: process.env.BIFROST_PREVIEW_SCREENSHOT,
      fullPage: true,
    });
  }
  for (const width of [768, 390]) {
    await preview.setViewportSize({ width, height: 844 });
    await preview.evaluate(
      () =>
        new Promise((resolve) =>
          requestAnimationFrame(() => requestAnimationFrame(resolve)),
        ),
    );
    const overflow = await preview.evaluate(() => {
      const { scrollWidth } = document.documentElement;
      if (scrollWidth <= innerWidth) return null;
      return {
        scrollWidth,
        elements: [...document.body.querySelectorAll("*")]
          .filter(
            (element) => element.getBoundingClientRect().right > innerWidth + 1,
          )
          .slice(0, 12)
          .map((element) => element.getAttribute("class") ?? element.tagName),
      };
    });
    assert.deepEqual(overflow, null, "Preview must fit " + width + "px");
  }
  await preview.getByText("缺价", { exact: true }).click();
  const subtotal = preview.getByRole("heading", { name: "已估值小计" });
  await subtotal.waitFor();
  await worth.filter({ hasText: /^\$[\d,]+\.\d{2}$/ }).waitFor();
  await preview
    .getByText(`按已估值范围 · 本批小计 ${await worth.textContent()}`, {
      exact: true,
    })
    .waitFor();
  const stock = legend.getByRole("listitem").filter({
    has: preview.getByText("MU", { exact: true }),
  });
  assert.deepEqual(await stock.locator("b, em").allTextContents(), ["—", "—"]);
  await other.press("Enter");
  await legend.getByText("BNB", { exact: true }).waitFor();
  await preview.getByText("缺流水", { exact: true }).click();
  await preview.getByRole("heading", { name: "最新权益" }).waitFor();
  await worth.filter({ hasText: /^\$[\d,]+\.\d{2}$/ }).waitFor();
  assert.deepEqual(remoteRequests, []);
  console.log(
    "Snapshot observation time, precision recovery, and offline dashboard preview passed.",
  );
} finally {
  await browser.close();
}
