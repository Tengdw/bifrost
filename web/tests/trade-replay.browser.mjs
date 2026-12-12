import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { chromium } from "playwright-core";

const origin = "http://bifrost.test";
const browserPath =
  process.env.CHROME_BIN ||
  "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";
const binance = "00000000-0000-4000-8000-000000000006";
const okx = "00000000-0000-4000-8000-000000000007";
const unsupported = "00000000-0000-4000-8000-000000000008";
const replayPath = "/latest?tab=replay";
const entry = (accountId) => origin + replayPath + "&accountId=" + accountId;
const account = (id, alias, provider, tradeReplay) => ({
  id,
  alias,
  provider,
  providerName: provider === "binance" ? "币安" : "OKX",
  externalAccountId: id,
  enabledFrom: "2026-10-01T00:00:00Z",
  disabledAt: null,
  features: { tradeReplay },
  wallets: provider === "binance" ? ["spot", "usdm"] : ["trading"],
});
const accounts = [
  account(binance, "合成主账号", "binance", true),
  account(okx, "合成策略账号", "okx", false),
  account(unsupported, "合成未接入账号", "binance", false),
];
const emptyCoverage = {
  state: "pending",
  startedAt: null,
  through: null,
  reason: "尚未采集真实持仓和交易记录。",
};
const emptyDetail = {
  assets: [],
  coverage: emptyCoverage,
  opening: null,
  closing: null,
  explainedChange: null,
  unexplainedDifference: null,
  orders: [],
  fills: [],
};
const filledDetail = {
  ...emptyDetail,
  coverage: {
    state: "covered",
    startedAt: "2026-11-10T05:00:00Z",
    through: "2026-11-16T06:31:00Z",
  },
  opening: { observedAt: "2026-11-10T05:00:00Z", quantity: "1" },
  closing: { observedAt: "2026-11-16T06:30:00Z", quantity: "1.049" },
  explainedChange: "0.05",
  unexplainedDifference: "-0.001",
  orders: [
    {
      id: "601",
      symbol: "BTCUSDT",
      side: "BUY",
      type: "LIMIT",
      status: "PARTIALLY_FILLED",
      quantity: "0.1",
      executedQuantity: "0.05",
      createdAt: "2026-11-16T05:40:12Z",
      updatedAt: "2026-11-16T05:40:16Z",
      preexisting: false,
    },
  ],
  fills: [
    {
      id: "701",
      orderId: "601",
      symbol: "BTCUSDT",
      side: "BUY",
      quantity: "0.05",
      quoteQuantity: "3000.025",
      price: "60000.50",
      fee: "3",
      feeAsset: "USDT",
      at: "2026-11-16T05:40:15Z",
      delta: "0.05",
      balanceAfter: "1.05",
    },
  ],
};
const screenshotDir = process.env.BIFROST_REPLAY_SCREENSHOTS;
const referencePath = process.env.BIFROST_REPLAY_REFERENCE;
const viewports = [
  { width: 1440, height: 1000 },
  { width: 1280, height: 960 },
  { width: 768, height: 1024 },
  { width: 390, height: 844 },
];

async function capture(page, name) {
  if (!screenshotDir) return;
  await page.evaluate(async () => {
    window.scrollTo(0, 0);
    await document.fonts.ready;
    await new Promise((done) =>
      requestAnimationFrame(() => requestAnimationFrame(done)),
    );
  });
  await page.screenshot({
    path: resolve(screenshotDir, name + ".png"),
    fullPage: true,
    animations: "disabled",
    style: ".bf-topbar { position: static !important; }",
  });
}

async function assertPageWidth(page) {
  assert.equal(
    await page.evaluate(() => document.documentElement.scrollWidth),
    page.viewportSize().width,
  );
}

