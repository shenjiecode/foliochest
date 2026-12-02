package platform

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ncruces/zenity"
)

var ErrApprovalUnavailable = errors.New("无法打开系统审批弹窗")

type ApprovalDecision int

const (
	ApprovalDenied ApprovalDecision = iota
	ApprovalGranted
)

// ApprovalPrompt shows one blocking system dialog for a single pending request.
// Implementations must never grant after the context is done.
type ApprovalPrompt func(ctx context.Context, title, message string) (ApprovalDecision, error)

const maxApprovalMessageBytes = 8192

// PromptApproval opens one native OS dialog (Linux/Windows/macOS). The dialog
// defaults to 拒绝; a cancelled or timed-out context always denies.
func PromptApproval(ctx context.Context, title, message string) (ApprovalDecision, error) {
	if err := ctx.Err(); err != nil {
		return ApprovalDenied, err
	}
	if err := validateApprovalText(title, message); err != nil {
		return ApprovalDenied, err
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		return ApprovalDenied, ErrApprovalUnavailable
	}
	if runtime.GOOS == "linux" && (os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" || !zenity.IsAvailable()) {
		return ApprovalDenied, ErrApprovalUnavailable
	}
	err := zenity.Question(message, zenity.Title(title), zenity.OKLabel("批准"), zenity.CancelLabel("拒绝"), zenity.DefaultCancel(), approvalIconOption(), zenity.Context(ctx))
	// A dialog resolved only because the request was cancelled or timed out
	// can never authorize anything, even if the helper exited with success.
	if ctx.Err() != nil {
		return ApprovalDenied, ctx.Err()
	}
	if err == nil {
		return ApprovalGranted, nil
	}
	if errors.Is(err, zenity.ErrCanceled) {
		return ApprovalDenied, nil
	}
	return ApprovalDenied, ErrApprovalUnavailable
}

func validateApprovalText(title, message string) error {
	if title == "" || message == "" {
		return errors.New("审批内容为空")
	}
	if strings.ContainsRune(title, 0) || strings.ContainsRune(message, 0) {
		return errors.New("审批内容包含无效字符")
	}
	if len(message) > maxApprovalMessageBytes {
		return errors.New("审批内容过长")
	}
	return nil
}

// approvalIconOption prefers the installed FolioChest app icon so the dialog
// is immediately recognizable as coming from FolioChest: the Linux desktop
// icon, the macOS .app bundle icon, or the executable's embedded icon on
// Windows, falling back to a question/lock icon.
func approvalIconOption() zenity.Option {
	switch runtime.GOOS {
	case "linux":
		if linuxIconInstalled("foliochest") {
			return zenity.Icon("foliochest")
		}
		return zenity.PasswordIcon
	case "windows":
		if exe, err := os.Executable(); err == nil && exe != "" {
			return zenity.Icon(exe)
		}
		return zenity.QuestionIcon
	case "darwin":
		// zenity stats the icon path itself, so only pass a verified .icns.
		if exe, err := os.Executable(); err == nil {
			if icon := bundleIcon(exe); icon != "" {
				return zenity.Icon(icon)
			}
		}
		return zenity.QuestionIcon
	default:
		return zenity.QuestionIcon
	}
}

// bundleIcon returns the icon inside a .app bundle (<exe>/../../Resources/
// foliochest.icns, i.e. stripping the executable name and the MacOS directory
// reaches <pkg>/Contents/Resources), or "" when absent.
func bundleIcon(exe string) string {
	if exe == "" {
		return ""
	}
	contents := filepath.Dir(filepath.Dir(filepath.Clean(exe)))
	icon := filepath.Join(contents, "Resources", "foliochest.icns")
	if info, err := os.Stat(icon); err == nil && !info.IsDir() {
		return icon
	}
	return ""
}

func linuxIconInstalled(name string) bool {
	var dataDirs []string
	if home := os.Getenv("XDG_DATA_HOME"); home != "" {
		dataDirs = append(dataDirs, home)
	} else if home := os.Getenv("HOME"); home != "" {
		dataDirs = append(dataDirs, filepath.Join(home, ".local", "share"))
	}
	rawDirs := os.Getenv("XDG_DATA_DIRS")
	if rawDirs == "" {
		rawDirs = "/usr/local/share:/usr/share"
	}
	for _, dir := range filepath.SplitList(rawDirs) {
		if dir != "" {
			dataDirs = append(dataDirs, dir)
		}
	}
	sizes := []string{"256x256", "128x128", "64x64", "48x48", "scalable"}
	exts := []string{".png", ".svg"}
	for _, base := range dataDirs {
		for _, size := range sizes {
			for _, ext := range exts {
				p := filepath.Join(base, "icons", "hicolor", size, "apps", name+ext)
				if info, err := os.Stat(p); err == nil && !info.IsDir() {
					return true
				}
			}
		}
	}
	return false
}
