<p align="center">
  <img src="packaging/assets/logo.png" alt="FolioChest" width="128" height="128" />
</p>

# FolioChest

English | [简体中文](README.zh.md)

A self-hosted encrypted single-vault server and universal remote MCP service. Manage entries and per-key policies from the web UI, connect Gemini, Claude, or any MCP client via **Streamable HTTP (OAuth 2.1 + Bearer Token)**, and approve sensitive actions in one tap via **Feishu interactive cards**.

`key`, `description`, and optional single-level `group` remain plaintext for AI discovery; `value` and attachments are always encrypted with AES-256-GCM.

> **Security Note**: See [docs/BOUNDARIES.md](docs/BOUNDARIES.md) and [SECURITY.md](SECURITY.md) for the trust model and security boundaries. Always keep independent encrypted backups.

## Key Features

- **Single Vault, Master Password**: Binds one encrypted vault per server instance. Starts locked after every restart; unlock once in the web UI with the master password to serve both web and remote MCP.
- **Long-Term Inactivity Auto-Lock**: Automatically locks after **30 days** without web login or MCP activity (configurable under **Settings → Security**: `7 days / 30 days / custom 1–365 days / off`). Both web operations and MCP calls renew activity.
- **Universal Remote MCP (OAuth 2.1 + Bearer Token)**:
  - Implements RFC 9728 (Protected Resource Metadata), RFC 8414 (Authorization Server Metadata), RFC 7591 (Dynamic Client Registration), PKCE `S256`, and rotating Refresh Tokens for Gemini / Claude web & mobile connectors.
  - Also supports static Bearer Tokens for CLI, IDE, and script clients.
- **Feishu Interactive Card One-Tap Approval**:
  - Per-key three-state policies: `allow` / `ask` / `deny`.
  - Pending approvals push an interactive Feishu card (with optional AES encryption and signature + HMAC button verification). Tapping **Approve / Deny** on mobile Feishu immediately wakes and returns the result to the waiting MCP call without switching to the webpage; `/#approvals` in the web UI serves as fallback and full-content review.
- **AI Draft Creation & Deletion Requests**:
  - `create_entries`: AI proposes new entries (including existing or new groups) as approval-gated drafts; approved entries default to `read_policy = ask` and `write_policy = ask`.
  - `delete_entries`: AI submits revision-pinned deletion requests (always requires approval); approved deletions write an authenticated tombstone and move entries to trash where they remain recoverable from the web UI.
- **Plaintext Discovery + Encrypted Content**: Uses Argon2id (`64 MiB`, 3 iterations) for master-password key derivation and AES-256-GCM for vault keys, values, and attachments. Fully compatible with existing format 1/2/3 vaults.

## Quick Start

### Docker (Recommended)

Pair with Caddy / Nginx for HTTPS reverse proxy (a public HTTPS domain is recommended for OAuth 2.1 discovery and Feishu HTTP callbacks):

```bash
cp Caddyfile.example Caddyfile   # Update with your domain
# Edit FOLIOCHEST_PUBLIC_URL in docker-compose.yml to your HTTPS domain
docker compose up -d --build
```

Open `https://your-domain/` to initialize or attach your vault and unlock it with your master password.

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

Or build a standalone single-file binary with the embedded web UI:

```bash
make build
./bin/foliochest --listen 0.0.0.0:7463 --public-url https://vault.example.com
```

### Flags & Environment Variables

| Flag | Environment Variable | Default | Description |
| --- | --- | --- | --- |
| `--listen` | `FOLIOCHEST_LISTEN` | `0.0.0.0:7463` | HTTP listen address |
| `--public-url` | `FOLIOCHEST_PUBLIC_URL` | Derived from `--listen` | External base URL (e.g. `https://vault.example.com`, used for OAuth discovery, reverse-proxy validation, and Feishu callbacks) |
| `--data-dir` (alias `--device-dir`) | `FOLIOCHEST_DATA_DIR` | `<UserConfigDir>/keyfolio` | Server config directory (stores hashed client credentials, OAuth state, Feishu config; must not be inside the vault directory) |
| `--vault` | `FOLIOCHEST_VAULT` | Read from `location.json` | Vault directory (can also be initialized or attached in the web UI on first run) |

## Remote MCP Integration

### 1. Web / Mobile Apps (Gemini, Claude, and other OAuth 2.1 MCP clients)

1. Sign in and unlock FolioChest in the web UI.
2. Add your remote MCP endpoint in the client: `https://your-domain/mcp`.
3. The client automatically discovers `/.well-known/oauth-protected-resource` and `/.well-known/oauth-authorization-server`, performs Dynamic Client Registration, and redirects to `/oauth/authorize`.
4. Click **Authorize** (unlocking with the master password if not yet signed in). Refresh tokens keep the connection alive long-term; revoke any client anytime under **Settings → Remote MCP**.

### 2. CLI / IDE / Scripts (Static Bearer Token)

Create a static access credential in **Settings → Remote MCP** and send `Authorization: Bearer <token>` to `https://your-domain/mcp`.

### MCP Tools

| Tool | Purpose | Approval Policy |
| --- | --- | --- |
| `discover_entries` | Search public metadata and revisions by `query`, exact `group`, and `keys` (never returns secret values) | No approval (public metadata only) |
| `list_groups` | List active group names and entry counts | No approval |
| `read_entries` | Request encrypted entry values or specific attachments by key | `allow` immediate / `ask` Feishu or web approval / `deny` rejected |
| `replace_entries` | Submit full value replacement pinned to `expected_revision` | `allow` immediate / `ask` Feishu or web approval / `deny` rejected |
| `create_entries` | Propose new entry drafts (including new groups) | **Always requires approval**; defaults to `read=ask, write=ask` once approved |
| `delete_entries` | Submit revision-pinned deletion request | **Always requires approval** (`write=deny` rejected immediately); moves to recoverable trash |
| `request_result` | Single-use fallback retrieval for timed-out background approvals | Only returns approved results for the requesting client |

## Feishu Bot One-Tap Approval Setup

1. Create a custom enterprise app on the [Feishu Open Platform](https://open.feishu.cn/), enable **Bot**, obtain `App ID` and `App Secret`, and grant message send/update permissions (`im:message` / `im:message:send_as_bot`).
2. Under **Events & Callbacks → Callback Configuration**, choose **Send callbacks to developer server (HTTP)**, set the URL to `https://your-domain/api/webhooks/feishu`, and subscribe to **Card Action Trigger (`card.action.trigger`)**.
3. Open **Settings → Feishu Approval** in FolioChest, enter `App ID`, `App Secret`, recipient `open_id` (or group `chat_id`), `Verification Token`, and optional `Encrypt Key`, then save and click **Send Test Card** to verify connectivity.

## Verification & Testing

```bash
make check
```

Runs frontend build, TypeScript typecheck, frontend unit tests, `go vet ./...`, and `go test -race ./...`.

## Documentation

- [Design Overview (中文)](docs/DESIGN.md)
- [Trust Boundaries & Security (中文)](docs/BOUNDARIES.md)
- [Vault File Format (中文)](docs/FORMAT.md)
- [Security Policy](SECURITY.md)

## License

[MIT License](LICENSE).
