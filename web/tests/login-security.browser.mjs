import assert from "node:assert/strict";
import { mkdir, readFile } from "node:fs/promises";
import { createServer } from "node:http";
import { join } from "node:path";
import { chromium } from "playwright-core";

const dist = new URL("../dist/", import.meta.url);
const preview = new URL(
  "../../ui-preview/dist/index.html#/security",
  import.meta.url,
);
const screenshots = process.env.BIFROST_SECURITY_SCREENSHOTS;
const syntheticService = process.argv.includes("--synthetic-service");
const viewports = [
  { width: 1440, height: 1000 },
  { width: 1280, height: 960 },
  { width: 768, height: 1024 },
  { width: 390, height: 844 },
];
const passkeysPath = "/api/v1/auth/passkeys";
const firstKey = {
  id: "Zml4dHVyZS0x",
  createdAt: "2026-10-15T01:00:00Z",
  lastUsedAt: "2026-12-11T02:15:00Z",
};
const secondKey = {
  id: "Zml4dHVyZS0y",
  createdAt: "2026-11-02T01:00:00Z",
  lastUsedAt: null,
};

function problem(status, code) {
  return {
    status,
    json: { code, message: code, requestId: "security-fixture" },
  };
}

const server = createServer(async (request, response) => {
  const { pathname } = new URL(request.url, "http://localhost");
  if (pathname.startsWith("/api/")) {
    response
      .writeHead(401, { "Content-Type": "application/json" })
      .end(JSON.stringify(problem(401, "unauthorized").json));
    return;
  }
  const asset = /^\/assets\/[\w.-]+\.(js|css|png)$/.exec(pathname);
  const file = await readFile(
    new URL(asset ? pathname.slice(1) : "index.html", dist),
  ).catch(() => null);
  if (!file) return response.writeHead(404).end();
  const types = {
    js: "text/javascript",
    css: "text/css",
    png: "image/png",
  };
  response
    .writeHead(200, { "Content-Type": types[asset?.[1]] ?? "text/html" })
    .end(file);
});
if (!syntheticService) {
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
}
const origin = server.listening
  ? `http://localhost:${server.address().port}`
  : undefined;

const button = (scope, name) =>
  scope.getByRole("button", { name, exact: true });

async function capture(page, name) {
  if (!screenshots) return;
  await mkdir(screenshots, { recursive: true });
  await page.evaluate(async () => {
    await document.fonts.ready;
    await new Promise((resolve) =>
      requestAnimationFrame(() => requestAnimationFrame(resolve)),
    );
  });
  await page.screenshot({
    path: join(screenshots, name + ".png"),
    animations: "disabled",
  });
}

async function checkLayout(page, url, prefix) {
  for (const viewport of viewports) {
    await page.setViewportSize(viewport);
    await page.goto(url);
    await page
      .getByRole("heading", { name: "登录安全", exact: true })
      .waitFor();
    const add = button(page, "添加 Passkey");
    const logout = button(page.getByRole("region", { name: "当前会话" }), "退出登录");
    const table = page.getByRole("table");
    await table
      .getByRole("columnheader", { name: "最近使用", exact: true })
      .waitFor();
    assert.equal(
      await page.evaluate(() => document.documentElement.scrollWidth),
      viewport.width,
    );
    await button(page, "移除").first().waitFor();
    const panel = await page
      .getByRole("region", { name: "Passkey 管理", exact: true })
      .boundingBox();
    const inset = viewport.width === 390 ? 14 : 24;
    assert(panel && panel.width === Math.min(1280, viewport.width) - inset * 2);
    for (const control of [add, logout]) {
      const box = await control.boundingBox();
      assert(box && box.x >= 0 && box.x + box.width <= viewport.width);
      if (viewport.width === 390) assert(box.height >= 44);
    }
    await capture(page, prefix + "-" + viewport.width);
  }
}

