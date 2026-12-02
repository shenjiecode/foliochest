package main

import (
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseTargets(t *testing.T) {
	defaults, err := parseTargets("")
	if err != nil {
		t.Fatalf("empty spec: %v", err)
	}
	var want []string
	for _, target := range allTargets {
		want = append(want, target.String())
	}
	if len(defaults) != 5 {
		t.Fatalf("default targets: got %d, want 5", len(defaults))
	}
	for i, target := range defaults {
		if target.String() != want[i] {
			t.Fatalf("default targets: position %d is %s, want %s", i, target, want[i])
		}
	}
	subset, err := parseTargets("linux/arm64, windows/amd64")
	if err != nil {
		t.Fatalf("subset: %v", err)
	}
	if len(subset) != 2 || subset[0].String() != "linux/arm64" || subset[1].String() != "windows/amd64" {
		t.Fatalf("subset: got %v", subset)
	}
	for _, spec := range []string{"windows/386", "darwin/386", "plan9/arm64", "linux", "linux/arm64,windows/386", "linux/arm64,,windows/amd64", "linux/arm64,linux/arm64"} {
		if targets, err := parseTargets(spec); err == nil {
			t.Fatalf("spec %q: expected failure, got %v", spec, targets)
		}
	}
}

func TestMacosInfoPlist(t *testing.T) {
	plist := macosInfoPlist("1.2.3")
	decoder := xml.NewDecoder(strings.NewReader(string(plist)))
	for {
		_, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Info.plist is not well-formed XML: %v", err)
		}
	}
	for _, expect := range []string{
		"<key>CFBundleName</key>\n    <string>FolioChest</string>",
		"<key>CFBundleDisplayName</key>\n    <string>FolioChest</string>",
		"<key>CFBundleIdentifier</key>\n    <string>io.github.shenjiecode.keyfolio</string>",
		"<key>CFBundleExecutable</key>\n    <string>foliochest</string>",
		"<key>CFBundleIconFile</key>\n    <string>foliochest</string>",
		"<key>CFBundlePackageType</key>\n    <string>APPL</string>",
		"<key>LSMinimumSystemVersion</key>\n    <string>12.0</string>",
		"<key>LSUIElement</key>\n    <true/>",
		"<key>NSHighResolutionCapable</key>\n    <true/>",
		"<key>CFBundleVersion</key>\n    <string>1.2.3</string>",
		"<key>CFBundleShortVersionString</key>\n    <string>1.2.3</string>",
	} {
		if !strings.Contains(string(plist), expect) {
			t.Fatalf("Info.plist missing %q", expect)
		}
	}
	// Prerelease tags stay out of CFBundleVersion but remain visible through
	// CFBundleShortVersionString.
	pre := string(macosInfoPlist("1.2.3-beta.1"))
	for _, expect := range []string{
		"<key>CFBundleVersion</key>\n    <string>1.2.3</string>",
		"<key>CFBundleShortVersionString</key>\n    <string>1.2.3-beta.1</string>",
	} {
		if !strings.Contains(pre, expect) {
			t.Fatalf("prerelease Info.plist missing %q", expect)
		}
	}
	escaped := string(macosInfoPlist(`1<2&3>`))
	if !strings.Contains(escaped, "1&lt;2&amp;3&gt;") || strings.Contains(escaped, `1<2&3>`) {
		t.Fatal("version is not XML-escaped")
	}
}

