package uiapp

import (
	"strings"
	"testing"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/core"
)

func TestHomeUsesCurrentSessionAndObservedProgress(t *testing.T) {
	now := time.Now()
	acc := core.NewDefaultAccountProfile("Studio", "", core.TierAIUltra, core.AuthIsolatedVaultADC)
	acc.DeployRecipe, acc.EnableLLMModule = core.RecipeLLMProxy, true
	rt := core.NewAccountRuntimeState()
	rt.Phase.Kind = core.PhaseRunning
	rt.SessionLocked, rt.SessionRecipe, rt.SessionH3Variant = true, core.RecipeH3Video, core.H3VariantFlash
	rt.DeployRunning = true
	if step := nextHomeStep(acc, rt, now); step.progress != nil || step.primary != "" || len(step.more) != 1 || step.more[0] != homeLog {
		t.Fatalf("unknown deployment progress: %+v", step)
	}
	ratio := 0.65
	rt.WorkloadMetricLabel, rt.WorkloadMetricValue, rt.WorkloadMetricRatio = "拉取主模型", "65%", &ratio
	if step := nextHomeStep(acc, rt, now); step.progress == nil || *step.progress != 0.65 || !strings.Contains(step.detail, "65%") || step.primary != "" {
		t.Fatalf("reported deployment progress: %+v", step)
	}
	rt.DeployRunning, rt.ServerHealthy = false, true
	rt.QueueRunning, rt.QueuePending = 1, 3
	if step := nextHomeStep(acc, rt, now); step.progress != nil || step.primary != "回到画布" || !strings.Contains(step.detail, "3 条等待") {
		t.Fatalf("rendering must follow the locked session and ignore old deployment progress: %+v", step)
	}
}

func TestHomeTemporaryOutputsAfterRemount(t *testing.T) {
	now := time.Now()
	acc := core.NewDefaultAccountProfile("Studio", "", core.TierAIUltra, core.AuthIsolatedVaultADC)
	rt := core.NewAccountRuntimeState()
	rt.Phase.Kind, rt.ServerHealthy = core.PhaseRunning, true
	rt.DriveMountedKnown, rt.DriveActuallyMounted = true, true
	rt.EffectiveOutputDir = acc.DriveOutputDir
	rt.TempOutputScanKnown, rt.TempOutputVideos = true, 2
	rt.SessionOutputs = []core.SessionVideoOutput{{Filename: "latest.mp4", SavedToDrive: true}}
	rt.WatchdogDeferredForTempOutputs, rt.TempGuardGraceUntil = true, now.Add(98*time.Second)
	step := nextHomeStep(acc, rt, now)
	if step.primary != "全部下载" || !strings.Contains(step.title, "2 条") || !strings.Contains(step.detail, "01:38") {
		t.Fatalf("Drive remount hid temporary outputs or grace time: %+v", step)
	}
	rt.TempOutputVideos = -1
	if step = nextHomeStep(acc, rt, now); step.primary != "全部下载" || !strings.Contains(step.title, "未确认") || strings.Contains(step.title, "条") {
		t.Fatalf("incomplete inventory: %+v", step)
	}
	rt.TempOutputVideos, rt.WatchdogDeferredForTempOutputs = 0, false
	rt.SessionOutputs = append(rt.SessionOutputs, core.SessionVideoOutput{Filename: "older.mp4"})
	if step = nextHomeStep(acc, rt, now); step.primary != "预览最新成片" || !strings.Contains(step.detail, "1 条") || !strings.Contains(step.detail, "未确认") {
		t.Fatalf("the latest video cannot establish the location of the whole batch: %+v", step)
	}
	rt.TempOutputScanKnown = false
	rt.EffectiveOutputDir = "/content/output"
	rt.QueueRunning, rt.QueuePending = 1, 2
	if step = nextHomeStep(acc, rt, now); !strings.Contains(step.title, "1 条") || !strings.Contains(step.detail, "2 条等待") || step.primary != "全部下载" {
		t.Fatalf("temporary output hid running queue or counted the Drive file: %+v", step)
	}
}

