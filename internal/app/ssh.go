package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/runner"
	"os/exec"
	"path"
	"runtime"
	"strings"
)

func sshControlSocketPath(accountID, sessionName string) string {
	sum := sha256.Sum256([]byte(core.ConfigDir() + "|" + accountID + "|" + sessionName))
	return path.Join("/tmp", "ct-ssh-"+hex.EncodeToString(sum[:6])+".sock")
}

func buildCloudTerminalShellCmd(r *runner.OSRunner, profile core.AccountProfile, sockPath string, reuseSock bool, adcPath string) (string, bool, error) {
	if reuseSock && sockPath != "" {
		return fmt.Sprintf("ssh -t -S %s -o ControlMaster=no -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null root@colab",
			runner.ShellEscapePOSIX(sockPath)), true, nil
	}

	colabPath := "colab"
	if r != nil {
		if p := r.LookPath("colab"); p != "" {
			colabPath = p
		}
	}
	args := []string{colabPath}
	if profile.AuthMode == core.AuthIsolatedVaultADC {
		cfg, err := runner.CLIPath(context.Background(), profile.IsolatedConfigFilePath())
		if err != nil {
			return "", false, err
		}
		args = append(args, "--auth=adc", "--config", cfg)
	} else {
		args = append(args, "--auth=oauth2")
	}
	args = append(args, "ssh", "-s", profile.SessionName)
	if runtime.GOOS == "windows" {
		key, err := ensureLocalSSHKey()
		if err != nil {
			return "", false, err
		}
		args = append(args, "--identity", key)
	}
	escaped := make([]string, len(args))
	for i, a := range args {
		escaped[i] = runner.ShellEscapePOSIX(a)
	}
	cmd := strings.Join(escaped, " ")
	if adcPath != "" {
		adcPath, err := runner.CLIPath(context.Background(), adcPath)
		if err != nil {
			return "", false, err
		}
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
	return cmd, false, nil
}

func startSSHTunnelProcess(r *runner.OSRunner, profile core.AccountProfile, localPort, remotePort int, adcPath string) (*exec.Cmd, *tunnelStderrBuffer, error) {
	colabPath := "colab"
	if r != nil {
		if p := r.LookPath("colab"); p != "" {
			colabPath = p
		}
	}
	keyPath, keyErr := ensureLocalSSHKey()
	if runtime.GOOS == "windows" && keyErr != nil {
		return nil, nil, keyErr
	}
	removeSSHControlSocket(profile.ID, profile.SessionName)
	sockPath := sshControlSocketPath(profile.ID, profile.SessionName)

	proxyArgs := []string{colabPath}
	if profile.AuthMode == core.AuthIsolatedVaultADC {
		cfg, err := runner.CLIPath(context.Background(), profile.IsolatedConfigFilePath())
		if err != nil {
			return nil, nil, err
		}
		proxyArgs = append(proxyArgs, "--auth=adc", "--config", cfg)
	} else {
		proxyArgs = append(proxyArgs, "--auth=oauth2")
	}
	proxyArgs = append(proxyArgs, "ssh", "--proxy-mode", "-s", profile.SessionName)
	if keyPath != "" {
		proxyArgs = append(proxyArgs, "--identity", keyPath)
	}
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
	extra := map[string]string{}
	if adcPath != "" {
		extra["GOOGLE_APPLICATION_CREDENTIALS"] = adcPath
	}
	cmd := runner.CommandContext(context.Background(), "ssh", sshArgs, extra)
	errBuf := &tunnelStderrBuffer{}
	cmd.Stderr = errBuf
	if err := cmd.Start(); err != nil {
		return nil, errBuf, err
	}
	return cmd, errBuf, nil
}
