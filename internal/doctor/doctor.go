package doctor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/runner"
)

type InstallMethod string

const (
	MethodWSLRetry         InstallMethod = "wsl_retry"
	MethodWSLRequired      InstallMethod = "wsl_required"
	MethodWSLVersion       InstallMethod = "wsl_version"
	MethodWSLPackages      InstallMethod = "wsl_packages"
	MethodIntelMac         InstallMethod = "intel_mac"
	MethodUVTool           InstallMethod = "uv_tool"
	MethodPipx             InstallMethod = "pipx"
	MethodHomebrewThenUV   InstallMethod = "brew_uv"
	MethodOfficialUVScript InstallMethod = "official_uv_script"
)

func (m InstallMethod) DisplayTitle() string {
	switch m {
	case MethodWSLRetry:
		return "Ubuntu 暂时无法运行，请点「重新体检」重试；仍失败时先打开 Ubuntu 检查提示"
	case MethodWSLRequired:
		return "在管理员 PowerShell 中安装 Ubuntu 24.04，按提示重启并首次打开 Ubuntu 创建用户，然后点「重新体检」"
	case MethodWSLVersion:
		return "在 PowerShell 中将 Ubuntu 24.04 转为 WSL 2，完成后点「重新体检」"
	case MethodWSLPackages:
		return "在 PowerShell 中为 Ubuntu 安装 SSH 和下载工具，然后点「重新体检」"
	case MethodIntelMac:
		return "为 Intel Mac 安装独立的 Google Colab 运行环境"
	case MethodUVTool:
		return "使用本机 uv 安装（最快推荐）"
	case MethodPipx:
		return "使用本机 pipx 安装"
	case MethodHomebrewThenUV:
		return "通过 Homebrew 安装 uv 与 Colab CLI"
	case MethodOfficialUVScript:
		return "通过 Astral 官方脚本安装 uv 与 Colab CLI"
	default:
		return "安装 google-colab-cli"
	}
}

func (m InstallMethod) ShortButtonTitle() string {
	switch m {
	case MethodWSLRetry:
		return "重新体检"
	case MethodWSLRequired, MethodWSLVersion, MethodWSLPackages:
		return "复制 PowerShell 命令"
	case MethodIntelMac:
		return "安装 Google Colab 工具"
	case MethodUVTool:
		return "一键安装 google-colab-cli"
	case MethodPipx:
		return "使用 pipx 一键安装"
	case MethodHomebrewThenUV:
		return "一键安装 uv 与 Colab CLI"
	case MethodOfficialUVScript:
		return "同意并自动安装 uv 与 Colab CLI"
	default:
		return "一键安装 google-colab-cli"
	}
}

func (m InstallMethod) RequiresRemoteScriptConsent() bool {
	return m == MethodOfficialUVScript
}

func (m InstallMethod) ManualOnly() bool {
	return m == MethodWSLRequired || m == MethodWSLVersion || m == MethodWSLPackages
}

func (m InstallMethod) ManualShellCommand() string {
	switch m {
	case MethodWSLRetry:
		return ""
	case MethodWSLRequired:
		return "wsl --install -d Ubuntu-24.04"
	case MethodWSLVersion:
		return "wsl --set-version Ubuntu-24.04 2"
	case MethodWSLPackages:
		return "wsl -d Ubuntu-24.04 -- sudo apt-get install -y openssh-client curl util-linux"
	}
	return m.shellCommand("uv tool install google-colab-cli")
}

func (m InstallMethod) shellCommand(fallback string) string {
	switch m {
	case MethodIntelMac:
		exe, _ := os.Executable()
		script := filepath.Join("resources", "darwin-amd64", "install-intel-cli.sh")
		if dir := filepath.Dir(exe); filepath.Base(dir) == "MacOS" {
			script = filepath.Join(filepath.Dir(dir), "Resources", "install-intel-cli.sh")
		}
		return "/bin/bash " + runner.ShellEscapePOSIX(script)
	case MethodUVTool:
		return "uv tool install --upgrade google-colab-cli"
	case MethodPipx:
		return "pipx install --force google-colab-cli"
	case MethodHomebrewThenUV:
		return "brew install uv && uv tool install --upgrade google-colab-cli"
	case MethodOfficialUVScript:
		return `export UV_INSTALL_DIR="$HOME/.local/bin" UV_TOOL_BIN_DIR="$HOME/.local/bin"; curl -LsSf https://astral.sh/uv/install.sh | sh && "$HOME/.local/bin/uv" tool install --upgrade google-colab-cli`
	default:
		return fallback
	}
}

