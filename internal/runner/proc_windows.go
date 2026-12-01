//go:build windows

package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/google/uuid"
	"golang.org/x/sys/windows"
)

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
	abs, err := normalizeWindowsPath(local)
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
export PATH="$HOME/.local/bin:$HOME/.cargo/bin:/usr/local/bin:/usr/bin:/bin:$PATH"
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
	cmd.Env, err = wslEnvironment(extra, tokenPath)
	if err != nil {
		release()
		return &exec.Cmd{Err: err}, func() {}
	}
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
func wslEnvironment(extra map[string]string, tokenPath string) ([]string, error) {
	values := make(map[string]string)
	names := make(map[string]string)
	managed := map[string]string{"COLAB_TOOLS_RUN_TOKEN": "COLAB_TOOLS_RUN_TOKEN/p", "COLAB_TOOLS_EXPLICIT_PROXY": "COLAB_TOOLS_EXPLICIT_PROXY", "GOOGLE_APPLICATION_CREDENTIALS": "GOOGLE_APPLICATION_CREDENTIALS/p"}
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY"} {
		managed[key] = key
	}
	var inherited string
	for _, item := range os.Environ() {
		key, val, ok := strings.Cut(item, "=")
		if !ok {
			continue
		}
		upperKey := strings.ToUpper(key)
		if upperKey == "WSLENV" {
			inherited = val
			continue
		}
		values[upperKey] = val
		if _, owned := managed[upperKey]; owned {
			names[upperKey] = upperKey
		} else {
			names[upperKey] = key
		}
	}
	delete(values, "COLAB_TOOLS_EXPLICIT_PROXY")
	explicitProxy := false
	for key, val := range extra {
		upperKey := strings.ToUpper(key)
		// Prefer an explicitly uppercase value if both spellings are supplied.
		if preferred, ok := extra[upperKey]; ok {
			val = preferred
		}
		values[upperKey] = val
		names[upperKey] = upperKey
		if upperKey == "ALL_PROXY" {
			explicitProxy = val != ""
		}
		if _, ok := managed[upperKey]; !ok {
			managed[upperKey] = upperKey
		}
	}
	if explicitProxy {
		values["COLAB_TOOLS_EXPLICIT_PROXY"] = "1"
	}
	values["COLAB_TOOLS_RUN_TOKEN"] = tokenPath
	for _, key := range []string{"COLAB_TOOLS_RUN_TOKEN", "GOOGLE_APPLICATION_CREDENTIALS"} {
		if val := values[key]; val != "" && !strings.HasPrefix(val, "/") {
			normalized, err := normalizeWindowsPath(val)
			if err != nil {
				return nil, fmt.Errorf("规范化 %s 路径：%w", key, err)
			}
			values[key] = normalized
		}
	}
	var entries []string
	for _, entry := range strings.Split(inherited, ":") {
		key, _, _ := strings.Cut(entry, "/")
		if entry != "" {
			if _, owned := managed[strings.ToUpper(key)]; !owned {
				entries = append(entries, entry)
			}
		}
	}
	var keys []string
	for key := range managed {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		if _, ok := values[key]; ok {
			entries = append(entries, managed[key])
		}
	}
	values["WSLENV"] = strings.Join(entries, ":")
	env := make([]string, 0, len(values))
	for key, val := range values {
		name := names[key]
		if _, owned := managed[key]; owned || key == "WSLENV" {
			name = key
		}
		env = append(env, name+"="+val)
	}
	slices.SortFunc(env, func(a, b string) int { return strings.Compare(strings.ToUpper(a), strings.ToUpper(b)) })
	return env, nil
}

// Expand the closest existing ancestor, then restore not-yet-created children.
// WSL's mount bridge does not reliably resolve Windows 8.3 aliases.
func normalizeWindowsPath(local string) (string, error) {
	abs, err := filepath.Abs(local)
	if err != nil {
		return "", err
	}
	ancestor := abs
	var suffix []string
	for {
		ptr, err := windows.UTF16PtrFromString(ancestor)
		if err != nil {
			return "", err
		}
		buf := make([]uint16, 32768)
		n, err := windows.GetLongPathName(ptr, &buf[0], uint32(len(buf)))
		if err == nil && n < uint32(len(buf)) {
			expanded := windows.UTF16ToString(buf[:n])
			for i := len(suffix) - 1; i >= 0; i-- {
				expanded = filepath.Join(expanded, suffix[i])
			}
			return expanded, nil
		}
		if err == nil {
			return "", fmt.Errorf("Windows 路径过长")
		}
		if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) && !errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return "", err
		}
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return "", err
		}
		suffix = append(suffix, filepath.Base(ancestor))
		ancestor = parent
	}
}

func InspectWSLDistro(ctx context.Context) (WSLDistroStatus, error) {
	if err := ctx.Err(); err != nil {
		return WSLDistroStatus{}, err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return WSLDistroStatus{}, err
	}
	listCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(listCtx, filepath.Join(system, "wsl.exe"), "--list", "--verbose")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if listCtx.Err() != nil {
		return WSLDistroStatus{}, fmt.Errorf("查询 WSL 运行版本失败：%w", listCtx.Err())
	}
	if err == nil {
		return parseWSLVerboseList(out), nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return WSLDistroStatus{}, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		// Older APIs are optional (Store-only WSL may not provide wslapi.dll).
		// Use registration only to confirm absence after a failed list command;
		// its configuration version does not describe WSL 1/2 execution mode.
		registered := windows.NewLazySystemDLL("wslapi.dll").NewProc("WslIsDistributionRegistered")
		if registered.Find() == nil {
			name, _ := windows.UTF16PtrFromString(WSLDistro)
			result, _, _ := registered.Call(uintptr(unsafe.Pointer(name)))
			if result == 0 {
				return WSLDistroStatus{}, nil
			}
		}
	}
	return WSLDistroStatus{}, fmt.Errorf("wsl.exe --list --verbose 失败：%w；%s", err, strings.TrimSpace(decodeWSLOutput(out)))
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
