import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";

const origin = "http://bifrost.test";
const batchId = "00000000-0000-4000-8000-000000000001";
const accountId = "00000000-0000-4000-8000-000000000002";
const okxId = "00000000-0000-4000-8000-000000000003";
const disabledId = "00000000-0000-4000-8000-000000000004";
const refreshBatch = "00000000-0000-4000-8000-000000000005";
const emptyAccountId = "00000000-0000-4000-8000-000000000006";
const manualSuccessBatch = "00000000-0000-4000-8000-000000000007";
const observedAt = "2026-11-16T06:30:00Z";
const complete = { quality: "complete", reasons: [] };
const group = (value, share, coverage = complete, subtotal = value) => ({
  valueUsd: value,
  pricedSubtotalUsd: subtotal,
  share,
  coverage,
});

const accounts = [
  {
    id: accountId,
    alias: "合成主账号",
    provider: "binance",
    providerName: "币安",
    wallets: ["spot", "funding", "earn", "usdm"],
  },
  {
    id: okxId,
    alias: "合成策略账号",
    provider: "okx",
    providerName: "OKX",
    wallets: ["funding", "earn", "trading"],
  },
  {
    id: emptyAccountId,
    alias: "合成空仓账号",
    provider: "binance",
    providerName: "币安",
    wallets: ["spot", "funding", "earn", "usdm"],
  },
  {
    id: disabledId,
    alias: "合成停用账号",
    provider: "binance",
    providerName: "币安",
    wallets: ["spot", "funding"],
  },
];
const successfulStatuses = accounts
  .filter(({ id }) => id !== disabledId)
  .flatMap(({ id, wallets }) =>
    wallets.map((wallet) => ({
      batchId,
      accountId: id,
      wallet,
      state: "succeeded",
      lastSuccessAt: observedAt,
      reason: null,
      retryCount: 0,
    })),
  );
const missingStock = { quality: "partial", reasons: ["EQ_MU 2 股缺价"] };
const notObserved = { quality: "partial", reasons: ["trading 未观察"] };
const wallet = (wallet, value, share, coverage, subtotal) => ({
  wallet,
  ...group(value, share, coverage, subtotal),
});
const category = (assetClass, value, share, coverage, subtotal) => ({
  assetClass,
  ...group(value, share, coverage, subtotal),
});
const base = { accountId, wallet: "funding", observedAt, coverage: complete };
const cash = {
  ...base,
  itemKey: "USDT",
  asset: "USDT",
  assetClass: "other",
  quantity: "804",
  valueUsd: "800",
};
const stock = {
  ...base,
  itemKey: "EQ_MU",
  asset: "EQ_MU",
  underlyingSymbol: "MU",
  assetClass: "us_equity",
  quantityUnit: "shares",
  quantity: "2",
  valueUsd: "200",
  market: "XNAS",
  instrumentId: "MU",
  priceLocal: "100.00",
  quoteCurrency: "USD",
  usdExchangeRate: "1",
  fxSource: "USD",
  fxPricedAt: observedAt,
  price: {
    source: "合成常规收盘价",
    pricedAt: observedAt,
    priceUsd: "100.00",
    path: "MU/USD",
    verifiedClose: true,
  },
  components: { free: "2", product: "equity" },
};
const staleWallets = [
  {
    accountId: okxId,
    wallet: "trading",
    batchId: refreshBatch,
    observedAt: "2026-11-15T06:30:00Z",
    valueUsd: "123.45",
    reason: "本批钱包采集失败",
    items: [
      {
        itemKey: "USDT",
        asset: "USDT",
        assetClass: "other",
        quantity: "125.55",
        valueUsd: "123.45",
      },
    ],
    positions: [],
  },
];

const browser = await chromium.launch({
  headless: true,
  executablePath:
    process.env.CHROME_BIN ||
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
});

