package uiapp_test

import (
	"fmt"
	"image/png"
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

func clickHome(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("click %q: %v, got %q", label, err, tt.Texts())
	}
}

func workstationScene(t *testing.T, scene string) *app.Service {
	t.Helper()
	svc := makeDemoService(app.SectionHome, false, true)
	t.Cleanup(svc.Shutdown)
	acc := svc.Settings.Accounts[0]
	rt := svc.Runtime[acc.ID]
	now := time.Now()
	if scene != "idle" && scene != "queue" && scene != "unverified" && scene != "model-plan" {
		rt.Phase.Kind, rt.ActiveEndpoint, rt.GPUName, rt.VRAMTotalMB = core.PhaseRunning, "demo-session", "NVIDIA A100", 81920
		rt.CURatePerHour, rt.SessionUptimeSec = 8.88, 398
		rt.ServerHealthy, rt.DriveMountedKnown, rt.DriveActuallyMounted = true, true, true
		rt.EffectiveOutputDir = acc.DriveOutputDir
		rt.ActivitySignal = core.ActivitySignal{Kind: core.SignalIdle, ObservedAt: now}
		rt.IdleSeconds = 75
	}
	switch scene {
	case "idle", "ready":
	case "starter":
		rt.H3Workflow = core.H3WorkflowTarget{Kind: core.H3WorkflowStarter, Name: "01_H3_Flash_起步模板.json", ID: strings.Repeat("f", 64)}
	case "queue":
		next := now.Add(114 * time.Second)
		rt.Phase = core.InstancePhase{Kind: core.PhaseQueuing, QueueAttempt: 2, QueueMax: 5, NextRetryAt: &next, TargetsSummary: "G4 → A100 高配 → A100 标准"}
		rt.QueueStartedAt = now.Add(-265 * time.Second)
	case "preparing":
		rt.DeployRunning, rt.ServerHealthy = true, false
		ratio := 0.65
		rt.WorkloadMetricLabel, rt.WorkloadMetricValue, rt.WorkloadMetricRatio = "拉取主模型", "65%", &ratio
		rt.ActivitySignal.Kind = core.SignalBusy
	case "rendering", "complete", "temp":
		rt.SessionOutputs = []core.SessionVideoOutput{{Filename: "sunrise_00002.mp4", SavedToDrive: true}, {Filename: "sunrise_00001.mp4", SavedToDrive: true}}
		rt.SessionNewVideoCount = 2
		if scene == "rendering" {
			rt.QueueRunning, rt.QueuePending = 1, 3
			rt.ActivitySignal.Kind = core.SignalBusy
		}
		if scene == "temp" {
			rt.TempOutputVideos, rt.TempOutputScanKnown = 2, true
			rt.WatchdogDeferredForTempOutputs, rt.TempGuardGraceUntil = true, now.Add(296*time.Second)
		}
	case "failure":
		rt.DeployFailed, rt.ServerHealthy = true, false
		rt.DeployError = "部署中断"
	case "unverified":
		rt.LastErrorTitle = "关机结果待确认"
		rt.LastError = "算力实例可能仍在扣点，请在 Colab 网页检查会话。"
		rt.LastErrorAction = "open_colab_web"
	case "model-plan", "model", "model-temp":
		acc.DeployRecipe, acc.EnableLLMModule, acc.WorkloadKind = core.RecipeLLMProxy, true, core.WorkloadLLM
		acc.LLMPreset, acc.AutoSyncCCSwitch, acc.IdleTimeoutMinutes = core.LLMPresetQwen4Uncensored, true, 40
		if scene == "model" || scene == "model-temp" {
			rt.PublicURL = "https://example.invalid"
			rt.LLMKeyURL, rt.LLMURLBoundEndpoint = rt.PublicURL, rt.ActiveEndpoint
		}
		if scene == "model-temp" {
			rt.TempOutputVideos, rt.TempOutputScanKnown, rt.SessionIsVideoComfy = 2, true, true
			rt.WatchdogDeferredForTempOutputs, rt.TempGuardGraceUntil = true, now.Add(80*time.Second)
		}
	default:
		t.Fatalf("unknown scene %q", scene)
	}
	svc.Settings.Accounts[0], svc.Runtime[acc.ID] = acc, rt
	return svc
}

