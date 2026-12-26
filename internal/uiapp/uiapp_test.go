package uiapp_test

import (
	"context"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/app"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/doctor"
	"github.com/LJMStark/Colab-Tools/internal/integrations"
	"github.com/LJMStark/Colab-Tools/internal/uiapp"
	"github.com/LJMStark/Colab-Tools/internal/updater"
	"github.com/egoist/mygo/ui"
)

func makeDemoService(section app.MainSection, onboarding, idleHome bool) *app.Service {
	svc := app.NewService(true)
	svc.SelectedSection = section
	svc.ShowingOnboarding = onboarding
	now := time.Now()

	if onboarding {
		svc.CLIInstalled = false
		svc.EnvReport = doctor.Report{
			ColabInstalled:    false,
			UVPath:            "/opt/homebrew/bin/uv",
			BrewPath:          "/opt/homebrew/bin/brew",
			Python3Path:       "/usr/bin/python3",
			RecommendedMethod: doctor.MethodUVTool,
			CheckedAt:         now,
		}
		return svc
	}

	svc.CLIInstalled = true
	svc.EnvReport = doctor.Report{
		ColabInstalled:    true,
		ColabPath:         "~/.local/bin/colab",
		ColabVersion:      "0.8.0",
		UVPath:            "/opt/homebrew/bin/uv",
		BrewPath:          "/opt/homebrew/bin/brew",
		RecommendedMethod: doctor.MethodUVTool,
		CheckedAt:         now,
	}
	svc.ClientDetection = integrations.DetectionSnapshot{
		CCSwitchInstalled:   true,
		OpenCodeInstalled:   true,
		CodexInstalled:      true,
		ClaudeCodeInstalled: true,
	}

	if idleHome {
		acc := core.NewDefaultAccountProfile("Personal", "personal@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
		acc.GPUStrategy = core.GPUStrategyAutoSmart
		acc.DeployRecipe = core.RecipeH3Video
		acc.H3Variant = core.H3VariantFlash
		svc.Settings.Accounts = []core.AccountProfile{acc}
		svc.Settings.SelectedAccountID = acc.ID
		rt := core.NewAccountRuntimeState()
		rt.CUBalance = 2362.2
		rt.LastUsageFetchAt = &now
		svc.Runtime[acc.ID] = rt
		return svc
	}

	acc1 := core.NewDefaultAccountProfile("Personal", "personal@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc1.SessionName = "h3-studio"
	acc1.GPUStrategy = core.GPUStrategyAutoSmart
	acc1.DeployRecipe = core.RecipeH3Video
	acc1.H3Variant = core.H3VariantFlash
	acc1.WorkloadKind = core.WorkloadVideo
	acc1.EnableLLMModule = false
	acc1.UseGoogleDrive = true
	acc1.IdleTimeoutMinutes = 10
	acc1.QueueTargets = []core.AcceleratorOption{core.AccG4, core.AccA100}
	acc1.QueueFallbackEnabled = true
	acc1.QueueFallbackAfterRounds = 2
	acc1.QueueFallbackTarget = core.AccL4
	acc1.AutoSyncCCSwitch = true
	acc1.CCSwitchName = "Colab Qwen3.8-27B"
	acc1.AutoSyncOpenCode = true

	rt1 := core.NewAccountRuntimeState()
	rt1.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt1.CUBalance = 2374.8
	rt1.CURatePerHour = 8.88
	rt1.ActiveAssignments = 1
	rt1.GPUName = "NVIDIA A100-SXM4-80GB"
	rt1.VRAMUsedMB = 46899
	rt1.VRAMTotalMB = 81920
	rt1.RAMUsedMB = 18432
	rt1.RAMTotalMB = 85504
	rt1.GPUUtilPercent = 86
	rt1.GPUUtilHistory = []float64{42, 68, 84, 92, 88, 76, 85, 91, 89, 82, 88, 86, 84}
	rt1.VRAMHistory = []float64{46, 51, 56, 55, 58, 57, 57}
	rt1.SessionUptimeSec = 1*3600 + 18*60
	rt1.WorkloadName = "H3 Flash 极速版"
	rt1.WorkloadDetail = "H3 Flash 极速版 · 成片直存 Drive"
	ratio := 0.67
	rt1.WorkloadMetricRatio = &ratio
	rt1.QueueRunning = 1
	rt1.QueuePending = 3
	rt1.RenderedVideoCount = 6
	rt1.ServerHealthy = true
	rt1.SSHTunnelActive = true
	port := 8188
	rt1.ActiveSSHTunnelPort = &port
	rt1.DetectedServicePort = &port
	rt1.IdleSeconds = 0
	rt1.ActivitySignal = core.ActivitySignal{Kind: core.SignalBusy, ObservedAt: now}
	rt1.SignalSource = core.SignalSourceComfyQueue
	rt1.CCSwitchSynced = true
	rt1.OpenCodeSynced = true
	rt1.LastUsageFetchAt = &now

	acc2 := core.NewDefaultAccountProfile("Work", "work@example.com", core.TierColabProPlus, core.AuthIsolatedVaultADC)
	acc2.SessionName = "llm-coder"
	acc2.DeployRecipe = core.RecipeLLMProxy
	acc2.WorkloadKind = core.WorkloadLLM
	acc2.EnableLLMModule = true
	acc2.ColorTag = core.ColorEmerald
	rt2 := core.NewAccountRuntimeState()
	rt2.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt2.CUBalance = 584.2
	rt2.CURatePerHour = 2.33
	rt2.GPUName = "NVIDIA L4"
	rt2.VRAMUsedMB = 21913
	rt2.VRAMTotalMB = 23034
	rt2.ModelFile = "Qwen3.8-27B-Q4_K_XL.gguf"
	rt2.LastUsageFetchAt = &now

	acc3 := core.NewDefaultAccountProfile("Lab", "lab@example.org", core.TierFree, core.AuthIsolatedVaultADC)
	acc3.ColorTag = core.ColorCyan
	rt3 := core.NewAccountRuntimeState()
	rt3.CUBalance = 0
	rt3.LastUsageFetchAt = &now

	svc.Settings.Accounts = []core.AccountProfile{acc1, acc2, acc3}
	svc.Settings.SelectedAccountID = acc1.ID
	svc.Runtime[acc1.ID] = rt1
	svc.Runtime[acc2.ID] = rt2
	svc.Runtime[acc3.ID] = rt3

	if svc.History != nil {
		e1 := now.Add(-2 * time.Hour)
		s1 := e1.Add(-96 * time.Minute)
		svc.History.AddRecord(core.HistoryRecord{
			Kind:           core.HistoryKindSession,
			AccountID:      acc1.ID,
			AccountName:    acc1.DisplayName,
			AccountColor:   acc1.ColorTag,
			SessionName:    acc1.SessionName,
			StartedAt:      s1,
			EndedAt:        &e1,
			DurationSec:    96 * 60,
			Hardware:       "NVIDIA A100-SXM4-80GB",
			HighMem:        true,
			RecipeLabel:    "H3 Flash 极速版",
			ConsumedCU:     14.2,
			BillingBasis:   core.BillingMeasured,
			ShutdownReason: core.ShutdownAutoIdle,
			Detail:         "队列清空且持续空闲后自动关机止损",
		})

		e2 := now.Add(-10 * time.Hour)
		s2 := e2.Add(-110 * time.Minute)
		svc.History.AddRecord(core.HistoryRecord{
			Kind:           core.HistoryKindSession,
			AccountID:      acc1.ID,
			AccountName:    acc1.DisplayName,
			AccountColor:   acc1.ColorTag,
			SessionName:    acc1.SessionName,
			StartedAt:      s2,
			EndedAt:        &e2,
			DurationSec:    110 * 60,
			Hardware:       "NVIDIA RTX PRO 6000 (G4)",
			HighMem:        true,
			RecipeLabel:    "H3 原版 (31B)",
			ConsumedCU:     21.6,
			BillingBasis:   core.BillingEstimated,
			ShutdownReason: core.ShutdownManual,
			Detail:         "手动停止会话释放算力",
		})

		e3 := now.Add(-26 * time.Hour)
		s3 := e3.Add(-118 * time.Minute)
		svc.History.AddRecord(core.HistoryRecord{
			Kind:            core.HistoryKindSession,
			AccountID:       acc1.ID,
			AccountName:     acc1.DisplayName,
			AccountColor:    acc1.ColorTag,
			SessionName:     acc1.SessionName,
			StartedAt:       s3,
			EndedAt:         &e3,
			DurationSec:     118 * 60,
			Hardware:        "NVIDIA L4",
			RecipeLabel:     "H3 原版 → 轻量 GGUF",
			ConsumedCU:      4.6,
			BillingBasis:    core.BillingMeasured,
			ShutdownReason:  core.ShutdownAutoIdle,
			FallbackUsed:    true,
			ModelDowngraded: true,
			Detail:          "大卡 2 轮无货，L4 保底并自动切换轻量",
		})

		svc.History.AddRecord(core.HistoryRecord{
			Kind:           core.HistoryKindAllocation,
			AccountID:      acc1.ID,
			AccountName:    acc1.DisplayName,
			AccountColor:   acc1.ColorTag,
			SessionName:    acc1.SessionName,
			StartedAt:      now.Add(-30 * time.Hour),
			DurationSec:    35 * 60,
			TargetsSummary: "G4 → A100",
			Rounds:         5,
			AllocOutcome:   core.AllocTagShortage,
			Detail:         "G4 / A100 暂无库存 (503)，已停止排队",
		})

		svc.History.AddRecord(core.HistoryRecord{
			Kind:           core.HistoryKindAllocation,
			AccountID:      acc2.ID,
			AccountName:    acc2.DisplayName,
			AccountColor:   acc2.ColorTag,
			SessionName:    acc2.SessionName,
			StartedAt:      now.Add(-36 * time.Hour),
			DurationSec:    185,
			Hardware:       "NVIDIA L4",
			TargetsSummary: "L4 → T4",
			Rounds:         2,
			AllocOutcome:   core.AllocTagSuccess,
			Detail:         "第 2 轮成功分配 NVIDIA L4",
		})
	}
	return svc
}

func renderPNG(t *testing.T, view func(*ui.Context), width, height int, outPath string) {
	t.Helper()
	renderPNGAtScale(t, view, width, height, 2, outPath)
}

func renderPNGAtScale(t *testing.T, view func(*ui.Context), width, height int, scale float32, outPath string) {
	t.Helper()
	img := ui.Render(view, width, height, scale)
	if img == nil {
		t.Fatalf("ui.Render returned nil for %s", outPath)
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func TestMainConsoleInteractionsAndAllTabs(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	cleanIdleSvc := makeDemoService(app.SectionHome, false, true)
	cleanIdleUI := uiapp.NewMainUI(cleanIdleSvc)
	cleanIdleUI.ForceTheme = "dark"
	cleanIdleTester := ui.NewTester(cleanIdleUI.View, 1160, 760)
	clickHome(t, cleanIdleTester, "运行详情")
	for _, want := range []string{
		"云端电源", "GPU", "显存", "CU 余额", "画布与产出", "当前任务", "挑卡与守候", "空闲关机",
		"调整策略 ›", "点击开机", "账单 ›", "H3 Flash 极速版", "切换任务方案", "关", "10m", "15m", "40m",
	} {
		if !cleanIdleTester.HasText(want) {
			t.Fatalf("missing %q on standby 4x2 dashboard: %q", want, cleanIdleTester.Texts())
		}
	}
	for _, unwanted := range []string{"算力续航", "本机通道", "更多玩法", "账号与运行机器", "运行中的云端机器"} {
		if cleanIdleTester.HasText(unwanted) {
			t.Fatalf("unexpected redundant element %q on single-account standby dashboard: %q", unwanted, cleanIdleTester.Texts())
		}
	}

	// Verify Card 3 summary opens the grouped task preset popover and switches presets cleanly
	if err := cleanIdleTester.Click("切换任务方案"); err != nil {
		t.Fatalf("open task picker popover on Card 3 failed: %v", err)
	}
	for _, want := range []string{"视频创作（ComfyUI）", "大模型与编程代理", "其他", "自定义 H3", "通用 ComfyUI", "纯开机"} {
		if !cleanIdleTester.HasText(want) {
			t.Fatalf("missing %q inside grouped task picker popover: %q", want, cleanIdleTester.Texts())
		}
	}
	if err := cleanIdleTester.Click("通用 ComfyUI"); err != nil {
		t.Fatalf("click 通用 ComfyUI inside popover failed: %v", err)
	}
	if acc, _ := cleanIdleSvc.SelectedAccount(); acc.DeployRecipe != core.RecipeComfyUIGeneral {
		t.Fatalf("expected RecipeComfyUIGeneral after selecting from popover, got %q", acc.DeployRecipe)
	}
	if err := cleanIdleTester.Click("切换任务方案"); err != nil {
		t.Fatalf("reopen task picker popover failed: %v", err)
	}
	if err := cleanIdleTester.Click("自定义 H3"); err != nil {
		t.Fatalf("click 自定义 H3 inside popover failed: %v", err)
	}
	if acc, _ := cleanIdleSvc.SelectedAccount(); acc.DeployRecipe != core.RecipeH3Video || acc.H3Variant != core.H3VariantCustom {
		t.Fatalf("expected H3 custom after selecting from popover, got recipe=%q variant=%q", acc.DeployRecipe, acc.H3Variant)
	}
	if err := cleanIdleTester.Click("切换任务方案"); err != nil {
		t.Fatalf("reopen task picker popover for Flash failed: %v", err)
	}
	if err := cleanIdleTester.Click("H3 Flash 极速版"); err != nil {
		t.Fatalf("click H3 Flash 极速版 inside popover failed: %v", err)
	}

	// Cooldown clear + task switching + simplified options overlay
	idleSvc := makeDemoService(app.SectionHome, false, true)
	accID := idleSvc.Settings.SelectedAccountID
	until := time.Now().Add(12 * time.Minute)
	rt := idleSvc.Runtime[accID]
	rt.QueueCircuitBreakTill = &until
	rt.LastErrorTitle = "Google 提示请求偏频繁，先歇一会儿保护账号"
	rt.LastError = "Google 提示请求偏频繁 (429)"
	rt.LastErrorRaw = "HTTP 429 Too Many Requests"
	idleSvc.Runtime[accID] = rt

	idleUI := uiapp.NewMainUI(idleSvc)
	idleUI.ForceTheme = "dark"
	idleTester := ui.NewTester(idleUI.View, 1160, 760)
	if !idleTester.HasText("解除等待") {
		t.Fatalf("missing cooldown clear button: %q", idleTester.Texts())
	}
	if err := idleTester.Click("解除等待"); err != nil {
		t.Fatalf("click 解除等待 failed: %v", err)
	}
	if got := idleSvc.StateFor(accID); got.QueueCircuitBreakTill != nil {
		t.Fatalf("expected cooldown cleared after click")
	}
	clickHome(t, idleTester, "运行详情")
	if err := idleTester.Click("切换任务方案"); err != nil {
		t.Fatalf("open task picker for H3 原版 failed: %v", err)
	}
	if err := idleTester.Click("H3 原版 (31B)"); err != nil {
		t.Fatalf("click H3 原版 failed: %v", err)
	}
	if acc, _ := idleSvc.SelectedAccount(); acc.H3Variant != core.H3VariantOriginal {
		t.Fatalf("expected H3 original variant, got %q", acc.H3Variant)
	}
	if err := idleTester.Click("调整策略 ›"); err != nil {
		t.Fatalf("click open overlay options failed: %v", err)
	}
	for _, want := range []string{
		"调整设置", "智能选卡", "省点模式", "自定义顺序", "将成片保存到 Google Drive",
		"尝试 A100 高配 → G4", "高级设置 ▾",
	} {
		if !idleTester.HasText(want) {
			t.Fatalf("missing %q in simplified options overlay: %q", want, idleTester.Texts())
		}
	}
	for _, unwanted := range []string{
		"任务玩法",
		"其他进阶玩法：",
		"定时预约",
		"跑完自动关机省点（全应用统一设置）",
		"同时生成 cloudflared 跨设备临时链接（可选）",
		"开启 sol-attn 稀疏加速（推荐）",
		"去 Drive 看成片",
		"装好后自动通过本机加密通道打开 ComfyUI（推荐）",
		"首次下载完 21.5GB 底座后，顺手存一份回 Drive",
	} {
		if idleTester.HasText(unwanted) {
			t.Fatalf("unexpected removed option %q in overlay: %q", unwanted, idleTester.Texts())
		}
	}
	if err := idleTester.Click("省点模式"); err != nil {
		t.Fatalf("click 省点模式 failed: %v", err)
	}
	if acc, _ := idleSvc.SelectedAccount(); acc.GPUStrategy != core.GPUStrategyEcoSaver {
		t.Fatalf("expected EcoSaver GPU strategy, got %q", acc.GPUStrategy)
	}
	clickHome(t, idleTester, "自定义顺序")
	if acc, _ := idleSvc.SelectedAccount(); acc.GPUStrategy != core.GPUStrategyCustom {
		t.Fatalf("expected Custom GPU strategy, got %q", acc.GPUStrategy)
	}
	if idleTester.HasText("目标显卡缺货时自动排队重试") {
		t.Fatalf("removed EnablePoliteQueue toggle should not appear in custom GPU strategy: %q", idleTester.Texts())
	}
	if idleTester.HasText("清晨错峰定时预约") {
		t.Fatalf("removed scheduled start toggle should not appear in custom GPU strategy: %q", idleTester.Texts())
	}
	clickHome(t, idleTester, "智能选卡")
	if acc, _ := idleSvc.SelectedAccount(); acc.GPUStrategy != core.GPUStrategyAutoSmart {
		t.Fatalf("expected AutoSmart GPU strategy, got %q", acc.GPUStrategy)
	}
	clickHome(t, idleTester, "高级设置 ▾")
	idleTester.Scroll(580, 380, 0, 500)
	clickHome(t, idleTester, "按分配到的显卡切换部署方案")
	idleTester.Scroll(580, 380, 0, 500)
	clickHome(t, idleTester, "+ 添加显卡指定规则")
	idleTester.Scroll(580, 380, 0, 500)
	clickHome(t, idleTester, "L4")
	clickHome(t, idleTester, "G4")
	accOv, _ := idleSvc.SelectedAccount()
	if !accOv.EnableGPUOverrides || len(accOv.GPUOverrides) != 1 || !slices.Equal(accOv.GPUOverrides[0].Accelerators, []core.AcceleratorOption{core.AccL4}) {
		t.Fatalf("missing L4 override: %+v", accOv.GPUOverrides)
	}
	if err := idleTester.Click("完成"); err != nil {
		t.Fatalf("click 完成 failed: %v", err)
	}
	if !idleTester.HasText("2轮保底 L4") {
		t.Fatalf("expected 2轮保底 L4 badge on Bento strategy card: %q", idleTester.Texts())
	}

	// 1b. 31B shortage error banner offers one-click "改用 L4 轻量版" and "开启 8h 持续守候"
	shortSvc := makeDemoService(app.SectionHome, false, true)
	shortAccID := shortSvc.Settings.SelectedAccountID
	shortAcc := shortSvc.Settings.Accounts[0]
	shortAcc.DeployRecipe = core.RecipeH3Video
	shortAcc.H3Variant = core.H3VariantOriginal
	shortSvc.Settings.Accounts[0] = shortAcc
	shortRT := shortSvc.Runtime[shortAccID]
	shortRT.LastErrorTitle = "大卡暂时无货"
	shortRT.LastErrorAction = "retry"
	shortRT.LastError = "A100/G4 当前暂无库存 (503)"
	shortRT.LastAllocHadShortage = true
	shortSvc.Runtime[shortAccID] = shortRT
	shortUI := uiapp.NewMainUI(shortSvc)
	shortUI.ForceTheme = "dark"
	shortTester := ui.NewTester(shortUI.View, 1160, 760)
	clickHome(t, shortTester, "运行详情")
	if !shortTester.HasText("改用 L4 轻量版") || !shortTester.HasText("开启 8h 持续守候") {
		t.Fatalf("missing 31B shortage fallback recovery actions: %q", shortTester.Texts())
	}

	svc := makeDemoService(app.SectionHome, false, false)
	mui := uiapp.NewMainUI(svc)
	mui.ForceTheme = "dark"
	tt := ui.NewTester(mui.View, 1160, 760)
	clickHome(t, tt, "运行详情")

	for _, want := range []string{
		"2374.8", "Personal", "G4 → A100", "2轮保底 L4", "开 ComfyUI", "后台",
		"云端电源", "GPU", "显存", "CU 余额", "画布与产出", "当前任务", "挑卡与守候", "空闲关机",
		"调整策略 ›", "点此关机", "账单 ›", "账号与运行机器 (3 账号 · 2 台运行中)",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q on running 4x2 dashboard: %q", want, tt.Texts())
		}
	}
	for _, unwanted := range []string{"算力续航", "本机通道", "更多玩法", "账号与活跃会话", "运行中的云端机器 (2)"} {
		if tt.HasText(unwanted) {
			t.Fatalf("unexpected removed element %q on running dashboard: %q", unwanted, tt.Texts())
		}
	}
	if err := tt.Click("40m"); err != nil {
		t.Fatalf("click 40m failed: %v", err)
	}
	if acc, _ := svc.SelectedAccount(); acc.IdleTimeoutMinutes != 40 {
		t.Fatalf("expected 40m after click, got idle=%d", acc.IdleTimeoutMinutes)
	}
	if err := tt.Click("点此关机"); err != nil {
		t.Fatalf("click 点此关机 failed: %v", err)
	}
	if p := svc.CurrentActionPrompt(); p == nil || p.Kind != core.PromptConfirmStop {
		t.Fatalf("expected PromptConfirmStop modal after clicking 点此关机, got %+v", p)
	}
	if !tt.HasText("放弃并立刻关机") || !tt.HasText("先打开画布保存") || !tt.HasText("继续运行") {
		t.Fatalf("missing confirm-stop risk modal buttons: %q", tt.Texts())
	}
	if err := tt.Click("继续运行"); err != nil {
		t.Fatalf("click 继续运行 failed: %v", err)
	}
	if svc.CurrentActionPrompt() != nil {
		t.Fatalf("expected PromptConfirmStop dismissed after clicking 继续运行")
	}

	if err := tt.Click("记录"); err != nil {
		t.Fatalf("click tab 记录 failed: %v", err)
	}
	for _, want := range []string{"累计消耗 CU", "看门狗止损", "算力账单", "抢卡记录", "导出 CSV"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q on history tab: %q", want, tt.Texts())
		}
	}
	for _, filterBtn := range []string{"算力账单", "抢卡记录", "近 30 天", "近 7 天", "全部"} {
		if err := tt.Click(filterBtn); err != nil {
			t.Fatalf("click history filter %q failed: %v", filterBtn, err)
		}
	}
	if err := tt.Click("账号"); err != nil {
		t.Fatalf("click tab 账号 failed: %v", err)
	}
	if tt.HasText("导入终端已登账号") {
		t.Fatalf("导入终端已登账号 must be collapsed inside + 绑定新账号 panel initially: %q", tt.Texts())
	}
	if err := tt.Click("+ 绑定新账号"); err != nil {
		t.Fatalf("click + 绑定新账号 failed: %v", err)
	}
	if !tt.HasText("导入终端已登账号") {
		t.Fatalf("expected 导入终端已登账号 inside expanded + 绑定新账号 panel: %q", tt.Texts())
	}

	if err := tt.Click("设置"); err != nil {
		t.Fatalf("click tab 设置 failed: %v", err)
	}
	if err := tt.Click("展开高级参数 ▾"); err != nil {
		t.Fatalf("click 展开高级参数 ▾ failed: %v", err)
	}
	if !tt.HasText("Drive 成片目录") || !tt.HasText("Drive 模型目录") || !tt.HasText("换机自动恢复自定义节点快照") {
		t.Fatalf("expected Drive & snapshot settings in advanced section: %q", tt.Texts())
	}
	if err := tt.Click("换机自动恢复自定义节点快照"); err != nil {
		t.Fatalf("click 换机自动恢复自定义节点快照 failed: %v", err)
	}
	if acc, ok := svc.SelectedAccount(); !ok || !acc.RestoreCustomNodesSnapshot {
		t.Fatalf("expected RestoreCustomNodesSnapshot=true after click, got %+v", acc.RestoreCustomNodesSnapshot)
	}
	for _, unwanted := range []string{
		"解除冷静等待 / 清空报错",
		"非 LLM 场景开启 GPU(<5%) + CPU(<25%) 双低载兜底关机（下载/转码防误杀）",
	} {
		if tt.HasText(unwanted) {
			t.Fatalf("unexpected removed settings control %q: %q", unwanted, tt.Texts())
		}
	}
	if !tt.HasText("远端端口") || !tt.HasText("本地通道端口") {
		t.Fatalf("expected port inputs when DriveScriptPath is non-empty: %q", tt.Texts())
	}
	if acc, ok := svc.SelectedAccount(); ok {
		acc.DriveScriptPath = ""
		svc.UpdateAccount(acc)
		tt.Frame()
	}
	if tt.HasText("远端端口") || tt.HasText("本地通道端口") {
		t.Fatalf("port inputs must hide when DriveScriptPath is empty: %q", tt.Texts())
	}

	if err := tt.Click("主页"); err != nil {
		t.Fatalf("click tab 主页 failed: %v", err)
	}

	obSvc := makeDemoService(app.SectionHome, true, false)
	obUI := uiapp.NewMainUI(obSvc)
	obUI.ForceTheme = "dark"
	obTester := ui.NewTester(obUI.View, 1160, 720)
	if !obTester.HasText("欢迎使用 Colab Tools") || !obTester.HasText("安装 Google Colab 工具") || !obTester.HasText("绑定 Google 账号") {
		t.Fatalf("missing onboarding elements: %q", obTester.Texts())
	}
	if obTester.HasText("打开 Google 授权页") || obTester.HasText("3. 30 秒快速上手") {
		t.Fatalf("only the install step should be shown: %q", obTester.Texts())
	}
	obSvc.CLIInstalled = true
	obTester.Frame()
	for _, label := range []string{"第 1 步", "打开 Google 授权页", "导入本机账号"} {
		if !obTester.HasText(label) {
			t.Fatalf("missing %q immediately after installation: %q", label, obTester.Texts())
		}
	}
	if obTester.HasText("完成绑定") || obTester.HasText("账号备注名") {
		t.Fatalf("form should follow authorization: %q", obTester.Texts())
	}
	obUI.NewAccAuthURL = "https://example.invalid"
	obTester.Frame()
	for _, label := range []string{"第 2 步", "第 3 步", "完成绑定", "复制授权链接"} {
		if !obTester.HasText(label) {
			t.Fatalf("missing %q after opening authorization: %q", label, obTester.Texts())
		}
	}

	// 4. Popover companion HUD renders cleanly (idle hides 0% cards; multi overview removes duplicate nav row and routes 启 via DeployNow)
	multiPopSvc := makeDemoService(app.SectionHome, false, false)
	labAcc := multiPopSvc.Settings.Accounts[2]
	labAcc.DeployRecipe = core.RecipeH3Video
	labAcc.H3Variant = core.H3VariantCustom
	labAcc.H3DriveOnly = false
	labAcc.H3CustomHFRepo = "bad; rm -rf /"
	multiPopSvc.Settings.Accounts[2] = labAcc
	multiPop := uiapp.NewPopoverUI(multiPopSvc)
	multiPop.OverviewMode = true
	multiPop.ForceTheme = "dark"
	multiPopTester := ui.NewTester(multiPop.View, 420, 620)
	for _, unwanted := range []string{"打开主页", "管理账号", "偏好设置"} {
		if multiPopTester.HasText(unwanted) {
			t.Fatalf("unexpected duplicate nav button %q in multi-account popover: %q", unwanted, multiPopTester.Texts())
		}
	}
	if err := multiPopTester.Click("启"); err != nil {
		t.Fatalf("click 启 on multi-account popover failed: %v", err)
	}
	if problem := multiPopSvc.ViewState().Problem; problem.AccountID != labAcc.ID || problem.Action != app.EditModel || !multiPopTester.HasText("自定义 H3 参数不完整") {
		t.Fatalf("expected DeployNow parameter explanation for the invalid account in the tray, got %+v", problem)
	}

	idlePop := uiapp.NewPopoverUI(cleanIdleSvc)
	idlePop.ForceTheme = "dark"
	idlePopTester := ui.NewTester(idlePop.View, 420, 560)
	for _, want := range []string{"Colab Tools", "已关机 · 0.00 CU/h", "一键开机", "主控制台", "记录", "设置", "退出"} {
		if !idlePopTester.HasText(want) {
			t.Fatalf("missing %q on idle popover: %q", want, idlePopTester.Texts())
		}
	}
	for _, unwanted := range []string{"SSH 隧道", "断隧道", "浏览器", "大屏", "显存", "GPU", "续命"} {
		if idlePopTester.HasText(unwanted) {
			t.Fatalf("unexpected element %q on idle popover: %q", unwanted, idlePopTester.Texts())
		}
	}

	pop := uiapp.NewPopoverUI(svc)
	pop.ForceTheme = "dark"
	popTester := ui.NewTester(pop.View, 420, 620)
	for _, want := range []string{"Colab Tools", "2374.8", "⏻ 关机止损", "显存", "GPU", "续命", "记录"} {
		if !popTester.HasText(want) {
			t.Fatalf("missing %q on running popover: %q", want, popTester.Texts())
		}
	}
	for _, unwanted := range []string{"SSH 隧道", "断隧道", "浏览器", "大屏"} {
		if popTester.HasText(unwanted) {
			t.Fatalf("unexpected removed button %q on running popover: %q", unwanted, popTester.Texts())
		}
	}
	popNoAutoSvc := makeDemoService(app.SectionHome, false, false)
	popNoAutoAcc := popNoAutoSvc.Settings.Accounts[0]
	popNoAutoAcc.AutoShutdownEnabled = false
	popNoAutoSvc.UpdateAccount(popNoAutoAcc)
	popNoAuto := uiapp.NewPopoverUI(popNoAutoSvc)
	popNoAuto.ForceTheme = "dark"
	popNoAutoTester := ui.NewTester(popNoAuto.View, 420, 620)
	if popNoAutoTester.HasText("续命") {
		t.Fatalf("续命 must be hidden when AutoShutdownEnabled=false: %q", popNoAutoTester.Texts())
	}

	// 5. Bare running L4 machine with H3 Original (31B): must show truthful "未部署", VRAM mismatch alert, "立即部署" & deploy log overlay — NEVER fake "启动中"
	bareSvc := makeDemoService(app.SectionHome, false, false)
	bareAcc := bareSvc.Settings.Accounts[0]
	bareAcc.H3Variant = core.H3VariantOriginal
	bareSvc.Settings.Accounts[0] = bareAcc
	bareRT := bareSvc.Runtime[bareAcc.ID]
	bareRT.ActiveHardware = "L4"
	bareRT.GPUName = "NVIDIA L4"
	bareRT.VRAMUsedMB = 0
	bareRT.VRAMTotalMB = 23034
	bareRT.GPUUtilPercent = 0
	bareRT.ServerHealthy = false
	bareRT.DeployRunning = false
	bareRT.DeployFailed = false
	bareRT.QueueRunning = 0
	bareRT.QueuePending = 0
	bareRT.RenderedVideoCount = 0
	bareRT.WorkloadDetail = ""
	bareRT.DeployLogTail = "=== 云端实时状态 ===\n部署进程: 未运行\n端口 :8188: 未监听"
	bareSvc.Runtime[bareAcc.ID] = bareRT

	bareUI := uiapp.NewMainUI(bareSvc)
	bareUI.ForceTheme = "dark"
	bareTester := ui.NewTester(bareUI.View, 1160, 760)
	clickHome(t, bareTester, "运行详情")
	if bareTester.HasText("启动中") {
		t.Fatalf("bare running machine must never show misleading 启动中: %q", bareTester.Texts())
	}
	if !bareTester.HasText("未部署") || !bareTester.HasText("立即部署") || !bareTester.HasText("查看日志") || !bareTester.HasText("改用轻量 GGUF") {
		t.Fatalf("missing truthful bare-machine deploy controls: %q", bareTester.Texts())
	}
	if err := bareTester.Click("改用轻量 GGUF"); err != nil {
		t.Fatalf("click 改用轻量 GGUF failed: %v", err)
	}
	if gotAcc, _ := bareSvc.SelectedAccount(); gotAcc.H3Variant != core.H3VariantFlashGGUF {
		t.Fatalf("expected switched to FlashGGUF, got %q", gotAcc.H3Variant)
	}
	bareUI.ShowDeployLog = true
	logTester := ui.NewTester(bareUI.View, 1160, 760)
	for _, want := range []string{
		"云端后台与日志", "Colab 网页", ">_ 云端终端", "Drive 目录",
		"Drive 标准目录", "端口 :8188: 未监听",
	} {
		if !logTester.HasText(want) {
			t.Fatalf("missing deploy log overlay content %q: %q", want, logTester.Texts())
		}
	}

	// 6. Persistent queue toggle in options drawer (single 8h toggle, zero 4h/12h buttons), ComfyOpening disabled feedback, and persistent queuing labels (never 7/5)
	pqSvc := makeDemoService(app.SectionHome, false, true)
	pqAcc := pqSvc.Settings.Accounts[0]
	pqAcc.AutoShutdownEnabled = false
	pqSvc.Settings.Accounts[0] = pqAcc
	pqUI := uiapp.NewMainUI(pqSvc)
	pqUI.ForceTheme = "dark"
	pqTester := ui.NewTester(pqUI.View, 1160, 760)
	clickHome(t, pqTester, "调整设置")
	clickHome(t, pqTester, "高级设置 ▾")
	pqTester.Scroll(580, 380, 0, 500)
	if !pqTester.HasText("抢不到就持续守候（低频挂机，最长 8 小时）") {
		t.Fatalf("missing persistent queue switch in options drawer: %q", pqTester.Texts())
	}
	if err := pqTester.Click("抢不到就持续守候（低频挂机，最长 8 小时）"); err != nil {
		t.Fatalf("click persistent queue switch failed: %v", err)
	}
	if gotAcc, _ := pqSvc.SelectedAccount(); !gotAcc.QueuePersistentMode || !gotAcc.AutoShutdownEnabled || gotAcc.QueuePersistentMaxHours != 8 {
		t.Fatalf("expected persistent mode + auto-shutdown + default 8h enabled, got persistent=%v autoShutdown=%v maxH=%d",
			gotAcc.QueuePersistentMode, gotAcc.AutoShutdownEnabled, gotAcc.QueuePersistentMaxHours)
	}
	for _, unwanted := range []string{"4 小时", "8 小时（推荐）", "12 小时"} {
		if pqTester.HasText(unwanted) {
			t.Fatalf("unexpected redundant persistent duration button %q: %q", unwanted, pqTester.Texts())
		}
	}
	if err := pqTester.Click("完成"); err != nil {
		t.Fatalf("click 完成 failed: %v", err)
	}
	if !pqTester.HasText("守候 8 小时") {
		t.Fatalf("expected 守候 8 小时 badge on strategy card: %q", pqTester.Texts())
	}
	clickHome(t, pqTester, "调整设置")
	if !pqTester.HasText("抢不到就持续守候") {
		t.Fatalf("enabled waiting hidden on reopen: %q", pqTester.Texts())
	}

	// Standard queue banner quick switch to persistent queue
	stdQSvc := makeDemoService(app.SectionHome, false, true)
	stdQAcc := stdQSvc.Settings.Accounts[0]
	stdQAcc.QueuePersistentMode = false
	stdQSvc.Settings.Accounts[0] = stdQAcc
	stdQRT := stdQSvc.Runtime[stdQAcc.ID]
	stdQRT.Phase = core.InstancePhase{
		Kind:           core.PhaseQueuing,
		QueueAttempt:   2,
		QueueMax:       5,
		TargetsSummary: "G4 → A100",
	}
	stdQSvc.Runtime[stdQAcc.ID] = stdQRT
	stdQUI := uiapp.NewMainUI(stdQSvc)
	stdQUI.ForceTheme = "dark"
	stdQTester := ui.NewTester(stdQUI.View, 1160, 760)
	if !stdQTester.HasText("持续守候") {
		t.Fatalf("missing quick 切持续守候 button on standard queue banner: %q", stdQTester.Texts())
	}
	if err := stdQTester.Click("持续守候"); err != nil {
		t.Fatalf("click 切持续守候 failed: %v", err)
	}
	if gotAcc, _ := stdQSvc.SelectedAccount(); !gotAcc.QueuePersistentMode {
		t.Fatalf("expected QueuePersistentMode enabled after clicking 切持续守候")
	}

	// Persistent queuing state must display 守候 / 第 7 轮 and NEVER 7/5
	perQSvc := makeDemoService(app.SectionHome, false, true)
	perQAcc := perQSvc.Settings.Accounts[0]
	perQAcc.QueuePersistentMode = true
	perQAcc.QueuePersistentMaxHours = 8
	perQSvc.Settings.Accounts[0] = perQAcc
	perQRT := perQSvc.Runtime[perQAcc.ID]
	nextTry := time.Now().Add(9*time.Minute + 25*time.Second)
	perQRT.Phase = core.InstancePhase{
		Kind:            core.PhaseQueuing,
		QueueAttempt:    7,
		QueueMax:        5,
		QueuePersistent: true,
		QueueMaxHours:   8,
		NextRetryAt:     &nextTry,
		TargetsSummary:  "G4 → A100",
	}
	perQSvc.Runtime[perQAcc.ID] = perQRT
	perQUI := uiapp.NewMainUI(perQSvc)
	perQUI.ForceTheme = "dark"
	perQTester := ui.NewTester(perQUI.View, 1160, 760)
	if !perQTester.HasText("守候") || !perQTester.HasText("第 7 轮") || !perQTester.HasText("取消等待") || !perQTester.HasText("最长 8 小时") {
		t.Fatalf("missing persistent queue labels: %q", perQTester.Texts())
	}
	if perQTester.HasText("7/5") {
		t.Fatalf("persistent queue UI must never display 7/5: %q", perQTester.Texts())
	}

	// ComfyOpening=true shows 连接中… on both MainUI and PopoverUI
	openSvc := makeDemoService(app.SectionHome, false, false)
	openAccID := openSvc.Settings.SelectedAccountID
	openRT := openSvc.Runtime[openAccID]
	openRT.ComfyOpening = true
	openSvc.Runtime[openAccID] = openRT
	openUI := uiapp.NewMainUI(openSvc)
	openUI.ForceTheme = "dark"
	openTester := ui.NewTester(openUI.View, 1160, 760)
	if !openTester.HasText("连接中…") {
		t.Fatalf("expected 连接中… on MainUI when ComfyOpening=true: %q", openTester.Texts())
	}

	offSvc := makeDemoService(app.SectionHome, false, true)
	offAccID := offSvc.Settings.SelectedAccountID
	offRT := offSvc.Runtime[offAccID]
	offRT.LastUnexpectedStopMsg = "与 L4 失去连接，未能确认关机结果。"
	offSvc.Runtime[offAccID] = offRT
	offUI := uiapp.NewMainUI(offSvc)
	offUI.ForceTheme = "dark"
	offTester := ui.NewTester(offUI.View, 1160, 820)
	if !offTester.HasText("上次连接意外中断") || !offTester.HasText("打开 Colab 网页") || offTester.HasText("自动回收") || offTester.HasText("启动 ComfyUI") {
		t.Fatalf("unexpected stop must offer verification: %q", offTester.Texts())
	}
	clickHome(t, offTester, "运行详情")
	if !offTester.HasText("上次连接意外中断") || !offTester.HasText("打开 Colab 网页") || offTester.HasText("自动回收") {
		t.Fatalf("missing notice in details: %q", offTester.Texts())
	}
	if offTester.HasText("待机就绪") || offTester.HasText("已配齐") {
		t.Fatalf("offline dashboard must not show misleading 待机就绪/已配齐 labels: %q", offTester.Texts())
	}

	runHeroSvc := makeDemoService(app.SectionHome, false, false)
	runHeroUI := uiapp.NewMainUI(runHeroSvc)
	runHeroUI.ForceTheme = "dark"
	runHeroTester := ui.NewTester(runHeroUI.View, 1160, 820)
	clickHome(t, runHeroTester, "运行详情")
	if !runHeroTester.HasText("已开机") || !runHeroTester.HasText("01:18:00") || !runHeroTester.HasText("剩 22h 42m") || !runHeroTester.HasText("已用 45.8 GB · 内存 18/84G") {
		t.Fatalf("missing running power hero / VRAM card stopwatch/RAM/available-time elements: %q", runHeroTester.Texts())
	}
	openPop := uiapp.NewPopoverUI(openSvc)
	openPop.ForceTheme = "dark"
	openPopTester := ui.NewTester(openPop.View, 420, 620)
	if !openPopTester.HasText("连接中…") {
		t.Fatalf("expected 连接中… on PopoverUI when ComfyOpening=true: %q", openPopTester.Texts())
	}

	// 7. Action prompt modal overlay (PromptDriveAuth): title, message, open_url & primary resolve callbacks
	promptSvc := workstationScene(t, "preparing")
	var openedURL string
	promptSvc.URLOpener = func(u string) {
		openedURL = u
	}
	promptSvc.PresentActionPrompt(&core.UserActionPrompt{
		ID:             "drive-auth-test",
		Kind:           core.PromptDriveAuth,
		AccountID:      promptSvc.Settings.SelectedAccountID,
		Title:          "请在浏览器允许访问 Google Drive",
		Message:        "账号：Personal（personal@example.com）\n授权页打开后 90 秒内未确认，将改用临时盘。关机前请下载成片。\n第 1 步：切到自动打开的浏览器。\n第 2 步：核对账号，点击「允许」。\n第 3 步：回到这里点击「我已允许」。",
		URL:            "https://accounts.google.com/o/oauth2/auth?mock=1",
		PrimaryLabel:   "我已允许",
		SecondaryLabel: "改用临时盘",
	})
	promptUI := uiapp.NewMainUI(promptSvc)
	promptUI.ForceTheme = "dark"
	promptTester := ui.NewTester(promptUI.View, 980, 660)
	for _, want := range []string{
		"请在浏览器允许访问 Google Drive",
		"90 秒内未确认，将改用临时盘",
		"第 1 步：切到自动打开的浏览器。",
		"第 2 步：核对账号，点击「允许」。",
		"第 3 步：回到这里点击「我已允许」。",
		"浏览器没弹出？点此重新打开授权页",
		"我已允许",
		"改用临时盘",
	} {
		if !promptTester.HasText(want) {
			t.Fatalf("missing action prompt modal text %q: %q", want, promptTester.Texts())
		}
	}
	if err := promptTester.Click("浏览器没弹出？点此重新打开授权页"); err != nil {
		t.Fatalf("click reopen url failed: %v", err)
	}
	if openedURL != "https://accounts.google.com/o/oauth2/auth?mock=1" || promptSvc.CurrentActionPrompt() == nil {
		t.Fatalf("expected open_url callback without closing prompt, got url=%q prompt=%v", openedURL, promptSvc.CurrentActionPrompt())
	}
	if out := os.Getenv("COLABTOOLS_WORKSTATION_DIR"); out != "" {
		renderPNG(t, promptUI.View, 980, 660, filepath.Join(out, "drive-permission.png"))
	}
	if err := promptTester.Click("我已允许"); err != nil {
		t.Fatalf("click primary button failed: %v", err)
	}
	if promptSvc.CurrentActionPrompt() != nil {
		t.Fatalf("expected action prompt cleared after clicking primary button")
	}
}

// TestExportOfficialShowcasePreviews exports all Retina @2x previews when COLABTOOLS_EXPORT_DIR is set.
func TestExportOfficialShowcasePreviews(t *testing.T) {
	outDir := os.Getenv("COLABTOOLS_EXPORT_DIR")
	if outDir == "" {
		t.Skip("set COLABTOOLS_EXPORT_DIR to export official @2x screenshots")
	}

	runSvc := workstationScene(t, "rendering")
	runUI := uiapp.NewMainUI(runSvc)
	runUI.PreviewMode = true
	runUI.ForceTheme = "dark"
	renderPNG(t, runUI.View, 1160, 760, filepath.Join(outDir, "preview-main-status.png"))

	idleSvc := makeDemoService(app.SectionHome, false, true)
	idleUI := uiapp.NewMainUI(idleSvc)
	idleUI.PreviewMode = true
	idleUI.ForceTheme = "dark"
	renderPNG(t, idleUI.View, 1160, 760, filepath.Join(outDir, "preview-deploy-h3.png"))

	idleUI.ShowHomeOptions = true
	renderPNG(t, idleUI.View, 1160, 760, filepath.Join(outDir, "preview-settings-queue.png"))

	obSvc := makeDemoService(app.SectionHome, true, false)
	obUI := uiapp.NewMainUI(obSvc)
	obUI.PreviewMode = true
	obUI.ForceTheme = "dark"
	renderPNG(t, obUI.View, 1160, 720, filepath.Join(outDir, "preview-onboarding.png"))
	obSvc.EnvReport.RecommendedMethod = doctor.MethodWSLRequired
	renderPNG(t, obUI.View, 1160, 720, filepath.Join(outDir, "preview-windows-onboarding.png"))
	obSvc.CLIInstalled = true
	renderPNG(t, obUI.View, 980, 660, filepath.Join(outDir, "preview-account.png"))
	obUI.NewAccAuthURL = "https://example.invalid"
	renderPNG(t, obUI.View, 980, 660, filepath.Join(outDir, "preview-account-code.png"))

	// 5. Popover single-account HUD
	singleSvc := makeDemoService(app.SectionHome, false, false)
	singleSvc.Settings.Accounts = singleSvc.Settings.Accounts[:1]
	popSingle := uiapp.NewPopoverUI(singleSvc)
	popSingle.ForceTheme = "dark"
	renderPNG(t, popSingle.View, 420, 560, filepath.Join(outDir, "preview-dashboard.png"))

	if extraDir := os.Getenv("EXPORT_UI_V2_EXTRA_DIR"); extraDir != "" {
		runLight := uiapp.NewMainUI(runSvc)
		runLight.PreviewMode = true
		runLight.ForceTheme = "light"
		renderPNG(t, runLight.View, 1160, 760, filepath.Join(extraDir, "preview-light-1160x760.png"))

		runMin := uiapp.NewMainUI(runSvc)
		runMin.PreviewMode = true
		runMin.ForceTheme = "dark"
		renderPNG(t, runMin.View, 980, 660, filepath.Join(extraDir, "preview-min-980x660.png"))
	}
}

func TestConcurrentBackgroundMutationsAndUIRenderNoRace(t *testing.T) {
	svc := makeDemoService(app.SectionHome, false, false)
	defer svc.Shutdown()
	m := uiapp.NewMainUI(svc)
	m.PreviewMode = true
	p := uiapp.NewPopoverUI(svc)

	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		step := 1
		for {
			select {
			case <-stop:
				return
			default:
				svc.ShowToast("并发状态更新测试")
				svc.SetShowingOnboarding(step%2 == 0)
				svc.SetOnboardingStep((step % 2) + 1)
				svc.SetSection(app.MainSection(step % 4))
				svc.UpdateSettings(func(s *core.AppSettings) {
					if step%2 == 0 {
						s.ThemePreference = "dark"
					} else {
						s.ThemePreference = "light"
					}
				})
				step++
			}
		}
	}()

	for i := 0; i < 8; i++ {
		if img := ui.Render(m.View, 1160, 760, 1); img == nil {
			t.Fatal("expected non-nil MainUI render under concurrent mutations")
		}
		if img := ui.Render(p.View, 420, 560, 1); img == nil {
			t.Fatal("expected non-nil PopoverUI render under concurrent mutations")
		}
	}
	close(stop)
	<-done
}

func TestV0320PopoverScrollOnboardingAndMinHeightOverlays(t *testing.T) {
	// 1. Popover empty state & multi-account scroll with queuing state
	emptySvc := app.NewService(true)
	defer emptySvc.Shutdown()
	emptySvc.Settings.Accounts = nil
	pEmpty := uiapp.NewPopoverUI(emptySvc)
	pEmpty.ForceTheme = "dark"
	if img := ui.Render(pEmpty.View, 420, 620, 1); img == nil {
		t.Fatal("expected non-nil empty PopoverUI render")
	}

	multiSvc := makeDemoService(app.SectionHome, false, false)
	defer multiSvc.Shutdown()
	for i := 0; i < 4; i++ {
		extra := core.NewDefaultAccountProfile("Extra", "extra@example.com", core.TierColabPro, core.AuthSystemDefaultOAuth2)
		multiSvc.Settings.Accounts = append(multiSvc.Settings.Accounts, extra)
		rt := core.NewAccountRuntimeState()
		if i == 0 {
			rt.Phase = core.InstancePhase{Kind: core.PhaseQueuing, QueueAttempt: 2, QueueMax: 5}
		}
		multiSvc.Runtime[extra.ID] = rt
	}
	pMulti := uiapp.NewPopoverUI(multiSvc)
	pMulti.OverviewMode = true
	pMulti.ForceTheme = "dark"
	popMultiImg := ui.Render(pMulti.View, 420, 620, 1)
	if popMultiImg == nil {
		t.Fatal("expected non-nil scrollable multi-account PopoverUI render")
	}

	// 2. MainUI at minimum window dimensions (980x660) with overlays, temp-disk alert, and all new prompts
	minSvc := makeDemoService(app.SectionHome, false, false)
	defer minSvc.Shutdown()
	accID := minSvc.Settings.SelectedAccountID
	rt := minSvc.Runtime[accID]
	rt.DriveMountedKnown = true
	rt.DriveActuallyMounted = false
	rt.RenderedVideoCount = 2
	minSvc.Runtime[accID] = rt

	m := uiapp.NewMainUI(minSvc)
	m.ForceTheme = "dark"
	tempAlertImg := ui.Render(m.View, 980, 660, 1)
	if tempAlertImg == nil {
		t.Fatal("expected non-nil MainUI render with temp-disk alert at 980x660")
	}
	m.ShowHomeOptions = true
	homeOptImg := ui.Render(m.View, 980, 660, 1)
	if homeOptImg == nil {
		t.Fatal("expected non-nil MainUI render with HomeOptions overlay at 980x660")
	}
	m.ShowHomeOptions = false
	m.ShowDeployLog = true
	deployLogImg := ui.Render(m.View, 980, 660, 1)
	if deployLogImg == nil {
		t.Fatal("expected non-nil MainUI render with DeployLog overlay at 980x660")
	}
	m.ShowDeployLog = false

	for _, kind := range []core.ActionPromptKind{
		core.PromptConfirmStopAll,
		core.PromptConfirmRemoveAccount,
		core.PromptConfirmQuit,
		core.PromptTempOutputGuard,
		core.PromptComfyHelp,
	} {
		minSvc.PresentActionPrompt(&core.UserActionPrompt{
			ID:             string(kind),
			Kind:           kind,
			AccountID:      accID,
			Title:          "Test " + string(kind),
			Message:        "Test message body for " + string(kind),
			URL:            "https://colab.research.google.com/",
			PrimaryLabel:   "确认",
			SecondaryLabel: "备选",
			CancelLabel:    "取消",
		})
		if img := ui.Render(m.View, 980, 660, 1); img == nil {
			t.Fatalf("expected non-nil MainUI render for prompt %s at 980x660", kind)
		}
	}
}

func TestV0323RunningMachinesCardAndWebStopGuideModal(t *testing.T) {
	svc := makeDemoService(app.SectionHome, false, false)
	// Keep single account with both managed A100 and external web-opened T4 running concurrently
	acc := svc.Settings.Accounts[0]
	acc.Email = "demo-user@example.com"
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID

	rt := svc.Runtime[acc.ID]
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveHardware = "A100"
	rt.ActiveEndpoint = "ep-managed-a100"
	rt.GPUName = "NVIDIA A100-SXM4-80GB"
	rt.VRAMUsedMB = 46899
	rt.VRAMTotalMB = 81920
	rt.CURatePerHour = 13.87
	rt.Sessions = []core.ColabSessionItem{
		{Name: acc.SessionName, Endpoint: "ep-managed-a100", Hardware: "A100", Shape: "High-RAM", Variant: "GPU"},
		{Name: "?", Endpoint: "ep-web-t4", Hardware: "T4", Shape: "High-RAM", Variant: "GPU", IsOrphan: true},
	}
	svc.Runtime[acc.ID] = rt

	var openedURL string
	svc.URLOpener = func(u string) { openedURL = u }

	m := uiapp.NewMainUI(svc)
	m.PreviewMode = true
	m.ForceTheme = "dark"

	tester := ui.NewTester(m.View, 1160, 880)
	clickHome(t, tester, "运行详情")
	for _, want := range []string{
		"运行中的云端机器 (2)",
		"总扣点 13.87 CU/h",
		"H3 Flash 极速版",
		"需去网页关",
		"A100 · High-RAM",
		"T4 · High-RAM",
		"运行中 · 读不到显存",
		"关机 ↗",
	} {
		if !tester.HasText(want) {
			t.Fatalf("missing %q in running machines card: %q", want, tester.Texts())
		}
	}

	// Verify duplicate-bound account with same email deduplicates endpoints & burn rate cleanly in unified multi-account table
	dupAcc := acc
	dupAcc.ID = "dup-same-email"
	svc.Settings.Accounts = append(svc.Settings.Accounts, dupAcc)
	svc.Runtime[dupAcc.ID] = rt
	dupTester := ui.NewTester(m.View, 980, 960)
	if !dupTester.HasText("账号与运行机器 (2 账号 · 2 台运行中)") || !dupTester.HasText("总扣点 13.87 CU/h") || !dupTester.HasText("需去网页关") {
		t.Fatalf("expected duplicate email account deduplicated to 2 machines & 13.87 CU/h in unified table, got %q", dupTester.Texts())
	}
	svc.Settings.Accounts = []core.AccountProfile{acc}

	// Clicking "关机 ↗" at minimum width 980 must open the 3-step manual stop guidance modal
	minTester := ui.NewTester(m.View, 980, 860)
	if err := minTester.Click("关机 ↗"); err != nil {
		t.Fatalf("click web machine stop button at 980px failed: %v", err)
	}
	p := svc.CurrentActionPrompt()
	if p == nil || p.Kind != core.PromptWebStopGuide {
		t.Fatalf("expected PromptWebStopGuide after clicking 关机 ↗, got %+v", p)
	}

	modalTester := ui.NewTester(m.View, 980, 660)
	for _, want := range []string{
		"这台 T4 需到 Colab 网页手动关闭",
		"第 1 步：",
		"第 2 步：",
		"第 3 步：",
		"打开 Colab 网页 ↗",
		"我知道了",
	} {
		if !modalTester.HasText(want) {
			t.Fatalf("missing %q in web stop guide modal: %q", want, modalTester.Texts())
		}
	}
	if err := modalTester.Click("打开 Colab 网页 ↗"); err != nil {
		t.Fatalf("click open colab web button failed: %v", err)
	}
	if svc.CurrentActionPrompt() != nil || openedURL != "https://colab.research.google.com/?authuser=demo-user%40example.com" {
		t.Fatalf("expected prompt dismissed and Colab web home opened, prompt=%+v url=%q", svc.CurrentActionPrompt(), openedURL)
	}
}

func TestV0325PendingBalancePrelaunchOverviewNoForcedTierAndSessionOutputActions(t *testing.T) {
	// 1. First-time pending balance must NOT show misleading "0.0 CU" or "当前未扣点"
	svc := app.NewService(true)
	defer svc.Shutdown()
	acc := core.NewDefaultAccountProfile("FreshAIPro", "fresh@example.com", core.TierAIPro, core.AuthIsolatedVaultADC)
	acc.EligibleAccelerators = []core.AcceleratorOption{core.AccA100, core.AccL4, core.AccT4}
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID
	svc.Runtime[acc.ID] = core.NewAccountRuntimeState() // LastUsageFetchAt == nil

	m := uiapp.NewMainUI(svc)
	m.PreviewMode = true
	m.ForceTheme = "dark"
	tPending := ui.NewTester(m.View, 1160, 820)
	if !tPending.HasText("余额读取中…") || tPending.HasText("余额 0.0 CU") {
		t.Fatalf("expected loading state before first usage fetch, got %q", tPending.Texts())
	}
	if tPending.HasText("0.00 CU/h · 未扣点") {
		t.Fatalf("must NOT show 未扣点 before first usage fetch: %q", tPending.Texts())
	}
	if !tPending.HasText("A100 → L4") || !tPending.HasText("CU/h") || !tPending.HasText("计划保存到 Google Drive") {
		t.Fatalf("expected prelaunch GPU strategy, CU/h rate & Drive destination on home, got %q", tPending.Texts())
	}

	// 2. OAuth binding panel must NOT force choosing among 6 subscription tier buttons
	svc.SetSection(app.SectionAccounts)
	m.ShowAddAccPanel = true
	tAcc := ui.NewTester(m.View, 1160, 820)
	for _, unwanted := range []string{"AI Ultra", "Pro+", "PAYG", "Free"} {
		if tAcc.HasText(unwanted) {
			t.Fatalf("OAuth binder should remove forced tier button %q, got %q", unwanted, tAcc.Texts())
		}
	}
	if !tAcc.HasText("自动识别点数和可用显卡") || !tAcc.HasText("可用显卡：A100 / L4 / T4") {
		t.Fatalf("expected auto-detect copy and eligible GPUs in accounts page, got %q", tAcc.Texts())
	}

	// 3. Running video session with Drive disabled + new output: red temp badge, Preview & Download buttons, and mode-switch modal
	svc.SetSection(app.SectionHome)
	acc.UseGoogleDrive = false
	svc.Settings.Accounts = []core.AccountProfile{acc}
	now := time.Now()
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-run-1"
	rt.ActiveHardware = "L4"
	rt.ServerHealthy = true
	rt.CUBalance = 200.0
	rt.CURatePerHour = 2.33
	rt.LastUsageFetchAt = &now
	rt.SessionLocked = true
	rt.SessionRecipe = core.RecipeH3Video
	rt.SessionH3Variant = core.H3VariantFlash
	rt.SessionWorkloadKind = core.WorkloadVideo
	rt.SessionEnableLLM = false
	rt.SessionIdleTimeoutMin = 10
	rt.SessionIsVideoComfy = true
	rt.EffectiveOutputDir = "/content/output"
	rt.SessionNewVideoCount = 1
	rt.SessionOutputs = []core.SessionVideoOutput{{Filename: "first_clip.mp4", Type: "output", SavedToDrive: false}}
	svc.Runtime[acc.ID] = rt

	tRun := ui.NewTester(m.View, 1160, 820)
	for _, want := range []string{"临时盘有 1 条成片", "临时盘 · first_clip.mp4", "预览最新成片", "全部下载"} {
		if !tRun.HasText(want) {
			t.Fatalf("missing %q in workstation: %q", want, tRun.Texts())
		}
	}
	clickHome(t, tRun, "运行详情")
	for _, want := range []string{"临时盘·1条(关机清)", "临时盘 · first_clip.mp4", "预览", "下载"} {
		if !tRun.HasText(want) {
			t.Fatalf("missing %q on running video output card: %q", want, tRun.Texts())
		}
	}
	// Opening Card 3 popover and clicking 大模型代理 while running video opens mode-switch prompt instead of clobbering Card 4
	if err := tRun.Click("切换任务方案"); err != nil {
		t.Fatalf("open task picker while running video failed: %v", err)
	}
	if err := tRun.Click("大模型代理"); err != nil {
		t.Fatalf("click 大模型代理 failed: %v", err)
	}
	if p := svc.CurrentActionPrompt(); p == nil || p.Kind != core.PromptSwitchModeWhileRunning {
		t.Fatalf("expected PromptSwitchModeWhileRunning modal, got %+v", p)
	}
	tModal := ui.NewTester(m.View, 980, 660)
	if !tModal.HasText("只改下次开机") || !tModal.HasText("立刻重装切过去") {
		t.Fatalf("missing mode-switch modal options: %q", tModal.Texts())
	}
}

func TestLLMModelConfigSelectorUI(t *testing.T) {
	svc := makeDemoService(app.SectionHome, false, true)
	defer svc.Shutdown()
	acc, _ := svc.SelectedAccount()
	acc.DeployRecipe = core.RecipeLLMProxy
	acc.EnableLLMModule = true
	acc.WorkloadKind = core.WorkloadLLM
	svc.UpdateAccount(acc)

	m := uiapp.NewMainUI(svc)
	m.PreviewMode = true
	m.ForceTheme = "dark"

	tHome := ui.NewTester(m.View, 1160, 960)
	clickHome(t, tHome, "模型参数")
	if !m.ShowTaskConfig || m.ShowHomeOptions {
		t.Fatalf("expected ShowTaskConfig=true and ShowHomeOptions=false, got task=%v homeOpt=%v", m.ShowTaskConfig, m.ShowHomeOptions)
	}
	tt := ui.NewTester(m.View, 1160, 960)
	for _, want := range []string{"大模型代理配置", "大模型代理模型配置", "Qwen2.5-Coder 14B", "Qwen2.5-Coder 32B", "Qwen3 32B", "自定义 HF 仓库"} {
		if !tt.HasText(want) {
			t.Fatalf("expected LLM model selector text %q in task config overlay, got %q", want, tt.Texts())
		}
	}
	for _, unwanted := range []string{"自定义顺序", "按分配到的显卡切换部署方案", "将成片保存到 Google Drive"} {
		if tt.HasText(unwanted) {
			t.Fatalf("task config overlay must not mix GPU strategy text %q, got %q", unwanted, tt.Texts())
		}
	}
	if err := tt.Click("Qwen2.5-Coder 32B"); err != nil {
		t.Fatalf("click Qwen2.5-Coder 32B failed: %v", err)
	}
	got, _ := svc.SelectedAccount()
	if got.LLMPreset != core.LLMPresetCoder32B {
		t.Fatalf("expected LLMPreset=%q after click, got %q", core.LLMPresetCoder32B, got.LLMPreset)
	}
}

func TestCustomH3TaskConfigAndGPUStrategyOverlaysAreSeparated(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	svc := makeDemoService(app.SectionHome, false, true)
	defer svc.Shutdown()
	acc, _ := svc.SelectedAccount()
	acc.DeployRecipe = core.RecipeH3Video
	acc.H3Variant = core.H3VariantCustom
	acc.EnableLLMModule = false
	svc.UpdateAccount(acc)

	m := uiapp.NewMainUI(svc)
	m.PreviewMode = true
	m.ForceTheme = "dark"

	tt := ui.NewTester(m.View, 1160, 860)
	clickHome(t, tt, "模型参数")
	if !tt.HasText("自定义 H3 参数") || !tt.HasText("自定义 H3 模型来源") {
		t.Fatalf("expected Custom H3 task config modal, got %q", tt.Texts())
	}
	if tt.HasText("自定义顺序") || tt.HasText("按分配到的显卡切换部署方案") {
		t.Fatalf("Custom H3 task config modal must not contain GPU strategy controls: %q", tt.Texts())
	}
	if dir := os.Getenv("EXPORT_UI_CHECK_DIR"); dir != "" {
		renderPNG(t, m.View, 1160, 760, filepath.Join(dir, "03-custom-h3-task-config.png"))
	}

	clickHome(t, tt, "完成")
	tt2 := ui.NewTester(m.View, 1160, 860)
	clickHome(t, tt2, "调整设置")
	if !tt2.HasText("自定义顺序") || !tt2.HasText("省点模式") {
		t.Fatalf("expected GPU strategy modal, got %q", tt2.Texts())
	}
	if tt2.HasText("自定义 H3 模型来源") {
		t.Fatalf("GPU strategy modal must not contain Custom H3 task parameters: %q", tt2.Texts())
	}
	if dir := os.Getenv("EXPORT_UI_CHECK_DIR"); dir != "" {
		renderPNG(t, m.View, 1160, 760, filepath.Join(dir, "04-gpu-strategy-modal.png"))
	}
}

func TestGPUOverrideRulesEditorUI(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	svc := makeDemoService(app.SectionHome, false, true)
	defer svc.Shutdown()
	m := uiapp.NewMainUI(svc)
	m.ForceTheme = "dark"
	tt := ui.NewTester(m.View, 980, 660)
	clickHome(t, tt, "调整设置")
	clickHome(t, tt, "高级设置 ▾")
	tt.Scroll(490, 330, 0, 500)
	clickHome(t, tt, "按分配到的显卡切换部署方案")
	tt.Scroll(490, 330, 0, 500)
	clickHome(t, tt, "+ 添加显卡指定规则")
	got, _ := svc.SelectedAccount()
	if !got.EnableGPUOverrides || len(got.GPUOverrides) != 1 {
		t.Fatalf("expected EnableGPUOverrides=true and 1 rule, got enabled=%v rules=%+v", got.EnableGPUOverrides, got.GPUOverrides)
	}
	tt.Scroll(490, 330, 0, -500)
	clickHome(t, tt, "收起高级设置 ▴")
	if tt.HasText("规则 #1") {
		t.Fatalf("rule still visible after collapse: %q", tt.Texts())
	}
	clickHome(t, tt, "完成")
	clickHome(t, tt, "调整设置")
	if !tt.HasText("规则 #1") {
		t.Fatalf("enabled rule hidden on reopen: %q", tt.Texts())
	}
}

func TestUpdateBannerAndSettingsUpdateCardUI(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": "v9.9.9",
			"name":     "Colab Tools v9.9.9",
			"body":     "- 新增无痛后台自动更新与热重启隧道交接",
			"html_url": "https://github.com/LJMStark/Colab-Tools/releases/tag/v9.9.9",
			"assets": []map[string]any{
				{
					"name":                 "Colab-Tools-v9.9.9-macOS-arm64.zip",
					"browser_download_url": "https://example.invalid/v9.9.9-arm64.zip",
					"digest":               "sha256:" + strings.Repeat("a", 64),
					"size":                 9_600_000,
				},
				{
					"name":                 "Colab-Tools-v9.9.9-macOS-x86_64.zip",
					"browser_download_url": "https://example.invalid/v9.9.9-x86_64.zip",
					"digest":               "sha256:" + strings.Repeat("a", 64),
					"size":                 9_600_000,
				},
			},
		})
	}))
	defer srv.Close()

	svc := makeDemoService(app.SectionHome, false, true)
	defer svc.Shutdown()
	svc.UpdateClient = &updater.Client{
		LatestReleaseURL: srv.URL,
		HTTPClient:       srv.Client(),
		Platform:         "darwin",
		Arch:             "arm64",
	}
	svc.UpdateInstaller = func(_ context.Context, _ updater.ReleaseInfo, onProg func(int64, int64)) error {
		onProg(100, 100)
		return nil
	}

	m := uiapp.NewMainUI(svc)
	m.PreviewMode = true
	m.ForceTheme = "dark"

	// 1. Idle state: top-right shows clean version pill "vX.Y.Z" (no duplicate power status)
	tIdle := ui.NewTester(m.View, 1160, 860)
	if !tIdle.HasText("v" + app.AppVersion) {
		t.Fatalf("expected top-right version pill %q on home, got %q", "v"+app.AppVersion, tIdle.Texts())
	}
	if dir := os.Getenv("EXPORT_UI_CHECK_DIR"); dir != "" {
		renderPNG(t, m.View, 1160, 760, filepath.Join(dir, "01-home-idle-version-pill.png"))
	}

	// 2. Background check stages v9.9.9 silently -> top-right flips to "重启以安装更新" with no bulky banner
	svc.CheckForUpdates(false)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if svc.ViewState().UpdateReady {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !svc.ViewState().UpdateReady {
		t.Fatalf("expected UpdateReady=true after background stage, got %+v", svc.ViewState())
	}
	tHome := ui.NewTester(m.View, 1160, 860)
	if !tHome.HasText("重启以安装更新") {
		t.Fatalf("expected top-right restart-to-update pill on home, got %q", tHome.Texts())
	}
	if tHome.HasText("立即下载并重启升级") || tHome.HasText("发现新版本 v9.9.9") {
		t.Fatalf("expected bulky home update banner removed, got %q", tHome.Texts())
	}
	if dir := os.Getenv("EXPORT_UI_CHECK_DIR"); dir != "" {
		renderPNG(t, m.View, 1160, 760, filepath.Join(dir, "02-home-update-ready-pill.png"))
	}

	// 3. Settings page displays Application Update card with ready status + skip & restart buttons
	svc.SetSection(app.SectionSettings)
	tSet := ui.NewTester(m.View, 1160, 1100)
	label := "自动检查并在后台准备更新"
	if runtime.GOOS == "windows" {
		label = "自动检查更新"
	}
	for _, want := range []string{"应用更新", label, "立即检查更新", "v9.9.9 已下载并验签就绪", "重启以安装更新", "跳过此版本"} {
		if !tSet.HasText(want) {
			t.Fatalf("expected settings update card text %q, got %q", want, tSet.Texts())
		}
	}

	// 4. Clicking "跳过此版本" in Settings clears ready update and restores version pill on Home
	if err := tSet.Click("跳过此版本"); err != nil {
		t.Fatalf("click skip update in Settings failed: %v", err)
	}
	if vs := svc.ViewState(); vs.AvailableUpdate != nil || vs.UpdateReady || vs.SkippedUpdateVersion != "9.9.9" {
		t.Fatalf("expected skipped v9.9.9 cleared, got avail=%+v ready=%v skipped=%q", vs.AvailableUpdate, vs.UpdateReady, vs.SkippedUpdateVersion)
	}
	svc.SetSection(app.SectionHome)
	tHomeAfterSkip := ui.NewTester(m.View, 1160, 860)
	if !tHomeAfterSkip.HasText("v" + app.AppVersion) {
		t.Fatalf("expected top-right pill restored to version %q after skip, got %q", "v"+app.AppVersion, tHomeAfterSkip.Texts())
	}

	// 5. Both upgrade action prompts render cleanly at minimum window size 980x660
	for _, kind := range []core.ActionPromptKind{core.PromptConfirmUpgrade, core.PromptUpdateManualGuide} {
		svc.PresentActionPrompt(&core.UserActionPrompt{
			ID:           string(kind),
			Kind:         kind,
			Title:        "升级测试 " + string(kind),
			Message:      "升级弹窗渲染检查",
			URL:          "https://github.com/LJMStark/Colab-Tools/releases/latest",
			PrimaryLabel: "确认",
			CancelLabel:  "取消",
		})
		if img := ui.Render(m.View, 980, 660, 1); img == nil {
			t.Fatalf("expected non-nil render for prompt %s", kind)
		}
	}
}

