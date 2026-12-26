package uiapp_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/app"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/uiapp"
	"github.com/egoist/mygo/ui"
)

func TestBlockedStartKeepsExplanationAndOffersPlanPicker(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	svc := workstationScene(t, "idle")
	acc := &svc.Settings.Accounts[0]
	acc.EligibleAccelerators = []core.AcceleratorOption{core.AccT4, core.AccTPUV5e1}
	acc.H3Variant, acc.AllowCrossModelFallback = core.H3VariantOriginal, false
	view := uiapp.NewMainUI(svc)
	view.ForceTheme = "light"
	tt := ui.NewTester(view.View, 980, 660)
	clickHome(t, tt, "启动 ComfyUI")
	if svc.StateFor(acc.ID).Phase.Kind != core.PhaseOffline {
		t.Fatal("incompatible plan started provisioning")
	}
	if dir := os.Getenv("COLABTOOLS_FEEDBACK_DIR"); dir != "" {
		renderPNG(t, view.View, 980, 660, filepath.Join(dir, "blocked-start.png"))
	}
	svc.ShowToast("已刷新全部账号状态")
	tt.Frame()
	if tt.HasText("已刷新全部账号状态") || svc.ViewState().ToastMessage != "" {
		t.Fatal("a transient status competed with the blocked start")
	}
	for _, want := range []string{"当前显卡无法运行 H3 原版", "T4 / v5e-1", "未开机", "不扣点", "轻量 GGUF"} {
		if !tt.HasText(want) {
			t.Fatalf("blocked start lost %q after a background update: %q", want, tt.Texts())
		}
	}
	clickHome(t, tt, "更换方案")
	if !tt.HasText("通用 ComfyUI") || tt.HasText("当前显卡无法运行 H3 原版") {
		t.Fatalf("expected the plan picker in place of the explanation: %q", tt.Texts())
	}
	clickHome(t, tt, "轻量 GGUF")
	got, _ := svc.SelectedAccount()
	if got.H3Variant != core.H3VariantFlashGGUF || svc.StateFor(got.ID).Phase.Kind != core.PhaseOffline {
		t.Fatalf("changing the plan must not start a session: %s", got.H3Variant)
	}
}

func TestBlockedStartPlanPickerAfterAnotherProblem(t *testing.T) {
	for _, retry := range []bool{false, true} {
		t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
		svc := workstationScene(t, "idle")
		acc := &svc.Settings.Accounts[0]
		acc.EligibleAccelerators = []core.AcceleratorOption{core.AccT4, core.AccTPUV5e1}
		acc.H3Variant, acc.AllowCrossModelFallback = core.H3VariantOriginal, false
		start := "启动 ComfyUI"
		if retry {
			rt := svc.Runtime[acc.ID]
			rt.LastError, rt.LastErrorAction = "上次开机未成功", "retry"
			svc.Runtime[acc.ID] = rt
			start = "重试开机"
		}
		tt := ui.NewTester(uiapp.NewMainUI(svc).View, 980, 660)
		clickHome(t, tt, start)
		svc.ShowProblem("账单未保存", "请检查磁盘空间。")
		tt.Frame()
		clickHome(t, tt, "更换方案")
		if !tt.HasText("账单未保存") || tt.HasText("通用 ComfyUI") {
			t.Fatalf("%s: the next message should have priority over the picker: %q", start, tt.Texts())
		}
		clickHome(t, tt, "知道了")
		if !tt.HasText("通用 ComfyUI") {
			t.Fatalf("%s: the pending action was lost: %q", start, tt.Texts())
		}
		clickHome(t, tt, "轻量 GGUF")
		if !tt.HasText("启动 ComfyUI") || svc.StateFor(acc.ID).Phase.Kind != core.PhaseOffline {
			t.Fatal("selecting the suggested plan should return to idle")
		}
	}
}

func TestBlockedStartCorrectionAndDismissal(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	svc := workstationScene(t, "idle")
	acc := &svc.Settings.Accounts[0]
	acc.EligibleAccelerators = []core.AcceleratorOption{core.AccG4}
	acc.GPUStrategy = core.GPUStrategyCustom
	acc.QueueTargets = []core.AcceleratorOption{core.AccL4}
	view := uiapp.NewMainUI(svc)
	tt := ui.NewTester(view.View, 980, 660)
	clickHome(t, tt, "启动 ComfyUI")
	clickHome(t, tt, "关闭")
	if svc.ViewState().ProblemCount != 0 || view.ShowHomeOptions || !tt.HasText("启动 ComfyUI") {
		t.Fatal("closing a problem must leave the current plan unchanged")
	}
	clickHome(t, tt, "启动 ComfyUI")
	clickHome(t, tt, "调整设置")
	if !tt.HasText("自定义顺序") || svc.StateFor(acc.ID).Phase.Kind != core.PhaseOffline {
		t.Fatalf("wanted GPU settings without starting: %q", tt.Texts())
	}
}

