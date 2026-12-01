//go:build !windows

package app

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/runner"
	"github.com/LJMStark/Colab-Tools/internal/vault"
	"github.com/google/uuid"
)

func openTerminalCommand(shellCmd string) error {
	scriptDir := filepath.Join(core.ConfigDir(), "launchers")
	if err := os.MkdirAll(scriptDir, 0o700); err != nil {
		return err
	}
	scriptPath := filepath.Join(scriptDir, "launch-"+uuid.NewString()+".command")
	script, err := os.OpenFile(scriptPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	_, writeErr := fmt.Fprintf(script, "#!/bin/bash\n/bin/rm -f -- \"$0\"\n%s\n", shellCmd)
	if err = errors.Join(writeErr, script.Close()); err == nil {
		// Without -W, open returns as soon as Terminal accepts or rejects the launcher.
		err = exec.Command("open", "-a", "Terminal", scriptPath).Run()
	}
	if err != nil {
		vault.ShredAndRemove(scriptPath)
	}
	return err
}

// ensureLocalSSHKey 检查本地 ~/.ssh 下是否有可用的密钥对；若均不存在则静默生成 ed25519 密钥。
func ensureLocalSSHKey() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", fmt.Errorf("无法定位用户主目录")
	}
	sshDir := filepath.Join(home, ".ssh")
	isPairReady := func(privPath string) bool {
		privInfo, err1 := os.Stat(privPath)
		pubInfo, err2 := os.Stat(privPath + ".pub")
		return err1 == nil && !privInfo.IsDir() && err2 == nil && !pubInfo.IsDir()
	}

	edPath := filepath.Join(sshDir, "id_ed25519")
	if isPairReady(edPath) {
		return edPath, nil
	}
	rsaPath := filepath.Join(sshDir, "id_rsa")
	if isPairReady(rsaPath) {
		return rsaPath, nil
	}

	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		return "", err
	}
	_ = os.Chmod(sshDir, 0o700)

	targetKey := edPath
	if _, err := os.Stat(edPath); err == nil {
		// 避免覆盖用户已有但缺少 .pub 的旧文件，改用独立文件名
		targetKey = filepath.Join(sshDir, "id_colab_tools_ed25519")
		if isPairReady(targetKey) {
			return targetKey, nil
		}
	}

	cmd := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", targetKey, "-C", "colab-tools")
	cmd.Stdin = nil
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("生成本机 SSH 密钥失败: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	_ = os.Chmod(targetKey, 0o600)
	_ = os.Chmod(targetKey+".pub", 0o644)
	return targetKey, nil
}

func removeSSHControlSocket(accountID, sessionName string) {
	p := sshControlSocketPath(accountID, sessionName)
	if p != "" {
		_ = os.Remove(p)
	}
}

func canReuseSSHControlSocket(sockPath string) bool {
	if sockPath == "" {
		return false
	}
	if _, err := os.Stat(sockPath); err != nil {
		return false
	}
	return exec.Command("ssh", "-S", sockPath, "-O", "check", "root@colab").Run() == nil
}

func openCloudTerminalCommand(command, _ string) error { return openTerminalCommand(command) }

func openClaudeTerminal(baseURL, model, key, envKey string) error {
	cmd := fmt.Sprintf("export ANTHROPIC_BASE_URL=%s ANTHROPIC_AUTH_TOKEN=%s ANTHROPIC_MODEL=%s %s=%s && claude",
		runner.ShellEscapePOSIX(baseURL), runner.ShellEscapePOSIX(key), runner.ShellEscapePOSIX(model), envKey, runner.ShellEscapePOSIX(key))
	return openTerminalCommand(cmd)
}

func localDownloadsDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Downloads"), nil
}
