// Pure macOS LaunchAgent helper logic shared with cross-OS unit tests: path
// derivation, plist rendering/parsing, and Set recovery rules. No
// build tag so Linux CI exercises the exact rules the darwin binary depends on.

package platform

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/shenjiecode/keyfolio/internal/fsutil"
)

// launchAgentsDir keeps the plist next to the configuration it belongs to.
// The real ~/Library/Application Support maps to ~/Library/LaunchAgents; any
// other directory (e.g. an isolated test tree) gets its own LaunchAgents
// folder so tests never touch the user's real login items.
func launchAgentsDir(configDir string) string {
	if filepath.Base(configDir) == "Application Support" {
		return filepath.Join(filepath.Dir(configDir), "LaunchAgents")
	}
	return filepath.Join(configDir, "LaunchAgents")
}

func startupLabel(deviceDir string) string { return ServiceName + "." + DeviceID(deviceDir) }

// errForeignStartup marks a same-named plist that belongs to another
// configuration; darwinSet must never touch it.
var errForeignStartup = errors.New("同名启动项不属于当前配置")

func (s *NativeStartup) darwinPlistPath() (string, error) {
	if s.ConfigDir == "" || !filepath.IsAbs(s.ConfigDir) {
		return "", errors.New("本机配置目录必须是绝对路径")
	}
	return filepath.Join(launchAgentsDir(s.ConfigDir), startupLabel(s.DeviceDir)+".plist"), nil
}

// startupPlist renders the LaunchAgent property list. Label and
// ProgramArguments are the only data and are escaped with encoding/xml.
func startupPlist(label string, args []string) ([]byte, error) {
	if label == "" || len(args) == 0 {
		return nil, errors.New("启动项参数无效")
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString(`<plist version="1.0">` + "\n")
	b.WriteString("<dict>\n")
	b.WriteString("\t<key>Label</key>\n\t<string>" + xmlEscape(label) + "</string>\n")
	b.WriteString("\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, arg := range args {
		b.WriteString("\t\t<string>" + xmlEscape(arg) + "</string>\n")
	}
	b.WriteString("\t</array>\n")
	b.WriteString("\t<key>RunAtLoad</key>\n\t<true/>\n")
	b.WriteString("\t<key>KeepAlive</key>\n\t<false/>\n")
	b.WriteString("</dict>\n</plist>\n")
	return []byte(b.String()), nil
}

func xmlEscape(text string) string {
	var escaped strings.Builder
	// EscapeText only fails when its writer fails, which never happens here.
	_ = xml.EscapeText(&escaped, []byte(text))
	return escaped.String()
}

type launchdStartup struct {
	Label            string
	ProgramArguments []string
	RunAtLoad        bool
}

// parseStartupPlist reads back the fields FolioChest writes. Unknown
// top-level keys are ignored together with their complete value subtree
// (<string>, <integer>, <real>, <data>, <date>, <true/>, <false/>, nested
// <array>/<dict>); a malformed document, a missing Label, or two consecutive
// <key> elements without a value are errors.
func parseStartupPlist(raw []byte) (launchdStartup, error) {
	var parsed launchdStartup
	decoder := xml.NewDecoder(bytes.NewReader(raw))
	var pending string
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return launchdStartup{}, err
		}
		switch element := token.(type) {
		case xml.StartElement:
			switch element.Name.Local {
			case "key":
				if pending != "" {
					return launchdStartup{}, errors.New("启动项 plist 缺少键值")
				}
				if pending, err = tokenText(decoder); err != nil {
					return launchdStartup{}, err
				}
			case "string":
				value, err := tokenText(decoder)
				if err != nil {
					return launchdStartup{}, err
				}
				if pending == "Label" {
					parsed.Label = value
				}
				pending = ""
			case "integer", "real", "data", "date":
				if _, err := tokenText(decoder); err != nil {
					return launchdStartup{}, err
				}
				pending = ""
			case "true":
				if pending == "RunAtLoad" {
					parsed.RunAtLoad = true
				}
				pending = ""
			case "false":
				pending = ""
			case "array":
				var err error
				if pending == "ProgramArguments" {
					err = parseArgumentArray(decoder, &parsed.ProgramArguments)
				} else {
					err = skipSubtree(decoder)
				}
				if err != nil {
					return launchdStartup{}, err
				}
				pending = ""
			case "dict":
				// A dict following a key is an unknown value subtree; without a
				// pending key it is the structural top-level dict and is kept.
				var err error
				if pending != "" {
					err = skipSubtree(decoder)
				}
				if err != nil {
					return launchdStartup{}, err
				}
				pending = ""
			}
		case xml.EndElement:
			pending = ""
		}
	}
	if parsed.Label == "" {
		return launchdStartup{}, errors.New("启动项 plist 缺少 Label")
	}
	return parsed, nil
}

