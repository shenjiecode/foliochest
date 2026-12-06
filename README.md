<p align="center">
  <img src="packaging/assets/logo.png" alt="FolioChest" width="128" height="128" />
</p>

# FolioChest

English | [简体中文](README.zh.md)

A self-hosted encrypted single-vault server and universal remote MCP service. Manage entries and per-key policies from the web UI, connect Gemini, Claude, or any MCP client via **Streamable HTTP (OAuth 2.1 + Bearer Token)**, and approve sensitive actions in one tap via **Feishu interactive cards**.

`key`, `description`, and optional single-level `group` remain plaintext for AI discovery; `value` and attachments are always encrypted with AES-256-GCM.

## Key Features

- **Single Vault, Master Password**: Binds one encrypted vault per server instance. Starts locked after every restart; unlock once in the web UI with the master password to serve both web and remote MCP.
- **Long-Term Inactivity Auto-Lock**: Automatically locks after 30 days (configurable: 7 days / 30 days / 1–365 days / off) without web login or MCP activity. Both web operations and MCP calls renew activity.
- **Universal Remote MCP (OAuth 2.1 + Bearer Token)**:
  - Implements RFC 9728 Protected Resource Metadata, RFC 8414 Authorization Server Metadata, RFC 7591 Dynamic Client Registration, PKCE `S256`, and rotating Refresh Tokens for Gemini / Claude web & mobile connectors.
  - Also supports static Bearer Tokens for CLI/IDE clients.
- **Feishu Interactive Card One-Tap Approval**:
  - Per-key policies (`allow` / `ask` / `deny`).
  - Pending approvals push an interactive Feishu card with Approve/Deny buttons (verified via Token/Encrypt Key + HMAC). Tapping Approve immediately returns the result to the waiting MCP call without switching to the webpage.
- **AI Draft Creation & Deletion Requests**:
  - `create_entries`: AI proposes new entries (including new groups) as approval-gated drafts; approved entries default to `read_policy=ask` and `write_policy=ask`.
  - `delete_entries`: AI submits revision-pinned deletion requests (always requires approval); approved deletions move entries to trash where they remain recoverable.

## Quick Start

### Docker (Recommended)

```bash
cp Caddyfile.example Caddyfile
# Edit FOLIOCHEST_PUBLIC_URL in docker-compose.yml to your HTTPS domain
docker compose up -d --build
```

### From Source

Requires **Go 1.26+** and **Node.js 22+**.

```bash
npm --prefix web ci
npm --prefix web run build
go run ./cmd/foliochest \
  --listen 0.0.0.0:7463 \
  --public-url https://vault.example.com \
  --data-dir /data/config \
  --vault /data/vault
```

## Testing

```bash
make check
```

Runs frontend build, TypeScript typecheck, frontend unit tests, `go vet ./...`, and `go test -race ./...`.

## License

[MIT License](LICENSE).
