import assert from "node:assert/strict";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { ClientContext } from "../src/lib/hooks";
import { SessionClient } from "../src/lib/client";
import { ConfirmProvider } from "../src/components/forms";
import { Settings } from "../src/features/settings";
import { FeishuSettingsView } from "../src/features/settings-feishu";
import { GroupManagement } from "../src/features/management";
import { validatePassword } from "../src/features/unlock";
import { state, json } from "./fixtures";
import type { FeishuSettings, Group } from "../src/lib/types";

assert.throws(() => validatePassword("short", "short"), /至少/);
validatePassword("字".repeat(12), "字".repeat(12));
assert.throws(
  () => validatePassword("字".repeat(342), "字".repeat(342)),
  /1024/,
);
assert.throws(() => validatePassword("a".repeat(12), "b".repeat(12)), /不一致/);

const host = document.getElementById("app")!,
  root = createRoot(host);

function find(name: string): HTMLButtonElement {
  const button = [
    ...document.querySelectorAll<HTMLButtonElement>("button"),
  ].find(
    (b) => (b.getAttribute("aria-label") || b.textContent?.trim()) === name,
  );
  assert.ok(button, "Missing " + name);
  return button;
}
async function click(node: HTMLElement) {
  await act(async () => {
    node.dispatchEvent(
      new MouseEvent("mousedown", { bubbles: true, button: 0 }),
    );
    node.click();
  });
}
async function fill(selector: string, value: string) {
  const node = document.querySelector<HTMLInputElement>(selector)!;
  assert.ok(node, selector);
  await act(async () => {
    Object.getOwnPropertyDescriptor(
      HTMLInputElement.prototype,
      "value",
    )!.set!.call(node, value);
    node.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
async function submit(selector: string) {
  await act(async () => {
    document
      .querySelector(selector)!
      .dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
  });
}

try {
  // 1. Feishu settings form: saves config, preserves masked secrets, and triggers test card.
  let savedFeishu: any = null;
  let testSent = 0;
  let feishuState: FeishuSettings = {
    enabled: false,
    app_id: "",
    app_secret_set: false,
    receive_id_type: "open_id",
    receive_id: "",
    verification_token_set: false,
    encrypt_key_set: false,
    base_url: "https://open.feishu.cn",
    callback_url: "https://vault.example.com/api/webhooks/feishu",
  };
  const feishuClient = new SessionClient(async (path, options) => {
    if (path === "/api/state") return json(state);
    if (path === "/api/feishu/settings") {
      if (options?.method === "POST") {
        savedFeishu = JSON.parse(String(options.body));
        feishuState = {
          ...feishuState,
          enabled: savedFeishu.enabled,
          app_id: savedFeishu.app_id,
          receive_id: savedFeishu.receive_id,
          app_secret_set: true,
          verification_token_set: true,
        };
        return json(feishuState);
      }
      return json(feishuState);
    }
    if (path === "/api/feishu/test") {
      testSent++;
      return json({ ok: true });
    }
    throw new Error("Unexpected feishu route " + path);
  });
  await feishuClient.refresh();
  await act(async () =>
    root.render(
      <ClientContext value={feishuClient}>
        <ConfirmProvider>
          <FeishuSettingsView />
        </ConfirmProvider>
      </ClientContext>,
    ),
  );
  assert.ok(
    document.body.textContent?.includes(
      "https://vault.example.com/api/webhooks/feishu",
    ),
  );
  await click(find("启用飞书互动卡片审批"));
  await fill("#feishu-app-id", "cli_demo");
  await fill("#feishu-app-secret", "sec_demo");
  await fill("#feishu-receive-id", "ou_demo");
  await fill("#feishu-verify-token", "tok_demo");
  await submit("form:has(#feishu-app-id)");
  assert.equal(savedFeishu.enabled, true);
  assert.equal(savedFeishu.app_id, "cli_demo");
  assert.equal(savedFeishu.app_secret, "sec_demo");
  assert.equal(
    document.querySelector<HTMLInputElement>("#feishu-app-secret")?.value,
    "",
  );
  await click(find("发送测试卡片"));
  assert.equal(testSent, 1);

  // 2. Changing the source props after opening does not change the reviewed group members.
  const source: Group = {
    name: "工作",
    count: 1,
    deleted_count: 1,
    blocked: 0,
    members: [
      { key: "normal", expected_revision: "a" },
      { key: "trash", expected_revision: "b" },
    ],
  };
  let groupBody: any;
  const groupClient = new SessionClient(async (path, options) => {
    if (path === "/api/state") return json(state);
    if (path === "/api/groups/edit") {
      groupBody = JSON.parse(String(options?.body));
      return json([]);
    }
    throw new Error("Unexpected group route");
  });
  await groupClient.refresh();
  const render = (group: Group) => (
    <ClientContext value={groupClient}>
      <ConfirmProvider>
        <GroupManagement
          source={group}
          members={[]}
          groups={[group]}
          format={3}
          onClose={() => {}}
          onChanged={() => {}}
        />
      </ConfirmProvider>
    </ClientContext>
  );
  await act(async () => root.render(render(source)));
  await fill("#target-group", "新组");
  await act(async () =>
    root.render(
      render({
        ...source,
        count: 2,
        members: [
          ...source.members,
          { key: "new-offline-member", expected_revision: "c" },
        ],
      }),
    ),
  );
  await submit("#group-form");
  await click(find("确认"));
  assert.deepEqual(groupBody.expected, source.members);
  assert.equal(groupBody.target, "新组");

  // 3. Explicit format upgrade requires target_format and confirmation.
  let upgradeBody: any,
    server = { ...state, vault: { ...state.vault, format: 2 } };
  const upgradeClient = new SessionClient(async (path, options) => {
    if (path === "/api/state") return json(server);
    if (path === "/api/vault/upgrade") {
      upgradeBody = JSON.parse(String(options?.body));
      server = { ...server, authenticated: false };
      return json({ ok: true });
    }
    throw new Error("Unexpected upgrade route " + path);
  });
  await upgradeClient.refresh();
  await act(async () =>
    root.render(
      <ClientContext value={upgradeClient}>
        <ConfirmProvider>
          <Settings state={server} onOpen={() => {}} />
        </ConfirmProvider>
      </ClientContext>,
    ),
  );
  await click(find("升级为格式 3"));
  await fill("#current-password", "synthetic-upgrade-password");
  await submit("#password-change");
  assert.equal(upgradeBody, undefined);
  await click(
    document.querySelector<HTMLInputElement>(
      '#password-change input[type="checkbox"]',
    )!,
  );
  assert.equal(
    document.querySelector<HTMLInputElement>("#current-password")?.value,
    "",
  );
  await fill("#current-password", "synthetic-upgrade-password");
  await submit("#password-change");
  assert.deepEqual(upgradeBody, {
    password: "synthetic-upgrade-password",
    confirmed: true,
    target_format: 3,
  });
  assert.equal(upgradeClient.getSnapshot().state?.authenticated, false);
} finally {
  await act(async () => root.unmount());
}
console.log(
  "Feishu settings, full reviewed group snapshots and explicit upgrade tests passed.",
);
