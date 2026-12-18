import assert from "node:assert/strict";
import { mkdir, readFile } from "node:fs/promises";
import { createServer } from "node:http";
import { join } from "node:path";
import { chromium } from "playwright-core";

const pages = [
  ["/", "资产分析"],
  ["/latest", "最新采集"],
  ["/accounts", "账号管理"],
  ["/security", "登录安全"],
];
const browser = await chromium.launch({
  executablePath:
    process.env.CHROME_BIN ||
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
});
const page = await browser.newPage({ viewport: { width: 390, height: 844 } });
page.setDefaultTimeout(5000);
const navigation = page.getByRole("navigation", { name: "工作台导航" });
const logout = page.getByRole("banner").getByRole("button", { name: "退出登录" });
const link = (name) => navigation.getByRole("link", { name, exact: true });
const heading = (name) =>
  page.getByRole("heading", { name, exact: true, level: 1 });
const dist = new URL("../dist/", import.meta.url);
const screenshots = process.env.BIFROST_SHELL_SCREENSHOTS;
const account = {
  id: "00000000-0000-4000-8000-000000000001",
  alias: "合成账号",
  provider: "binance",
  providerName: "币安",
  wallets: ["spot", "funding", "earn", "usdm"],
  enabledFrom: "2026-11-16T00:00:00+08:00",
  disabledAt: null,
};
const requests = [];
let mode = "readonly";
let capabilityFailure = 0;
let finishCapabilities;
let waitForCapabilities;

async function capture(name) {
  if (!screenshots) return;
  await mkdir(screenshots, { recursive: true });
  await page.screenshot({
    path: join(screenshots, name + ".png"),
    animations: "disabled",
  });
}

// 用回环服务承载正式产物和合成响应，原生新标签页也走实际 HTTP 导航。
function writeJSON(response, body, status = 200) {
  response.writeHead(status, { "Content-Type": "application/json" });
  response.end(JSON.stringify(body));
}

const server = createServer(async (request, response) => {
  const url = new URL(request.url, "http://localhost");
  const { pathname } = url;
  const { method } = request;
  if (pathname.startsWith("/api/")) requests.push([method, pathname]);
  switch (pathname) {
    case "/api/v1/capabilities":
      await waitForCapabilities;
      return capabilityFailure
        ? writeJSON(response, { code: "unavailable" }, capabilityFailure)
        : writeJSON(response, { mode });
    case "/api/v1/accounts":
      return writeJSON(response, [
        { ...account, features: { tradeReplay: mode === "readonly" } },
      ]);
    case "/api/v1/auth/logout":
      if (method !== "POST")
        return writeJSON(response, { code: "method_not_allowed" }, 405);
      capabilityFailure = 401;
      return response.writeHead(204).end();
    case "/api/v1/accounts/providers":
    case "/api/v1/auth/passkeys":
    case "/api/v1/sync/active":
      return writeJSON(response, []);
    case "/api/v1/overview":
      return writeJSON(
        response,
        { code: "no_snapshot", message: "暂无采集快照" },
        404,
      );
    case "/api/v1/display-precision":
      return writeJSON(response, {
        cashDigits: { USD: 2 },
        holdingQuotePreference: [],
        markets:
          url.searchParams.get("exchange") === "okx"
            ? {}
            : { spot: [], usdm: [] },
      });
  }

  if (pages.some(([path]) => path === pathname)) {
    const html = await readFile(new URL("index.html", dist));
    return response
      .writeHead(200, { "Content-Type": "text/html; charset=utf-8" })
      .end(html);
  }

  if (/^\/assets\/[\w.-]+$/.test(pathname)) {
    const asset = await readFile(new URL(pathname.slice(1), dist)).catch(
      () => null,
    );
    if (asset) {
      const contentType = pathname.endsWith(".js")
        ? "text/javascript"
        : pathname.endsWith(".css")
          ? "text/css"
          : "image/png";
      return response
        .writeHead(200, { "Content-Type": contentType })
        .end(asset);
    }
  }
  return response.writeHead(404).end();
});
await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
const origin = `http://127.0.0.1:${server.address().port}`;

