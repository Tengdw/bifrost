import assert from "node:assert/strict";
import { mkdir, readFile } from "node:fs/promises";
import { join } from "node:path";
import { chromium } from "playwright-core";

const origin = "http://bifrost-accounts.test";
const primary = {
  id: "00000000-0000-4000-8000-000000000001",
  alias: "主账号",
  provider: "binance",
  providerName: "币安",
  wallets: ["spot", "funding", "earn", "usdm"],
  features: { tradeReplay: true },
  enabledFrom: "2026-12-11T00:00:00+08:00",
  disabledAt: null,
};
const providers = [
  {
    provider: "binance",
    displayName: "币安",
    wallets: primary.wallets,
    credentialFields: ["apiKey", "apiSecret"],
    features: { tradeReplay: true },
  },
  {
    provider: "okx",
    displayName: "OKX",
    wallets: ["funding", "trading", "earn"],
    credentialFields: ["apiKey", "apiSecret", "passphrase", "region"],
    features: { tradeReplay: false },
  },
];
const okxAccount = {
  ...primary,
  id: "00000000-0000-4000-8000-000000000002",
  alias: "策略账号",
  provider: "okx",
  providerName: "OKX",
  wallets: providers[1].wallets,
  features: providers[1].features,
};
const credentialInput = {
  apiKey: "synthetic-account-fixture",
  apiSecret: "synthetic-readonly-fixture",
  passphrase: "synthetic-passphrase-fixture",
};
let accounts = [primary, okxAccount];
let accountsStatus = 200;
let providersStatus = 200;
let pendingAccounts;
let pendingProviders;
let finishBinding;
let binding;
const bindings = [];
const patches = [];
const rotations = [];
let rotationStatus = 409;
const screenshots = process.env.BIFROST_ACCOUNT_SCREENSHOTS;

const dist = new URL("../dist/", import.meta.url);