type Report struct {
	ColabInstalled    bool
	ColabPath         string
	ColabVersion      string
	ColabBrokenReason string
	WSLFailureReason  string
	DiagnosticDetail  string
	UVPath            string
	PipxPath          string
	BrewPath          string
	Python3Path       string
	RecommendedMethod InstallMethod
	CheckedAt         time.Time
}

func (r Report) PackageManagerSummary() string {
	if r.WSLFailureReason != "" {
		return r.WSLFailureReason
	}
	if runtime.GOOS == "windows" {
		return "Ubuntu 24.04 已就绪，Colab 工具在 WSL 2 中运行"
	}

	if r.RecommendedMethod == MethodIntelMac {
		return "Intel Mac 使用随应用提供的安装程序"
	}
	if r.UVPath != "" {
		return "已检测到 uv"
	}
	if r.PipxPath != "" {
		return "已检测到 pipx"
	}
	if r.BrewPath != "" {
		return "已检测到 Homebrew"
	}
	if r.Python3Path != "" {
		return "仅检测到 Python 3（建议自动安装 uv）"
	}
	return "未检测到 uv / pipx / Homebrew"
}

type InstallResult struct {
	Succeeded bool
	Report    Report
	Message   string
}

var versionRe = regexp.MustCompile(`\b\d+\.\d+(?:\.\d+)*(?:[A-Za-z0-9._-]*)?\b`)

// ParseVersionString extracts semver tokens from `Version: 0.8.0` or `google-colab-cli 0.8.2`.
func ParseVersionString(output string) string {
	for _, raw := range strings.Split(runner.StripCR(output), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if m := versionRe.FindString(line); m != "" {
			return m
		}
	}
	return ""
}

func ChooseInstallMethod(uvPath, pipxPath, brewPath string) InstallMethod {
	if uvPath != "" {
		return MethodUVTool
	}
	if pipxPath != "" {
		return MethodPipx
	}
	if brewPath != "" {
		return MethodHomebrewThenUV
	}
	return MethodOfficialUVScript
}

// Inspect checks CLI health using official `colab version` (falling back to `--version`).
func Inspect(ctx context.Context, r *runner.OSRunner) Report {
	if r == nil {
		r = runner.NewOSRunner()
	}
	return inspect(ctx, r, runtime.GOOS, runtime.GOARCH, runner.InspectWSLDistro)
}