try {
  await page.goto(origin + "/");
  await heading("资产分析").waitFor();
  assert.deepEqual(
    await navigation.getByRole("link").allTextContents(),
    pages.map(([, name]) => name),
  );
  assert.equal(
    await page.getByRole("link", { name: "Bifrost 资产工作台" }).count(),
    0,
  );
  assert.equal(
    await navigation.evaluate(
      (nav) => getComputedStyle(nav.closest("header")).backgroundColor,
    ),
    "rgb(255, 255, 255)",
  );
  assert.equal(
    await link("资产分析").evaluate((anchor) => getComputedStyle(anchor).color),
    "rgb(53, 100, 197)",
  );
  for (const [path, name] of pages) {
    assert.equal(await link(name).getAttribute("href"), path);
  }
  for (const [path, name] of pages.slice(1)) {
    await link(name).focus();
    await page.keyboard.press("Enter");
    await page.waitForURL(origin + path);
    await heading(name).waitFor();
    await page.waitForFunction(() =>
      Boolean(document.activeElement?.closest("main")),
    );
    assert.equal(await link(name).getAttribute("aria-current"), "page");
  }
  await page.goBack();
  await heading("账号管理").waitFor();
  await page.goForward();
  await heading("登录安全").waitFor();
  for (const [path, name] of pages) {
    await page.goto(origin + path);
    await page.reload();
    await heading(name).waitFor();
    assert.equal(await link(name).getAttribute("aria-current"), "page");
    if (path === "/accounts")
      await page.getByRole("link", { name: "持仓变动" }).waitFor();
  }

  const [opened] = await Promise.all([
    page.context().waitForEvent("page"),
    link("最新采集").click({ button: "middle" }),
  ]);
  await opened.waitForURL(origin + "/latest", {
    waitUntil: "commit",
    timeout: 5000,
  });
  assert.equal(page.url(), origin + "/security");
  await opened.close();
  for (const width of [1440, 1280, 768, 390]) {
    await page.setViewportSize({ width, height: 844 });
    await page.goto(origin + "/");
    await heading("资产分析").waitFor();
    assert(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth,
      ),
    );
    assert.equal(
      await navigation.evaluate(
        (nav) => getComputedStyle(nav.closest("header")).position,
      ),
      "sticky",
    );
    assert.equal(await logout.innerText(), width <= 760 ? "退出" : "退出登录");
    const navBox = await navigation.boundingBox();
    const buttonBox = await logout.boundingBox();
    assert.ok(navBox && buttonBox && buttonBox.x >= navBox.x + navBox.width);
    assert.ok(buttonBox.y + buttonBox.height <= navBox.y + navBox.height + 1);
    await capture("formal-shell-" + width);
  }
  console.log(
    "Readonly · public links, native new tab, refresh, history, keyboard focus and four widths passed.",
  );

  const gate = Promise.withResolvers();
  let attempts = 0;
  await page.route("**/api/v1/auth/logout", async (route) => {
    assert.equal(route.request().method(), "POST");
    attempts++;
    await gate.promise;
    await route.fulfill({ status: attempts === 1 ? 503 : 401 });
  });
  await logout.evaluate((button) => {
    button.click();
    button.click();
  });
  await link("登录安全").click();
  await heading("登录安全").waitFor();
  const pendingButtons = page.getByRole("button", { name: "退出中…" });
  assert.equal(await pendingButtons.count(), 2);
  assert(await pendingButtons.first().isDisabled());
  assert(await pendingButtons.last().isDisabled());
  gate.resolve();
  await page.getByRole("alert").filter({ hasText: "退出登录失败，请重试。" }).waitFor();
  assert.equal(attempts, 1);
  await logout.click();
  await heading("登录工作区").waitFor();
  assert.equal(attempts, 2);
  assert.equal(await navigation.count(), 0);
  await page.unroute("**/api/v1/auth/logout");

  mode = "synthetic";
  requests.length = 0;
  await page.goto(origin + "/accounts");
  await page.getByRole("textbox", { name: "别名 合成账号" }).waitFor();
  assert.deepEqual(
    await navigation.getByRole("link").allTextContents(),
    pages.map(([, name]) => name),
  );
  assert.equal(await page.getByRole("link", { name: "持仓变动" }).count(), 0);
  await page.goto(origin + "/latest?tab=replay");
  await page.getByRole("button", { name: "立即采集" }).waitFor();
  assert(!requests.some(([, path]) => /replay|trades/.test(path)));
  console.log(
    "Synthetic · all top-level links and the collection controls remain available, with replay unavailable.",
  );

  mode = "snapshot";
  for (const path of ["/", "/accounts", "/latest?tab=replay"]) {
    requests.length = 0;
    await page.goto(origin + path);
    await heading("最新采集").waitFor();
    assert.deepEqual(await navigation.getByRole("link").allTextContents(), [
      "最新采集",
      "登录安全",
    ]);
    assert.equal(await link("最新采集").getAttribute("aria-current"), "page");
    assert.equal(
      await page.getByRole("button", { name: "立即采集" }).count(),
      0,
    );
    assert(
      !requests.some(([, endpoint]) =>
        /\/(accounts|refresh|sync|.*replay|.*trades)(\/|$)/.test(endpoint),
      ),
    );
  }
  await link("登录安全").click();
  await heading("登录安全").waitFor();
  await logout.click();
  await heading("登录工作区").waitFor();
  await page.goBack();
  await heading("登录工作区").waitFor();
  assert.equal(await navigation.count(), 0);
  console.log(
    "Snapshot · restricted direct URLs resolve to Latest without collection or replay requests; logout protects Back.",
  );

  requests.length = 0;
  await page.goto(origin + "/accounts");
  await heading("登录工作区").waitFor();
  assert.equal(page.url(), origin + "/accounts");
  assert.equal(await navigation.count(), 0);
  assert(
    requests.length > 0 &&
      requests.every(([, path]) => path === "/api/v1/capabilities"),
  );
  await capture("shell-unauthenticated");

  requests.length = 0;
  capabilityFailure = 503;
  waitForCapabilities = new Promise((resolve) => {
    finishCapabilities = resolve;
  });
  await page.goto(origin + "/security");
  await page.getByRole("status").getByText("正在读取工作区…").waitFor();
  assert.equal(await navigation.count(), 0);
  assert(requests.every(([, path]) => path === "/api/v1/capabilities"));
  await capture("shell-loading");
  finishCapabilities();
  await page.getByRole("alert").getByText("工作区读取失败").waitFor();
  assert.equal(await navigation.count(), 0);
  assert(requests.every(([, path]) => path === "/api/v1/capabilities"));
  await capture("shell-capabilities-error");
  capabilityFailure = 0;
  mode = "readonly";
  await page.getByRole("button", { name: "重新读取" }).click();
  await heading("登录安全").waitFor();
  await logout.waitFor();
  assert.equal(page.url(), origin + "/security");
  console.log(
    "Session · 401, pending capability read, 503 and retry guard protected requests and preserve the requested URL.",
  );
} finally {
  finishCapabilities?.();
  await browser.close();
  await new Promise((resolve) => server.close(resolve));
}