async function offlinePreview(browser) {
  const page = await browser.newPage({ offline: true });
  page.setDefaultTimeout(5000);
  const requests = [];
  page.on("request", (request) => {
    if (/^https?:/.test(request.url())) requests.push(request.url());
  });
  await checkLayout(page, preview.href, "preview");
  const row = page.getByRole("row", { name: /硬件安全密钥/ });
  await button(row, "移除").click();
  const dialog = page.getByRole("dialog", { name: "移除 Passkey" });
  await dialog.getByText(/硬件安全密钥/).waitFor();
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  await row.waitFor();
  await button(row, "移除").click();
  await button(dialog, "确认移除").click();
  await row.waitFor({ state: "hidden" });
  await button(page, "添加 Passkey").click();
  await button(
    page.getByRole("dialog", { name: "添加 Passkey" }),
    "确认添加",
  ).click();
  await page.getByRole("cell", { name: "示例设备 1" }).waitFor();
  await button(page.getByRole("region", { name: "当前会话" }), "退出登录").click();
  await page.waitForURL("**#/login");
  assert.deepEqual(requests, []);
  await page.close();
}

async function signedInPage(browser) {
  const page = await browser.newPage({ viewport: viewports.at(-1) });
  page.setDefaultTimeout(5000);
  await page.route("**/api/v1/capabilities", (route) =>
    route.fulfill({ json: { mode: "synthetic" } }),
  );
  await page.route("**/api/v1/display-precision?**", (route) =>
    route.fulfill(problem(503, "unavailable")),
  );
  return page;
}

async function checkReadStates(browser) {
  const page = await signedInPage(browser);
  const loaded = Promise.withResolvers();
  let result = problem(503, "unavailable");
  await page.route("**" + passkeysPath, async (route) => {
    await loaded.promise;
    await route.fulfill(result);
  });
  await page.goto(origin + "/security");
  const list = page.getByRole("region", { name: "Passkey 列表" });
  await list.getByRole("status").getByText("正在读取 Passkey…").waitFor();
  await capture(page, "formal-loading");
  loaded.resolve();
  await page
    .getByRole("alert")
    .getByText("无法读取已绑定的 Passkey。")
    .waitFor();
  await capture(page, "formal-read-error");
  result = { json: [] };
  await button(page, "重新读取").click();
  await list.getByText("尚未绑定 Passkey。").waitFor();
  assert.equal(await page.getByRole("alert").count(), 0);
  await capture(page, "formal-empty");
  result = problem(401, "unauthorized");
  await page.reload();
  await button(page, "使用 Passkey 登录").waitFor();
  assert.equal(await list.count(), 0);
  await page.close();

  const unsupported = await signedInPage(browser);
  await unsupported.addInitScript(() => {
    window.PublicKeyCredential = undefined;
  });
  await unsupported.route("**" + passkeysPath, (route) =>
    route.fulfill({ json: [firstKey] }),
  );
  await unsupported.goto(origin + "/security");
  await unsupported
    .getByText("请在支持 Passkey 的浏览器中添加 Passkey。")
    .waitFor();
  assert.equal(await button(unsupported, "添加 Passkey").count(), 0);
  await button(unsupported, "移除").waitFor();
  await capture(unsupported, "formal-browser-unsupported");
  await unsupported.close();
}

async function attachVirtualAuthenticator(page) {
  const cdp = await page.context().newCDPSession(page);
  await cdp.send("WebAuthn.enable");
  await cdp.send("WebAuthn.addVirtualAuthenticator", {
    options: {
      protocol: "ctap2",
      transport: "internal",
      hasResidentKey: true,
      hasUserVerification: true,
      isUserVerified: true,
      automaticPresenceSimulation: true,
    },
  });
}

