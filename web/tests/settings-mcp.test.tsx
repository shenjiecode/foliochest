import assert from "node:assert/strict";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { ClientContext } from "../src/lib/hooks";
import { SessionClient } from "../src/lib/client";
import { ConfirmProvider } from "../src/components/forms";
import { MCPSettings } from "../src/features/settings-mcp";
import { state, json } from "./fixtures";

const baseArgs = ["mcp", "--device-dir", "/synthetic/device"];
// Any POST proves an unexpected backend write; the approval selector is pure UI state.
let posts = 0;
const client = new SessionClient(async (path, options) => {
  if (path === "/api/state") return json(state);
  if (path === "/api/mcp/settings") {
    if (options?.method === "POST") {
      posts++;
      throw new Error("审批方式不得写入后端");
    }
    return json({ mode: "stdio", command: "/synthetic/foliochest", args: baseArgs, url: "http://127.0.0.1:7463/mcp" });
  }
  throw new Error("Unexpected settings route " + path);
});
const root = createRoot(document.getElementById("app")!);
function find(name: string): HTMLButtonElement {
  const match = [...document.querySelectorAll<HTMLButtonElement>("button")].find((node) => node.textContent?.trim() === name);
  assert.ok(match, "Missing " + name);
  return match;
}
async function click(name: string) {
  await act(async () => find(name).click());
}
function snippetArgs(): string[] {
  const pre = document.querySelector("pre.path-value");
  assert.ok(pre, "missing stdio snippet");
  const parsed = JSON.parse(pre.textContent!);
  return parsed.mcpServers.foliochest.args;
}
let copied = "";
Object.defineProperty(globalThis.navigator, "clipboard", {
  configurable: true,
  value: { writeText: async (text: string) => { copied = text; } },
});
try {
  await client.refresh();
  await act(async () => root.render(
    <ClientContext value={client}><ConfirmProvider><MCPSettings /></ConfirmProvider></ClientContext>,
  ));
  // Default selection: system popup, args untouched, HTTP credential form hidden.
  assert.deepEqual(snippetArgs(), baseArgs);
  assert.ok(document.body.textContent?.includes("系统弹窗（默认）"));
  assert.ok(document.body.textContent?.includes("弹窗不可用时回退网页"));
  assert.equal(document.querySelector("#client-name"), null);
  // Switching approval mode must not persist anything to the backend.
  await click("客户端原生 (auto)");
  assert.deepEqual(snippetArgs(), [...baseArgs, "--approval", "auto"]);
  assert.equal(posts, 0);
  await click("复制 stdio 配置");
  assert.deepEqual(JSON.parse(copied).mcpServers.foliochest.args, [...baseArgs, "--approval", "auto"]);
  await click("仅网页 (web)");
  assert.deepEqual(snippetArgs(), [...baseArgs, "--approval", "web"]);
  await click("复制 stdio 配置");
  assert.deepEqual(JSON.parse(copied).mcpServers.foliochest.args, [...baseArgs, "--approval", "web"]);
  // Back to default: the flag disappears entirely.
  await click("系统弹窗（默认）");
  assert.deepEqual(snippetArgs(), baseArgs);
  await click("复制 stdio 配置");
  assert.deepEqual(JSON.parse(copied).mcpServers.foliochest.args, baseArgs);
  assert.equal(posts, 0, "approval selector must never POST /api/mcp/settings");
} finally {
  await act(async () => root.unmount());
}
console.log("Stdio approval snippet selector: native omits --approval, auto/web append it, backend untouched.");
