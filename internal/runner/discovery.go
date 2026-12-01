package runner

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// LookPathContext preserves diagnostics for real runners without requiring test
// runners and other implementations to implement another interface method.
func LookPathContext(ctx context.Context, r Runner, name string) (string, error) {
	if contextual, ok := r.(interface {
		LookPathContext(context.Context, string) (string, error)
	}); ok {
		return contextual.LookPathContext(ctx, name)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if path := r.LookPath(name); path != "" {
		return path, nil
	}
	return "", exec.ErrNotFound
}

const discoverTool = `
name=$1
found=$(command -v "$name" 2>/dev/null) || found=
if [ -n "$found" ] && [ -f "$found" ] && [ -x "$found" ]; then
    case "$found" in /*) printf '%s\n' "$found";; *) printf '%s/%s\n' "$PWD" "$found";; esac
    exit 0
fi
if [ "$name" = colab ]; then
    uv=$(command -v uv 2>/dev/null) || uv=
    [ -n "$uv" ] || { [ ! -x "$HOME/.local/bin/uv" ] || uv="$HOME/.local/bin/uv"; }
    [ -n "$uv" ] || { [ ! -x "$HOME/.cargo/bin/uv" ] || uv="$HOME/.cargo/bin/uv"; }
    if [ -n "$uv" ]; then
        dir=$("$uv" tool dir --bin 2>/dev/null) || dir=
        case "$dir" in /*) if [ -f "$dir/colab" ] && [ -x "$dir/colab" ]; then printf '%s/colab\n' "$dir"; exit 0; fi;; esac
    fi
    pipx=$(command -v pipx 2>/dev/null) || pipx=
    if [ -n "$pipx" ]; then
        dir=$("$pipx" environment --value PIPX_BIN_DIR 2>/dev/null) || dir=
        case "$dir" in /*) if [ -f "$dir/colab" ] && [ -x "$dir/colab" ]; then printf '%s/colab\n' "$dir"; exit 0; fi;; esac
    fi
fi
for dir in "$HOME/.local/bin" "$HOME/.cargo/bin"; do
    if [ -f "$dir/$name" ] && [ -x "$dir/$name" ]; then printf '%s/%s\n' "$dir" "$name"; exit 0; fi
done
exit 127
`

func (r *OSRunner) LookPathContext(ctx context.Context, name string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	res := r.Run(ctx, "/bin/sh", []string{"-c", discoverTool, "colab-tools-discover", name}, RunOptions{Timeout: 15 * time.Second})
	if res.TimedOut {
		return "", fmt.Errorf("定位 %s 超时：%w", name, context.DeadlineExceeded)
	}
	if res.Canceled {
		return "", context.Canceled
	}
	if res.ExitCode == 127 {
		return "", exec.ErrNotFound
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("定位 %s 失败（退出码 %d）：%s", name, res.ExitCode, strings.TrimSpace(res.Stderr))
	}
	path := strings.TrimSpace(res.Stdout)
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "\r\n") {
		return "", errors.New("工具定位未返回单个绝对路径")
	}
	return path, nil
}

func (r *OSRunner) LookPath(name string) string {
	path, _ := r.LookPathContext(context.Background(), name)
	return path
}

// WSLDistroStatus reports the pinned distribution, never the user's default.
type WSLDistroStatus struct {
	Registered  bool
	Version     uint32
	OtherUbuntu []string
}
