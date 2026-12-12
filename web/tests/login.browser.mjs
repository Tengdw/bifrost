import assert from "node:assert/strict";
import { mkdir, readFile } from "node:fs/promises";
import { join } from "node:path";
import { createServer } from "node:http";
import { chromium } from "playwright-core";

const dist = new URL("../dist/", import.meta.url);
const preview = new URL(
  "../../ui-preview/dist/index.html#/login",
  import.meta.url,
);
const screenshots = process.env.BIFROST_LOGIN_SCREENSHOTS;
const viewports = [
  [1440, 1000],
  [1280, 960],
  [768, 1024],
  [390, 844],
];

async function capture(page, name) {
  if (!screenshots) return;
  await mkdir(screenshots, { recursive: true });
  await page.screenshot({
    path: join(screenshots, name + ".png"),
    animations: "disabled",
  });
}

function problem(status, code) {
  return { status, json: { code, message: code, requestId: "login-fixture" } };
}

const server = createServer(async (request, response) => {
  const { pathname } = new URL(request.url, "http://localhost");
  if (pathname.startsWith("/api/")) {
    return response
      .writeHead(401, { "Content-Type": "application/json" })
      .end(JSON.stringify(problem(401, "unauthorized").json));
  }
  const asset = /^\/assets\/[\w.-]+\.(js|css)$/.exec(pathname);
  const file = await readFile(
    new URL(asset ? pathname.slice(1) : "index.html", dist),
  ).catch(() => null);
  if (!file) return response.writeHead(404).end();
  const type =
    asset?.[1] === "js"
      ? "text/javascript"
      : asset?.[1] === "css"
        ? "text/css"
        : "text/html";
  response.writeHead(200, { "Content-Type": type }).end(file);
});
await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
const origin = `http://127.0.0.1:${server.address().port}`;
let browser;
try {
  browser = await chromium.launch({
    executablePath:
      process.env.CHROME_BIN ||
      "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
  });
  const page = await browser.newPage();
  page.setDefaultTimeout(5000);
  const protectedPage = origin + "/accounts?source=login-test";
  const requests = [];
  page.on("request", (request) => {
    const { pathname } = new URL(request.url());
    if (pathname.startsWith("/api/")) requests.push(pathname);
  });
  const navigation = page.getByRole("navigation", { name: "工作台导航" });
  const button = (name) => page.getByRole("button", { name, exact: true });
  const username = page.getByLabel("用户名", { exact: true });
  const password = page.getByLabel("密码", { exact: true });
  for (const [width, height] of viewports) {
    await page.setViewportSize({ width, height });
    await page.goto(protectedPage);
    const card = page.getByRole("region", { name: "登录工作区" });
    await button("使用 Passkey 登录").waitFor();
    assert.equal(await navigation.count(), 0);
    assert.equal(page.url(), protectedPage);
    assert.deepEqual([...new Set(requests)], ["/api/v1/capabilities"]);
    const box = await card.boundingBox();
    assert.equal(
      box.width,
      Math.min(420, width - 48),
      width + "px 登录卡片宽度",
    );
    assert.equal(box.x + box.width / 2, width / 2, width + "px 水平居中");
    assert(
      Math.abs(box.y + box.height / 2 - height / 2) <= 1,
      width + "px 垂直居中",
    );
    assert.equal(
      await page.evaluate(() => document.documentElement.scrollWidth),
      width,
    );
    await capture(page, "formal-passkey-" + width);
    await page.keyboard.press("Tab");
    assert(
      await button("使用 Passkey 登录").evaluate((node) =>
        node.matches(":focus-visible"),
      ),
    );
    await page.keyboard.press("Tab");
    assert(
      await button("使用账号密码").evaluate(
        (node) => node === document.activeElement,
      ),
    );
    await page.keyboard.press("Enter");
    assert(await username.evaluate((node) => node.matches(":focus-visible")));
    assert.equal(await username.inputValue(), "");
    assert.equal(await password.inputValue(), "");
    for (const control of [
      username,
      password,
      button("登录"),
      button("返回 Passkey 登录"),
    ]) {
      const bounds = await control.boundingBox();
      assert(bounds && bounds.x >= 0 && bounds.x + bounds.width <= width);
      if (width === 390) assert(bounds.height >= 44, "移动端触控区至少 44px");
    }
    await capture(page, "formal-password-" + width);
    await button("返回 Passkey 登录").press("Enter");
    assert(
      await button("使用 Passkey 登录").evaluate((node) =>
        node.matches(":focus-visible"),
      ),
    );
  }
  await button("使用账号密码").click();
  await username.fill("login-fixture");
  const wrongPassword = "incorrect fixture input";
  await password.fill(wrongPassword);
  const { promise: waiting, resolve: resume } = Promise.withResolvers();
  const passwordRequests = [];
  page.on("request", (request) => {
    if (request.url().endsWith("/auth/login"))
      passwordRequests.push(request.postDataJSON());
  });
  let passwordResult = problem(401, "unauthorized");
  await page.route("**/api/v1/auth/login", async (route) => {
    await waiting;
    assert.equal(route.request().method(), "POST");
    await route.fulfill(passwordResult);
  });
  const passwordResponse = page.waitForResponse("**/api/v1/auth/login");
  await password.evaluate((input) => {
    input.form.requestSubmit();
    input.form.requestSubmit();
  });
  await page.getByRole("status").getByText("正在验证身份…").waitFor();
  assert(
    await page.getByRole("button", { name: "登录", exact: true }).isDisabled(),
  );
  assert(
    await page.getByRole("button", { name: "返回 Passkey 登录" }).isDisabled(),
  );
  resume();
  await passwordResponse;
  await page.getByRole("alert").getByText("用户名或密码错误。").waitFor();
  assert.deepEqual(passwordRequests, [
    { username: "login-fixture", password: wrongPassword },
  ]);
  // 清空合成输入后再截图。
  await username.clear();
  await password.clear();
  await capture(page, "formal-password-error");
  await username.fill("login-fixture");
  await password.fill(wrongPassword);
  for (const [response, message] of [
    [
      { ...problem(429, "try_again_later"), headers: { "Retry-After": "60" } },
      "尝试次数过多，请稍后再试。",
    ],
    [problem(503, "unavailable"), "登录失败，请重试。"],
  ]) {
    passwordResult = response;
    await button("登录").click();
    await page.getByRole("alert").getByText(message).waitFor();
    assert(await button("登录").isEnabled());
  }

  let capabilityResult = problem(503, "unavailable");
  await page.route("**/api/v1/capabilities", (route) =>
    route.fulfill(capabilityResult),
  );
  await page.route("**/api/v1/display-precision?**", (route) =>
    route.fulfill(problem(503, "unavailable")),
  );
  passwordResult = { status: 204 };
  await password.fill("correct fixture input");
  await button("登录").click();
  await page.getByRole("alert").getByText("工作区读取失败").waitFor();
  assert.equal(await navigation.count(), 0);
  assert(
    requests.every((path) =>
      ["/api/v1/capabilities", "/api/v1/auth/login"].includes(path),
    ),
  );
  await capture(page, "formal-capabilities-error");
  capabilityResult = { status: 200, json: { mode: "snapshot" } };
  await page.route(
    (url) =>
      url.pathname === "/api/v1/overview" &&
      url.searchParams.get("basis") === "latest",
    (route) => route.fulfill(problem(404, "no_snapshot")),
  );
  await button("重新读取").click();
  await page.getByText("暂无已采集批次", { exact: true }).waitFor();
  await navigation.getByRole("link", { name: "最新采集" }).waitFor();
  assert.deepEqual(await navigation.getByRole("link").allTextContents(), [
    "最新采集",
    "登录安全",
  ]);
  assert.equal(page.url(), protectedPage);
  assert(!requests.includes("/api/v1/accounts"));

  const unsupported = await browser.newPage({
    viewport: { width: 390, height: 844 },
  });
  await unsupported.addInitScript(() => {
    window.PublicKeyCredential = undefined;
  });
  await unsupported.goto(origin + "/security");
  await unsupported
    .getByText("此浏览器无法使用 Passkey，请使用账号密码。")
    .waitFor();
  assert(
    await unsupported
      .getByRole("button", { name: "登录", exact: true })
      .isEnabled(),
  );
  assert.equal(
    await unsupported.getByRole("button", { name: /Passkey/ }).count(),
    0,
  );
  await capture(unsupported, "formal-passkey-unavailable");
  await unsupported.close();

  const cancelled = await browser.newPage();
  cancelled.setDefaultTimeout(5000);
  // 在浏览器 WebAuthn 边界复现用户取消时的返回值。
  await cancelled.addInitScript(() => {
    navigator.credentials.get = async () => {
      throw new DOMException("Cancelled", "NotAllowedError");
    };
  });
  await cancelled.route("**/api/v1/auth/login/passkey/options", (route) =>
    route.fulfill({
      json: {
        publicKey: {
          challenge: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
          rpId: "127.0.0.1",
          userVerification: "required",
        },
      },
    }),
  );
  const finishRequests = [];
  cancelled.on("request", (request) => {
    if (request.url().endsWith("/auth/login/passkey"))
      finishRequests.push(request.url());
  });
  await cancelled.goto(origin + "/security");
  const passkey = cancelled.getByRole("button", { name: "使用 Passkey 登录" });
  await passkey.click();
  await cancelled
    .getByRole("alert")
    .getByText(/Passkey 验证未完成，可能已取消或超时/)
    .waitFor();
  assert.equal(finishRequests.length, 0);
  assert(await passkey.isEnabled());
  await capture(cancelled, "formal-passkey-cancelled");
  await cancelled.route("**/api/v1/auth/login/passkey/options", (route) =>
    route.fulfill(problem(503, "unavailable")),
  );
  await passkey.click();
  await cancelled
    .getByRole("alert")
    .getByText(/无法使用这把 Passkey 登录/)
    .waitFor();
  assert.equal(finishRequests.length, 0);
  assert(await passkey.isEnabled());
  await cancelled.getByRole("button", { name: "使用账号密码" }).click();
  await cancelled.getByLabel("用户名", { exact: true }).waitFor();
  assert.equal(await cancelled.getByRole("alert").count(), 0);
  await cancelled.close();
  const offline = await browser.newPage({ offline: true });
  offline.setDefaultTimeout(5000);
  const onlineRequests = [];
  offline.on("request", (request) => {
    if (/^https?:/.test(request.url())) onlineRequests.push(request.url());
  });
  for (const [width, height] of viewports) {
    await offline.setViewportSize({ width, height });
    await offline.goto(preview.href);
    const card = offline.getByRole("region", { name: "登录工作区" });
    await card.getByRole("button", { name: "使用 Passkey 登录" }).waitFor();
    const box = await card.boundingBox();
    assert(box && box.width === Math.min(420, width - 48));
    assert(Math.abs(box.y + box.height / 2 - height / 2) <= 1);
    await capture(offline, "preview-login-" + width);
  }
  await offline.getByRole("button", { name: "账号密码登录" }).click();
  await offline.waitForURL("**#/dashboard");
  assert.deepEqual(onlineRequests, []);
  await offline.close();
  console.log(
    "两端四档布局、键盘切换、登录错误与重试、重复提交、能力读取和离线密码模拟通过。",
  );
} finally {
  await browser?.close();
  await new Promise((resolve) => server.close(resolve));
}
