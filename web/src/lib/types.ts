export type Policy = "allow" | "ask" | "deny";
export type Format = "text" | "markdown" | "json";
export type Attachment = { name: string; media_type: string; data: string };
export type Summary = {
  entry_id: string;
  key: string;
  description: string;
  group?: string;
  candidate_groups?: string[];
  revision: string;
  read_policy: Policy;
  write_policy: Policy;
  state: string;
  versions: number;
  deleted?: boolean;
};
export type Entry = Omit<Summary, "state" | "versions"> & {
  value: string;
  format: Format;
  attachments: Attachment[] | null;
  updated_at: string;
};
export type AppState = {
  authenticated: boolean;
  configured?: boolean;
  csrf: string;
  version: string;
  public_url?: string;
  notice?: string;
  lock_reason?: string;
  inactivity_lock_days?: number;
  vault: {
    format: number;
    directory: string;
    exists: boolean;
    unlocked: boolean;
    entries: number;
    issues: string[];
  };
};
export type Member = { key: string; expected_revision: string };
export type Group = {
  name: string;
  count: number;
  deleted_count: number;
  blocked: number;
  members: Member[];
};
export type HistoryVersion = Omit<Entry, "value" | "format" | "attachments"> & {
  head: boolean;
  available: boolean;
};
export type History = {
  key: string;
  state: string;
  heads: string[];
  versions: HistoryVersion[];
};
export type Pending = {
  id: string;
  client_name: string;
  operation: "read" | "replace" | "create" | "delete" | string;
  expires_at: string;
  new_groups?: string[];
  reads?: {
    key: string;
    revision?: string;
    include_value: boolean;
    attachments?: string[];
    all_attachments?: boolean;
  }[];
  changes?: {
    key: string;
    expected_revision: string;
    value?: string;
    description?: string;
    format?: string;
    attachments?: Attachment[];
  }[];
  creates?: {
    key: string;
    description: string;
    group?: string;
    value: string;
    format?: string;
    attachments?: Attachment[];
  }[];
  deletes?: {
    key: string;
    expected_revision: string;
  }[];
};
export type Client = { id: string; name: string; created_at: string };
export type OAuthClient = {
  id: string;
  name: string;
  redirect_uris: string[];
  created_at: string;
  last_used_at?: string;
};
export type Security = {
  inactivity_lock_days: number;
  last_activity?: string;
};
export type FeishuSettings = {
  enabled: boolean;
  app_id: string;
  app_secret_set: boolean;
  receive_id_type: string;
  receive_id: string;
  verification_token_set: boolean;
  encrypt_key_set: boolean;
  base_url: string;
  callback_url: string;
};
export type VaultAction = "open" | "create" | "restore" | "migrate";
export const policyLabels: Record<Policy, string> = {
  allow: "允许",
  ask: "需要授权",
  deny: "不允许",
};
export const stateLabels: Record<string, string> = {
  ready: "可用",
  conflict: "版本冲突",
  incomplete: "同步未完整",
  missing: "文件缺失",
  invalid: "校验失败",
  deleted: "已删除，可恢复",
};
export const vaultName = (directory: string) =>
  directory.split(/[\\/]/).filter(Boolean).pop() || directory;
