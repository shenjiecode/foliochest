# FolioChest / 资料匣 项目设计

- 配套文档：[边界与安全说明](BOUNDARIES.md)、[文件格式](FORMAT.md)。

## 1. 项目定位

FolioChest / 资料匣是一个自托管服务端运行的单库加密资料库，通过 HTTPS 网页管理，通过标准远程 MCP（Streamable HTTP + OAuth 2.1 / Bearer Token）向 Gemini、Claude 及各类 AI 客户端提供按 `key` 控制的读写、创建草稿与删除申请能力，并支持飞书机器人互动卡片一键审批。

> 部署服务端 → 网页输主密码登录解锁一次 → 管理条目与权限 → AI 通过远程 MCP 检索元信息，安全条目直通，敏感条目与新建草稿/删除申请走飞书卡片或网页审批。

## 2. 核心决策

| 项目 | 设计约定 |
| --- | --- |
| 运行形态 | 自托管服务端（Go 单二进制内嵌 React / TypeScript / shadcn/ui 网页），支持 Docker 与 HTTPS 反向代理，不维护桌面 GUI/弹窗/钥匙串模式 |
| 条目结构 | 明文 `key` + `description` + 单层 `group`，加密 `value` 与独立加密附件；每条最多一个组 |
| 单库模型 | 每个服务端实例只绑定一个资料库，单一主密码，无独立账号体系 |
| 解锁与自动锁定 | 重启后保持锁定，不持久化明文解锁凭据；网页端输主密码解锁一次后常驻；支持长期不活跃自动锁库（默认 30 天，可配 7 天 / 30 天 / 1–365 天 / 关闭），网页操作与 MCP 正常调用均续期 |
| 远程 MCP 鉴权 | 同时支持标准 MCP OAuth 2.1（RFC 9728 + RFC 8414 + DCR + PKCE `S256` + Refresh Token）与静态 Bearer Token；凭据仅限 `/mcp`，不可解锁或管理网页 |
| AI 权限与草稿 | `read_entries` / `replace_entries` 按条目三态策略（`allow` / `ask` / `deny`）执行；`create_entries` 作为待审批草稿，批准后默认 `read=ask, write=ask`（允许指定已有或新分组）；`delete_entries` 强制审批，批准后写墓碑进入回收站 |
| 审批通道 | 优先通过飞书机器人推送互动卡片（HTTP 回调 `/api/webhooks/feishu`），MCP 调用在服务端同步阻塞等待（最长 120 秒），飞书点「批准 / 拒绝」后即时返回执行结果；网页 `/#approvals` 作为兜底与全文审阅入口 |

## 3. 架构总览

```text
管理员 ── HTTPS 浏览器网页 ──────────────────────┐
管理员 ── 飞书互动卡片（HTTP 回调一键审批） ────────┼──▶ Go 服务端（FolioChest Server）
Gemini / Claude / CLI ── 远程 MCP (OAuth/Bearer) ─┘         │
                                                       加密资料库目录
                                                   (vault.json + records/)
```

- **后端模块**：
  - `cmd/foliochest`：唯一启动入口
  - `internal/app`：命令行/环境变量解析、单实例文件锁、HTTP 服务生命周期与后台心跳
  - `internal/server`：网页 API、严格 CSP、OAuth 2.1 服务端、远程 MCP（Streamable HTTP）、飞书回调路由、不活跃锁库
  - `internal/notify/feishu`：飞书开放平台应用令牌缓存、互动卡片发送/更新、HTTP 回调加解密与 HMAC 按钮防伪校验
  - `internal/access`：审批队列、单次结果绑定、即时唤醒通道（`WaitForDecision`）与策略执行
  - `internal/vault`：Argon2id + AES-256-GCM 加解密、不可变批次、版本历史、回收站、分组与 ZIP 备份恢复
  - `internal/platform`：路径规范化与配置目录隔离校验
  - `internal/fsutil`：限长读与原子文件替换

## 4. 审批与 MCP 流程

1. **检索**：AI 先调 `discover_entries` / `list_groups` 获取明文 `key`、`description`、`group` 与 `revision`。
2. **直通操作**：`read_entries` / `replace_entries` 若目标条目策略均为 `allow`，服务端直接执行并返回结果。
3. **审批操作**：命中 `ask` 的读取/替换，以及所有 `create_entries`（草稿）和 `delete_entries`（删除申请）：
   - 服务端入队生成 `Pending` 请求（5 分钟有效，绑定客户端、版本与操作范围）；
   - 若已启用飞书审批，异步推送带「批准 / 拒绝 / 网页查看详情」按钮的互动卡片，并在当前 MCP 请求内同步阻塞等待最多 120 秒；
   - 管理员在飞书点「批准」后，回调触发 `Access.Decide`，卡片即时更新状态，同时等待中的 MCP 请求被唤醒并直接返回结果；
   - 若超时或未配置飞书，平稳返回 `pending` 与 `approval_url`，管理员可在网页 `/#approvals` 处理，AI 再调用 `request_result` 单次领取。
