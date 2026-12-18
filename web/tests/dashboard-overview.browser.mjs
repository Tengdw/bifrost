import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";

const origin = "http://bifrost.test";
const observedAt = "2026-11-16T06:00:00Z";
const id = (suffix) =>
  "00000000-0000-4000-8000-" + String(suffix).padStart(12, "0");
const batchId = id(10);
const complete = { quality: "complete", reasons: [] };
const accounts = [
  ["合成现货", "binance", "币安", ["spot", "funding", "earn", "usdm"]],
  ["合成资金", "okx", "OKX", ["funding", "trading", "earn"]],
  ["合成空仓", "binance", "币安", ["spot", "funding", "earn", "usdm"]],
].map(([alias, provider, providerName, wallets], index) => ({
  id: id(index + 1),
  alias,
  provider,
  providerName,
  wallets,
  features: { tradeReplay: provider === "binance" },
  enabledFrom: "2026-11-01T00:00:00+08:00",
  disabledAt: null,
}));

function portfolio(ids) {
  const includes = (index) =>
    ids.length === 0 || ids.includes(accounts[index].id);
  const spot = includes(0) ? 990 : 0;
  const funding = includes(1) ? 10 : 0;
  const total = spot + funding;
  const amount = String(total);
  const group = (value, denominator) => ({
    valueUsd: String(value),
    pricedSubtotalUsd: String(value),
    share: denominator ? String(value / denominator) : null,
    coverage: complete,
  });
  return {
    batchId,
    observedAt,
    totalUsd: amount,
    pricedSubtotalUsd: amount,
    coverage: complete,
    allocation: [
      ...(includes(0) || includes(2)
        ? [{ wallet: "spot", ...group(spot, total) }]
        : []),
      ...(includes(1) ? [{ wallet: "funding", ...group(funding, total) }] : []),
    ].reverse(),
    symbols: [
      ...(spot
        ? [
            ["USDT", 981],
            ["BNB", 9],
          ]
        : []),
      ...(funding ? [["ETH", 10]] : []),
    ].reverse().map(([symbol, value]) => {
      const valued = group(value, total);
      return {
        symbol,
        assetClass: "crypto",
        ...valued,
        pricedShare: valued.share,
      };
    }),
    accountRows: [
      [0, "spot", spot],
      [1, "funding", funding],
      [2, "spot", 0],
    ]
      .filter(([index]) => includes(index))
      .map(([index, wallet, amount]) => ({
        accountId: accounts[index].id,
        totalUsd: String(amount),
        wallets: [{ wallet, ...group(amount, amount) }],
      })),
  };
}

const widths = [1440, 1280, 768, 390];
const screenshotDir = process.env.BIFROST_OVERVIEW_SCREENSHOTS;

async function capture(page, name) {
  if (!screenshotDir) return;
  await mkdir(screenshotDir, { recursive: true });
  await page.screenshot({
    path: join(screenshotDir, name + ".png"),
    fullPage: true,
    animations: "disabled",
  });
}

async function checkWidths(page, entry) {
  for (const width of widths) {
    await page.setViewportSize({ width, height: 1000 });
    await page.waitForFunction(
      () => document.documentElement.scrollWidth <= innerWidth,
    );
    await page.evaluate(async () => {
      window.scrollTo(0, 0);
      await document.fonts.ready;
      await new Promise((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(resolve)),
      );
    });
    await capture(page, `${entry}-${width}`);
  }
}

const dates = ["2026-11-13", "2026-11-14", "2026-11-15", "2026-11-16"];
const days = dates.map((date, index) => ({
  date,
  observedAt: index === 3 ? observedAt : null,
  openingUsd: ["875", "920", "925", "1289.39"][index],
  closingUsd: ["920", "925", "1289.39", "1000"][index],
  assetChangeUsd: ["45", "5", "364.39", "-289.39"][index],
  netFlowUsd: null,
  pnlUsd: ["45", "5", "364.39", "-289.39"][index],
  returnRate: ["0.0514", "0.0054", "0.3939", "-0.2244"][index],
  coverage: complete,
  returnMissingReason: null,
}));

const browser = await chromium.launch({
  executablePath:
    process.env.CHROME_BIN ||
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
});

