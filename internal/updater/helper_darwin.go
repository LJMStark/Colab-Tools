//go:build darwin

package updater

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// LaunchReplaceHelper writes the replace-and-relaunch shell script and spawns it in a detached process group
// so it survives the current application's exit.
func LaunchReplaceHelper(pid int, currentAppPath, newAppPath, workDir, handoverPath string) error {
	script := BuildReplaceAndRelaunchScript(pid, currentAppPath, newAppPath, workDir, handoverPath)
	scriptPath := filepath.Join(workDir, "replace_and_relaunch.sh")
	if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
		return fmt.Errorf("写入替换脚本失败：%w", err)
	}
	cmd := exec.Command("/bin/sh", scriptPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err == nil {
		cmd.Stdin = devNull
		cmd.Stdout = devNull
		cmd.Stderr = devNull
		defer devNull.Close()
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动后台替换进程失败：%w", err)
	}
	return nil
}
