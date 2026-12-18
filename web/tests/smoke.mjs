// 仅用于使用独立临时数据库的 synthetic 模式。
import { chromium } from "playwright-core";
import { readFile } from "node:fs/promises";
import assert from "node:assert/strict";

const base = process.env.BIFROST_SMOKE_URL;
if (!base || !process.env.BIFROST_SMOKE_PASSWORD_FILE)
  throw Error("Set BIFROST_SMOKE_URL and BIFROST_SMOKE_PASSWORD_FILE");
const password = (
  await readFile(process.env.BIFROST_SMOKE_PASSWORD_FILE, "utf8")
).trim();
const browser = await chromium.launch({
  headless: true,
  executablePath:
    process.env.CHROME_BIN ||
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
});
const page = await browser.newPage({
  viewport: { width: 1440, height: 1000 },
});
page.setDefaultTimeout(10000);

async function checkViewports(name, controls) {
  for (const [width, height] of [
    [1440, 1000],
    [768, 1024],
    [390, 844],
  ]) {
    await page.setViewportSize({ width, height });
    await page.evaluate(async () => {
      await document.fonts.ready;
      await new Promise((resolve) => requestAnimationFrame(resolve));
    });
    assert(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth,
      ),
      name + " must fit a " + width + "px viewport",
    );
    for (const control of controls) {
      const box = await control.boundingBox();
      assert(
        box && box.width > 0 && box.x >= -1 && box.x + box.width <= width + 1,
        name + " control must fit a " + width + "px viewport: " + control,
      );
    }
  }
}

async function apiJSON(path) {
  const response = await page.request.get(base + "/api/v1/" + path);
  assert.equal(response.status(), 200, "GET " + path.split("?")[0]);
  return response.json();
}

async function dismissWithEscape(dialog) {
  await dialog.locator(":focus").waitFor();
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
}

const nav = (name) => page.getByRole("link", { name, exact: true });
const dayClose = (id) =>
  apiJSON(
    "overview?" + new URLSearchParams({ basis: "day_close", accountIds: id }),
  );
const latestBatch = (id) =>
  apiJSON(
    "overview?" + new URLSearchParams({ basis: "latest", accountIds: id }),
  );
const currentHistory = (id, batchId, options = {}) =>
  new URLSearchParams({ basis: "latest", accountIds: id, batchId, ...options });
const observedTime = new Intl.DateTimeFormat("sv-SE", {
  timeZone: "Asia/Shanghai",
  year: "numeric",
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hourCycle: "h23",
});
const amount = new Intl.NumberFormat("en-US", {
  minimumFractionDigits: 2,
  maximumFractionDigits: 2,
});
const latestTotal = page
  .getByRole("region", { name: "本批资产" })
  .locator('dt:text-is("组合总额（USD）") + dd');
const binancePrecision = (url) =>
  url.pathname === "/api/v1/display-precision" &&
  url.searchParams.get("exchange") === "binance";

const waitForPrecision = () =>
  page.waitForResponse((response) => binancePrecision(new URL(response.url())));

async function chooseOption(combobox, label) {
  if ((await combobox.getAttribute("aria-expanded")) !== "true") {
    await combobox.press("Enter");
  }
  // The account list is loaded asynchronously when the workspace opens.
  await page.locator(".ant-select-dropdown:visible").getByText(label, { exact: true }).first().waitFor();
  // Use the combobox's keyboard selection while the narrow viewport scrolls.
  const visited = new Set();
  for (;;) {
    const active = await combobox.evaluate((input) => {
      const id = input.getAttribute("aria-activedescendant");
      const option = id && document.getElementById(id);
      return {
        id,
        label:
          option && (option.getAttribute("aria-label") || option.textContent),
      };
    });
    if (active.label === label) {
      await combobox.press("Enter");
      return;
    }
    assert(!visited.has(active.id), `Option ${label} was unavailable`);
    visited.add(active.id);
    await combobox.press("ArrowDown");
  }
}

