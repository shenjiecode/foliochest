# 分发构建

## 构建机工具

- 项目构建：Go 1.26+、Node.js 24+（最终用户运行产物时不需要安装 Go 或 Node.js）。
- Linux 安装包（DEB / RPM）：[nFPM](https://nfpm.goreleaser.com/) `2.49.0`：
  ```sh
  go install github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.49.0
  ```
- Windows 安装向导：[NSIS](https://nsis.sourceforge.io/) `3.11`（Debian/Ubuntu 可安装 `nsis`，Fedora 可安装 `mingw32-nsis`；上游声明保存在 `packaging/windows/NSIS-LICENSE.txt`）。
- macOS 安装镜像（.app/.dmg）：仅在 macOS 主机上构建，依赖系统自带 `hdiutil` 与 `codesign`（.app 使用 ad-hoc 签名，不做开发者签名）。
- 可通过环境变量 `NFPM`、`MAKENSIS`、`NSISDIR`、`CODESIGN`、`HDIUTIL` 指定自定义工具路径。

## 目标矩阵

共 5 个免安装目标：`windows/amd64`（ZIP）、`linux/amd64`、`linux/arm64`（TAR.GZ）、`darwin/arm64`、`darwin/amd64`（TAR.GZ）。
Windows 32 位（386）已停止分发。安装器：Windows x64 NSIS、Linux DEB/RPM、macOS .dmg。

## 打包命令

```sh
make package       # 生成全部 5 个免安装包及 SHA256SUMS
make installers    # 按本机系统生成安装器：
                   #   macOS 主机：darwin arm64/amd64 的 .app/.dmg
                   #   其他主机：windows/amd64 NSIS + linux amd64/arm64 DEB/RPM

# 网页已构建时也可直接运行：
go run ./tools/package -targets linux/arm64                # 任意平台，交叉编译免安装包
go run ./tools/package -installers -targets darwin/arm64,darwin/amd64   # 需在 macOS 上执行
go run ./tools/package -render-homebrew tap-out -version 0.6.2 -checksums dist/SHA256SUMS-0.6.2.txt
```

- `-targets`：逗号分隔的 `os/arch` 子集；缺省构建全部 5 个目标，超出矩阵的目标（含 `windows/386`）直接报错。
- macOS `.dmg` 只能在 macOS 上构建（跨平台交叉编译免安装包不受限）；在其他系统上会明确报错。
- `-render-homebrew`：不构建二进制，读取发布 `SHA256SUMS` 清单渲染 `Formula/foliochest.rb` 与 `Casks/foliochest.rb`，供发布流程同步到 `shenjiecode/homebrew-tap`；任何缺失或格式非法的 SHA-256 都会失败。

所有构建产物与 `SHA256SUMS` 清单均输出到被 Git 忽略的 `dist/` 目录，第三方依赖许可证会自动收集进包内。

## 打包配置说明

- `nfpm.yaml`：DEB / RPM 文件布局、依赖（`xdg-utils`，推荐 `zenity`）与元数据。
- `linux/foliochest.desktop` & `linux/refresh-menu.sh`：系统应用菜单入口与安装后桌面/图标缓存刷新。
- `windows/installer.nsi`：当前用户目录安装（`LocalAppData/Programs/FolioChest`，无需管理员权限）、开始菜单与可选桌面快捷方式；卸载按清单删除文件并仅清理指向本安装路径的 Run 启动项，保留用户资料与设备配置。
- `macos.go`（`tools/package/`）：从免安装目录组装 `FolioChest.app`（`Info.plist`、`foliochest.icns`、许可文件），ad-hoc 签名后用 `hdiutil` 压缩为 `.dmg`（卷名 `FolioChest <版本>`，含 Applications 链接与说明文档）。
- `homebrew.go`（`tools/package/`）：渲染 Homebrew Formula（macOS/Linux arm64 与 amd64 的命令行版，含 launchd 服务块）与 Cask（.app 应用版，附 `xattr` 去隔离提示）。
- `INSTALL.txt` / `README.txt`：随免安装包和系统安装包分发的简明使用与升级说明。
- `tools/package/`：编译多平台二进制、生成 Windows 图标资源、收集许可证并调用 nFPM/NSIS/hdiutil。
