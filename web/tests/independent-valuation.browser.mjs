import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";
import { valuationExample } from "../../ui-preview/src/valuationExample.ts";

const historyDate = "2026-11-16";
const responseAnchor = {
  targetAt: "2026-11-16T14:30:00+08:00",
  asOf: "2026-11-16T14:30:13+08:00",
  valuationId: "00000000-0000-4000-8000-000000000010",
};
const historyPaths = [
  "/api/v1/performance",
  "/api/v1/calendar",
  "/api/v1/calendar/" + historyDate,
];

const origin = "http://bifrost.test";
const ids = [
  "00000000-0000-4000-8000-000000000001",
  "00000000-0000-4000-8000-000000000002",
];
const accounts = ids.map((id, index) => ({
  id,
  alias: index ? "策略账号" : "主账号",
  provider: index ? "okx" : "binance",
  providerName: index ? "OKX" : "币安",
  wallets: index
    ? ["funding", "trading", "earn"]
    : ["spot", "funding", "earn", "usdm"],
  features: { tradeReplay: index === 0 },
  enabledFrom: "2026-11-01T00:00:00Z",
  disabledAt: null,
}));
const browser = await chromium.launch({
  executablePath:
    process.env.CHROME_BIN ||
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
});
const problems = [];
const mainCard = (page) => page.getByRole("region", { name: "最新采集摘要" });
const assetDialog = (page) =>
  page.getByRole("dialog", { name: "账号与持仓明细 · USD" });
const openDetails = (page) =>
  page.getByRole("button", { name: "查看账号与持仓明细" }).click();
const closeDetails = (page) =>
  assetDialog(page).getByRole("button", { name: "Close" }).click();

async function checkDetails(
  page,
  touch,
  { ethQuantity = "yellow", ethPrice = "orange", carriedClose = false } = {},
) {
  await mainCard(page).getByText("$100.00", { exact: true }).waitFor();
  await mainCard(page)
    .getByText("部分资产未计入", { exact: true })
    .first()
    .waitFor();
  for (const [label, amount] of [
    ["按钱包", "20.00"],
    ["按类别", "50.00"],
    ["按标的", "30.00"],
  ]) {
    await page
      .getByRole("group", { name: "资产分布分组" })
      .getByText(label, { exact: true })
      .click();
    assert.equal(
      await page.getByRole("radio", { name: label }).isChecked(),
      true,
    );
    await page
      .getByRole("list", { name: "分组金额与占比" })
      .getByText(new RegExp(amount))
      .first()
      .waitFor();
  }
  await openDetails(page);
  const dialog = assetDialog(page);
  const hint = (name, level) =>
    dialog
      .getByRole("button", { name: new RegExp("^" + name + "来源") })
      .filter({ visible: true })
      .and(dialog.locator('[data-level="' + level + '"]'))
      .last();
  const orange = hint("BTC数量", "orange");
  const red = hint("BTC单价", "red");
  await orange.waitFor();
  await red.waitFor();
  await hint("ETH数量", ethQuantity).waitFor();
  await hint("ETH单价", ethPrice).waitFor();
  if (carriedClose) {
    const close = dialog.getByRole("button", { name: "MU单价来源 · 沿用" });
    const details = dialog.locator(
      '[id="' + (await close.getAttribute("aria-controls")) + '"]',
    );
    if (touch) await close.tap();
    else await close.hover();
    await details.getByText("行情读取超时").waitFor();
    await details.getByText(/有效至/).waitFor();
  } else {
    assert.equal(
      await dialog.getByRole("button", { name: /^MU单价来源/ }).count(),
      0,
    );
    await dialog
      .getByText(/盘后.*休市沿用/)
      .last()
      .waitFor({ timeout: 5000 });
  }
  const source = dialog.locator(
    '[id="' + (await orange.getAttribute("aria-controls")) + '"]',
  );
  if (touch) {
    await orange.tap();
    await source.waitFor();
  } else {
    await orange.hover();
    await source.waitFor();
    await page.mouse.move(0, 0);
    await source.waitFor({ state: "hidden" });
    await red.focus();
    await page.keyboard.press("Shift+Tab");
    await source.waitFor();
    await page.keyboard.press("Escape");
    await source.waitFor({ state: "hidden" });
    assert.equal(await dialog.isVisible(), true);
  }
  assert.match(await source.textContent(), /钱包采集失败 · 请求超时/);
  if (page.url().startsWith(origin)) {
    assert.match(await source.textContent(), /OKX 活期简单赚币余额无效/);
    assert.match(await source.textContent(), /OKX 定期简单赚币本金账单待核对/);
  }
  const pending = dialog
    .getByRole("button", { name: /资金.*数量来源 · 无可用来源/ })
    .first();
  await pending.click();
  const panel = dialog.locator(
    '[id="' + (await pending.getAttribute("aria-controls")) + '"]',
  );
  assert.match(await panel.innerText(), /来源时间 —/);
  assert.match(await panel.innerText(), /只读权限不足或凭据无效/);
  await closeDetails(page);
  await mainCard(page).getByRole("button", { name: "隐藏金额和数量" }).click();
  await openDetails(page);
  assert.doesNotMatch(await dialog.innerText(), /2\.5/);
  await dialog.getByText("****", { exact: true }).first().waitFor();
  await dialog.getByText("8", { exact: true }).first().waitFor();
  await closeDetails(page);
  await mainCard(page).getByRole("button", { name: "显示金额和数量" }).click();
  assert.equal(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
    true,
  );
}

