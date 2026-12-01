//go:build windows

package integrations

import (
	"fmt"
	"github.com/LJMStark/Colab-Tools/internal/vault"
	"golang.org/x/sys/windows"
	"os"
	"syscall"
)

type resolvedTarget struct {
	ResolvedPath string
	Exists       bool
	FileMode     os.FileMode
}

func resolveSafeWritableTarget(path string) (resolvedTarget, error) {
	lst, err := os.Lstat(path)
	if err == nil {
		if attrs, ok := lst.Sys().(*syscall.Win32FileAttributeData); ok && attrs.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return resolvedTarget{}, fmt.Errorf("%w: 目标路径是重解析点：%s", ErrUnsafeFilePath, path)
		}
		if !lst.Mode().IsRegular() {
			return resolvedTarget{}, fmt.Errorf("%w: 目标路径不是普通文件：%s", ErrUnsafeFilePath, path)
		}
		return resolvedTarget{ResolvedPath: path, Exists: true, FileMode: lst.Mode().Perm()}, nil
	}
	if !os.IsNotExist(err) {
		return resolvedTarget{}, fmt.Errorf("%w: 无法检查目标状态：%v", ErrIO, err)
	}
	return resolvedTarget{ResolvedPath: path, Exists: false, FileMode: 0o600}, nil
}

func ensurePrivateBackupDir(dir string) error {
	return vault.EnsurePrivateDir(dir)
}

func openExclusiveNoFollow(dst string) (*os.File, error) {
	return os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}