func TestTrayProblemOpensRightAccountAndPreservesEditor(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	svc := workstationScene(t, "idle")
	acc := core.NewDefaultAccountProfile("Studio", "", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	acc.DeployRecipe, acc.H3Variant, acc.H3CustomHFRepo = core.RecipeH3Video, core.H3VariantCustom, "invalid repo"
	svc.Settings.Accounts = append(svc.Settings.Accounts, acc)
	svc.Runtime[acc.ID] = core.NewAccountRuntimeState()
	main := uiapp.NewMainUI(svc)
	tray := uiapp.NewPopoverUI(svc)
	tray.OnProblemAction = main.ResolveProblem
	opened := false
	tray.OnOpenMain = func(sec app.MainSection) { opened = sec == app.SectionHome }
	svc.DeployNow(acc.ID)
	tt := ui.NewTester(tray.View, 420, 620)
	if !tt.HasText("自定义 H3") || !tt.HasText("未开机") || !tt.HasText("账号「Studio」") {
		t.Fatalf("tray must explain the block: %q", tt.Texts())
	}
	clickHome(t, tt, "修改模型参数")
	editor := ui.NewTester(main.View, 980, 660)
	selected, _ := svc.SelectedAccount()
	if !opened || selected.ID != acc.ID || !editor.HasText("自定义 H3 参数") {
		t.Fatalf("wrong account or editor: %q", editor.Texts())
	}
	clickHome(t, editor, "保存来源")
	if !editor.HasText("知道了") {
		t.Fatal(editor.Texts())
	}
	clickHome(t, editor, "知道了")
	if !editor.HasText("保存来源") || main.H3CustomRepoDraft != "invalid repo" {
		t.Fatal("validation dismissed the underlying editor or lost the draft")
	}
}

func TestProblemWaitsForAuthorizationAndShowsLongText(t *testing.T) {
	svc := workstationScene(t, "idle")
	view := uiapp.NewMainUI(svc)
	svc.PresentActionPrompt(&core.UserActionPrompt{
		ID: "auth", Kind: core.PromptDriveAuth, Title: "连接 Google Drive", Message: "请完成授权", CancelLabel: "跳过",
	})
	svc.ShowProblem("部分成片未保存", strings.Repeat("片段文件名.mp4、", 100)+"最后一份.mp4")
	tt := ui.NewTester(view.View, 980, 660)
	if !tt.HasText("请完成授权") || tt.HasText("部分成片未保存") {
		t.Fatal("a warning covered the Drive prompt")
	}
	svc.PresentActionPrompt(nil)
	tt.Frame()
	if !tt.HasText("部分成片未保存") || !tt.HasText("最后一份.mp4") {
		t.Fatal("message was dropped or cut short")
	}
	if dir := os.Getenv("COLABTOOLS_FEEDBACK_DIR"); dir != "" {
		renderPNG(t, view.View, 980, 660, filepath.Join(dir, "long-message.png"))
	}
	clickHome(t, tt, "知道了")
	if tt.HasText("部分成片未保存") {
		t.Fatal("long text pushed the dismissal button out of reach")
	}
}

func TestProblemDetailIsOptInAndScopedToEachMessage(t *testing.T) {
	svc := workstationScene(t, "idle")
	svc.ShowProblemWithDetail("保存失败", "请检查下载目录。", "Disk full\nAuthorization: Bearer test-only")
	svc.ShowProblemWithDetail("连接失败", "请检查网络。", "Timed out")
	tt := ui.NewTester(uiapp.NewMainUI(svc).View, 980, 660)
	if tt.HasText("Disk full") || !tt.HasText("请检查下载目录") {
		t.Fatal(tt.Texts())
	}
	clickHome(t, tt, "查看诊断详情")
	if !tt.HasText("Disk full") || tt.HasText("test-only") {
		t.Fatal("details missing or not sanitized")
	}
	clickHome(t, tt, "知道了")
	if !tt.HasText("连接失败") || tt.HasText("Timed out") || tt.HasText("Disk full") {
		t.Fatal("second problem must open with details collapsed")
	}
}

func TestExportFeedbackAfterToastExpiry(t *testing.T) {
	dir := os.Getenv("COLABTOOLS_FEEDBACK_DIR")
	if dir == "" {
		t.Skip("set COLABTOOLS_FEEDBACK_DIR for native previews")
	}
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	svc := workstationScene(t, "idle")
	acc := &svc.Settings.Accounts[0]
	acc.EligibleAccelerators = []core.AcceleratorOption{core.AccT4, core.AccTPUV5e1}
	acc.H3Variant, acc.AllowCrossModelFallback = core.H3VariantOriginal, false
	view, tray := uiapp.NewMainUI(svc), uiapp.NewPopoverUI(svc)
	tt := ui.NewTester(view.View, 980, 660)
	svc.ShowToast("已复制")
	clickHome(t, tt, "启动 ComfyUI")
	start := time.Now()
	control := workstationScene(t, "idle")
	control.ShowToast("已保存设置")
	normal := uiapp.NewMainUI(control)
	normal.ForceTheme = "light"
	renderPNGAtScale(t, normal.View, 980, 660, 1, filepath.Join(dir, "saved.png"))
	for control.ViewState().ToastMessage != "" && time.Since(start) < 8*time.Second {
		time.Sleep(50 * time.Millisecond)
	}
	tt.Frame()
	if time.Since(start) < 3500*time.Millisecond || control.ViewState().ToastMessage != "" || !tt.HasText("当前显卡无法运行 H3 原版") {
		t.Fatalf("expected only the blocked-start explanation after %s: %q", time.Since(start), tt.Texts())
	}
	t.Logf("after %s: ordinary confirmation gone, blocked start still visible", time.Since(start))
	for _, theme := range []string{"light", "dark"} {
		view.ForceTheme, tray.ForceTheme = theme, theme
		renderPNG(t, view.View, 980, 660, filepath.Join(dir, "blocked-"+theme+".png"))
		renderPNGAtScale(t, view.View, 980, 660, 1, filepath.Join(dir, "preview-"+theme+".png"))
		renderPNG(t, tray.View, 420, 620, filepath.Join(dir, "tray-"+theme+".png"))
	}
}
