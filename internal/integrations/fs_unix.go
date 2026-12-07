//go:build !windows

package integrations

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func checkOwnedByUser(info os.FileInfo, uid uint32, msg, target string) error {
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Uid != uid {
		return fmt.Errorf("%w: %s：%s", ErrUnsafeFilePath, msg, target)
	}
	return nil
}

func resolveOwnedSymlink(path string, uid uint32, wantDir bool, missingMsg, kindMsg, ownerMsg string) (string, os.FileInfo, error) {
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, fmt.Errorf("%w: %s：%s", ErrUnsafeFilePath, missingMsg, path)
	}
	st, err := os.Stat(realPath)
	if err != nil || (wantDir && !st.IsDir()) || (!wantDir && !st.Mode().IsRegular()) {
		return "", nil, fmt.Errorf("%w: %s：%s", ErrUnsafeFilePath, kindMsg, path)
	}
	if err := checkOwnedByUser(st, uid, ownerMsg, realPath); err != nil {
		return "", nil, err
	}
	return realPath, st, nil
}

func resolveSafeWritableTarget(path string) (resolvedTarget, error) {
	uid := uint32(os.Getuid())
	lst, err := os.Lstat(path)
	if err == nil {
		if lst.Mode()&os.ModeSymlink != 0 {
			realPath, tst, rErr := resolveOwnedSymlink(path, uid, false, "符号链接目标不存在", "符号链接未指向普通文件", "符号链接目标不属于当前用户")
			if rErr != nil {
				return resolvedTarget{}, rErr
			}
			return resolvedTarget{ResolvedPath: realPath, Exists: true, FileMode: tst.Mode().Perm()}, nil
		}
		if !lst.Mode().IsRegular() {
			return resolvedTarget{}, fmt.Errorf("%w: 目标路径不是普通文件：%s", ErrUnsafeFilePath, path)
		}
		if err := checkOwnedByUser(lst, uid, "目标文件不属于当前用户", path); err != nil {
			return resolvedTarget{}, err
		}
		return resolvedTarget{ResolvedPath: path, Exists: true, FileMode: lst.Mode().Perm()}, nil
	}
	if !os.IsNotExist(err) {
		return resolvedTarget{}, fmt.Errorf("%w: 无法检查目标状态：%v", ErrIO, err)
	}
	parent := filepath.Dir(path)
	if plst, pErr := os.Lstat(parent); pErr == nil && plst.Mode()&os.ModeSymlink != 0 {
		realParent, _, rErr := resolveOwnedSymlink(parent, uid, true, "父目录符号链接无效", "父目录符号链接未指向目录", "父目录不属于当前用户")
		if rErr != nil {
			return resolvedTarget{}, rErr
		}
		return resolvedTarget{ResolvedPath: filepath.Join(realParent, filepath.Base(path)), Exists: false, FileMode: 0o600}, nil
	}
	return resolvedTarget{ResolvedPath: path, Exists: false, FileMode: 0o600}, nil
}

func ensurePrivateBackupDir(dir string) error {
	lst, err := os.Lstat(dir)
	if err == nil {
		if lst.Mode()&os.ModeSymlink != 0 || !lst.IsDir() {
			return fmt.Errorf("%w: 备份目录不能为符号链接或非目录：%s", ErrUnsafeFilePath, dir)
		}
		if err := checkOwnedByUser(lst, uint32(os.Getuid()), "备份目录所有者异常", dir); err != nil {
			return err
		}
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(dir, 0o700)
	return nil
}

func openExclusiveNoFollow(dst string) (*os.File, error) {
	return os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
}
