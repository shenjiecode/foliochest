# FolioChest / 资料匣 边界与安全说明

配套文档：[项目设计](DESIGN.md)、[文件格式](FORMAT.md)、[安全策略](../SECURITY.md)。

## 1. 信任边界

- **密文保护**：`value` 与附件在磁盘上始终以 AES-256-GCM 密文保存。
- **公开元信息**：`key`、`description`、`group`、条目版本元信息与文件数量/大小保持明文，请勿在这些字段中填入密码、Token、恢复码或私钥。
- **宿主机边界**：解锁期间 32 字节库密钥驻留在服务端进程内存中，无法抵御已攻破服务器操作系统或进程内存的攻击者；已返回给外部 AI 客户端的明文无法收回。
- **网络传输**：公网部署强烈建议前置 TLS/HTTPS 反向代理（如 Caddy / Nginx）并正确配置 `--public-url https://...`。

## 2. 认证、会话与锁定

- **重启即锁定**：服务不保存明文解锁密钥或主密码；进程重启后保持锁定，必须由管理员通过网页输入主密码解锁。
- **长期不活跃自动锁库**：默认连续 30 天无网页登录或 MCP 正常使用时自动锁定（可配置 0–365 天，0 为关闭）；锁库会立即清除内存密钥、递增库代次使全部网页会话失效，并作废所有待审批请求。
- **单库绑定**：配置目录通过 `single-vault.json` 绑定唯一 `vault_id`，禁止日常切库；迁移保存位置与备份恢复均校验密码与库身份，完成后自动锁定。
- **网页防护**：校验 `Host`、`Origin`（浏览器端点）、`Sec-Fetch-Site` 与 `X-FolioChest-CSRF`；HTTPS 下会话 Cookie 自动启用 `Secure`、`HttpOnly` 与 `SameSite=Lax`；文档响应启用每页随机 nonce 的严格 CSP（禁用 `unsafe-inline` 脚本与 `unsafe-eval`）。

## 3. 远程 MCP 与 OAuth 2.1 隔离

- **凭证隔离**：OAuth 2.1 访问令牌/刷新令牌（`oauth.json` 仅存 SHA-256 哈希）与静态 Bearer Token（`clients.json` 仅存哈希）仅允许访问 `/mcp`，不能解锁资料库、不能登录管理网页、不能审批请求。
- **DCR 防滥用**：未获管理员确认的动态客户端注册仅保存在内存中（最多 64 项、30 分钟过期），不写入磁盘；仅在管理员通过 `/oauth/authorize` 确认后持久化。
- **强制 PKCE**：OAuth 授权码流程强制 `code_challenge_method=S256`，授权码 5 分钟有效且单次消费；Refresh Token 支持轮换并在撤销客户端后立即失效。
- **AI 能力边界**：
  - `read_entries` / `replace_entries` 严格执行逐条目 `allow/ask/deny` 策略，读写权限隔离。
  - `create_entries` 强制进入待审批草稿队列，不可跳过审批；批准后强制写入 `read_policy = ask`、`write_policy = ask`，且不得覆盖现存或回收站重名条目。
  - `delete_entries` 绑定 `expected_revision`，`write_policy == deny` 直接拒绝，其余情况强制审批；批准后追加认证墓碑记录进入回收站（可随时在网页恢复）。
  - 历史浏览/恢复、重命名、分组管理、正文搜索、备份、改主密码、格式升级与客户端管理仅向已认证网页开放。

## 4. 飞书审批回调安全

- 飞书回调 `/api/webhooks/feishu` 强制要求配置 `Verification Token` 或 `Encrypt Key`（配置 `Encrypt Key` 时强制要求加密载荷并校验 `X-Lark-Signature` 与 AES-256-CBC 解密）。
- 互动卡片上的「批准 / 拒绝」按钮携带服务端进程随机密钥签名的 HMAC（绑定 `request_id` 与 `decision`），防止伪造回调决策。
- 飞书配置接口 `GET /api/feishu/settings` 永不向浏览器回显已保存的 `App Secret`、`Verification Token` 或 `Encrypt Key` 明文。

## 5. 格式兼容

- 保留格式 1/2/3 兼容读写与 `keyfolio/*/v1` 加密 AAD 域，不静默升级；格式升级须验证主密码并明确确认 `target_format: 3`。