async function checkPasskeyActions(browser) {
  const page = await signedInPage(browser);
  await attachVirtualAuthenticator(page);

  let items = [firstKey];
  const registrationOptions = {
    json: {
      publicKey: {
        challenge: Buffer.alloc(32, 7).toString("base64url"),
        rp: { id: "localhost", name: "Bifrost Fixture" },
        user: { id: "Zml4dHVyZQ", name: "fixture", displayName: "Fixture" },
        pubKeyCredParams: [{ type: "public-key", alg: -7 }],
        authenticatorSelection: {
          residentKey: "required",
          userVerification: "required",
        },
        attestation: "none",
      },
    },
  };
  let optionsReply = registrationOptions;
  let saveReply = problem(409, "passkey_conflict");
  const optionsRequests = [];
  const registrations = [];
  const removals = [];
  let removalReply = { status: 204 };
  let holdOptions;
  await page.route("**" + passkeysPath + "/options", async (route) => {
    optionsRequests.push(route.request().method());
    await holdOptions;
    await route.fulfill(optionsReply);
  });
  await page.route("**" + passkeysPath, (route) => {
    const method = route.request().method();
    if (method === "GET") return route.fulfill({ json: items });
    assert.equal(method, "POST");
    const credential = route.request().postDataJSON();
    assert.equal(credential.type, "public-key");
    assert.equal(credential.rawId, credential.id);
    assert.match(credential.id, /^[A-Za-z0-9_-]+$/);
    assert.ok(credential.response.attestationObject);
    const clientData = JSON.parse(
      Buffer.from(credential.response.clientDataJSON, "base64url").toString(),
    );
    assert.equal(clientData.type, "webauthn.create");
    assert.equal(
      clientData.challenge,
      registrationOptions.json.publicKey.challenge,
    );
    assert.equal(clientData.origin, origin);
    registrations.push(credential.id);
    if (saveReply.status === 204) {
      items = [...items, { ...secondKey, id: credential.id }];
    }
    return route.fulfill(saveReply);
  });
  await page.route("**" + passkeysPath + "/*", async (route) => {
    if (route.request().url().endsWith("/options")) return route.fallback();
    assert.equal(route.request().method(), "DELETE");
    const id = new URL(route.request().url()).pathname.split("/").at(-1);
    removals.push(id);
    if (removalReply.status === 204)
      items = items.filter((item) => item.id !== id);
    await route.fulfill(removalReply);
  });
  await page.goto(origin + "/security");
  const add = button(page, "添加 Passkey");
  const alert = page.getByRole("alert");
  for (const [reply, message] of [
    [problem(428, "reauth_required"), "请退出并重新登录，再修改 Passkey。"],
    [problem(409, "passkey_limit"), "这把 Passkey 已绑定，或已达到绑定上限。"],
  ]) {
    optionsReply = reply;
    await add.click();
    await alert.getByText(message).waitFor();
  }
  assert.equal(registrations.length, 0);

  optionsReply = registrationOptions;
  const optionsGate = Promise.withResolvers();
  holdOptions = optionsGate.promise;
  const waited = page.waitForRequest("**" + passkeysPath + "/options");
  await add.evaluate((element) => {
    element.click();
    element.click();
  });
  await waited;
  assert(await add.isDisabled());
  assert(await button(page.getByRole("region", { name: "当前会话" }), "退出登录").isDisabled());
  optionsGate.resolve();
  await alert.getByText("这把 Passkey 已绑定，或已达到绑定上限。").waitFor();
  assert.deepEqual(optionsRequests, ["POST", "POST", "POST"]);
  assert.equal(registrations.length, 1);
  await capture(page, "formal-passkey-conflict");

  saveReply = { status: 204 };
  await add.click();
  const newRow = page.getByRole("row", { name: /尚未使用/ });
  await newRow.waitFor();
  assert.equal(registrations.length, 2);
  const list = page.getByRole("region", { name: "Passkey 列表" });
  await list.press("ArrowRight");
  assert(await list.evaluate((element) => element.matches(":focus-visible")));
  const remove = button(newRow, "移除");
  const removeBox = await remove.boundingBox();
  assert(removeBox && removeBox.width >= 44 && removeBox.height >= 44);
  await remove.press("Enter");
  const dialog = page.getByRole("dialog", { name: "移除 Passkey" });
  const cancel = button(dialog, "取消");
  const confirm = button(dialog, "确认移除");
  await dialog.waitFor();
  await dialog.getByText(/2026-11-02 09:00:00/).waitFor();
  assert(
    await cancel.evaluate((element) => element === document.activeElement),
  );
  for (const control of [cancel, confirm]) {
    const box = await control.boundingBox();
    assert(box && box.height >= 44 && box.x >= 0 && box.x + box.width <= 390);
  }
  await capture(page, "formal-confirm-remove-390");
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  assert(
    await remove.evaluate((element) => element === document.activeElement),
  );
  await remove.click();
  await cancel.click();
  await dialog.waitFor({ state: "hidden" });
  assert.deepEqual(removals, []);

  await remove.press("Enter");
  removalReply = problem(428, "reauth_required");
  await confirm.click();
  await dialog
    .getByRole("alert")
    .getByText("请退出并重新登录，再修改 Passkey。")
    .waitFor();
  await capture(page, "formal-reauth-required");
  removalReply = { status: 204 };
  await confirm.click();
  await newRow.waitFor({ state: "hidden" });
  await page.getByRole("cell", { name: "2026-12-11 10:15:00" }).waitFor();
  await page.waitForFunction(
    () => document.activeElement?.getAttribute("aria-label") === "Passkey 列表",
  );
  assert.deepEqual(removals, [registrations[1], registrations[1]]);
  optionsReply = problem(401, "unauthorized");
  await add.click();
  await button(page, "使用 Passkey 登录").waitFor();
  await page.close();
}

