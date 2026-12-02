package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const homebrewRepo = "https://github.com/shenjiecode/foliochest"

// releaseVersionPattern accepts strict stable X.Y.Z plus the documented
// prerelease forms used by release.yml (X.Y.Z-alpha.N / beta / rc).
var releaseVersionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-(alpha|beta|rc)\.(0|[1-9][0-9]*))?$`)

var sha256Pattern = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// renderHomebrew writes tap files for a release: the Formula (portable CLI for
// macOS arm64/Intel and Linux arm64/amd64) and the Cask (macOS .app from the
// .dmg). It reads the release SHA256SUMS manifest and fails closed on any
// missing or malformed digest.
func renderHomebrew(dir, version, checksums string) error {
	if !releaseVersionPattern.MatchString(version) {
		return fmt.Errorf("-render-homebrew 需要正式版本号 X.Y.Z（可带 -alpha.N/-beta.N/-rc.N），得到 %q", version)
	}
	if checksums == "" {
		return fmt.Errorf("-render-homebrew 需要 -checksums 指向发布 SHA256SUMS 清单")
	}
	digests, err := parseChecksums(checksums)
	if err != nil {
		return err
	}
	asset := func(suffix string) string { return "foliochest-" + version + "-" + suffix }
	required := []string{
		asset("darwin-arm64.tar.gz"),
		asset("darwin-amd64.tar.gz"),
		asset("linux-arm64.tar.gz"),
		asset("linux-amd64.tar.gz"),
		asset("darwin-arm64.dmg"),
		asset("darwin-amd64.dmg"),
	}
	sums := map[string]string{}
	for _, name := range required {
		digest, ok := digests[name]
		if !ok {
			return fmt.Errorf("校验清单缺少 %s", name)
		}
		sums[name] = strings.ToLower(digest)
	}
	for _, sub := range []string{"Formula", "Casks"} {
		if err = os.MkdirAll(filepath.Join(dir, sub), 0755); err != nil {
			return err
		}
	}
	formula := filepath.Join(dir, "Formula", "foliochest.rb")
	if err = os.WriteFile(formula, []byte(renderFormula(version, sums)), 0644); err != nil {
		return err
	}
	cask := filepath.Join(dir, "Casks", "foliochest.rb")
	if err = os.WriteFile(cask, []byte(renderCask(version, sums)), 0644); err != nil {
		return err
	}
	fmt.Println("Rendered:", formula)
	fmt.Println("Rendered:", cask)
	return nil
}

// parseChecksums reads a sha256sum-style manifest ("<digest>  <filename>").
// Any unparsable line fails closed.
func parseChecksums(path string) (map[string]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	digests := map[string]string{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 || !sha256Pattern.MatchString(fields[0]) {
			return nil, fmt.Errorf("%s: 无法解析的行 %q", filepath.Base(path), line)
		}
		digests[fields[1]] = fields[0]
	}
	if err = scanner.Err(); err != nil {
		return nil, err
	}
	if len(digests) == 0 {
		return nil, fmt.Errorf("%s: 没有任何校验条目", filepath.Base(path))
	}
	return digests, nil
}

func releaseURL(version, name string) string {
	return fmt.Sprintf("%s/releases/download/v%s/%s", homebrewRepo, version, name)
}

// renderFormula emits a multi-platform Formula. foliochest --help prints usage
// and exits 0 without starting the service or touching any directory, so it is
// safe (and accurate) as the Homebrew test block.
func renderFormula(version string, sums map[string]string) string {
	asset := func(suffix string) string { return "foliochest-" + version + "-" + suffix }
	return fmt.Sprintf(`class Foliochest < Formula
  desc "本地运行的加密资料库：网页管理，按 key 向 AI 授权"
  homepage "%s"
  version "%s"
  license "MIT"

  on_macos do
    if Hardware::CPU.arm?
      url "%s"
      sha256 "%s"
    else
      url "%s"
      sha256 "%s"
    end
  end

  on_linux do
    if Hardware::CPU.arm?
      url "%s"
      sha256 "%s"
    else
      url "%s"
      sha256 "%s"
    end
  end

  def install
    bin.install "foliochest"
    doc.install "LICENSE", "README.txt", "INSTALL.txt", "SHADCN_NOTICE.md"
    doc.install "THIRD_PARTY_LICENSES" if Dir.exist?("THIRD_PARTY_LICENSES")
  end

  service do
    run [opt_bin/"foliochest", "--background"]
    keep_alive false
  end

  test do
    # --help 打印用法后以状态码 0 退出，不启动服务、不写入任何目录。
    system "#{bin}/foliochest", "--help"
  end
end
`,
		homebrewRepo,
		version,
		releaseURL(version, asset("darwin-arm64.tar.gz")), sums[asset("darwin-arm64.tar.gz")],
		releaseURL(version, asset("darwin-amd64.tar.gz")), sums[asset("darwin-amd64.tar.gz")],
		releaseURL(version, asset("linux-arm64.tar.gz")), sums[asset("linux-arm64.tar.gz")],
		releaseURL(version, asset("linux-amd64.tar.gz")), sums[asset("linux-amd64.tar.gz")],
	)
}

// renderCask emits the macOS .app cask driven by the arch stanza.
func renderCask(version string, sums map[string]string) string {
	asset := func(suffix string) string { return "foliochest-" + version + "-" + suffix }
	return fmt.Sprintf(`cask "foliochest" do
  arch arm: "arm64", intel: "amd64"

  version "%s"
  sha256 arm: "%s",
         intel: "%s"

  url "%s/releases/download/v#{version}/foliochest-#{version}-darwin-#{arch}.dmg"
  name "FolioChest"
  desc "本地运行的加密资料库：网页管理，按 key 向 AI 授权"
  homepage "%s"

  app "FolioChest.app"
  binary "#{appdir}/FolioChest.app/Contents/MacOS/foliochest"

  caveats <<~EOS
    安装包当前未做代码签名，如被 Gatekeeper 拦截，可在终端执行：

      xattr -dr com.apple.quarantine "/Applications/FolioChest.app"
  EOS
end
`,
		version,
		sums[asset("darwin-arm64.dmg")],
		sums[asset("darwin-amd64.dmg")],
		homebrewRepo,
		homebrewRepo,
	)
}
