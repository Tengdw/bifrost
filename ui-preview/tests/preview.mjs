import assert from "node:assert/strict";
import { chromium } from "playwright-core";
import { fileURLToPath } from "node:url";

const entry = new URL("../dist/index.html", import.meta.url).href;
const output = fileURLToPath(new URL("../screenshots/", import.meta.url));
const routes = ["dashboard", "holdings", "positions", "replay", "accounts", "security", "login"];
const browser = await chromium.launch({
  executablePath: process.env.CHROME_BIN || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
});
try {
  const page = await browser.newPage({ offline: true });
  const failures = [];
  page.on("pageerror", (error) => failures.push(error.message));
  page.on("request", (request) => {
    if (/^https?:/.test(request.url())) failures.push(request.url());
  });
  page.setDefaultTimeout(5000);
  const button = (name) => page.getByRole("button", { name, exact: true });
  const link = (name) => page.getByRole("link", { name, exact: true });
  async function settle() {
    await page.locator("h1:visible").first().waitFor();
    await page.evaluate(async () => {
      await document.fonts.ready;
      await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    });
  }
  async function screenshot(name) {
    await settle();
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - innerWidth);
    assert.equal(overflow, 0, name + " 页面横向溢出");
    await page.screenshot({ path: output + name + ".png", fullPage: true, animations: "disabled" });
  }
  for (const [width, height] of [
    [1280, 960],
    [1440, 1000],
    [768, 1024],
    [390, 844],
  ]) {
    await page.setViewportSize({ width, height });
    for (const route of routes) {
      await page.goto(entry + "#/" + route);
      await page.reload();
      if (route === "replay") await button("选择主账号 · 币安").click();
      await screenshot(route + "-" + width);
    }
    console.log(width + "px · 7 screens");
  }
  await page.goto(entry);
  await page.reload();
  await link("最新采集").click();
  await link("合约仓位").click();
  await page.goBack();
  await page.waitForURL("**#/holdings");
  await page.goForward();
  await page.waitForURL("**#/positions");
  await link("账号管理").click();
  await button("绑定只读账号").click();
  await page.getByRole("dialog").waitFor();
  await screenshot("bind-mobile");
  await page.keyboard.press("Escape");
  await link("持仓变动").click();
  await page.waitForURL("**#/replay?accountId=0");
  await page.getByLabel("开始日期").fill("2026-01-01");
  await button("查询持仓变动").click();
  await page.getByText("按北京时间最多查询连续 90 天。").waitFor();
  await page.getByLabel("开始日期").fill("2026-11-10");
  await button("查询持仓变动").click();
  await page.getByRole("heading", { name: "BTC 持仓核对" }).waitFor();
  await link("持仓明细").click();
  await button("立即采集").click();
  await page.getByText("模拟采集完成。").waitFor();
  await button("类别").click();
  await page.getByText("美股", { exact: true }).first().waitFor();
  await link("登录安全").click();
  await button("添加 Passkey").click();
  await button("确认添加").click();
  await page.getByText("示例设备 1", { exact: true }).waitFor();
  await button("退出登录").click();
  await page.waitForURL("**#/login");
  await button("使用 Passkey 登录").waitFor();
  await page.goBack();
  await page.waitForFunction(() => location.hash === "#/login");
  await button("使用 Passkey 登录").click();
  await page.waitForURL("**#/dashboard");
  await button("隐藏金额和数量").click();
  await link("最新采集").click();
  await page.getByText("****", { exact: true }).first().waitFor();
  await link("资产分析").click();
  await button("显示金额和数量").click();
  await page.getByLabel("账户范围").selectOption("0");
  await page.getByText("7天", { exact: true }).click();
  await page.getByRole("group", { name: "资产走势，最近 7 天" }).waitFor();
  await button("查看账号分布").click();
  await page.getByRole("dialog").waitFor();
  await page.keyboard.press("Escape");
  await page.getByLabel("账户范围").selectOption("all");
  await page.getByText("按钱包", { exact: true }).click();
  await page.getByText("交易账户净权益", { exact: true }).first().waitFor();
  await page.getByText("按标的", { exact: true }).click();
  await button("其他").click();
  await page.getByText("BNB", { exact: true }).waitFor();
  await page.getByRole("button", { name: /^2026-11-16 每日盈亏/ }).click();
  await page.getByRole("dialog").waitFor();
  await page.keyboard.press("Escape");
  await button("空数据").click();
  await button("模拟首次采集").click();
  await button("采集失败").click();
  await button("重新采集").click();
  await button("缺价").click();
  await page.getByRole("heading", { name: "已估值小计" }).waitFor();
  await screenshot("missing-price-mobile");
  await button("缺流水").click();
  await page.getByRole("heading", { name: "最新权益" }).waitFor();
  await button("空数据").click();
  await link("最新采集").click();
  await page.getByRole("heading", { name: "暂无采集快照" }).waitFor();
  await button("立即采集").click();
  await page.getByRole("heading", { name: "本批资产估值摘要" }).waitFor();
  await link("账号管理").click();
  await button("绑定只读账号").click();
  await button("确认绑定").click();
  await button("停用").first().click();
  await button("确认停用").click();
  await link("最新采集").click();
  await page.locator("#collection-wallet-selection").click();
  assert.equal(await page.getByRole("checkbox", { name: "现货" }).count(), 0);
  for (const checkbox of await page.getByRole("checkbox").all()) await checkbox.uncheck();
  assert.equal(await button("立即采集").isDisabled(), true);
  await page.keyboard.press("Escape");
  await page.getByLabel("账号范围").selectOption("0");
  assert.equal(await button("立即采集").isDisabled(), true);
  await page.getByLabel("账号范围").selectOption("2");
  await page.getByRole("heading", { name: "暂无采集快照" }).waitFor();
  await link("资产分析").click();
  await button("返回全部账号").click();
  await page.getByLabel("账户范围").selectOption("1");
  const legend = page.getByRole("list", { name: "分组金额与占比" });
  await legend.getByText("交易账户净权益", { exact: true }).waitFor();
  assert.equal(await legend.getByText("BTC", { exact: true }).count(), 0);
  assert.deepEqual(failures, []);
  console.log("Offline navigation, scenarios and dialogs passed.");
} finally {
  await browser.close();
}