func inspect(ctx context.Context, r runner.Runner, goos, goarch string, distroStatus func(context.Context) (runner.WSLDistroStatus, error)) Report {
	rep := Report{CheckedAt: time.Now()}
	if goos == "windows" {
		status, err := distroStatus(ctx)
		if err != nil {
			rep.RecommendedMethod = MethodWSLRetry
			rep.WSLFailureReason = "暂时无法检查 Ubuntu 状态，请重新体检"
			rep.DiagnosticDetail = err.Error()
			return rep
		}
		if !status.Registered {
			rep.RecommendedMethod = MethodWSLRequired
			rep.WSLFailureReason = "尚未安装 Ubuntu 24.04"
			if len(status.OtherUbuntu) > 0 {
				rep.WSLFailureReason += "；检测到其他发行版如 " + strings.Join(status.OtherUbuntu, "、") + "，本应用固定使用 Ubuntu-24.04"
			}
			return rep
		}
		if status.Version == 1 {
			rep.RecommendedMethod = MethodWSLVersion
			rep.WSLFailureReason = "Ubuntu 24.04 正在使用 WSL 1，请转换为 WSL 2"
			return rep
		}
		if status.Version != 2 {
			rep.RecommendedMethod = MethodWSLRetry
			rep.WSLFailureReason = "无法确认 Ubuntu 的运行版本，请重新体检"
			rep.DiagnosticDetail = fmt.Sprintf("wsl.exe --list --verbose 未返回可识别的 WSL 运行版本（%d）", status.Version)
			return rep
		}
		boot := r.Run(ctx, "/bin/true", nil, runner.RunOptions{Timeout: 35 * time.Second})
		if boot.ExitCode != 0 {
			return wslRetryReport(rep, boot)
		}
		deps := r.RunShell(ctx, "(command -v ssh && command -v ssh-keygen && command -v curl && command -v flock) || exit 1", runner.RunOptions{Timeout: 8 * time.Second})
		if deps.ExitCode != 0 {
			if deps.TimedOut || deps.Canceled || deps.ExitCode != 1 {
				return wslRetryReport(rep, deps)
			}
			rep.RecommendedMethod = MethodWSLPackages
			rep.WSLFailureReason = "Ubuntu 中缺少 SSH 或下载工具"
			return rep
		}
	}
	paths := make(map[string]string)
	for _, name := range []string{"colab", "uv", "pipx", "brew", "python3"} {
		path, err := runner.LookPathContext(ctx, r, name)
		if err != nil && !errors.Is(err, exec.ErrNotFound) {
			rep.ColabBrokenReason = "运行环境检查未完成，请重新体检"
			rep.DiagnosticDetail = name + " 路径检测失败：" + err.Error()
			if goos == "windows" {
				rep.RecommendedMethod = MethodWSLRetry
				rep.WSLFailureReason = "Ubuntu 命令检查失败，请重新体检"
			}
			return rep
		}
		paths[name] = path
	}
	rep.ColabPath = paths["colab"]
	rep.UVPath = paths["uv"]
	rep.PipxPath = paths["pipx"]
	rep.BrewPath = paths["brew"]
	rep.Python3Path = paths["python3"]
	var healthResult runner.Result
	rep.ColabInstalled, rep.ColabVersion, rep.ColabBrokenReason, healthResult = probeColabHealth(ctx, r, rep.ColabPath)
	if goos == "windows" && (healthResult.TimedOut || healthResult.Canceled || healthResult.ExitCode == 130) {
		rep.ColabBrokenReason = ""
		return wslRetryReport(rep, healthResult)
	}
	rep.RecommendedMethod = ChooseInstallMethod(rep.UVPath, rep.PipxPath, rep.BrewPath)
	if goos == "darwin" && goarch == "amd64" {
		rep.RecommendedMethod = MethodIntelMac
	}
	return rep
}

func wslRetryReport(rep Report, result runner.Result) Report {
	rep.RecommendedMethod = MethodWSLRetry
	rep.WSLFailureReason = "Ubuntu 启动失败，请先打开 Ubuntu 检查提示，再重新体检"
	if result.TimedOut {
		rep.WSLFailureReason = "Ubuntu 启动超时，请稍候再点「重新体检」"
	} else if result.Canceled {
		rep.WSLFailureReason = "Ubuntu 检查已取消，请重新体检"
	} else if result.ExitCode == 130 {
		rep.WSLFailureReason = "Ubuntu 与本机的文件互通异常，请打开 Ubuntu 后重新体检"
	}
	detail := strings.Join(strings.Fields(result.Stderr), " ")
	if len([]rune(detail)) > 500 {
		detail = string([]rune(detail)[:500]) + "…"
	}
	rep.DiagnosticDetail = fmt.Sprintf("退出码 %d", result.ExitCode)
	if result.TimedOut {
		rep.DiagnosticDetail += "；执行超时"
	}
	if detail != "" {
		rep.DiagnosticDetail += "；" + detail
	}
	return rep
}

func installShellCommand(ctx context.Context, r runner.Runner, method InstallMethod) (string, error) {
	name, arguments := "", ""
	switch method {
	case MethodUVTool:
		name, arguments = "uv", " tool install --upgrade google-colab-cli"
	case MethodPipx:
		name, arguments = "pipx", " install --force google-colab-cli"
	default:
		return method.shellCommand("uv tool install --upgrade google-colab-cli"), nil
	}
	path, err := runner.LookPathContext(ctx, r, name)
	if err != nil {
		return "", fmt.Errorf("无法定位 %s，请重新体检：%w", name, err)
	}
	if path == "" {
		return "", fmt.Errorf("无法定位 %s，请重新体检", name)
	}
	return runner.ShellEscapePOSIX(path) + arguments, nil
}

