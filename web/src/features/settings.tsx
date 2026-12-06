import { useState } from "react";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Field, SettingRow } from "@/components/common";
import { ErrorNotice, Modal, Notice, useConfirm } from "@/components/forms";
import { useClient, useResource, useTask } from "@/lib/hooks";
import { download } from "@/lib/files";
import { type AppState, type Security, type VaultAction } from "@/lib/types";
import { MCPSettings } from "./settings-mcp";
import { FeishuSettingsView } from "./settings-feishu";
import { validatePassword } from "./unlock";

export function Settings({
  state,
  onOpen,
}: {
  state: AppState;
  onOpen: (kind: VaultAction) => void;
}) {
  const [dialog, setDialog] = useState<"password" | "upgrade" | null>(null),
    task = useTask(),
    client = useClient();
  return (
    <section className="settings-shell" aria-label="设置">
      <header className="page-heading">
        <h1>设置</h1>
      </header>
      <Tabs defaultValue="vault" className="settings-tabs">
        <TabsList>
          <TabsTrigger value="vault">资料库</TabsTrigger>
          <TabsTrigger value="security">安全</TabsTrigger>
          <TabsTrigger value="mcp">远程 MCP</TabsTrigger>
          <TabsTrigger value="feishu">飞书审批</TabsTrigger>
        </TabsList>
        <TabsContent value="vault" className="settings-body">
          <section className="settings-section">
            <SettingRow title="保存位置" note={state.vault.directory}>
              <Button variant="outline" onClick={() => onOpen("migrate")}>
                迁移位置
              </Button>
            </SettingRow>
            <SettingRow title="资料库格式" note={String(state.vault.format)}>
              {state.vault.format < 3 ? (
                <Button variant="outline" onClick={() => setDialog("upgrade")}>
                  升级为格式 3
                </Button>
              ) : (
                <span>当前格式</span>
              )}
            </SettingRow>
            <SettingRow
              title="加密备份"
              note="导出完整的加密 ZIP 备份（含正文、附件和历史）。"
            >
              <Button
                variant="outline"
                disabled={task.busy}
                onClick={() =>
                  void task.run(
                    (ctx) => ctx.blob("/api/backup", {}),
                    (blob) => {
                      download(
                        blob,
                        "foliochest-backup-" +
                          new Date().toISOString().slice(0, 10) +
                          ".zip",
                      );
                      client.notice("备份已下载，请妥善保存文件和主密码。");
                    },
                  )
                }
              >
                {task.busy ? "正在生成…" : "下载备份"}
              </Button>
            </SettingRow>
            <ErrorNotice message={task.error} />
            <SettingRow
              title="从备份恢复"
              note="将备份恢复到新目录，原目录保持不变。"
            >
              <Button variant="outline" onClick={() => onOpen("restore")}>
                恢复
              </Button>
            </SettingRow>
            <SettingRow title="服务端版本" note="当前运行的 FolioChest 服务端">
              <span>{state.version}</span>
            </SettingRow>
          </section>
        </TabsContent>
        <TabsContent value="security" className="settings-body">
          <SecuritySettings />
          <section className="settings-section">
            <SettingRow
              title="主密码"
              note="修改后将锁定资料库，需使用新密码重新解锁。"
            >
              <Button variant="outline" onClick={() => setDialog("password")}>
                变更主密码
              </Button>
            </SettingRow>
          </section>
        </TabsContent>
        <TabsContent value="mcp" className="settings-body">
          <MCPSettings publicURL={state.public_url} />
        </TabsContent>
        <TabsContent value="feishu" className="settings-body">
          <FeishuSettingsView />
        </TabsContent>
      </Tabs>
      {dialog && (
        <PasswordDialog
          kind={dialog}
          format={state.vault.format}
          onClose={() => setDialog(null)}
        />
      )}
    </section>
  );
}

function SecuritySettings() {
  const resource = useResource<Security>("/api/settings");
  return (
    <section className="settings-section">
      <ErrorNotice message={resource.error} />
      {resource.loading ? (
        <p>正在读取设置…</p>
      ) : (
        resource.data && <SecurityForm initial={resource.data} />
      )}
    </section>
  );
}

