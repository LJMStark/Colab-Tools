package doctor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/runner"
)

type InstallMethod string

const (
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
		return `curl -LsSf https://astral.sh/uv/install.sh | sh && "$HOME/.local/bin/uv" tool install --upgrade google-colab-cli`
	default:
		return fallback
	}
}

type Report struct {
	ColabInstalled    bool
	ColabPath         string
	ColabVersion      string
	ColabBrokenReason string
	UVPath            string
	PipxPath          string
	BrewPath          string
	Python3Path       string
	RecommendedMethod InstallMethod
	CheckedAt         time.Time
}

func (r Report) PackageManagerSummary() string {
	if runtime.GOOS == "windows" {
		switch r.RecommendedMethod {
		case MethodWSLRequired:
			return "尚未找到可运行的 Ubuntu 24.04"
		case MethodWSLVersion:
			return "Ubuntu 24.04 正在使用 WSL 1"
		case MethodWSLPackages:
			return "Ubuntu 中缺少 SSH 或下载工具"
		}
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
	if runtime.GOOS == "windows" {
		rep := Report{CheckedAt: time.Now(), RecommendedMethod: MethodWSLRequired}
		kernel := r.Run(ctx, "uname", []string{"-r"}, runner.RunOptions{Timeout: 15 * time.Second})
		if kernel.ExitCode != 0 {
			return rep
		}
		if !strings.Contains(strings.ToLower(kernel.Stdout), "microsoft-standard") && !strings.Contains(strings.ToLower(kernel.Stdout), "wsl2") {
			rep.RecommendedMethod = MethodWSLVersion
			return rep
		}
		deps := r.RunShell(ctx, "command -v ssh && command -v ssh-keygen && command -v curl && command -v flock", runner.RunOptions{Timeout: 8 * time.Second})
		if deps.ExitCode != 0 {
			rep.RecommendedMethod = MethodWSLPackages
			return rep
		}
	}
	colabPath := r.LookPath("colab")
	uvPath := r.LookPath("uv")
	pipxPath := r.LookPath("pipx")
	brewPath := r.LookPath("brew")
	py3Path := r.LookPath("python3")

	healthy, version, broken := probeColabHealth(ctx, r, colabPath)
	method := ChooseInstallMethod(uvPath, pipxPath, brewPath)
	if runtime.GOOS == "darwin" && runtime.GOARCH == "amd64" {
		method = MethodIntelMac
	}
	return Report{
		ColabInstalled:    healthy,
		ColabPath:         colabPath,
		ColabVersion:      version,
		ColabBrokenReason: broken,
		UVPath:            uvPath,
		PipxPath:          pipxPath,
		BrewPath:          brewPath,
		Python3Path:       py3Path,
		RecommendedMethod: method,
		CheckedAt:         time.Now(),
	}
}

func probeColabHealth(ctx context.Context, r runner.Runner, colabPath string) (healthy bool, version string, brokenReason string) {
	if colabPath == "" {
		return false, "", ""
	}
	primary := r.Run(ctx, colabPath, []string{"version"}, runner.RunOptions{Timeout: 8 * time.Second})
	primaryOut := primary.Stdout
	if primaryOut == "" {
		primaryOut = primary.Stderr
	}
	if primary.ExitCode == 0 {
		if v := ParseVersionString(primaryOut); v != "" {
			return true, v, ""
		}
	}
	fallback := r.Run(ctx, colabPath, []string{"--version"}, runner.RunOptions{Timeout: 8 * time.Second})
	fallbackOut := fallback.Stdout
	if fallbackOut == "" {
		fallbackOut = fallback.Stderr
	}
	if fallback.ExitCode == 0 {
		if v := ParseVersionString(fallbackOut); v != "" {
			return true, v, ""
		}
	}
	code := primary.ExitCode
	if code == 0 {
		code = fallback.ExitCode
	}
	detail := fmt.Sprintf("退出码 %d", code)
	if primary.TimedOut {
		detail = "执行超时"
	}
	return false, "", fmt.Sprintf("检测到 %s 但无法正常运行 colab version（%s），请一键重装修复", colabPath, detail)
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

	if method.ManualOnly() {
		return InstallResult{Report: Inspect(ctx, r), Message: method.DisplayTitle()}
	}
	shellCmd := method.shellCommand("uv tool install --upgrade google-colab-cli")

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