const browser = await chromium.launch({
  executablePath:
    process.env.CHROME_BIN ||
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
});
try {
  const page = await browser.newPage({
    viewport: { width: 1440, height: 900 },
  });
  page.setDefaultTimeout(5000);
  async function capture(name) {
    if (!screenshots) return;
    await mkdir(screenshots, { recursive: true });
    await page.screenshot({
      path: join(screenshots, name + ".png"),
      animations: "disabled",
      fullPage: true,
    });
  }
  await page.route("**/*", async (route) => {
    const url = new URL(route.request().url());
    if (url.origin !== origin) return route.abort();
    const path = url.pathname;
    const request = route.request();
    if (path === "/api/v1/accounts" && request.method() === "POST") {
      const { apiKey, apiSecret, passphrase, ...settings } =
        request.postDataJSON();
      bindings.push({
        ...settings,
        hasKey: apiKey === credentialInput.apiKey,
        hasSecret: apiSecret === credentialInput.apiSecret,
        hasPassphrase: passphrase === credentialInput.passphrase,
      });
      if (binding) await binding;
      if (apiSecret !== credentialInput.apiSecret)
        return route.fulfill({
          status: 400,
          json: { code: "invalid_account" },
        });
      accounts = [...accounts, okxAccount];
      return route.fulfill({ status: 201, json: okxAccount });
    }
    const accountPath = "/api/v1/accounts/" + okxAccount.id;
    if (path === accountPath && request.method() === "PATCH") {
      const body = request.postDataJSON();
      patches.push(body);
      if (body.alias === "失败改名")
        return route.fulfill({
          status: 503,
          json: { code: "account_unavailable" },
        });
      accounts = accounts.map((account) =>
        account.id === okxAccount.id
          ? {
              ...account,
              alias: body.alias ?? account.alias,
              disabledAt:
                body.enabled === false
                  ? "2026-12-11T01:00:00+08:00"
                  : account.disabledAt,
            }
          : account,
      );
      return route.fulfill({
        json: accounts.find(({ id }) => id === okxAccount.id),
      });
    }
    if (path === accountPath + "/credentials" && request.method() === "PUT") {
      const { apiKey, apiSecret, passphrase, ...settings } =
        request.postDataJSON();
      rotations.push({
        ...settings,
        hasKey: apiKey === credentialInput.apiKey,
        hasSecret: apiSecret === credentialInput.apiSecret,
        hasPassphrase: passphrase === credentialInput.passphrase,
      });
      return route.fulfill({
        status: rotationStatus,
        json:
          rotationStatus === 409
            ? { code: "identity_conflict" }
            : accounts.find(({ id }) => id === okxAccount.id),
      });
    }
    switch (path) {
      case "/api/v1/capabilities":
        return route.fulfill({ json: { mode: "readonly" } });
      case "/api/v1/accounts":
        if (pendingAccounts) await pendingAccounts;
        return route.fulfill({ status: accountsStatus, json: accounts });
      case "/api/v1/accounts/providers":
        if (pendingProviders) await pendingProviders;
        return route.fulfill({ status: providersStatus, json: providers });
    }
    if (path.startsWith("/api/")) return route.fulfill({ status: 404 });
    const file = path === "/accounts" ? "index.html" : path.slice(1);
    const contentType = file.endsWith(".js")
      ? "text/javascript"
      : file.endsWith(".css")
        ? "text/css"
        : "text/html";
    const body = await readFile(new URL(file, dist));
    return route.fulfill({ contentType, body });
  });

  await page.goto(origin + "/accounts");
  const list = page.getByRole("region", { name: "交易所账号列表" });
  await list.getByText("启用状态", { exact: true }).waitFor();
  const row = list.getByRole("listitem").filter({
    has: page.getByRole("textbox", { name: "别名 主账号" }),
  });
  await row.getByText("币安", { exact: true }).waitFor();
  await row.getByText("已启用", { exact: true }).waitFor();
  await row.getByRole("link", { name: "持仓变动" }).waitFor();
  await row.getByText("现货、资金、赚币、合约", { exact: true }).waitFor();
  for (const [width, height] of [
    [1440, 1000],
    [1280, 960],
    [768, 1024],
    [390, 844],
  ]) {
    await page.setViewportSize({ width, height });
    assert.equal(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth,
      ),
      true,
    );
    if (width === 390) {
      assert.equal(
        await list.evaluate(
          (element) => element.scrollWidth > element.clientWidth,
        ),
        true,
      );
    }
    await capture("accounts-" + width);
  }

  const replay = row.getByRole("link", { name: "持仓变动" });
  await replay.focus();
  await page.keyboard.press("Enter");
  await page.getByRole("heading", { name: "主账号 · 持仓变动" }).waitFor();
  await page.getByRole("link", { name: "返回账号管理" }).click();
  await replay.waitFor();
  assert.equal(
    await replay.evaluate((button) => button === document.activeElement),
    true,
  );
  console.log("账号列表 · 交易所、状态、采集范围和重放入口通过");

  let finishAccounts;
  let finishProviders;
  pendingAccounts = new Promise((resolve) => {
    finishAccounts = resolve;
  });
  pendingProviders = new Promise((resolve) => {
    finishProviders = resolve;
  });
  accountsStatus = providersStatus = 503;
  await page.reload();
  await page.getByText("正在读取账号…", { exact: true }).waitFor();
  await page.getByText("正在读取交易所…", { exact: true }).waitFor();
  await capture("accounts-loading");
  const bind = page.getByRole("button", { name: "绑定只读账号" });
  assert.equal(await bind.isDisabled(), true);
  finishAccounts();
  finishProviders();

  const accountError = page
    .getByRole("alert")
    .filter({ hasText: "账号列表读取失败" });
  const providerError = page
    .getByRole("alert")
    .filter({ hasText: "交易所列表读取失败" });
  await accountError.waitFor();
  await providerError.waitFor();
  await capture("accounts-read-error");
  assert.equal(await page.getByText("暂无已绑定账号。").count(), 0);
  accounts = [];
  accountsStatus = 200;
  await page.getByRole("button", { name: "重新读取账号列表" }).click();
  await page.getByText("暂无已绑定账号。").waitFor();
  assert.equal(await providerError.isVisible(), true);
  await capture("accounts-empty");
  providersStatus = 200;
  await page.getByRole("button", { name: "重新读取交易所列表" }).click();
  await bind.waitFor();
  await page.waitForFunction(() =>
    [...document.querySelectorAll("button")].some(
      (button) => button.textContent === "绑定只读账号" && !button.disabled,
    ),
  );
  console.log("列表请求 · 加载、失败、独立重试和空状态通过");

  await page.setViewportSize({ width: 390, height: 600 });
  await bind.focus();
  await page.keyboard.press("Enter");
  const bindDialog = page.getByRole("dialog", { name: "绑定只读账号" });
  await bindDialog.getByRole("button", { name: "取消" }).waitFor();
  assert.equal(await bindDialog.getByLabel("Passphrase").count(), 0);
  await bindDialog
    .getByText("采集范围 现货、资金、赚币、U 本位合约权益")
    .waitFor();
  await page.keyboard.press("Escape");
  await bindDialog.waitFor({ state: "hidden" });
  assert.equal(
    await bind.evaluate((element) => element === document.activeElement),
    true,
  );
  await bind.click();
  const exchange = bindDialog.getByRole("combobox", { name: "交易所" });
  await exchange.press("Enter");
  await page.getByRole("option", { name: "OKX", exact: true }).click();
  await bindDialog.getByText("采集范围 资金、交易账户净权益、赚币").waitFor();
  await page
    .getByRole("option", { name: "OKX", exact: true })
    .waitFor({ state: "hidden" });
  const dialogBox = await bindDialog.boundingBox();
  for (const action of ["取消", "验证并保存"]) {
    const box = await bindDialog
      .getByRole("button", { name: action })
      .boundingBox();
    assert(
      box && dialogBox && box.y + box.height <= dialogBox.y + dialogBox.height,
    );
  }
  await capture("bind-okx-mobile");
  const region = bindDialog.getByLabel("API 地区");
  assert.equal(await region.inputValue(), "global");
  await region.selectOption("us");
  await bindDialog.getByLabel("账号别名").fill(okxAccount.alias);
  await bindDialog
    .getByLabel("API Key", { exact: true })
    .fill(credentialInput.apiKey);
  await bindDialog
    .getByLabel("API Secret", { exact: true })
    .fill("fixture-rejected");
  await bindDialog
    .getByLabel("Passphrase", { exact: true })
    .fill(credentialInput.passphrase);
  const save = bindDialog.getByRole("button", { name: "验证并保存" });
  await save.click();
  await bindDialog
    .getByRole("alert")
    .getByText(/只读权限/)
    .waitFor();
  assert.equal(await page.getByLabel("别名 策略账号").count(), 0);
  await bindDialog
    .getByLabel("API Secret", { exact: true })
    .fill(credentialInput.apiSecret);

  binding = new Promise((resolve) => {
    finishBinding = resolve;
  });
  try {
    await save.click();
    const busy = bindDialog.getByRole("button", { name: "处理中…" });
    await busy.waitFor();
    assert.equal(await busy.isDisabled(), true);
    assert.equal(
      await bindDialog.getByRole("button", { name: "取消" }).isDisabled(),
      true,
    );
    await page.keyboard.press("Enter");
    await page.keyboard.press("Escape");
    assert.equal(await bindDialog.isVisible(), true);
  } finally {
    finishBinding();
  }
  await bindDialog.waitFor({ state: "hidden" });
  await page.getByRole("textbox", { name: "别名 策略账号" }).waitFor();
  assert.equal(await page.locator('input[type="password"]').count(), 0);
  assert.deepEqual(bindings, [
    {
      alias: okxAccount.alias,
      provider: "okx",
      region: "us",
      hasKey: true,
      hasSecret: false,
      hasPassphrase: true,
    },
    {
      alias: okxAccount.alias,
      provider: "okx",
      region: "us",
      hasKey: true,
      hasSecret: true,
      hasPassphrase: true,
    },
  ]);
  const storage = await page.evaluate(() =>
    JSON.stringify([localStorage, sessionStorage]),
  );
  assert(
    Object.values(credentialInput).every((value) => !storage.includes(value)),
  );
  console.log(
    "绑定 · 动态字段、API 地区、权限失败、重复提交防护及凭据清理通过",
  );

  const textbox = (alias) =>
    page.getByRole("textbox", { name: "别名 " + alias, exact: true });
  let alias = textbox(okxAccount.alias);
  await alias.fill("策略账号新名");
  await alias.press("Enter");
  alias = textbox("策略账号新名");
  await alias.waitFor();
  await alias.fill("失败改名");
  await alias.press("Tab");
  await page
    .getByRole("alert")
    .getByText(/操作失败/)
    .waitFor();
  assert.equal(await alias.inputValue(), "策略账号新名");
  await alias.fill("失焦保存");
  await alias.press("Tab");
  alias = textbox("失焦保存");
  await alias.waitFor();
  await alias.fill("取消改名");
  await alias.press("Escape");
  assert.equal(await alias.inputValue(), "失焦保存");
  assert.deepEqual(patches, [
    { alias: "策略账号新名" },
    { alias: "失败改名" },
    { alias: "失焦保存" },
  ]);
  console.log("别名 · 回车、失焦、失败回退和 Escape 取消通过");

  const okxRow = list.getByRole("listitem").filter({ has: alias });
  assert.equal(await okxRow.getByRole("link", { name: "持仓变动" }).count(), 0);
  const rotate = okxRow.getByRole("button", { name: /轮换凭据/ });
  await rotate.click();
  const rotation = page.getByRole("dialog", {
    name: "轮换 失焦保存 的只读凭据",
  });
  assert.equal(await rotation.getByLabel("API 地区").inputValue(), "inherit");
  await capture("rotate-okx-mobile");
  const rotationSave = rotation.getByRole("button", { name: "验证并保存" });
  for (const [label, key] of [
    ["API Key", "apiKey"],
    ["API Secret", "apiSecret"],
    ["Passphrase", "passphrase"],
  ]) {
    await rotation
      .getByLabel(label, { exact: true })
      .fill(credentialInput[key]);
  }
  await rotationSave.click();
  await rotation
    .getByRole("alert")
    .getByText(/账号身份冲突/)
    .waitFor();
  rotationStatus = 200;
  await rotationSave.click();
  await rotation.waitFor({ state: "hidden" });
  assert.equal(await page.locator('input[type="password"]').count(), 0);
  for (const saved of rotations)
    assert.deepEqual(saved, {
      hasKey: true,
      hasSecret: true,
      hasPassphrase: true,
    });
  assert.equal(rotations.length, 2);
  console.log("轮换 · 沿用原地区、身份冲突、成功后清理通过");

  const disable = okxRow.getByRole("button", { name: "停用", exact: true });
  await disable.click();
  const confirmation = page.getByRole("dialog", { name: "停用账号" });
  await confirmation.getByText(/停止采集.*历史快照/).waitFor();
  await capture("disable-mobile");
  await confirmation.getByRole("button", { name: "取消" }).click();
  assert.equal(
    await disable.evaluate((button) => button === document.activeElement),
    true,
  );
  assert.equal(patches.length, 3);
  await disable.click();
  await confirmation.getByRole("button", { name: "确认停用" }).click();
  await okxRow.getByText("已停用", { exact: true }).waitFor();
  await page.waitForFunction(
    () =>
      document.activeElement?.getAttribute("aria-label") === "别名 失焦保存",
  );
  assert.deepEqual(patches.slice(3), [{ enabled: false }]);
  assert.equal(await disable.count(), 0);
  assert.equal(await rotate.count(), 0);
  await page.reload();
  await okxRow.getByText("已停用", { exact: true }).waitFor();
  console.log("停用 · 取消无请求、确认保留记录、刷新后状态及焦点通过");
} finally {
  await browser.close();
}