func TestRenderHomebrew(t *testing.T) {
	version := "1.2.3"
	assets := []string{
		"foliochest-1.2.3-darwin-arm64.tar.gz",
		"foliochest-1.2.3-darwin-amd64.tar.gz",
		"foliochest-1.2.3-linux-arm64.tar.gz",
		"foliochest-1.2.3-linux-amd64.tar.gz",
		"foliochest-1.2.3-darwin-arm64.dmg",
		"foliochest-1.2.3-darwin-amd64.dmg",
		"foliochest-1.2.3-windows-amd64.zip",
	}
	manifest := ""
	digest := map[string]string{}
	for i, name := range assets {
		sum := fmt.Sprintf("%064x", i+1)
		digest[name] = sum
		manifest += sum + "  " + name + "\n"
	}
	root := t.TempDir()
	sums := filepath.Join(root, "SHA256SUMS-1.2.3.txt")
	if err := os.WriteFile(sums, []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(root, "tap")
	if err := renderHomebrew(out, version, sums); err != nil {
		t.Fatalf("renderHomebrew: %v", err)
	}

	formula, err := os.ReadFile(filepath.Join(out, "Formula", "foliochest.rb"))
	if err != nil {
		t.Fatal(err)
	}
	formulaText := string(formula)
	for _, expect := range []string{
		`homepage "https://github.com/shenjiecode/foliochest"`,
		`version "1.2.3"`,
		`bin.install "foliochest"`,
		`doc.install "LICENSE", "README.txt", "INSTALL.txt", "SHADCN_NOTICE.md"`,
		`doc.install "THIRD_PARTY_LICENSES" if Dir.exist?("THIRD_PARTY_LICENSES")`,
		`run [opt_bin/"foliochest", "--background"]`,
		`keep_alive false`,
		`system "#{bin}/foliochest", "--help"`,
	} {
		if !strings.Contains(formulaText, expect) {
			t.Fatalf("Formula missing %q", expect)
		}
	}
	for _, name := range assets[:4] {
		if !strings.Contains(formulaText, "releases/download/v1.2.3/"+name) {
			t.Fatalf("Formula missing URL for %s", name)
		}
		if !strings.Contains(formulaText, `sha256 "`+digest[name]+`"`) {
			t.Fatalf("Formula missing sha256 for %s", name)
		}
	}

	cask, err := os.ReadFile(filepath.Join(out, "Casks", "foliochest.rb"))
	if err != nil {
		t.Fatal(err)
	}
	caskText := string(cask)
	for _, expect := range []string{
		`arch arm: "arm64", intel: "amd64"`,
		`version "1.2.3"`,
		`sha256 arm: "` + digest["foliochest-1.2.3-darwin-arm64.dmg"] + `"`,
		`intel: "` + digest["foliochest-1.2.3-darwin-amd64.dmg"] + `"`,
		`https://github.com/shenjiecode/foliochest/releases/download/v#{version}/foliochest-#{version}-darwin-#{arch}.dmg`,
		`homepage "https://github.com/shenjiecode/foliochest"`,
		`app "FolioChest.app"`,
		`binary "#{appdir}/FolioChest.app/Contents/MacOS/foliochest"`,
		`xattr -dr com.apple.quarantine "/Applications/FolioChest.app"`,
	} {
		if !strings.Contains(caskText, expect) {
			t.Fatalf("Cask missing %q", expect)
		}
	}

	// Fail closed: missing digest, malformed digest, missing manifest, bad version.
	for name, broken := range map[string]string{
		"missing digest":   strings.ReplaceAll(manifest, "  "+assets[0]+"\n", "\n"),
		"malformed digest": strings.Replace(manifest, fmt.Sprintf("%064x", 1), fmt.Sprintf("%063x", 1), 1),
		"non-hex digest":   strings.Replace(manifest, fmt.Sprintf("%064x", 1), strings.Repeat("g", 64), 1),
		"no entries":       "",
		"truncated digest": strings.Replace(manifest, fmt.Sprintf("%064x", 1), fmt.Sprintf("%064x", 1)[:63]+" ", 1),
	} {
		brokenPath := filepath.Join(root, "broken.txt")
		if err := os.WriteFile(brokenPath, []byte(broken), 0644); err != nil {
			t.Fatal(err)
		}
		if err := renderHomebrew(out, version, brokenPath); err == nil {
			t.Fatalf("%s: expected failure", name)
		}
	}
	if err := renderHomebrew(out, version, filepath.Join(root, "does-not-exist.txt")); err == nil {
		t.Fatal("missing manifest: expected failure")
	}
	if err := renderHomebrew(out, "v1.2.3", sums); err == nil {
		t.Fatal("invalid version: expected failure")
	}
	if err := renderHomebrew(out, "1.2", sums); err == nil {
		t.Fatal("incomplete version: expected failure")
	}
}
