import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";

const origin = "http://bifrost.test";
const today = "2026-11-01";
const yesterday = "2026-10-31";
const observedAt = "2026-10-31T16:05:00Z";
const batchId = "00000000-0000-4000-8000-000000000001";
const coverage = { quality: "complete", reasons: [] };
const screenshotDir = process.env.BIFROST_HISTORY_SCREENSHOTS;
const scopeChange = "日初和期末的采集范围不同";
const noPositiveOpening = "期初权益非正，无法计算收益率";
const account = {
  id: "00000000-0000-4000-8000-000000000002",
  alias: "合成账号",
  provider: "binance",
  providerName: "币安",
  wallets: ["spot", "funding", "earn", "usdm"],
  enabledFrom: "2026-10-01T00:00:00+08:00",
  disabledAt: null,
};
const days = [
  {
    date: "2026-10-26",
    openingUsd: "100",
    closingUsd: "100",
    assetChangeUsd: "0",
    pnlUsd: "0",
    returnRate: "0",
    returnMissingReason: null,
  },
  {
    date: "2026-10-28",
    openingUsd: "0",
    closingUsd: "100.125",
    assetChangeUsd: "100.125",
    pnlUsd: "100.125",
    returnRate: null,
    returnMissingReason: noPositiveOpening,
  },
  {
    date: "2026-10-30",
    openingUsd: null,
    closingUsd: null,
    assetChangeUsd: null,
    pnlUsd: null,
    returnRate: null,
    returnMissingReason: "日终权益不完整",
  },
  {
    date: yesterday,
    openingUsd: "200.125",
    closingUsd: "250.125",
    assetChangeUsd: "50",
    pnlUsd: "50",
    returnRate: "0.249843847595253",
    returnMissingReason: null,
  },
  {
    date: today,
    observedAt,
    openingUsd: "250.125",
    closingUsd: "301.375",
    assetChangeUsd: "25",
    pnlUsd: "25",
    returnRate: "0.10",
    equityScopeChanged: true,
    newAccountIds: [account.id],
    returnMissingReason: null,
  },
].map((day) => ({ observedAt: null, netFlowUsd: null, coverage, ...day }));

const requests = [];
const failedPaths = new Set();
let accountsGate;
let calendarGate;
let scopeChanged = true;

function dailyRows() {
  if (scopeChanged) return days;
  return days.map((day) =>
    day.date === today
      ? {
          ...day,
          assetChangeUsd: "51.25",
          pnlUsd: "51.25",
          returnRate: "0.2048975512244",
          equityScopeChanged: false,
          newAccountIds: [],
        }
      : day,
  );
}

async function capture(page, name, fullPage = true) {
  if (!screenshotDir) return;
  await mkdir(screenshotDir, { recursive: true });
  await page.screenshot({
    path: join(screenshotDir, name + ".png"),
    fullPage,
    animations: "disabled",
  });
}

async function checkWidths(page, name) {
  for (const [width, height] of [
    [1440, 1000],
    [1280, 960],
    [768, 1024],
    [390, 844],
  ]) {
    await page.setViewportSize({ width, height });
    await page.evaluate(async () => {
      window.scrollTo(0, 0);
      await document.fonts.ready;
      await new Promise((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(resolve)),
      );
    });
    assert.equal(
      await page.evaluate(() => document.documentElement.scrollWidth),
      width,
      name + " at " + width + "px",
    );
    await capture(page, name + "-" + width);
  }
}

const browser = await chromium.launch({
  executablePath:
    process.env.CHROME_BIN ||
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
});

