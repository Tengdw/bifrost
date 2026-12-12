import assert from "node:assert/strict";
import { readdir, readFile } from "node:fs/promises";

const webDist = new URL("../../../web/dist/", import.meta.url);
const previewDist = new URL("../../../ui-preview/dist/", import.meta.url);
const preview = await readFile(new URL("index.html", previewDist), "utf8");
assert.deepEqual(await readdir(previewDist), ["index.html"], "离线构建必须为单文件");

const assets = new URL("assets/", webDist);
const chunks = (await readdir(assets)).filter((file) => file.endsWith(".js"));
assert(chunks.length > 0, "正式构建应生成 JavaScript");
const web = (
  await Promise.all(chunks.map((file) => readFile(new URL(file, assets), "utf8")))
).join("\n");

for (const text of [
  "示例场景",
  "正在模拟采集",
  "新绑定的示例账号暂无历史数据",
  "已添加演示 Passkey",
  "离线模拟。已填入示例账号与密码",
]) {
  assert(preview.includes(text), `离线构建应包含此示例操作的文案：${text}`);
  assert(!web.includes(text), `正式构建混入离线模拟：${text}`);
}
console.log(`离线单文件与正式构建的 ${chunks.length} 个 JS 分块隔离通过。`);
