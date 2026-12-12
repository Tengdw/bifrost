import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";

const origin = "http://bifrost.test";
const batchId = "00000000-0000-4000-8000-000000000501";
const binanceId = "00000000-0000-4000-8000-000000000502";
const okxId = "00000000-0000-4000-8000-000000000503";
const observedAt = "2026-11-16T06:30:00Z";
const accounts = [
  {
    id: binanceId,
    alias: "合成主账号",
    provider: "binance",
    providerName: "币安",
    wallets: ["usdm"],
  },
  {
    id: okxId,
    alias: "合成策略账号",
    provider: "okx",
    providerName: "OKX",
    wallets: ["trading"],
  },
].map((account) => ({
  ...account,
  enabledFrom: "2026-10-01T00:00:00Z",
  disabledAt: null,
  features: { tradeReplay: account.provider === "binance" },
}));
const base = {
  accountId: binanceId,
  wallet: "usdm",
  provider: "binance",
  observedAt,
  marginAsset: "USDT",
  mode: "single_asset",
  marginMode: "isolated",
};
const binancePositions = [
  {
    ...base,
    symbol: "BTCUSDT",
    side: "LONG",
    quantity: "0.012345",
    unrealized: "2.125",
    notional: "612.875",
  },
  {
    ...base,
    symbol: "ETHUSDT",
    side: "SHORT",
    marginMode: "cross",
    quantity: "-0.123456",
    unrealized: "-1.187",
    notional: "-287.987",
  },
  {
    ...base,
    symbol: "BNBUSDT",
    side: "BOTH",
    marginMode: undefined,
    quantity: "0.157",
    unrealized: "0",
    notional: null,
  },
];
const okxPosition = {
  accountId: okxId,
  provider: "okx",
  wallet: "trading",
  positionId: "synthetic-swap",
  symbol: "BTC-USDT-SWAP",
  side: "net",
  mode: "2",
  marginMode: "cross",
  quantity: "-12.345",
  quantityUnit: "contracts",
  marginAsset: "USDT",
  unrealized: null,
  notional: "1210.75",
  observedAt,
};
const widths = [
  [1440, 1000],
  [1280, 960],
  [768, 1024],
  [390, 844],
];
const screenshots = process.env.BIFROST_POSITIONS_SCREENSHOTS;
if (screenshots) await mkdir(screenshots, { recursive: true });
async function capture(page, name) {
  if (!screenshots) return;
  await page.evaluate(async () => {
    window.scrollTo(0, 0);
    await document.fonts.ready;
    await new Promise((resolve) =>
      requestAnimationFrame(() => requestAnimationFrame(resolve)),
    );
  });
  await page.screenshot({
    path: screenshots + "/" + name + ".png",
    fullPage: true,
    animations: "disabled",
    style: ".bf-topbar { position: static !important; }",
  });
}

