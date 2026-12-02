# 分支与发布

## 分支约定

- `develop`：日常开发与集成分支。
- `main`：发布分支；准备发布时将验证通过的 `develop` 合入 `main`。
- 禁止强制推送或重写已发布的 tag。

```sh
git switch main
git pull --ff-only origin main
git merge --ff-only develop
git push origin main

# 仅在明确发布新版本时打 tag：
git tag -a v0.6.2 -m "FolioChest 0.6.2"
git push origin v0.6.2
git switch develop
```

如分支出现分叉，先在 `develop` 合并 `main` 并解决冲突，再合入 `main`。

## 版本规范

- 正式版本：`vX.Y.Z`
- 预发布版本：`vX.Y.Z-alpha.N`、`vX.Y.Z-beta.N`、`vX.Y.Z-rc.N`
- 向 `main` 推送普通提交不会创建 Release；只有推送符合规则的版本 tag 才会触发 `.github/workflows/release.yml`。

## 发布资产矩阵

每个正式 Release 恰好包含 12 个资产 + 1 个统一校验清单：

- Windows（2）：`foliochest-<版本>-windows-amd64-setup.exe`、`...-windows-amd64.zip`（仅 x64；32 位已停止分发）。
- macOS（4）：`...-darwin-arm64.dmg` / `.tar.gz`、`...-darwin-amd64.dmg` / `.tar.gz`（Apple Silicon = arm64，Intel = amd64）。
- Linux（6）：`...-linux-amd64.deb` / `.rpm` / `.tar.gz`、`...-linux-arm64.deb` / `.rpm` / `.tar.gz`。

## 自动发布流程

推送版本 tag 后，`.github/workflows/release.yml` 依次执行 5 个任务：

1. **`validate`**：校验 tag 格式，并确认对应提交属于 `origin/main` 历史；输出 `version`、`commit`、`prerelease`。
2. **`build-linux-windows`**（`ubuntu-24.04`）：构建前端，安装 NSIS 与 nFPM，运行 `go run ./tools/package -version "$VERSION" -installers -targets windows/amd64,linux/amd64,linux/arm64`，用任务内 `SHA256SUMS` 自检后删除任务级清单再上传产物（统一清单由 `publish` 汇总生成）。
3. **`build-macos`**（`macos-15`）：构建前端，运行 `go run ./tools/package -version "$VERSION" -installers -targets darwin/arm64,darwin/amd64` 组装 `.app`、ad-hoc 签名并用 `hdiutil` 生成 `.dmg`，自检后同样删除任务级清单。
4. **`publish`**：下载两侧产物；复查 tag 与 `main` 未在构建期间移动；核对 `dist/` 内恰好 12 个预期资产文件名（多、少、不符均失败）；按文件名排序生成统一 `SHA256SUMS-<version>.txt` 并用 `sha256sum --check` 校验；构建按 macOS / Windows / Linux 分组的结构化 Release 说明（含 Homebrew 安装命令、架构对照、`xattr` 提示与校验指引）；创建草稿 Release、上传全部 13 个文件后再公开（预发布标签标为 prerelease；已有同名 Release 拒绝覆盖）。统一校验清单单独上传为 `release-checksums` 产物供 tap 同步使用。
5. **`update-homebrew`**（仅正式版本，prerelease 跳过）：渲染 Homebrew Formula/Cask 并同步到 `shenjiecode/homebrew-tap`（见下节）。

版本号通过 `-ldflags` 注入应用版本、状态 API、MCP 服务与安装包元数据（默认开发版本定义在 `internal/buildinfo/version.go`）。CI 中 Actions 均固定引用 commit SHA；Release 的创建、资产上传与校验清单发布仅使用本次 workflow 内置的 `GITHUB_TOKEN`（无需额外凭据）；只有可选的 Homebrew Tap 同步才需要单独配置 `HOMEBREW_TAP_DEPLOY_KEY` 或 `HOMEBREW_TAP_TOKEN`（见下节，未配置时自动跳过）。如果上传阶段失败，会保留草稿 Release，排查清理草稿后重新触发即可。

## 配置 homebrew-tap 同步

`update-homebrew` 在每次正式发布后，把渲染好的 `Formula/foliochest.rb` 与 `Casks/foliochest.rb` 以 `foliochest <版本>` 提交推送到 `shenjiecode/homebrew-tap` 默认分支：

- **推荐方式**：为 `shenjiecode/homebrew-tap` 添加带写权限的专用 SSH Deploy Key，并将私钥保存为 `shenjiecode/foliochest` 仓库的 Actions secret **`HOMEBREW_TAP_DEPLOY_KEY`**（权限严格限定在单一 Tap 仓库、永不过期；CI 中固定 GitHub 官方 ed25519 主机指纹并启用 `StrictHostKeyChecking=yes`）。
- **备选方式**：也可配置仅授权 `shenjiecode/homebrew-tap` `contents: write` 的 Fine-grained PAT，保存为 Actions secret **`HOMEBREW_TAP_TOKEN`**（仅经 git `http.extraHeader` 临时传输，不写入远端 URL、git 配置或日志）。
- 未配置上述 secret 时发布流程照常成功，仅跳过 tap 同步并输出提示；tap 同步失败不会回滚已发布的 Release。
- 用户侧安装：命令行版 `brew install shenjiecode/tap/foliochest`；应用版 `brew install --cask --no-quarantine shenjiecode/tap/foliochest`。
