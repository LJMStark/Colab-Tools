//go:build !windows

package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// DetachControllingTTY places cmd in a new POSIX session with no controlling TTY
// so interactive CLIs (e.g. `colab drivemount`) that probe /dev/tty fall back to stdin.
func DetachControllingTTY(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// KillProcessGroup terminates the POSIX process group headed by cmd.Process.Pid.
func KillProcessGroup(cmd *exec.Cmd) {
	killProcessGroup(cmd)
}

// killProcessGroup sends SIGTERM to the entire POSIX process group, waits briefly,
// then escalates to SIGKILL and confirms no members remain alive (ESRCH).
func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return
	}
	pgid := cmd.Process.Pid
	_ = syscall.Kill(-pgid, syscall.SIGTERM)

	termDeadline := time.Now().Add(1200 * time.Millisecond)
	for time.Now().Before(termDeadline) {
		if err := syscall.Kill(-pgid, 0); err == syscall.ESRCH {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}

	_ = syscall.Kill(-pgid, syscall.SIGKILL)
	killDeadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(killDeadline) {
		if err := syscall.Kill(-pgid, 0); err == syscall.ESRCH {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
}

// CLIPath returns a local path in the filesystem namespace of the official CLI.
func CLIPath(_ context.Context, path string) (string, error) { return path, nil }

// CommandContext prepares a POSIX command and returns the launch-resource cleanup.
func CommandContext(ctx context.Context, name string, args []string, extra map[string]string) (*exec.Cmd, func()) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = BaseEnvironment(extra)
	configureProcessGroup(cmd)
	cmd.Cancel = func() error { killProcessGroup(cmd); return nil }
	return cmd, func() {}
}

func userToolDirs() []string {
	home, _ := os.UserHomeDir()
	dirs := []string{filepath.Join(home, ".local", "bin"), "/opt/homebrew/bin", "/usr/local/bin"}
	if runtime.GOOS == "darwin" && runtime.GOARCH == "amd64" {
		return append([]string{IntelCLIBinDir()}, dirs...)
	}
	return dirs
}

// BaseEnvironment builds a sanitized environment for `colab` CLI calls:
// - Prepends standard user tool paths (~/.local/bin, /opt/homebrew/bin, /usr/local/bin)
// - Removes all_proxy / ALL_PROXY (prevents urllib3/requests socks5 stalls)
// - Enforces single-layer retries via COLAB_CLI_ASSIGN_RETRIES=0
func BaseEnvironment(extra map[string]string) []string {
	envMap := make(map[string]string)
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[k] = v
		}
	}
	delete(envMap, "all_proxy")
	delete(envMap, "ALL_PROXY")
	envMap["COLAB_CLI_ASSIGN_RETRIES"] = "0"

	extras := append(userToolDirs(), "/usr/bin", "/bin", "/usr/sbin", "/sbin")
	cur := envMap["PATH"]
	seen := make(map[string]bool)
	var merged []string
	for _, p := range append(extras, strings.Split(cur, ":")...) {
		if p != "" && !seen[p] {
			seen[p] = true
			merged = append(merged, p)
		}
	}
	envMap["PATH"] = strings.Join(merged, ":")

	for k, v := range extra {
		envMap[k] = v
	}
	out := make([]string, 0, len(envMap))
	for k, v := range envMap {
		out = append(out, k+"="+v)
	}
	return out
}

func (r *OSRunner) LookPath(name string) string {
	for _, d := range userToolDirs() {
		cand := filepath.Join(d, name)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() && (st.Mode()&0o111) != 0 {
			return cand
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return ""
}
