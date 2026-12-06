# AGENTS.md

## 项目定位

FolioChest / 资料匣是自托管服务端运行的单库加密资料库与通用远程 MCP 服务，开发进行中。

阅读顺序：
1. [README.zh.md](README.zh.md) / [README.md](README.md)：定位、部署、构建与使用方式。
2. [docs/DESIGN.md](docs/DESIGN.md)：产品架构与核心模型。
3. [docs/BOUNDARIES.md](docs/BOUNDARIES.md)：安全、数据一致性与恢复约束。
4. [docs/FORMAT.md](docs/FORMAT.md)：磁盘存储与加密封装格式。

## 开发与安全红线

- 默认使用中文回复，直接说明动作、结果和待确认事项。
- 单库服务端产品：每个实例只绑定一个资料库，无独立软件账号；重启后保持锁定，由管理员在网页输入主密码解锁一次后常驻，长期不活跃（默认 30 天，可配 7/30 天等）自动锁库。
- 远程 MCP 通过 Streamable HTTP `/mcp` 提供，支持标准 OAuth 2.1（PKCE + DCR + Refresh Token）与静态 Bearer Token；MCP 凭据不能解锁资料库、不能审批请求、不能管理网页。
- 真实资料库、主密码、MCP/OAuth 凭据、飞书密钥、恢复码、私钥及明文导出不得进入仓库；所有测试只使用合成数据与 mock HTTP 服务。
- `.local/`、`bin/`、`dist/`、`web/dist/`、`web/node_modules/` 不得提交。
- `internal/server/testdata/v1/`、`v2/` 为旧版本生成的合成兼容性样本，不要替换为真实数据。
- `key`、`description` 和单层 `group` 保持明文，`value` 与附件加密；`read_entries` / `replace_entries` 按条目三态策略控制，`create_entries` 草稿与 `delete_entries` 删除申请强制人工审批（飞书互动卡片或网页审批），新建批准后默认 `read=ask, write=ask`。
- 飞书回调 `/api/webhooks/feishu` 必须校验来源 Token / 加密签名以及按钮 HMAC，不得绕过人工确认。
- 历史、恢复、正文搜索、重命名、分组管理、备份、改密码、格式升级与客户端/飞书配置仅向已认证网页开放，不开放给 MCP 凭据。
- 保留加密 AAD/HMAC 域（`keyfolio/*/v1`）、默认配置目录（`keyfolio/`）及格式 1/2/3 兼容读写，不静默升级。
- 网页仅维护 `web/src/main.tsx` 一套正式入口，保持严格 CSP（每页随机 nonce，不用 `unsafe-inline` 脚本）。
- 默认完整校验命令：`make check`（`npm --prefix web run build` 后执行前端类型检查/单测、`go vet ./...`、`go test -race ./...`）。