const browser = await chromium.launch({ executablePath: browserPath });
try {
  const page = await browser.newPage({
    viewport: { width: 1440, height: 1000 },
  });
  page.setDefaultTimeout(5000);
  await page.clock.setFixedTime(new Date("2026-11-16T06:45:00Z"));
  const requests = [];
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  let mode = "readonly";
  let hasSnapshot = false;
  let respondToReplay = (url, route) =>
    route.fulfill({
      json: { assets: [{ asset: "BTC" }], coverage: emptyCoverage },
    });

  await page.route("**/*", async (route) => {
    const url = new URL(route.request().url());
    if (url.origin !== origin) return route.abort();
    switch (url.pathname) {
      case "/api/v1/capabilities":
        return route.fulfill({ json: { mode } });
      case "/api/v1/accounts":
        return route.fulfill({ json: accounts });
      case "/api/v1/display-precision":
        return route.fulfill({
          json: {
            cashDigits: { USD: 2, USDT: 2, USDC: 2 },
            holdingQuotePreference: ["USDT"],
            markets: { spot: { BTCUSDT: ["BTC", "USDT", 3, 2] }, usdm: {} },
          },
        });
      case "/api/v1/sync/active":
        return route.fulfill({ json: [] });
      case "/api/v1/overview":
        return hasSnapshot
          ? route.fulfill({
              json: {
                batchId: "00000000-0000-4000-8000-000000000009",
                asOf: filledDetail.closing.observedAt,
                observedAt: filledDetail.closing.observedAt,
                totalUsd: "63000",
                pricedSubtotalUsd: "63000",
                allocation: [],
                assetClassAllocation: [],
                coverage: { quality: "complete", reasons: [] },
              },
            })
          : route.fulfill({ status: 404, json: { code: "no_snapshot" } });
      case "/api/v1/holdings":
        return route.fulfill({ json: { items: [], nextCursor: null } });
      case "/api/v1/replay":
        requests.push(url.searchParams);
        return respondToReplay(url, route);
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
              contentType: url.pathname.endsWith(".js")
                ? "text/javascript"
                : "text/css",
            })
          : route.fulfill({ status: 404 });
    }
  });

  const replayLink = page.getByRole("link", { name: "交易重放" });
  const submit = page.getByRole("button", {
    name: "查询持仓变动",
    exact: true,
  });
  const accountSelect = page.getByRole("combobox", { name: "账号范围" });
  const waitForText = (value) =>
    page.getByText(value, { exact: true }).waitFor();

  await page.goto(origin + replayPath);
  await waitForText("交易重放需要选择单个账号。");
  assert.equal(requests.length, 0);

  await accountSelect.click();
  await page.getByTitle("合成策略账号 · OKX").click();
  await waitForText("OKX 暂未接入交易重放。");
  assert.equal(requests.length, 0);

  await accountSelect.click();
  await page.getByTitle("合成主账号 · 币安").click();
  await waitForText("交易重放需要选择单个账号。");
  assert.equal(requests.length, 0);

  await page.goto(entry(unsupported));
  await waitForText("所选账号暂未接入交易重放。");
  assert.equal(requests.length, 0);

  await page.goto(entry("00000000-0000-4000-8000-000000000099"));
  await waitForText("所选账号不可用，请重新选择。");
  assert.equal(requests.length, 0);

  for (const restricted of ["snapshot", "synthetic"]) {
    mode = restricted;
    await page.goto(entry(binance));
    await page.getByRole("link", { name: "持仓明细" }).waitFor();
    assert.equal(await replayLink.count(), 0);
    assert.equal(await submit.count(), 0);
    assert.equal(requests.length, 0);
  }

  mode = "readonly";
  const catalog = page.waitForRequest((request) =>
    request.url().startsWith(origin + "/api/v1/replay?"),
  );
  await page.goto(entry(binance));
  await submit.waitFor();
  await catalog;
  assert.equal(requests[0].get("accountId"), binance);
  assert.equal(await replayLink.getAttribute("aria-current"), "page");
  respondToReplay = (url, route) =>
    url.searchParams.has("asset")
      ? route.fulfill({ json: emptyDetail })
      : route.fulfill({
          status: 500,
          json: { code: "read_failed", message: "读取失败", requestId: "test" },
        });
  const from = page.getByLabel("开始日期");
  const to = page.getByLabel("结束日期");
  await page.getByLabel("钱包", { exact: true }).selectOption("usdm");
  await page.getByLabel("仓位方向").selectOption("SHORT");
  await from.fill("2026-01-01");
  await to.fill("2026-03-31");
  await waitForText("资产目录读取失败，可直接输入资产查询。");
  await page.getByLabel("合约交易对").fill("btcusdt");
  await submit.click();
  await page.getByRole("heading", { name: /BTCUSDT.*持仓核对/ }).waitFor();

  const detailRequests = () => requests.filter((params) => params.has("asset"));
  assert.deepEqual(Object.fromEntries(detailRequests()[0]), {
    accountId: binance,
    wallet: "usdm",
    asset: "BTCUSDT",
    from: "2026-01-01T00:00:00+08:00",
    to: "2026-04-01T00:00:00+08:00",
    positionSide: "SHORT",
  });

  const priorRequests = requests.length;
  await to.fill("2026-04-01");
  await submit.click();
  await waitForText("按北京时间最多查询连续 90 天。");
  await to.fill("2025-12-31");
  await submit.click();
  await waitForText("结束日期须在开始日期当天或之后。");
  await to.fill("");
  await submit.click();
  await waitForText("请选择有效的起止日期。");
  assert.equal(requests.length, priorRequests);
  assert.equal(detailRequests().length, 1);
  assert.equal(
    await page.getByRole("heading", { name: /BTCUSDT.*持仓核对/ }).count(),
    0,
  );
  console.log("现货/合约表单、北京时间 90 天及资产目录回退");

  hasSnapshot = true;
  respondToReplay = (url, route) =>
    route.fulfill({
      json: url.searchParams.has("asset")
        ? filledDetail
        : { assets: [{ asset: "BTC" }], coverage: filledDetail.coverage },
    });
  await page.goto(entry(binance));
  const asset = page.getByLabel("资产", { exact: true });
  await asset.waitFor();
  await page.waitForFunction(() =>
    [...document.querySelectorAll("datalist option")].some(
      (option) => option.value === "BTC",
    ),
  );
  await asset.fill("BTC");
  await page.getByLabel("钱包", { exact: true }).focus();
  let submitFocused = false;
  for (let step = 0; step < 12 && !submitFocused; step++) {
    await page.keyboard.press("Tab");
    submitFocused = await submit.evaluate(
      (el) => el === document.activeElement,
    );
  }
  assert.ok(submitFocused, "查询按钮可从钱包依次按 Tab 到达");
  await page.keyboard.press("Enter");
  await page.getByRole("heading", { name: "BTC 持仓核对" }).waitFor();
  const timeline = page.getByRole("region", { name: "订单与成交" });
  const order = timeline.getByRole("row").filter({ hasText: "下单" });
  const fill = timeline.getByRole("row").filter({ hasText: "60,000.5" });
  await order.getByRole("cell", { name: "0.1", exact: true }).waitFor();
  assert.deepEqual(
    (await order.getByRole("cell").allTextContents()).slice(-3),
    ["—", "—", "—"],
  );
  assert.equal(
    await fill.getByRole("cell", { name: "3.00 USDT", exact: true }).count(),
    1,
    await timeline.innerText(),
  );
  await fill.getByRole("cell", { name: "1.05", exact: true }).waitFor();
  await timeline.getByText("部分成交 · 已成交 0.05", { exact: true }).waitFor();
  await waitForText("1.049");
  await waitForText("+0.05");
  await waitForText("-0.001");
  await page.getByText("观察时间：北京时间", { exact: false }).waitFor();
  const spotRequest = detailRequests().at(-1);
  assert.equal(spotRequest.get("to"), "2026-11-16T06:45:00.000Z");
  assert.equal(spotRequest.has("positionSide"), false);
  await page
    .getByText(/记录范围 2026-11-10 13:00:00 至 2026-11-16 14:31:00/)
    .waitFor();

  // 模拟同源另一标签页已经保存的工作区显隐设置。
  await page.evaluate(() => {
    localStorage.setItem("bifrost.amountsHidden", "true");
    window.dispatchEvent(new StorageEvent("storage"));
  });
  await fill.getByRole("cell", { name: "****", exact: true }).first().waitFor();
  assert.equal(
    await fill.getByRole("cell", { name: "60,000.5", exact: true }).count(),
    1,
  );
  assert.doesNotMatch(
    await page.locator("main").innerText(),
    /1\.049|-0\.001|3\.00 USDT/,
  );
  await page.evaluate(() => {
    localStorage.removeItem("bifrost.amountsHidden");
    window.dispatchEvent(new StorageEvent("storage"));
  });
  await waitForText("1.049");
  if (screenshotDir) await mkdir(screenshotDir, { recursive: true });
  for (const viewport of viewports) {
    await page.setViewportSize(viewport);
    await assertPageWidth(page);
    assert.ok(await submit.isVisible());
    await capture(page, "formal-" + viewport.width);
  }
  assert.ok(await timeline.evaluate((el) => el.scrollWidth > el.clientWidth));
  await timeline.focus();
  await page.keyboard.press("ArrowRight");
  await page.waitForFunction(() => document.activeElement.scrollLeft > 0);
  await timeline
    .getByRole("cell", { name: "1.05", exact: true })
    .scrollIntoViewIfNeeded();
  await assertPageWidth(page);
  console.log("时间线、已解释变化、成交精度、显隐和四档宽度通过");

  let releaseOld;
  const oldResponse = new Promise((resolve) => {
    releaseOld = resolve;
  });
  let oldResponseFinished;
  const oldRouteFinished = new Promise((resolve) => {
    oldResponseFinished = resolve;
  });
  function waitForAssetRequest(code) {
    return page.waitForRequest(
      (request) => new URL(request.url()).searchParams.get("asset") === code,
    );
  }
  const partial = {
    ...filledDetail.coverage,
    state: "partial",
    reason: "订单或成交采集未覆盖所选时段，等待下次同步。",
  };
  let subsequentError;
  respondToReplay = async (url, route) => {
    const code = url.searchParams.get("asset");
    if (code === "LATE") {
      await oldResponse;
      try {
        return await route.fulfill({ json: filledDetail });
      } finally {
        oldResponseFinished();
      }
    }
    if (code === "FAIL" && subsequentError) {
      const failure = subsequentError;
      subsequentError = undefined;
      return route.fulfill({ ...failure });
    }
    if (code === "PARTIAL") {
      return route.fulfill({
        json: {
          ...emptyDetail,
          coverage: partial,
          closing: { ...filledDetail.closing, quantity: "0" },
          explainedChange: "0",
        },
      });
    }
    if (code === "NONE")
      return route.fulfill({
        json: { ...emptyDetail, coverage: filledDetail.coverage },
      });
    return route.fulfill({ json: emptyDetail });
  };

  async function submitAsset(code) {
    await asset.fill(code);
    await submit.click();
  }
  await submitAsset("NONE");
  await waitForText("所选时段没有已记录的成交。");
  await capture(page, "formal-no-fills");

  const oldRequest = waitForAssetRequest("LATE");
  await submitAsset("LATE");
  await oldRequest;
  await waitForText("正在读取持仓变动…");
  await capture(page, "formal-loading");
  const requestCount = detailRequests().length;
  await submit.focus();
  await page.keyboard.press("Enter");
  assert.equal(detailRequests().length, requestCount);
  await submitAsset("PARTIAL");
  await waitForText("覆盖不完整");
  releaseOld();
  await oldRouteFinished;
  await waitForText("订单或成交采集未覆盖所选时段，等待下次同步。");
  assert.equal(
    await page.getByRole("heading", { name: "LATE 持仓核对" }).count(),
    0,
  );
  assert.equal(
    await page
      .getByRole("region", { name: "PARTIAL 持仓核对" })
      .getByText("0", { exact: true })
      .count(),
    2,
  );
  await capture(page, "formal-partial");

  subsequentError = {
    status: 422,
    json: {
      code: "interval_too_large",
      message: "记录过多",
      requestId: "test",
    },
  };
  await submitAsset("FAIL");
  await waitForText("交易记录过多，请缩短时间段。");
  subsequentError = {
    status: 500,
    json: { code: "read_failed", message: "读取失败", requestId: "test" },
  };
  await submit.click();
  await waitForText("持仓变动读取失败，请重新查询。");
  await capture(page, "formal-error");
  await submit.click();
  await waitForText("未覆盖");
  await waitForText("尚未采集真实持仓和交易记录。");
  await capture(page, "formal-uncovered");

  const holdings = page.getByRole("link", { name: "持仓明细" });
  const scopedHoldingsPath = origin + "/latest?accountId=" + binance;
  await holdings.click();
  await page.waitForURL(scopedHoldingsPath);
  assert.equal(
    await holdings.evaluate((el) => el === document.activeElement),
    true,
  );
  await page.goBack();
  await page.waitForURL(entry(binance));
  await submit.waitFor();
  assert.equal(
    await replayLink.evaluate((el) => el === document.activeElement),
    true,
  );
  await page.goForward();
  await page.waitForURL(scopedHoldingsPath);
  assert.equal(await submit.count(), 0);
  respondToReplay = (url, route) =>
    url.searchParams.has("asset")
      ? route.fulfill({
          status: 401,
          json: {
            code: "unauthorized",
            message: "会话失效",
            requestId: "test",
          },
        })
      : route.fulfill({ json: { assets: [], coverage: emptyCoverage } });
  await page.goto(entry(binance));
  await submitAsset("BTC");
  await page.getByRole("region", { name: "登录工作区" }).waitFor();
  assert.equal(await submit.count(), 0);
  assert.deepEqual(errors, []);
  console.log(
    "覆盖状态、加载、重试、重复提交、响应竞争、标签焦点和会话失效通过",
  );

  async function previewScreenshots(documentUrl, label) {
    const preview = await browser.newPage({ offline: true });
    const network = [];
    const failures = [];
    preview.on("request", (request) => {
      if (/^https?:/.test(request.url())) network.push(request.url());
    });
    preview.on("pageerror", (error) => failures.push(error.message));
    for (const viewport of viewports) {
      await preview.setViewportSize(viewport);
      await preview.goto(documentUrl + "#/replay");
      await preview.getByRole("button", { name: "选择主账号 · 币安" }).click();
      await preview.getByRole("heading", { name: "BTC 持仓核对" }).waitFor();
      await preview.getByText("1.049 BTC", { exact: true }).waitFor();
      await assertPageWidth(preview);
      await capture(preview, label + "-" + viewport.width);
      // 恢复初始选区再按下一个尺寸打开。
      await preview.goto("about:blank");
    }
    assert.deepEqual(network, []);
    assert.deepEqual(failures, []);
    await preview.close();
  }
  await previewScreenshots(
    new URL("../../ui-preview/dist/index.html", import.meta.url).href,
    "preview",
  );
  if (referencePath)
    await previewScreenshots(
      pathToFileURL(resolve(referencePath)).href,
      "reference",
    );
  console.log("离线预览四档宽度与单文件运行通过");
} finally {
  await browser.close();
}
