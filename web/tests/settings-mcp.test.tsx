import assert from "node:assert/strict";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { ClientContext } from "../src/lib/hooks";
import { SessionClient } from "../src/lib/client";
import { ConfirmProvider } from "../src/components/forms";
import { MCPSettings } from "../src/features/settings-mcp";
import { state, json } from "./fixtures";

let revokedOAuth = "";
let createdStatic = "";
const client = new SessionClient(async (path, options) => {
  if (path === "/api/state") return json(state);
  if (path === "/api/oauth/clients") {
    return json([
      {
        id: "oa_gemini",
        name: "Gemini App",
        redirect_uris: ["https://gemini.google.com/callback"],
        created_at: "2026-01-01T00:00:00Z",
      },
    ]);
  }
  if (path === "/api/oauth/clients/revoke") {
    revokedOAuth = JSON.parse(String(options?.body)).id;
    return json({ ok: true });
  }
  if (path === "/api/clients") return json([]);
  if (path === "/api/clients/create") {
    const body = JSON.parse(String(options?.body));
    createdStatic = body.name;
    return json({
      client: {
        id: "st_1",
        name: body.name,
        created_at: "2026-01-01T00:00:00Z",
      },
      token: "kf_synthetic_token",
      url: "https://vault.example.com/mcp",
    });
  }
  throw new Error("Unexpected MCP settings route " + path);
});
const root = createRoot(document.getElementById("app")!);
function find(name: string): HTMLButtonElement {
  const match = [...document.querySelectorAll<HTMLButtonElement>("button")].find(
    (node) => node.textContent?.trim() === name,
  );
  assert.ok(match, "Missing " + name);
  return match;
}
async function click(name: string) {
  await act(async () => find(name).click());
}
let copied = "";
Object.defineProperty(globalThis.navigator, "clipboard", {
  configurable: true,
  value: {
    writeText: async (text: string) => {
      copied = text;
    },
  },
});
try {
  await client.refresh();
  await act(async () =>
    root.render(
      <ClientContext value={client}>
        <ConfirmProvider>
          <MCPSettings publicURL="https://vault.example.com" />
        </ConfirmProvider>
      </ClientContext>,
    ),
  );
  assert.ok(document.body.textContent?.includes("https://vault.example.com/mcp"));
  assert.ok(document.body.textContent?.includes("Gemini App"));
  await click("复制 MCP 地址");
  assert.equal(copied, "https://vault.example.com/mcp");
  await click("撤销");
  const dialogConfirm = [
    ...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button'),
  ].find((node) => node.textContent?.trim() === "撤销");
  assert.ok(dialogConfirm, "Missing dialog confirm 撤销");
  await act(async () => dialogConfirm.click());
  assert.equal(revokedOAuth, "oa_gemini");
  assert.ok(!document.body.textContent?.includes("Gemini App"));

  const input = document.querySelector<HTMLInputElement>("#client-name")!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(
      input,
      "Gemini CLI",
    );
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await act(async () => {
    document
      .querySelector("form:has(.client-create)")!
      .dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
  });
  assert.equal(createdStatic, "Gemini CLI");
  assert.ok(document.body.textContent?.includes("kf_synthetic_token"));
} finally {
  await act(async () => root.unmount());
}
console.log("Remote MCP endpoint, OAuth 2.1 revocation and static Bearer credential tests passed.");
