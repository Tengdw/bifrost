import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";

const origin = "http://bifrost.test";
const today = "2026-11-16";
const yesterday = "2026-11-15";
const accountId = "00000000-0000-4000-8000-000000000001";
const batchA = "00000000-0000-4000-8000-000000000010";
const batchB = "00000000-0000-4000-8000-000000000011";
const coverage = { quality: "complete", reasons: [] };
const prices = {
  [batchA]: { total: "1000", observedAt: today + "T05:30:00Z" },
  [batchB]: { total: "1100", observedAt: today + "T05:45:00Z" },
};

function day(date, closingUsd, observedAt = null) {
  return {
    date,
    observedAt,
    openingUsd: "900",
    closingUsd,
    assetChangeUsd: null,
    netFlowUsd: null,
    pnlUsd: null,
    returnRate: null,
    coverage,
    returnMissingReason: "外部资金流水不完整",
  };
}

const browser = await chromium.launch({
  headless: true,
  executablePath:
    process.env.CHROME_BIN ||
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
});

try {
  const page = await browser.newPage();
  page.setDefaultTimeout(10_000);
  await page.clock.install({ time: new Date(today + "T06:00:00Z") });
  const historyReads = [];
  let overviewReads = 0;
  let latest = "running";
  await page.route(origin + "/**", (route) => {
    const { pathname, searchParams } = new URL(route.request().url());
    if (pathname === "/api/v1/overview") {
      assert.equal(searchParams.get("basis"), "latest");
      overviewReads++;
      if (latest === "running")
        return route.fulfill({ status: 409, json: { code: "batch_running" } });
      if (latest === "empty")
        return route.fulfill({ status: 404, json: { code: "no_snapshot" } });
      const { total, observedAt } = prices[latest];
      return route.fulfill({
        json: {
          batchId: latest,
          asOf: today + "T05:00:00Z",
          observedAt,
          totalUsd: total,
          pricedSubtotalUsd: total,
          allocation: [],
          accountRows: [{ accountId, totalUsd: total, wallets: [] }],
          symbols: [
            {
              symbol: "USDT",
              assetClass: "other",
              valueUsd: "870",
              share: "0.87",
              coverage,
            },
            {
              symbol: "MU",
              assetClass: "us_equity",
              valueUsd: "100",
              share: "0.1",
              coverage,
            },
            {
              symbol: "MU",
              assetClass: "other",
              valueUsd: "11",
              share: "0.011",
              coverage,
            },
            {
              symbol: "ETH",
              assetClass: "other",
              valueUsd: "10",
              share: "0.01",
              coverage,
            },
            {
              symbol: "BNB",
              assetClass: "other",
              valueUsd: "9",
              share: "0.009",
              coverage,
            },
          ],
          coverage,
        },
      });
    }
    const history = /^\/api\/v1\/(performance|calendar)(?:\/(.*))?$/.exec(
      pathname,
    );
    if (history) {
      assert.equal(searchParams.get("basis"), "latest");
      const batch = searchParams.get("batchId");
      historyReads.push({ pathname, batch });
      const current = prices[batch];
      const point = day(
        today,
        current?.total ?? null,
        current?.observedAt ?? null,
      );
      const days = [day(yesterday, "900"), point];
      if (history[1] === "performance")
        return route.fulfill({
          json: {
            from: yesterday,
            to: today,
            days,
            pnlUsd: null,
            netFlowUsd: null,
            returnRate: null,
            coverage,
          },
        });
      if (history[2]) return route.fulfill({ json: point });
      return route.fulfill({
        json: {
          month: "2026-11",
          days,
          recordedPnlSumUsd: null,
          recordedChangeSumUsd: null,
          pnlDays: 0,
          changeDays: 0,
          coverage,
        },
      });
    }
    switch (pathname) {
      case "/api/v1/capabilities":
        return route.fulfill({ json: { mode: "synthetic" } });
      case "/api/v1/accounts":
        return route.fulfill({
          json: [
            {
              id: accountId,
              alias: "合成账号",
              exchange: "binance",
              enabledFrom: "2026-09-01T00:00:00+08:00",
              disabledAt: null,
            },
          ],
        });
      case "/":
      case "/security":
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

  const running = page.getByText("正在采集，结束后自动读取…", { exact: true });
  const equity = page.getByRole("region", { name: "最新采集摘要" });
  const waitForHistory = (batch) =>
    Promise.all(
      [
        "/api/v1/performance",
        "/api/v1/calendar",
        "/api/v1/calendar/" + today,
      ].map((pathname) =>
        page.waitForResponse((response) => {
          const url = new URL(response.url());
          return (
            url.pathname === pathname &&
            url.searchParams.get("batchId") === batch
          );
        }),
      ),
    );

  await page.goto(origin);
  await running.waitFor();
  assert.equal(historyReads.length, 0);
  latest = "empty";
  const initialHistory = waitForHistory(null);
  await page.clock.fastForward(1100);
  await initialHistory;
  await equity.getByText("暂无采集快照", { exact: true }).waitFor();
  await page
    .getByRole("button", { name: /^2026-11-15 每日盈亏/ })
    .press("Enter");
  const historical = page.getByRole("dialog", {
    name: "2026-11-15 · 每日明细",
  });
  await historical
    .locator(".kv")
    .filter({ hasText: "期末资产" })
    .getByText("$900.00", { exact: true })
    .waitFor();
  await historical.getByRole("button", { name: "Close" }).click();

  latest = batchA;
  const focusedHistory = waitForHistory(batchA);
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await focusedHistory;
  await equity.getByText("$1,000.00", { exact: true }).waitFor();
  const legend = page.getByRole("list", { name: "分组金额与占比" });
  await legend.getByText("MU（美股）", { exact: true }).waitFor();
  await legend.getByText("MU（其他资产）", { exact: true }).waitFor();
  await legend.getByText("ETH", { exact: true }).waitFor();
  const other = legend.getByRole("button", { name: "其他", exact: true });
  assert.equal(
    await legend.getByText("BNB", { exact: true }).isVisible(),
    false,
  );
  await other.click();
  await legend.getByText("BNB", { exact: true }).waitFor();

  latest = batchB;
  const intervalHistory = waitForHistory(batchB);
  await page.clock.fastForward(15 * 60_000);
  await intervalHistory;
  await equity.getByText("$1,100.00", { exact: true }).waitFor();
  await page
    .getByRole("button", { name: /^2026-11-16 每日盈亏/ })
    .press("Enter");
  const current = page.getByRole("dialog", { name: "2026-11-16 · 每日明细" });
  await current.getByText("2026-11-16 13:45:00", { exact: true }).waitFor();
  await current.getByText("$1,100.00", { exact: true }).waitFor();
  await current.getByRole("button", { name: "Close" }).click();

  latest = "running";
  await page.clock.runFor(1100);
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await running.waitFor();
  const beforeNavigation = overviewReads;
  await page.getByRole("link", { name: "登录安全", exact: true }).click();
  await page.clock.fastForward(5000);
  assert.equal(overviewReads, beforeNavigation);
  console.log(
    "Dashboard uses cancellable polling, supports empty history, and repins all today requests on focus and interval refresh.",
  );
} finally {
  await browser.close();
}
