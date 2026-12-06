<p align="center">
  <img src="packaging/assets/logo.png" alt="FolioChest / 资料匣" width="128" height="128" />
</p>

# FolioChest / 资料匣

[English](README.md) | 简体中文

自托管服务端运行的单库加密资料库与通用远程 MCP 服务：通过网页管理资料与权限，通过标准 **远程 MCP（Streamable HTTP + OAuth 2.1 / Bearer Token）** 向 Gemini、Claude 及各类 AI 客户端按 `key` 授权访问，并通过**飞书机器人互动卡片**一键审批。

`key`、`description` 和可选的单层 `group` 保持明文，供 AI 优先检索判断；`value` 与附件始终使用 AES-256-GCM 加密保存。

> **当前状态**：开发进行中。安全边界见 [docs/BOUNDARIES.md](docs/BOUNDARIES.md) 与 [SECURITY.md](SECURITY.md)，请定期保留独立加密备份。

## 核心特性

- **一个资料库、一套主密码**：服务端单实例绑定一个加密资料库，服务重启后保持锁定，由管理员在网页端输入主密码解锁一次后常驻运行。
- **长期不活跃自动锁库**：默认连续 **30 天** 无网页登录或 MCP 使用时自动锁定资料库（可在「设置 → 安全」切换 `7 天 / 30 天 / 自定义天数 / 关闭`），网页操作与 MCP 调用均会自动续期。
- **通用远程 MCP（OAuth 2.1 + Bearer Token）**：
  - 完整实现 RFC 9728（Protected Resource Metadata）、RFC 8414（Authorization Server Metadata）、RFC 7591（动态客户端注册）与 PKCE `S256`，可直接配置到 Gemini、Claude 等网页版或 App 的远程 MCP 连接器，首次确认授权后由 Refresh Token 长期无感续期。
  - 同时保留静态 Bearer Token 管理，方便 CLI、IDE 与脚本接入。
- **飞书互动卡片一键审批**：
  - 按条目配置三态策略：`allow`（直接放行）/ `ask`（需要审批）/ `deny`（拒绝）。
  - 触发审批时自动推送飞书互动卡片（支持加密与签名校验），在手机飞书点「批准 / 拒绝」即可实时完成授权并直接向 AI 返回结果，无需切换网页；网页 `/#approvals` 同步作为兜底与全文审阅入口。
- **AI 创建草稿与删除申请**：
  - 支持 AI 通过 `create_entries` 提交新条目草稿（可归入已有或新分组），经飞书卡片或网页批准后正式入库，默认 `read_policy = ask`、`write_policy = ask`。
  - 支持 AI 通过 `delete_entries` 提交删除申请（强制审批），批准后写入墓碑记录移入回收站，可随时在网页恢复。
- **明文发现 + 加密正文**：Argon2id（`64 MiB`、3 次迭代）派生解锁密钥，AES-256-GCM 保护库密钥、正文与附件；完全兼容格式 1/2/3 既有资料库。

## 快速开始

### Docker 部署（推荐）

搭配 Caddy / Nginx 提供 HTTPS 反代（OAuth 2.1 与飞书 HTTP 回调均推荐使用公网 HTTPS 域名）：

```bash
cp Caddyfile.example Caddyfile   # 修改为你的域名
# 修改 docker-compose.yml 中的 FOLIOCHEST_PUBLIC_URL 为你的 HTTPS 域名
docker compose up -d --build
```

访问 `https://your-domain/`，初始化或接入资料库并输入主密码解锁。

### 源码运行

需要 **Go 1.26+** 与 **Node.js 22+**。

```bash
npm --prefix web ci
npm --prefix web run build
go run ./cmd/foliochest \
  --listen 0.0.0.0:7463 \
  --public-url https://vault.example.com \
  --data-dir /data/config \
  --vault /data/vault
```

或构建单文件二进制：

```bash
make build
./bin/foliochest --listen 0.0.0.0:7463 --public-url https://vault.example.com
```

### 启动参数与环境变量