async function checkSignedOutHistory(browser) {
  const page = await signedInPage(browser);
  let active = true;
  const requestsAfterLogout = [];
  const uncaught = [];
  page.on("pageerror", (error) => uncaught.push(error.message));
  page.on("request", (request) => {
    const path = new URL(request.url()).pathname;
    if (!active && path.startsWith("/api/")) requestsAfterLogout.push(path);
  });
  await page.route("**/api/v1/capabilities", (route) =>
    route.fulfill(
      active ? { json: { mode: "synthetic" } } : problem(401, "unauthorized"),
    ),
  );
  const alias = "合成会话内账号";
  await page.route("**/api/v1/accounts", (route) =>
    route.fulfill({
      json: [
        {
          id: "00000000-0000-4000-8000-000000000001",
          alias,
          provider: "binance",
          providerName: "币安",
          wallets: ["funding"],
          enabledFrom: "2026-11-16T00:00:00+08:00",
          disabledAt: null,
          features: { tradeReplay: false },
        },
      ],
    }),
  );
  await page.route("**/api/v1/accounts/providers", (route) =>
    route.fulfill({ json: [] }),
  );
  const late = Promise.withResolvers();
  const lateFinished = Promise.withResolvers();
  await page.route("**" + passkeysPath, async (route) => {
    await late.promise;
    try {
      await route.fulfill({ json: [firstKey] });
    } finally {
      lateFinished.resolve();
    }
  });
  await page.route("**/api/v1/auth/logout", async (route) => {
    assert.equal(route.request().method(), "POST");
    active = false;
    await route.fulfill({ status: 204 });
  });
  await page.goto(origin + "/accounts");
  const account = page.getByRole("textbox", { name: "别名 " + alias });
  await account.waitFor();
  assert.equal(await account.inputValue(), alias);
  const nav = page.getByRole("navigation", { name: "工作台导航" });
  const requested = page.waitForRequest("**" + passkeysPath);
  await nav.getByRole("link", { name: "登录安全" }).click();
  await requested;
  await page.getByText("正在读取 Passkey…").waitFor();
  await button(page.getByRole("region", { name: "当前会话" }), "退出登录").click();
  const signedOut = button(page, "使用 Passkey 登录");
  await signedOut.waitFor();
  await page.goBack();
  await page.waitForURL("**/accounts");
  late.resolve();
  await lateFinished.promise;
  await signedOut.waitFor();
  assert.equal(await account.count(), 0);
  assert.equal(
    await page.getByRole("region", { name: "Passkey 列表" }).count(),
    0,
  );
  assert.equal(await nav.count(), 0);
  await capture(page, "formal-logout-back");
  await page.reload();
  await signedOut.waitFor();
  for (const path of ["/", "/latest", "/accounts", "/security"]) {
    await page.goto(origin + path);
    await signedOut.waitFor();
    assert.equal(await nav.count(), 0);
  }
  assert(requestsAfterLogout.length > 0);
  assert.deepEqual([...new Set(requestsAfterLogout)], ["/api/v1/capabilities"]);
  assert.deepEqual(uncaught, []);
  await page.close();
}

