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
  let pendingAccountLookup;
  await page.route(origin + "/**", async (route) => {
    const { pathname, searchParams } = new URL(route.request().url());
    if (pathname === "/api/v1/overview") {
      assert.equal(searchParams.get("basis"), "latest");
      overviewReads++;
      const allAccounts = !searchParams.has("accountIds");
      const assetAnalysis = new URL(page.url()).pathname === "/";
      assert.equal(
        searchParams.get("excludeUnhealthy"),
        allAccounts && assetAnalysis ? "true" : null,
      );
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
      assert.equal(searchParams.get("basis"), "latest");
      assert.equal(
        searchParams.get("excludeUnhealthy"),
        searchParams.has("accountIds") ? null : "true",
      );
      const batch = searchParams.get("batchId");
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
      if (history[2])
        return route.fulfill({
          json: history[2] === today ? point : day(history[2], null),
        });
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
  const beforeInterval = dashboardReads();
  await page.clock.fastForward(15 * 60_000);
  await page.clock.runFor(100);
  assert.deepEqual(dashboardReads(), beforeInterval);
  await equity.getByText("$1,000.00", { exact: true }).waitFor();

  const nextBatchHistory = waitForHistory(batchB);
  await page.reload();
  await nextBatchHistory;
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

  const beforeMidnight = dashboardReads();
  const untilMidnight = await page.evaluate(
    (date) => Date.parse(date + "T16:00:01Z") - Date.now(),
    today,
  );
  await page.clock.fastForward(untilMidnight);
  await page.clock.runFor(100);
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
  const distribution = page.getByRole("dialog", { name: "账号资产分布 · USD" });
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
  await equity.getByRole("heading", { name: "已估值持仓合计" }).waitFor();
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
  const batchSummary = page.getByRole("region", { name: "本批资产" });
  const earnNotice = "合成 OKX 主账户 · OKX 赚币 已采集，部分资产待核对";
  const earnDetail = "合成 OKX 主账户 · OKX 赚币 BETH 余额归属待核对";
  const expectedSummary = [
    ...absentAccountIds.map(
      (id) => `同名测试账号（${id.slice(-8)}） 本批未采集`,
    ),
    earnNotice,
  ].join("；");
  await batchSummary.getByText(expectedSummary, { exact: true }).waitFor();
  const batchDiagnostic = batchSummary.getByText(earnDetail, { exact: true });
  await batchDiagnostic.waitFor({ state: "hidden" });
  await batchSummary.getByText("采集诊断", { exact: true }).click();
  await batchDiagnostic.waitFor();
  const allocation = page.getByRole("region", { name: "资产分布" });
  await allocation
    .getByRole("cell", { name: "部分覆盖", exact: true })
    .waitFor();
  await allocation
    .getByRole("cell", { name: "部分覆盖；" + earnNotice, exact: true })
    .waitFor();
  await allocation.getByText("按资产类别", { exact: true }).click();
  await allocation
    .getByRole("cell", { name: "部分覆盖；" + earnNotice, exact: true })
    .waitFor();
  assert.doesNotMatch(await allocation.innerText(), /本批未采集|同名测试账号/);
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

  console.log(
    "Dashboard account isolation, late account lookup, refresh triggers, institution history, allocation, holding categories, and overview and position coverage passed.",
  );
} finally {
  await browser.close();
}