func TestWorkstationKeepsOtherTasksUsableWithTemporaryClips(t *testing.T) {
	for scene, action := range map[string]string{
		"model": "启用 CC Switch", "preparing": "查看日志", "failure": "重新部署",
	} {
		t.Run(scene, func(t *testing.T) {
			svc := workstationScene(t, scene)
			id := svc.Settings.SelectedAccountID
			rt := svc.Runtime[id]
			rt.TempOutputVideos, rt.TempOutputScanKnown, rt.SessionIsVideoComfy = 2, true, true
			rt.WatchdogDeferredForTempOutputs, rt.TempGuardGraceUntil = true, time.Now().Add(80*time.Second)
			svc.Runtime[id] = rt
			tt := ui.NewTester(uiapp.NewMainUI(svc).View, 980, 660)
			if !tt.HasText(action) || tt.HasText("打开画布") || !tt.HasText("全部下载") || !tt.HasText("临时盘有 2 条") || !tt.HasText("01:") {
				t.Fatalf("temporary files must not hide %q: %q", action, tt.Texts())
			}
		})
	}
}

func TestWorkstationTemporaryPromptReflectsCurrentDeadline(t *testing.T) {
	svc := workstationScene(t, "temp")
	id := svc.Settings.SelectedAccountID
	rt := svc.Runtime[id]
	svc.PresentActionPrompt(&core.UserActionPrompt{
		ID: "save", Kind: core.PromptTempOutputGuard, AccountID: id, ExpectedEndpoint: rt.ActiveEndpoint,
		Title: "自动关机已延后", Message: "临时盘有 2 条成片，关机会清空临时盘。\nPersonal · 账号用量约 8.88 CU/h\n已宽限 15 分钟。点「全部下载」会重新计时。",
		PrimaryLabel: "全部下载", SecondaryLabel: "直接关机", CancelLabel: "稍后处理",
	})
	view := uiapp.NewMainUI(svc)
	view.ForceTheme = "light"
	tt := ui.NewTester(view.View, 980, 660)
	if !tt.HasText("剩余 04:") {
		t.Fatal(tt.Texts())
	}
	if out := os.Getenv("COLABTOOLS_WORKSTATION_DIR"); out != "" {
		renderPNG(t, view.View, 980, 660, filepath.Join(out, "temp-grace.png"))
	}
	rt.TempGuardGraceUntil = time.Now().Add(34 * time.Second)
	svc.Runtime[id] = rt
	tt.Frame()
	if !tt.HasText("剩余 00:") || tt.HasText("剩余 04:") {
		t.Fatal(tt.Texts())
	}
	clickHome(t, tt, "稍后处理")
	if !tt.HasText("临时盘有 2 条") || svc.CurrentActionPrompt() != nil {
		t.Fatal(tt.Texts())
	}
}

func TestWorkstationUsesObservedFileLocationsAndCounts(t *testing.T) {
	svc := workstationScene(t, "complete")
	id := svc.Settings.SelectedAccountID
	rt := svc.Runtime[id]
	rt.DriveActuallyMounted, rt.TempOutputScanKnown, rt.TempOutputVideos = false, true, 0
	rt.SessionOutputs[0].SavedToDrive = false
	rt.VideoResult = &core.VideoResult{ObservedCount: 52, Partial: true}
	svc.Runtime[id] = rt
	tt := ui.NewTester(uiapp.NewMainUI(svc).View, 980, 660)
	if !tt.HasText("位置待确认 · sunrise_00002.mp4") || !tt.HasText("至少 52 条") || !tt.HasText("清单不完整") {
		t.Fatalf("unverified output presented as saved or count presented as exact: %q", tt.Texts())
	}
	clickHome(t, tt, "运行详情")
	if !tt.HasText("位置待确认 · sunrise_00002.mp4") || tt.HasText("临时盘 · sunrise_00002.mp4") {
		t.Fatalf("incorrect output location in details: %q", tt.Texts())
	}
}