func TestStatusBannerActions(t *testing.T) {
	svc := makeDemoService(app.SectionHome, false, true)
	defer svc.Shutdown()
	acc, _ := svc.SelectedAccount()
	m := uiapp.NewMainUI(svc)
	m.ForceTheme = "dark"
	for _, action := range []string{"refresh", "", "open_colab_web"} {
		rt := core.NewAccountRuntimeState()
		rt.LastErrorAction, rt.LastErrorRaw = action, "colab sessions technical detail"
		rt.LastErrorTitle, rt.LastError = "账号状态暂未更新", "已保留上次状态。刷新不会开机或关机。"
		if action == "open_colab_web" {
			rt.Phase.Kind = core.PhaseRunning
		}
		svc.Runtime[acc.ID] = rt
		tt := ui.NewTester(m.View, 980, 660)
		if !tt.HasText(rt.LastErrorTitle) || tt.HasText("重试开机") || strings.Contains(strings.Join(tt.Texts(), " "), "technical detail") {
			t.Errorf("misleading actions for %q: %v", action, tt.Texts())
		}
		if action == "refresh" {
			if !tt.HasText("刷新状态") || tt.HasText("点击开机") || tt.HasText("已关机") {
				t.Error("missing refresh action")
			}
			if dir := os.Getenv("COLABTOOLS_TASKPICKER_PREVIEW_DIR"); dir != "" {
				renderPNG(t, m.View, 980, 660, filepath.Join(dir, "refresh.png"))
			}
		}
	}
}

