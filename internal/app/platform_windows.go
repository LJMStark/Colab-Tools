package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unsafe"

	"github.com/LJMStark/Colab-Tools/internal/runner"
	"github.com/LJMStark/Colab-Tools/internal/vault"
	"golang.org/x/sys/windows"
)

// An independent console needs the input and output handles Windows creates for
// it. os/exec assigns NUL to unspecified streams when the parent is a GUI app.
func startConsoleProcess(exe string, args, env []string) (windows.Handle, error) {
	app, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return 0, err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{exe}, args...)))
	if err != nil {
		return 0, err
	}
	var envPtr *uint16
	if env != nil {
		sort.SliceStable(env, func(i, j int) bool { return strings.ToUpper(env[i]) < strings.ToUpper(env[j]) })
		var block []uint16
		for _, entry := range env {
			encoded, err := windows.UTF16FromString(entry)
			if err != nil {
				return 0, err
			}
			block = append(block, encoded...)
		}
		block = append(block, 0)
		envPtr = &block[0]
	}
	var startup windows.StartupInfo
	startup.Cb = uint32(unsafe.Sizeof(startup))
	var process windows.ProcessInformation
	err = windows.CreateProcess(app, line, nil, nil, false, windows.CREATE_NEW_CONSOLE|windows.CREATE_UNICODE_ENVIRONMENT, envPtr, nil, &startup, &process)
	if err != nil {
		return 0, err
	}
	windows.CloseHandle(process.Thread)
	return process.Process, nil
}

func openCloudTerminalCommand(command, adcPath string) error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	args := []string{"-d", runner.WSLDistro, "--cd", "~", "--exec", "/bin/bash", "-c", `export PATH="$HOME/.local/bin:$PATH"; ` + command}
	process, err := startConsoleProcess(filepath.Join(system, "wsl.exe"), args, nil)
	if err != nil {
		return err
	}
	go func() {
		_, _ = windows.WaitForSingleObject(process, windows.INFINITE)
		windows.CloseHandle(process)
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
	if _, err := exec.LookPath("claude"); err != nil {
		return err
	}
	exe := filepath.Join(system, "cmd.exe")
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), "ANTHROPIC_BASE_URL="+baseURL, "ANTHROPIC_MODEL="+model, "ANTHROPIC_AUTH_TOKEN="+key, envKey+"="+key)
	process, err := startConsoleProcess(exe, []string{"/d", "/k", "claude"}, cmd.Environ())
	if err != nil {
		return err
	}
	return windows.CloseHandle(process)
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
