import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";

const origin = "http://bifrost-price-details.test";
const accountId = "00000000-0000-4000-8000-000000000003";
const targetAt = "2026-11-16T06:30:00Z";
const olderTarget = "2026-11-16T06:15:00Z";
const counts = (values = {}) => ({
  total: 0,
  succeeded: 0,
  failed: 0,
  running: 0,
  waitingRetry: 0,
  queued: 0,
  interrupted: 0,
  other: 0,
  ...values,
});
const quote = {
  priceUsd: "103.000000001",
  source: "合成长桥",
  sourceSession: "post_market",
  equityFallback: "market_closed",
  marketAt: "2026-11-16T06:10:00Z",
  collectedAt: olderTarget,
};
const detail = {
  scope: "shared",
  reason: "",
  retryReason: "",
  retryCount: null,
  nextRetryAt: null,
  previousSuccess: null,
  price: null,
  collectedAt: null,
};
const browser = await chromium.launch({
  executablePath:
    process.env.CHROME_BIN ||
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
});
try {
  const page = await browser.newPage({
    viewport: { width: 1440, height: 950 },
  });
  let scenario = "ready";
  let recovered = false;
  let delayOld;
  let releaseOld;
  let releaseHistory;
  let stalledProgress;
  let historyScenario = "delayed";
  await page.route(origin + "/**", async (route) => {
    const url = new URL(route.request().url());
    const path = url.pathname;
    if (path === "/api/v1/capabilities")
      return route.fulfill({ json: { mode: "readonly" } });
    if (path === "/api/v1/accounts") {
      return route.fulfill({
        json: [
          {
            id: accountId,
            alias: "合成策略账号",
            provider: "okx",
            providerName: "OKX",
            wallets: ["funding", "earn", "trading"],
            enabledFrom: olderTarget,
            disabledAt: null,
            features: { tradeReplay: false },
          },
        ],
      });
    }
    if (path === "/api/v1/sync/active") return route.fulfill({ json: [] });
    if (path === "/api/v1/sync/price-history") {
      const instrument = url.searchParams.get("instrument");
      assert.equal(url.searchParams.get("scope"), "shared");
      assert.equal(url.searchParams.size, 2);
      if (instrument === "crypto:BTC")
        return route.fulfill({ json: { asOf: targetAt, rows: [] } });
      assert.equal(instrument, "legacy:us_equity:MU");
      if (historyScenario === "error")
        return route.fulfill({ status: 503, json: { code: "read_failed" } });
      const delayed = historyScenario === "delayed";
      if (delayed)
        await new Promise((resolve) => {
          releaseHistory = resolve;
        });
      const rows = [
        {
          ...detail,
          instrument,
          targetAt,
          status: recovered ? "succeeded" : "failed",
          price: recovered ? { ...quote, priceUsd: "104", collectedAt: targetAt } : null,
          reason: recovered ? "" : "equity_session_no_trades",
          retryReason: "timeout",
          retryCount: 2,
          collectedAt: "2026-11-16T06:30:01Z",
        },
        {
          ...detail,
          instrument,
          targetAt: olderTarget,
          status: "succeeded",
          price: quote,
          collectedAt: quote.collectedAt,
        },
        {
          ...detail,
          instrument,
          targetAt: "2026-11-15T06:45:00Z",
          status: "succeeded",
          price: {
            ...quote,
            marketAt: "2026-11-15T06:40:00Z",
            equityFallback: "session_no_trades",
          },
          collectedAt: "2026-11-15T06:46:00Z",
        },
      ];
      await route.fulfill({ json: { asOf: targetAt, rows } }).catch((error) => {
        if (!delayed) throw error;
      });
      return;
    }
    if (path === "/api/v1/sync/progress") {
      if (scenario === "error")
        return route.fulfill({ status: 503, json: { code: "read_failed" } });
      const selected = url.searchParams.has("accountIds");
      const empty = scenario === "empty";
      const pricesOnly = url.searchParams.get("pricesOnly") === "true";
      const quantityOnly = url.searchParams.get("quantityOnly") === "true";
      const include = url.searchParams.has("includePriceDetails");
      if (
        (scenario === "quantity-error" && !pricesOnly) ||
        (scenario === "price-error" && !quantityOnly)
      ) {
        return route.fulfill({ status: 503, json: { code: "read_failed" } });
      }
      if (stalledProgress) {
        const stalled = stalledProgress;
        if (!pricesOnly && !quantityOnly) {
          if (stalled.combinedTimeout) {
            await stalled.release;
            return route.abort().catch(() => {});
          }
          return route.fulfill({ status: 503, json: { code: "read_failed" } });
        }
        const side = pricesOnly ? "prices" : "quantity";
        stalled.calls[side]++;
        if (side === stalled.side && stalled.calls[side] === 1) {
          await stalled.release;
          return route.abort().catch(() => {});
        }
      }
      if (quantityOnly) {
        assert.equal(include, false);
        assert.equal(url.searchParams.get("accountIds"), accountId);
      }
      const old = include && !selected && delayOld;
      if (old) await old;
      const shared = empty
        ? counts()
        : counts({ total: 2, failed: recovered ? 0 : 1, succeeded: recovered ? 2 : 1 });
      const details = empty
        ? []
        : [
            {
              ...detail,
              instrument: "crypto:BTC",
              status: "succeeded",
              price: {
                ...quote,
                priceUsd: "0.123456789",
                sourceSession: null,
                equityFallback: null,
              },
              collectedAt: targetAt,
            },
            {
              ...detail,
              instrument: old ? "crypto:OLD" : "legacy:us_equity:MU",
              status: recovered ? "succeeded" : "failed",
              reason: recovered ? "" : "price_source_timeout",
              price: recovered ? { ...quote, priceUsd: "104", collectedAt: targetAt } : null,
              retryCount: 2,
              previousSuccess: recovered ? null : quote,
              collectedAt: targetAt,
            },
          ];
      await route
        .fulfill({
          json: {
            quantity: {
              targetAt: pricesOnly ? null : targetAt,
              ...counts(pricesOnly ? {} : {
                total: selected ? 1 : 2,
                succeeded: selected ? 1 : 2,
              }),
            },
            prices: {
              targetAt: empty ? null : old ? olderTarget : targetAt,
              ...shared,
              shared,
              okxFallback: counts(),
              ...(include ? { details } : {}),
            },
          },
        })
        .catch((error) => {
          if (!old) throw error;
        });
      return;
    }
    if (path === "/latest" || path.startsWith("/assets/")) {
      return route.fulfill({
        path: fileURLToPath(
          new URL(
            "../dist" + (path === "/latest" ? "/index.html" : path),
            import.meta.url,
          ),
        ),
        contentType:
          path === "/latest"
            ? "text/html"
            : path.endsWith(".js")
              ? "text/javascript"
              : "text/css",
      });
    }
    return route.fulfill({ status: 404 });
  });
  async function verifyList() {
    const panel = page.getByRole("region", { name: "价格明细" });
    const mu = panel.getByRole("article", { name: "MU · 共享行情" });
    await mu.getByText("行情请求超时").waitFor();
    assert.equal(await panel.getByRole("article").count(), 2);
    await mu.getByText("103.000000001", { exact: true }).waitFor();
    await mu.getByText("盘后", { exact: true }).waitFor();
    await mu.getByText("最近成功（参考）", { exact: true }).waitFor();
    await mu.getByText("休市沿用", { exact: true }).waitFor({ timeout: 5000 });
    assert.equal(await mu.getByText("—", { exact: true }).count(), 4);
    await mu.getByText("已重试 2 次").waitFor();
    const filter = panel.getByRole("checkbox", { name: "仅显示异常" });
    await filter.check();
    assert.equal(await panel.getByRole("article").count(), 1);
    await filter.uncheck();
    await panel.getByText("0.123456789", { exact: true }).waitFor();
    assert.equal(
      await panel.getByText("最近成功（参考）", { exact: true }).count(),
      1,
    );
    return panel;
  }

  delayOld = new Promise((resolve) => {
    releaseOld = resolve;
  });
  await page.goto(origin + "/latest");
  const navigation = page.getByRole("navigation", { name: "最新采集视图" });
  await navigation.getByRole("link", { name: "持仓明细" }).waitFor();
  assert.deepEqual(
    (await navigation.getByRole("link").allTextContents()).slice(0, 2),
    ["持仓明细", "价格明细"],
  );
  const requested = page.waitForRequest((req) =>
    req.url().includes("includePriceDetails=true"),
  );
  await navigation.getByRole("link", { name: "价格明细" }).click();
  await requested;
  const account = page.getByRole("combobox", { name: "账号范围" });
  await account.click();
  await page.getByText("合成策略账号 · OKX", { exact: true }).click();
  const panel = await verifyList();
  const round = page.getByRole("group", { name: "价格 · 整个工作区" });
  assert.equal(
    await panel.locator("header time").getAttribute("datetime"),
    targetAt,
  );
  assert.equal(await round.locator("time").getAttribute("datetime"), targetAt);
  releaseOld();
  delayOld = undefined;
  await page.waitForLoadState("networkidle");
  assert.equal(await panel.getByText("OLD", { exact: true }).count(), 0);
  assert.equal(await round.locator("time").getAttribute("datetime"), targetAt);
  const setAmountsHidden = (browserPage, hidden) =>
    browserPage.evaluate((value) => {
      localStorage.setItem("bifrost.amountsHidden", String(value));
      window.dispatchEvent(new Event("bifrost:amount-visibility"));
    }, hidden);
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 });
    await setAmountsHidden(page, true);
    await panel.getByText("103.000000001", { exact: true }).waitFor();
    assert.equal(
      await page.evaluate(
        () => document.documentElement.scrollWidth - innerWidth,
      ),
      0,
    );
    await setAmountsHidden(page, false);
  }
  const muHistory = panel
    .getByRole("article", { name: "MU · 共享行情" })
    .getByRole("button", { name: "最近 24 小时采集记录" });
  const btcHistory = panel
    .getByRole("article", { name: "BTC · 共享行情" })
    .getByRole("button", { name: "最近 24 小时采集记录" });
  await muHistory.click({ timeout: 5000 });
  await panel.getByText("正在读取采集记录…").waitFor();
  await btcHistory.click();
  const history = panel.getByRole("region", { name: "最近 24 小时采集记录" });
  await history.getByText("最近 24 小时暂无采集记录").waitFor();
  releaseHistory();
  await page.waitForLoadState("networkidle");
  assert.equal(await history.getByText("103.000000001").count(), 0);
  assert.equal(await muHistory.getAttribute("aria-expanded"), "false");
  assert.equal(await btcHistory.getAttribute("aria-expanded"), "true");
  historyScenario = "error";
  await muHistory.click();
  await history.getByRole("alert").getByText("采集记录读取失败").waitFor();
  await muHistory.click();
  assert.equal(await history.count(), 0);
  historyScenario = "ready";
  await muHistory.click();
  await history.getByText("已重试 2 次").waitFor();
  const records = history.getByRole("listitem");
  assert.equal(await records.count(), 3);
  await records
    .nth(0)
    .getByText("本时段尚无成交", { exact: true })
    .waitFor({ timeout: 5000 });
  await records.nth(1).getByText("103.000000001", { exact: true }).waitFor();
  await records.nth(2).getByText("103.000000001", { exact: true }).waitFor();
  await records.nth(1).getByText("休市沿用", { exact: true }).waitFor();
  await records
    .nth(2)
    .getByText("本时段无成交，沿用前价", { exact: true })
    .waitFor();
  assert.deepEqual(
    await records
      .nth(1)
      .locator("time")
      .evaluateAll((nodes) => nodes.map((node) => node.dateTime)),
    [olderTarget, quote.marketAt, quote.collectedAt],
  );
  await setAmountsHidden(page, true);
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 });
    assert.equal(
      await history.getByText("103.000000001", { exact: true }).count(),
      2,
    );
    assert.equal(
      await page.evaluate(
        () => document.documentElement.scrollWidth - innerWidth,
      ),
      0,
    );
  }
  await setAmountsHidden(page, false);
  recovered = true;
  await panel
    .getByRole("article", { name: "MU · 共享行情" })
    .locator(":scope > dl")
    .getByText("104", { exact: true }).waitFor({ timeout: 8000 });
  await records.first().getByText("104", { exact: true }).waitFor({ timeout: 5000 });
  assert.equal(await muHistory.getAttribute("aria-expanded"), "true");

  const reread = page.getByRole("button", { name: "重新读取", exact: true });
  await Promise.all([
    page.waitForResponse((response) => response.url().includes("/sync/price-history?"), { timeout: 5000 }),
    reread.click(),
  ]);
  await records.first().getByText("104", { exact: true }).waitFor();
  await muHistory.click();
  const quantity = page.getByRole("group", { name: "数量 · 所选账号" });
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 });
    scenario = "quantity-error";
    await reread.click();
    await quantity.getByText("读取失败", { exact: true }).waitFor({ timeout: 5000 });
    await round.getByText("成功 2", { exact: true }).waitFor({ timeout: 5000 });
    await panel.getByRole("article", { name: "MU · 共享行情" })
      .getByText("104", { exact: true }).waitFor({ timeout: 5000 });
    scenario = "price-error";
    await reread.click();
    await panel.getByText("价格明细读取失败", { exact: true }).waitFor({ timeout: 5000 });
    await quantity.getByText("成功 1", { exact: true }).waitFor({ timeout: 5000 });
  }
  for (const [side, combinedTimeout] of [
    ["quantity", true],
    ["prices", true],
    ["quantity", false],
    ["prices", false],
  ]) {
    const calls = { quantity: 0, prices: 0 };
    const fast = side === "quantity" ? "prices" : "quantity";
    const ready =
      fast === "prices"
        ? panel.getByRole("article", { name: "MU · 共享行情" }).getByText("104", { exact: true })
        : quantity.getByText("成功 1", { exact: true });
    const hung = page.waitForEvent("requestfailed", {
      predicate: (request) => request.url().includes(side === "prices" ? "pricesOnly=true" : "quantityOnly=true"),
      timeout: combinedTimeout ? 13000 : 8000,
    });
    hung.catch(() => {});
    let release;
    stalledProgress = {
      side,
      combinedTimeout,
      calls,
      release: new Promise((resolve) => { release = resolve; }),
    };
    scenario = "ready";
    try {
      await page.goto(origin + "/latest?tab=prices&accountId=" + accountId);
      await ready.waitFor({ timeout: combinedTimeout ? 7500 : 2500 });
      assert.equal(calls[side], 1);
      await page.waitForFunction(() => document.readyState === "complete");
      await hung;
      assert.ok(calls[fast] >= 2, "the responsive side should poll during the stall");
      await page.waitForResponse(
        (response) => response.url().includes(side === "prices" ? "pricesOnly=true" : "quantityOnly=true") && response.ok(),
        { timeout: 5000 },
      );
      assert.equal(calls[side], 2);
    } finally {
      release();
      stalledProgress = undefined;
    }
  }
  scenario = "error";
  await reread.click();
  await panel.getByText("价格明细读取失败", { exact: true }).waitFor();
  scenario = "empty";
  await reread.click();
  await panel.getByText("暂无价格采集任务", { exact: true }).waitFor();

  scenario = "ready";
  const invalidAccount = "ffffffff-ffff-4fff-8fff-ffffffffffff";
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 });
    const reads = [];
    const recordRead = (request) => {
      const url = new URL(request.url());
      if (/^\/api\/v1\/(overview|holdings|positions|sync\/[^/]+)$/.test(url.pathname)) {
        reads.push(url);
      }
    };
    page.on("request", recordRead);
    for (const tab of ["", "holdings", "prices"]) {
      reads.length = 0;
      const params = new URLSearchParams({ accountId: invalidAccount });
      if (tab) params.set("tab", tab);
      await page.goto(origin + "/latest?" + params);
      await page
        .getByRole("group", { name: "数量 · 所选账号" })
        .getByText("所选账号不可用", { exact: true })
        .waitFor({ timeout: 5000 });
      await round.getByText("成功 2", { exact: true }).waitFor({ timeout: 5000 });
      if (tab === "prices") {
        await panel.getByRole("article", { name: "MU · 共享行情" })
          .getByText("104", { exact: true })
          .waitFor({ timeout: 5000 });
      }
      assert.equal(await round.locator("time").getAttribute("datetime"), targetAt);
      assert.ok(reads.length > 0);
      for (const url of reads) {
        assert.equal(url.pathname, "/api/v1/sync/progress");
        assert.deepEqual([...url.searchParams], [
          ["pricesOnly", "true"],
          ...(tab === "prices" ? [["includePriceDetails", "true"]] : []),
        ]);
      }
    }
    page.off("request", recordRead);
  }

  const preview = await browser.newPage({ offline: true });
  await preview.goto(
    new URL("../../ui-preview/dist/index.html#/holdings", import.meta.url).href,
  );
  const previewNav = preview.getByRole("navigation", { name: "最新采集视图" });
  await previewNav.getByRole("link", { name: "价格明细" }).click();
  const previewPanel = preview.getByRole("region", { name: "价格明细" });
  for (const width of [1440, 390]) {
    await preview.setViewportSize({ width, height: 900 });
    assert.equal(await previewPanel.getByRole("article").count(), 4);
    await preview.getByLabel("账号范围", { exact: true }).selectOption("0");
    assert.equal(await previewPanel.getByRole("article").count(), 4);
    await previewPanel.getByRole("checkbox", { name: "仅显示异常" }).check();
    assert.equal(await previewPanel.getByRole("article").count(), 2);
    await previewPanel.getByRole("checkbox", { name: "仅显示异常" }).uncheck();
    assert.equal(
      await preview.evaluate(
        () => document.documentElement.scrollWidth - innerWidth,
      ),
      0,
    );
  }
  const previewMu = previewPanel.getByRole("article", {
    name: "MU · 共享行情",
  });
  await previewMu.getByText("休市沿用", { exact: true }).waitFor();
  for (const width of [1440, 390]) {
    await preview.setViewportSize({ width, height: 900 });
    const button = previewMu.getByRole("button", {
      name: "最近 24 小时采集记录",
    });
    await button.click();
    const previewHistory = previewMu.getByRole("region", {
      name: "最近 24 小时采集记录",
    });
    await previewHistory
      .getByText("示例长桥", { exact: true })
      .first()
      .waitFor();
    assert.equal(
      await preview.evaluate(
        () => document.documentElement.scrollWidth - innerWidth,
      ),
      0,
    );
    await button.click();
    assert.equal(await previewHistory.count(), 0);
  }
  console.log("正式 mock 和离线价格明细与历史通过（1440 / 390 px）");
} finally {
  await browser.close();
}