async function checkSyntheticService(browser) {
  const base = new URL(process.env.BIFROST_SMOKE_URL ?? "");
  assert(
    base.protocol === "http:" &&
      ["localhost", "127.0.0.1"].includes(base.hostname),
  );
  assert.equal(base.href, base.origin + "/");
  const passwordFile = process.env.BIFROST_SMOKE_PASSWORD_FILE;
  assert.ok(
    passwordFile,
    "Set BIFROST_SMOKE_PASSWORD_FILE for the synthetic demo admin.",
  );
  const password = (await readFile(passwordFile, "utf8")).trim();

  const page = await browser.newPage({ viewport: viewports.at(-1) });
  page.setDefaultTimeout(8000);
  await page.goto(base.origin + "/accounts");
  await button(page, "使用账号密码").click();
  await page.getByLabel("用户名", { exact: true }).fill("demo");
  await page.getByLabel("密码", { exact: true }).fill(password);
  await button(page, "登录").click();
  const nav = page.getByRole("navigation", { name: "工作台导航" });
  await nav.waitFor();
  const capabilities = await page.request.get(
    base.origin + "/api/v1/capabilities",
  );
  assert.equal((await capabilities.json()).mode, "synthetic");

  await nav.getByRole("link", { name: "登录安全" }).click();
  await page.getByText("尚未绑定 Passkey。").waitFor();
  await attachVirtualAuthenticator(page);
  const register = page.waitForResponse(
    (response) =>
      response.url().endsWith(passkeysPath) &&
      response.request().method() === "POST",
  );
  await button(page, "添加 Passkey").click();
  assert.equal((await register).status(), 204);
  const row = page.getByRole("row", { name: /尚未使用/ });
  await row.waitFor();

  await button(row, "移除").press("Enter");
  const dialog = page.getByRole("dialog", { name: "移除 Passkey" });
  await dialog.waitFor();
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  await row.waitFor();

  await button(page.getByRole("region", { name: "当前会话" }), "退出登录").click();
  const passkeyLogin = button(page, "使用 Passkey 登录");
  await passkeyLogin.waitFor();
  await page.goBack();
  await page.waitForURL("**/accounts");
  await passkeyLogin.waitFor();
  assert.equal(await nav.count(), 0);
  assert.equal(
    (await page.request.get(base.origin + passkeysPath)).status(),
    401,
  );

  await page.goForward();
  await page.waitForURL("**/security");
  await passkeyLogin.click();
  const list = page.getByRole("region", { name: "Passkey 列表" });
  await list
    .getByRole("cell", { name: /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/ })
    .nth(1)
    .waitFor();
  assert.equal(await list.getByText("尚未使用").count(), 0);
  await button(list, "移除").click();
  await button(dialog, "确认移除").click();
  await list.getByText("尚未绑定 Passkey。").waitFor();
  await button(page.getByRole("region", { name: "当前会话" }), "退出登录").click();
  await passkeyLogin.waitFor();
  await page.close();
  console.log(
    "隔离 Go 服务和 PostgreSQL：虚拟认证器真实注册、退出后退、Passkey 登录、最近使用时间及删除通过。",
  );
}

async function checkSyntheticResponses(browser) {
  await offlinePreview(browser);
  const entrypoint = await readFile(new URL("index.html", dist), "utf8");
  const bundle = entrypoint.match(/src="(\/assets\/[^"]+\.js)"/)?.[1];
  assert.ok(bundle);
  const javascript = await readFile(new URL(bundle.slice(1), dist), "utf8");
  for (const exampleText of [
    "硬件安全密钥",
    "已添加演示 Passkey",
    "离线模拟。已填入示例账号与密码",
  ]) {
    assert(!javascript.includes(exampleText), "正式构建应隔离离线演示");
  }

  const page = await signedInPage(browser);
  await page.route("**" + passkeysPath, (route) =>
    route.fulfill({ json: [firstKey, secondKey] }),
  );
  await checkLayout(page, origin + "/security", "formal");
  await page.getByRole("cell", { name: "2026-12-11 10:15:00" }).waitFor();
  await page.getByRole("cell", { name: "2026-10-15 09:00:00" }).waitFor();
  await page.getByRole("cell", { name: "尚未使用" }).waitFor();
  await page.close();
  console.log("四档布局、北京时间、离线模拟通过。");
  await checkReadStates(browser);
  console.log("加载、空列表、失败重试和浏览器能力检测通过。");
  await checkPasskeyActions(browser);
  console.log("虚拟认证器注册、异常反馈、取消与确认移除通过。");
  await checkSignedOutHistory(browser);
  console.log("退出后后退、刷新、直达和延迟响应隔离通过。");
}

let browser;
try {
  browser = await chromium.launch({
    executablePath:
      process.env.CHROME_BIN ||
      "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
  });
  if (syntheticService) await checkSyntheticService(browser);
  else await checkSyntheticResponses(browser);
} finally {
  await browser?.close();
  if (server.listening) await new Promise((resolve) => server.close(resolve));
}
