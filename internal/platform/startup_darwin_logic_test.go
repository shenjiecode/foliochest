package platform

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLaunchAgentsDirIsolation(t *testing.T) {
	root := t.TempDir()
	appSupport := filepath.Join(root, "Library", "Application Support")
	if got, want := launchAgentsDir(appSupport), filepath.Join(root, "Library", "LaunchAgents"); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got := launchAgentsDir(filepath.Join(appSupport, "FolioChest")); got != filepath.Join(appSupport, "FolioChest", "LaunchAgents") {
		t.Fatalf("nested config: %q", got)
	}
	// An isolated test tree never maps onto the real ~/Library/LaunchAgents.
	if got := launchAgentsDir(root); got != filepath.Join(root, "LaunchAgents") {
		t.Fatalf("isolated dir: %q", got)
	}
}

func TestStartupLabelMatchesServiceAndDevice(t *testing.T) {
	device := filepath.Join(t.TempDir(), "device")
	if got, want := startupLabel(device), ServiceName+"."+DeviceID(device); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if !strings.HasPrefix(startupLabel(device), "io.github.shenjiecode.keyfolio.") {
		t.Fatal("label missing service namespace", startupLabel(device))
	}
}

func TestStartupPlistRoundTripAndEscaping(t *testing.T) {
	label := startupLabel("/tmp/设备")
	args := []string{"/tmp/工具 foliochest", "--device-dir", "/tmp/vault&<x> \"q\" '\nnext", "--background", "--listen", "127.0.0.1:7463"}
	raw, err := startupPlist(label, args)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parseStartupPlist(raw)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Label != label || !parsed.RunAtLoad || !slices.Equal(parsed.ProgramArguments, args) {
		t.Fatalf("round trip mismatch: %+v", parsed)
	}
	if !strings.Contains(string(raw), "<key>RunAtLoad</key>\n\t<true/>") || !strings.Contains(string(raw), "<key>KeepAlive</key>\n\t<false/>") {
		t.Fatal("missing RunAtLoad/KeepAlive flags")
	}
	if strings.Contains(string(raw), "&v") || strings.Contains(string(raw), "<x>") {
		t.Fatal("unescaped XML in plist")
	}
	if again, err := startupPlist(parsed.Label, parsed.ProgramArguments); err != nil || !slices.Equal(again, raw) {
		t.Fatal("rendering not deterministic")
	}
}

func TestStartupPlistRejectsEmptyInput(t *testing.T) {
	if _, err := startupPlist("", []string{"synthetic"}); err == nil {
		t.Fatal("empty label accepted")
	}
	if _, err := startupPlist("label", nil); err == nil {
		t.Fatal("empty arguments accepted")
	}
}

func TestParseStartupPlistIgnoresUnknownKeys(t *testing.T) {
	label := startupLabel("/tmp/设备")
	raw := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>StandardOutPath</key><string>/tmp/x</string>
	<key>EnvironmentVariables</key><dict><key>A</key><string>B</string><key>Nested</key><dict><key>RunAtLoad</key><false/></dict></dict>
	<key>ThrottleInterval</key><integer>30</integer>
	<key>Label</key><string>` + label + `</string>
	<key>ProgramArguments</key><array><string>` + label + `</string><string>--background</string></array>
	<key>ProcessType</key><array><string>Adaptive</string><dict><key>Deep</key><true/></dict></array>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><false/>
	<key>Nice</key><real>1.5</real>
	<key>Blob</key><data>AAAA</data>
	<key>When</key><date>2024-01-01T00:00:00Z</date>
	<key>Flag</key><true/>
</dict>
</plist>
`
	parsed, err := parseStartupPlist([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Label != label || !parsed.RunAtLoad {
		t.Fatalf("round trip mismatch: %+v", parsed)
	}
	if !slices.Equal(parsed.ProgramArguments, []string{label, "--background"}) {
		t.Fatalf("arguments mismatch: %+v", parsed.ProgramArguments)
	}
	// Unknown keys after RunAtLoad must not overwrite parsed fields.
	trailing := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
	<key>RunAtLoad</key><true/>
	<key>Label</key><string>` + label + `</string>
	<key>Other</key><dict><key>RunAtLoad</key><false/><key>Label</key><string>evil</string></dict>
</dict></plist>`
	if parsed, err = parseStartupPlist([]byte(trailing)); err != nil || parsed.Label != label || !parsed.RunAtLoad {
		t.Fatalf("trailing unknown keys changed fields: %+v err %v", parsed, err)
	}
}