async function mockFormal(
  page,
  enabled,
  browserTime = new Date(Date.parse(responseAnchor.asOf) + 2 * 60 * 1000),
) {
  let recovered = false;
  const requests = [];
  const historyRequests = [];
  await page.clock.setFixedTime(browserTime);
  await page.route("**/*", async (route) => {
    const url = new URL(route.request().url());
    if (url.origin !== origin) return route.abort();
    const { pathname, searchParams } = url;
    if (pathname === "/api/v1/capabilities")
      return route.fulfill({
        json: { mode: "readonly", independentSnapshots: enabled },
      });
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
    if (pathname === "/api/v1/overview" || pathname === "/api/v1/valuation") {
      const selected = searchParams.getAll("accountIds");
      requests.push({ pathname, selected });
      if (pathname === "/api/v1/overview")
        return route.fulfill({
          status: 404,
          json: { error: "snapshot_not_found" },
        });
      assert.equal(searchParams.get("basis"), "latest");
      assert.equal(searchParams.has("targetAt"), false);
      assert.equal(searchParams.has("asOf"), false);
      const valuation = valuationExample(
        ids,
        (id) => selected.length === 0 || selected.includes(id),
        recovered,
      );
      for (const account of valuation.accounts) {
        for (const wallet of account.wallets) {
          const mu = wallet.holdings.find(
            (holding) => holding.asset === "EQ_MU",
          );
          if (mu && !recovered) {
            mu.priceSource = {
              state: "carried",
              sourceAt: "2026-11-14T05:00:00+08:00",
              verifiedClose: true,
              validBefore: "2026-11-16T22:30:00+08:00",
              reason: "price_source_timeout",
            };
          }
          const btc = wallet.holdings.find(
            (holding) => holding.asset === "BTC",
          );
          if (btc?.quantitySource.failureReason === "timeout") {
            btc.quantitySource.failureReasons = [
              "timeout",
              "okx_flexible_earn_balance_invalid",
              "okx_fixed_earn_principal_unverified",
            ];
          }
        }
      }
      return route.fulfill({ json: { ...valuation, ...responseAnchor } });
    }
    if (enabled && historyPaths.includes(pathname)) {
      const selected = searchParams.getAll("accountIds");
      historyRequests.push({ pathname, selected, searchParams });
      const {
        strictTotalUsd,
        availableTotalUsd,
        pricedSubtotalUsd,
        estimated,
      } = valuationExample(
        ids,
        (id) => selected.length === 0 || selected.includes(id),
        recovered,
      );
      const comparable = selected.length === 0 || selected.includes(ids[0]);
      const day = {
        independentSnapshots: true,
        date: historyDate,
        observedAt: responseAnchor.asOf,
        closingValuation: {
          ...responseAnchor,
          strictTotalUsd,
          availableTotalUsd,
          pricedSubtotalUsd,
          estimated,
          quantityStaleness: estimated ? "1h_to_24h" : undefined,
          priceStaleness: estimated ? "over_24h" : undefined,
        },
        openingUsd: comparable ? "90" : null,
        closingUsd: availableTotalUsd,
        assetChangeUsd: comparable ? "10" : null,
        pnlUsd: comparable ? "10" : null,
        netFlowUsd: null,
        returnRate: comparable ? "0.1111111111111111" : null,
        coverage: { quality: "partial", reasons: [] },
        returnMissingReason: null,
        comparison: {
          openingAt: "2026-11-15T23:45:00+08:00",
          closingAt: responseAnchor.targetAt,
          comparableAccountIds: comparable ? [ids[0]] : [],
          excludedAccounts: selected.includes(ids[0])
            ? []
            : [{ accountId: ids[1], reason: "closing_equity_unavailable" }],
          estimated,
        },
      };
      if (pathname === "/api/v1/performance") {
        return route.fulfill({
          json: { ...day, from: "2026-10-18", to: historyDate, days: [day] },
        });
      }
      if (pathname === "/api/v1/calendar") {
        return route.fulfill({
          json: {
            ...day,
            month: "2026-11",
            days: [day],
            pnlDays: comparable ? 1 : 0,
            changeDays: comparable ? 1 : 0,
            recordedPnlSumUsd: day.pnlUsd,
            recordedChangeSumUsd: day.assetChangeUsd,
          },
        });
      }
      return route.fulfill({ json: day });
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
  return {
    requests,
    historyRequests,
    recover: () => {
      recovered = true;
    },
  };
}

async function checkSharedAnchor(page, historyRequests) {
  assert.equal(
    await mainCard(page).locator("time").first().getAttribute("datetime"),
    responseAnchor.targetAt,
  );
  const calendar = page.getByRole("article", { name: "每日盈亏日历" });
  const day = calendar.locator('[data-date="' + historyDate + '"]');
  assert.doesNotMatch(await day.innerText(), /估/);
  await day.click();
  const detail = page.getByRole("dialog", {
    name: historyDate + " · 每日明细",
  });
  await detail.locator(".overview-history-point").filter({ hasText: /期末.*14:30.*已知小计.*100\.00/ }).waitFor();
  await detail.getByText("查看估值依据").click();
  await detail.getByText("数量沿用 1 至 24 小时").waitFor();
  await detail.getByText("价格沿用超过 24 小时").waitFor();
  await detail.getByText("收益计算范围 · 1 个纳入，1 个排除").click();
  await detail.getByText(/策略账号.*期末权益不可用/).waitFor();
  await page.keyboard.press("Escape");
  await page
    .getByRole("region", { name: "资产走势" })
    .getByText("区间收益范围 · 1 个纳入，1 个排除")
    .waitFor();
  assert.deepEqual(
    [...new Set(historyRequests.map(({ pathname }) => pathname))].sort(),
    [...historyPaths].sort(),
  );
  for (const { searchParams } of historyRequests) {
    assert.equal(searchParams.get("basis"), "latest");
    assert.equal(searchParams.get("targetAt"), responseAnchor.targetAt);
    assert.equal(searchParams.get("asOf"), responseAnchor.asOf);
    assert.equal(searchParams.get("valuationId"), responseAnchor.valuationId);
    assert.equal(searchParams.has("batchId"), false);
  }
}

async function chooseFormal(page, name) {
  await page.getByRole("combobox", { name: "账户范围" }).press("Enter");
  await page.getByText(name, { exact: true }).last().click();
}

try {
  for (const [width, touch] of [
    [1440, false],
    [390, true],
  ]) {
    const page = await browser.newPage({
      viewport: { width, height: 900 },
      hasTouch: touch,
    });
    page.on("pageerror", (error) => problems.push(error.message));
    page.setDefaultTimeout(5000);
    const { requests, historyRequests, recover } = await mockFormal(page, true);
    await page.goto(origin);
    await checkDetails(page, touch, {
      ethQuantity: "orange",
      ethPrice: "red",
      carriedClose: true,
    });
    await checkSharedAnchor(page, historyRequests);
    const scopedHistory = page.waitForRequest((request) => {
      const url = new URL(request.url());
      return (
        historyPaths.includes(url.pathname) &&
        url.searchParams.get("accountIds") === ids[1] &&
        url.searchParams.get("asOf") === responseAnchor.asOf
      );
    });
    await chooseFormal(page, "策略账号 · OKX");
    await scopedHistory;
    await mainCard(page)
      .locator(".worth")
      .getByText("—", { exact: true })
      .waitFor();
    assert.equal(await page.locator(".bf-overview-ring").innerText(), "—");
    assert.deepEqual(requests.at(-1).selected, [ids[1]]);
    await openDetails(page);
    await assetDialog(page)
      .getByRole("heading", { name: "策略账号 · OKX" })
      .waitFor();
    assert.equal(
      await assetDialog(page)
        .getByRole("heading", { name: "主账号 · 币安" })
        .count(),
      0,
    );
    await closeDetails(page);
    recover();
    await chooseFormal(page, "主账号 · 币安");
    await mainCard(page).getByText("$100.00", { exact: true }).waitFor();
    assert.equal(await mainCard(page).getByText(/估算$/).count(), 0);
    await openDetails(page);
    assert.equal(await assetDialog(page).locator("[data-level]").count(), 0);
    assert(requests.every(({ pathname }) => pathname === "/api/v1/valuation"));
    await page.close();

    const offline = await browser.newPage({
      viewport: { width, height: 900 },
      hasTouch: touch,
      offline: true,
    });
    offline.on("pageerror", (error) => problems.push(error.message));
    offline.on("request", (request) => {
      if (/^https?:/.test(request.url())) problems.push(request.url());
    });
    offline.setDefaultTimeout(5000);
    await offline.goto(
      new URL("../../ui-preview/dist/index.html#/dashboard", import.meta.url)
        .href,
    );
    const examples = offline.getByLabel("独立估值示例");
    await examples.selectOption("carried");
    await checkDetails(offline, touch);
    await offline.getByLabel("账户范围").selectOption("1");
    await mainCard(offline)
      .locator(".worth")
      .getByText("—", { exact: true })
      .waitFor();
    await examples.selectOption("recovered");
    await mainCard(offline).getByText("$0.00", { exact: true }).waitFor();
    await offline.getByLabel("账户范围").selectOption("0");
    await openDetails(offline);
    assert.equal(await assetDialog(offline).locator("[data-level]").count(), 0);
    await offline.close();
    console.log(
      `${width}px formal and offline: shared valuation time, history, sources, filters, privacy and recovery passed`,
    );
  }

  const ahead = await browser.newPage();
  ahead.setDefaultTimeout(5000);
  const { historyRequests } = await mockFormal(
    ahead,
    true,
    new Date("2026-12-01T00:01:00+08:00"),
  );
  await ahead.goto(origin);
  await checkSharedAnchor(ahead, historyRequests);
  assert.equal(
    historyRequests
      .find(({ pathname }) => pathname === "/api/v1/calendar")
      .searchParams.get("month"),
    "2026-11",
  );
  await ahead.close();

  const legacy = await browser.newPage();
  const { requests } = await mockFormal(legacy, false);
  const requested = legacy.waitForRequest("**/api/v1/overview?*");
  await legacy.goto(origin);
  await requested;
  await legacy.waitForFunction(
    () => document.querySelector(".bf-overview-worth-block") !== null,
  );
  await mainCard(legacy).getByRole("heading", { name: "最新权益" }).waitFor();
  assert(
    requests.length > 0 &&
      requests.every(({ pathname }) => pathname === "/api/v1/overview"),
  );
  await legacy.close();
  assert.deepEqual(problems, []);
} finally {
  await browser.close();
}
