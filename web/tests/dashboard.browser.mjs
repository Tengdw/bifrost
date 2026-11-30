import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";

const origin = "http://bifrost.test";
const today = "2026-11-16";
const yesterday = "2026-11-15";
const accountId = "00000000-0000-4000-8000-000000000001";
const brokerId = "00000000-0000-4000-8000-000000000002";
const otherBrokerId = "00000000-0000-4000-8000-000000000003";
const batchA = "00000000-0000-4000-8000-000000000010";
const batchB = "00000000-0000-4000-8000-000000000011";
const batchMissingPrice = "00000000-0000-4000-8000-000000000012";
const coverage = { quality: "complete", reasons: [] };
const priceGap = {
  quality: "partial",
  reasons: ["MU 缺价", "第二券商账号未观察"],
};
const prices = {
  [batchA]: { total: "1000", observedAt: today + "T05:30:00Z" },
  [batchB]: { total: "1100", observedAt: today + "T05:45:00Z" },
  [batchMissingPrice]: { total: null, observedAt: today + "T06:00:00Z" },
};
const brokerSymbols = [
  {
    symbol: "0005",
    assetClass: "equity",
    identity: "asset:sample:XHKG:0005",
    market: "XHKG",
    valueUsd: "25",
    share: "0.025",
    coverage,
  },
  {
    symbol: "0005",
    assetClass: "equity",
    identity: "instrument:sample-security",
    instrumentId: "sample-security",
    market: "XSES",
    valueUsd: "30",
    share: "0.03",
    coverage,
  },
];
const brokerage = {
  valueUsd: "55",
  pricedSubtotalUsd: "55",
  share: "0.055",
  coverage,
};
const brokerAccount = {
  id: brokerId,
  alias: "合成券商账号",
  provider: "sample",
  providerName: "示例券商",
  wallets: ["brokerage"],
  features: { tradeReplay: false },
  enabledFrom: "2026-09-01T00:00:00+08:00",
  disabledAt: null,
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
  let omitPositionScope = false;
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
      const missing = { quality: "partial", reasons: ["usdm 未观察"] };
      const missingPrice = latest === batchMissingPrice;
      const subtotal = missingPrice ? "955" : total;
      const brokerageAllocation = missingPrice
        ? { ...brokerage, share: null }
        : brokerage;
      return route.fulfill({
        json: {
          batchId: latest,
          asOf: today + "T05:00:00Z",
          observedAt,
          totalUsd: omitPositionScope ? null : total,
          pricedSubtotalUsd: subtotal,
          allocation: [{ ...brokerageAllocation, wallet: "brokerage" }],
          assetClassAllocation: [
            { ...brokerageAllocation, assetClass: "equity" },
            { ...brokerageAllocation, assetClass: "other" },
          ],
          accountRows: [
            {
              accountId,
              totalUsd: total,
              wallets: omitPositionScope
                ? [
                    {
                      ...brokerage,
                      wallet: "usdm",
                      valueUsd: null,
                      coverage: missing,
                    },
                  ]
                : [],
            },
            {
              accountId: brokerId,
              totalUsd: "55",
              wallets: [{ ...brokerage, wallet: "brokerage" }],
            },
          ],
          symbols: [
            {
              symbol: "USDT",
              assetClass: "other",
              valueUsd: missingPrice ? "870" : String(Number(total) - 185),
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
            ...brokerSymbols,
          ].map((symbol) => {
            const pricedSubtotalUsd =
              missingPrice && symbol.assetClass === "us_equity"
                ? null
                : symbol.valueUsd;
            const pricedShare =
              pricedSubtotalUsd === null
                ? null
                : String(Number(pricedSubtotalUsd) / Number(subtotal));
            return {
              ...symbol,
              valueUsd: missingPrice ? null : pricedSubtotalUsd,
              share: missingPrice ? null : pricedShare,
              pricedSubtotalUsd,
              pricedShare,
              coverage: missingPrice ? priceGap : coverage,
            };
          }),
          coverage: omitPositionScope
            ? missing
            : missingPrice
              ? priceGap
              : coverage,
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
      if (current?.total != null)
        point.assetChangeUsd = String(Number(current.total) - 900);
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
            brokerAccount,
            { ...brokerAccount, id: otherBrokerId, alias: "第二券商账号" },
          ],
        });
      case "/api/v1/holdings":
        return route.fulfill({
          json: {
            items: [
              ...brokerSymbols.map((symbol) => ({
                ...symbol,
                accountId: brokerId,
                provider: "sample",
                wallet: "brokerage",
                asset: symbol.symbol,
                itemKey: symbol.identity,
                quantity: "2",
                quantityUnit: "shares",
              })),
              {
                accountId: brokerId,
                provider: "sample",
                wallet: "brokerage",
                asset: "HKD",
                assetClass: "other",
                itemKey: "HKD",
                quantity: "100",
                valueUsd: "12.50",
                coverage,
              },
            ],
            nextCursor: null,
          },
        });
      case "/api/v1/positions":
        return route.fulfill({
          json: {
            items: [],
            nextCursor: null,
            positionCoverage: [
              {
                accountId: brokerId,
                provider: "sample",
                wallet: "brokerage",
                quality: "partial",
                reason: "合成仓位明细读取失败",
                observedAt: prices[batchB].observedAt,
              },
            ],
          },
        });
      case "/":
      case "/latest":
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
  const waitForHistory = (batch, ids = []) =>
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
            url.searchParams.get("batchId") === batch &&
            url.searchParams.getAll("accountIds").join(",") === ids.join(",")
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
  await page.getByRole("button", { name: "每日资产变化", exact: true }).click();
  const changeChart = page.getByRole("group", {
    name: "每日资产变化，最近 30 天",
  });
  await changeChart.press("End");
  assert.match(await changeChart.getByRole("status").innerText(), /100\.00/);
  await page.getByRole("button", { name: "资产走势", exact: true }).click();
  const legend = page.getByRole("list", { name: "分组金额与占比" });
  await legend.getByText("MU（美股）", { exact: true }).waitFor();
  await legend.getByText("MU（其他资产）", { exact: true }).waitFor();
  await legend.getByText("0005（XHKG）", { exact: true }).waitFor();
  await legend.getByText("0005（XSES）", { exact: true }).waitFor();
  await legend.getByText("ETH", { exact: true }).waitFor();
  const other = legend.getByRole("button", { name: "其他", exact: true });
  assert.equal(
    await legend.getByText("BNB", { exact: true }).isVisible(),
    false,
  );
  await other.click();
  await legend.getByText("BNB", { exact: true }).waitFor();
  await other.click();

  const accountScope = page.getByRole("combobox", { name: "账户范围" });
  const brokerHistory = waitForHistory(batchA, [brokerId, otherBrokerId]);
  await accountScope.press("Enter");
  await page
    .locator(".ant-select-dropdown:visible")
    .getByText("示例券商全部账号", { exact: true })
    .click();
  await brokerHistory;
  const allHistory = waitForHistory(batchA);
  await accountScope.press("Enter");
  await page
    .locator(".ant-select-dropdown:visible")
    .getByText("全部账号", { exact: true })
    .click();
  await allHistory;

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

  latest = batchMissingPrice;
  const missingPriceHistory = waitForHistory(batchMissingPrice);
  await page.clock.fastForward(15 * 60_000);
  await missingPriceHistory;
  await equity.getByRole("heading", { name: "已估值持仓合计" }).waitFor();
  await equity.getByText("$955.00", { exact: true }).waitFor();
  await page
    .getByText("按已估值范围 · 本批小计 $955.00", { exact: true })
    .waitFor();
  const pricedChart = page.getByRole("img", { name: "按标的的已估值范围占比" });
  await pricedChart.locator("svg path").first().waitFor();
  const legendRow = (name) =>
    legend.getByRole("listitem").filter({
      has: page.getByText(name, { exact: true }),
    });
  assert.deepEqual(await legendRow("USDT").locator("b, em").allTextContents(), [
    "$870.00",
    "91.10%",
  ]);
  assert.deepEqual(
    await legendRow("MU（美股）").locator("b, em").allTextContents(),
    ["—", "—"],
  );
  const otherRow = other.locator("..");
  assert.equal(await other.getAttribute("aria-expanded"), "false");
  assert.deepEqual(
    await otherRow.locator(":scope > b, :scope > em").allTextContents(),
    ["$9.00", "0.94%"],
  );
  await other.press("Enter");
  const smallGroup = otherRow.getByRole("list");
  await smallGroup.getByText("BNB", { exact: true }).waitFor();
  assert.deepEqual(await smallGroup.locator("b, em").allTextContents(), [
    "$9.00",
    "0.94%",
  ]);
  await page.getByText("按钱包", { exact: true }).click();
  assert.equal(await other.count(), 0);
  assert.equal(await pricedChart.count(), 0);
  await page.getByText("占比待完整估值", { exact: true }).waitFor();
  await legend.getByText("$55.00", { exact: true }).waitFor();
  await legend.getByText("—", { exact: true }).waitFor();

  latest = "running";
  await page.clock.runFor(1100);
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await running.waitFor();
  const beforeNavigation = overviewReads;
  await page.getByRole("link", { name: "登录安全", exact: true }).click();
  await page.clock.fastForward(5000);
  assert.equal(overviewReads, beforeNavigation);

  latest = batchB;
  await page.getByRole("link", { name: "最新采集", exact: true }).click();
  const holdings = page.getByRole("region", { name: "同批持仓明细" });
  await holdings.getByRole("cell", { name: "HKD", exact: true }).waitFor();
  await holdings.getByRole("combobox", { name: "持仓类别" }).press("Enter");
  await page
    .locator(".ant-select-dropdown:visible")
    .getByText("股票", { exact: true })
    .click();
  await holdings
    .getByRole("cell", { name: "0005 · XHKG", exact: true })
    .waitFor();
  await holdings
    .getByRole("cell", { name: "0005 · XSES", exact: true })
    .waitFor();
  assert.equal(
    await holdings.getByRole("cell", { name: "HKD", exact: true }).count(),
    0,
  );
  assert.equal(
    await holdings.getByRole("cell", { name: "2 股", exact: true }).count(),
    2,
  );
  await page
    .getByRole("region", { name: "合约仓位" })
    .getByText(/合成仓位明细读取失败/)
    .waitFor();
  await page
    .getByRole("region", { name: "本批资产" })
    .getByText("1,100.00", { exact: true })
    .first()
    .waitFor();
  omitPositionScope = true;
  await page.getByRole("button", { name: "重新读取", exact: true }).click();
  const positions = page.getByRole("region", { name: "合约仓位" });
  await positions.getByText(/U 本位合约权益 · usdm 未观察/).waitFor();
  await positions
    .getByText("本批未确认合约仓位，请核对钱包状态", { exact: true })
    .waitFor();
  console.log(
    "Dashboard polling, institution history, allocation with missing prices, broker identities, holding categories and position coverage passed.",
  );
} finally {
  await browser.close();
}