func probeColabHealth(ctx context.Context, r runner.Runner, colabPath string) (healthy bool, version string, brokenReason string, result runner.Result) {
	if colabPath == "" {
		return false, "", "", runner.Result{}
	}
	primary := r.Run(ctx, colabPath, []string{"version"}, runner.RunOptions{Timeout: 8 * time.Second})
	primaryOut := primary.Stdout
	if primaryOut == "" {
		primaryOut = primary.Stderr
	}
	if primary.ExitCode == 0 {
		if v := ParseVersionString(primaryOut); v != "" {
			return true, v, "", primary
		}
	}
	if primary.TimedOut || primary.Canceled || primary.ExitCode == 130 {
		return false, "", "命令检查未完成，请重新体检", primary
	}
	fallback := r.Run(ctx, colabPath, []string{"--version"}, runner.RunOptions{Timeout: 8 * time.Second})
	fallbackOut := fallback.Stdout
	if fallbackOut == "" {
		fallbackOut = fallback.Stderr
	}
	if fallback.ExitCode == 0 {
		if v := ParseVersionString(fallbackOut); v != "" {
			return true, v, "", fallback
		}
	}
	if fallback.TimedOut || fallback.Canceled || fallback.ExitCode == 130 {
		return false, "", "命令检查未完成，请重新体检", fallback
	}
	code := primary.ExitCode
	if code == 0 {
		code = fallback.ExitCode
	}
	detail := fmt.Sprintf("退出码 %d", code)
	if primary.TimedOut {
		detail = "执行超时"
	}
	return false, "", fmt.Sprintf("检测到 %s 但无法正常运行 colab version（%s），请一键重装修复", colabPath, detail), primary
}

func InstallColabCLI(
	ctx context.Context,
	r *runner.OSRunner,
	method InstallMethod,
	timeout time.Duration,
	onLine func(string),
) InstallResult {
	if r == nil {
		r = runner.NewOSRunner()
	}
	if timeout <= 0 {
		timeout = 240 * time.Second
		if method == MethodIntelMac {
			timeout = 12 * time.Minute
		}
	}

	if method.ManualOnly() || method == MethodWSLRetry {
		return InstallResult{Report: Inspect(ctx, r), Message: method.DisplayTitle()}
	}
	shellCmd, err := installShellCommand(ctx, r, method)
	if err != nil {
		return InstallResult{Report: Inspect(ctx, r), Message: err.Error()}
	}

	if onLine != nil {
		onLine("$ " + shellCmd)
	}
	res := r.RunStreamingShell(ctx, shellCmd, timeout, onLine)
	refreshed := Inspect(context.Background(), r)

	if res.Canceled || ctx.Err() == context.Canceled {
		return InstallResult{Succeeded: false, Report: refreshed, Message: "已取消安装并清理全部子进程"}
	}
	if res.TimedOut {
		return InstallResult{Succeeded: false, Report: refreshed, Message: fmt.Sprintf("安装超时（超过 %d 秒），请检查网络或复制命令到终端执行", int(timeout.Seconds()))}
	}
	if res.ExitCode == 0 && refreshed.ColabInstalled {
		ver := ""
		if refreshed.ColabVersion != "" {
			ver = "v" + refreshed.ColabVersion + " "
		}
		return InstallResult{Succeeded: true, Report: refreshed, Message: fmt.Sprintf("google-colab-cli %s安装完成并已验证可用", ver)}
	}
	if res.ExitCode == 0 && !refreshed.ColabInstalled {
		msg := refreshed.ColabBrokenReason
		if msg == "" {
			msg = "安装命令已退出，但未在 PATH (~/.local/bin) 检测到可用的 colab 命令，请展开日志排查"
		}
		return InstallResult{Succeeded: false, Report: refreshed, Message: msg}
	}
	return InstallResult{Succeeded: false, Report: refreshed, Message: fmt.Sprintf("安装未成功（退出码 %d），请展开日志排查或复制命令在终端执行", res.ExitCode)}
}