func TestParseStartupPlistRejectsGarbage(t *testing.T) {
	for _, raw := range []string{
		"not xml at all",
		"<plist><dict><key>Other</key><string>x</string></dict></plist>",
		"<plist><dict><string>orphan</string></dict></plist>",
		"<plist><dict><key>Label</key><string>unclosed</dict></plist>",
		"<plist><dict><key>A</key><key>B</key><string>no value</string></dict></plist>",
		"",
	} {
		if _, err := parseStartupPlist([]byte(raw)); err == nil {
			t.Fatalf("accepted garbage plist %q", raw)
		}
	}
}

func TestDarwinPlistPathRequiresAbsoluteConfigDir(t *testing.T) {
	startup := &NativeStartup{DeviceDir: string(filepath.Separator) + "tmp", Executable: string(filepath.Separator) + "tmp" + string(filepath.Separator) + "tool"}
	for _, configDir := range []string{"", "relative", filepath.Join("also", "relative")} {
		startup.ConfigDir = configDir
		if _, err := startup.darwinPlistPath(); err == nil {
			t.Fatalf("accepted config dir %q", configDir)
		}
	}
	startup.ConfigDir = filepath.Join(t.TempDir(), "Library", "Application Support")
	path, err := startup.darwinPlistPath()
	if err != nil || filepath.Dir(path) != launchAgentsDir(startup.ConfigDir) || filepath.Base(path) != startupLabel(startup.DeviceDir)+".plist" {
		t.Fatalf("path %q err %v", path, err)
	}
}

func TestDarwinStartupLifecycleRoundTrip(t *testing.T) {
	root := t.TempDir()
	exe := filepath.Join(root, "FolioChest.app", "Contents", "MacOS", "foliochest")
	if err := os.MkdirAll(filepath.Dir(exe), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	startup := &NativeStartup{
		DeviceDir:  filepath.Join(root, "vault"),
		Executable: exe,
		Address:    "127.0.0.1:7463",
		ConfigDir:  filepath.Join(root, "Library", "Application Support"),
	}
	status, err := startup.darwinStatus()
	if err != nil || !status.Supported || status.Enabled || status.Current {
		t.Fatalf("initial status %+v err %v", status, err)
	}
	path, err := startup.darwinPlistPath()
	if err != nil {
		t.Fatal(err)
	}
	if err = startup.darwinWrite(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	args, err := startup.args()
	if err != nil {
		t.Fatal(err)
	}
	expected, err := startupPlist(startupLabel(startup.DeviceDir), args)
	if err != nil || !slices.Equal(raw, expected) {
		t.Fatalf("plist mismatch err %v", err)
	}
	if status, err = startup.darwinStatus(); err != nil || !status.Enabled || !status.Current {
		t.Fatalf("status after write %+v err %v", status, err)
	}
	// Same label but different arguments must disable without erroring.
	tampered, err := startupPlist(startupLabel(startup.DeviceDir), args[:2])
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, tampered, 0600); err != nil {
		t.Fatal(err)
	}
	if status, err = startup.darwinStatus(); err != nil || status.Enabled || status.Current {
		t.Fatalf("tampered status %+v err %v", status, err)
	}
	// A foreign label must refuse further changes and never be touched.
	foreign, err := startupPlist("com.evil.launcher", args)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, foreign, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = startup.darwinStatus(); !errors.Is(err, errForeignStartup) {
		t.Fatalf("foreign plist accepted: %v", err)
	}
	if err = startup.darwinSet(true); !errors.Is(err, errForeignStartup) {
		t.Fatalf("foreign plist rewritten: %v", err)
	}
	if err = startup.darwinSet(false); !errors.Is(err, errForeignStartup) {
		t.Fatalf("foreign plist removed: %v", err)
	}
	if raw, err = os.ReadFile(path); err != nil || !slices.Equal(raw, foreign) {
		t.Fatalf("foreign plist modified: %v", err)
	}
	if err = startup.darwinRemove(); err != nil {
		t.Fatal(err)
	}
	if err = startup.darwinRemove(); err != nil {
		t.Fatal("remove not idempotent", err)
	}
	if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("plist still present: %v", err)
	}
}