| 参数 | 环境变量 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `--listen` | `FOLIOCHEST_LISTEN` | `0.0.0.0:7463` | HTTP 监听地址 |
| `--public-url` | `FOLIOCHEST_PUBLIC_URL` | 由监听地址推导 | 对外访问根地址（如 `https://vault.example.com`，用于 OAuth 发现、反代校验与飞书回调地址） |
| `--data-dir`（兼容 `--device-dir`） | `FOLIOCHEST_DATA_DIR` | `<UserConfigDir>/keyfolio` | 服务端配置目录（存放客户端凭据哈希、OAuth 状态、飞书配置等，不得位于资料库目录内） |
| `--vault` | `FOLIOCHEST_VAULT` | 读取 `location.json` | 资料库目录（首次也可在网页中初始化或指定） |

## 远程 MCP 接入

### 1. 网页版 / App（Gemini、Claude 等支持 OAuth 2.1 的客户端）

1. 在服务端网页登录解锁资料匣。
2. 在客户端远程 MCP 配置中填写：`https://your-domain/mcp`。
3. 客户端自动通过 `/.well-known/oauth-protected-resource` 与 `/.well-known/oauth-authorization-server` 完成动态注册，并跳转至 `/oauth/authorize`。
4. 点击「允许接入」（若未登录会要求输入一次主密码），之后即可长期自动续期使用；随时可在网页「设置 → 远程 MCP」撤销该客户端。

### 2. CLI / IDE / 脚本（静态 Bearer Token）

在网页 **设置 → 远程 MCP** 创建静态接入凭据，配置请求头 `Authorization: Bearer <凭据>` 访问 `https://your-domain/mcp`。

### MCP 工具列表

| 工具 | 用途 | 审批规则 |
| --- | --- | --- |
| `discover_entries` | 按 `query`、精确 `group` 与 `keys` 检索公开元信息与版本，不返回正文 | 免审批（仅公开元信息） |
| `list_groups` | 返回非删除资料的分组名称及数量 | 免审批 |
| `read_entries` | 按 key 策略申请读取正文或指定附件 | `allow` 直接返回 / `ask` 飞书或网页审批 / `deny` 拒绝 |
| `replace_entries` | 基于 `expected_revision` 提交完整替换 | `allow` 直接写入 / `ask` 飞书或网页审批 / `deny` 拒绝 |
| `create_entries` | 提交新条目草稿（可含新分组） | **强制审批**；批准后默认 `read=ask, write=ask` |
| `delete_entries` | 基于 `expected_revision` 提交删除申请 | **强制审批**（`write=deny` 直接拒）；批准后移入回收站可恢复 |
| `request_result` | 兜底领取超时转入后台的审批结果（单次有效） | 仅领取本人已批准请求 |

## 飞书机器人一键审批配置

1. 在[飞书开放平台](https://open.feishu.cn/)创建企业自建应用，开启「机器人」能力，获取 `App ID` 与 `App Secret`，并授予发送/更新消息权限（`im:message` / `im:message:send_as_bot`）。
2. 在应用后台「事件与回调 → 回调配置」选择 **将回调发送至开发者服务器（HTTP）**，填入 `https://your-domain/api/webhooks/feishu`，并订阅 **卡片回传交互（`card.action.trigger`）**。
3. 打开资料匣网页 **设置 → 飞书审批**，填写 `App ID`、`App Secret`、接收者 `open_id`（或群聊 `chat_id`）、`Verification Token` 与可选 `Encrypt Key`，保存后点击「发送测试卡片」验证连通性。

## 校验与测试

```bash
make check
```

依次执行前端构建、TypeScript 类型检查、前端单元测试、`go vet ./...` 与 `go test -race ./...`。

## 文档

- [项目设计](docs/DESIGN.md)
- [边界与安全说明](docs/BOUNDARIES.md)
- [文件格式](docs/FORMAT.md)
- [安全策略](SECURITY.md)

## 许可证

采用 [MIT License](LICENSE)。
