package platform

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func DeviceID(dir string) string {
	abs, _ := filepath.Abs(dir)
	if runtime.GOOS == "windows" {
		abs = strings.ToLower(abs)
	}
	hash := sha256.Sum256([]byte(filepath.Clean(abs)))
	return hex.EncodeToString(hash[:12])
}

func Canonical(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err == nil {
		return resolved, nil
	}
	if !os.IsNotExist(err) {
		return "", err
	}
	parent := filepath.Dir(absolute)
	if parent == absolute {
		return "", err
	}
	resolved, err = Canonical(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, filepath.Base(absolute)), nil
}

func SeparateDirectories(vaultDir, dataDir string) error {
	root, err := Canonical(vaultDir)
	if err != nil {
		return err
	}
	local, err := Canonical(dataDir)
	if err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		root = strings.ToLower(root)
		local = strings.ToLower(local)
	}
	if !strings.EqualFold(filepath.VolumeName(root), filepath.VolumeName(local)) {
		return nil
	}
	relative, err := filepath.Rel(root, local)
	if err != nil {
		return err
	}
	if relative == "." || relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return errors.New("服务端配置目录不能放在资料库目录中，请将配置目录留在资料库目录之外")
	}
	return nil
}