// parseArgumentArray consumes the <string> elements of one ProgramArguments
// array until its end tag; any other nested element is skipped whole.
func parseArgumentArray(decoder *xml.Decoder, args *[]string) error {
	for {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		switch element := token.(type) {
		case xml.StartElement:
			if element.Name.Local != "string" {
				if err := skipSubtree(decoder); err != nil {
					return err
				}
				continue
			}
			value, err := tokenText(decoder)
			if err != nil {
				return err
			}
			*args = append(*args, value)
		case xml.EndElement:
			return nil
		}
	}
}

// skipSubtree discards one complete element subtree, used to ignore unknown
// plist values such as nested arrays or dictionaries (including their keys).
func skipSubtree(decoder *xml.Decoder) error {
	depth := 1
	for depth > 0 {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		switch token.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		}
	}
	return nil
}

// tokenText consumes one simple element's character data and end tag.
func tokenText(decoder *xml.Decoder) (string, error) {
	var text strings.Builder
	for {
		token, err := decoder.Token()
		if err != nil {
			return "", err
		}
		switch element := token.(type) {
		case xml.CharData:
			text.Write(element)
		case xml.StartElement:
			return "", errors.New("启动项 plist 存在嵌套元素")
		case xml.EndElement:
			return text.String(), nil
		}
	}
}

func (s *NativeStartup) darwinStatus() (StartupStatus, error) {
	status := StartupStatus{Supported: true}
	path, err := s.darwinPlistPath()
	if err != nil {
		return status, err
	}
	raw, err := fsutil.ReadBounded(path, 64<<10)
	if os.IsNotExist(err) {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	parsed, err := parseStartupPlist(raw)
	if err != nil {
		return status, errors.New("启动项文件损坏，请关闭后重新开启自动启动")
	}
	if parsed.Label != startupLabel(s.DeviceDir) {
		return status, errForeignStartup
	}
	args, err := s.args()
	status.Enabled = err == nil && parsed.RunAtLoad && slices.Equal(parsed.ProgramArguments, args)
	expected, e := startupPlist(parsed.Label, args)
	status.Current = e == nil && bytes.Equal(expected, raw)
	return status, nil
}

func (s *NativeStartup) darwinWrite() error {
	args, err := s.args()
	if err != nil {
		return err
	}
	if info, e := os.Stat(s.Executable); e != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		return errors.New("自启动程序不存在或不可执行")
	}
	raw, err := startupPlist(startupLabel(s.DeviceDir), args)
	if err != nil {
		return err
	}
	path, err := s.darwinPlistPath()
	if err != nil {
		return err
	}
	return fsutil.WriteFile(path, raw)
}

func (s *NativeStartup) darwinRemove() error {
	path, err := s.darwinPlistPath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// darwinSet registers or removes the LaunchAgent plist file without ever
// invoking launchctl (matching Linux/Windows, which only manage their
// registration file): the running process is not killed mid-request, no
// duplicate instance races the human-launched one, and the change takes
// effect at the next login. A missing or corrupted own plist is recovered
// (removed or overwritten); a foreign-label plist is never touched.
func (s *NativeStartup) darwinSet(enabled bool) error {
	if _, err := s.darwinStatus(); errors.Is(err, errForeignStartup) {
		return err
	}
	if !enabled {
		return s.darwinRemove()
	}
	return s.darwinWrite()
}
