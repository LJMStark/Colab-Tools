package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/runner"
	"github.com/LJMStark/Colab-Tools/internal/vault"
	"golang.org/x/sys/windows"
)

func openCloudTerminalCommand(command, adcPath string) error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(system, "wsl.exe"), "-d", runner.WSLDistro, "--cd", "~", "--exec", "/bin/bash", "-c", `export PATH="$HOME/.local/bin:$PATH"; `+command)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
		// Also covers a WSL startup failure before bash installed its EXIT trap.
		if adcPath != "" {
			vault.ShredAndRemove(adcPath)
		}
	}()
	return nil
}

func openClaudeTerminal(baseURL, model, key, envKey string) error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	shell := filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.Command(shell, "-NoLogo", "-NoProfile", "-NoExit", "-Command", "claude")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE}
	cmd.Env = append(os.Environ(), "ANTHROPIC_BASE_URL="+baseURL, "ANTHROPIC_MODEL="+model, "ANTHROPIC_AUTH_TOKEN="+key, envKey+"="+key)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func ensureLocalSSHKey() (string, error) {
	r := runner.NewOSRunner().RunShell(context.Background(), `
set -eu
umask 077
mkdir -p "$HOME/.ssh"
key="$HOME/.ssh/colab-tools-ed25519"
exec 9>"$key.lock"; flock -x 9
if [ ! -f "$key" ]; then ssh-keygen -q -t ed25519 -N '' -f "$key" -C colab-tools; fi
printf '%s\n' "$key"
`, runner.RunOptions{Timeout: 10 * time.Second})
	if r.ExitCode != 0 {
		return "", errors.New("无法在 Ubuntu 内准备 SSH 密钥，请确认已安装 openssh-client")
	}
	return strings.TrimSpace(r.Stdout), nil
}

func removeSSHControlSocket(accountID, session string) {
	runner.NewOSRunner().Run(context.Background(), "rm", []string{"-f", "--", sshControlSocketPath(accountID, session)}, runner.RunOptions{Timeout: 5 * time.Second})
}

func canReuseSSHControlSocket(path string) bool {
	r := runner.NewOSRunner().Run(context.Background(), "ssh", []string{"-S", path, "-O", "check", "root@colab"}, runner.RunOptions{Timeout: 5 * time.Second})
	return r.ExitCode == 0
}

func localDownloadsDir() (string, error) {
	return windows.KnownFolderPath(windows.FOLDERID_Downloads, 0)
}