try {
  const page = await browser.newPage({
    timezoneId: "America/Los_Angeles",
    viewport: { width: 390, height: 844 },
  });
  page.setDefaultTimeout(8000);
  await page.clock.setFixedTime(new Date(observedAt));
  await page.route(origin + "/**", async (route) => {
    const { pathname, searchParams } = new URL(route.request().url());
    if (pathname.startsWith("/api/v1/"))
      requests.push({ pathname, searchParams });
    if (
      pathname === "/api/v1/calendar" &&
      searchParams.get("month") === "2026-10" &&
      calendarGate
    ) {
      await calendarGate.promise;
    }
    if (pathname === "/api/v1/accounts" && accountsGate) {
      await accountsGate.promise;
    }
    if (failedPaths.has(pathname)) {
      return route.fulfill({ status: 503, json: { code: "read_failed" } });
    }
    if (searchParams.get("basis") === "day_close") {
      const closedDays = dailyRows().filter((day) => day.date < today);
      if (pathname === "/api/v1/performance") {
        const range = Number(searchParams.get("days"));
        const dates = Array.from({ length: range }, (_, index) => {
          const date = new Date(yesterday + "T00:00:00Z");
          date.setUTCDate(date.getUTCDate() - range + index + 1);
          return date.toISOString().slice(0, 10);
        });
        const missing = closedDays.find(
          ({ closingUsd }) => closingUsd === null,
        );
        return route.fulfill({
          json: {
            from: dates[0],
            to: yesterday,
            days: dates.map(
              (date) =>
                closedDays.find((day) => day.date === date) ?? {
                  ...missing,
                  date,
                },
            ),
            pnlUsd: "50",
            netFlowUsd: null,
            returnRate: "0.25",
            coverage,
          },
        });
      }
      const month = searchParams.get("month");
      const currentMonth = today.startsWith(month);
      return route.fulfill({
        json: {
          month,
          days: currentMonth
            ? [
                {
                  date: today,
                  observedAt: null,
                  openingUsd: null,
                  closingUsd: null,
                  assetChangeUsd: null,
                  netFlowUsd: null,
                  pnlUsd: null,
                  returnRate: null,
                  returnMissingReason: "北京时间当天尚未结束",
                  coverage: { quality: "unavailable", reasons: [] },
                },
              ]
            : closedDays,
          recordedPnlSumUsd: currentMonth ? null : "150.125",
          recordedChangeSumUsd: currentMonth ? null : "150.125",
          pnlDays: currentMonth ? 0 : 3,
          changeDays: currentMonth ? 0 : 3,
          coverage,
        },
      });
    }
    switch (pathname) {
      case "/api/v1/capabilities":
        return route.fulfill({ json: { mode: "synthetic" } });
      case "/api/v1/accounts":
        return route.fulfill({ json: [account] });
      case "/api/v1/overview":
        return route.fulfill({
          json: {
            batchId,
            observedAt,
            totalUsd: "301.375",
            pricedSubtotalUsd: "301.375",
            accountRows: [],
            allocation: [],
            symbols: [],
            coverage,
          },
        });
      case "/api/v1/performance":
        return route.fulfill({
          json: {
            from: days[0].date,
            to: today,
            days: [
              ...dailyRows(),
              ...["2026-10-27", "2026-10-29"].map((date) => ({
                ...days.find((day) => day.date === "2026-10-30"),
                date,
              })),
            ].sort((left, right) => left.date.localeCompare(right.date)),
            pnlUsd: scopeChanged ? null : "201.375",
            netFlowUsd: null,
            returnRate: scopeChanged ? null : "2.01375",
            coverage: scopeChanged
              ? { quality: "partial", reasons: [scopeChange] }
              : coverage,
          },
        });
      case "/api/v1/calendar": {
        const month = searchParams.get("month");
        return route.fulfill({
          json: {
            month,
            days: dailyRows().filter((day) => day.date.startsWith(month)),
            recordedPnlSumUsd:
              month === "2026-11" ? dailyRows().at(-1).pnlUsd : "150.125",
            recordedChangeSumUsd:
              month === "2026-11" ? dailyRows().at(-1).pnlUsd : "150.125",
            pnlDays: month === "2026-11" ? 1 : 3,
            changeDays: month === "2026-11" ? 1 : 3,
            coverage,
          },
        });
      }
      case "/api/v1/calendar/" + today:
        return route.fulfill({ json: dailyRows().at(-1) });
      case "/":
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

  await page.goto(origin);
  const todayButton = page.getByRole("button", {
    name: today + " 每日盈亏 +25.00 USD 进行中",
  });
  await todayButton.press("Enter");
  const dialog = page.getByRole("dialog", { name: /每日明细/ });
  const previousDay = dialog.getByRole("button", { name: "前一天" });
  const nextDay = dialog.getByRole("button", { name: "后一天" });
  await dialog.getByText("$301.38", { exact: true }).waitFor();
  assert.equal(await nextDay.isDisabled(), true);
  await previousDay.click();
  await page.getByRole("dialog", { name: yesterday + " · 每日明细" }).waitFor();
  await dialog.getByText("$250.13", { exact: true }).waitFor();
  await nextDay.click();
  await page.getByRole("dialog", { name: today + " · 每日明细" }).waitFor();
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  await todayButton.and(page.locator(":focus")).waitFor();
  console.log(
    "Adjacent dates across the Beijing month boundary and focus restoration passed.",
  );

  const performancePath = "/api/v1/performance";
  failedPaths.add(performancePath);
  await page.getByText("7 天", { exact: true }).click();
  const trend = page.getByRole("region", { name: "资产走势" });
  await trend.getByText("收益走势读取失败").waitFor();
  await todayButton.waitFor();
  await page
    .getByText(/新增账号 合成账号.*暂未计入当日资产变化和盈亏/, {
      exact: false,
    })
    .first()
    .waitFor();
  const beforeRetry = requests.length;
  failedPaths.delete(performancePath);
  await trend.getByRole("button", { name: "重新读取" }).click();
  await page.getByRole("group", { name: "资产走势，最近 7 天" }).waitFor();
  assert.deepEqual(
    requests.slice(beforeRetry).map(({ pathname }) => pathname),
    [performancePath],
  );
  await todayButton.waitFor();
  console.log(
    "Retrying a failed performance window preserves the calendar and the pinned batch.",
  );

  await trend.getByText(scopeChange, { exact: true }).waitFor();
  for (const label of ["区间盈亏", "区间收益率", "区间净流入"]) {
    const reading = trend.getByText(label, { exact: true }).locator("..");
    await reading.getByText("—", { exact: true }).waitFor();
  }
  await trend.getByText("90 天", { exact: true }).click();
  const chart = page.getByRole("group", { name: "资产走势，最近 90 天" });
  await chart.press("End");
  assert.match(
    await chart.getByRole("status").innerText(),
    /\$301\.38.*进行中.*采集范围不同/,
  );
  assert.equal(
    requests
      .findLast(({ pathname }) => pathname === performancePath)
      .searchParams.get("days"),
    "90",
  );

  const calendarPath = "/api/v1/calendar";
  const calendar = page.getByRole("article", { name: "每日盈亏日历" });
  const todayPath = calendarPath + "/" + today;
  failedPaths.add(calendarPath);
  calendarGate = Promise.withResolvers();
  await calendar.getByRole("button", { name: "上个月" }).click();
  await calendar.getByText("正在读取日历…").waitFor();
  await chart.waitFor();
  calendarGate.resolve();
  calendarGate = undefined;
  await calendar.getByText("日历读取失败").waitFor();
  await capture(page, "formal-calendar-error-390");
  const beforeCalendarRetry = requests.length;
  failedPaths.delete(calendarPath);
  await calendar.getByRole("button", { name: "重新读取" }).click();
  const yesterdayButton = calendar.getByRole("button", {
    name: yesterday + " 每日盈亏 +50.00 USD",
  });
  await yesterdayButton.waitFor();
  assert.deepEqual(
    requests.slice(beforeCalendarRetry).map(({ pathname }) => pathname),
    [calendarPath],
  );
  const gapButton = calendar.getByRole("button", {
    name: "2026-10-30 每日盈亏 无数据",
  });
  await yesterdayButton.press("ArrowLeft");
  await gapButton.and(page.locator(":focus-visible")).waitFor();
  await gapButton.press("Enter");
  await dialog.getByText("日终权益不完整").waitFor();
  await previousDay.click();
  await dialog.getByText("当日暂无明细").waitFor();
  await previousDay.click();
  await dialog.getByText(noPositiveOpening, { exact: true }).waitFor();
  await dialog
    .getByText("当日收益率", { exact: true })
    .locator("..")
    .getByText("—", { exact: true })
    .waitFor();
  await dialog.getByText("+100.13", { exact: true }).first().waitFor();
  await page.keyboard.press("Escape");
  await gapButton.and(page.locator(":focus")).waitFor();

  const pnlMetric = trend.getByRole("button", { name: "每日收益额" });
  await pnlMetric.click();
  await page.getByRole("button", { name: "隐藏金额和数量" }).click();
  await trend
    .getByRole("button", { name: "每日收益率", pressed: true })
    .press("Enter");
  await calendar
    .getByRole("button", { name: /^2026-10-31 当日收益率/ })
    .getByText("+24.98%")
    .waitFor();
  assert.equal(await calendar.getByText("已记录日合计").count(), 0);
  await calendar.getByRole("button", { name: "下个月" }).click();
  const percentToday = calendar.getByRole("button", {
    name: today + " 当日收益率 +10.00% 进行中",
  });
  await percentToday.press("Enter");
  await dialog.getByText("+10.00%", { exact: true }).waitFor();
  assert.doesNotMatch(await dialog.ariaSnapshot(), /301\.38|250\.13|\+25\.00/);
  await dialog.getByText("****", { exact: true }).first().waitFor();
  await capture(page, "formal-hidden-detail-390", false);
  await page.keyboard.press("Escape");
  await percentToday.and(page.locator(":focus")).waitFor();
  await page.getByRole("button", { name: "显示金额和数量" }).click();
  await trend
    .getByRole("button", { name: "每日收益额", pressed: true })
    .waitFor();
  await todayButton.waitFor();

  failedPaths.add(todayPath);
  await page.reload();
  const todayFailure = page
    .getByRole("alert")
    .filter({ hasText: "今日明细读取失败" });
  await todayFailure.waitFor();
  await todayButton.waitFor();
  await page.getByRole("group", { name: "资产走势，最近 30 天" }).waitFor();
  const beforeTodayRetry = requests.length;
  failedPaths.delete(todayPath);
  await todayFailure.getByRole("button", { name: "重新读取" }).click();
  await todayFailure.waitFor({ state: "hidden" });
  await page
    .getByText(/新增账号 合成账号.*暂未计入当日资产变化和盈亏/)
    .waitFor();
  assert.deepEqual(
    requests.slice(beforeTodayRetry).map(({ pathname }) => pathname),
    [todayPath],
  );
  for (const { pathname, searchParams } of requests) {
    if (/^\/api\/v1\/(?:calendar|performance)/.test(pathname)) {
      assert.equal(searchParams.get("batchId"), batchId);
      assert.equal(searchParams.get("basis"), "latest");
    }
  }

  scopeChanged = false;
  await page.reload();
  await trend.getByText("+201.38 USD", { exact: true }).waitFor();
  await trend.getByText("+201.38%", { exact: true }).waitFor();
  const stableChart = page.getByRole("group", { name: "资产走势，最近 30 天" });
  await stableChart.press("End");
  await stableChart.press("ArrowLeft");
  await stableChart.press("ArrowLeft");
  assert.match(
    await stableChart.getByRole("status").innerText(),
    /2026-10-30.*暂无日终权益/,
  );
  await calendar.getByRole("button", { name: "上个月" }).click();
  await yesterdayButton.waitFor();
  await checkWidths(page, "formal");
  await yesterdayButton.press("Enter");
  await dialog.getByText("$250.13", { exact: true }).waitFor();
  assert.equal(
    await dialog.evaluate(
      ({ scrollHeight, clientHeight }) => scrollHeight <= clientHeight,
    ),
    true,
  );
  await capture(page, "formal-detail-390", false);
  await page.keyboard.press("Escape");

  const overviewPath = "/api/v1/overview";
  failedPaths.add(overviewPath);
  failedPaths.add(todayPath);
  scopeChanged = true;
  const beforeOverviewFailure = requests.length;
  await page.reload();
  const overviewFailure = page
    .getByRole("alert")
    .filter({ hasText: "最新采集读取失败" });
  await overviewFailure.waitFor();
  await todayFailure.waitFor();
  await stableChart.waitFor();
  const fallbackReads = requests.slice(beforeOverviewFailure);
  assert.deepEqual(
    fallbackReads
      .filter(
        ({ searchParams }) =>
          searchParams.get("basis") === "latest" &&
          !searchParams.has("batchId"),
      )
      .map(({ pathname }) => pathname)
      .filter((pathname) => pathname !== overviewPath),
    [todayPath],
    "Only one history endpoint may select today's batch when the overview fails",
  );
  await stableChart.press("End");
  assert.match(await stableChart.getByRole("status").innerText(), /2026-10-31/);
  const fallbackSummary = trend.getByLabel("近 30 天收益摘要");
  await fallbackSummary.getByText("+50.00 USD", { exact: true }).waitFor();
  await fallbackSummary.getByText("+25.00%", { exact: true }).waitFor();
  await trend.getByText("区间摘要 2026-10-02 — 2026-10-31").waitFor();
  await calendar.getByRole("button", { name: "上个月" }).click();
  await yesterdayButton.press("Enter");
  await dialog.getByText("$250.13", { exact: true }).waitFor();
  await page.keyboard.press("Escape");
  await calendar.getByRole("button", { name: "下个月" }).click();
  await calendar.getByText("已结束日合计").waitFor();

  const unavailableToday = calendar
    .getByRole("button", { name: today + " 每日盈亏 无数据 进行中" })
    .and(page.locator("button:enabled"));
  await unavailableToday.press("Enter");
  const todayDialog = page.getByRole("dialog", { name: today + " · 每日明细" });
  const dialogFailure = todayDialog
    .getByRole("alert")
    .filter({ hasText: "今日明细读取失败" });
  assert.doesNotMatch(await todayDialog.innerText(), /今日权益不完整/);
  await dialogFailure.waitFor();
  await capture(page, "formal-today-detail-error-390", false);

  const beforeFallbackTodayRetry = requests.length;
  failedPaths.delete(todayPath);
  await dialogFailure.getByRole("button", { name: "重新读取" }).click();
  await todayDialog.getByText("$301.38", { exact: true }).waitFor();
  await todayDialog.getByText("+25.00", { exact: true }).first().waitFor();
  assert.equal(await dialogFailure.count(), 0);
  await page.keyboard.press("Escape");
  await todayButton.and(page.locator(":focus")).waitFor();
  await pnlMetric.click();
  const fallbackChart = page.getByRole("group", {
    name: "每日收益额，最近 30 天",
  });
  await fallbackChart.press("End");
  assert.match(
    await fallbackChart.getByRole("status").innerText(),
    /2026-11-01.*\+25\.00.*进行中/,
  );
  assert.doesNotMatch(await fallbackSummary.innerText(), /50\.00|25\.00%/);
  assert.equal(
    await fallbackSummary.getByText("—", { exact: true }).count(),
    3,
  );
  await trend.getByText("2026-10-03 — 2026-11-01", { exact: true }).waitFor();
  await trend.getByText("暂无含今日的区间汇总").waitFor();
  await fallbackChart.press("Home");
  assert.match(
    await fallbackChart.getByRole("status").innerText(),
    /2026-10-03/,
  );
  await calendar
    .getByText("已结束日合计")
    .getByText("—", { exact: true })
    .waitFor();
  assert.deepEqual(
    requests.slice(beforeFallbackTodayRetry).map(({ pathname }) => pathname),
    [todayPath],
  );
  await overviewFailure.waitFor();
  await checkWidths(page, "formal-fallback");

  failedPaths.delete(overviewPath);
  const beforeOverviewRetry = requests.length;
  await overviewFailure.getByRole("button", { name: "重新读取" }).click();
  await overviewFailure.waitFor({ state: "hidden" });
  await todayButton.waitFor();
  await fallbackChart.waitFor();
  assert.equal(await trend.getByText("暂无含今日的区间汇总").count(), 0);
  await trend.getByText(scopeChange, { exact: true }).waitFor();
  const recovered = requests
    .slice(beforeOverviewRetry)
    .filter(({ pathname }) =>
      [performancePath, calendarPath, todayPath].includes(pathname),
    );
  assert.equal(recovered.length, 3);
  for (const { searchParams } of recovered) {
    assert.equal(searchParams.get("batchId"), batchId);
    assert.equal(searchParams.get("basis"), "latest");
  }
  console.log("总览失败时仅一次自动选批，保留历史、同日读数及独立重试。");

  failedPaths.add(calendarPath);
  failedPaths.add(todayPath);
  await page.reload();
  await todayFailure.waitFor();
  const calendarFailure = calendar.getByText("日历读取失败", { exact: true });
  await calendarFailure.waitFor();
  const calendarGrid = calendar.getByRole("group", { name: "2026 年 11 月" });
  const dayButtons = calendarGrid.getByRole("button");
  assert.equal(await dayButtons.and(page.locator(":enabled")).count(), 1);
  assert.equal(await dayButtons.and(page.locator('[tabindex="0"]')).count(), 1);
  await calendar.getByRole("button", { name: "重新读取" }).focus();
  await page.keyboard.press("Tab");
  await unavailableToday.and(page.locator(":focus")).waitFor();
  await page.keyboard.press("ArrowRight");
  await unavailableToday.and(page.locator(":focus")).waitFor();
  await page.keyboard.press("Enter");
  await dialogFailure.waitFor();
  const beforeCombinedFailureRetry = requests.length;
  failedPaths.delete(todayPath);
  await dialogFailure.getByRole("button", { name: "重新读取" }).press("Enter");
  await todayDialog.getByText("$301.38", { exact: true }).waitFor();
  assert.deepEqual(
    requests.slice(beforeCombinedFailureRetry).map(({ pathname }) => pathname),
    [todayPath],
  );
  await page.keyboard.press("Escape");
  await todayButton.and(page.locator(":focus")).waitFor();
  await calendarFailure.waitFor();

  const accountsPath = "/api/v1/accounts";
  failedPaths.delete(calendarPath);
  failedPaths.add(accountsPath);
  accountsGate = Promise.withResolvers();
  const accountsRequest = page.waitForRequest(origin + accountsPath);
  await page.reload();
  await accountsRequest;
  await page.getByText("正在读取看板…", { exact: true }).waitFor();
  const currentDay = calendarGrid.getByRole("button", {
    name: new RegExp("^" + today + " "),
  });
  await currentDay.waitFor();
  assert.equal(await currentDay.isDisabled(), true, "Accounts still loading");

  accountsGate.resolve();
  accountsGate = undefined;
  const accountsFailure = page
    .getByRole("alert")
    .filter({ hasText: "账号列表读取失败" });
  await accountsFailure.waitFor();
  await todayButton.waitFor();
  assert.equal(await todayButton.isDisabled(), true, "Accounts read failed");
  assert.equal(await dialog.count(), 0);

  failedPaths.delete(accountsPath);
  await accountsFailure.getByRole("button", { name: "重新读取" }).click();
  await accountsFailure.waitFor({ state: "hidden" });
  await todayButton.click();
  await todayDialog.getByText("$301.38", { exact: true }).waitFor();
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  console.log("账号列表等待和读取失败时禁用今日格，重试成功后恢复明细。");

  const preview = await browser.newPage({ offline: true });
  preview.setDefaultTimeout(8000);
  const network = [];
  preview.on("request", (request) => {
    if (/^https?:/.test(request.url())) network.push(request.url());
  });
  await preview.goto(
    new URL("../../ui-preview/dist/index.html", import.meta.url).href,
  );
  await preview.getByRole("group", { name: "资产走势，最近 30 天" }).waitFor();
  await checkWidths(preview, "preview");
  const amountReadout = preview
    .getByRole("article", { name: "每日盈亏日历" })
    .getByText("+1,162.18", { exact: true });
  const lines = await amountReadout.evaluate((element) => {
    const range = document.createRange();
    range.selectNodeContents(element);
    return range.getClientRects().length;
  });
  assert.equal(lines, 1, "A four-digit daily amount fits at 390px");
  const previewDay = preview.getByRole("button", {
    name: /^2026-11-16 每日盈亏/,
  });
  await previewDay.press("Enter");
  const previewDialog = preview.getByRole("dialog", { name: /每日明细/ });
  await previewDialog.getByRole("button", { name: "前一天" }).click();
  await previewDialog.getByText("期末资产", { exact: true }).waitFor();
  await preview.keyboard.press("Escape");
  await previewDay.and(preview.locator(":focus")).waitFor();
  assert.deepEqual(network, []);
  console.log(
    "Isolated calendar and today retries, interval coverage, precision, privacy, and four widths passed.",
  );
} finally {
  await browser.close();
}