func TestTaskPickerPopoverRenderAndSelection(t *testing.T) {
	svc := makeDemoService(app.SectionHome, false, false)
	defer svc.Shutdown()

	m := uiapp.NewMainUI(svc)
	m.ForceTheme = "dark"
	tt := ui.NewTester(m.View, 1160, 760)
	clickHome(t, tt, "运行详情")
	clickHome(t, tt, "切换任务方案")
	for _, want := range []string{"视频创作（ComfyUI）", "大模型与编程代理", "其他", "H3 Flash 极速版", "H3 原版 (31B)", "轻量 GGUF", "自定义 H3", "通用 ComfyUI", "Qwen4 35B 无审查", "大模型代理", "纯开机"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in open task picker popover: %q", want, tt.Texts())
		}
	}
	if dir := os.Getenv("COLABTOOLS_TASKPICKER_PREVIEW_DIR"); dir != "" {
		if img := ui.Render(m.View, 1160, 760, 2); img != nil {
			if f, err := os.Create(filepath.Join(dir, "task-picker-open.png")); err == nil {
				_ = png.Encode(f, img)
				_ = f.Close()
			}
		}
	}
	// Verify popover also renders cleanly at minimum window size 980x660
	if img := ui.Render(m.View, 980, 660, 1); img == nil {
		t.Fatal("expected non-nil render with task picker open at 980x660")
	}

	// One-click Qwen4 35B Uncensored selection on idle account auto-configures preset & CC Switch sync
	idleSvc := makeDemoService(app.SectionHome, false, true)
	defer idleSvc.Shutdown()
	idleUI := uiapp.NewMainUI(idleSvc)
	idleUI.ForceTheme = "dark"
	tIdle := ui.NewTester(idleUI.View, 1160, 760)
	clickHome(t, tIdle, "更换方案 ▾")
	if err := tIdle.Click("Qwen4 35B 无审查"); err != nil {
		t.Fatalf("click Qwen4 35B 无审查 in task picker failed: %v", err)
	}
	updatedAcc, _ := idleSvc.SelectedAccount()
	if updatedAcc.DeployRecipe != core.RecipeLLMProxy || updatedAcc.LLMPreset != core.LLMPresetQwen4Uncensored || !updatedAcc.AutoSyncCCSwitch {
		t.Fatalf("expected one-click Qwen4 Uncensored + AutoSyncCCSwitch=true, got recipe=%s preset=%s cc=%v",
			updatedAcc.DeployRecipe, updatedAcc.LLMPreset, updatedAcc.AutoSyncCCSwitch)
	}
	home := ui.NewTester(idleUI.View, 980, 660)
	if !home.HasText("开机并部署") || !home.HasText("自动同步到 CC Switch") {
		t.Fatalf("missing deployment controls: %v", home.Texts())
	}
	if dir := os.Getenv("COLABTOOLS_TASKPICKER_PREVIEW_DIR"); dir != "" {
		renderPNG(t, idleUI.View, 980, 660, filepath.Join(dir, "qwen4.png"))
	}
}
