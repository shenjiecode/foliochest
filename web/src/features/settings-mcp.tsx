import { useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Field } from "@/components/common";
import { ErrorNotice, Notice, useConfirm } from "@/components/forms";
import { useClient, useTask } from "@/lib/hooks";
import { errorText, StaleRequest } from "@/lib/client";
import type { Client, OAuthClient } from "@/lib/types";

export function MCPSettings({ publicURL }: { publicURL?: string }) {
  const [oauthClients, setOAuthClients] = useState<OAuthClient[]>([]),
    [clients, setClients] = useState<Client[]>([]),
    [name, setName] = useState(""),
    [token, setToken] = useState(""),
    [loadError, setLoadError] = useState(""),
    task = useTask(),
    client = useClient(),
    confirm = useConfirm();

  const endpoint = (publicURL || location.origin).replace(/\/+$/, "") + "/mcp";

  useEffect(() => {
    let active = true;
    Promise.all([
      client.request<OAuthClient[]>("/api/oauth/clients"),
      client.request<Client[]>("/api/clients"),
    ])
      .then(([oa, staticClients]) => {
        if (active) {
          setOAuthClients(oa || []);
          setClients(staticClients || []);
        }
      })
      .catch((e) => {
        if (active && !(e instanceof StaleRequest)) setLoadError(errorText(e));
      });
    return () => {
      active = false;
    };
  }, [client]);

  const revokeOAuth = (item: OAuthClient) =>
    task.run(
      async (ctx) => {
        if (
          !(await confirm({
            title: "撤销 OAuth 客户端？",
            description: `「${item.name}」的访问令牌与刷新令牌将立即失效。`,
            label: "撤销",
            danger: true,
          }))
        )
          return false;
        await ctx.request("/api/oauth/clients/revoke", { id: item.id });
        return true;
      },
      (ok) => {
        if (ok) {
          setOAuthClients((before) => before.filter((c) => c.id !== item.id));
          client.notice("OAuth 客户端已撤销。");
        }
      },
    );

  const revokeStatic = (item: Client) =>
    task.run(
      async (ctx) => {
        if (
          !(await confirm({
            title: "撤销静态凭据？",
            description: `「${item.name}」的新请求和未完成审批将被拒绝。`,
            label: "撤销",
            danger: true,
          }))
        )
          return false;
        await ctx.request("/api/clients/revoke", { id: item.id });
        return true;
      },
      (ok) => {
        if (ok) {
          setClients((before) => before.filter((c) => c.id !== item.id));
          setToken("");
          client.notice("静态凭据已撤销。");
        }
      },
    );

  return (
    <>
      <section className="settings-section">
        <h2>远程 MCP 接入地址</h2>
        <p className="path-value">{endpoint}</p>
        <p className="settings-footnote">
          支持标准 <strong>MCP OAuth 2.1（PKCE + 动态注册）</strong>。在 Gemini、Claude 等网页版或 App 中直接填写上方地址，首次按提示确认授权即可长期使用。
        </p>
        <div className="inline-actions section-action">
          <Button
            variant="outline"
            disabled={task.busy}
            onClick={() =>
              void task.run(
                async (ctx) => {
                  ctx.assert();
                  await navigator.clipboard.writeText(endpoint);
                },
                () => client.notice("远程 MCP 地址已复制。"),
              )
            }
          >
            复制 MCP 地址
          </Button>
        </div>
      </section>

      <section className="settings-section">
        <h2>OAuth 2.1 已授权客户端</h2>
        <p className="settings-footnote">
          通过网页版或 App 远程 MCP 授权接入的客户端（仅具备 MCP 访问权限，不能登录管理网页或解锁资料库）。
        </p>
        <div className="client-list">
          {oauthClients.map((item) => (
            <div className="setting-row" key={item.id}>
              <div>
                <h3>{item.name}</h3>
                <p>
                  授权于 {new Date(item.created_at).toLocaleString()}
                  {item.last_used_at
                    ? ` · 最近刷新 ${new Date(item.last_used_at).toLocaleString()}`
                    : ""}
                </p>
              </div>
              <Button
                variant="outline"
                disabled={task.busy}
                onClick={() => void revokeOAuth(item)}
              >
                撤销
              </Button>
            </div>
          ))}
        </div>
        {!oauthClients.length && !loadError && (
          <p className="settings-footnote">还没有通过 OAuth 授权的客户端。</p>
        )}
      </section>

      <section className="settings-section">
        <h2>静态接入凭据（Bearer Token）</h2>
        <p className="settings-footnote">
          适用于 CLI、IDE 或自定义脚本，请求头传入 <code>Authorization: Bearer &lt;凭据&gt;</code>。
        </p>
        <form
          className="section-action"
          onSubmit={(e) => {
            e.preventDefault();
            void task.run(
              (ctx) =>
                ctx.request<{ client: Client; token: string; url: string }>(
                  "/api/clients/create",
                  { name },
                ),
              (result) => {
                setToken(result.token);
                setClients((before) => [...before, result.client]);
                setName("");
              },
            );
          }}
        >
          <fieldset className="client-create" disabled={task.busy}>
            <Field id="client-name" label="客户端名称">
              <Input
                id="client-name"
                value={name}
                maxLength={120}
                required
                onChange={(e) => setName(e.target.value)}
                placeholder="例如：Gemini CLI / Cursor"
              />
            </Field>
            <Button type="submit">创建静态凭据</Button>
          </fieldset>
        </form>
        {token && (
          <div className="secret-box">
            <Notice>接入凭据仅显示一次，请妥善保存到客户端配置中。</Notice>
            <pre className="secret-token">{token}</pre>
            <p className="field-note">Authorization: Bearer &lt;接入凭据&gt;</p>
            <div className="inline-actions">
              <Button
                variant="outline"
                disabled={task.busy}
                onClick={() =>
                  void task.run(
                    async (ctx) => {
                      ctx.assert();
                      await navigator.clipboard.writeText(token);
                    },
                    () => client.notice("凭据已复制，请妥善保存。"),
                  )
                }
              >
                复制凭据
              </Button>
              <Button variant="ghost" onClick={() => setToken("")}>
                已保存，隐藏
              </Button>
            </div>
          </div>
        )}
        <ErrorNotice message={loadError || task.error} />
        <div className="client-list">
          {clients.map((item) => (
            <div className="setting-row" key={item.id}>
              <div>
                <h3>{item.name}</h3>
                <p>创建于 {new Date(item.created_at).toLocaleString()}</p>
              </div>
              <Button
                variant="outline"
                disabled={task.busy}
                onClick={() => void revokeStatic(item)}
              >
                撤销
              </Button>
            </div>
          ))}
        </div>
        {!clients.length && !loadError && (
          <p className="settings-footnote">还没有创建静态接入凭据。</p>
        )}
      </section>
    </>
  );
}
