//go:build !windows

package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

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

func sshControlSocketPath(accountID, sessionName string) string {
	sum := sha256.Sum256([]byte(core.ConfigDir() + "|" + accountID + "|" + sessionName))
	return filepath.Join("/tmp", "ct-ssh-"+hex.EncodeToString(sum[:6])+".sock")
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

func buildCloudTerminalShellCmd(r *runner.OSRunner, profile core.AccountProfile, sockPath string, reuseSock bool, adcPath string) (string, bool) {
	if reuseSock && sockPath != "" {
		return fmt.Sprintf("ssh -t -S %s -o ControlMaster=no -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null root@colab",
			runner.ShellEscapePOSIX(sockPath)), true
	}

	colabPath := "colab"
	if r != nil {
		if p := r.LookPath("colab"); p != "" {
			colabPath = p
		}
	}
	args := []string{colabPath}
	if profile.AuthMode == core.AuthIsolatedVaultADC {
		args = append(args, "--auth=adc", "--config", profile.IsolatedConfigFilePath())
	} else {
		args = append(args, "--auth=oauth2")
	}
	args = append(args, "ssh", "-s", profile.SessionName)
	escaped := make([]string, len(args))
	for i, a := range args {
		escaped[i] = runner.ShellEscapePOSIX(a)
	}
	cmd := strings.Join(escaped, " ")
	if adcPath != "" {
		// The independent Terminal session can outlive the app. Its shell owns cleanup.
		cmd = fmt.Sprintf(`export GOOGLE_APPLICATION_CREDENTIALS=%s
cleanup_adc() {
  local file="$GOOGLE_APPLICATION_CREDENTIALS" size
  [[ -f "$file" && ! -L "$file" ]] || return 0
  size=$(/usr/bin/wc -c < "$file") || return 1
  if (( size > 0 )); then
    /bin/dd if=/dev/zero of="$file" bs="$((size))" count=1 conv=notrunc,fsync 2>/dev/null || return 1
  fi
  /bin/rm -f -- "$file"
}
trap 'cleanup_adc || echo "临时登录文件清理失败，请重新打开 Colab Tools 重试清理。" >&2' EXIT
trap 'exit 129' HUP
trap 'exit 143' TERM
%s`, runner.ShellEscapePOSIX(adcPath), cmd)
	}
	return cmd, false
}

func startSSHTunnelProcess(r *runner.OSRunner, profile core.AccountProfile, localPort, remotePort int, adcPath string) (*exec.Cmd, *tunnelStderrBuffer, error) {
	colabPath := "colab"
	if r != nil {
		if p := r.LookPath("colab"); p != "" {
			colabPath = p
		}
	}
	keyPath, _ := ensureLocalSSHKey()
	removeSSHControlSocket(profile.ID, profile.SessionName)
	sockPath := sshControlSocketPath(profile.ID, profile.SessionName)

	proxyArgs := []string{colabPath}
	if profile.AuthMode == core.AuthIsolatedVaultADC {
		proxyArgs = append(proxyArgs, "--auth=adc", "--config", profile.IsolatedConfigFilePath())
	} else {
		proxyArgs = append(proxyArgs, "--auth=oauth2")
	}
	proxyArgs = append(proxyArgs, "ssh", "--proxy-mode", "-s", profile.SessionName)
	escapedProxy := make([]string, len(proxyArgs))
	for i, a := range proxyArgs {
		escapedProxy[i] = runner.ShellEscapePOSIX(a)
	}
	proxyCmd := strings.Join(escapedProxy, " ")

	// Delegate -N -L local port forwarding to local OpenSSH backed by `colab ssh --proxy-mode`
	// Session-isolated ControlMaster allows opening an interactive cloud terminal over the same single SSH session without HTTP 429.
	sshArgs := []string{
		"-N",
		"-L", fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", localPort, remotePort),
	}
	if keyPath != "" {
		sshArgs = append(sshArgs, "-i", keyPath)
	}
	sshArgs = append(sshArgs,
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=15",
		"-o", "ControlMaster=yes",
		"-o", "ControlPath="+sockPath,
		"-o", "ControlPersist=no",
		"-o", "ExitOnForwardFailure=yes",
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null",
		"-o", "ServerAliveInterval=30",
		"-o", "ServerAliveCountMax=3",
		"-o", "ProxyCommand="+proxyCmd,
		"root@colab",
	)
	cmd := exec.Command("ssh", sshArgs...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	extra := map[string]string{}
	if adcPath != "" {
		extra["GOOGLE_APPLICATION_CREDENTIALS"] = adcPath
	}
	cmd.Env = runner.BaseEnvironment(extra)
	errBuf := &tunnelStderrBuffer{}
	cmd.Stderr = errBuf
	if err := cmd.Start(); err != nil {
		return nil, errBuf, err
	}
	return cmd, errBuf, nil
}
