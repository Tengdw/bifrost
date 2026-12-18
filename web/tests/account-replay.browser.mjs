import assert from "node:assert/strict";
import { mkdir, readFile } from "node:fs/promises";
import { createServer } from "node:http";
import { join } from "node:path";
import { chromium } from "playwright-core";

const screenshots = process.env.BIFROST_ACCOUNT_REPLAY_SCREENSHOTS;
const viewports = [
  { width: 1440, height: 1000 },
  { width: 1280, height: 960 },
  { width: 768, height: 1024 },
  { width: 390, height: 844 },
];

async function capture(page, name) {
  assert.equal(
    await page.evaluate(() => document.documentElement.scrollWidth),
    page.viewportSize().width,
  );
  if (!screenshots) return;
  await mkdir(screenshots, { recursive: true });
  await page.evaluate(async () => {
    window.scrollTo(0, 0);
    const accounts = document.querySelector('[aria-label="交易所账号列表"]');
    if (accounts) accounts.scrollLeft = 0;
    await document.fonts.ready;
    await new Promise((done) =>
      requestAnimationFrame(() => requestAnimationFrame(done)),
    );
  });
  await page.screenshot({
    path: join(screenshots, name + ".png"),
    animations: "disabled",
    fullPage: true,
    style: ".bf-topbar { position: static !important; }",
  });
}

const account = (suffix, alias, tradeReplay, provider = "binance") => ({
  id: "00000000-0000-4000-8000-0000000000" + suffix,
  alias,
  provider,
  providerName: provider === "binance" ? "币安" : "OKX",
  externalAccountId: suffix,
  enabledFrom: "2026-10-01T00:00:00Z",
  disabledAt: null,
  wallets:
    provider === "binance"
      ? ["spot", "funding", "earn", "usdm"]
      : ["funding", "trading", "earn"],
  features: { tradeReplay },
});

const primary = account("81", "主账号", true);
const secondary = account("82", "备用账号", true);
const unsupported = account("83", "策略账号", false, "okx");
const coverage = {
  state: "covered",
  startedAt: "2026-11-10T05:00:00Z",
  through: "2026-11-16T06:31:00Z",
};

const providers = [primary, unsupported].map((item) => ({
  provider: item.provider,
  displayName: item.providerName,
  wallets: item.wallets,
  credentialFields:
    item.provider === "binance"
      ? ["apiKey", "apiSecret"]
      : ["apiKey", "apiSecret", "passphrase", "region"],
  features: item.features,
}));
const btcOrder = {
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
};
const btcFill = {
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
};

const dist = new URL("../dist/", import.meta.url);
let mode = "readonly";
let items = [primary, secondary, unsupported];
let releaseOldDetail;
let completeOldRoute;
const oldDetail = new Promise((resolve) => {
  releaseOldDetail = resolve;
});
const oldRouteComplete = new Promise((resolve) => {
  completeOldRoute = resolve;
});
const requests = [];
const refreshRequests = [];

function json(response, body, status = 200) {
  response.writeHead(status, { "Content-Type": "application/json" });
  response.end(JSON.stringify(body));
}