function SecurityForm({ initial }: { initial: Security }) {
  const [days, setDays] = useState(String(initial.inactivity_lock_days)),
    task = useTask(),
    client = useClient();
  const parsed = Number(days);
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        void task.run(
          async (ctx) => {
            const n = Number(days);
            if (!Number.isInteger(n) || n < 0 || n > 365)
              throw new Error("不活跃锁定天数应为 0–365 天（0 表示关闭）");
            await ctx.request("/api/settings", {
              inactivity_lock_days: n,
            });
            await ctx.refresh();
          },
          () => client.notice("长期不活跃锁定设置已保存。"),
        );
      }}
    >
      <fieldset disabled={task.busy}>
        <SettingRow
          title="长期不活跃自动锁库（天）"
          note="服务重启后需在网页输主密码登录解锁一次；连续超过设定天数无网页登录或 MCP 使用时将自动锁定。"
        >
          <Input
            aria-label="不活跃锁定天数"
            type="number"
            min={0}
            max={365}
            required
            value={days}
            onChange={(e) => setDays(e.target.value)}
            className="minutes-input"
          />
        </SettingRow>
        <div className="inline-actions section-action">
          <Button
            type="button"
            variant={parsed === 7 ? "default" : "outline"}
            onClick={() => setDays("7")}
          >
            7 天
          </Button>
          <Button
            type="button"
            variant={parsed === 30 ? "default" : "outline"}
            onClick={() => setDays("30")}
          >
            30 天（默认）
          </Button>
          <Button
            type="button"
            variant={parsed === 0 ? "default" : "outline"}
            onClick={() => setDays("0")}
          >
            关闭
          </Button>
        </div>
        {initial.last_activity && (
          <p className="settings-footnote">
            最近活跃时间：{new Date(initial.last_activity).toLocaleString()}
          </p>
        )}
        <Button type="submit" className="section-action">
          {task.busy ? "正在保存…" : "保存锁定设置"}
        </Button>
      </fieldset>
      <ErrorNotice message={task.error} />
    </form>
  );
}

function PasswordDialog({
  kind,
  format,
  onClose,
}: {
  kind: "password" | "upgrade";
  format: number;
  onClose: () => void;
}) {
  const [current, setCurrent] = useState(""),
    [next, setNext] = useState(""),
    [repeat, setRepeat] = useState(""),
    [confirmed, setConfirmed] = useState(false),
    task = useTask(),
    confirm = useConfirm();
  const upgrade = kind === "upgrade";
  return (
    <Modal
      title={upgrade ? "升级资料库格式" : "变更主密码"}
      busy={task.busy}
      onClose={onClose}
      footer={
        <>
          <Button variant="outline" disabled={task.busy} onClick={onClose}>
            取消
          </Button>
          <Button type="submit" form="password-change" disabled={task.busy}>
            {task.busy
              ? "正在处理…"
              : upgrade
                ? "升级为格式 3 并锁定"
                : "变更密码并锁定"}
          </Button>
        </>
      }
    >
      <Notice>
        {upgrade
          ? `当前为格式 ${format}，升级后支持分组等新功能，主密码与历史记录保持不变。`
          : "修改前建议先备份。修改后将锁定资料库，需使用新密码重新登录。"}
      </Notice>
      <form
        id="password-change"
        onSubmit={(e) => {
          e.preventDefault();
          void task.run(async (ctx) => {
            try {
              if (upgrade && !confirmed)
                throw new Error("请先确认已备份资料库");
              if (!upgrade) {
                validatePassword(next, repeat);
                if (current === next) throw new Error("新主密码不能与当前相同");
                if (
                  !(await confirm({
                    title: "确认变更主密码？",
                    description: "资料库将立即锁定，需用新密码重新解锁。",
                  }))
                )
                  return;
              }
              await ctx.request(
                upgrade ? "/api/vault/upgrade" : "/api/vault/password",
                upgrade
                  ? { password: current, confirmed: true, target_format: 3 }
                  : { current_password: current, new_password: next },
              );
              await ctx.refresh(
                upgrade
                  ? "已升级为格式 3，请使用原主密码解锁。"
                  : "主密码已变更，请使用新密码解锁。",
              );
            } finally {
              setCurrent("");
              setNext("");
              setRepeat("");
            }
          });
        }}
      >
        <fieldset disabled={task.busy} className="field-grid">
          <Field id="current-password" label="当前主密码">
            <Input
              id="current-password"
              type="password"
              autoComplete="current-password"
              required
              value={current}
              onChange={(e) => setCurrent(e.target.value)}
            />
          </Field>
          {!upgrade && (
            <>
              <Field
                id="new-password"
                label="新主密码"
                note="至少 12 个字符，最多 1024 字节"
              >
                <Input
                  id="new-password"
                  type="password"
                  autoComplete="new-password"
                  required
                  value={next}
                  onChange={(e) => setNext(e.target.value)}
                />
              </Field>
              <Field id="repeat-password" label="再次输入新主密码">
                <Input
                  id="repeat-password"
                  type="password"
                  autoComplete="new-password"
                  required
                  value={repeat}
                  onChange={(e) => setRepeat(e.target.value)}
                />
              </Field>
            </>
          )}
          {upgrade && (
            <label className="check-row">
              <input
                type="checkbox"
                checked={confirmed}
                onChange={(e) => setConfirmed(e.target.checked)}
                required
              />
              <span>
                我已备份资料库，了解升级后旧版程序将无法打开，确认升级为格式 3。
              </span>
            </label>
          )}
        </fieldset>
        <ErrorNotice message={task.error} />
      </form>
    </Modal>
  );
}
