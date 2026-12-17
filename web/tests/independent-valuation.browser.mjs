import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";
import {
  exampleAt,
  valuationExample,
} from "../../ui-preview/src/valuationExample.ts";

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

async function checkDetails(page, touch) {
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
  await hint("ETH数量", "yellow").waitFor();
  await hint("ETH单价", "orange").waitFor();
  assert.equal(
    await dialog.getByRole("button", { name: /^MU单价来源/ }).count(),
    0,
  );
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
  assert.match(await source.textContent(), /钱包采集失败/);
  const pending = dialog
    .getByRole("button", { name: /资金.*数量来源 · 无可用来源/ })
    .first();
  await pending.click();
  const panel = dialog.locator(
    '[id="' + (await pending.getAttribute("aria-controls")) + '"]',
  );
  assert.match(await panel.innerText(), /来源时间 —/);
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

async function mockFormal(page, enabled) {
  let recovered = false;
  const requests = [];
  await page.clock.setFixedTime(new Date(exampleAt));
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
      assert.equal(
        new Date(searchParams.get("targetAt")).toISOString(),
        new Date(exampleAt).toISOString(),
      );
      assert.equal(
        new Date(searchParams.get("asOf")).toISOString(),
        new Date(exampleAt).toISOString(),
      );
      return route.fulfill({
        json: valuationExample(
          ids,
          (id) => selected.length === 0 || selected.includes(id),
          recovered,
        ),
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
  return {
    requests,
    recover: () => {
      recovered = true;
    },
  };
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
    const { requests, recover } = await mockFormal(page, true);
    await page.goto(origin);
    await checkDetails(page, touch);
    await chooseFormal(page, "策略账号 · OKX");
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
      `${width}px formal and offline: sources, filters, privacy and recovery passed`,
    );
  }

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