try {
  await page.goto(base + "/accounts");
  await page.getByRole("heading", { name: "登录工作区" }).waitFor();
  assert.equal(
    (
      await page.request.get(
        base + "/api/v1/display-precision?exchange=binance",
      )
    ).status(),
    401,
  );
  const passwordOption = page.getByRole("button", { name: "使用账号密码" });
  if (await passwordOption.count()) await passwordOption.click();
  const username = page.getByLabel("用户名", { exact: true });
  const passwordInput = page.getByLabel("密码", { exact: true });
  const login = page.getByRole("button", { name: "登录", exact: true });
  await checkViewports("登录工作区", [username, passwordInput, login]);
  await username.fill(process.env.BIFROST_SMOKE_USERNAME ?? "demo");
  await passwordInput.fill(password);
  const precisionLoaded = waitForPrecision();
  await login.click();
  const precisionResponse = await precisionLoaded;
  assert.equal(precisionResponse.status(), 200);
  const precision = await precisionResponse.json();
  assert.deepEqual(precision.cashDigits, { USD: 2, USDT: 2, USDC: 2 });
  assert.deepEqual(precision.holdingQuotePreference, [
    "USDT",
    "USDC",
    "USD",
    "BTC",
    "ETH",
  ]);
  assert.deepEqual(precision.markets.spot.BTCUSDT, ["BTC", "USDT", 5, 2]);
  assert.deepEqual(precision.markets.usdm.BTCUSDT, ["BTC", "USDT", 3, 1]);
  const bind = page.getByRole("button", { name: "绑定只读账号" });
  await bind.waitFor();
  assert.equal(
    (await apiJSON("capabilities")).mode,
    "synthetic",
    "Smoke must run against synthetic workspace",
  );

  const suffix = Date.now().toString();
  const listed = await apiJSON("accounts");
  const aliases = ["验收A-" + suffix, "验收B-" + suffix];
  for (let i = 0; i < 2; i++) {
    const existing = listed.find(
      (a) => a.alias.startsWith(i ? "验收B-" : "验收A-") && !a.disabledAt,
    );
    if (existing) aliases[i] = existing.alias;
  }
  for (let index = 0; index < 2; index++) {
    if (listed.some((a) => a.alias === aliases[index])) continue;
    await bind.click();
    const dialog = page.getByRole("dialog", { name: "绑定只读账号" });
    const apiKey = dialog.getByLabel("API Key");
    const apiSecret = dialog.getByLabel("API Secret");
    const save = dialog.getByRole("button", { name: "验证并保存" });
    const key =
      process.env[index ? "BIFROST_SMOKE_KEY_B" : "BIFROST_SMOKE_KEY_A"] ||
      (index ? "demo-b" : "demo-a");
    await dialog.getByLabel("账号别名").fill(aliases[index]);
    await apiKey.fill(key);
    await apiSecret.fill("invalid-fixture");
    await save.click();
    await dialog.getByRole("alert").waitFor();
    assert.equal(await apiKey.inputValue(), key);
    assert.equal(await apiSecret.inputValue(), "invalid-fixture");
    assert(
      !(await apiJSON("accounts")).some((a) => a.alias === aliases[index]),
      "Rejected credentials must not bind the account",
    );

    await apiSecret.fill("fixture-only");
    await save.click();
    await page.getByLabel("别名 " + aliases[index], { exact: true }).waitFor();
    await page.locator("input[name=apiSecret]").waitFor({ state: "detached" });
  }
  const aliasInputs = aliases.map((alias) =>
    page.getByLabel("别名 " + alias, { exact: true }),
  );
  await checkViewports("账号管理", [bind, ...aliasInputs, nav("最新采集")]);

  const accounts = await apiJSON("accounts");
  const firstAccount = accounts.find((account) => account.alias === aliases[0]);
  const secondAccount = accounts.find(
    (account) => account.alias === aliases[1],
  );
  assert(
    firstAccount && secondAccount,
    "Both synthetic accounts must be bound",
  );
  const beforeRefresh = await dayClose(firstAccount.id);
  assert.equal((await dayClose(secondAccount.id)).totalUsd, null);

  await nav("最新采集").press("Enter");
  assert.equal(await nav("最新采集").getAttribute("aria-current"), "page");
  const collectionViews = page.getByRole("navigation", {
    name: "最新采集视图",
  });
  const holdingsTab = collectionViews.getByRole("link", {
    name: "持仓明细",
    exact: true,
  });
  const positionsTab = collectionViews.getByRole("link", {
    name: "合约仓位",
    exact: true,
  });
  assert.equal(await holdingsTab.getAttribute("aria-current"), "page");
  const select = page.getByRole("combobox", { name: "账号范围", exact: true });
  for (const alias of aliases) {
    await chooseOption(select, alias + " · 币安");
    await page.keyboard.press("Escape");
  }
  const refresh = page.getByRole("button", { name: "立即采集", exact: true });
  const refreshed = page.waitForResponse(
    (response) =>
      new URL(response.url()).pathname === "/api/v1/refresh" &&
      response.request().method() === "POST",
  );
  await refresh.click();
  assert.equal((await refreshed).status(), 202);
  const collection = page.getByRole("region", { name: "采集范围" });
  const completed = collection.getByRole("cell", {
    name: "采集成功",
    exact: true,
  });
  await completed.nth(7).waitFor({ timeout: 30000 });
  assert.equal(
    await completed.count(),
    8,
    "Both accounts must complete four wallets",
  );
  await latestTotal.filter({ hasText: /^9,044\.40$/ }).waitFor();
  const fundingUSDT = page
    .getByRole("region", { name: "同批持仓明细" })
    .getByRole("row")
    .filter({
      has: page.getByRole("cell").filter({
        has: page.getByText("USDT", { exact: true }),
      }),
    })
    .filter({
      has: page.getByRole("cell", {
        name: aliases[0] + " · 币安 资金钱包",
        exact: true,
      }),
    });
  await fundingUSDT
    .getByRole("cell", { name: "100.00", exact: true })
    .waitFor();
  await positionsTab.press("Enter");
  await page.waitForURL("**/latest?tab=positions");
  assert.equal(await positionsTab.getAttribute("aria-current"), "page");
  await page
    .getByRole("region", { name: "合约仓位", exact: true })
    .getByRole("region", { name: "仓位列表", exact: true })
    .getByRole("row")
    .filter({ has: page.getByRole("cell", { name: "BTCUSDT", exact: true }) })
    .getByRole("cell", { name: "20,000.00", exact: true })
    .waitFor();
  await holdingsTab.press("Enter");
  await latestTotal.filter({ hasText: /^9,044\.40$/ }).waitFor();
  assert.deepEqual(
    await dayClose(firstAccount.id),
    beforeRefresh,
    "A manual collection must preserve the day-close snapshot",
  );

  const removeB = collection
    .locator(".ant-select-selection-item")
    .filter({ hasText: aliases[1] })
    .locator(".ant-select-selection-item-remove");
  await removeB.click();
  await latestTotal.filter({ hasText: /^8,794\.40$/ }).waitFor();
  const byCategory = page.getByRole("button", {
    name: "按资产类别",
    exact: true,
  });
  await byCategory.click();
  await page.getByRole("region", { name: "按类别明细", exact: true }).waitFor();
  assert.equal(await byCategory.getAttribute("aria-pressed"), "true");
  assert.equal(await latestTotal.textContent(), "8,794.40");

  let runningOnce = true;
  let expectedTotal;
  const latestOverview = (url) =>
    url.pathname === "/api/v1/overview" &&
    url.searchParams.get("basis") === "latest";
  await page.route(latestOverview, async (route) => {
    if (runningOnce) {
      runningOnce = false;
      await route.fulfill({ status: 409, json: { code: "batch_running" } });
      return;
    }
    const response = await route.fetch();
    const data = await response.json();
    expectedTotal = data.totalUsd;
    data.staleWallets = [
      {
        accountId: "00000000-0000-4000-8000-000000000001",
        wallet: "funding",
        batchId: data.batchId,
        observedAt: "2026-01-01T02:00:00Z",
        valueUsd: "1000",
        reason: "合成采集失败",
        items: [
          {
            asset: "EQ_MU",
            assetClass: "us_equity",
            quantity: "2",
            valueUsd: "200",
            itemKey: "EQ_MU",
          },
        ],
        positions: [],
      },
    ];
    await route.fulfill({ json: data });
  });
  await page.reload();
  await page.getByText("正在采集，结束后自动读取…", { exact: true }).waitFor();
  await page.getByRole("heading", { name: "上次观察（仅供参考）" }).waitFor();
  await page.getByRole("cell", { name: /^MU 2.* USD$/ }).waitFor();
  const displayed = await latestTotal.textContent();
  assert.equal(displayed, amount.format(expectedTotal));
  await page.getByText("2026-01-01 10:00:00", { exact: true }).waitFor();
  await checkViewports("最新采集", [
    select,
    refresh,
    latestTotal,
    nav("资产分析"),
  ]);
  await page.unroute(latestOverview);

  await nav("资产分析").press("Enter");
  const accountScope = page.getByRole("combobox", {
    name: "账户范围",
    exact: true,
  });
  const chooseAccount = async (alias) => {
    await accountScope.press("Enter");
    assert.equal(await accountScope.getAttribute("aria-expanded"), "true");
    await page
      .locator(".ant-select-dropdown:visible")
      .getByText(alias + " · 币安", { exact: true })
      .click();
  };
  const equity = page.getByRole("region", { name: "最新采集摘要" });
  const worth = equity.locator("strong.worth");
  const assertLatest = async ({ observedAt, totalUsd }) => {
    const expected = totalUsd === null ? "—" : "$" + amount.format(totalUsd);
    if (observedAt) {
      const stamp = equity.locator('time[datetime="' + observedAt + '"]');
      await stamp.waitFor();
      assert.equal(
        await stamp.textContent(),
        observedTime.format(new Date(observedAt)),
      );
    }
    await worth.filter({ hasText: expected }).waitFor();
    assert.equal(await worth.textContent(), expected);
    return expected;
  };
  const latestB = await latestBatch(secondAccount.id);
  await chooseAccount(aliases[1]);
  await assertLatest(latestB);
  const rate = page.getByRole("button", { name: "每日收益率", exact: true });
  await rate.press("Space");
  assert.equal(await rate.getAttribute("aria-pressed"), "true");
  await page.getByText("暂无可靠收益数据", { exact: true }).waitFor();

  const latestA = await latestBatch(firstAccount.id);
  const historyQuery = currentHistory(firstAccount.id, latestA.batchId, {
    days: 7,
  });
  const series = await apiJSON("performance?" + historyQuery);
  const today = series.to;
  const requests = [
    "/api/v1/performance",
    "/api/v1/calendar",
    "/api/v1/calendar/" + today,
  ].map((path) =>
    page.waitForRequest((request) => {
      const url = new URL(request.url());
      return (
        url.pathname === path &&
        url.searchParams.get("accountIds") === firstAccount.id &&
        url.searchParams.get("basis") === "latest" &&
        url.searchParams.get("batchId") === latestA.batchId
      );
    }),
  );
  await chooseAccount(aliases[0]);
  await Promise.all(requests);
  const expectedWorth = await assertLatest(latestA);
  const legend = page.getByRole("list", { name: "分组金额与占比" });
  assert(
    latestA.symbols.length > 0,
    "Latest overview includes symbol allocation",
  );
  await legend.getByText(latestA.symbols[0].symbol, { exact: true }).waitFor();
  const trendSection = page.getByRole("region", {
    name: "资产走势",
    exact: true,
  });
  await trendSection
    .getByRole("group", { name: "时间范围", exact: true })
    .getByText("7 天", { exact: true })
    .click();
  await trendSection
    .getByLabel("近 7 天收益摘要", { exact: true })
    .getByText("区间盈亏", { exact: true })
    .waitFor();
  await assertLatest(latestA);
  const allocation = page.getByText("按钱包", { exact: true });
  await allocation.click();
  await legend.getByText("资金", { exact: true }).waitFor();
  await assertLatest(latestA);

  const details = page.getByRole("button", {
    name: "查看账号分布",
    exact: false,
  });
  await checkViewports("资产分析", [
    worth,
    accountScope,
    allocation,
    details,
    nav("登录安全"),
  ]);
  await assertLatest(latestA);
  await details.press("Enter");
  const distributions = page.getByRole("dialog", {
    name: "账号资产分布 · USD",
  });
  await distributions
    .getByRole("row")
    .filter({ hasText: aliases[0] })
    .getByRole("cell", { name: expectedWorth.replace(/^\$/, ""), exact: true })
    .last()
    .waitFor();
  await distributions.getByRole("button", { name: "Close" }).click();
  await distributions.waitFor({ state: "hidden" });

  const dates = page
    .getByRole("article", { name: "每日盈亏日历", exact: true })
    .getByRole("button", { name: /^\d{4}-\d{2}-\d{2} 每日盈亏/ })
    .and(page.locator(":enabled"));
  const firstDay = dates.first();
  await firstDay.waitFor();
  assert.equal(await dates.and(page.locator('[tabindex="0"]')).count(), 1);
  await firstDay.focus();
  let chosenDay = firstDay;
  if ((await dates.count()) > 1) {
    await page.keyboard.press("ArrowRight");
    chosenDay = dates.nth(1);
    assert(
      await chosenDay.evaluate((button) => button === document.activeElement),
      "Right arrow must focus the next calendar day",
    );
    await page.keyboard.press("ArrowLeft");
    assert(
      await firstDay.evaluate((button) => button === document.activeElement),
    );
    await page.keyboard.press("ArrowRight");
  }
  const date = await chosenDay.getAttribute("data-date");
  assert(date);
  await page.keyboard.press("Enter");
  const daily = page.getByRole("dialog", { name: date + " · 每日明细" });
  await daily.waitFor();
  await dismissWithEscape(daily);
  await page.waitForFunction(
    (value) => document.activeElement?.getAttribute("data-date") === value,
    date,
  );
  const todayDetail = await apiJSON(
    "calendar/" +
      today +
      "?" +
      currentHistory(firstAccount.id, latestA.batchId),
  );
  assert.deepEqual(series.days.at(-1), todayDetail);
  await dates.and(page.locator('[data-date="' + today + '"]')).press("Enter");
  const todayDialog = page.getByRole("dialog", { name: today + " · 每日明细" });
  await todayDialog.getByText("截至采集时资产", { exact: true }).waitFor();
  await todayDialog.getByText(/^进行中/).waitFor();
  if (todayDetail.observedAt) {
    await todayDialog
      .getByText(observedTime.format(new Date(todayDetail.observedAt)), {
        exact: true,
      })
      .waitFor();
  }
  await dismissWithEscape(todayDialog);
  if (todayDetail.closingUsd !== null) {
    await page
      .getByRole("button", { name: "资产走势", exact: true })
      .press("Enter");
    const trend = page.getByRole("group", { name: "资产走势，最近 7 天" });
    const point = trend.getByRole("status");
    const lastPoint =
      today +
      " · 资产走势 · " +
      expectedWorth +
      " · 进行中 · " +
      observedTime.format(new Date(todayDetail.observedAt));
    await trend.press("End");
    await point.filter({ hasText: lastPoint }).waitFor();
    await trend.press("Home");
    assert.notEqual(await point.textContent(), lastPoint);
    await trend.press("End");
    assert.equal(await point.textContent(), lastPoint);
  }
  console.log(
    "Synthetic UI smoke passed: two accounts, four wallets each, latest batch and pinned today, stale observations, day close, keyboard, and 1440/768/390px layouts.",
  );

  await nav("账号管理").click();
  await bind.waitFor();
  const providers = await apiJSON("accounts/providers");
  const okxProvider = providers.find(({ provider }) => provider === "okx");
  assert.deepEqual(
    new Set(okxProvider.wallets),
    new Set(["funding", "trading", "earn"]),
  );
  const okxFixture = {
    apiKey: "demo-okx",
    apiSecret: "fixture-only",
    passphrase: "fixture-passphrase",
  };
  const fillOKX = async (dialog) => {
    await dialog.getByLabel("API Key", { exact: true }).fill(okxFixture.apiKey);
    await dialog
      .getByLabel("API Secret", { exact: true })
      .fill(okxFixture.apiSecret);
    await dialog
      .getByLabel("Passphrase", { exact: true })
      .fill(okxFixture.passphrase);
  };
  let okxAccount = (await apiJSON("accounts")).find(
    ({ provider, disabledAt }) => provider === "okx" && !disabledAt,
  );
  if (!okxAccount) {
    const alias = "验收OKX-" + suffix;
    await bind.click();
    const dialog = page.getByRole("dialog", { name: "绑定只读账号" });
    assert.equal(
      await dialog.getByLabel("Passphrase", { exact: true }).count(),
      0,
    );
    await dialog.getByRole("combobox", { name: "交易所" }).press("Enter");
    await dialog.getByRole("option", { name: "OKX", exact: true }).click();
    const region = dialog.getByRole("combobox", { name: "API 地区" });
    await region.waitFor();
    assert.equal(await region.inputValue(), "global");
    await region.selectOption("us");
    await dialog.getByLabel("账号别名").fill(alias);
    await fillOKX(dialog);
    const binding = page.waitForResponse(
      (response) =>
        response.url().endsWith("/api/v1/accounts") &&
        response.request().method() === "POST",
    );
    await dialog.getByRole("button", { name: "验证并保存" }).click();
    const response = await binding;
    assert.equal(response.status(), 201);
    assert.deepEqual(response.request().postDataJSON(), {
      ...okxFixture,
      alias,
      provider: "okx",
      region: "us",
    });
    okxAccount = await response.json();
    assert.equal(okxAccount.provider, "okx");
    await dialog.waitFor({ state: "hidden" });
    await page.locator("input[name=passphrase]").waitFor({ state: "detached" });
  }
  const okxRow = page.getByRole("listitem").filter({
    has: page.getByLabel("别名 " + okxAccount.alias, { exact: true }),
  });
  async function rotateOKX(region) {
    await okxRow
      .getByRole("button", { name: "轮换凭据（更换密钥）", exact: true })
      .click();
    const rotation = page.getByRole("dialog", {
      name: "轮换 " + okxAccount.alias + " 的只读凭据",
    });
    const regionSelect = rotation.getByRole("combobox", { name: "API 地区" });
    await regionSelect.waitFor();
    assert.equal(await regionSelect.inputValue(), "inherit");
    if (region) {
      await regionSelect.selectOption(region);
    }
    await fillOKX(rotation);
    const rotated = page.waitForResponse(
      (response) =>
        response
          .url()
          .endsWith("/api/v1/accounts/" + okxAccount.id + "/credentials") &&
        response.request().method() === "PUT",
    );
    await rotation.getByRole("button", { name: "验证并保存" }).click();
    const rotationResult = await rotated;
    assert.equal(rotationResult.status(), 200);
    assert.deepEqual(rotationResult.request().postDataJSON(), {
      ...okxFixture,
      ...(region ? { region } : {}),
    });
    const rotatedOKX = await rotationResult.json();
    assert.equal(rotatedOKX.id, okxAccount.id);
    assert.ok(
      ["apiKey", "apiSecret", "passphrase", "region"].every(
        (field) => !(field in rotatedOKX),
      ),
    );
    await rotation.waitFor({ state: "hidden" });
  }
  await rotateOKX();
  await rotateOKX("eu");

  await nav("最新采集").click();
  await chooseOption(select, aliases[0] + " · 币安");
  await page.keyboard.press("Escape");
  await chooseOption(select, okxAccount.alias + " · OKX");
  await page.keyboard.press("Escape");
  const refreshWallets = page.getByRole("combobox", { name: "刷新钱包" });
  await chooseOption(refreshWallets, "资金");
  await page.keyboard.press("Escape");
  await chooseOption(refreshWallets, "交易账户净权益");
  await page.keyboard.press("Escape");
  const mixedRefresh = page.waitForResponse(
    (response) =>
      response.url().endsWith("/api/v1/refresh") &&
      response.request().method() === "POST",
  );
  await refresh.click();
  const mixedResponse = await mixedRefresh;
  assert.equal(mixedResponse.status(), 202);
  assert.deepEqual(mixedResponse.request().postDataJSON(), {
    accountIds: [firstAccount.id, okxAccount.id],
    wallets: ["funding", "trading"],
  });
  const mixedTasks = await mixedResponse.json();
  assert.deepEqual(
    mixedTasks.map(({ accountId, wallet }) => accountId + "/" + wallet).sort(),
    [
      firstAccount.id + "/funding",
      okxAccount.id + "/funding",
      okxAccount.id + "/trading",
    ].sort(),
  );
  await page
    .getByRole("region", { name: "采集范围" })
    .getByRole("row")
    .filter({ hasText: okxAccount.alias })
    .filter({ hasText: "交易账户净权益" })
    .getByRole("cell", { name: "采集成功", exact: true })
    .waitFor({ timeout: 30_000 });
  await page
    .getByRole("region", { name: "同批持仓明细" })
    .getByRole("row")
    .filter({ hasText: okxAccount.alias })
    .filter({ hasText: "交易账户净权益" })
    .getByRole("cell", { name: "250.00", exact: true })
    .last()
    .waitFor();
  console.log(
    "OKX regional binding, key rotation, and mixed Binance/OKX refresh passed.",
  );

  const authenticator = await page.context().newCDPSession(page);
  await authenticator.send("WebAuthn.enable");
  await authenticator.send("WebAuthn.addVirtualAuthenticator", {
    options: {
      protocol: "ctap2",
      transport: "internal",
      hasResidentKey: true,
      hasUserVerification: true,
      isUserVerified: true,
      automaticPresenceSimulation: true,
    },
  });
  await nav("登录安全").click();
  await page.getByText("尚未绑定 Passkey。").waitFor();
  const addPasskey = page.getByRole("button", { name: "添加 Passkey" });
  const logout = page.getByRole("region", { name: "当前会话" }).getByRole("button", { name: "退出登录" });
  await checkViewports("登录安全", [addPasskey, logout, nav("资产分析")]);
  const registered = page.waitForResponse(
    (result) =>
      result.url().endsWith("/auth/passkeys") &&
      result.request().method() === "POST",
  );
  await addPasskey.click();
  assert.equal((await registered).status(), 204);
  await page.getByRole("button", { name: "移除", exact: true }).waitFor();
  await logout.click();

  const passkey = page.getByRole("button", { name: "使用 Passkey 登录" });
  const signedIn = page.waitForResponse((result) =>
    result.url().endsWith("/auth/login/passkey"),
  );
  await passkey.click();
  assert.equal((await signedIn).status(), 204);
  const lastUsed = page
    .getByRole("region", { name: "Passkey 列表", exact: true })
    .getByRole("row")
    .filter({ has: page.getByRole("button", { name: "移除", exact: true }) })
    .getByRole("cell")
    .nth(2);
  const timestamp = /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/;
  await lastUsed.filter({ hasText: timestamp }).waitFor();
  const lastUsedAt = await lastUsed.textContent();
  await page.reload();
  await lastUsed.filter({ hasText: lastUsedAt }).waitFor();
  assert.equal(await lastUsed.textContent(), lastUsedAt);

  await page.getByRole("button", { name: "移除", exact: true }).click();
  await page.getByRole("button", { name: "确认移除" }).click();
  await page.getByText("尚未绑定 Passkey。").waitFor();
  await logout.click();
  const rejected = page.waitForResponse((result) =>
    result.url().endsWith("/auth/login/passkey"),
  );
  await passkey.click();
  assert.equal((await rejected).status(), 401);
  console.log(
    "Passkey registration, login, reload, removal and logout passed.",
  );
} finally {
  await browser.close();
}
