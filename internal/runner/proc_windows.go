//go:build windows

package runner

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/windows"
)

// Pin the distribution so a change in the user's default (e.g. Docker Desktop)
// cannot redirect an account, a credential file, or an existing SSH tunnel.
const WSLDistro = "Ubuntu-24.04"

func wslCommand(ctx context.Context, argv ...string) *exec.Cmd {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return &exec.Cmd{Err: err}
	}
	args := append([]string{"--distribution", WSLDistro, "--cd", "~", "--exec"}, argv...)
	cmd := exec.CommandContext(ctx, filepath.Join(system, "wsl.exe"), args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd
}

func CLIPath(ctx context.Context, local string) (string, error) {
	if strings.HasPrefix(local, "/") {
		return local, nil
	}
	abs, err := filepath.Abs(local)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	out, err := wslCommand(ctx, "/usr/bin/wslpath", "-a", "-u", abs).Output()
	if err != nil {
		return "", fmt.Errorf("Ubuntu 无法访问本机路径 %q：%w", local, err)
	}
	converted := strings.TrimRight(string(out), "\r\n")
	if !strings.HasPrefix(converted, "/") {
		return "", fmt.Errorf("Ubuntu 未返回可用的文件路径")
	}
	return converted, nil
}

func (r *OSRunner) LookPath(name string) string {
	res := r.Run(context.Background(), "/bin/sh", []string{"-c", `command -v "$1"`, "sh", name}, RunOptions{Timeout: 8 * time.Second})
	if res.ExitCode == 0 {
		return strings.TrimSpace(res.Stdout)
	}
	return ""
}

const wslRun = `
umask 077
dir=$1
shift
mkdir -m 700 "$dir" || exit 1
token=$COLAB_TOOLS_RUN_TOKEN
unset COLAB_TOOLS_RUN_TOKEN
trap 'rm -f -- "$dir/pid" "$dir/pid.tmp" "$token"; rmdir -- "$dir"' EXIT
printf '%s\n' "$$" > "$dir/pid.tmp" && mv -- "$dir/pid.tmp" "$dir/pid" || exit 1
[ -f "$token" ] || exit 130
export PATH="$HOME/.local/bin:/usr/local/bin:/usr/bin:/bin:$PATH"
export COLAB_CLI_ASSIGN_RETRIES=0
if [ -z "${COLAB_TOOLS_EXPLICIT_PROXY:-}" ]; then unset ALL_PROXY all_proxy; else
    export http_proxy="$HTTP_PROXY" https_proxy="$HTTPS_PROXY" all_proxy="$ALL_PROXY" no_proxy="$NO_PROXY"
fi
"$@"
`

// WSL processes live in a Linux VM. Ending wsl.exe alone does not own or
// reliably stop the Linux descendants. Give each command a private session.
func CommandContext(ctx context.Context, name string, args []string, extra map[string]string) (*exec.Cmd, func()) {
	token, err := os.CreateTemp("", "colab-tools-run-*")
	if err != nil {
		return &exec.Cmd{Err: err}, func() {}
	}
	tokenPath := token.Name()
	release := func() { _ = os.Remove(tokenPath) }
	if err := token.Close(); err != nil {
		release()
		return &exec.Cmd{Err: err}, func() {}
	}
	dir := "/tmp/colab-tools-" + uuid.NewString()
	linuxArgs := append([]string{"/usr/bin/setsid", "--wait", "/bin/sh", "-c", wslRun, "colab-tools", dir, name}, args...)
	cmd := wslCommand(ctx, linuxArgs...)
	cmd.Env = wslEnvironment(extra, tokenPath)
	cmd.Cancel = func() error {
		// A cold WSL startup may not have published its process group yet.
		// Revoke permission first so even a late start cannot run the command.
		release()
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		// Verify the published group leader still owns this command's marker.
		stop := wslCommand(stopCtx, "/bin/sh", "-c", `
dir=$1
[ -f "$dir/pid" ] || exit 0
read -r pid < "$dir/pid" 2>/dev/null || exit 0
case "$pid" in ''|*[!0-9]*) exit 1;; esac
tr '\000' '\n' < "/proc/$pid/cmdline" | grep -Fqx -- "$dir" || exit 0
/bin/kill -TERM -- "-$pid" 2>/dev/null || :
sleep 0.15
/bin/kill -KILL -- "-$pid" 2>/dev/null || :
rm -f -- "$dir/pid"; rmdir -- "$dir" 2>/dev/null || :
`, "colab-tools-stop", dir)
		_ = stop.Run()
		return cmd.Process.Kill()
	}
	return cmd, release
}

// WSLENV passes values in the environment. /p uses the distribution's actual
// mount layout and keeps proxy passwords and file contents off the command line.
func wslEnvironment(extra map[string]string, tokenPath string) []string {
	env := append(os.Environ(), "COLAB_TOOLS_RUN_TOKEN="+tokenPath)
	keys := []string{"COLAB_TOOLS_RUN_TOKEN/p"}
	if extra["ALL_PROXY"] != "" {
		env = append(env, "COLAB_TOOLS_EXPLICIT_PROXY=1")
		keys = append(keys, "COLAB_TOOLS_EXPLICIT_PROXY")
	}
	for key, val := range extra {
		if key != strings.ToUpper(key) {
			continue
		}
		env = append(env, key+"="+val)
		if key == "GOOGLE_APPLICATION_CREDENTIALS" {
			key += "/p"
		}
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return append(env, "WSLENV="+strings.Join(keys, ":"))
}

func DetachControllingTTY(cmd *exec.Cmd) {
	// CommandContext already runs the Linux program in a new setsid session.
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

func KillProcessGroup(cmd *exec.Cmd) { killProcessGroup(cmd) }

func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if cmd.Cancel != nil {
		_ = cmd.Cancel()
		return
	}
	_ = cmd.Process.Kill()
}
