package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// buildMacOSBundle stages a FolioChest.app bundle from the already-staged
// portable darwin directory and compresses it into a .dmg with hdiutil.
// Building .dmg images requires a macOS host; every external tool can be
// overridden through environment variables for testing.
func buildMacOSBundle(stage, name, arch, version string) ([]string, error) {
	if runtime.GOOS != "darwin" {
		return nil, fmt.Errorf("macOS .dmg 安装包需在 macOS 上使用 hdiutil 构建")
	}
	work := filepath.Dir(stage)
	dmgStage := filepath.Join(work, name+".dmg-stage")
	app := filepath.Join(dmgStage, "FolioChest.app")
	if err := os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(app, "Contents", "Resources"), 0755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), macosInfoPlist(version), 0644); err != nil {
		return nil, err
	}
	if err := copyFile(filepath.Join(stage, "foliochest"), filepath.Join(app, "Contents", "MacOS", "foliochest"), 0755); err != nil {
		return nil, err
	}
	icon, err := filepath.Abs("packaging/assets/foliochest.icns")
	if err != nil {
		return nil, err
	}
	if err = copyFile(icon, filepath.Join(app, "Contents", "Resources", "foliochest.icns"), 0644); err != nil {
		return nil, err
	}
	for _, pair := range [][2]string{
		{"LICENSE", "LICENSE"},
		{"web/src/components/ui/NOTICE.md", "SHADCN_NOTICE.md"},
	} {
		if err = copyFile(pair[0], filepath.Join(app, "Contents", "Resources", pair[1]), 0644); err != nil {
			return nil, err
		}
	}
	if err = copyTree(filepath.Join(stage, "THIRD_PARTY_LICENSES"), filepath.Join(app, "Contents", "Resources", "THIRD_PARTY_LICENSES")); err != nil {
		return nil, err
	}
	// Ad-hoc sign the bundle under its final FolioChest.app path.
	codesign := os.Getenv("CODESIGN")
	if codesign == "" {
		codesign = "codesign"
	}
	if err = command(nil, codesign, "--force", "--deep", "--sign", "-", app); err != nil {
		return nil, err
	}
	if err = os.Symlink("/Applications", filepath.Join(dmgStage, "Applications")); err != nil {
		return nil, err
	}
	for _, pair := range [][2]string{{"packaging/README.txt", "README.txt"}, {"packaging/INSTALL.txt", "INSTALL.txt"}} {
		if err = copyFile(pair[0], filepath.Join(dmgStage, pair[1]), 0644); err != nil {
			return nil, err
		}
	}
	hdiutil := os.Getenv("HDIUTIL")
	if hdiutil == "" {
		hdiutil = "hdiutil"
	}
	output, err := filepath.Abs(filepath.Join("dist", name+".dmg"))
	if err != nil {
		return nil, err
	}
	// -ov makes reruns over an existing image deterministic.
	if err = command(nil, hdiutil, "create", "-volname", "FolioChest "+version, "-srcfolder", dmgStage, "-ov", "-format", "UDZO", output); err != nil {
		return nil, err
	}
	return []string{output}, nil
}

// escapeXML renders s as the content of an XML text node using the standard
// library escaper (encoding/xml has no string-returning helper).
func escapeXML(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

// copyTree copies a directory of licenses, preserving relative order.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, relative)
		if d.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		return copyFile(path, target, 0644)
	})
}

// macosInfoPlist renders the .app bundle metadata. Dynamic values pass through
// encoding/xml escaping so the output stays well-formed XML regardless of input.
func macosInfoPlist(version string) []byte {
	const plist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
  <dict>
    <key>CFBundleName</key>
    <string>FolioChest</string>
    <key>CFBundleDisplayName</key>
    <string>FolioChest</string>
    <key>CFBundleIdentifier</key>
    <string>io.github.shenjiecode.keyfolio</string>
    <key>CFBundleVersion</key>
    <string>%s</string>
    <key>CFBundleShortVersionString</key>
    <string>%s</string>
    <key>CFBundleExecutable</key>
    <string>foliochest</string>
    <key>CFBundleIconFile</key>
    <string>foliochest</string>
    <key>CFBundlePackageType</key>
    <string>APPL</string>
    <key>LSMinimumSystemVersion</key>
    <string>12.0</string>
    <key>LSUIElement</key>
    <true/>
    <key>NSHighResolutionCapable</key>
    <true/>
  </dict>
</plist>
`
	escaped := escapeXML(version)
	// LaunchServices expects a pure numeric CFBundleVersion; prerelease tags
	// stay visible through CFBundleShortVersionString. LSUIElement keeps the
	// browser-UI daemon off the Dock (no unresponsive ghost icon).
	build := escapeXML(strings.SplitN(version, "-", 2)[0])
	return []byte(fmt.Sprintf(plist, build, escaped))
}
