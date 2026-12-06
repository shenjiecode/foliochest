import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Field, SettingRow } from "@/components/common";
import { ErrorNotice, Notice } from "@/components/forms";
import { useClient, useResource, useTask } from "@/lib/hooks";
import type { FeishuSettings } from "@/lib/types";

export function FeishuSettingsView() {
  const resource = useResource<FeishuSettings>("/api/feishu/settings");
  return (
    <section className="settings-section">
      <h2>飞书机器人一键审批</h2>
      <p className="settings-footnote">
        启用后，需要授权（ask）的读取/修改以及 AI 提交的新建草稿与删除申请，将自动发送互动卡片到飞书；在飞书点击「批准 / 拒绝」即可直接放行并返回给 AI，无需切换网页。
      </p>
      <ErrorNotice message={resource.error} />
      {resource.loading ? (
        <p>正在读取飞书配置…</p>
      ) : (
        resource.data && <FeishuForm initial={resource.data} />
      )}
    </section>
  );
}

function FeishuForm({ initial }: { initial: FeishuSettings }) {
  const [enabled, setEnabled] = useState(initial.enabled),
    [appID, setAppID] = useState(initial.app_id),
    [appSecret, setAppSecret] = useState(""),
    [receiveType, setReceiveType] = useState(initial.receive_id_type || "open_id"),
    [receiveID, setReceiveID] = useState(initial.receive_id),
    [verifyToken, setVerifyToken] = useState(""),
    [encryptKey, setEncryptKey] = useState(""),
    [baseURL, setBaseURL] = useState(initial.base_url),
    [secretSet, setSecretSet] = useState(initial.app_secret_set),
    [verifySet, setVerifySet] = useState(initial.verification_token_set),
    [encryptSet, setEncryptSet] = useState(initial.encrypt_key_set);

  const task = useTask(),
    testTask = useTask(),
    client = useClient();

  const busy = task.busy || testTask.busy;

  return (
    <>
      <Notice>
        在飞书开放平台开启机器人能力，并在「事件与回调 → 回调配置（HTTP）」填入下方回调地址，订阅「卡片回传交互（card.action.trigger）」：
      </Notice>
      <div className="setting-row">
        <div>
          <h3>卡片回调地址（HTTP）</h3>
          <p className="path-value">{initial.callback_url}</p>
        </div>
        <Button
          type="button"
          variant="outline"
          disabled={busy}
          onClick={() =>
            void task.run(
              async (ctx) => {
                ctx.assert();
                await navigator.clipboard.writeText(initial.callback_url);
              },
              () => client.notice("飞书回调地址已复制。"),
            )
          }
        >
          复制地址
        </Button>
      </div>

      <form
        className="section-action"
        onSubmit={(e) => {
          e.preventDefault();
          void task.run(
            async (ctx) => {
              const payload: Record<string, unknown> = {
                enabled,
                app_id: appID,
                receive_id_type: receiveType,
                receive_id: receiveID,
                base_url: baseURL,
              };
              if (appSecret.trim() !== "") payload.app_secret = appSecret;
              if (verifyToken.trim() !== "")
                payload.verification_token = verifyToken;
              if (encryptKey.trim() !== "") payload.encrypt_key = encryptKey;
              const saved = await ctx.request<FeishuSettings>(
                "/api/feishu/settings",
                payload,
              );
              setSecretSet(saved.app_secret_set);
              setVerifySet(saved.verification_token_set);
              setEncryptSet(saved.encrypt_key_set);
              setAppSecret("");
              setVerifyToken("");
              setEncryptKey("");
            },
            () => client.notice("飞书审批配置已保存。"),
          );
        }}
      >
        <fieldset disabled={busy} className="field-grid">
          <SettingRow
            title="启用飞书互动卡片审批"
            note="关闭或发送失败时仍自动保留网页审批兜底。"
          >
            <Switch
              aria-label="启用飞书互动卡片审批"
              checked={enabled}
              onCheckedChange={setEnabled}
            />
          </SettingRow>
          <Field id="feishu-app-id" label="App ID">
            <Input
              id="feishu-app-id"
              value={appID}
              onChange={(e) => setAppID(e.target.value)}
              placeholder="cli_xxxxxxxxxxxxxxxx"
              spellCheck={false}
            />
          </Field>
          <Field
            id="feishu-app-secret"
            label="App Secret"
            note={secretSet ? "已保存；留空表示保持现有密钥不变" : "填入飞书应用密钥"}
          >
            <Input
              id="feishu-app-secret"
              type="password"
              value={appSecret}
              onChange={(e) => setAppSecret(e.target.value)}
              placeholder={secretSet ? "••••••••（已配置）" : ""}
              autoComplete="off"
            />
          </Field>
          <Field id="feishu-receive-type" label="接收者 ID 类型">
            <div className="inline-actions">
              <Button
                type="button"
                variant={receiveType === "open_id" ? "default" : "outline"}
                onClick={() => setReceiveType("open_id")}
              >
                个人（open_id）
              </Button>
              <Button
                type="button"
                variant={receiveType === "chat_id" ? "default" : "outline"}
                onClick={() => setReceiveType("chat_id")}
              >
                群聊（chat_id）
              </Button>
            </div>
          </Field>
          <Field
            id="feishu-receive-id"
            label="接收者 ID"
            note="审批卡片将推送到此个人（ou_...）或群聊（oc_...）"
          >
            <Input
              id="feishu-receive-id"
              value={receiveID}
              onChange={(e) => setReceiveID(e.target.value)}
              placeholder={receiveType === "chat_id" ? "oc_xxxxxxxx" : "ou_xxxxxxxx"}
              spellCheck={false}
            />
          </Field>
          <Field
            id="feishu-verify-token"
            label="Verification Token"
            note={
              verifySet
                ? "已保存；留空保持不变"
                : "用于校验飞书卡片回调来源（与 Encrypt Key 至少填一项）"
            }
          >
            <Input
              id="feishu-verify-token"
              type="password"
              value={verifyToken}
              onChange={(e) => setVerifyToken(e.target.value)}
              placeholder={verifySet ? "••••••••（已配置）" : ""}
              autoComplete="off"
            />
          </Field>
          <Field
            id="feishu-encrypt-key"
            label="Encrypt Key（可选，推荐）"
            note={
              encryptSet
                ? "已保存；留空保持不变"
                : "若在飞书后台开启了加密推送，请填写此项以自动解密和验签"
            }
          >
            <Input
              id="feishu-encrypt-key"
              type="password"
              value={encryptKey}
              onChange={(e) => setEncryptKey(e.target.value)}
              placeholder={encryptSet ? "••••••••（已配置）" : ""}
              autoComplete="off"
            />
          </Field>
          <Field
            id="feishu-base-url"
            label="开放平台接口地址"
            note="国内版飞书默认 https://open.feishu.cn，国际版 Lark 可改为 https://open.larksuite.com"
          >
            <Input
              id="feishu-base-url"
              value={baseURL}
              onChange={(e) => setBaseURL(e.target.value)}
              spellCheck={false}
            />
          </Field>
          <div className="inline-actions section-action">
            <Button type="submit">
              {task.busy ? "正在保存…" : "保存飞书配置"}
            </Button>
            <Button
              type="button"
              variant="outline"
              disabled={!appID || !receiveID || (!secretSet && !appSecret)}
              onClick={() =>
                void testTask.run(
                  (ctx) => ctx.request("/api/feishu/test", {}),
                  () => client.notice("测试卡片已发送到飞书，请在飞书中查收。"),
                )
              }
            >
              {testTask.busy ? "正在发送…" : "发送测试卡片"}
            </Button>
          </div>
        </fieldset>
        <ErrorNotice message={task.error || testTask.error} />
      </form>
    </>
  );
}