// 原生新标签页也通过回环服务读取同一份正式产物和合成响应。
const server = createServer(async (request, response) => {
  const url = new URL(request.url, "http://127.0.0.1");
  switch (url.pathname) {
    case "/api/v1/capabilities":
      return json(response, { mode });
    case "/api/v1/accounts":
      return json(response, items);
    case "/api/v1/accounts/providers":
      return json(response, providers);
    case "/api/v1/sync/active":
      return json(response, []);
    case "/api/v1/display-precision":
      return json(response, {
        cashDigits: { USD: 2 },
        holdingQuotePreference: [],
        markets: { spot: {}, usdm: {} },
      });
    case "/api/v1/refresh": {
      let body = "";
      for await (const chunk of request) body += chunk;
      refreshRequests.push(JSON.parse(body));
      return json(response, []);
    }
    case "/api/v1/replay": {
      const id = url.searchParams.get("accountId");
      const btc = id === primary.id;
      const asset = btc ? "BTC" : "ETH";
      requests.push(Object.fromEntries(url.searchParams));
      const detail = {
        assets: [{ asset }],
        coverage,
        opening: { observedAt: coverage.startedAt, quantity: btc ? "1" : "7" },
        closing: {
          observedAt: coverage.through,
          quantity: btc ? "1.049" : "7",
        },
        explainedChange: btc ? "0.05" : "0",
        unexplainedDifference: btc ? "-0.001" : "0",
        orders: btc ? [btcOrder] : [],
        fills: btc ? [btcFill] : [],
      };
      if (url.searchParams.get("asset") === "LATE") {
        await oldDetail;
        json(response, detail);
        completeOldRoute();
        return;
      }
      return json(response, detail);
    }
    case "/accounts":
    case "/latest": {
      const html = await readFile(new URL("index.html", dist));
      return response
        .writeHead(200, { "Content-Type": "text/html; charset=utf-8" })
        .end(html);
    }
    default: {
      if (/^\/assets\/[\w.-]+$/.test(url.pathname)) {
        const asset = await readFile(new URL(url.pathname.slice(1), dist));
        const contentType = url.pathname.endsWith(".js")
          ? "text/javascript"
          : "text/css";
        return response
          .writeHead(200, { "Content-Type": contentType })
          .end(asset);
      }
      return response.writeHead(404).end();
    }
  }
});
await new Promise((resolve, reject) => {
  server.once("error", reject);
  server.listen(0, "127.0.0.1", resolve);
});
const origin = "http://127.0.0.1:" + server.address().port;
const entry = (id) => origin + "/latest?tab=replay&accountId=" + id;
let browser;
try {
  browser = await chromium.launch({
    executablePath:
      process.env.CHROME_BIN ||
      "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
  });
  const page = await browser.newPage({ viewport: { width: 390, height: 844 } });
  page.setDefaultTimeout(5000);
  await page.clock.setFixedTime(new Date("2026-11-16T06:45:00Z"));
  const pageErrors = [];
  page.on("pageerror", (error) => pageErrors.push(error.message));

  const row = (alias) =>
    page.getByRole("listitem").filter({
      has: page.getByRole("textbox", { name: "别名 " + alias }),
    });
  const shortcut = (alias) =>
    row(alias).getByRole("link", { name: "持仓变动" });
  const heading = (name) => page.getByRole("heading", { name, exact: true });
  const back = page.getByRole("link", { name: "返回账号管理" });
  const assetInput = page.getByPlaceholder("例如 BTC", { exact: true });
  const submit = page.getByRole("button", { name: "查询持仓变动" });
  const scope = page.getByRole("combobox", { name: "账号范围" });

  async function query(asset, accountId) {
    const request = page.waitForRequest((request) => {
      const url = new URL(request.url());
      return (
        url.pathname === "/api/v1/replay" &&
        url.searchParams.get("asset") === asset
      );
    });
    await assetInput.fill(asset);
    await submit.click();
    assert.deepEqual(
      Object.fromEntries(new URL((await request).url()).searchParams),
      {
        accountId,
        wallet: "spot",
        asset,
        from: "2026-11-10T00:00:00+08:00",
        to: "2026-11-16T06:45:00.000Z",
      },
    );
  }

  async function chooseAccount(alias) {
    await scope.click();
    await page.getByTitle(alias + " · 币安").click();
    await scope.press("Escape");
  }

  async function requireFocus(link) {
    await link.waitFor();
    assert.equal(
      await link.evaluate((element) => element === document.activeElement),
      true,
    );
  }

  await page.goto(origin + "/accounts");
  await row(unsupported.alias).waitFor();
  assert.equal(await shortcut(unsupported.alias).count(), 0);
  assert.equal(
    await shortcut(primary.alias).getAttribute("href"),
    "/latest?tab=replay&accountId=" + primary.id,
  );
  await shortcut(primary.alias).focus();
  await page.keyboard.press("Enter");
  await page.waitForURL(entry(primary.id));
  await heading("主账号 · 持仓变动").waitFor();
  assert.equal(await heading("账号管理").count(), 0);
  console.log("账号行通过键盘进入对应账号的最新采集重放");
  await page.reload();
  await heading("主账号 · 持仓变动").waitFor();
  await page.goBack();
  await page.waitForURL(origin + "/accounts");
  await requireFocus(shortcut(primary.alias));
  await page.goForward();
  await page.waitForURL(entry(primary.id));
  await heading("主账号 · 持仓变动").waitFor();
  await back.focus();
  await page.keyboard.press("Enter");
  await page.waitForURL(origin + "/accounts");
  await requireFocus(shortcut(primary.alias));
  console.log("刷新、历史前进后退和显式返回均恢复正确路径与焦点");
  const [newTab] = await Promise.all([
    page.context().waitForEvent("page"),
    shortcut(secondary.alias).click({ button: "middle" }),
  ]);
  await newTab.waitForURL(entry(secondary.id), {
    waitUntil: "commit",
    timeout: 5000,
  });
  await newTab.getByRole("heading", { name: "备用账号 · 持仓变动" }).waitFor();
  assert.equal(page.url(), origin + "/accounts");
  await newTab.close();

  await shortcut(primary.alias).click();
  await heading("主账号 · 持仓变动").waitFor();
  await query("BTC", primary.id);
  await page.getByText("1.049", { exact: true }).waitFor();
  await query("LATE", primary.id);
  await page.getByText("正在读取持仓变动…").waitFor();
  await scope.press("Backspace");
  await page.getByText("交易重放需要选择单个账号。").waitFor();
  await chooseAccount(secondary.alias);
  await heading("备用账号 · 持仓变动").waitFor();
  assert.equal(await assetInput.inputValue(), "");
  await query("ETH", secondary.id);
  const ethResult = page.getByRole("region", { name: "ETH 持仓核对" });
  await ethResult.getByText("7", { exact: true }).last().waitFor();
  releaseOldDetail();
  await oldRouteComplete;
  assert.equal(await heading("LATE 持仓核对").count(), 0);
  assert.equal(await page.getByText("1.049", { exact: true }).count(), 0);
  assert.equal(await ethResult.getByText("7", { exact: true }).count(), 2);
  await page.goBack();
  await page.waitForURL(entry(primary.id));
  await heading("主账号 · 持仓变动").waitFor();
  assert.equal(await heading("ETH 持仓核对").count(), 0);
  await page.goForward();
  await page.waitForURL(origin + "/latest?tab=replay");
  await heading("备用账号 · 持仓变动").waitFor();
  await back.click();
  await requireFocus(shortcut(primary.alias));
  console.log("独立选区、慢响应隔离、原生新标签页和切换后返回通过");

  items = [
    { ...primary, features: { tradeReplay: false } },
    secondary,
    unsupported,
  ];
  await page.goBack();
  await page.waitForURL(origin + "/latest?tab=replay");
  await page.goBack();
  await page.waitForURL(entry(primary.id));
  const priorCount = requests.length;
  await page.reload();
  await page.getByText("所选账号暂未接入交易重放。").waitFor();
  assert.equal(await submit.count(), 0);
  assert.equal(requests.length, priorCount);
  await back.click();
  await row(primary.alias).waitFor();
  assert.equal(await shortcut(primary.alias).count(), 0);
  assert.equal(
    await page
      .locator("main")
      .evaluate((main) => main === document.activeElement),
    true,
  );

  for (const restricted of ["synthetic", "snapshot"]) {
    mode = restricted;
    await page.goto(origin + "/accounts");
    if (restricted === "synthetic") await row(secondary.alias).waitFor();
    else await heading("最新采集").waitFor();
    assert.equal(await page.getByRole("link", { name: "持仓变动" }).count(), 0);
    await page.goto(entry(secondary.id));
    await page.getByRole("link", { name: "持仓明细" }).waitFor();
    assert.equal(await page.getByRole("link", { name: "交易重放" }).count(), 0);
    assert.equal(await submit.count(), 0);
    assert.equal(requests.length, priorCount);
  }
  console.log("账号能力撤回和两种受限工作区均未发送重放请求");

  mode = "readonly";
  items = [primary, secondary, unsupported];
  await page.goto(origin + "/latest");
  await page.getByRole("link", { name: "交易重放" }).click();
  await chooseAccount(secondary.alias);
  await query("ETH", secondary.id);
  await heading("ETH 持仓核对").waitFor();
  assert.equal(await back.count(), 0);
  console.log("最新采集的直接入口仍可查询");

  const disabled = {
    ...account("84", "停用账号", true),
    disabledAt: "2026-11-15T06:45:00Z",
  };
  items = [primary, secondary, unsupported, disabled];
  const collect = page.getByRole("button", { name: "立即采集" });
  const latestLink = page
    .getByRole("navigation", { name: "工作台导航" })
    .getByRole("link", { name: "最新采集" });
  const tabs = page.getByRole("navigation", { name: "最新采集视图" });
  const replayTab = tabs.getByRole("link", { name: "交易重放" });
  const positionsTab = tabs.getByRole("link", { name: "合约仓位" });
  const holdingsTab = tabs.getByRole("link", { name: "持仓明细" });
  for (const id of [account("85", "缺失账号", true).id, ""]) {
    await page.goto(entry(id));
    await page.getByText("所选账号不可用，请重新选择。").waitFor();
    assert.equal(await collect.isDisabled(), true);
    await replayTab.click();
    assert.equal(
      await collect.isDisabled(),
      true,
      "重复点击交易重放应保留采集限制",
    );
    assert.equal(page.url(), entry(id));

    assert.equal(await latestLink.getAttribute("aria-current"), "page");
    await latestLink.click();
    assert.equal(await collect.isDisabled(), true, "顶栏应保留采集限制");
    assert.equal(new URL(page.url()).searchParams.get("accountId"), id);
    await page.goBack();
    await page.waitForURL(entry(id));
    await page.getByText("所选账号不可用，请重新选择。").waitFor();

    await positionsTab.click();
    await holdingsTab.click();
    assert.equal(await collect.isDisabled(), true);
    await page.reload();
    await holdingsTab.waitFor();
    assert.equal(await collect.isDisabled(), true);
    await page.goBack();
    assert.equal(await positionsTab.getAttribute("aria-current"), "page");
    assert.equal(await collect.isDisabled(), true);
    await page.goForward();
    assert.equal(await holdingsTab.getAttribute("aria-current"), "page");
    assert.equal(await collect.isDisabled(), true);
    await replayTab.click();
    await page.getByText("所选账号不可用，请重新选择。").waitFor();
    assert.equal(page.url(), entry(id));
  }
  await page.goto(entry(disabled.id));
  await heading("停用账号 · 持仓变动").waitFor();
  assert.equal(await collect.isDisabled(), true);
  assert.deepEqual(refreshRequests, []);

  const otherBatchId = "00000000-0000-4000-8000-000000000085";
  const otherBatchURL = origin + "/api/v1/sync/" + otherBatchId;
  const activeSyncURL = origin + "/api/v1/sync/active";
  await page.route(activeSyncURL, (route) =>
    route.fulfill({
      json: [
        {
          batchId: otherBatchId,
          accountId: primary.id,
          wallet: "spot",
          state: "running",
          lastSuccessAt: null,
          reason: null,
        },
      ],
    }),
  );
  await page.route(otherBatchURL, (route) =>
    route.fulfill({ status: 503, json: { code: "read_failed" } }),
  );
  const collectionReads = [];
  const priceReads = [];
  const recordInvalidLinkRead = (request) => {
    const { pathname, search } = new URL(request.url());
    if (!pathname.startsWith("/api/v1/")) return;
    if (
      pathname === "/api/v1/sync/progress" &&
      request.method() === "GET" &&
      search === "?pricesOnly=true"
    ) {
      priceReads.push(pathname);
    } else if (
      ![
        "/api/v1/accounts",
        "/api/v1/capabilities",
        "/api/v1/display-precision",
      ].includes(pathname)
    ) {
      collectionReads.push(pathname + search);
    }
  };
  page.on("request", recordInvalidLinkRead);
  await page.goto(entry(""));
  await page.getByText("所选账号不可用，请重新选择。").waitFor();
  await page.waitForLoadState("networkidle");
  assert.deepEqual(collectionReads, [], "失效链接打开时不得读取持仓或采集状态");
  assert.ok(priceReads.length > 0, "失效链接仍读取工作区价格进度");
  priceReads.length = 0;

  await Promise.all([
    page.waitForResponse((response) =>
      response.url().endsWith("/api/v1/accounts"),
    ),
    page.getByRole("button", { name: "重新读取", exact: true }).click(),
  ]);
  await page.getByText("所选账号不可用，请重新选择。").waitFor();
  await page.waitForLoadState("networkidle");
  assert.deepEqual(collectionReads, [], "重读失效链接不得读取任何账号数据");
  assert.ok(priceReads.length > 0, "重读失效链接仍读取工作区价格进度");
  page.off("request", recordInvalidLinkRead);
  await page.unroute(activeSyncURL);
  await page.unroute(otherBatchURL);
  const scopedRead = page.waitForRequest((request) => {
    const url = new URL(request.url());
    return url.pathname === "/api/v1/overview";
  });
  await chooseAccount(secondary.alias);
  assert.deepEqual(
    new URL((await scopedRead).url()).searchParams.getAll("accountIds"),
    [secondary.id],
  );
  await page.waitForURL(origin + "/latest?tab=replay");
  await heading("备用账号 · 持仓变动").waitFor();
  await latestLink.click();
  await page.waitForURL(origin + "/latest");
  const wallet = page.getByRole("combobox", { name: "刷新钱包" });
  await wallet.click();
  await page.getByTitle("现货", { exact: true }).click();
  await wallet.press("Escape");
  await collect.click();
  await page.getByText("本次选择没有可采集的钱包。").waitFor();
  assert.deepEqual(refreshRequests, [
    { accountIds: [secondary.id], wallets: ["spot"] },
  ]);
  console.log("无效及停用账号链接阻止采集，重新选择后仅采集所选账号和钱包");

  await page.goto(origin + "/accounts");
  await shortcut(primary.alias).click();
  await positionsTab.click();
  await positionsTab.click();
  await latestLink.click();
  assert.equal(new URL(page.url()).searchParams.get("accountId"), primary.id);
  await page.goBack();
  assert.equal(await positionsTab.getAttribute("aria-current"), "page");
  await page.goForward();
  assert.equal(await holdingsTab.getAttribute("aria-current"), "page");
  await page.reload();
  await collect.and(page.locator("button:enabled")).waitFor();
  await collect.click();
  await page.getByText("本次选择没有可采集的钱包。").waitFor();
  assert.deepEqual(refreshRequests.at(-1), { accountIds: [primary.id] });
  await replayTab.click();
  await heading("主账号 · 持仓变动").waitFor();
  await back.click();
  await requireFocus(shortcut(primary.alias));

  items = [primary, secondary, unsupported];
  for (const viewport of viewports) {
    await page.setViewportSize(viewport);
    await page.goto(origin + "/accounts");
    await page
      .getByRole("button", { name: "绑定只读账号" })
      .and(page.locator("button:enabled"))
      .waitFor();
    await shortcut(primary.alias).waitFor();
    await capture(page, "formal-accounts-" + viewport.width);
    await shortcut(primary.alias).click();
    await heading("主账号 · 持仓变动").waitFor();
    await query("BTC", primary.id);
    await heading("BTC 持仓核对").waitFor();
    await capture(page, "formal-replay-" + viewport.width);
    await back.click();
    await requireFocus(shortcut(primary.alias));
  }

  const preview = await browser.newPage({ offline: true });
  const unexpectedPreviewRequests = [];
  preview.on("request", (request) => {
    if (/^https?:/.test(request.url()))
      unexpectedPreviewRequests.push(request.url());
  });
  preview.on("pageerror", (error) => pageErrors.push(error.message));
  preview.setDefaultTimeout(5000);
  const previewEntry = new URL(
    "../../ui-preview/dist/index.html",
    import.meta.url,
  ).href;
  for (const viewport of viewports) {
    await preview.setViewportSize(viewport);
    await preview.goto(previewEntry + "#/accounts");
    const link = preview.getByRole("link", { name: "持仓变动", exact: true });
    await link.waitFor();
    assert.equal(await link.count(), 1);
    await capture(preview, "preview-accounts-" + viewport.width);
    await link.focus();
    await preview.keyboard.press("Enter");
    await preview.waitForURL(previewEntry + "#/replay?accountId=0");
    await preview.getByRole("heading", { name: "BTC 持仓核对" }).waitFor();
    await preview.reload();
    await preview.getByRole("heading", { name: "BTC 持仓核对" }).waitFor();
    await capture(preview, "preview-replay-" + viewport.width);
    await preview.goBack();
    await preview.waitForURL(previewEntry + "#/accounts");
    await requireFocus(link);
    await preview.goForward();
    await preview.waitForURL(previewEntry + "#/replay?accountId=0");
    await preview.getByRole("link", { name: "返回账号管理" }).click();
    await requireFocus(link);
    await preview.goto("about:blank");
  }
  assert.deepEqual(unexpectedPreviewRequests, []);
  console.log("正式和离线四档宽度无页面横向溢出，离线无 HTTP 请求");
  assert.deepEqual(pageErrors, []);
} finally {
  releaseOldDetail();
  await browser?.close();
  await new Promise((resolve) => server.close(resolve));
}