try {
  const page = await browser.newPage({
    viewport: { width: 1440, height: 1000 },
  });
  page.setDefaultTimeout(5000);
  await page.clock.setFixedTime(new Date(observedAt));
  const overviews = [];
  const histories = [];
  let longTodayChange;
  const pending = Promise.withResolvers();
  const released = Promise.withResolvers();
  await page.route(origin + "/**", async (route) => {
    const { pathname, searchParams } = new URL(route.request().url());
    if (pathname === "/api/v1/capabilities")
      return route.fulfill({ json: { mode: "readonly" } });
    if (pathname === "/api/v1/accounts")
      return route.fulfill({ json: accounts });
    if (pathname === "/api/v1/display-precision")
      return route.fulfill({
        json: {
          cashDigits: { USD: 2 },
          holdingQuotePreference: [],
          markets: {},
        },
      });
    if (pathname === "/api/v1/overview") {
      const ids = searchParams.getAll("accountIds");
      overviews.push(ids);
      assert.equal(searchParams.get("accountFallback"), "true");
      if (ids.length === 1 && ids[0] === accounts[1].id) {
        await pending.promise;
        try {
          await route.fulfill({ json: portfolio(ids) });
        } finally {
          released.resolve();
        }
        return;
      }
      return route.fulfill({ json: portfolio(ids) });
    }
    if (
      pathname.startsWith("/api/v1/calendar") ||
      pathname === "/api/v1/performance"
    ) {
      histories.push({
        path: pathname,
        ids: searchParams.getAll("accountIds"),
      });
      assert.equal(searchParams.get("batchId"), batchId);
      if (pathname === "/api/v1/performance") {
        return route.fulfill({
          json: {
            from: dates[0],
            to: dates.at(-1),
            days,
            pnlUsd: "125",
            netFlowUsd: null,
            returnRate: "0.1429",
            coverage: complete,
          },
        });
      }
      if (pathname === "/api/v1/calendar") {
        return route.fulfill({
          json: {
            month: "2026-11",
            days,
            recordedPnlSumUsd: "125",
            recordedChangeSumUsd: "125",
            pnlDays: 4,
            changeDays: 4,
            coverage: complete,
          },
        });
      }
      const today = days.at(-1);
      return route.fulfill({
        json: longTodayChange
          ? {
              ...today,
              openingUsd: "123456789012345678902234.56",
              assetChangeUsd: longTodayChange,
              pnlUsd: longTodayChange,
              returnRate: null,
            }
          : today,
      });
    }
    if (pathname.startsWith("/api/")) return route.fulfill({ status: 404 });
    return route.fulfill({
      path: fileURLToPath(
        new URL(
          "../dist" + (pathname === "/" ? "/index.html" : pathname),
          import.meta.url,
        ),
      ),
    });
  });

  await page.goto(origin);
  const equity = page.getByRole("region", { name: "最新采集摘要" });
  await equity.getByText("$1,000.00", { exact: true }).waitFor();
  assert.deepEqual(overviews, [[]]);
  const chart = page.getByRole("img", { name: "按标的的美元估值占比" });
  await chart.locator("svg").waitFor();
  await page.getByRole("group", { name: "资产走势，最近 30 天" }).waitFor();
  const dailyAmounts = equity.getByText("−289.39 USD", { exact: true });
  await dailyAmounts.nth(1).waitFor();
  for (const width of [1440, 1280]) {
    await page.setViewportSize({ width, height: 1000 });
    await page.evaluate(() => document.fonts.ready);
    for (const amount of await dailyAmounts.all()) {
      const lines = await amount.evaluate((element) => {
        const range = document.createRange();
        range.selectNodeContents(element);
        return new Set(Array.from(range.getClientRects(), ({ top }) => top))
          .size;
      });
      assert.equal(
        lines,
        1,
        `Today's amount and USD must share a line at ${width}px`,
      );
    }
  }
  await checkWidths(page, "formal");

  const details = page.getByRole("button", { name: "查看账号分布" });
  const dialog = page.getByRole("dialog", { name: "账号资产分布 · USD" });
  await details.press("Enter");
  await dialog.getByRole("cell", { name: "合成空仓 · 币安" }).waitFor();
  const emptyRow = dialog.getByRole("row").filter({ hasText: "合成空仓" });
  assert.deepEqual(await emptyRow.getByRole("cell").allTextContents(), [
    "合成空仓 · 币安",
    "0.00",
    "—",
    "0.00",
  ]);
  await capture(page, "formal-dialog-390");
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  assert.equal(
    await details.evaluate((element) => element === document.activeElement),
    true,
  );
  const choose = page.getByRole("button", { name: "多选账号", exact: true });
  await choose.press("Enter");
  const chooser = page.getByRole("dialog", { name: "多选账号" });
  await chooser.getByRole("checkbox", { name: "合成现货 · 币安" }).check();
  await chooser.getByRole("checkbox", { name: "合成资金 · OKX" }).check();
  const selected = accounts.slice(0, 2).map(({ id }) => id);
  const historyPaths = [
    "/api/v1/calendar",
    "/api/v1/calendar/2026-11-16",
    "/api/v1/performance",
  ];
  const selectedHistory = Promise.all(
    historyPaths.map((path) =>
      page.waitForResponse((response) => {
        const url = new URL(response.url());
        return (
          url.pathname === path &&
          url.searchParams.getAll("accountIds").join(",") === selected.join(",")
        );
      }),
    ),
  );
  await chooser.getByRole("button", { name: "应用" }).press("Enter");
  await selectedHistory;
  await page.getByText("已选 2 个账号", { exact: true }).waitFor();
  await chooser.waitFor({ state: "hidden" });
  assert.equal(
    await choose.evaluate((element) => element === document.activeElement),
    true,
  );
  await equity.getByText("$1,000.00", { exact: true }).waitFor();
  assert.deepEqual(overviews, [[], [accounts[0].id, accounts[1].id]]);

  const legend = page.getByRole("list", { name: "分组金额与占比" });
  await page.getByText("持仓总额", { exact: true }).waitFor();
  await legend.getByText("ETH", { exact: true }).waitFor();
  await legend.getByText("1.00%", { exact: true }).waitFor();
  const labels = () => legend.locator(":scope > li > :nth-child(2)").allTextContents();
  assert.deepEqual(await labels(), ["USDT", "ETH", "其他"]);
  const other = legend.getByRole("button", { name: "其他", exact: true });
  assert.equal(
    await legend.getByText("BNB", { exact: true }).isVisible(),
    false,
  );
  await other.press("Enter");
  await legend.getByText("BNB", { exact: true }).waitFor();

  assert.deepEqual(
    histories
      .filter(({ ids }) => ids.join(",") === selected.join(","))
      .map(({ path }) => path)
      .sort(),
    historyPaths,
  );
  const symbolMode = page.getByRole("radio", { name: "按标的" });
  const walletMode = page.getByRole("radio", { name: "按钱包" });
  await symbolMode.press("ArrowRight");
  assert.equal(await walletMode.isChecked(), true);
  assert.equal(
    await walletMode.evaluate((element) => element.matches(":focus-visible")),
    true,
  );
  await legend.getByText("现货", { exact: true }).waitFor();
  await legend.getByText("资金", { exact: true }).waitFor();
  assert.deepEqual(await labels(), ["现货", "资金"]);
  await equity.getByText("$1,000.00", { exact: true }).waitFor();
  await walletMode.press("ArrowLeft");
  await details.press("Enter");
  assert.equal(
    await dialog.getByRole("cell", { name: "合成空仓 · 币安" }).count(),
    0,
  );
  await dialog
    .getByRole("cell", { name: "990.00", exact: true })
    .first()
    .waitFor();
  await dialog
    .getByRole("cell", { name: "10.00", exact: true })
    .first()
    .waitFor();
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });

  await choose.press("Enter");
  await chooser.waitFor();
  assert.equal(
    await chooser.getByRole("checkbox", { name: "合成资金 · OKX" }).isChecked(),
    true,
  );
  await chooser.getByRole("checkbox", { name: "合成资金 · OKX" }).uncheck();
  await chooser.getByRole("checkbox", { name: "合成空仓 · 币安" }).check();
  const adjusted = [accounts[0].id, accounts[2].id];
  const adjustedHistory = Promise.all(
    historyPaths.map((path) =>
      page.waitForResponse((response) => {
        const url = new URL(response.url());
        return (
          url.pathname === path &&
          url.searchParams.getAll("accountIds").join(",") === adjusted.join(",")
        );
      }),
    ),
  );
  await chooser.getByRole("button", { name: "应用" }).press("Enter");
  await adjustedHistory;
  await chooser.waitFor({ state: "hidden" });

  const scope = page.getByRole("combobox", { name: "账户范围" });
  async function select(name) {
    await scope.press("Enter");
    await page.getByText(name, { exact: true }).last().click();
  }
  function isSlowOverview(request) {
    const url = new URL(request.url());
    return (
      url.pathname === "/api/v1/overview" &&
      url.searchParams.get("accountIds") === accounts[1].id
    );
  }
  const requestedSlow = page.waitForRequest(isSlowOverview);
  const cancelledSlow = page.waitForEvent("requestfailed", {
    predicate: isSlowOverview,
  });
  await select("合成资金 · OKX");
  await requestedSlow;
  await select("合成现货 · 币安");
  await equity.getByText("$990.00", { exact: true }).waitFor();
  pending.resolve();
  await Promise.all([released.promise, cancelledSlow]);
  assert.equal(await equity.getByText("$10.00", { exact: true }).count(), 0);
  await legend.getByText("USDT", { exact: true }).waitFor();
  assert.equal(await legend.getByText("ETH", { exact: true }).count(), 0);
  await details.press("Enter");
  await dialog
    .getByRole("cell", { name: "合成现货 · 币安", exact: true })
    .waitFor();
  assert.equal(
    await dialog.getByRole("cell", { name: "合成资金 · OKX" }).count(),
    0,
  );
  await page.keyboard.press("Escape");

  await chart.hover({ position: { x: 132, y: 44 } });
  await chart.getByText(/\$981\.00/).waitFor();
  const hide = page.getByRole("button", {
    name: "隐藏金额和数量",
    exact: true,
  });
  await hide.press("Enter");
  await chart.hover({ position: { x: 132, y: 44 } });
  await chart.getByText(/\*{4} · 99\.09%/).waitFor();
  assert.doesNotMatch(await chart.textContent(), /981\.00/);
  assert.doesNotMatch(await legend.ariaSnapshot(), /981\.00|990\.00/);
  await legend.getByText("99.09%", { exact: true }).waitFor();
  await details.press("Enter");
  await dialog
    .getByRole("cell", { name: "****", exact: true })
    .first()
    .waitFor();
  assert.doesNotMatch(await dialog.ariaSnapshot(), /981\.00|990\.00/);
  await capture(page, "formal-hidden-dialog-390");
  await page.keyboard.press("Escape");
  await page.reload();
  await page
    .getByRole("button", { name: "显示金额和数量", exact: true })
    .waitFor();
  await equity
    .locator(".worth")
    .filter({ hasText: /^\*{4}$/ })
    .waitFor();

  longTodayChange = "-123456789012345678901234.56";
  await page.evaluate(() => localStorage.removeItem("bifrost.amountsHidden"));
  await page.reload();
  const longAmount = equity.getByText(
    "−123,456,789,012,345,678,901,234.56 USD",
    {
      exact: true,
    },
  );
  await longAmount.nth(1).waitFor();
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 1000 });
    for (const amount of await longAmount.all()) {
      assert(
        await amount.evaluate((element) => {
          const range = document.createRange();
          range.selectNodeContents(element);
          const bounds = element.closest("dd").getBoundingClientRect();
          return Array.from(range.getClientRects()).every(
            ({ left, right }) =>
              left >= bounds.left - 1 && right <= bounds.right + 1,
          );
        }),
        `Long amounts must fit within their metric at ${width}px`,
      );
    }
    await page.waitForFunction(
      () => document.documentElement.scrollWidth === innerWidth,
    );
  }

  const preview = await browser.newPage();
  const requests = [];
  preview.on("request", (request) => {
    if (/^https?:/.test(request.url())) requests.push(request.url());
  });
  await preview.context().setOffline(true);
  await preview.goto(
    new URL("../../ui-preview/dist/index.html#/dashboard", import.meta.url)
      .href,
  );
  await preview
    .getByRole("img", { name: "按标的的美元估值占比" })
    .locator("svg")
    .waitFor();
  await checkWidths(preview, "preview");
  assert.deepEqual(requests, []);
  console.log(
    "Dashboard overview passed mixed selection, request ordering, allocation, privacy, dialog focus and four viewport widths.",
  );
} finally {
  await browser.close();
}
