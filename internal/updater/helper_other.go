//go:build !darwin

package updater

import "errors"

func LaunchReplaceHelper(pid int, currentAppPath, newAppPath, workDir, handoverPath string) error {
	return errors.New("应用内自动替换更新仅支持 macOS")
}
