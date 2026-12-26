package uiapp_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/app"
	"github.com/LJMStark/Colab-Tools/internal/doctor"
	"github.com/LJMStark/Colab-Tools/internal/uiapp"
	"github.com/egoist/mygo/ui"
)

func TestOnboardingSkippedHomeOffersOneNextStep(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	for _, installed := range []bool{false, true} {
		svc := makeDemoService(app.SectionHome, true, false)
		svc.CLIInstalled = installed
		svc.EnvReport.ColabInstalled = installed
		view := uiapp.NewMainUI(svc)
		tt := ui.NewTester(view.View, 980, 660)
		clickHome(t, tt, "稍后设置，先看主页")
		if tt.HasText("继续安装") == installed || tt.HasText("绑定 Google 账号") != installed {
			t.Fatalf("installed=%t: expected only the relevant setup action, got %q", installed, tt.Texts())
		}
		for _, s := range []string{"google-colab-cli", "OAuth2", "开箱", "启动 ComfyUI"} {
			if tt.HasText(s) {
				t.Fatalf("unnecessary instruction %q: %q", s, tt.Texts())
			}
		}
	}
}

func TestOnboardingInstallDetails(t *testing.T) {
	svc := makeDemoService(app.SectionHome, true, false)
	svc.EnvReport.DiagnosticDetail = "sample diagnostic"
	var copied string
	svc.ClipboardWriter = func(text string) { copied = text }
	view := uiapp.NewMainUI(svc)
	tt := ui.NewTester(view.View, 980, 660)
	checkHidden := func() {
		t.Helper()
		for _, text := range []string{"google-colab-cli", "uv", "pipx", "Homebrew", "复制命令", svc.EnvReport.DiagnosticDetail} {
			if tt.HasText(text) {
				t.Fatalf("unexpected detail %q: %q", text, tt.Texts())
			}
		}
	}
	checkHidden()
	if err := tt.Click("安装详情 ▾"); err != nil {
		t.Fatal(err)
	}
	const command = "uv tool install --upgrade google-colab-cli"
	for _, text := range []string{command, "重新体检", svc.EnvReport.DiagnosticDetail} {
		if !tt.HasText(text) {
			t.Fatalf("missing detail %q: %q", text, tt.Texts())
		}
	}
	if outDir := os.Getenv("COLABTOOLS_EXPORT_DIR"); outDir != "" {
		renderPNG(t, view.View, 980, 660, filepath.Join(outDir, "preview-install-details.png"))
	}
	if err := tt.Click("收起详情 ▴"); err != nil {
		t.Fatal(err)
	}
	checkHidden()
	if err := tt.Click("安装详情 ▾"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("复制命令"); err != nil || copied != command {
		t.Fatalf("manual install copied %q, err=%v", copied, err)
	}
}

func TestOnboardingInstallProgressAndRecovery(t *testing.T) {
	svc := makeDemoService(app.SectionHome, true, false)
	svc.EnvReport.RecommendedMethod = doctor.MethodOfficialUVScript
	svc.EnvReport.UVPath, svc.EnvReport.BrewPath = "", ""
	view := uiapp.NewMainUI(svc)
	tt := ui.NewTester(view.View, 980, 660)
	if !tt.HasText("astral.sh/uv/install.sh") || view.AgreedRemoteScript {
		t.Fatalf("expected explicit script consent: %q", tt.Texts())
	}
	if outDir := os.Getenv("COLABTOOLS_EXPORT_DIR"); outDir != "" {
		renderPNG(t, view.View, 980, 660, filepath.Join(outDir, "preview-install-consent.png"))
	}
	if err := tt.Click("我同意运行 Astral 官方脚本（astral.sh/uv/install.sh）安装 uv"); err != nil || !view.AgreedRemoteScript {
		t.Fatalf("script consent not selectable: %v", err)
	}
	svc.IsInstallingCLI = true
	svc.CLIInstallLogs = []string{"install log"}
	tt.Frame()
	if !tt.HasText("取消安装") || tt.HasText("install log") {
		t.Fatalf("expected cancellable progress with logs hidden: %q", tt.Texts())
	}
	if err := tt.Click("取消安装"); err != nil || !tt.HasText("正在取消安装") {
		t.Fatalf("cancel failed: %v, %q", err, tt.Texts())
	}
	svc.IsInstallingCLI, svc.IsCancellingCLIInstall = false, false
	svc.CLIInstallError = "退出码 128"
	tt.Frame()
	if !tt.HasText("重新安装") || tt.HasText("退出码 128") {
		t.Fatalf("expected retry with technical details hidden: %q", tt.Texts())
	}
	if err := tt.Click("安装详情 ▾"); err != nil || !tt.HasText("退出码 128") || !tt.HasText("install log") {
		t.Fatalf("missing failure details: %v, %q", err, tt.Texts())
	}
}

func TestOnboardingWSLSetup(t *testing.T) {
	svc := makeDemoService(app.SectionHome, true, false)
	svc.EnvReport.RecommendedMethod = doctor.MethodWSLRequired
	var copied string
	svc.ClipboardWriter = func(text string) { copied = text }
	view := uiapp.NewMainUI(svc)
	tt := ui.NewTester(view.View, 980, 660)
	for _, text := range []string{"管理员 PowerShell", "wsl --install -d Ubuntu-24.04", "重新体检"} {
		if !tt.HasText(text) {
			t.Fatalf("missing WSL setup %q: %q", text, tt.Texts())
		}
	}
	if err := tt.Click("复制 PowerShell 命令"); err != nil || copied != "wsl --install -d Ubuntu-24.04" {
		t.Fatalf("WSL setup copied %q, err=%v", copied, err)
	}
}

func TestOnboardingWSLRetryOffersRecheckInsteadOfInstall(t *testing.T) {
	svc := makeDemoService(app.SectionHome, true, false)
	svc.EnvReport = doctor.Report{
		RecommendedMethod: doctor.MethodWSLRetry,
		CheckedAt:         time.Now(),
		WSLFailureReason:  "Ubuntu 与本机的文件互通异常，请打开 Ubuntu 后重新体检",
		DiagnosticDetail:  "退出码 130；Ubuntu 无法读取本机临时文件",
	}
	view := uiapp.NewMainUI(svc)
	view.PreviewMode = true
	view.ForceTheme = "dark"
	tt := ui.NewTester(view.View, 1160, 900)
	for _, text := range []string{"重新体检", "诊断详情", svc.EnvReport.DiagnosticDetail} {
		if !tt.HasText(text) {
			t.Fatalf("missing retry guidance %q: %q", text, tt.Texts())
		}
	}
	for _, text := range []string{"wsl --install -d Ubuntu-24.04", "复制 PowerShell 命令", "一键安装 google-colab-cli", "复制命令自己装"} {
		if tt.HasText(text) {
			t.Fatalf("retry must not suggest installation %q: %q", text, tt.Texts())
		}
	}
	if outDir := os.Getenv("COLABTOOLS_EXPORT_DIR"); outDir != "" {
		renderPNG(t, view.View, 1160, 900, filepath.Join(outDir, "preview-wsl-retry.png"))
	}
}