// A corrupted own plist is not a hard failure: darwinSet(false) removes it
// and darwinSet(true) rewrites a valid plist, without any launchctl call.
func TestDarwinSetRecoversCorruptedPlist(t *testing.T) {
	root := t.TempDir()
	exe := filepath.Join(root, "FolioChest.app", "Contents", "MacOS", "foliochest")
	if err := os.MkdirAll(filepath.Dir(exe), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	startup := &NativeStartup{
		DeviceDir:  filepath.Join(root, "vault"),
		Executable: exe,
		Address:    "127.0.0.1:7463",
		ConfigDir:  filepath.Join(root, "Library", "Application Support"),
	}
	path, err := startup.darwinPlistPath()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	for _, corrupted := range []string{"", "not xml at all", "<plist><dict><key>Label</key>"} {
		if err = os.WriteFile(path, []byte(corrupted), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = startup.darwinStatus(); err == nil || !strings.Contains(err.Error(), "损坏") {
			t.Fatalf("corrupted plist accepted %q: %v", corrupted, err)
		}
		if err = startup.darwinSet(false); err != nil {
			t.Fatalf("darwinSet(false) did not recover corrupted plist %q: %v", corrupted, err)
		}
		if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("corrupted plist %q still present: %v", corrupted, err)
		}
		if err = startup.darwinSet(true); err != nil {
			t.Fatalf("darwinSet(true) did not rewrite corrupted plist %q: %v", corrupted, err)
		}
		status, err := startup.darwinStatus()
		if err != nil || !status.Enabled || !status.Current {
			t.Fatalf("rewritten plist status %+v err %v", status, err)
		}
	}
	// Re-enabling an already-current plist stays error-free.
	if err = startup.darwinSet(true); err != nil {
		t.Fatal(err)
	}
}

func TestDarwinWriteRejectsUnsafeExecutables(t *testing.T) {
	root := t.TempDir()
	base := NativeStartup{
		DeviceDir:  filepath.Join(root, "vault"),
		Executable: filepath.Join(root, "missing", "foliochest"),
		Address:    "127.0.0.1:7463",
		ConfigDir:  filepath.Join(root, "Library", "Application Support"),
	}
	if err := base.darwinWrite(); err == nil || !strings.Contains(err.Error(), "自启动程序") {
		t.Fatalf("missing executable accepted: %v", err)
	}
	plain := filepath.Join(root, "not-executable")
	if err := os.WriteFile(plain, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	nonExecutable := base
	nonExecutable.Executable = plain
	if err := nonExecutable.darwinWrite(); err == nil {
		t.Fatal("non-executable file accepted")
	}
	for _, path := range []string{"relative", "/tmp/go-build123/b001/exe/keyfolio", "/tmp/line\nbreak"} {
		unsafe := base
		unsafe.Executable = path
		if err := unsafe.darwinWrite(); err == nil {
			t.Fatalf("unsafe path accepted %q", path)
		}
	}
}
