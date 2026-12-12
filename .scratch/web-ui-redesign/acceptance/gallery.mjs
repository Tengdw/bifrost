import assert from "node:assert/strict";
import { open, readFile, rename, writeFile } from "node:fs/promises";
import { basename, dirname, join, resolve } from "node:path";

const widths = [1440, 1280, 768, 390];
const pages = [
  {
    id: "dashboard",
    label: "资产分析",
    formal: "overview/formal",
    cases: [
      ["账号明细弹窗", "overview/formal-dialog-390"],
      ["显隐与账号明细", "overview/formal-hidden-dialog-390"],
      ["缺流水的日期明细", "history/formal-detail-390"],
      ["日历请求失败", "history/formal-calendar-error-390"],
    ],
  },
  {
    id: "holdings",
    label: "最新采集 · 持仓明细",
    formal: "holdings/holdings",
    cases: [
      ["价格和汇率证据", "holdings/holdings-evidence-390"],
      ["缺价和旧观察", "holdings/holdings-missing-390"],
      ["无采集批次", "holdings/holdings-empty-390"],
      ["读取失败", "holdings/holdings-failure-390"],
      ["采集等待重试", "holdings/holdings-retry-1440"],
    ],
  },
  {
    id: "positions",
    label: "最新采集 · 合约仓位",
    formal: "positions/web-positions",
    cases: [
      ["加载", "positions/web-positions-loading-1440"],
      ["无仓位", "positions/web-positions-empty-390"],
      ["明细不完整", "positions/web-positions-partial-390"],
      ["未观察", "positions/web-positions-unobserved-390"],
      ["读取失败", "positions/web-positions-failure-390"],
      ["表格内滚动", "positions/web-positions-scroll-390"],
    ],
  },
  {
    id: "replay",
    label: "最新采集 · 交易重放",
    formal: "replay/formal",
    cases: [
      ["加载", "replay/formal-loading"],
      ["无成交", "replay/formal-no-fills"],
      ["覆盖不完整", "replay/formal-partial"],
      ["未覆盖", "replay/formal-uncovered"],
      ["读取失败", "replay/formal-error"],
    ],
  },
  {
    id: "accounts",
    label: "账号管理",
    formal: "account-replay/formal-accounts",
    cases: [
      ["加载", "accounts/accounts-loading"],
      ["空列表", "accounts/accounts-empty"],
      ["读取失败", "accounts/accounts-read-error"],
      ["绑定 OKX", "accounts/bind-okx-mobile"],
      ["轮换凭据", "accounts/rotate-okx-mobile"],
      ["确认停用", "accounts/disable-mobile"],
    ],
  },
  {
    id: "security",
    label: "登录安全",
    formal: "security/formal",
    cases: [
      ["确认移除 Passkey", "security/formal-confirm-remove-390"],
      ["Passkey 冲突", "security/formal-passkey-conflict"],
      ["重新认证", "security/formal-reauth-required"],
      ["退出后退", "security/formal-logout-back"],
      ["读取失败", "security/formal-read-error"],
    ],
  },
  {
    id: "login",
    label: "登录",
    formal: "login/formal-passkey",
    cases: [
      ...widths.map((width) => [`密码登录 ${width}px`, `login/formal-password-${width}`]),
      ["密码错误", "login/formal-password-error"],
      ["取消 Passkey 验证", "login/formal-passkey-cancelled"],
      ["Passkey 不可用", "login/formal-passkey-unavailable"],
      ["能力读取失败", "login/formal-capabilities-error"],
      ["读取工作区", "shell/shell-loading"],
    ],
  },
];

async function verifyPNG(path, width) {
  const file = await open(path);
  try {
    const png = Buffer.alloc(24);
    const { bytesRead } = await file.read(png);
    assert.equal(bytesRead, png.length, path);
    assert.equal(png.subarray(0, 8).toString("hex"), "89504e470d0a1a0a", path);
    if (width) assert.equal(png.readUInt32BE(16), width, path);
  } finally {
    await file.close();
  }
}

assert(process.argv[2], "用法：node gallery.mjs <验收运行目录>");
const run = resolve(process.argv[2]);
for (const { id, formal, cases } of pages) {
  for (const width of widths) {
    await verifyPNG(join(run, "baseline", `${id}-${width}.png`), width);
    await verifyPNG(join(run, "formal", `${formal}-${width}.png`), width);
    await verifyPNG(join(run, "preview", `${id}-${width}.png`), width);
  }
  for (const [, path] of cases) await verifyPNG(join(run, "formal", path + ".png"));
}

const environment = await readFile(join(run, "environment.txt"), "utf8");
const revision = /^HEAD ([0-9a-f]{40})$/m.exec(environment)?.[1];
assert(revision, "缺少正式构建的源码版本");
const template = await readFile(new URL("./gallery.html", import.meta.url), "utf8");
const data = JSON.stringify({
  run: basename(run),
  revision,
  widths,
  pages,
}).replaceAll("<", "\\u003c");
const index = join(dirname(run), "index.html");
const stagingIndex = join(run, "index.pending");
await writeFile(stagingIndex, template.replace("/* GALLERY_DATA */", data));
await rename(stagingIndex, index);
console.log(`已校验 28 张正式基础图、28 张冻结基准、28 张当前离线图及异常截图：${index}`);
