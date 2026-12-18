import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";

const origin = "http://bifrost.test";
const today = "2026-11-16";
const yesterday = "2026-11-15";
const accountId = "00000000-0000-4000-8000-000000000001";
const brokerId = "00000000-0000-4000-8000-000000000002";
const otherBrokerId = "00000000-0000-4000-8000-000000000003";
const newlyBoundId = "00000000-0000-4000-8000-000000000004";
const unknownAccountId = "00000000-0000-4000-8000-000000000005";
const absentBinanceId = "00000000-0000-4000-8000-000000000006";
const absentOkxId = "00000000-0000-4000-8000-000000000007";
const okxId = "00000000-0000-4000-8000-000000000008";
const batchA = "00000000-0000-4000-8000-000000000010";
const batchB = "00000000-0000-4000-8000-000000000011";
const batchMissingPrice = "00000000-0000-4000-8000-000000000012";
const anotherTrackedBatch = "00000000-0000-4000-8000-000000000013";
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
const okxAccount = {
  ...brokerAccount,
  id: okxId,
  alias: "合成 OKX 主账户",
  provider: "okx",
  providerName: "OKX",
  wallets: ["funding", "trading", "earn"],
};
const absentAccountIds = [absentBinanceId, absentOkxId];
const absentReasons = absentAccountIds.map((id) => `${id} 本批未采集`);
const earnReason = `${okxId} earn 已采集，部分资产待核对`;
const earnDiagnostic = `${okxId} earn BETH 余额归属待核对`;
const fallbackAt = today + "T05:15:00Z";
const currentAt = prices[batchMissingPrice].observedAt;
const nextRetryAt = today + "T06:20:00Z";
const binanceWallets = ["spot", "funding", "earn", "usdm"];

function displayFixture(scenario) {
  const allFailed = scenario === "all-failed";
  const partial = scenario === "partial";
  const fresh = scenario === "fresh";
  const walletGroup = (
    wallet,
    valueUsd,
    share,
    pricedSubtotalUsd = valueUsd,
  ) => ({
    wallet,
    valueUsd,
    share,
    pricedSubtotalUsd,
    coverage,
  });
  const account = (
    accountId,
    currentStatus,
    source,
    expectedWallets,
    observedWallets,
    wallets,
    totalUsd,
    pricedSubtotalUsd = totalUsd,
  ) => ({
    accountId,
    totalUsd,
    pricedSubtotalUsd,
    currentStatus,
    expectedWallets,
    observedWallets,
    wallets,
    source,
    currentObservedAt: currentStatus === "unavailable" ? null : currentAt,
    sourceBatchId:
      source === "fallback"
        ? batchA
        : source === "current"
          ? batchMissingPrice
          : null,
    sourceObservedAt:
      source === "fallback"
        ? fallbackAt
        : source === "current"
          ? currentAt
          : null,
  });
  const brokerCurrent = account(
    brokerId,
    "complete",
    "current",
    ["brokerage"],
    ["brokerage"],
    [walletGroup("brokerage", "100", "1")],
    "100",
  );
  const accountRows = fresh
    ? [brokerCurrent]
    : [
        account(
          accountId,
          allFailed ? "unavailable" : "partial",
          "fallback",
          binanceWallets,
          allFailed ? [] : ["spot", "funding", "usdm"],
          [walletGroup("earn", "400", "1")],
          "400",
        ),
        allFailed
          ? account(
              brokerId,
              "unavailable",
              "fallback",
              ["brokerage"],
              [],
              [walletGroup("brokerage", "100", "1")],
              "100",
            )
          : brokerCurrent,
        partial
          ? account(
              otherBrokerId,
              "unavailable",
              "unavailable",
              ["brokerage"],
              [],
              [walletGroup("brokerage", null, null)],
              null,
            )
          : account(
              otherBrokerId,
              "unavailable",
              "fallback",
              ["brokerage"],
              [],
              [walletGroup("brokerage", "300", "1")],
              "300",
            ),
      ];
  if (partial) {
    accountRows.push(
      account(
        okxId,
        "partial",
        "current",
        okxAccount.wallets,
        okxAccount.wallets,
        [walletGroup("funding", null, null, "500")],
        null,
        "500",
      ),
    );
  }
  const allocation = fresh
    ? [walletGroup("brokerage", "100", "1")]
    : [
        walletGroup("earn", "400", partial ? null : "0.5"),
        walletGroup(
          "brokerage",
          partial ? null : "400",
          partial ? null : "0.5",
          partial ? "100" : "400",
        ),
        ...(partial ? [walletGroup("funding", null, null, "500")] : []),
      ];
  const subtotal = fresh ? "100" : partial ? "1000" : "800";
  const symbols = ["BTC", "ETH"]
    .slice(0, fresh ? 1 : 2)
    .map((symbol, index) => {
      const amount = fresh
        ? "100"
        : index === 0
          ? "400"
          : partial
            ? "600"
            : "400";
      const share = fresh
        ? "1"
        : partial
          ? index === 0
            ? "0.4"
            : "0.6"
          : "0.5";
      return {
        symbol,
        assetClass: "crypto",
        valueUsd: partial ? null : amount,
        share: partial ? null : share,
        pricedSubtotalUsd: amount,
        pricedShare: share,
        coverage,
      };
    });
  return {
    totalUsd: partial ? null : subtotal,
    pricedSubtotalUsd: subtotal,
    coverage: partial ? priceGap : coverage,
    collectionObservedAt: allFailed ? null : currentAt,
    allocation,
    assetClassAllocation: [{ ...allocation[0], assetClass: "crypto" }],
    symbols,
    accountRows,
  };
}