func TestExportWorkstation(t *testing.T) {
	out := os.Getenv("COLABTOOLS_WORKSTATION_DIR")
	if out == "" {
		t.Skip("set COLABTOOLS_WORKSTATION_DIR for native previews")
	}
	if err := os.MkdirAll(out, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	for _, scene := range []string{"idle", "settings", "queue", "preparing", "ready", "starter", "rendering", "complete", "temp", "failure", "unverified", "model-plan", "model", "model-temp"} {
		t.Run(scene, func(t *testing.T) {
			state := scene
			if scene == "settings" {
				state = "idle"
			}
			m := uiapp.NewMainUI(workstationScene(t, state))
			m.ShowHomeOptions = scene == "settings"
			for _, theme := range []string{"light", "dark"} {
				m.ForceTheme = theme
				for _, size := range [][2]int{{980, 660}, {1160, 760}} {
					w, h := size[0], size[1]
					img := ui.Render(m.View, w, h, 1)
					if img == nil {
						t.Fatal("empty workstation render")
					}
					file, err := os.Create(filepath.Join(out, fmt.Sprintf("%s-%s-%dx%d.png", scene, theme, w, h)))
					if err != nil {
						t.Fatal(err)
					}
					if err = png.Encode(file, img); err != nil {
						t.Fatal(err)
					}
					if err = file.Close(); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}

func TestWorkstationNavigationAndActions(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	t.Run("choose and reuse", func(t *testing.T) {
		svc := workstationScene(t, "idle")
		m := uiapp.NewMainUI(svc)
		tt := ui.NewTester(m.View, 980, 660)
		for _, want := range []string{"视频创作", "大模型代理", "启动 ComfyUI", "H3 Flash 极速版", "计划保存到 Google Drive", "空闲 10 分钟后关机", "调整设置", "运行详情"} {
			if !tt.HasText(want) {
				t.Fatalf("missing %q on home: %q", want, tt.Texts())
			}
		}
		for _, absent := range []string{"云端电源", "GPU", "显存", "切换任务方案", "账号与运行机器", "0.00 CU/h", "开机并部署"} {
			if tt.HasText(absent) {
				t.Fatalf("unexpected %q on home: %q", absent, tt.Texts())
			}
		}
		clickHome(t, tt, "更换方案 ▾")
		clickHome(t, tt, "通用 ComfyUI")
		clickHome(t, tt, "大模型代理")
		if !tt.HasText("开机并部署") || tt.HasText("成片位置") {
			t.Fatalf("invalid model plan: %q", tt.Texts())
		}
		clickHome(t, tt, "模型参数")
		clickHome(t, tt, "Qwen3 32B")
		clickHome(t, tt, "完成")
		clickHome(t, tt, "视频创作")
		if !tt.HasText("通用 ComfyUI") {
			t.Fatalf("lost video selection: %q", tt.Texts())
		}
		clickHome(t, tt, "大模型代理")
		if !tt.HasText("Qwen3 32B") {
			t.Fatalf("lost model selection: %q", tt.Texts())
		}
		clickHome(t, tt, "运行详情")
		if !tt.HasText("云端电源") {
			t.Fatalf("missing advanced controls: %q", tt.Texts())
		}
		clickHome(t, tt, "‹ 返回工作台")
		if tt.HasText("云端电源") || !tt.HasText("Qwen3 32B") {
			t.Fatalf("unexpected return: %q", tt.Texts())
		}
	})
	t.Run("cancel", func(t *testing.T) {
		svc := workstationScene(t, "queue")
		tt := ui.NewTester(uiapp.NewMainUI(svc).View, 980, 660)
		if !tt.HasText("已等") || !tt.HasText("后再次尝试") || tt.HasText("启动 ComfyUI") {
			t.Fatalf("wrong queue controls: %q", tt.Texts())
		}
		clickHome(t, tt, "取消等待")
		if !tt.HasText("启动 ComfyUI") || svc.StateFor(svc.Settings.SelectedAccountID).Phase.IsQueuing() {
			t.Fatal("cancellation did not return to idle")
		}
	})
	t.Run("preflight", func(t *testing.T) {
		svc := workstationScene(t, "idle")
		acc := &svc.Settings.Accounts[0]
		acc.H3Variant, acc.H3CustomHFRepo = core.H3VariantCustom, "invalid repo"
		tt := ui.NewTester(uiapp.NewMainUI(svc).View, 980, 660)
		clickHome(t, tt, "启动 ComfyUI")
		if svc.ViewState().Problem.Action != app.EditModel || !tt.HasText("未开机") || svc.StateFor(acc.ID).Phase.Kind != core.PhaseOffline {
			t.Fatal("launch did not validate custom model before provisioning")
		}
	})
	t.Run("everyday settings", func(t *testing.T) {
		svc := workstationScene(t, "idle")
		tt := ui.NewTester(uiapp.NewMainUI(svc).View, 980, 660)
		clickHome(t, tt, "调整设置")
		for _, absent := range []string{"最省钱", "抢不到就持续守候", "按分配到的显卡切换部署方案", "两阶段保底"} {
			if tt.HasText(absent) {
				t.Fatalf("unexpected %q in basic settings: %q", absent, tt.Texts())
			}
		}
		checkChoices := func(gpu, idle string) {
			t.Helper()
			for _, name := range []string{"智能选卡", "省点模式", "自定义顺序", "不自动关机", "10 分钟", "15 分钟", "40 分钟"} {
				if button, ok := tt.AccessByRole(ui.RoleButton, name); !ok || button.Checked != (name == gpu || name == idle) {
					t.Fatalf("expected only %q and %q selected, got %+v", gpu, idle, button)
				}
			}
		}
		checkChoices("智能选卡", "10 分钟")
		clickHome(t, tt, "省点模式")
		clickHome(t, tt, "15 分钟")
		clickHome(t, tt, "将成片保存到 Google Drive")
		if !tt.HasText("关机后会清空") {
			t.Fatalf("missing temporary output warning: %q", tt.Texts())
		}
		clickHome(t, tt, "高级设置 ▾")
		clickHome(t, tt, "收起高级设置 ▴")
		clickHome(t, tt, "完成")
		if !tt.HasText("空闲 15 分钟后关机") || !tt.HasText("临时盘") || !tt.HasText("L4 · 不再加卡") {
			t.Fatalf("updated setting missing: %q", tt.Texts())
		}
		clickHome(t, tt, "调整设置")
		checkChoices("省点模式", "15 分钟")
		clickHome(t, tt, "不自动关机")
		clickHome(t, tt, "将成片保存到 Google Drive")
		clickHome(t, tt, "完成")
		if !tt.HasText("请手动关机") || !tt.HasText("计划保存到 Google Drive") {
			t.Fatalf("updated shutdown and storage missing: %q", tt.Texts())
		}
		clickHome(t, tt, "大模型代理")
		clickHome(t, tt, "调整设置")
		if tt.HasText("将成片保存到 Google Drive") {
			t.Fatalf("video storage in model settings: %q", tt.Texts())
		}
	})
	t.Run("custom selection order", func(t *testing.T) {
		svc := workstationScene(t, "idle")
		tt := ui.NewTester(uiapp.NewMainUI(svc).View, 980, 660)
		clickHome(t, tt, "调整设置")
		clickHome(t, tt, "自定义顺序")
		clickHome(t, tt, "↓")
		clickHome(t, tt, "完成")
		if !tt.HasText("H100 → G4") {
			t.Fatalf("missing reordered GPUs on home: %q", tt.Texts())
		}
		clickHome(t, tt, "调整设置")
		if !tt.HasText("顺位 H100 → G4") || !tt.HasText("两阶段保底") {
			t.Fatalf("custom controls hidden on reopen: %q", tt.Texts())
		}
		clickHome(t, tt, "智能选卡")
		clickHome(t, tt, "自定义顺序")
		if !tt.HasText("顺位 H100 → G4") {
			t.Fatalf("lost custom order: %q", tt.Texts())
		}
	})
	t.Run("protect temporary files", func(t *testing.T) {
		svc := workstationScene(t, "temp")
		id := svc.Settings.SelectedAccountID
		rt := svc.Runtime[id]
		rt.DownloadingOutput = true
		svc.Runtime[id] = rt
		tt := ui.NewTester(uiapp.NewMainUI(svc).View, 980, 660)
		if !tt.HasText("下载中…") || !tt.HasText("仍在计费") || !tt.HasText("关机会清空临时盘") {
			t.Fatalf("missing temporary output protection: %q", tt.Texts())
		}
		clickHome(t, tt, "重新计时")
		if rt := svc.StateFor(id); rt.WatchdogDeferredForTempOutputs || rt.IdleSeconds != 0 || !tt.HasText("临时盘有 2 条成片") {
			t.Fatal("reset should keep files at risk visible")
		}
	})
	t.Run("model connection", func(t *testing.T) {
		svc := workstationScene(t, "model")
		tt := ui.NewTester(uiapp.NewMainUI(svc).View, 980, 660)
		if !tt.HasText("启用 CC Switch") || !tt.HasText("打开 Claude Code") || tt.HasText("画布") {
			t.Fatalf("model controls: %q", tt.Texts())
		}
		id := svc.Settings.SelectedAccountID
		rt := svc.Runtime[id]
		rt.LLMURLBoundEndpoint = "previous"
		svc.Runtime[id] = rt
		tt.Frame()
		if tt.HasText("打开 Claude Code") || tt.HasText("启用 CC Switch") {
			t.Fatalf("stale connection exposed: %q", tt.Texts())
		}
	})
	t.Run("stop confirmation", func(t *testing.T) {
		svc := workstationScene(t, "rendering")
		tt := ui.NewTester(uiapp.NewMainUI(svc).View, 980, 660)
		clickHome(t, tt, "关机")
		if p := svc.CurrentActionPrompt(); p == nil || p.Kind != core.PromptConfirmStop || !strings.Contains(p.Message, "3 条排队") {
			t.Fatalf("missing stop confirmation %+v", p)
		}
		clickHome(t, tt, "继续运行")
		if !tt.HasText("回到画布") {
			t.Fatal("lost running session")
		}
	})
	t.Run("pending stop", func(t *testing.T) {
		svc := workstationScene(t, "unverified")
		var opened string
		svc.URLOpener = func(u string) { opened = u }
		tt := ui.NewTester(uiapp.NewMainUI(svc).View, 980, 660)
		if tt.HasText("启动 ComfyUI") || tt.HasText("已关机") || tt.HasText("0.00 CU/h") {
			t.Fatalf("unverified stop: %q", tt.Texts())
		}
		clickHome(t, tt, "打开 Colab 网页")
		if !strings.HasPrefix(opened, "https://colab.research.google.com/") {
			t.Fatal("missing Colab session link")
		}
	})
	t.Run("web managed instance", func(t *testing.T) {
		svc := workstationScene(t, "ready")
		id := svc.Settings.SelectedAccountID
		rt := svc.Runtime[id]
		rt.LastErrorAction = "open_colab_web"
		rt.Sessions = []core.ColabSessionItem{{IsOrphan: true, Endpoint: rt.ActiveEndpoint, Hardware: "A100"}}
		svc.Runtime[id] = rt
		tt := ui.NewTester(uiapp.NewMainUI(svc).View, 980, 660)
		clickHome(t, tt, "网页关机")
		if p := svc.CurrentActionPrompt(); p == nil || p.Kind != core.PromptWebStopGuide {
			t.Fatalf("expected web stop guide, got %+v", p)
		}
	})
	t.Run("temporary files in details", func(t *testing.T) {
		svc := workstationScene(t, "temp")
		tt := ui.NewTester(uiapp.NewMainUI(svc).View, 980, 660)
		clickHome(t, tt, "运行详情")
		if !tt.HasText("临时盘·2条(关机清)") || tt.HasText("临时盘 · sunrise_00002.mp4") {
			t.Fatalf("mixed storage locations after remount: %q", tt.Texts())
		}
	})
}