func TestHomePendingChecksNeverOfferProvisioning(t *testing.T) {
	now := time.Now()
	acc := core.NewDefaultAccountProfile("Studio", "", core.TierAIUltra, core.AuthIsolatedVaultADC)
	rt := core.NewAccountRuntimeState()
	rt.PendingProvisionCheck = true
	if step := nextHomeStep(acc, rt, now); step.canChoosePlan() || step.primary != "确认状态" {
		t.Fatalf("unresolved provisioning: %+v", step)
	}
	rt.PendingProvisionCheck = false
	until := now.Add(3 * time.Minute)
	rt.QueueCircuitBreakTill, rt.LastRateLimitCode = &until, "429"
	if step := nextHomeStep(acc, rt, now); step.canChoosePlan() || step.primary == "解除等待" {
		t.Fatalf("rate limit: %+v", step)
	}
	rt.QueueCircuitBreakTill, rt.LastErrorAction = nil, "open_colab_web"
	if step := nextHomeStep(acc, rt, now); step.canChoosePlan() || step.primary != "打开 Colab 网页" {
		t.Fatalf("unverified shutdown: %+v", step)
	}
}

func TestHomeOffersOnlyVerifiedH3Workflows(t *testing.T) {
	acc := core.NewDefaultAccountProfile("Studio", "", core.TierAIUltra, core.AuthIsolatedVaultADC)
	rt := core.NewAccountRuntimeState()
	rt.Phase.Kind, rt.ActiveEndpoint, rt.ServerHealthy = core.PhaseRunning, "test", true
	now := time.Now()
	for _, tc := range []struct {
		kind         core.H3WorkflowKind
		want, detail string
	}{
		{core.H3WorkflowStarter, "打开起步模板", "在模板中替换首帧、填写提示词，再点「运行」。"},
		{core.H3WorkflowSaved, "继续上次工作流", "最近保存的工作流 · 短片"},
	} {
		rt.H3Workflow = core.H3WorkflowTarget{ID: strings.Repeat("b", 64), Name: "短片.json", Kind: tc.kind}
		got := nextHomeStep(acc, rt, now)
		if string(got.primary) != tc.want || got.detail != tc.detail {
			t.Errorf("verified %s: %+v", tc.kind, got)
		}
	}
	rt.H3Workflow.ID = ""
	if got := nextHomeStep(acc, rt, now); got.primary != homeCanvas {
		t.Errorf("missing target must leave the canvas accessible: %+v", got)
	}
}

func TestHomeRatesUseAllowedFallback(t *testing.T) {
	acc := core.NewDefaultAccountProfile("Studio", "", core.TierAIUltra, core.AuthIsolatedVaultADC)
	targets, rate := homeGPUPlan(acc)
	if rate != "预计 2.33 至 12 CU/h" || !strings.Contains(targets, "2 轮后再试 L4") {
		t.Fatalf("missing fallback: %s · %s", targets, rate)
	}
	acc.EligibleAccelerators = []core.AcceleratorOption{core.AccG4, core.AccA100High}
	targets, rate = homeGPUPlan(acc)
	if rate != "预计 7 至 12 CU/h" || strings.Contains(targets, "L4") {
		t.Fatalf("ineligible fallback: %s · %s", targets, rate)
	}
	acc.GPUStrategy = core.GPUStrategyCustom
	acc.QueueTargets = []core.AcceleratorOption{core.AccA100High}
	targets, rate = homeGPUPlan(acc)
	if rate != "预计 12 CU/h" || !strings.Contains(targets, "A100 高配") {
		t.Fatalf("single tier: %s · %s", targets, rate)
	}
	if got := estimatedRateRange([]core.AcceleratorOption{"unknown"}); got != "费率待确认" {
		t.Fatalf("unknown rate shown as %s", got)
	}
	acc.QueueTargets = []core.AcceleratorOption{core.AccL4}
	if err := core.CheckTaskHardwareCompatibility(acc); err == nil || !strings.Contains(err.Error(), "调整设置") || !strings.Contains(err.Error(), "自定义顺序") {
		t.Fatalf("unavailable custom GPU should point to the visible settings: %v", err)
	}
}
