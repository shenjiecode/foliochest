package app

import (
	"errors"
	"os"
	"path/filepath"
)

type instance struct {
	file *os.File
}

// The lock file is never unlinked: deleting it permits two owners on different inodes.
func acquireInstance(directory string) (*instance, bool, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, false, err
	}
	path := filepath.Join(directory, "launcher.lock")
	if st, err := os.Lstat(path); err == nil && !st.Mode().IsRegular() {
		return nil, false, errors.New("启动锁文件类型无效")
	} else if err != nil && !os.IsNotExist(err) {
		return nil, false, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, false, err
	}
	locked, err := lockInstance(f)
	if err != nil || !locked {
		f.Close()
		return nil, locked, err
	}
	return &instance{file: f}, true, nil
}

func (i *instance) close() { _ = i.file.Close() }