const complete = { quality: "complete", reasons: [] };
const equity = {
  valueUsd: "1050",
  pricedSubtotalUsd: "1050",
  share: "1",
  coverage: complete,
};
const binancePrecision = {
  cashDigits: { USD: 2, USDT: 2 },
  holdingQuotePreference: ["USDT"],
  markets: {
    spot: {},
    usdm: {
      BTCUSDT: ["BTC", "USDT", 4, 2],
      ETHUSDT: ["ETH", "USDT", 3, 2],
      BNBUSDT: ["BNB", "USDT", 2, 2],
    },
  },
};
const okxPrecision = {
  cashDigits: { USD: 2, USDT: 2 },
  holdingQuotePreference: ["USDT"],
  markets: { swap: { "BTC-USDT-SWAP": ["BTC", "USDT", 1, 2] } },
};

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
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  const requests = [];
  let scenario = "complete";
  let pausePositionRead;
  await page.route("**/*", async (route) => {
    const url = new URL(route.request().url());
    const { pathname: path, searchParams } = url;
    if (url.origin !== origin) {
      errors.push(url.href);
      return route.abort();
    }
    if (path.startsWith("/api/v1/")) {
      requests.push({ method: route.request().method(), path, searchParams });
    }
    const selected = searchParams.getAll("accountIds");
    const relevant = accounts.filter(
      ({ id }) => !selected.length || selected.includes(id),
    );
    switch (path) {
      case "/api/v1/capabilities":
        return route.fulfill({ json: { mode: "readonly" } });
      case "/api/v1/accounts":
        return route.fulfill({ json: accounts });
      case "/api/v1/display-precision":
        return route.fulfill({
          json:
            searchParams.get("exchange") === "okx"
              ? okxPrecision
              : binancePrecision,
        });
      case "/api/v1/sync/active":
      case "/api/v1/sync/" + batchId:
        return route.fulfill({ json: [] });
      case "/api/v1/overview": {
        const unobserved = scenario === "unobserved";
        const uncollected = scenario === "uncollected";
        const missing = { quality: "partial", reasons: ["usdm 未观察"] };
        const coverage = unobserved
          ? { quality: "partial", reasons: [binanceId + " usdm 未观察"] }
          : uncollected
            ? { quality: "partial", reasons: [binanceId + " 本批未采集"] }
            : complete;
        return route.fulfill({
          json: {
            totalUsd: equity.valueUsd,
            pricedSubtotalUsd: equity.pricedSubtotalUsd,
            batchId,
            asOf: observedAt,
            observedAt,
            coverage,
            allocation: [{ ...equity, wallet: "usdm" }],
            assetClassAllocation: [{ ...equity, assetClass: "crypto" }],
            accountRows: relevant.map(({ id, provider, wallets }) => ({
              accountId: id,
              provider,
              wallets: wallets.map((wallet) =>
                unobserved && id === binanceId
                  ? {
                      wallet,
                      valueUsd: null,
                      pricedSubtotalUsd: null,
                      share: null,
                      coverage: missing,
                    }
                  : { ...equity, wallet },
              ),
            })),
          },
        });
      }
      case "/api/v1/holdings":
        return route.fulfill({ json: { items: [], nextCursor: null } });
      case "/api/v1/positions": {
        if (pausePositionRead && selected.includes(binanceId)) {
          await pausePositionRead;
        }
        if (scenario === "unauthorized") {
          return route.fulfill({ status: 401, json: { code: "unauthorized" } });
        }
        if (scenario === "failure") {
          return route.fulfill({ status: 503, json: { code: "unavailable" } });
        }
        const partial = scenario === "partial";
        const unavailable = scenario === "unavailable";
        const coverage = relevant.map(({ id, provider, wallets }) => ({
          accountId: id,
          provider,
          wallet: wallets[0],
          quality: unavailable
            ? "unavailable"
            : partial && id === binanceId
              ? "partial"
              : "complete",
          reason:
            partial && id === binanceId
              ? "合成来源返回部分仓位，遗漏 9.876 单位缺价"
              : null,
          observedAt: unavailable ? null : observedAt,
        }));
        const rows = relevant.flatMap(({ id }) =>
          id === binanceId ? binancePositions : [okxPosition],
        );
        const paginated = scenario === "complete" && selected.length === 0;
        const nextPage = searchParams.has("cursor");
        const items = paginated
          ? nextPage
            ? [okxPosition]
            : binancePositions
          : scenario === "complete" || partial
            ? rows
            : [];
        return route.fulfill({
          json: {
            items,
            nextCursor:
              paginated && !nextPage ? "synthetic-position-cursor" : null,
            positionCoverage:
              scenario === "unobserved" || scenario === "uncollected"
                ? []
                : coverage,
          },
        });
      }
      case "/latest":
        return route.fulfill({
          path: fileURLToPath(new URL("../dist/index.html", import.meta.url)),
          contentType: "text/html",
        });
      default:
        return path.startsWith("/assets/")
          ? route.fulfill({
              path: fileURLToPath(new URL("../dist" + path, import.meta.url)),
              contentType: path.endsWith(".js")
                ? "text/javascript"
                : "text/css",
            })
          : route.fulfill({ status: 404 });
    }
  });

  await page.goto(origin + "/latest");
  const controls = page.getByRole("region", { name: "采集范围" });
  const account = controls.getByRole("combobox", { name: "账号范围" });
  const tabs = page.getByRole("navigation", { name: "最新采集视图" });
  const positionsTab = tabs.getByRole("link", { name: "合约仓位" });
  const holdingsTab = tabs.getByRole("link", { name: "持仓明细" });
  const panel = page.getByRole("region", { name: "合约仓位", exact: true });
  const filter = panel.getByRole("combobox", { name: "仓位方向" });
  const summary = page.getByRole("region", { name: "本批资产" });
  const total = summary.locator('dt:text-is("组合总额（USD）") + dd');
  const requestsFor = (resource) =>
    requests.filter(({ path }) => path === "/api/v1/" + resource);
  await total.filter({ hasText: /^1,050\.00$/ }).waitFor();
  await account.click();
  await page
    .locator(".ant-select-dropdown:visible")
    .getByText("合成主账号 · 币安", { exact: true })
    .click();
  await account.press("Escape");
  // The dropdown portal retains its desktop alignment during its exit motion.
  await page
    .locator(".ant-select-dropdown:visible")
    .waitFor({ state: "hidden" });
  await total.filter({ hasText: /^1,050\.00$/ }).waitFor();
  const before = requestsFor("overview").length;
  const timestamp = page.locator("header time").first();
  assert.equal(await timestamp.getAttribute("datetime"), observedAt);
  await positionsTab.press("Enter");
  await page.waitForURL("**/latest?tab=positions");
  await panel.getByRole("cell", { name: "BTCUSDT", exact: true }).waitFor();
  assert.equal(
    await positionsTab.evaluate((el) => document.activeElement === el),
    true,
  );
  const query = requestsFor("positions").at(-1).searchParams;
  assert.equal(query.get("batchId"), batchId);
  assert.deepEqual(query.getAll("accountIds"), [binanceId]);
  assert.equal(await timestamp.getAttribute("datetime"), observedAt);
  await filter.selectOption("net");
  await panel.getByRole("cell", { name: "净仓", exact: true }).waitFor();
  assert.equal(
    await panel.getByRole("cell", { name: "BTCUSDT", exact: true }).count(),
    0,
  );
  await filter.selectOption("short");
  await panel.getByRole("cell", { name: "空仓", exact: true }).waitFor();
  assert.equal(
    await panel.getByRole("cell", { name: "BNBUSDT", exact: true }).count(),
    0,
  );
  assert.equal(requestsFor("positions").length, 1, "Direction filters locally");
  await holdingsTab.press("Enter");
  await total.filter({ hasText: /^1,050\.00$/ }).waitFor();
  await page.goBack();
  await page.waitForURL("**/latest?tab=positions");
  await panel.getByRole("cell", { name: "BTCUSDT", exact: true }).waitFor();
  assert.equal(await timestamp.getAttribute("datetime"), observedAt);
  assert.equal(requestsFor("overview").length, before);
  for (const { searchParams } of requestsFor("positions")) {
    assert.equal(searchParams.get("batchId"), batchId);
    assert.deepEqual(searchParams.getAll("accountIds"), [binanceId]);
  }
  assert.equal(requestsFor("refresh").length, 0);
  assert(requests.every(({ method }) => method === "GET"));
  const table = panel.getByRole("region", { name: "仓位列表" });
  const row = (symbol) =>
    table.getByRole("row").filter({
      has: page.getByRole("cell", { name: symbol, exact: true }),
    });
  const read = controls.getByRole("button", { name: "重新读取" });
  const clickAccount = async (alias) => {
    await account.click();
    await page
      .locator(".ant-select-dropdown:visible")
      .getByText(alias, { exact: true })
      .click();
    await account.press("Escape");
  };
  const clearAccount = async () => {
    await account.focus();
    await account.press("Backspace");
  };
  const testCell = (symbol, text) =>
    row(symbol).getByRole("cell", { name: text, exact: true }).waitFor();

  await clearAccount();
  await testCell("BTC-USDT-SWAP", "-12.3 张");
  assert.equal(
    requestsFor("positions").at(-1).searchParams.get("cursor"),
    "synthetic-position-cursor",
  );
  assert.equal(
    requestsFor("positions").at(-1).searchParams.get("batchId"),
    batchId,
  );
  assert.deepEqual(await table.getByRole("columnheader").allTextContents(), [
    "账号",
    "合约",
    "方向",
    "账户模式",
    "保证金模式",
    "数量",
    "保证金币",
    "未实现盈亏",
    "名义价值",
  ]);
  await testCell("BTCUSDT", "合成主账号 · 币安");
  await testCell("BTCUSDT", "single_asset");
  await testCell("BTCUSDT", "逐仓");
  await testCell("BTCUSDT", "0.0123");
  await testCell("BTCUSDT", "USDT");
  await testCell("BTCUSDT", "2.13");
  await testCell("BTCUSDT", "612.88");
  await testCell("ETHUSDT", "-1.19");
  await testCell("BNBUSDT", "0.00");
  await testCell("BTC-USDT-SWAP", "1,210.75 USD");

  for (const [width, height] of widths) {
    await page.setViewportSize({ width, height });
    assert.equal(
      await page.evaluate(() => document.documentElement.scrollWidth),
      width,
    );
    await capture(page, "web-positions-" + width);
  }
  // 从标签进入筛选，再进入独立滚动区域。390px 下仅表格移动。
  await tabs.getByRole("link").last().focus();
  await page.keyboard.press("Tab");
  assert(await filter.evaluate((el) => document.activeElement === el));
  await page.keyboard.press("Tab");
  assert(await table.evaluate((el) => document.activeElement === el));
  assert(await table.evaluate((el) => el.scrollWidth > el.clientWidth));
  for (let count = 0; count < 28; count++)
    await page.keyboard.press("ArrowRight");
  const lastColumn = table.getByRole("columnheader", { name: "名义价值" });
  await page.waitForFunction(() => {
    const scroll = document.activeElement;
    return (
      scroll && scroll.scrollLeft >= scroll.scrollWidth - scroll.clientWidth - 2
    );
  });
  assert(
    await lastColumn.evaluate(
      (el) => el.getBoundingClientRect().right <= innerWidth,
    ),
  );
  assert.equal(await page.evaluate(() => scrollX), 0);
  await capture(page, "web-positions-scroll-390");

  await page.evaluate(() => {
    localStorage.setItem("bifrost.amountsHidden", "true");
    window.dispatchEvent(new Event("bifrost:amount-visibility"));
  });
  assert.equal(
    await row("BTCUSDT")
      .getByRole("cell", { name: "****", exact: true })
      .count(),
    3,
  );
  assert.equal(
    await row("BTC-USDT-SWAP")
      .getByRole("cell", { name: "****", exact: true })
      .count(),
    2,
  );
  assert.equal(
    await row("BNBUSDT")
      .getByRole("cell", { name: "****", exact: true })
      .count(),
    2,
  );
  assert.doesNotMatch(
    await table.ariaSnapshot(),
    /0\.0123|612\.88|1,210\.75|2\.13|0\.00/,
  );
  await testCell("BTC-USDT-SWAP", "—");
  await capture(page, "web-positions-hidden-390");

  scenario = "partial";
  await read.click();
  await panel
    .getByRole("alert")
    .filter({ hasText: "遗漏 **** 单位缺价" })
    .waitFor();
  assert.doesNotMatch(await panel.ariaSnapshot(), /9\.876/);
  await testCell("BTCUSDT", "多仓");
  await capture(page, "web-positions-partial-390");

  await page.evaluate(() => {
    localStorage.removeItem("bifrost.amountsHidden");
    window.dispatchEvent(new Event("bifrost:amount-visibility"));
  });
  await testCell("BTCUSDT", "612.88");

  scenario = "empty";
  await read.click();
  const empty = panel.getByText("没有合约仓位", { exact: true });
  await empty.waitFor();
  assert(
    await empty.evaluate((element) => {
      const text = document.createRange();
      text.selectNodeContents(element);
      return (
        text.getBoundingClientRect().right <=
        element.closest("section").getBoundingClientRect().right
      );
    }),
    "Confirmed empty state fits the visible panel at 390px",
  );
  assert.equal(await panel.getByRole("alert").count(), 0);
  await capture(page, "web-positions-empty-390");

  scenario = "unobserved";
  await read.click();
  await panel.getByRole("alert").filter({ hasText: "usdm 未观察" }).waitFor();
  await panel
    .getByText("本批未确认合约仓位，请核对钱包状态", { exact: true })
    .waitFor();
  await capture(page, "web-positions-unobserved-390");

  scenario = "unavailable";
  await read.click();
  await panel
    .getByRole("alert")
    .filter({
      hasText: "合成主账号 · 币安 · U 本位合约权益 · 本批未观察仓位",
    })
    .waitFor();

  scenario = "uncollected";
  await read.click();
  await page
    .getByRole("alert")
    .getByText("合成主账号 本批未采集", { exact: true })
    .waitFor();
  await panel.getByText("本批暂无可展示的合约仓位", { exact: true }).waitFor();
  assert.equal(await panel.getByRole("alert").count(), 0);

  scenario = "failure";
  await read.click();
  await panel
    .getByRole("alert")
    .getByText("仓位读取失败", { exact: true })
    .waitFor();
  assert.equal(await table.count(), 0);
  await capture(page, "web-positions-failure-390");
  scenario = "complete";
  const overviewBeforeRetry = requestsFor("overview").length;
  await panel.getByRole("button", { name: "重试读取仓位" }).press("Enter");
  await testCell("BTC-USDT-SWAP", "净仓");
  assert(
    await panel
      .getByRole("heading", { name: "合约仓位" })
      .evaluate((element) => element === document.activeElement),
  );
  assert.equal(requestsFor("overview").length, overviewBeforeRetry);
  assert.equal(
    requestsFor("positions").at(-1).searchParams.get("batchId"),
    batchId,
  );

  // 暂停币安仓位响应，再切换为仅 OKX，验证旧响应无法覆盖新选区。
  await page.setViewportSize({ width: 1440, height: 1000 });
  let resume;
  pausePositionRead = new Promise((resolve) => {
    resume = resolve;
  });
  const oldResponse = page.waitForRequest((request) => {
    const url = new URL(request.url());
    return (
      url.pathname === "/api/v1/positions" &&
      url.searchParams.has("accountIds", binanceId)
    );
  });
  await clickAccount("合成主账号 · 币安");
  await oldResponse;
  await panel.getByText("正在读取合约仓位…", { exact: true }).waitFor();
  assert.equal(await table.count(), 0);
  await capture(page, "web-positions-loading-1440");
  await clearAccount();
  await clickAccount("合成策略账号 · OKX");
  await testCell("BTC-USDT-SWAP", "净仓");
  resume();
  pausePositionRead = undefined;
  await page.waitForLoadState("networkidle");
  assert.equal(await row("BTCUSDT").count(), 0);
  await testCell("BTC-USDT-SWAP", "净仓");
  assert.deepEqual(
    requestsFor("positions").at(-1).searchParams.getAll("accountIds"),
    [okxId],
  );
  scenario = "unauthorized";
  await read.click();
  await page.getByRole("region", { name: "登录工作区" }).waitFor();
  assert.equal(await panel.count(), 0);
  assert.equal(await page.getByText("仓位读取失败", { exact: true }).count(), 0);
  assert.equal(requestsFor("refresh").length, 0);
  assert(requests.every(({ method }) => method === "GET"));
  assert.deepEqual(errors, []);
  console.log(
    "Positions · scope, batch, pagination, precision, visibility, coverage, retry, and stale responses passed.",
  );

  const preview = await browser.newPage({ offline: true });
  preview.setDefaultTimeout(5000);
  const previewErrors = [];
  preview.on("pageerror", (error) => previewErrors.push(error.message));
  preview.on("request", (request) => {
    if (/^https?:/.test(request.url())) previewErrors.push(request.url());
  });
  const previewURL = new URL(
    "../../ui-preview/dist/index.html",
    import.meta.url,
  ).href;
  await preview.goto(previewURL + "#/positions");
  const previewTabs = preview.getByRole("navigation", { name: "最新采集视图" });
  const previewPanel = preview.getByRole("region", {
    name: "合约仓位",
    exact: true,
  });
  const previewTable = previewPanel.getByRole("region", { name: "仓位列表" });
  const previewFilter = previewPanel.getByRole("combobox", {
    name: "仓位方向",
  });
  await previewTable
    .getByRole("cell", { name: "BTCUSDT", exact: true })
    .waitFor();
  for (const [width, height] of widths) {
    await preview.setViewportSize({ width, height });
    assert.equal(
      await preview.evaluate(() => document.documentElement.scrollWidth),
      width,
    );
    await capture(preview, "preview-positions-" + width);
  }
  await previewFilter.selectOption("short");
  await previewTable
    .getByRole("cell", { name: "ETHUSDT", exact: true })
    .waitFor();
  await previewPanel
    .getByRole("status")
    .getByText("共 1 项", { exact: true })
    .waitFor();
  await previewTabs.getByRole("link", { name: "持仓明细" }).press("Enter");
  await preview.waitForURL("**#/holdings");
  await previewTabs.getByRole("link", { name: "合约仓位" }).press("Enter");
  await preview.waitForURL("**#/positions");
  assert.equal(await previewFilter.inputValue(), "short");
  assert(
    await previewTabs
      .getByRole("link", { name: "合约仓位" })
      .evaluate((el) => el === document.activeElement),
  );
  await preview.getByRole("button", { name: "采集失败", exact: true }).click();
  await previewPanel
    .getByRole("alert")
    .getByText(/合约仓位读取失败/)
    .waitFor();
  assert.equal(await previewTable.count(), 0);
  assert.deepEqual(previewErrors, []);
  console.log(
    "Positions preview · offline single-file build, four viewports, direction and focus, and read error passed.",
  );
} finally {
  await browser.close();
}