try {
  const page = await browser.newPage({
    viewport: { width: 1440, height: 1000 },
  });
  page.setDefaultTimeout(5500);
  const pageErrors = [];
  page.on("pageerror", (error) => pageErrors.push(error.message));
  let mode = "synthetic";
  let valuation = "complete";
  const pagination = [];
  let changeHoldingRows = true;
  let pollingPhase = "";
  let historicalRetry = false;
  let delaySelection;
  let priceProgressState = "waiting";
  const olderPriceTarget = "2026-11-16T06:15:00Z";
  const counters = (values = {}) => ({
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
  let readProblem;
  let diagnosticsPhase = "rate_limited";
  const diagnosis = {
    state: "succeeded",
    reason: "",
    lastExecutedAt: observedAt,
    lastSuccessAt: observedAt,
    durationMs: 21,
    consecutiveFailures: 0,
    retryCount: 0,
    nextRetryAt: null,
  };
  const queries = [];
  const posts = [];
  const screenshots = process.env.BIFROST_COLLECTION_SCREENSHOTS;
  if (screenshots) await mkdir(screenshots, { recursive: true });
  async function capture(name) {
    if (!screenshots) return;
    await page.mouse.move(0, 0);
    await page.evaluate(async () => {
      window.scrollTo(0, 0);
      await document.fonts.ready;
      await new Promise((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(resolve)),
      );
    });
    await page.screenshot({
      path: `${screenshots}/${name}.png`,
      fullPage: true,
      animations: "disabled",
      style: ".bf-topbar { position: static !important; }",
    });
  }
  const syncRow = {
    batchId: refreshBatch,
    accountId: accountId,
    wallet: "spot",
    state: "running",
    reason: null,
    lastSuccessAt: null,
  };
  await page.route(origin + "/**", async (route) => {
    const url = new URL(route.request().url());
    const path = url.pathname;
    if (path.startsWith("/api/v1/")) queries.push(path + url.search);
    switch (path) {
      case "/api/v1/capabilities":
        return route.fulfill({ json: { mode } });
      case "/api/v1/sync/progress": {
        const selected = url.searchParams.getAll("accountIds");
        const late = Boolean(delaySelection && selected.includes(okxId));
        if (late) await delaySelection;
        const count = selected.includes(okxId) ? 3 : selected.length ? 4 : 11;
        if (priceProgressState === "error") {
          return route.fulfill({ status: 503, json: { code: "read_failed" } });
        }
        const empty = priceProgressState === "empty";
        const shared = empty
          ? counters()
          : counters({ total: 2, succeeded: 1, waitingRetry: 1 });
        return route.fulfill({
          json: {
            quantity: {
              targetAt: observedAt,
              ...counters({ total: count, succeeded: count }),
            },
            prices: {
              targetAt: empty
                ? null
                : late
                  ? "2026-11-16T06:00:00Z"
                  : olderPriceTarget,
              ...shared,
              shared,
              okxFallback: counters(),
            },
          },
        });
      }
      case "/api/v1/sync/diagnostics": {
        const recovered = diagnosticsPhase === "succeeded";
        return route.fulfill({
          json: {
            wallets: [
              {
                ...diagnosis,
                batchId,
                accountId,
                wallet: "spot",
                requestPhase: null,
              },
            ],
            prices: [],
            requests: [
              {
                ...diagnosis,
                exchange: "binance",
                route: "/api/v3/klines",
                accountId: "",
                state: diagnosticsPhase,
                lastSuccessAt: recovered ? observedAt : null,
                reason: recovered
                  ? ""
                  : diagnosticsPhase === "rate_limited"
                    ? "rate_limited"
                    : "circuit_open",
                lastFailureReason: "rate_limited",
                nextRetryAt:
                  recovered || diagnosticsPhase === "probing"
                    ? null
                    : observedAt,
                consecutiveFailures:
                  diagnosticsPhase === "circuit_open" ? 5 : 0,
              },
            ],
            closingBackfill: {
              ...diagnosis,
              state: recovered ? "complete" : "pending",
              startedAt: observedAt,
              finishedAt: observedAt,
              targetAt: observedAt,
              pending: recovered ? 0 : 2,
              filled: recovered ? 2 : 0,
              reason: recovered ? "" : "closing_prices_unavailable",
              request: {
                requestPhase: null,
                retryReason: null,
                retryCount: 0,
                nextRetryAt: null,
              },
            },
            closingFailures: [
              {
                instrument: "crypto:BTC",
                scope: "shared",
                origin: "live",
                targetAt: observedAt,
                attemptedAt: observedAt,
                reason: "no_eligible_market_quote",
                recoveredAt: recovered ? observedAt : null,
              },
            ],
          },
        });
      }
      case "/api/v1/accounts":
        return route.fulfill({
          json: accounts.map((account) => ({
            ...account,
            enabledFrom: "2026-10-01T00:00:00Z",
            disabledAt:
              account.id === disabledId ? "2026-11-15T00:00:00Z" : null,
            features: {
              tradeReplay:
                mode === "readonly" && account.provider === "binance",
            },
          })),
        });
      case "/api/v1/overview": {
        assert.equal(url.searchParams.get("basis"), "latest");
        if (readProblem) {
          const { status, code, once } = readProblem;
          if (once) readProblem = undefined;
          return route.fulfill({ status, json: { code } });
        }
        const selected = url.searchParams.getAll("accountIds");
        if (delaySelection && selected.includes(okxId)) {
          await delaySelection;
          return route.fulfill({ status: 503, json: { code: "unavailable" } });
        }
        const partial = valuation === "missing";
        const netEquity = valuation === "okx";
        const total = partial ? null : netEquity ? "1050" : "1000";
        const share = (normal, net) =>
          partial ? null : netEquity ? net : normal;
        const coverage = partial
          ? {
              quality: "partial",
              reasons: [
                accountId + " funding EQ_MU 2 股缺价",
                okxId + " trading 未观察",
                disabledId + " 本批未采集",
                disabledId + " 本批未采集",
              ],
            }
          : complete;
        const funding = partial
          ? wallet("funding", null, null, missingStock, "800")
          : wallet("funding", "1000", share("1", "0.9523809523809524"));
        const earn = wallet("earn", "0", partial ? null : "0");
        const trading = partial
          ? wallet("trading", null, null, notObserved)
          : wallet(
              "trading",
              netEquity ? "50" : "0",
              share("0", "0.0476190476190476"),
            );
        return route.fulfill({
          json: {
            totalUsd: total,
            pricedSubtotalUsd: total ?? "800",
            batchId,
            asOf: observedAt,
            observedAt,
            coverage,
            allocation: [earn, trading, funding],
            assetClassAllocation: [
              category(
                "other",
                netEquity ? "850" : "800",
                share("0.8", "0.8095238095238095"),
              ),
              partial
                ? category("us_equity", null, null, missingStock)
                : category(
                    "us_equity",
                    "200",
                    share("0.2", "0.1904761904761905"),
                  ),
            ].reverse(),
            accountRows: [
              { accountId, provider: "binance", wallets: [funding, earn] },
              { accountId: okxId, provider: "okx", wallets: [trading] },
            ],
            staleWallets: partial ? staleWallets : [],
          },
        });
      }
      case "/api/v1/holdings": {
        assert.equal(url.searchParams.get("batchId"), batchId);
        if (changeHoldingRows) {
          const cursor = url.searchParams.get("cursor");
          pagination.push(cursor);
          if (pagination.length === 1) {
            return route.fulfill({
              json: {
                items: [{ ...cash, itemKey: "superseded", asset: "STALE-PAGE" }],
                nextCursor: "old-row-set",
              },
            });
          }
          if (cursor === "old-row-set") {
            return route.fulfill({
              status: 409,
              json: { code: "holding_rows_changed" },
            });
          }
          changeHoldingRows = false;
        }
        const items = [
          cash,
          valuation === "missing"
            ? {
                ...stock,
                valueUsd: null,
                price: null,
                priceLocal: null,
                usdExchangeRate: null,
                coverage: missingStock,
              }
            : stock,
        ];
        if (valuation === "okx")
          items.push({
            ...base,
            accountId: okxId,
            provider: "okx",
            wallet: "trading",
            itemKey: "net-usdt",
            asset: "USDT",
            assetClass: "other",
            quantity: "50.02",
            valueUsd: "50",
            components: { eq: "50.02", cashBal: "48", upl: "2.02" },
          });
        return route.fulfill({ json: { items, nextCursor: null } });
      }
      case "/api/v1/positions":
        assert.equal(url.searchParams.get("batchId"), batchId);
        return route.fulfill({
          json: { items: [], nextCursor: null, positionCoverage: [] },
        });
      case "/api/v1/display-precision":
        return route.fulfill({
          json: {
            cashDigits: { USD: 2 },
            holdingQuotePreference: ["USDT"],
            markets: {},
          },
        });
      case "/api/v1/refresh":
        assert.equal(route.request().method(), "POST");
        posts.push(route.request().postDataJSON());
        pollingPhase = posts.length === 1 ? "queued" : "waiting";
        return route.fulfill({
          status: 202,
          json: [
            {
              batchId: posts.length >= 3 ? manualSuccessBatch : refreshBatch,
              accountId: posts.at(-1).accountIds[0],
              wallet: posts.at(-1).wallets[0],
              state: posts.length === 2 ? "already_running" : "started",
            },
          ],
        });
      case "/api/v1/sync/" + batchId:
        return route.fulfill({
          json: successfulStatuses.map((row) =>
            historicalRetry &&
            row.accountId === accountId &&
            row.wallet === "usdm"
              ? {
                  ...row,
                  retryCount: 1,
                  retryReason: "timeout",
                  retryStage: "futures_positions",
                  positionReason: "合成仓位诊断",
                }
              : row,
          ),
        });
      case "/api/v1/sync/" + manualSuccessBatch:
        return route.fulfill({
          json: [
            {
              ...syncRow,
              batchId: manualSuccessBatch,
              accountId: posts.at(-1).accountIds[0],
              wallet: posts.at(-1).wallets[0],
              state: "succeeded",
              lastSuccessAt: observedAt,
            },
          ],
        });
      case "/api/v1/sync/active":
        return route.fulfill({ json: [] });
      case "/api/v1/sync/" + refreshBatch: {
        const row =
          pollingPhase === "done"
            ? { ...syncRow, state: "failed", reason: "permission_denied" }
            : pollingPhase === "waiting"
              ? {
                  ...syncRow,
                  requestPhase: "waiting",
                  retryCount: 1,
                  retryReason: "timeout",
                  retryStage: "spot_balance",
                  nextRetryAt: observedAt,
                }
              : { ...syncRow, requestPhase: pollingPhase };
        return route.fulfill({ json: [row] });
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
  const nav = page.getByRole("navigation", { name: "最新采集视图" });
  const holdings = nav.getByRole("link", { name: "持仓明细" });
  const positions = nav.getByRole("link", { name: "合约仓位" });
  const replay = nav.getByRole("link", { name: "交易重放" });
  const summary = page.getByRole("region", { name: "本批资产" });
  await summary.waitFor().catch(async (error) => {
    console.error(queries, await page.locator("body").innerText());
    throw error;
  });
  assert.deepEqual(pagination, [null, "old-row-set", null]);
  assert.equal(await page.getByText("STALE-PAGE", { exact: true }).count(), 0);
  const details = summary.locator(".collection-valuation-details");
  const toggle = details.locator(":scope > summary");
  assert.match(await toggle.innerText(), /2 个账号 · 3 \/ 3 项估值完整/);
  assert.equal(await details.evaluate((el) => el.open), false);
  await toggle.press("Enter");
  await details.getByText("已有本批观察").waitFor();
  await toggle.press("Enter");
  assert.equal(await details.evaluate((el) => el.open), false);
  assert.equal(await holdings.getAttribute("aria-current"), "page");
  assert.equal(await replay.count(), 0);

  const overviewCalls = () =>
    queries.filter((path) => path.startsWith("/api/v1/overview?")).length;
  const before = overviewCalls();
  await positions.press("Enter");
  await page.waitForURL("**/latest?tab=positions");
  await page.getByRole("heading", { name: "合约仓位" }).waitFor();
  assert.equal(await positions.getAttribute("aria-current"), "page");
  assert.equal(
    await positions.evaluate((link) => document.activeElement === link),
    true,
  );
  assert.equal(await summary.count(), 0);
  await page.goBack();
  await summary.waitFor();
  assert.equal(overviewCalls(), before);
  await page.goForward();
  await page.reload();
  await page.getByRole("heading", { name: "合约仓位" }).waitFor();
  assert.equal(await positions.getAttribute("aria-current"), "page");

  await page.goto(origin + "/latest?tab=replay");
  await summary.waitFor();
  assert.equal(await replay.count(), 0);

  const collection = page.getByRole("region", { name: "采集范围" });
  const read = collection.getByRole("button", { name: "重新读取" });
  const collect = collection.getByRole("button", { name: "立即采集" });
  const total = summary.locator('dt:text-is("组合总额（USD）") + dd');
  const subtotal = summary.locator('dt:text-is("已估值小计（USD）") + dd');
  const table = page.getByRole("region", { name: "同批持仓明细" });
  const expectText = async (locator, text) =>
    locator.filter({ hasText: text }).waitFor();
  await expectText(total, /^1,000\.00$/);
  await expectText(subtotal, /^1,000\.00$/);
  assert.equal(await table.getByRole("row").count(), 3);
  const funding = page.getByRole("region", { name: "按钱包明细" });
  await funding.getByText("交易账户净权益", { exact: true }).waitFor();
  await funding.getByText("已确认 0.00", { exact: true }).first().waitFor();
  mode = "readonly";
  await page.goto(origin + "/latest");
  await replay.waitFor();
  await expectText(total, /^1,000\.00$/);
  const roundProgress = page.getByRole("region", { name: "数量与价格进度" });
  const priceRound = roundProgress.getByRole("group", {
    name: "价格 · 整个工作区",
  });
  await roundProgress.getByText("成功 11", { exact: true }).waitFor();
  await priceRound.getByText("等待重试 1", { exact: true }).waitFor();
  assert.equal(
    await priceRound.locator("time").getAttribute("datetime"),
    olderPriceTarget,
  );
  assert.equal(
    await roundProgress.locator("time").first().getAttribute("datetime"),
    observedAt,
  );
  assert.equal(
    await page.locator(".collection-diagnostics").evaluate((node) => node.open),
    false,
  );
  const progress = collection.getByRole("region", { name: "采集进度" });
  const progressSummary = collection.locator("summary").filter({
    hasText: "11 项采集成功",
  });
  await progressSummary.waitFor();
  assert.equal(await progress.isVisible(), false);
  assert(
    (await total.boundingBox()).y < 768,
    "The total must be above the fold",
  );
  await collect.press("Tab");
  assert(
    await progressSummary.evaluate((element) =>
      element.matches(":focus-visible"),
    ),
  );
  await page.keyboard.press("Enter");
  await progress.waitFor();
  assert.equal(
    await progress.getByRole("cell", { name: "采集成功" }).count(),
    11,
  );
  assert(
    await progressSummary.evaluate((element) =>
      element.contains(document.activeElement),
    ),
  );
  await progressSummary.press("Space");
  await progress.waitFor({ state: "hidden" });

  const securityLink = page.getByRole("link", { name: "登录安全" });
  await progressSummary.click();
  await progress.waitFor();
  await securityLink.click();
  await page.waitForURL("**/security");
  await page.goBack();
  await progressSummary.waitFor();
  assert.equal(await progress.isVisible(), false);

  await securityLink.click();
  await page.waitForURL("**/security");
  historicalRetry = true;
  await page.goBack();
  await progress.getByText("请求超时 · 合约仓位", { exact: true }).waitFor();
  await progress.getByText("合成仓位诊断", { exact: true }).waitFor();
  assert.equal(await progressSummary.count(), 0);
  historicalRetry = false;
  await read.click();
  await progressSummary.waitFor();

  for (const [width, height] of [
    [1440, 1000],
    [1280, 960],
    [768, 1024],
    [390, 844],
  ]) {
    await page.setViewportSize({ width, height });
    await page.evaluate(() => document.fonts.ready);
    assert.equal(
      await page.evaluate(() => document.documentElement.scrollWidth),
      width,
    );
    await capture("holdings-" + width);
    const walletFilter = page.getByRole("combobox", { name: "持仓钱包" });
    if (await walletFilter.evaluate((el) => getComputedStyle(el).appearance === "base-select")) {
      await walletFilter.evaluate((el) => el.scrollIntoView({ block: "center" }));
      await walletFilter.click();
      const selected = walletFilter.locator("option:checked");
      await selected.waitFor();
      assert.equal(
        await selected.evaluate((el) => getComputedStyle(el).backgroundColor),
        "rgb(237, 243, 255)",
      );
      for (const option of await walletFilter.locator("option").all()) {
        const box = await option.boundingBox();
        assert.ok(box && box.x >= 0 && box.x + box.width <= width);
      }
      if (screenshots) {
        await page.screenshot({ path: `${screenshots}/wallet-filter-${width}.png` });
      }
      await page.keyboard.press("Escape");
      await selected.waitFor({ state: "hidden" });
      assert.equal(await walletFilter.inputValue(), "");
    }
  }
  await page.getByRole("combobox", { name: "持仓类别" }).press("Tab");
  assert.equal(
    await table.evaluate(
      (element) =>
        document.activeElement === element &&
        element.scrollWidth > element.clientWidth,
    ),
    true,
  );
  await table.press("End");
  await table.evaluate((element) => {
    element.scrollLeft = element.scrollWidth;
  });
  assert(await table.evaluate((element) => element.scrollLeft > 0));

  const legend = page.getByRole("list", { name: "分组占比" });
  await legend.getByText("100.0%", { exact: true }).waitFor();
  await legend.getByText("0.0%", { exact: true }).first().waitFor();
  await page.getByRole("button", { name: "按资产类别" }).click();
  const categoryPanel = page.getByRole("region", { name: "按类别明细" });
  await categoryPanel.getByText("美股", { exact: true }).waitFor();
  await categoryPanel.getByText("200.00", { exact: true }).waitFor();
  await table.getByRole("cell", { name: "2 股", exact: true }).waitFor();
  await page
    .getByRole("combobox", { name: "持仓类别" })
    .selectOption("us_equity");
  assert.equal(await table.getByRole("row").count(), 2);
  await page.getByRole("combobox", { name: "持仓钱包" }).selectOption("earn");
  await table.getByText("已确认空仓", { exact: true }).waitFor();
  await page
    .getByRole("combobox", { name: "持仓钱包" })
    .selectOption("funding");
  const expand = () =>
    table.getByRole("button", { name: "展开 MU · XNAS 持仓", exact: true });
  await expand().press("Enter");
  const collapse = table.getByRole("button", {
    name: "收起 MU · XNAS 持仓",
    exact: true,
  });
  assert.equal(await collapse.getAttribute("aria-expanded"), "true");
  await table.getByText("2026-11-16 14:30:00", { exact: true }).waitFor();
  await table.getByText(/100\.00 USD · 合成常规收盘价/).waitFor();
  await table.getByText("美元汇率", { exact: true }).waitFor();
  await table.getByText(/free: 2/).waitFor();
  await capture("holdings-evidence-390");
  valuation = "okx";
  await read.click();
  await expectText(total, /^1,050\.00$/);
  await legend.getByText("81.0%", { exact: true }).waitFor();
  const shares = () => legend.locator("li > span:last-child").allTextContents();
  assert.deepEqual(await shares(), ["81.0%", "19.0%"]);
  await page.getByRole("button", { name: "按钱包", exact: true }).click();
  await legend.getByText("95.2%", { exact: true }).waitFor();
  assert.deepEqual(await shares(), ["95.2%", "4.8%", "0.0%"]);
  await page.getByRole("button", { name: "按资产类别" }).click();
  assert.equal(
    await page.getByRole("combobox", { name: "持仓钱包" }).inputValue(),
    "funding",
  );
  assert.equal(
    await page.getByRole("combobox", { name: "持仓类别" }).inputValue(),
    "us_equity",
  );
  await page
    .getByRole("combobox", { name: "持仓钱包" })
    .selectOption("trading");
  await page.getByRole("combobox", { name: "持仓类别" }).selectOption("");
  const netRow = table.getByRole("row").filter({ hasText: "交易账户净权益" });
  await netRow.getByRole("cell", { name: "50.00", exact: true }).waitFor();
  await netRow
    .getByRole("button", { name: "展开 USDT 持仓", exact: true })
    .press("Enter");
  await table.getByText(/cashBal: 48/).waitFor();
  await page
    .getByRole("combobox", { name: "持仓钱包" })
    .selectOption("funding");
  await page
    .getByRole("combobox", { name: "持仓类别" })
    .selectOption("us_equity");
  await expand().waitFor();

  valuation = "missing";
  await read.click();
  await expectText(total, /^—$/);
  await expectText(subtotal, /^800\.00$/);
  assert.equal(await legend.getByText("—", { exact: true }).count(), 2);
  assert.equal(posts.length, 0, "Rereading must not start collection");
  await table.getByRole("cell", { name: "2 股", exact: true }).waitFor();
  const stale = page.getByRole("region", { name: "旧观察明细" });
  await stale.getByText("123.45", { exact: true }).waitFor();
  assert.equal(await page.getByText(/合成停用账号 本批未采集/).count(), 1);
  await page.getByText("本批完整总额未知，完整权益占比留空。").waitFor();
  assert.equal(await details.evaluate((el) => el.open), true);
  assert.match(await toggle.innerText(), /3 个账号 · 1 个本批未采集/);
  await toggle.click();
  await summary.getByText(/合成停用账号 本批未采集/).waitFor();
  await toggle.click();
  await capture("holdings-missing-390");

  await page.evaluate(() =>
    localStorage.setItem("bifrost.amountsHidden", "true"),
  );
  await page.reload();
  await expectText(subtotal, /^\*{4}$/);
  await stale.getByText(/USDT \*{4} · \*{4} USD/).waitFor();
  assert(!(await stale.innerText()).match(/123\.45|125\.55/));
  await expand().press("Enter");
  await table.getByText(/free: \*{4}/).waitFor();
  assert.equal(
    await table.getByRole("cell", { name: "2 股", exact: true }).count(),
    0,
  );
  await page.evaluate(() => localStorage.removeItem("bifrost.amountsHidden"));
  await page.reload();
  await expectText(subtotal, /^800\.00$/);

  readProblem = { status: 409, code: "batch_running", once: true };
  await read.click();
  await page.getByText("正在采集，结束后自动读取…", { exact: true }).waitFor();
  await expectText(subtotal, /^800\.00$/);

  readProblem = { status: 404, code: "no_snapshot" };
  await read.click();
  await page.getByText("暂无已采集批次", { exact: true }).waitFor();
  assert.equal(await summary.count(), 0);
  await capture("holdings-empty-390");

  readProblem = { status: 503, code: "unavailable" };
  await read.click();
  await page.getByText("读取失败，请重试。", { exact: true }).waitFor();
  assert.equal(await summary.count(), 0);
  await capture("holdings-failure-390");
  readProblem = undefined;
  await read.click();
  await expectText(subtotal, /^800\.00$/);

  await page.setViewportSize({ width: 1440, height: 1000 });
  const accountInput = collection.getByRole("combobox", { name: "账号范围" });
  const walletInput = collection.getByRole("combobox", { name: "刷新钱包" });
  const selectOption = async (control, label) => {
    await control.click();
    await page
      .locator(".ant-select-dropdown:visible")
      .getByText(label, { exact: true })
      .click();
    await control.press("Escape");
  };
  const clearAccount = async () => {
    await accountInput.focus();
    await accountInput.press("Backspace");
  };
  await selectOption(walletInput, "交易账户净权益");
  await selectOption(accountInput, "合成停用账号 · 币安（已停用）");
  assert.equal(await collect.isDisabled(), true);
  assert.equal(await walletInput.isDisabled(), true);
  await clearAccount();
  await selectOption(accountInput, "合成主账号 · 币安");
  await roundProgress.getByText("成功 4", { exact: true }).waitFor();
  assert.equal(
    await priceRound.locator("time").getAttribute("datetime"),
    olderPriceTarget,
  );
  assert.equal(await walletInput.isEnabled(), true);
  assert.equal(
    await collect.isDisabled(),
    true,
    "Filtering an explicit wallet selection can leave no valid scope",
  );
  assert.equal(posts.length, 0);
  await selectOption(walletInput, "全部可采集钱包");
  assert.equal(await collect.isEnabled(), true);
  await selectOption(walletInput, "现货");
  assert.equal(await collect.isEnabled(), true);
  await collect.click();
  await collection.getByText("等待请求", { exact: true }).waitFor();
  assert.deepEqual(posts, [{ accountIds: [accountId], wallets: ["spot"] }]);
  const retrySpot = progress.getByRole("button", { name: /重新采集 .*现货/ });
  assert.equal(await retrySpot.isDisabled(), true);
  pollingPhase = "requesting";
  await collection.getByText("请求中", { exact: true }).waitFor();
  await collect.click();
  await collection
    .getByText("正在复用已有刷新任务。", { exact: true })
    .waitFor();
  await collection.getByText("等待重试", { exact: true }).waitFor();
  await collection.getByText("请求超时 · 现货余额", { exact: true }).waitFor();
  await capture("holdings-retry-1440");
  const completedRead = page.waitForRequest((request) =>
    request.url().includes("/api/v1/overview?"),
  );
  const historicalStatusRead = () =>
    page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === "/api/v1/sync/" + batchId,
    );
  const rereadAfterFailure = historicalStatusRead();
  pollingPhase = "done";
  await collection.getByText("采集失败", { exact: true }).waitFor();
  await collection
    .getByText("只读权限不足或凭据无效", { exact: true })
    .waitFor();
  await Promise.all([completedRead, rereadAfterFailure]);
  assert.deepEqual(posts, [
    { accountIds: [accountId], wallets: ["spot"] },
    { accountIds: [accountId], wallets: ["spot"] },
  ]);

  const rereadAfterSuccess = historicalStatusRead();
  await retrySpot.click();
  await rereadAfterSuccess;
  await expectText(subtotal, /^800\.00$/);
  // 读取的快照仍属于旧批次，应保留刚完成的手动采集明细。
  const completedTasks = progress.getByRole("row").filter({
    has: page.getByRole("cell", { name: "采集成功", exact: true }),
  });
  assert.equal(await completedTasks.count(), 1);
  assert.match(await completedTasks.first().innerText(), /现货/);
  assert.deepEqual(posts[2], { accountIds: [accountId], wallets: ["spot"] });

  await clearAccount();
  await progressSummary.click();
  const rowButtons = progress.getByRole("button", { name: /^重新采集/ });
  assert.equal(await rowButtons.count(), successfulStatuses.length);
  const retryTrading = progress.getByRole("button", {
    name: /重新采集 .*OKX.*交易账户净权益/,
  });
  await capture("holdings-row-refresh-1440");
  const afterTrading = historicalStatusRead();
  await retryTrading.click();
  await afterTrading;
  assert.deepEqual(posts.slice(3), [
    { accountIds: [okxId], wallets: ["trading"] },
  ]);
  assert.equal(await rowButtons.count(), successfulStatuses.length);
  assert.equal(await retryTrading.isEnabled(), true);
  await collection
    .locator(".ant-select-selection-item")
    .filter({ hasText: "现货" })
    .waitFor();

  let resumeSelection;
  delaySelection = new Promise((resolve) => {
    resumeSelection = resolve;
  });
  const delayed = page.waitForRequest((request) => {
    const url = new URL(request.url());
    return (
      url.pathname === "/api/v1/overview" &&
      url.searchParams.getAll("accountIds").includes(okxId)
    );
  });
  const delayedRound = page.waitForRequest((request) => {
    const url = new URL(request.url());
    return (
      url.pathname === "/api/v1/sync/progress" &&
      url.searchParams.getAll("accountIds").includes(okxId)
    );
  });
  await selectOption(accountInput, "合成策略账号 · OKX");
  await Promise.all([delayed, delayedRound]);
  await clearAccount();
  await selectOption(accountInput, "合成主账号 · 币安");
  await expectText(subtotal, /^800\.00$/);
  resumeSelection();
  delaySelection = undefined;
  await page.waitForLoadState("networkidle");
  await roundProgress.getByText("成功 4", { exact: true }).waitFor();
  assert.equal(
    await roundProgress.getByText("成功 3", { exact: true }).count(),
    0,
  );
  assert.equal(
    await priceRound.locator("time").getAttribute("datetime"),
    olderPriceTarget,
  );
  assert.equal(
    await page.getByText("读取失败，请重试。", { exact: true }).count(),
    0,
  );
  await expectText(subtotal, /^800\.00$/);

  await page.setViewportSize({ width: 1440, height: 1000 });
  await page.goto(origin + "/latest");
  await priceRound.getByText("等待重试 1", { exact: true }).waitFor();
  priceProgressState = "error";
  await read.click();
  await priceRound.getByText("读取失败", { exact: true }).waitFor();
  priceProgressState = "empty";
  await read.click();
  await priceRound.getByText("暂无采集任务", { exact: true }).waitFor();
  priceProgressState = "waiting";
  await read.click();
  const diagnosticPanel = page.locator(".collection-diagnostics");
  await page.getByText("任务运行诊断", { exact: true }).focus();
  await page.keyboard.press("Enter");
  await diagnosticPanel.getByText(/^交易所与行情源请求（/).click();
  await diagnosticPanel.getByText(/^日终原始失败记录（/).click();
  await diagnosticPanel.getByText("限频中", { exact: true }).waitFor();
  const requestCard = diagnosticPanel
    .getByRole("article")
    .filter({ hasText: "/api/v3/klines" });
  assert.equal(await requestCard.getByLabel("未知").count(), 1);
  await capture("diagnostics-rate-limited-1440");
  diagnosticsPhase = "circuit_open";
  await diagnosticPanel.getByText("熔断冷却中", { exact: true }).waitFor();
  await page.setViewportSize({ width: 390, height: 844 });
  assert.equal(
    await page.evaluate(() => document.documentElement.scrollWidth),
    390,
  );
  diagnosticsPhase = "probing";
  await diagnosticPanel.getByText("恢复探测中", { exact: true }).waitFor();
  diagnosticsPhase = "succeeded";
  await diagnosticPanel.getByText("行情已补齐", { exact: true }).waitFor();
  await page.evaluate(() => {
    localStorage.setItem("bifrost.amountsHidden", "true");
    window.dispatchEvent(new Event("bifrost:amount-visibility"));
  });
  await page.getByText("****", { exact: true }).first().waitFor();
  await diagnosticPanel.getByText("缺少合格行情", { exact: true }).waitFor();
  await capture("diagnostics-recovered-hidden-390");
  await page.evaluate(() => localStorage.removeItem("bifrost.amountsHidden"));

  mode = "readonly";
  await page.goto(origin + "/latest?tab=replay");
  assert.equal(await replay.getAttribute("aria-current"), "page");
  assert.equal(await summary.count(), 0);

  await page.goto("about:blank");
  mode = "snapshot";
  const requestStart = queries.length;
  await page.goto(origin + "/latest?tab=positions");
  await summary.waitFor();
  assert.equal(await positions.count(), 0);
  assert.equal(await replay.count(), 0);
  assert.equal(
    queries
      .slice(requestStart)
      .some((path) =>
        /\/(accounts|sync|positions|refresh|replay)([/?]|$)/.test(path),
      ),
    false,
  );
  assert.deepEqual(pageErrors, []);
  console.log(
    "Latest · route history, capability limits, and fixed-batch positions passed.",
  );
  console.log(
    "Holdings · valuation, coverage, filters, evidence, privacy, stale observations, and four widths passed.",
  );
  console.log(
    "Collection · disabled accounts, wallet requests, read vs refresh, in-flight reuse, retry, failure and reread passed.",
  );
} finally {
  await browser.close();
}