function retryStatus(phase, batchId = batchMissingPrice) {
  return {
    batchId,
    accountId,
    wallet: "earn",
    state: phase ? "running" : "succeeded",
    lastSuccessAt: phase ? null : currentAt,
    reason: null,
    requestPhase: phase,
    retryCount: phase === "waiting" ? 0 : 1,
    retryReason: "rate_limited",
    nextRetryAt: phase === "waiting" ? nextRetryAt : null,
  };
}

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
  let accountReads = 0;
  let overviewReads = 0;
  let latest = "running";
  let omitPositionScope = false;
  let isolation = null;
  let coverageScenario = false;
  let participatingPositionGap = false;
  let displayScenario = null;
  let retryPhase;
  let trackedBatch = batchMissingPrice;
  const completedSyncRows = new Map();
  let pendingAccountLookup;
  await page.route(origin + "/**", async (route) => {
    const { pathname, searchParams } = new URL(route.request().url());
    if (pathname === "/api/v1/overview") {
      assert.equal(searchParams.get("basis"), "latest");
      overviewReads++;
      const allAccounts = !searchParams.has("accountIds");
      const assetAnalysis = new URL(page.url()).pathname === "/";
      assert.equal(
        searchParams.get("accountFallback"),
        assetAnalysis ? "true" : null,
      );
      assert.equal(
        searchParams.get("excludeUnhealthy"),
        allAccounts && assetAnalysis ? "true" : null,
      );
      if (displayScenario && assetAnalysis) {
        return route.fulfill({
          json: {
            batchId: batchMissingPrice,
            observedAt: null,
            totalUsd: null,
            pricedSubtotalUsd: "7",
            coverage: priceGap,
            allocation: [],
            accountRows: [],
            symbols: [],
            excludedAccountIds: [accountId, otherBrokerId],
            display: displayFixture(displayScenario),
          },
        });
      }
      if (coverageScenario && (!assetAnalysis || !allAccounts)) {
        const missing = assetAnalysis ? [] : absentReasons;
        const group = (reasons) => ({
          valueUsd: null,
          pricedSubtotalUsd: "20",
          share: null,
          coverage: { quality: "partial", reasons },
        });
        const earn = { ...group([...missing, earnReason]), wallet: "earn" };
        return route.fulfill({
          json: {
            batchId: batchB,
            asOf: prices[batchB].observedAt,
            observedAt: assetAnalysis ? null : prices[batchB].observedAt,
            ...group([...missing, earnReason, earnDiagnostic]),
            totalUsd: null,
            allocation: [{ ...group(missing), wallet: "funding" }, earn],
            assetClassAllocation: [
              { ...group([...missing, earnReason]), assetClass: "other" },
            ],
            accountRows: [
              { accountId: okxId, totalUsd: null, wallets: [earn] },
              ...missing.map((reason, index) => ({
                accountId: absentAccountIds[index],
                totalUsd: null,
                wallets: [
                  {
                    ...group([reason]),
                    wallet: index === 0 ? "usdm" : "trading",
                  },
                ],
              })),
            ],
            symbols: [],
          },
        });
      }
      if (isolation) {
        const mixed = allAccounts && isolation === "mixed";
        const allExcluded = allAccounts && !mixed;
        const extraExclusions = pendingAccountLookup
          ? [newlyBoundId, unknownAccountId]
          : [];
        const group = {
          ...brokerage,
          valueUsd: mixed ? "55" : null,
          share: mixed ? "1" : null,
          pricedSubtotalUsd: mixed ? "55" : "20",
          coverage: mixed
            ? coverage
            : { quality: "partial", reasons: ["MU 缺价"] },
        };
        const accountRows = allExcluded
          ? []
          : [
              {
                accountId: mixed ? brokerId : otherBrokerId,
                totalUsd: group.valueUsd,
                wallets: [{ ...group, wallet: "brokerage" }],
              },
            ];
        return route.fulfill({
          json: {
            batchId: batchB,
            observedAt: allExcluded ? null : prices[batchB].observedAt,
            totalUsd: allExcluded ? null : group.valueUsd,
            pricedSubtotalUsd: allExcluded ? null : group.pricedSubtotalUsd,
            allocation: accountRows.flatMap(({ wallets }) => wallets),
            accountRows,
            symbols: allExcluded
              ? []
              : [
                  {
                    ...group,
                    assetClass: "other",
                    symbol: "USD",
                    pricedShare: "1",
                  },
                ],
            coverage: allExcluded
              ? { quality: "unavailable", reasons: [] }
              : group.coverage,
            excludedAccountIds: allExcluded
              ? [accountId, brokerId, otherBrokerId]
              : mixed
                ? [accountId, otherBrokerId, ...extraExclusions]
                : undefined,
          },
        });
      }
      if (latest === "running")
        return route.fulfill({ status: 409, json: { code: "batch_running" } });
      if (latest === "empty")
        return route.fulfill({ status: 404, json: { code: "no_snapshot" } });
      if (latest === "error")
        return route.fulfill({ status: 503, json: { code: "unavailable" } });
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
      const batch = searchParams.get("batchId");
      const historical = !batch && !history[2];
      assert.equal(
        searchParams.get("basis"),
        historical ? "day_close" : "latest",
      );
      assert.equal(searchParams.has("accountFallback"), false);
      assert.equal(
        searchParams.get("excludeUnhealthy"),
        historical || searchParams.has("accountIds") ? null : "true",
      );
      historyReads.push({ pathname, batch });
      const current = isolation
        ? {
            total:
              searchParams.has("accountIds") || isolation !== "mixed"
                ? null
                : "55",
            observedAt:
              isolation === "mixed" ? prices[batchB].observedAt : null,
          }
        : prices[batch];
      const point = day(
        today,
        current?.total ?? null,
        current?.observedAt ?? null,
      );
      if (!isolation && current?.total != null)
        point.assetChangeUsd = String(Number(current.total) - 900);
      if (!isolation && batch === batchA && !searchParams.has("accountIds")) {
        point.openingValuation = {
          targetAt: yesterday + "T15:45:00Z",
          asOf: yesterday + "T15:45:00Z",
          strictTotalUsd: null,
          availableTotalUsd: "900",
          pricedSubtotalUsd: "900",
          estimated: true,
          quantityStaleness: "over_24h",
          backfilledPriceSources: ["Binance.com Spot 15m close"],
        };
        point.newAccountIds = [otherBrokerId];
        point.equityScopeChanged = true;
        point.assetChangeUsd = "40";
        point.pnlUsd = "40";
        point.returnRate = "0.0444444444";
        point.returnMissingReason = null;
      }
      const days = [day(yesterday, "900"), point];
      if (history[1] === "performance")
        return route.fulfill({
          json: {
            from: yesterday,
            to: historical ? yesterday : today,
            days: historical ? days.slice(0, 1) : days,
            pnlUsd: null,
            netFlowUsd: null,
            returnRate: null,
            coverage,
          },
        });
      if (history[2])
        return route.fulfill({
          json: history[2] === today ? point : day(history[2], null),
        });
      return route.fulfill({
        json: {
          month: "2026-11",
          days,
          recordedPnlSumUsd: point.pnlUsd,
          recordedChangeSumUsd: point.assetChangeUsd,
          pnlDays: point.pnlUsd === null ? 0 : 1,
          changeDays: point.assetChangeUsd === null ? 0 : 1,
          coverage,
        },
      });
    }
    if (
      pathname.startsWith("/api/v1/sync/") &&
      pathname !== "/api/v1/sync/active"
    ) {
      const batchId = pathname.split("/").at(-1);
      if (completedSyncRows.has(batchId))
        return route.fulfill({ json: completedSyncRows.get(batchId) });
      if (batchId === trackedBatch && retryPhase !== undefined)
        return route.fulfill({ json: [retryStatus(retryPhase, batchId)] });
      return route.fulfill({ status: 404 });
    }
    switch (pathname) {
      case "/api/v1/sync/active":
        return route.fulfill({
          json: retryPhase ? [retryStatus(retryPhase, trackedBatch)] : [],
        });
      case "/api/v1/capabilities":
        return route.fulfill({ json: { mode: "synthetic" } });
      case "/api/v1/accounts":
        accountReads++;
        await pendingAccountLookup;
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
            ...(coverageScenario
              ? [
                  okxAccount,
                  {
                    id: absentBinanceId,
                    alias: "同名测试账号",
                    exchange: "binance",
                    enabledFrom: okxAccount.enabledFrom,
                    disabledAt: null,
                  },
                  { ...okxAccount, id: absentOkxId, alias: "同名测试账号" },
                ]
              : displayScenario === "partial"
                ? [okxAccount]
                : []),
            ...(pendingAccountLookup
              ? [{ ...brokerAccount, id: newlyBoundId, alias: "新绑定账号" }]
              : []),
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
                observedAt: prices[batchA].observedAt,
                components: { free: "75", locked: "25" },
                price: {
                  priceUsd: "0.125",
                  pricedAt: prices[batchA].observedAt,
                  path: "HKD/USD",
                  source: "合成报价",
                },
                coverage,
              },
            ],
            nextCursor: null,
          },
        });
      case "/api/v1/positions":
        if (coverageScenario)
          return route.fulfill({
            json: {
              items: [],
              nextCursor: null,
              positionCoverage: [
                ...absentAccountIds.map((id, index) => ({
                  accountId: id,
                  provider: index === 0 ? "binance" : "okx",
                  wallet: index === 0 ? "usdm" : "trading",
                  quality: "unavailable",
                  reason: "本批未采集此范围",
                  observedAt: null,
                })),
                {
                  accountId: okxId,
                  provider: "okx",
                  wallet: "trading",
                  quality: participatingPositionGap ? "partial" : "complete",
                  reason: participatingPositionGap ? "合成仓位读取缺口" : null,
                  observedAt: prices[batchB].observedAt,
                },
              ],
            },
          });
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
  const dashboardReads = () => ({
    accountReads,
    overviewReads,
    history: historyReads.length,
  });
  const waitForHistory = (batch, ids = [], date = today) =>
    Promise.all(
      [
        "/api/v1/performance",
        "/api/v1/calendar",
        "/api/v1/calendar/" + date,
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
  const beforeFocus = dashboardReads();
  await page.evaluate(() => {
    window.dispatchEvent(new Event("blur"));
    window.dispatchEvent(new Event("focus"));
    document.dispatchEvent(new Event("visibilitychange"));
  });
  await page.clock.runFor(100);
  assert.deepEqual(dashboardReads(), beforeFocus);
  await equity.getByText("暂无采集快照", { exact: true }).waitFor();

  const reloadedHistory = waitForHistory(batchA);
  await page.reload();
  await reloadedHistory;
  await equity.getByText("$1,000.00", { exact: true }).waitFor();
  await page.getByRole("button", { name: "每日资产变化", exact: true }).click();
  const changeChart = page.getByRole("group", {
    name: "每日资产变化，最近 30 天",
  });
  await changeChart.press("End");
  assert.match(await changeChart.getByRole("status").innerText(), /40\.00/);
  const calendarPanel = page.locator("article.calendar");
  await calendarPanel.getByText("百分比", { exact: true }).click();
  await calendarPanel.getByRole("button", { name: /^2026-11-16 当日收益率/ }).getByText("+4.44%", { exact: true }).waitFor();
  await calendarPanel.getByRole("button", { name: /^2026-11-15 当日收益率 无数据/ }).getByText("—", { exact: true }).waitFor();
  assert.equal(await calendarPanel.getByText(/已记录日合计/).count(), 0);
  await calendarPanel.getByText("金额", { exact: true }).click();
  await calendarPanel.getByText(/已记录日合计/).waitFor();
  await calendarPanel.getByRole("button", { name: /^2026-11-16 每日盈亏/ }).getByText("+40.00", { exact: true }).waitFor();
  const bindingNote = /新增账号 第二券商账号.*暂未计入当日资产变化和盈亏/;
  await equity.getByText(bindingNote).waitFor();
  await page.getByRole("button", { name: /^2026-11-16 每日盈亏/ }).click();
  const joinedDetail = page.getByRole("dialog", { name: "2026-11-16 · 每日明细" });
  await joinedDetail.getByText(bindingNote).waitFor();
  const openingBackfill = joinedDetail.locator(".overview-history-point").filter({ hasText: "行情已回补" });
  const source = joinedDetail.getByText("Binance.com Spot 15m close", { exact: true });
  assert.equal(await source.isVisible(), false);
  await joinedDetail.getByText("查看估值依据").click();
  await source.waitFor();
  await joinedDetail.getByText("查看估值依据").click();
  assert.equal(await source.isVisible(), false);
  await openingBackfill.waitFor();
  assert.equal(await openingBackfill.locator('[data-staleness="over_24h"]').count(), 1);
  assert.match(await openingBackfill.textContent(), /数量/);
  await joinedDetail.locator(".kv").filter({ hasText: "当日收益率" }).getByText("+4.44%").waitFor();
  await joinedDetail.locator(".kv").filter({ hasText: "当日盈亏" }).getByText("+40.00").waitFor();
  await joinedDetail.locator(".kv").filter({ hasText: "净流入" }).getByText("—").waitFor();
  assert.equal(await joinedDetail.getByText("外部资金流水不完整").count(), 0);
  await page.getByText("盈亏和收益率按权益快照估算，未扣除期间充提。").waitFor();
  await joinedDetail.getByRole("button", { name: "Close" }).click();
  await page.getByRole("button", { name: "每日收益率", exact: true }).click();
  const dailyRates = page.getByRole("group", { name: "每日收益率，最近 30 天" });
  await dailyRates.press("End");
  assert.match(await dailyRates.getByRole("status").innerText(), /\+4\.44%/);
  await page.getByRole("button", { name: "资产走势", exact: true }).click();
  const changedScope = page.getByRole("group", { name: "资产走势，最近 30 天" });
  await changedScope.press("End");
  assert.match(await changedScope.getByRole("status").innerText(), /日初和期末的采集范围不同/);
  const legend = page.getByRole("list", { name: "分组金额与占比" });
  await legend.getByText("MU（美股）", { exact: true }).waitFor();
  await legend.getByText("MU（其他资产）", { exact: true }).waitFor();
  await legend.getByText("0005（XHKG）", { exact: true }).waitFor();
  await legend.getByText("0005（XSES）", { exact: true }).waitFor();
  await legend.getByText("ETH", { exact: true }).waitFor();
  const swatches = await legend.locator("li > i").evaluateAll((dots) =>
    dots.map((dot) => getComputedStyle(dot).backgroundColor),
  );
  assert.ok(swatches.length >= 6);
  assert.equal(new Set(swatches).size, swatches.length);
  assert.equal(swatches.at(-1), "rgb(161, 161, 170)");
  const other = legend.getByRole("button", { name: "其他", exact: true });
  assert.equal(
    await legend.getByText("BNB", { exact: true }).isVisible(),
    false,
  );
  await other.click();
  await legend.getByText("BNB", { exact: true }).waitFor();
  await other.click();

  const hideAmounts = page.getByRole("button", {
    name: "隐藏金额和数量",
    exact: true,
  });
  const showAmounts = page.getByRole("button", {
    name: "显示金额和数量",
    exact: true,
  });
  const privacyMask = "****";
  const trendMetrics = page.getByRole("group", { name: "走势指标" });
  const calendarTotal = calendarPanel.getByText(/已记录日合计/);
  const amountDay = calendarPanel.getByRole("button", {
    name: `${today} 每日盈亏 +40.00 USD 进行中`,
    exact: true,
  });
  const percentDay = calendarPanel.getByRole("button", {
    name: `${today} 当日收益率 +4.44% 进行中`,
    exact: true,
  });
  const muLegend = legend.getByRole("listitem").filter({
    has: page.getByText("MU（美股）", { exact: true }),
  });
  const distribution = page.getByRole("dialog", { name: "账号资产分布 · USD" });
  const brokerRow = distribution.getByRole("row").filter({
    has: page.getByRole("cell", { name: "合成券商账号 · 示例券商" }),
  });
  const openDistribution = page.getByRole("button", { name: /查看账号分布/ });
  const detailValue = (label) =>
    joinedDetail.locator(".kv").filter({ hasText: label }).locator("b");

  assert.deepEqual(await muLegend.locator("b, em").allTextContents(), [
    "$100.00",
    "10.00%",
  ]);
  await calendarTotal.getByText("+40.00 USD", { exact: true }).waitFor();
  await amountDay.waitFor();
  await trendMetrics.getByRole("button", { name: "每日资产变化" }).click();
  await changeChart.waitFor();
  await hideAmounts.click();
  await showAmounts.waitFor();
  assert.equal(await equity.locator(".worth").textContent(), privacyMask);
  assert.doesNotMatch(await equity.textContent(), /1,000\.00|\+40\.00/);
  assert.deepEqual(await muLegend.locator("b, em").allTextContents(), [
    privacyMask,
    "10.00%",
  ]);
  assert.deepEqual(await trendMetrics.getByRole("button").allTextContents(), [
    "每日收益率",
  ]);
  assert.equal(await changeChart.count(), 0);
  await dailyRates.press("End");
  assert.match(await dailyRates.getByRole("status").innerText(), /\+4\.44%/);
  await dailyRates
    .locator("svg text")
    .filter({ hasText: "%" })
    .first()
    .waitFor();
  assert.equal(await calendarPanel.getByText("金额", { exact: true }).count(), 0);
  assert.equal(await calendarTotal.count(), 0);
  assert.equal(await amountDay.count(), 0);
  await percentDay.getByText("+4.44%", { exact: true }).waitFor();
  await calendarPanel
    .getByRole("button", { name: `${yesterday} 当日收益率 无数据`, exact: true })
    .getByText("—", { exact: true })
    .waitFor();

  await percentDay.press("Enter");
  await joinedDetail.waitFor();
  for (const label of [
    "期初资产",
    "资产变化",
    "当日盈亏",
    "截至采集时资产",
  ]) {
    assert.equal(await detailValue(label).textContent(), privacyMask);
  }
  assert.equal(await detailValue("净流入").textContent(), "—");
  assert.equal(await detailValue("当日收益率").textContent(), "+4.44%");
  await joinedDetail.getByRole("button", { name: "Close" }).click();
  await joinedDetail.waitFor({ state: "hidden" });

  await openDistribution.click();
  await brokerRow.waitFor();
  assert.equal(
    await brokerRow.getByText(privacyMask, { exact: true }).count(),
    2,
  );
  assert.doesNotMatch(await brokerRow.textContent(), /55\.00/);
  await distribution.getByRole("button", { name: "Close" }).click();
  await distribution.waitFor({ state: "hidden" });

  await showAmounts.click();
  await changeChart.waitFor();
  await amountDay.waitFor();
  await hideAmounts.click();
  await showAmounts.waitFor();
  const hiddenHistory = waitForHistory(batchA);
  await page.reload();
  await hiddenHistory;
  await showAmounts.waitFor();
  await equity.getByText(privacyMask, { exact: true }).first().waitFor();
  await percentDay.waitFor();

  await page.getByRole("link", { name: "最新采集", exact: true }).click();
  const holdings = page.getByRole("region", { name: "同批持仓明细" });
  const assetCell = (symbol) =>
    page.getByRole("cell").filter({
      has: page.getByText(symbol, { exact: true }),
    });
  const hkdRow = holdings.getByRole("row").filter({
    has: assetCell("HKD"),
  });
  await hkdRow.waitFor();
  assert.equal(
    await hkdRow.getByRole("cell", { name: privacyMask, exact: true }).count(),
    2,
  );
  assert.doesNotMatch(await hkdRow.textContent(), /100|12\.50/);
  await hkdRow
    .getByRole("button", { name: "展开 HKD 持仓", exact: true })
    .click();
  await holdings.getByText(/^0\.13 USD · 合成报价 · .*HKD\/USD$/).waitFor();
  await holdings
    .getByText(`free: ${privacyMask}；locked: ${privacyMask}`, { exact: true })
    .waitFor();

  const returnHistory = waitForHistory(batchA);
  await page.getByRole("link", { name: "资产分析", exact: true }).click();
  await returnHistory;
  await showAmounts.click();
  await hideAmounts.waitFor();
  await equity.getByText("$1,000.00", { exact: true }).waitFor();
  await changedScope.waitFor();
  await amountDay.waitFor();
  await calendarTotal.getByText("+40.00 USD", { exact: true }).waitFor();
  await muLegend.getByText("$100.00", { exact: true }).waitFor();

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
  const beforeInterval = dashboardReads();
  await page.clock.fastForward(15 * 60_000);
  await page.clock.runFor(100);
  assert.deepEqual(dashboardReads(), beforeInterval);
  await equity.getByText("$1,000.00", { exact: true }).waitFor();

  const nextBatchHistory = waitForHistory(batchB);
  await page.reload();
  await nextBatchHistory;
  await hideAmounts.waitFor();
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
  await page.reload();
  await missingPriceHistory;
  await equity.getByRole("heading", { name: "已估值小计" }).waitFor();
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

  const stamp = equity.locator(".stamp");
  const warning = stamp.getByText("!", { exact: true });
  const stampColor = () => stamp.evaluate((el) => getComputedStyle(el).color);
  assert.equal(await warning.count(), 0);
  assert.notEqual(await stampColor(), "rgb(217, 45, 32)");
  const beforeMidnight = dashboardReads();
  const untilMidnight = await page.evaluate(
    (date) => Date.parse(date + "T16:00:01Z") - Date.now(),
    today,
  );
  await page.clock.fastForward(untilMidnight);
  await page.clock.runFor(100);
  await warning.waitFor();
  assert.equal(await stampColor(), "rgb(217, 45, 32)");
  assert.deepEqual(dashboardReads(), beforeMidnight);
  const nextDayHistory = waitForHistory(batchMissingPrice, [], "2026-11-17");
  await page.getByText("7 天", { exact: true }).click();
  await nextDayHistory;

  latest = "error";
  await page.reload();
  await page.getByText(/最新采集读取失败/).waitFor();
  latest = batchMissingPrice;
  const retryHistory = waitForHistory(batchMissingPrice, [], "2026-11-17");
  await page.getByRole("button", { name: "重新读取", exact: true }).click();
  await retryHistory;

  latest = "running";
  await page.reload();
  await running.waitFor();
  const beforeNavigation = overviewReads;
  await page.getByRole("link", { name: "登录安全", exact: true }).click();
  await page.clock.fastForward(5000);
  assert.equal(overviewReads, beforeNavigation);

  latest = batchB;
  await page.getByRole("link", { name: "最新采集", exact: true }).click();
  await hkdRow.getByRole("cell", { name: "100", exact: true }).waitFor();
  await hkdRow.getByRole("cell", { name: "12.50", exact: true }).waitFor();
  await hkdRow
    .getByRole("button", { name: "展开 HKD 持仓", exact: true })
    .click();
  await holdings.getByText("free: 75；locked: 25", { exact: true }).waitFor();
  await page
    .getByRole("combobox", { name: "持仓类别" })
    .selectOption({ label: "股票" });
  await assetCell("0005 · XHKG").waitFor();
  await assetCell("0005 · XSES").waitFor();
  assert.equal(await assetCell("HKD").count(), 0);
  assert.equal(
    await holdings.getByRole("cell", { name: "2 股", exact: true }).count(),
    2,
  );
  await page
    .getByRole("region", { name: "本批资产" })
    .getByText("1,100.00", { exact: true })
    .first()
    .waitFor();
  await page.getByRole("link", { name: "合约仓位", exact: true }).click();
  await page
    .getByRole("region", { name: "合约仓位" })
    .getByText(/合成仓位明细读取失败/)
    .waitFor();
  omitPositionScope = true;
  await page.getByRole("button", { name: "重新读取", exact: true }).click();
  const positions = page.getByRole("region", { name: "合约仓位" });
  await positions.getByText(/U 本位合约权益 · usdm 未观察/).waitFor();
  await positions
    .getByText("本批未确认合约仓位，请核对钱包状态", { exact: true })
    .waitFor();

  isolation = "mixed";
  await page.goto(origin);
  await equity.getByText("$55.00", { exact: true }).waitFor();
  await equity
    .getByText(/^已排除账号 合成账号 .*、第二券商账号 · 示例券商$/)
    .waitFor();
  assert.equal(await equity.getByText(/缺价|未观察/).count(), 0);
  await legend.getByText("USD", { exact: true }).waitFor();
  assert.deepEqual(await legend.locator("b, em").allTextContents(), [
    "$55.00",
    "100.00%",
  ]);
  await page.getByText("按钱包", { exact: true }).click();
  await legend.getByText("brokerage", { exact: true }).waitFor();
  assert.deepEqual(await legend.locator("b, em").allTextContents(), [
    "$55.00",
    "100.00%",
  ]);
  await page.getByRole("button", { name: /查看账号分布/ }).click();
  await distribution
    .getByRole("cell", { name: "合成券商账号 · 示例券商" })
    .waitFor();
  assert.equal(
    await distribution.getByRole("cell", { name: /第二券商账号/ }).count(),
    0,
  );
  await distribution.getByRole("button", { name: "Close" }).click();
  await page.clock.runFor(500);
  await distribution.waitFor({ state: "hidden" });

  await accountScope.press("Enter");
  await page
    .locator(".ant-select-dropdown:visible")
    .getByText("第二券商账号 · 示例券商", { exact: true })
    .click();
  await equity.getByRole("heading", { name: "已估值小计" }).waitFor();
  await equity.getByText("$20.00", { exact: true }).waitFor();
  await equity.getByText(/MU 缺价/).waitFor();
  assert.equal(await equity.getByText(/已排除账号/).count(), 0);

  isolation = "allExcluded";
  const knownAccountReads = accountReads;
  await accountScope.press("Enter");
  await page
    .locator(".ant-select-dropdown:visible")
    .getByText("全部账号", { exact: true })
    .click();
  await equity.getByText(/已排除账号 .*合成券商账号.*第二券商账号/).waitFor();
  assert.equal(await equity.locator(".worth").textContent(), "—");
  assert.equal(await equity.locator("time").count(), 0);
  assert.equal(await legend.getByRole("listitem").count(), 0);
  assert.equal(await page.locator(".ring-empty").textContent(), "—");
  assert.equal(
    await page.getByRole("button", { name: /查看账号分布/ }).count(),
    0,
  );
  assert.equal(accountReads, knownAccountReads);

  await accountScope.press("Enter");
  await page
    .locator(".ant-select-dropdown:visible")
    .getByText("第二券商账号 · 示例券商", { exact: true })
    .click();
  await equity.getByText("$20.00", { exact: true }).waitFor();

  // 模拟另一个标签页绑定账号后，服务端先在摘要里返回新的排除账号。
  const beforeAccountLookup = dashboardReads();
  const { promise, resolve } = Promise.withResolvers();
  pendingAccountLookup = promise;
  isolation = "mixed";
  const accountLookup = page.waitForRequest(
    (request) => new URL(request.url()).pathname === "/api/v1/accounts",
  );
  await accountScope.press("Enter");
  await page
    .locator(".ant-select-dropdown:visible")
    .getByText("全部账号", { exact: true })
    .click();
  await accountLookup;
  const excluded = equity.getByText(/^已排除账号 /);
  await excluded
    .filter({ hasText: `名称未识别（ID ${newlyBoundId}）` })
    .waitFor();
  await equity.getByText("$55.00", { exact: true }).waitFor();
  resolve();
  await excluded.filter({ hasText: "新绑定账号 · 示例券商" }).waitFor();
  assert.match(
    await excluded.innerText(),
    new RegExp(`名称未识别（ID ${unknownAccountId}）`),
  );
  assert.equal((await excluded.innerText()).includes(newlyBoundId), false);
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await page.clock.runFor(100);
  assert.equal(accountReads, beforeAccountLookup.accountReads + 1);
  assert.equal(overviewReads, beforeAccountLookup.overviewReads + 1);

  coverageScenario = true;
  await page.getByRole("link", { name: "最新采集", exact: true }).click();
  const batchStatus = page.getByRole("region", {
    name: "采集状态与估值完整性",
  });
  const earnNotice = "合成 OKX 主账户 · OKX 赚币 已采集，部分资产待核对";
  const earnDetail = "合成 OKX 主账户 · OKX 赚币 BETH 余额归属待核对";
  const expectedSummary = [
    ...absentAccountIds.map(
      (id) => `同名测试账号（${id.slice(-8)}） 本批未采集`,
    ),
    earnNotice,
  ].join("；");
  await batchStatus.getByText(expectedSummary, { exact: true }).waitFor();
  const batchDiagnostic = batchStatus.getByText(earnDetail, { exact: true });
  await batchDiagnostic.waitFor({ state: "hidden" });
  await batchStatus.getByText("采集诊断", { exact: true }).click();
  await batchDiagnostic.waitFor();
  const allocation = page.getByRole("region", { name: "资产分布" });
  const walletDetails = page.getByRole("region", { name: "按钱包明细" });
  await walletDetails.getByText("部分覆盖", { exact: true }).waitFor();
  await walletDetails
    .getByText("部分覆盖；" + earnNotice, { exact: true })
    .waitFor();
  assert.doesNotMatch(
    await walletDetails.innerText(),
    /本批未采集|同名测试账号/,
  );
  await allocation.getByText("按资产类别", { exact: true }).click();
  const categoryDetails = page.getByRole("region", { name: "按类别明细" });
  await categoryDetails
    .getByText("部分覆盖；" + earnNotice, { exact: true })
    .waitFor();
  assert.doesNotMatch(
    await categoryDetails.innerText(),
    /本批未采集|同名测试账号/,
  );
  await page.getByRole("link", { name: "合约仓位", exact: true }).click();
  await positions
    .getByText("本批暂无可展示的合约仓位", { exact: true })
    .waitFor();
  assert.equal(await positions.getByRole("alert").count(), 0);

  participatingPositionGap = true;
  await page.getByRole("button", { name: "重新读取", exact: true }).click();
  await positions
    .getByRole("alert")
    .filter({ hasText: "合成仓位读取缺口" })
    .waitFor();
  assert.equal(await positions.getByRole("alert").count(), 1);

  await page.goto(origin);
  await equity.getByText("$55.00", { exact: true }).waitFor();
  await accountScope.press("Enter");
  await page
    .locator(".ant-select-dropdown:visible")
    .getByText("合成 OKX 主账户 · OKX", { exact: true })
    .click();
  await equity.getByText(earnNotice, { exact: true }).waitFor();
  const equityDiagnostic = equity.getByText(earnDetail, { exact: true });
  await equityDiagnostic.waitFor({ state: "hidden" });
  await equity.getByText("采集诊断", { exact: true }).click();
  await equityDiagnostic.waitFor();
  assert.doesNotMatch(
    await equity.innerText(),
    new RegExp(`${okxId}|未观察|暂无成功观察`),
  );

  isolation = null;
  coverageScenario = false;
  latest = batchMissingPrice;
  displayScenario = "mixed";
  await page.clock.setSystemTime(new Date(today + "T06:00:00Z"));
  const displayHistory = waitForHistory(batchMissingPrice);
  await page.goto(origin);
  await displayHistory;
  const mixedTitle = equity.getByRole("heading", {
    name: "组合权益（含上次估值）",
  });
  const sources = equity.getByRole("list", { name: "账号估值来源" });
  await mixedTitle.waitFor();
  await equity.getByText("$800.00", { exact: true }).waitFor();
  await equity.getByText("2026-11-16 14:00:00", { exact: true }).waitFor();
  assert.equal(await equity.getByText(/已排除账号/).count(), 0);
  await sources
    .getByRole("listitem")
    .filter({ hasText: "合成账号 · 币安" })
    .getByText("2026-11-16 13:15:00", { exact: true })
    .waitFor();
  assert.equal(await sources.getByRole("listitem").count(), 2);
  assert.deepEqual(await legendRow("BTC").locator("b, em").allTextContents(), [
    "$400.00",
    "50.00%",
  ]);
  const equityChart = page.getByRole("group", { name: "资产走势，最近 30 天" });
  await equityChart.press("End");
  assert.match(
    await equityChart.getByRole("status").innerText(),
    /暂无今日权益/,
  );
  await page.getByText("按钱包", { exact: true }).click();
  assert.deepEqual(await legendRow("赚币").locator("b, em").allTextContents(), [
    "$400.00",
    "50.00%",
  ]);

  const accountRow = (name) =>
    distribution.getByRole("row").filter({ hasText: name });
  await openDistribution.press("Enter");
  const fallbackRow = accountRow("合成账号 · 币安");
  await fallbackRow.getByText("部分更新 3/4", { exact: true }).waitFor();
  await fallbackRow.getByText("缺失钱包 赚币", { exact: true }).waitFor();
  await fallbackRow.getByText("2026-11-16 13:15:00", { exact: true }).waitFor();
  await fallbackRow
    .getByRole("cell", { name: "400.00", exact: true })
    .first()
    .waitFor();
  await accountRow("合成券商账号 · 示例券商")
    .getByText("已更新", { exact: true })
    .waitFor();
  await accountRow("第二券商账号 · 示例券商")
    .getByText("未更新", { exact: true })
    .waitFor();
  await distribution.getByRole("button", { name: "Close" }).click();
  await distribution.waitFor({ state: "hidden" });

  displayScenario = "all-failed";
  await page.reload();
  await mixedTitle.waitFor();
  await equity.getByText("本批暂无成功观察", { exact: true }).waitFor();
  await equity.getByText("$800.00", { exact: true }).waitFor();
  await sources
    .getByRole("listitem")
    .filter({ hasText: "合成券商账号 · 示例券商" })
    .getByText("2026-11-16 13:15:00", { exact: true })
    .waitFor();
  assert.equal(await sources.getByRole("listitem").count(), 3);
  assert.equal(await equity.locator(".stamp").count(), 0);
  await page.setViewportSize({ width: 375, height: 850 });
  await page.waitForFunction(
    () => document.documentElement.scrollWidth <= window.innerWidth,
  );
  await page.setViewportSize({ width: 1280, height: 900 });

  displayScenario = "partial";
  await page.reload();
  await equity.getByRole("heading", { name: "已估值小计" }).waitFor();
  await equity.getByText("$1,000.00", { exact: true }).waitFor();
  await sources
    .getByRole("listitem")
    .filter({ hasText: "第二券商账号 · 示例券商 · 估值未知" })
    .waitFor();
  await sources
    .getByRole("listitem")
    .filter({ hasText: "合成 OKX 主账户 · OKX · 估值不全" })
    .getByText("2026-11-16 14:00:00", { exact: true })
    .waitFor();
  await page
    .getByText("按已估值范围 · 小计 $1,000.00 · 含上次估值", { exact: true })
    .waitFor();
  assert.deepEqual(await legendRow("ETH").locator("b, em").allTextContents(), [
    "$600.00",
    "60.00%",
  ]);
  await page.getByText("按钱包", { exact: true }).click();
  const partialWallet = legendRow("资金");
  await partialWallet.getByText("$500.00", { exact: true }).waitFor();
  await partialWallet.getByText("已估值小计", { exact: true }).waitFor();
  assert.equal(await partialWallet.locator("em").innerText(), "—");
  await openDistribution.press("Enter");
  const pricedAccount = accountRow("合成 OKX 主账户 · OKX");
  await pricedAccount.getByText("已采集估值不全", { exact: true }).waitFor();
  assert.equal(
    await pricedAccount.getByText("已估值小计", { exact: true }).count(),
    2,
  );
  assert.doesNotMatch(await pricedAccount.innerText(), /缺失钱包|沿用估值/);

  displayScenario = "fresh";
  await page.reload();
  await equity.getByRole("heading", { name: "最新权益" }).waitFor();
  await equity.getByText("$100.00", { exact: true }).waitFor();
  assert.equal(await sources.count(), 0);

  retryPhase = "waiting";
  const syncRead = (batchId = batchMissingPrice) =>
    page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === `/api/v1/sync/${batchId}`,
    );
  const waitingRead = syncRead();
  await page.getByRole("link", { name: "最新采集", exact: true }).click();
  await waitingRead;
  const syncTable = page
    .getByRole("region", { name: "采集范围" })
    .getByRole("table");
  const earnTask = syncTable.getByRole("row").filter({ hasText: "赚币" });
  await earnTask.getByText("等待重试", { exact: true }).waitFor();
  await earnTask.getByRole("cell", { name: "0", exact: true }).waitFor();
  await earnTask.getByText("交易所限频", { exact: true }).waitFor();
  await earnTask.getByText("2026-11-16 14:20:00", { exact: true }).waitFor();

  retryPhase = "requesting";
  const retryRead = syncRead();
  await page.clock.runFor(1100);
  await retryRead;
  await earnTask.getByText("重试中", { exact: true }).waitFor();
  await earnTask.getByRole("cell", { name: "1", exact: true }).waitFor();
  assert.equal(await earnTask.locator("time").count(), 0);

  retryPhase = null;
  const completeRead = syncRead();
  await page.clock.runFor(1100);
  await completeRead;
  await earnTask.getByText("采集成功", { exact: true }).waitFor();
  await earnTask.getByText("交易所限频", { exact: true }).waitFor();
  assert.equal(await earnTask.locator("time").count(), 0);
  latest = batchB;
  completedSyncRows.set(batchB, [
    {
      ...retryStatus(null, batchB),
      wallet: "funding",
      state: "failed",
      reason: "connection_interrupted",
      retryReason: "connection_interrupted",
      retryStage: "funding_balance",
      retryPage: 2,
    },
  ]);
  await page
    .getByRole("combobox", { name: "账号范围", exact: true })
    .press("Enter");
  await page
    .locator(".ant-select-dropdown:visible")
    .getByText("合成账号 · 币安", { exact: true })
    .click();
  const fundingTask = syncTable
    .getByRole("row")
    .filter({ has: page.getByRole("cell", { name: "资金", exact: true }) });
  await fundingTask.getByText("采集失败", { exact: true }).waitFor();
  await fundingTask
    .getByText("交易所连接中断或响应未收全 · 资金余额 · 第 2 页", {
      exact: true,
    })
    .waitFor();
  await fundingTask
    .getByText("交易所连接中断或响应未收全", { exact: true })
    .waitFor();
  assert.equal(await earnTask.count(), 0);

  trackedBatch = anotherTrackedBatch;
  retryPhase = "waiting";
  const anotherWaitingRead = syncRead(anotherTrackedBatch);
  await page.clock.runFor(5100);
  await anotherWaitingRead;
  await earnTask.getByText("等待重试", { exact: true }).waitFor();
  latest = batchA;
  completedSyncRows.set(batchA, [
    {
      ...retryStatus(null, batchA),
      wallet: "spot",
      retryReason: null,
      retryCount: 0,
    },
  ]);
  retryPhase = null;
  const nextLatestStatus = syncRead(batchA);
  await page.clock.runFor(1100);
  await nextLatestStatus;
  const spotTask = syncTable.getByRole("row").filter({ hasText: "现货" });
  await spotTask.getByText("采集成功", { exact: true }).waitFor();
  assert.equal(await earnTask.count(), 0);
  assert.equal(await fundingTask.count(), 0);

  await page.reload();
  const successDetails = page
    .getByRole("region", { name: "采集范围" })
    .locator("summary")
    .filter({ hasText: "1 项采集成功" });
  await successDetails.waitFor();
  assert.equal(await syncTable.isVisible(), false);
  await successDetails.click();
  await spotTask.getByText("采集成功", { exact: true }).waitFor();
  await spotTask.getByRole("cell", { name: "0", exact: true }).waitFor();

  console.log(
    "Dashboard account fallback, valuation sources, collection retry, isolation, refresh triggers, amount visibility, allocation, and position coverage passed.",
  );
} finally {
  await browser.close();
}
