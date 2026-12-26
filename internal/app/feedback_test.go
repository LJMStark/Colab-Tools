package app

import (
	"strings"
	"testing"

	"github.com/LJMStark/Colab-Tools/internal/core"
)

func TestProblemAfterHardwareRefreshHasSameAction(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	svc := NewService(true)
	defer svc.Shutdown()
	acc := core.NewDefaultAccountProfile("Studio", "", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	acc.DeployRecipe, acc.H3Variant = core.RecipeH3Video, core.H3VariantOriginal
	acc.AllowCrossModelFallback = false
	acc.EligibleAccelerators = []core.AcceleratorOption{core.AccT4, core.AccTPUV5e1}
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Runtime[acc.ID] = core.NewAccountRuntimeState()
	conflict := core.CheckTaskHardwareCompatibility(acc)
	if conflict == nil {
		t.Fatal("expected incompatible plan")
	}
	svc.handleProvisionFailure(acc, core.ProvisionOutcome{
		Kind: core.OutcomeUnsupportedTier400, Code: "INCOMPATIBLE_HARDWARE", Message: conflict.Error(),
	})
	p := svc.ViewState().Problem
	if p.Action != ChangePlan || p.AccountID != acc.ID || p.Title != conflict.Title || p.Message != conflict.Message || strings.Contains(p.Message, p.Title) {
		t.Fatalf("preflight must offer the same correction as the initial check: %+v", p)
	}
}

func TestProblemStaysUntilAcknowledged(t *testing.T) {
	svc := NewService(true)
	defer svc.Shutdown()
	svc.ShowToast("已保存")
	svc.ShowProblem("保存失败", "请查看下载目录。")
	first := svc.ViewState().Problem
	svc.ShowToast("已刷新")
	svc.ShowProblem("保存失败", "请查看下载目录。")
	svc.ShowProblem("关机待确认", "请检查账号。")
	state := svc.ViewState()
	if first.ID == 0 || first != state.Problem || state.ProblemCount != 2 || state.ToastMessage != "" || svc.toastTimer != nil {
		t.Fatal("problem must have no expiry, stay first, and not be duplicated")
	}
	if !svc.DismissProblem(first.ID) || svc.DismissProblem(first.ID) {
		t.Fatal("stale acknowledgement reached the next problem")
	}
	next := svc.ViewState().Problem
	if next.Title != "关机待确认" || !svc.DismissProblem(next.ID) {
		t.Fatalf("missing second problem: %+v", next)
	}
	svc.ShowToast("已复制")
	if state := svc.ViewState(); state.ProblemCount != 0 || state.ToastMessage != "已复制" || svc.toastTimer == nil {
		t.Fatal("success messages should remain transient")
	}
}
