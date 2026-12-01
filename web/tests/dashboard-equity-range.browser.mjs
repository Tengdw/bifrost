import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";

const origin = "http://bifrost.test";
const batchId = "00000000-0000-4000-8000-000000000001";
const observedAt = "2026-11-16T05:45:00Z";
const scopeChange = "日初和期末的采集范围不同";
const coverage = { quality: "complete", reasons: [] };
const days = [
  ["10", "800", "900", "100"],
  ["11", "900", "950", "50"],
  ["12", "950", "1800", null, scopeChange],
  ["13", "1800", "1850", "50"],
  ["14", "1850", null, null, "日终权益不完整"],
  ["15", null, "0", null, "日初权益不完整"],
  ["16", "0", "2000", null, scopeChange],
].map(([date, openingUsd, closingUsd, assetChangeUsd, reason]) => ({
  date: "2026-11-" + date,
  observedAt: date === "16" ? observedAt : null,
  openingUsd,
  closingUsd,
  assetChangeUsd,
  netFlowUsd: null,
  pnlUsd: null,
  returnRate: null,
  returnMissingReason: reason ?? "尚无完整现金流覆盖，无法计算盈亏和收益率",
  coverage: reason ? { quality: "partial", reasons: [reason] } : coverage,
}));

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
  page.setDefaultTimeout(10_000);
  await page.clock.setFixedTime(new Date(observedAt));
  await page.route(origin + "/**", (route) => {
    const { pathname } = new URL(route.request().url());
    switch (pathname) {
      case "/api/v1/capabilities":
        return route.fulfill({ json: { mode: "synthetic" } });
      case "/api/v1/accounts":
        return route.fulfill({ json: [] });
      case "/api/v1/overview":
        return route.fulfill({
          json: {
            batchId,
            observedAt,
            totalUsd: "2000",
            pricedSubtotalUsd: "2000",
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
            to: days.at(-1).date,
            days,
            pnlUsd: null,
            netFlowUsd: null,
            returnRate: null,
            coverage,
          },
        });
      case "/api/v1/calendar":
        return route.fulfill({
          json: {
            month: "2026-11",
            days,
            recordedPnlSumUsd: null,
            recordedChangeSumUsd: null,
            pnlDays: 0,
            changeDays: 3,
            coverage,
          },
        });
      case "/api/v1/calendar/2026-11-16":
        return route.fulfill({ json: days.at(-1) });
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
  const chart = page.getByRole("group", { name: "资产走势，最近 30 天" });
  const svg = chart.locator("svg");
  const lines = svg.locator('path[stroke-width="2.8"]');
  await lines.first().waitFor();
  const segments = await lines.evaluateAll((paths) =>
    paths
      .flatMap((path) =>
        path
          .getAttribute("d")
          .split(/(?=M)/)
          .map((subpath) =>
            [...subpath.matchAll(/[ML]([\d.-]+)[ ,][\d.-]+/g)].map(
              ([, x]) => path.getScreenCTM().e + Number(x),
            ),
          ),
      )
      .filter((xs) => xs.length > 1),
  );
  const points = await svg
    .locator("path[transform][stroke]")
    .evaluateAll((paths) =>
      paths
        .map((path) => {
          const box = path.getBBox();
          const center = new DOMPoint(
            box.x + box.width / 2,
            box.y + box.height / 2,
          );
          const { x, y } = center.matrixTransform(path.getScreenCTM());
          return { x, y };
        })
        .sort((left, right) => left.x - right.x),
    );
  assert.equal(points.length, 6, "Only dates with known equity have markers");
  assert.deepEqual(
    segments.map((xs) => xs.map((x) => Math.round(x))),
    [
      [0, 1, 2, 3],
      [4, 5],
    ].map((pair) => pair.map((i) => Math.round(points[i].x))),
    "Equity lines bridge scope changes and break at missing dates",
  );

  await page.mouse.move(points[1].x, points[1].y);
  await svg.getByText(/2026-11-11 · 资产走势 · \$950\.00/).waitFor();
  await page.mouse.move(points[2].x, points[2].y);
  await svg
    .getByText(/2026-11-12 · 资产走势 · \$1,800\.00.*采集范围不同/)
    .waitFor();
  await page.mouse.move(points[5].x, points[5].y);
  await svg
    .getByText(/2026-11-16 · 资产走势 · \$2,000\.00.*采集范围不同/)
    .waitFor();

  const status = chart.getByRole("status");
  await chart.press("End");
  assert.match(
    await status.innerText(),
    /2026-11-16.*\$2,000\.00.*进行中.*采集范围不同/,
  );
  await chart.press("ArrowLeft");
  assert.match(await status.innerText(), /2026-11-15.*\$0\.00/);
  await chart.press("ArrowLeft");
  assert.match(await status.innerText(), /2026-11-14.*暂无日终权益/);
  await chart.press("Home");
  assert.match(await status.innerText(), /2026-11-10.*\$900\.00/);
  await chart.press("ArrowRight");
  await chart.press("ArrowRight");
  assert.match(
    await status.innerText(),
    /2026-11-12.*\$1,800\.00.*采集范围不同/,
  );

  await page.getByRole("button", { name: "每日资产变化", exact: true }).click();
  const changes = page.getByRole("group", { name: "每日资产变化，最近 30 天" });
  await changes.press("End");
  assert.match(await changes.getByRole("status").innerText(), /采集范围不同/);
  console.log(
    "Equity chart connects adjacent known values across collection scopes and preserves gaps and scope tooltips.",
  );
} finally {
  await browser.close();
}
