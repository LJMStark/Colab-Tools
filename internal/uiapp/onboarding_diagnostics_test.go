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
