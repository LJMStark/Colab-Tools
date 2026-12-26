package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/colab"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/runner"
)

type fakeRunner struct {
	mu          sync.Mutex
	onShell     func(cmd string) runner.Result
	onShellOpts func(cmd string, opts runner.RunOptions) runner.Result
	onRun       func(name string, args []string) runner.Result
	colabPath   string
	whoamiEmail string
	commands    []string
}

func TestSSHRejectsUnknownAccountAuthentication(t *testing.T) {
	profile := core.AccountProfile{ID: "invalid", AuthMode: "unknown"}
	for _, reuse := range []bool{false, true} {
		if _, _, err := buildCloudTerminalShellCmd(nil, profile, "/tmp/unused", reuse, ""); err == nil {
			t.Fatalf("terminal accepted unknown account authentication (reuse=%v)", reuse)
		}
	}
	if _, _, err := startSSHTunnelProcess(nil, profile, 8188, 8188, ""); err == nil {
		t.Fatal("tunnel accepted unknown account authentication")
	}
}

func (f *fakeRunner) Run(_ context.Context, name string, args []string, _ runner.RunOptions) runner.Result {
	f.mu.Lock()
	f.commands = append(f.commands, name+" "+strings.Join(args, " "))
	fn := f.onRun
	f.mu.Unlock()
	if fn != nil {
		return fn(name, args)
	}
	return runner.Result{ExitCode: 0}
}

func (f *fakeRunner) RunShell(_ context.Context, shellCmd string, opts runner.RunOptions) runner.Result {
	f.mu.Lock()
	f.commands = append(f.commands, shellCmd)
	fnOpts := f.onShellOpts
	fn := f.onShell
	f.mu.Unlock()
	if f.whoamiEmail != "" && strings.Contains(shellCmd, "whoami") {
		return runner.Result{Stdout: "Email: " + f.whoamiEmail + "\n"}
	}
	if fnOpts != nil {
		return fnOpts(shellCmd, opts)
	}
	if fn != nil {
		return fn(shellCmd)
	}
	return runner.Result{ExitCode: 0}
}

func (f *fakeRunner) RunStreamingShell(_ context.Context, _ string, _ time.Duration, _ func(string)) runner.Result {
	return runner.Result{ExitCode: 0}
}

func (f *fakeRunner) LookPath(_ string) string {
	if f.colabPath != "" {
		return f.colabPath
	}
	return "/usr/local/bin/colab"
}

func TestPhaseSettlementPostAllocAndStopVerification(t *testing.T) {
	svc := NewService(true)
	acc := core.NewDefaultAccountProfile("Primary", "primary@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc.DeployRecipe = core.RecipeNone
	acc.EnableLLMModule = false
	acc.DriveScriptPath = ""
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseStarting, Detail: "申请中"}
	svc.Runtime[acc.ID] = rt

	fr := &fakeRunner{whoamiEmail: acc.Email}
	serverAlive := true
	verifyFail := false
	fr.onShell = func(cmd string) runner.Result {
		switch {
		case strings.Contains(cmd, "usage"):
			if verifyFail {
				return runner.Result{ExitCode: 1, Stderr: "network timeout"}
			}
			return runner.Result{ExitCode: 0, Stdout: "Current balance: 100.00 compute units\nUsage rate: 2.33/hr\nActive assignments: 1\n"}
		case strings.Contains(cmd, "sessions"):
			if verifyFail {
				return runner.Result{ExitCode: 1, Stderr: "network timeout"}
			}
			if serverAlive {
				return runner.Result{ExitCode: 0, Stdout: "[" + acc.SessionName + "] m-s-abc123 | Hardware: L4 | Shape: Standard | Variant: GPU\n"}
			}
			return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
		case strings.Contains(cmd, "rm") || strings.Contains(cmd, "stop"):
			serverAlive = false
			return runner.Result{ExitCode: 0}
		default:
			return runner.Result{ExitCode: 0}
		}
	}
	svc.Engine = colab.NewEngine(fr, svc.Vault)

	// 1. handlePostAllocation must settle PhaseStarting -> PhaseRunning
	svc.handlePostAllocation(acc, "L4", false, false, core.AccL4)
	got := svc.StateFor(acc.ID)
	if !got.Phase.IsRunning() || got.ActiveEndpoint != "m-s-abc123" {
		t.Fatalf("expected PhaseStarting to settle into PhaseRunning, got phase=%+v ep=%q", got.Phase, got.ActiveEndpoint)
	}

	// 2. StopAccountSession when post-stop verification fails must NOT stay stuck in PhaseStopping or claim confirmed stop
	verifyFail = true
	svc.NotifySender = func(_, _ string) {}
	svc.StopAccountSession(acc.ID, "", "")
	got = svc.StateFor(acc.ID)
	problem := svc.ViewState().Problem
	if got.Phase.Kind == core.PhaseStopping {
		t.Fatalf("must not remain stuck in PhaseStopping when verification fails: %+v", got.Phase)
	}
	if !strings.Contains(problem.Title, "未能") || !strings.Contains(problem.Message, "扣点") {
		t.Fatalf("expected persistent unverified warning, got %+v", problem)
	}
	svc.DismissProblem(problem.ID)

	// 3. StopAccountSession when post-stop verification succeeds must settle cleanly to PhaseOffline
	verifyFail = false
	svc.StopAccountSession(acc.ID, "", "")
	got = svc.StateFor(acc.ID)
	if got.Phase.Kind != core.PhaseOffline {
		t.Fatalf("expected PhaseOffline after verified stop, got %+v", got.Phase)
	}
}

func TestIdleTickOnlyCountsFreshIdleEvidence(t *testing.T) {
	svc := NewService(true)
	acc := core.NewDefaultAccountProfile("Watchdog", "wd@example.com", core.TierColabPro, core.AuthSystemDefaultOAuth2)
	acc.AutoShutdownEnabled = true
	acc.IdleTimeoutMinutes = 30
	svc.Settings.Accounts = []core.AccountProfile{acc}

	now := time.Now()
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActivitySignal = core.ActivitySignal{Kind: core.SignalIdle, ObservedAt: now.Add(-10 * time.Minute)} // stale
	svc.Runtime[acc.ID] = rt

	svc.handleOneSecondTick(now)
	if svc.StateFor(acc.ID).IdleSeconds != 0 {
		t.Fatalf("stale idle signal must NOT increment IdleSeconds, got %d", svc.StateFor(acc.ID).IdleSeconds)
	}

	// Fresh idle signal SHOULD increment IdleSeconds
	svc.mu.Lock()
	cur := svc.Runtime[acc.ID]
	cur.ActivitySignal = core.ActivitySignal{Kind: core.SignalIdle, ObservedAt: now.Add(-10 * time.Second)}
	svc.Runtime[acc.ID] = cur
	svc.mu.Unlock()
	svc.handleOneSecondTick(now)
	if svc.StateFor(acc.ID).IdleSeconds != 1 {
		t.Fatalf("fresh idle signal must increment IdleSeconds to 1, got %d", svc.StateFor(acc.ID).IdleSeconds)
	}
}

func TestVideoIdleAutoShutdownAndDeployRecipeSync(t *testing.T) {
	svc := NewService(true)
	acc := core.NewDefaultAccountProfile("H3User", "h3@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc.IdleTimeoutMinutes = 10
	acc.AutoShutdownEnabled = true
	svc.Settings.Accounts = []core.AccountProfile{acc}

	// Switching recipes keeps ports & workload kind aligned cleanly
	svc.ApplyDeployRecipe(acc.ID, core.RecipeLLMProxy)
	gotAcc, _ := svc.accountByID(acc.ID)
	if !gotAcc.EnableLLMModule || gotAcc.RemoteServicePort != 18080 {
		t.Fatalf("expected LLM proxy recipe alignment, got %+v", gotAcc)
	}
	svc.ApplyDeployRecipe(acc.ID, core.RecipeH3Video)
	gotAcc, _ = svc.accountByID(acc.ID)
	if gotAcc.EnableLLMModule || gotAcc.WorkloadKind != core.WorkloadVideo || gotAcc.RemoteServicePort != 8188 {
		t.Fatalf("expected H3 video recipe alignment, got %+v", gotAcc)
	}

	// Unified IdleTimeoutMinutes (10m) triggers auto-shutdown after ComfyUI queue drains
	var stopped atomicStopTracker
	fr := &fakeRunner{whoamiEmail: acc.Email}
	fr.onShell = func(cmd string) runner.Result {
		if strings.Contains(cmd, "stop") || strings.Contains(cmd, "rm") {
			stopped.mark()
		}
		if strings.Contains(cmd, "usage") {
			return runner.Result{ExitCode: 0, Stdout: "Current balance: 100.00 compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n"}
		}
		return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
	}
	svc.Engine = colab.NewEngine(fr, svc.Vault)

	now := time.Now()
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.QueueRunning = 0
	rt.QueuePending = 0
	rt.IdleSeconds = 10*60 - 1 // 1 second before 10m timeout
	rt.ActivitySignal = core.ActivitySignal{Kind: core.SignalIdle, ObservedAt: now.Add(-5 * time.Second)}
	rt.SignalSource = core.SignalSourceComfyQueue
	svc.Runtime[acc.ID] = rt

	svc.handleOneSecondTick(now)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !stopped.didStop() {
		time.Sleep(15 * time.Millisecond)
	}
	if !stopped.didStop() {
		t.Fatal("expected fast auto-shutdown after ComfyUI queue drained for IdleTimeoutMinutes")
	}
}

type atomicStopTracker struct {
	mu      sync.Mutex
	stopped bool
}

func (a *atomicStopTracker) mark() {
	a.mu.Lock()
	a.stopped = true
	a.mu.Unlock()
}

func (a *atomicStopTracker) didStop() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stopped
}

func TestProvisionAutoSkips400AndEmpty412AndManualCooldownClear(t *testing.T) {
	svc := NewService(true)
	acc := core.NewDefaultAccountProfile("SmartUser", "smart@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc.GPUStrategy = core.GPUStrategyCustom
	acc.QueueTargets = []core.AcceleratorOption{core.AccG4, core.AccA100, core.AccL4}
	acc.DeployRecipe = core.RecipeNone
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID
	svc.Runtime[acc.ID] = core.NewAccountRuntimeState()

	// Case 1: G4 hits google-colab-cli 0.8.0 "Allocation refused (precondition failed)" with 0 active sessions,
	// A100 hits "Backend rejected accelerator 'A100'" -> engine must auto-skip both and allocate L4 without any cooldown!
	fr := &fakeRunner{}
	fr.onShell = func(cmd string) runner.Result {
		switch {
		case strings.Contains(cmd, "--gpu") && strings.Contains(cmd, "G4"):
			return runner.Result{ExitCode: 1, Stderr: "[colab] Allocation refused (precondition failed). This can mean too many active sessions, or a temporary usage or capacity limit."}
		case strings.Contains(cmd, "--gpu") && strings.Contains(cmd, "A100"):
			return runner.Result{ExitCode: 1, Stderr: "[colab] Backend rejected accelerator 'A100'. You may not have quota or entitlement."}
		case strings.Contains(cmd, "--gpu") && strings.Contains(cmd, "L4"):
			return runner.Result{ExitCode: 0, Stdout: "Created session.\n"}
		case strings.Contains(cmd, "usage"):
			return runner.Result{ExitCode: 0, Stdout: "Current balance: 1000.00 compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n"}
		case strings.Contains(cmd, "sessions"):
			return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
		default:
			return runner.Result{ExitCode: 0}
		}
	}
	svc.Engine = colab.NewEngine(fr, svc.Vault)

	res := svc.Engine.ProvisionSession(context.Background(), acc, nil, nil, nil, nil)
	if res.Outcome.Kind != core.OutcomeAllocated || res.Outcome.Hardware != "L4" {
		t.Fatalf("expected auto-fallback to L4 after empty-412 G4 and 400 A100, got %+v", res.Outcome)
	}
	if !res.UnsupportedValues["A100"] {
		t.Fatalf("expected A100 to be pruned as unsupported, got %+v", res.UnsupportedValues)
	}

	// Case 2: Non-rate-limit errors (timeout / 412 with active session / 401) must NEVER impose a 15-minute cooldown lock
	svc.NotifySender = func(_, _ string) {}
	svc.handleProvisionFailure(acc, core.ProvisionOutcome{Kind: core.OutcomeTransientError, Code: "TIMEOUT", Message: "超时"})
	if rt := svc.StateFor(acc.ID); rt.QueueCircuitBreakTill != nil {
		t.Fatalf("timeout must not set cooldown lock: %+v", rt.QueueCircuitBreakTill)
	}
	svc.handleProvisionFailure(acc, core.ProvisionOutcome{Kind: core.OutcomePrecondition412, Code: "412", Message: "已有运行中机器"})
	if rt := svc.StateFor(acc.ID); rt.QueueCircuitBreakTill != nil || rt.LastErrorAction != "stop_existing" {
		t.Fatalf("412 must offer stop_existing without 15m lock, got till=%v action=%q", rt.QueueCircuitBreakTill, rt.LastErrorAction)
	}

	// Case 3: True 429 triggers cooldown (honoring longer Retry-After), and neither ClearCooldown nor ResetAccountToRecommendedDefaults may bypass it
	svc.handleProvisionFailure(acc, core.ProvisionOutcome{Kind: core.OutcomeRateLimited, Code: "429", Message: "请求偏频繁", RetryAfter: 30 * time.Minute})
	if rt := svc.StateFor(acc.ID); rt.QueueCircuitBreakTill == nil || time.Until(*rt.QueueCircuitBreakTill) < 25*time.Minute {
		t.Fatalf("429 with 30m Retry-After must honor >=25m cooldown, got %+v", rt.QueueCircuitBreakTill)
	}
	svc.ClearCooldown(acc.ID)
	if rt := svc.StateFor(acc.ID); rt.QueueCircuitBreakTill == nil || !rt.QueueCircuitBreakTill.After(time.Now()) {
		t.Fatalf("ClearCooldown must NOT bypass active real 429 cooldown, got %+v", rt.QueueCircuitBreakTill)
	}

	// Case 4: ResetAccountToRecommendedDefaults restores H3 Flash + Smart GPU picking cleanly while preserving real 429 cooldown
	svc.ResetAccountToRecommendedDefaults(acc.ID)
	resetAcc, _ := svc.accountByID(acc.ID)
	if resetAcc.GPUStrategy != core.GPUStrategyAutoSmart || resetAcc.DeployRecipe != core.RecipeH3Video || resetAcc.H3Variant != core.H3VariantFlash {
		t.Fatalf("expected clean beginner defaults after reset, got %+v", resetAcc)
	}
	if rt := svc.StateFor(acc.ID); rt.QueueCircuitBreakTill == nil || !rt.QueueCircuitBreakTill.After(time.Now()) {
		t.Fatalf("ResetAccountToRecommendedDefaults must preserve active real 429 cooldown")
	}
}

func TestFailureNotificationsTestNotificationAndTrayLiveStatus(t *testing.T) {
	svc := NewService(true)
	svc.Settings.EnableNotifications = false // critical alerts & test notifications must still fire
	acc := core.NewDefaultAccountProfile("VideoUser", "video@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID
	svc.Runtime[acc.ID] = core.NewAccountRuntimeState()

	refreshDone := make(chan struct{})
	finishRefresh := sync.OnceFunc(func() { close(refreshDone) })
	svc.OnUIInvalidate = func() {
		state := svc.StateFor(acc.ID)
		if state.LastUsageFetchAt != nil && !state.UsageFetching {
			finishRefresh()
		}
	}

	var sessionOnline bool
	var mockMu sync.Mutex
	fr := &fakeRunner{}
	fr.onShell = func(cmd string) runner.Result {
		if strings.Contains(cmd, "usage") {
			mockMu.Lock()
			online := sessionOnline
			mockMu.Unlock()
			if online {
				return runner.Result{ExitCode: 0, Stdout: "Current balance: 100.00 compute units\nUsage rate: 2.33/hr\nActive assignments: 1\n"}
			}
			return runner.Result{ExitCode: 0, Stdout: "Current balance: 100.00 compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n"}
		}
		if strings.Contains(cmd, "sessions") {
			mockMu.Lock()
			online := sessionOnline
			mockMu.Unlock()
			if online {
				return runner.Result{ExitCode: 0, Stdout: "[" + acc.SessionName + "] m-s-pure1 | Hardware: L4 | Shape: Standard | Variant: GPU\n"}
			}
			return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
		}
		return runner.Result{ExitCode: 0}
	}
	svc.Engine = colab.NewEngine(fr, svc.Vault)

	type sentNotice struct {
		title string
		body  string
	}
	var mu sync.Mutex
	var notices []sentNotice
	svc.NotifySender = func(title, body string) {
		mu.Lock()
		notices = append(notices, sentNotice{title: title, body: body})
		mu.Unlock()
	}

	// 1. User cancellation stays silent; all failure endings notify critically
	svc.handleProvisionFailure(acc, core.ProvisionOutcome{Kind: core.OutcomeTransientError, Code: "CANCELLED", Message: "已取消"})
	mu.Lock()
	if len(notices) != 0 {
		t.Fatalf("cancelled outcome must not notify, got %+v", notices)
	}
	mu.Unlock()

	failureCases := []core.ProvisionOutcome{
		{Kind: core.OutcomeBudgetExhausted, Code: "BUDGET", Message: "已达 5 轮 / 40 分钟合规排队上限，暂未拿到目标卡"},
		{Kind: core.OutcomeTransientError, Code: "TIMEOUT", Message: "本次申请超时未响应"},
		{Kind: core.OutcomePrecondition412, Code: "412", Message: "已有运行中机器，请先关机再试"},
		{Kind: core.OutcomeAuthError, Code: "401", Message: "授权已过期，请重新登录"},
		{Kind: core.OutcomeRateLimited, Code: "429", Message: "请求偏频繁，先冷静等一下"},
	}
	for _, fc := range failureCases {
		svc.handleProvisionFailure(acc, fc)
		if p := svc.ViewState().Problem; p.Title == "" || p.Message != fc.Message || !svc.DismissProblem(p.ID) {
			t.Fatalf("missing persistent provisioning failure: %+v", p)
		}
		if fc.Kind == core.OutcomePrecondition412 {
			// This case refreshes the account asynchronously. Finish it before simulating the next failure.
			select {
			case <-refreshDone:
			case <-time.After(3 * time.Second):
				t.Fatal("account refresh did not finish after the 412 response")
			}
		}
	}
	mu.Lock()
	if len(notices) != len(failureCases) {
		t.Fatalf("expected %d failure notifications, got %d: %+v", len(failureCases), len(notices), notices)
	}
	for i, fc := range failureCases {
		if notices[i].title == "" || notices[i].body != fc.Message {
			t.Fatalf("unexpected notification[%d]: got %+v want body %q", i, notices[i], fc.Message)
		}
	}
	mu.Unlock()

	// 2. TrayLiveStatus reflects focus error when idle, queuing, deploying, and running
	stErr := svc.TrayLiveStatus()
	if !stErr.FocusHasError || stErr.Queuing || stErr.Deploying || stErr.RunningCount != 0 {
		t.Fatalf("expected FocusHasError in tray status, got %+v", stErr)
	}

	svc.mu.Lock()
	rt := svc.Runtime[acc.ID]
	rt.Phase = core.InstancePhase{Kind: core.PhaseQueuing, QueueAttempt: 2, QueueMax: 5, TargetsSummary: "G4 → A100 → L4"}
	svc.Runtime[acc.ID] = rt
	svc.mu.Unlock()
	stQueue := svc.TrayLiveStatus()
	if !stQueue.Queuing || stQueue.QueueAttempt != 2 || stQueue.QueueMax != 5 || stQueue.TargetsSummary != "G4 → A100 → L4" {
		t.Fatalf("expected queuing tray status, got %+v", stQueue)
	}

	svc.mu.Lock()
	rt = svc.Runtime[acc.ID]
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveHardware = "G4"
	rt.DeployRunning = true
	svc.Runtime[acc.ID] = rt
	svc.mu.Unlock()
	stDeploy := svc.TrayLiveStatus()
	if !stDeploy.Deploying || stDeploy.HardwareLabel != "G4" || stDeploy.RunningCount != 1 {
		t.Fatalf("expected deploying G4 tray status, got %+v", stDeploy)
	}

	// 3. SendTestNotification triggers NotifySender & sets toast
	mu.Lock()
	notices = nil
	mu.Unlock()
	svc.SendTestNotification()
	mu.Lock()
	if len(notices) != 1 || notices[0].title != "Colab Tools 提醒测试" || !strings.Contains(notices[0].body, "通知正常") {
		t.Fatalf("unexpected test notification: %+v", notices)
	}
	mu.Unlock()
	svc.mu.RLock()
	toast := svc.ToastMessage
	svc.mu.RUnlock()
	if !strings.Contains(toast, "已发送测试通知") {
		t.Fatalf("expected test notification toast, got %q", toast)
	}

	// 4. handlePostAllocation sends critical notifications with accurate wording for pure-boot vs auto-deploy
	mockMu.Lock()
	sessionOnline = true
	mockMu.Unlock()
	pureAcc := acc
	pureAcc.DeployRecipe = core.RecipeNone
	pureAcc.EnableLLMModule = false
	pureAcc.WorkloadKind = core.WorkloadGeneral
	pureAcc.DriveScriptPath = ""
	mu.Lock()
	notices = nil
	mu.Unlock()
	svc.handlePostAllocation(pureAcc, "L4", false, false, core.AccL4)
	mu.Lock()
	if len(notices) != 1 || notices[0].title != "抢到 L4 了！" || !strings.Contains(notices[0].body, "已开机就绪") {
		t.Fatalf("unexpected pure-boot post-alloc notice: %+v", notices)
	}
	mu.Unlock()
}

func TestDeployTruthfulnessAndOpenComfyUIGuards(t *testing.T) {
	t.Parallel()
	telStdout := strings.Join([]string{
		"NV=NVIDIA L4, 0, 23034, 0",
		"CUDA_PROCS=0",
		"CPU=1",
		"UPTIME=3720",
		"STATUS_AGE=10",
		`STATUS_JSON={"kind":"video","name":"H3 原版 (31B)","port":8188,"metric_label":"部署中断","metric_value":"失败","metric_unit":"请检查","metric_ratio":0.0,"busy":false,"detail":"安装必需节点失败"}`,
		"HEALTH=",
		"DEPLOY_ALIVE=0",
		"OUT_VIDEOS=0",
	}, "\n")
	fr := &fakeRunner{
		onRun: func(name string, args []string) runner.Result {
			joined := strings.Join(args, " ")
			if strings.Contains(joined, "exec") {
				return runner.Result{ExitCode: 0, Stdout: telStdout}
			}
			return runner.Result{ExitCode: 0}
		},
		onShellOpts: func(cmd string, opts runner.RunOptions) runner.Result {
			if strings.Contains(cmd, "exec") {
				if strings.Contains(opts.Stdin, "DEPLOY_LAUNCHED") {
					return runner.Result{ExitCode: 0, Stdout: "DEPLOY_LAUNCHED=1\n"}
				}
				return runner.Result{ExitCode: 0, Stdout: telStdout}
			}
			return runner.Result{ExitCode: 0}
		},
	}
	svc := NewService(true)
	defer svc.Shutdown()
	svc.Engine = colab.NewEngine(fr, svc.Vault)
	acc := core.NewDefaultAccountProfile("VideoUser", "video@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc.DeployRecipe = core.RecipeH3Video
	acc.H3Variant = core.H3VariantOriginal
	acc.UseGoogleDrive = false
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID

	var mu sync.Mutex
	var notices []string
	svc.NotifySender = func(title, body string) {
		mu.Lock()
		notices = append(notices, title+":"+body)
		mu.Unlock()
	}

	// 1. Bare running L4 machine (uninstalled) -> OpenComfyUI automatically kicks off deploy instead of just hinting
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-l4-bare"
	rt.ActiveHardware = "L4"
	rt.GPUName = "NVIDIA L4"
	rt.VRAMTotalMB = 23034
	rt.ServerHealthy = false
	rt.DeployRunning = false
	svc.Runtime[acc.ID] = rt

	svc.OpenComfyUI(acc.ID)
	svc.mu.RLock()
	bareToast := svc.ToastMessage
	svc.mu.RUnlock()
	if !strings.Contains(bareToast, "自动安装 ComfyUI") && !strings.Contains(bareToast, "已把部署脚本送到云端") {
		t.Fatalf("expected bare-machine OpenComfyUI to auto-start install, got %q", bareToast)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !svc.StateFor(acc.ID).DeployRunning {
		time.Sleep(15 * time.Millisecond)
	}
	if !svc.StateFor(acc.ID).DeployRunning {
		t.Fatalf("expected bare-machine OpenComfyUI to set DeployRunning=true, got %+v", svc.StateFor(acc.ID))
	}
	svc.cancelDeployWatcher(acc.ID)
	if hasWarn, warn := rt.HasVRAMWarningForRecipe(acc); !hasWarn || !strings.Contains(warn, "轻量 GGUF") {
		t.Fatalf("expected L4+31B VRAM warning, got (%v, %q)", hasWarn, warn)
	}

	// 2. Actively deploying -> OpenComfyUI reports live percentage instead of opening tunnel
	svc.mu.Lock()
	rt = svc.Runtime[acc.ID]
	rt.DeployRunning = true
	rt.WorkloadMetricValue = "35%"
	rt.WorkloadMetricUnit = "装环境"
	svc.Runtime[acc.ID] = rt
	svc.mu.Unlock()
	svc.OpenComfyUI(acc.ID)
	svc.mu.RLock()
	depToast := svc.ToastMessage
	svc.mu.RUnlock()
	if !strings.Contains(depToast, "正在自动部署中") || !strings.Contains(depToast, "35%") {
		t.Fatalf("expected deploying OpenComfyUI progress hint, got %q", depToast)
	}

	// 3. Remote status.json reports deploy failure -> ServerHealthy MUST remain false, DeployFailed becomes true, notified once
	svc.fetchAndApplyTelemetry(acc, "ep-l4-bare")
	after := svc.StateFor(acc.ID)
	if after.ServerHealthy {
		t.Fatalf("STATUS_JSON with deploy failure must NOT mark ServerHealthy=true")
	}
	if !after.DeployFailed || after.DeployRunning || !strings.Contains(after.DeployError, "安装必需节点失败") {
		t.Fatalf("expected DeployFailed with detail, got %+v", after)
	}
	// Polling a second time must not duplicate the failure notification
	svc.fetchAndApplyTelemetry(acc, "ep-l4-bare")
	mu.Lock()
	if len(notices) != 1 || !strings.Contains(notices[0], "云端部署中断") {
		t.Fatalf("expected exactly 1 deploy-failure notification, got %+v", notices)
	}
	mu.Unlock()

	svc.OpenComfyUI(acc.ID)
	if p := svc.ViewState().Problem; !strings.Contains(p.Title, "部署中断") || !strings.Contains(p.Message, "重新部署") {
		t.Fatalf("expected deploy-failed OpenComfyUI guidance, got %+v", p)
	}
}

func TestHistoryLedgerLifecycle_SessionAndAllocationAndHybridCU(t *testing.T) {
	svc := NewService(true)
	svc.NotifySender = func(_, _ string) {}
	acc := core.NewDefaultAccountProfile("LedgerUser", "ledger@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc.DeployRecipe = core.RecipeNone
	acc.WorkloadKind = core.WorkloadGeneral
	acc.EnableLLMModule = false
	acc.DriveScriptPath = ""
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID
	svc.Runtime[acc.ID] = core.NewAccountRuntimeState()

	// 1. Pre-boot usage refresh gives valid baseline balance (100.00 CU)
	t0 := time.Now().Add(-2 * time.Hour)
	svc.mu.Lock()
	_, _, rec0, _ := svc.applyServerSnapshotLocked(acc.ID, acc, &colab.UsageSnapshot{
		Balance: 100.0, RatePerHour: 0, ActiveAssignments: 0,
	}, nil, nil, t0, false, "")
	svc.mu.Unlock()
	if rec0 != nil {
		t.Fatalf("offline initial snapshot must not emit closed record, got %+v", rec0)
	}

	// 2. Boot transition (PhaseStarting -> PhaseRunning) opens session ledger, clears uptime/idle
	svc.mu.Lock()
	rt := svc.Runtime[acc.ID]
	rt.Phase = core.InstancePhase{Kind: core.PhaseStarting}
	rt.SessionUptimeSec = 999
	rt.IdleSeconds = 123
	svc.Runtime[acc.ID] = rt
	tBoot := t0.Add(2 * time.Minute)
	_, running, rec1, _ := svc.applyServerSnapshotLocked(acc.ID, acc, &colab.UsageSnapshot{
		Balance: 100.0, RatePerHour: 2.33, ActiveAssignments: 1,
	}, []core.ColabSessionItem{{Name: acc.SessionName, Endpoint: "ep-1", Hardware: "L4"}}, nil, tBoot, true, "")
	svc.mu.Unlock()
	if !running || rec1 != nil {
		t.Fatalf("expected running without closed record, running=%v rec=%+v", running, rec1)
	}
	gotRT := svc.StateFor(acc.ID)
	if gotRT.SessionUptimeSec != 0 || gotRT.IdleSeconds != 0 || !gotRT.SessionStartBalanceValid || gotRT.SessionStartBalance != 100.0 || gotRT.SessionAdopted {
		t.Fatalf("unexpected opened ledger state: %+v", gotRT)
	}

	// 3. Mid-run sample 30m later accumulates estimated CU
	tMid := tBoot.Add(30 * time.Minute)
	svc.mu.Lock()
	_, _, _, _ = svc.applyServerSnapshotLocked(acc.ID, acc, &colab.UsageSnapshot{
		Balance: 98.83, RatePerHour: 2.33, ActiveAssignments: 1,
	}, []core.ColabSessionItem{{Name: acc.SessionName, Endpoint: "ep-1", Hardware: "L4"}}, nil, tMid, false, "")
	svc.mu.Unlock()

	// 4. StopAccountSession (auto_idle) settles measured CU and prevents duplicate closed record
	fr := &fakeRunner{whoamiEmail: acc.Email}
	fr.onShell = func(cmd string) runner.Result {
		if strings.Contains(cmd, "usage") {
			return runner.Result{ExitCode: 0, Stdout: "Current balance: 97.67 compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n"}
		}
		if strings.Contains(cmd, "sessions") {
			return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
		}
		return runner.Result{ExitCode: 0}
	}
	svc.Engine = colab.NewEngine(fr, svc.Vault)
	svc.StopAccountSession(acc.ID, "", "空闲自动关机")

	recs, summary := svc.HistorySnapshot(core.HistoryFilter{Kind: core.HistoryKindSession})
	if len(recs) != 1 {
		t.Fatalf("expected exactly 1 closed session record, got %d: %+v", len(recs), recs)
	}
	if recs[0].ShutdownReason != core.ShutdownAutoIdle || recs[0].BillingBasis != core.BillingMeasured {
		t.Fatalf("expected auto_idle + measured billing, got reason=%v basis=%v", recs[0].ShutdownReason, recs[0].BillingBasis)
	}
	if recs[0].ConsumedCU < 2.32 || recs[0].ConsumedCU > 2.34 {
		t.Fatalf("expected measured delta ~2.33 CU, got %.4f", recs[0].ConsumedCU)
	}
	if summary.WatchdogStops != 1 || summary.MeasuredSessions != 1 || summary.TopHardware != "L4" {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if rtAfter := svc.StateFor(acc.ID); rtAfter.SessionUptimeSec != 0 || rtAfter.ActiveEndpoint != "" {
		t.Fatalf("expected cleared uptime & endpoint after stop, got %+v", rtAfter)
	}

	// Second offline poll must NOT duplicate the closed session record
	svc.mu.Lock()
	_, _, recDup, _ := svc.applyServerSnapshotLocked(acc.ID, acc, &colab.UsageSnapshot{
		Balance: 97.67, RatePerHour: 0, ActiveAssignments: 0,
	}, nil, nil, time.Now(), false, "")
	svc.mu.Unlock()
	if recDup != nil {
		t.Fatalf("expected no duplicate session record on subsequent offline poll, got %+v", recDup)
	}

	// 5. Concurrent multi-assignment session falls back to BillingEstimated & external drop near 24h logs ShutdownCapReached
	svc.mu.Lock()
	rt2 := svc.Runtime[acc.ID]
	rt2.Phase = core.InstancePhase{Kind: core.PhaseStarting}
	svc.Runtime[acc.ID] = rt2
	t2Start := time.Now().Add(-24 * time.Hour)
	_, _, _, _ = svc.applyServerSnapshotLocked(acc.ID, acc, &colab.UsageSnapshot{
		Balance: 97.67, RatePerHour: 7.0, ActiveAssignments: 2,
	}, []core.ColabSessionItem{{Name: acc.SessionName, Endpoint: "ep-2", Hardware: "G4"}}, nil, t2Start, true, "")
	rt2 = svc.Runtime[acc.ID]
	rt2.SessionUptimeSec = 24*3600 - 100
	svc.Runtime[acc.ID] = rt2
	_, _, recCap, _ := svc.applyServerSnapshotLocked(acc.ID, acc, &colab.UsageSnapshot{
		Balance: 50.0, RatePerHour: 0, ActiveAssignments: 0,
	}, nil, nil, time.Now(), false, "")
	svc.mu.Unlock()
	if recCap == nil || recCap.BillingBasis != core.BillingEstimated || recCap.ShutdownReason != core.ShutdownCapReached {
		t.Fatalf("expected estimated billing + cap_reached on multi-assignment 24h disconnect, got %+v", recCap)
	}

	// 6. Allocation records: shortage sets LastAllocHadShortage, CancelQueue logs cancelled once
	svc.handleProvisionFailure(acc, core.ProvisionOutcome{Kind: core.OutcomeCapacity503, Hardware: "G4", Message: "G4 暂时没货"})
	if !svc.StateFor(acc.ID).LastAllocHadShortage {
		t.Fatalf("expected LastAllocHadShortage=true after 503 failure")
	}

	// Queue + CancelQueue logs exactly 1 AllocTagCancelled
	accQueue := acc
	accQueue.GPUStrategy = core.GPUStrategyAutoSmart
	svc.UpdateAccount(accQueue)
	frBlock := &fakeRunner{}
	blockCh := make(chan struct{})
	frBlock.onShell = func(cmd string) runner.Result {
		if strings.Contains(cmd, "--gpu") {
			<-blockCh
			return runner.Result{ExitCode: 1, Stderr: "503 Service Unavailable"}
		}
		if strings.Contains(cmd, "usage") {
			return runner.Result{ExitCode: 0, Stdout: "Current balance: 50.0 compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n"}
		}
		return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
	}
	svc.Engine = colab.NewEngine(frBlock, svc.Vault)
	svc.StartAccountSession(acc.ID)
	time.Sleep(50 * time.Millisecond)
	svc.CancelQueue(acc.ID)
	close(blockCh)
	time.Sleep(80 * time.Millisecond)

	allocs, _ := svc.HistorySnapshot(core.HistoryFilter{Kind: core.HistoryKindAllocation})
	cancelCount := 0
	for _, r := range allocs {
		if r.AllocOutcome == core.AllocTagCancelled {
			cancelCount++
		}
	}
	if cancelCount != 1 {
		t.Fatalf("expected exactly 1 cancelled allocation record, got %d (%+v)", cancelCount, allocs)
	}

	// 7. ExportHistoryCSV writes BOM CSV to ~/Downloads (or $HOME fallback) and shows toast
	tmpHome := t.TempDir()
	downloads := filepath.Join(tmpHome, "Downloads")
	if err := os.MkdirAll(downloads, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", tmpHome)
	t.Setenv("USERPROFILE", tmpHome)
	originalLookup := lookupLocalDownloadsDir
	lookupLocalDownloadsDir = func() (string, error) { return downloads, nil }
	t.Cleanup(func() { lookupLocalDownloadsDir = originalLookup })
	outPath, err := svc.ExportHistoryCSV(core.HistoryFilter{})
	if err != nil {
		t.Fatalf("ExportHistoryCSV failed: %v", err)
	}
	t.Cleanup(func() { os.Remove(outPath) })
	if filepath.Dir(outPath) != downloads {
		t.Fatalf("expected CSV in Downloads, got %q", outPath)
	}
	rawCSV, err := os.ReadFile(outPath)
	if err != nil || !strings.HasPrefix(string(rawCSV), "\uFEFF") {
		t.Fatalf("expected UTF-8 BOM CSV file, err=%v", err)
	}
}

func TestExportHistoryCSVUsesDownloadsAndHomeFallback(t *testing.T) {
	for _, downloadsExists := range []bool{true, false} {
		t.Run(fmt.Sprintf("downloads-exists-%v", downloadsExists), func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			if downloadsExists {
				if err := os.Mkdir(filepath.Join(home, "Downloads"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			originalLookup := lookupLocalDownloadsDir
			lookupLocalDownloadsDir = func() (string, error) { return filepath.Join(home, "Downloads"), nil }
			t.Cleanup(func() { lookupLocalDownloadsDir = originalLookup })
			expectedDir := home
			if downloadsExists {
				expectedDir = filepath.Join(home, "Downloads")
			}
			svc := &Service{History: core.NewMemoryHistoryStore()}
			path, err := svc.ExportHistoryCSV(core.HistoryFilter{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Remove(path) })
			if filepath.Dir(path) != expectedDir {
				t.Fatalf("CSV directory = %q, want %q", filepath.Dir(path), expectedDir)
			}
			content, err := os.ReadFile(path)
			if err != nil || !strings.HasPrefix(string(content), "\uFEFF") {
				t.Fatalf("CSV must retain UTF-8 BOM: err=%v content=%q", err, content)
			}
		})
	}
}

func TestCrossModelFallbackDoesNotMutateAccountAndQuickActions(t *testing.T) {
	svc := NewService(true)
	acc := core.NewDefaultAccountProfile("H3_31B", "h3@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc.DeployRecipe = core.RecipeH3Video
	acc.H3Variant = core.H3VariantOriginal
	acc.AllowCrossModelFallback = true
	acc.UseGoogleDrive = false
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID
	svc.Runtime[acc.ID] = core.NewAccountRuntimeState()

	var mu sync.Mutex
	var notices []string
	var deployedH3Variant string
	svc.NotifySender = func(title, body string) {
		mu.Lock()
		notices = append(notices, title+"|"+body)
		mu.Unlock()
	}

	fr := &fakeRunner{}
	fr.onShellOpts = func(cmd string, opts runner.RunOptions) runner.Result {
		switch {
		case strings.Contains(cmd, "usage"):
			return runner.Result{ExitCode: 0, Stdout: "Current balance: 800.0 compute units\nUsage rate: 2.33/hr\nActive assignments: 1\n"}
		case strings.Contains(cmd, "sessions"):
			return runner.Result{ExitCode: 0, Stdout: "[" + acc.SessionName + "] m-s-l4fb | Hardware: L4 | Shape: Standard | Variant: GPU\n"}
		case strings.Contains(cmd, "exec"):
			if strings.Contains(opts.Stdin, "DEPLOY_LAUNCHED") {
				re := regexp.MustCompile(`extra = json\.loads\(base64\.b64decode\("([^"]+)"\)\.decode\("utf-8"\)\)`)
				if m := re.FindStringSubmatch(opts.Stdin); len(m) == 2 {
					if rawEnv, err := base64.StdEncoding.DecodeString(m[1]); err == nil {
						var envMap map[string]string
						if json.Unmarshal(rawEnv, &envMap) == nil {
							mu.Lock()
							deployedH3Variant = envMap["H3_VARIANT"]
							mu.Unlock()
						}
					}
				}
				return runner.Result{ExitCode: 0, Stdout: "DEPLOY_LAUNCHED=1\n"}
			}
			return runner.Result{ExitCode: 0, Stdout: "NV=NVIDIA L4, 0, 23034, 0\nHEALTH=\nDEPLOY_ALIVE=0\n"}
		default:
			return runner.Result{ExitCode: 0}
		}
	}
	svc.Engine = colab.NewEngine(fr, svc.Vault)

	svc.handlePostAllocation(acc, "L4", true, false, core.AccL4)
	defer svc.Shutdown()

	// Original account config MUST still be H3VariantOriginal (31B)
	persisted, ok := svc.accountByID(acc.ID)
	if !ok || persisted.H3Variant != core.H3VariantOriginal {
		t.Fatalf("cross-model fallback must NOT mutate account H3Variant, got %+v", persisted.H3Variant)
	}
	rt := svc.StateFor(acc.ID)
	if !rt.SessionModelDowngraded || !rt.SessionFallbackUsed {
		t.Fatalf("expected SessionModelDowngraded=true and SessionFallbackUsed=true, got %+v", rt)
	}
	if !strings.Contains(rt.WorkloadDetail, "H3 Flash 轻量 GGUF") {
		t.Fatalf("expected temporary deploy detail to mention H3 Flash 轻量 GGUF, got %q", rt.WorkloadDetail)
	}
	mu.Lock()
	if deployedH3Variant != string(core.H3VariantFlashGGUF) {
		mu.Unlock()
		t.Fatalf("expected deployed H3_VARIANT=%q, got %q", core.H3VariantFlashGGUF, deployedH3Variant)
	}
	mu.Unlock()
	mu.Lock()
	if len(notices) == 0 || !strings.Contains(notices[0], "抢到保底 L4（已自动切轻量 GGUF）") {
		t.Fatalf("expected cross-model downgrade notification title, got %+v", notices)
	}
	mu.Unlock()

	// SwitchToLightGGUFAndStart updates H3Variant to flash_gguf, clears error, and triggers DeployNow
	svc.mu.Lock()
	rtOff := core.NewAccountRuntimeState()
	rtOff.LastError = "缺货"
	svc.Runtime[acc.ID] = rtOff
	svc.mu.Unlock()
	svc.SwitchToLightGGUFAndStart(acc.ID)
	afterGGUF, _ := svc.accountByID(acc.ID)
	if afterGGUF.H3Variant != core.H3VariantFlashGGUF {
		t.Fatalf("expected SwitchToLightGGUFAndStart to switch H3Variant to flash_gguf, got %v", afterGGUF.H3Variant)
	}
	if svc.StateFor(acc.ID).LastError != "" {
		t.Fatalf("expected SwitchToLightGGUFAndStart to clear error, got %q", svc.StateFor(acc.ID).LastError)
	}
	svc.CancelQueue(acc.ID)
}

type fakeInteractiveColabRunner struct {
	mu       sync.Mutex
	colabExe string
	mounted  bool
	cfURL    string
}

func (f *fakeInteractiveColabRunner) Run(_ context.Context, _ string, _ []string, _ runner.RunOptions) runner.Result {
	return runner.Result{}
}

func (f *fakeInteractiveColabRunner) RunShell(_ context.Context, shellCmd string, opts runner.RunOptions) runner.Result {
	f.mu.Lock()
	mounted := f.mounted
	cfURL := f.cfURL
	f.mu.Unlock()
	if strings.Contains(opts.Stdin, "DRIVE_MOUNTED=1") || strings.Contains(shellCmd, "DRIVE_MOUNTED=1") {
		if mounted {
			return runner.Result{ExitCode: 0, Stdout: "DRIVE_MOUNTED=1\n"}
		}
		return runner.Result{ExitCode: 0, Stdout: "DRIVE_MOUNTED=0\n"}
	}
	if strings.Contains(opts.Stdin, "CLOUDFLARED_URL=") || strings.Contains(shellCmd, "CLOUDFLARED_URL=") {
		if cfURL != "" {
			return runner.Result{ExitCode: 0, Stdout: "CLOUDFLARED_URL=" + cfURL + "\n"}
		}
		return runner.Result{ExitCode: 1, Stderr: "cloudflared unavailable"}
	}
	if strings.Contains(opts.Stdin, "CLOUDFLARED_STOPPED=1") {
		return runner.Result{ExitCode: 0, Stdout: "CLOUDFLARED_STOPPED=1\n"}
	}
	if strings.Contains(shellCmd, "'url'") || strings.Contains(shellCmd, " url ") {
		return runner.Result{ExitCode: 0, Stdout: "https://colab.research.google.com/drive/demo\n"}
	}
	return runner.Result{ExitCode: 0, Stdout: "DEPLOY_LAUNCHED=1\n"}
}

func (f *fakeInteractiveColabRunner) RunStreamingShell(_ context.Context, _ string, _ time.Duration, _ func(string)) runner.Result {
	return runner.Result{}
}

func (f *fakeInteractiveColabRunner) LookPath(name string) string {
	if name == "colab" {
		return f.colabExe
	}
	return ""
}

func TestActionPromptLifecycle_PersistentAutoShutdown_AndComfyFallback(t *testing.T) {
	// 1. ActionPrompt lifecycle for Drive Auth (open_url keeps modal, primary confirms, secondary skips)
	tmpDir := t.TempDir()
	fakeColab := filepath.Join(tmpDir, "colab")
	script := `#!/bin/sh
echo "REQUIRED: Google Drive Authorization needed"
echo "https://accounts.google.com/o/oauth2/auth?client_id=drive123"
echo "Press Enter to continue"
read line
exit 0
`
	if err := os.WriteFile(fakeColab, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cliFixture, err := runner.CLIPath(t.Context(), fakeColab)
	if err != nil {
		t.Fatal(err)
	}
	fr := &fakeInteractiveColabRunner{colabExe: cliFixture}

	svc := NewService(true)
	defer svc.Shutdown()
	svc.NotifySender = func(_, _ string) {}
	svc.Engine = colab.NewEngine(fr, svc.Vault)

	var openedMu sync.Mutex
	var openedURLs []string
	svc.URLOpener = func(u string) {
		openedMu.Lock()
		openedURLs = append(openedURLs, u)
		openedMu.Unlock()
	}

	acc := core.NewDefaultAccountProfile("DriveUser", "drive@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc.UseGoogleDrive = true
	acc.DeployRecipe = core.RecipeH3Video
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-drive"
	svc.Runtime[acc.ID] = rt

	var openedWinCount int
	svc.OnOpenMainWin = func(_ MainSection, _ bool) {
		openedMu.Lock()
		openedWinCount++
		openedMu.Unlock()
	}

	doneDeploy := make(chan struct{})
	go func() {
		defer close(doneDeploy)
		svc.launchVideoDeployFlow(acc)
	}()

	var prompt *core.UserActionPrompt
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if p := svc.CurrentActionPrompt(); p != nil && p.URL != "" {
			prompt = p
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if prompt == nil || prompt.Kind != core.PromptDriveAuth || !strings.Contains(prompt.URL, "accounts.google.com") {
		t.Fatalf("expected PromptDriveAuth with URL to pop up, got %+v", prompt)
	}
	if !strings.Contains(prompt.Message, "第 1 步") || !strings.Contains(prompt.Message, "第 2 步") || !strings.Contains(prompt.Message, "第 3 步") {
		t.Fatalf("expected clear 3-step instructions in PromptDriveAuth, got %q", prompt.Message)
	}
	if prompt.CancelLabel != "" || !strings.Contains(prompt.SecondaryLabel, "临时盘") || !strings.Contains(prompt.Message, "关机") || strings.Contains(prompt.Message, "90 秒") {
		t.Errorf("video auth must distinguish temporary storage from cancelling startup: %+v", prompt)
	}
	if !strings.Contains(prompt.Message, acc.Email) {
		t.Fatalf("expected account email in PromptDriveAuth, got %q", prompt.Message)
	}
	openedMu.Lock()
	winCount := openedWinCount
	openedMu.Unlock()
	if winCount == 0 {
		t.Fatal("expected main window brought to front for Drive auth prompt")
	}

	// open_url re-opens URL without dismissing modal
	svc.ResolveActionPrompt("open_url")
	if svc.CurrentActionPrompt() == nil {
		t.Fatal("open_url must not dismiss PromptDriveAuth modal")
	}
	openedMu.Lock()
	if len(openedURLs) < 2 {
		t.Fatalf("expected URLOpener called on popup and open_url, got %+v", openedURLs)
	}
	openedMu.Unlock()

	// primary proceeds and finishes mount
	fr.mu.Lock()
	fr.mounted = true
	fr.mu.Unlock()
	svc.ResolveActionPrompt("primary")
	if svc.CurrentActionPrompt() != nil {
		t.Fatal("primary must dismiss PromptDriveAuth modal")
	}
	<-doneDeploy
	svc.cancelDeployWatcher(acc.ID)

	// Skip branch ("secondary") after auth URL appears
	fr.mu.Lock()
	fr.mounted = false
	fr.mu.Unlock()
	svc.mu.Lock()
	rt = svc.Runtime[acc.ID]
	rt.DeployRunning = false
	svc.Runtime[acc.ID] = rt
	svc.mu.Unlock()

	acc.QueuePersistentMode = true
	doneSkip := make(chan struct{})
	go func() {
		defer close(doneSkip)
		svc.launchVideoDeployFlow(acc)
	}()
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if p := svc.CurrentActionPrompt(); p != nil && p.URL != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if p := svc.CurrentActionPrompt(); p == nil || p.URL == "" {
		t.Fatalf("expected second ready PromptDriveAuth before skip, got %+v", p)
	}
	if p := svc.CurrentActionPrompt(); p == nil || !strings.Contains(p.Message, "90 秒") || !strings.Contains(p.Message, "临时盘") {
		t.Errorf("persistent mode must explain the timeout before falling back: %+v", p)
	}
	svc.ResolveActionPrompt("secondary")
	<-doneSkip
	svc.cancelDeployWatcher(acc.ID)
	if p := svc.ViewState().Problem; p.ID != 0 {
		t.Fatalf("choosing temporary storage should not be reported as a failure: %+v", p)
	}
	if st := svc.StateFor(acc.ID); !st.DriveMountedKnown || st.DriveActuallyMounted || st.EffectiveOutputDir != "/content/output" {
		t.Fatalf("skipping Drive should keep the temporary output location visible: %q", st.EffectiveOutputDir)
	}

	svcPre := NewService(true)
	defer svcPre.Shutdown()
	svcPre.NotifySender = func(_, _ string) {}
	var preWinBrought int
	svcPre.OnOpenMainWin = func(_ MainSection, _ bool) { preWinBrought++ }
	preBlock := make(chan struct{})
	preScriptPushed := make(chan struct{}, 1)
	preRunner := &fakeRunner{
		onShell: func(cmd string) runner.Result {
			switch {
			case strings.Contains(cmd, "new"):
				<-preBlock
				return runner.Result{ExitCode: 0, Stdout: "allocated\n"}
			case strings.Contains(cmd, "usage"):
				return runner.Result{ExitCode: 0, Stdout: "Current balance: 100.00 compute units\nUsage rate: 1.87/hr\nActive assignments: 1\n"}
			case strings.Contains(cmd, "sessions"):
				return runner.Result{ExitCode: 0, Stdout: "[colab-tools] ep-pre-skip | Hardware: T4 | Shape: High-RAM | Variant: GPU\n"}
			case strings.Contains(cmd, "exec"):
				select {
				case preScriptPushed <- struct{}{}:
				default:
				}
				return runner.Result{ExitCode: 0, Stdout: "DEPLOY_LAUNCHED=1\n"}
			default:
				return runner.Result{ExitCode: 0}
			}
		},
	}
	svcPre.Engine = colab.NewEngine(preRunner, svcPre.Vault)
	preAcc := core.NewDefaultAccountProfile("EarlyDrive", "early@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	preAcc.SessionName = "colab-tools"
	preAcc.UseGoogleDrive = true
	svcPre.Settings.Accounts = []core.AccountProfile{preAcc}
	svcPre.Runtime[preAcc.ID] = core.NewAccountRuntimeState()
	svcPre.StartAccountSession(preAcc.ID)
	prePrompt := svcPre.CurrentActionPrompt()
	if prePrompt == nil || prePrompt.Kind != core.PromptDriveAuth || prePrompt.URL != "" || !strings.Contains(prePrompt.Message, "第 1 步") || !strings.Contains(prePrompt.Message, "early@example.com") {
		close(preBlock)
		t.Fatalf("expected immediate upfront preparing PromptDriveAuth on StartAccountSession, got %+v", prePrompt)
	}
	if preWinBrought == 0 {
		close(preBlock)
		t.Fatal("expected main window brought to front immediately on StartAccountSession")
	}
	svcPre.ResolveActionPrompt("secondary")
	if svcPre.CurrentActionPrompt() != nil {
		close(preBlock)
		t.Fatal("expected preparing prompt dismissed after choosing pure-cloud skip")
	}
	// Let allocation finish -> handlePostAllocation -> launchVideoDeployFlow must skip Drive mount cleanly!
	close(preBlock)
	select {
	case <-preScriptPushed:
	case <-time.After(3 * time.Second):
		t.Fatal("expected deploy script pushed directly without blocking on Drive auth after upfront skip")
	}
	if p := svcPre.CurrentActionPrompt(); p != nil {
		t.Fatalf("expected no re-prompt after skipping Drive during upfront preparing modal, got %+v", p)
	}
	if p := svcPre.ViewState().Problem; p.ID != 0 {
		t.Fatalf("an explicit skip before boot is not a drive error: %+v", p)
	}
	svcPre.cancelDeployWatcher(preAcc.ID)

	// 2. Persistent mode auto-enables AutoShutdownEnabled & populates PhaseQueuing
	pAcc := core.NewDefaultAccountProfile("NightGuard", "ng@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	pAcc.AutoShutdownEnabled = false
	pAcc.QueuePersistentMode = true
	pAcc.QueuePersistentMaxHours = 8
	svc.Settings.Accounts = append(svc.Settings.Accounts, pAcc)
	svc.Runtime[pAcc.ID] = core.NewAccountRuntimeState()

	blockQueue := make(chan struct{})
	qRunner := &fakeRunner{}
	qRunner.onShell = func(cmd string) runner.Result {
		if strings.Contains(cmd, "--gpu") {
			<-blockQueue
			return runner.Result{ExitCode: 1, Stderr: "503 Service Unavailable"}
		}
		if strings.Contains(cmd, "usage") {
			return runner.Result{ExitCode: 0, Stdout: "Current balance: 100.0 compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n"}
		}
		return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
	}
	svc.Engine = colab.NewEngine(qRunner, svc.Vault)
	svc.StartAccountSession(pAcc.ID)

	gotAcc, _ := svc.accountByID(pAcc.ID)
	if !gotAcc.AutoShutdownEnabled {
		t.Fatal("QueuePersistentMode must automatically enable AutoShutdownEnabled on start")
	}
	qRT := svc.StateFor(pAcc.ID)
	if !qRT.Phase.IsQueuing() || !qRT.Phase.QueuePersistent || qRT.Phase.QueueMaxHours != 8 {
		t.Fatalf("expected persistent PhaseQueuing metadata, got %+v", qRT.Phase)
	}
	tray := svc.TrayLiveStatus()
	if !tray.Queuing || !tray.QueuePersistent || tray.QueueMaxHours != 8 {
		t.Fatalf("expected persistent queue fields in TrayLiveStatus, got %+v", tray)
	}
	svc.CancelQueue(pAcc.ID)
	close(blockQueue)

	// 3. OpenComfyUI: SSH 2 failures NEVER open unauthenticated public cloudflared;
	// surfaces PromptComfyHelp with retry/redeploy options only.
	svcComfy := NewService(true)
	defer svcComfy.Shutdown()
	svcComfy.NotifySender = func(_, _ string) {}
	svcComfy.URLOpener = func(u string) {
		openedMu.Lock()
		openedURLs = append(openedURLs, u)
		openedMu.Unlock()
	}
	svcComfy.comfyTunnelWaitTimeout = 60 * time.Millisecond
	svcComfy.comfyRetryPause = 10 * time.Millisecond
	svcComfy.sshStarter = func(_ *runner.OSRunner, _ core.AccountProfile, _ int, _ int, _ string) (*exec.Cmd, *tunnelStderrBuffer, error) {
		buf := &tunnelStderrBuffer{}
		_, _ = buf.Write([]byte("Already-active SSH session (HTTP 429)"))
		cmd := exec.Command("sh", "-c", "exit 1")
		_ = cmd.Start()
		return cmd, buf, nil
	}

	svcComfy.Engine = colab.NewEngine(fr, svcComfy.Vault)
	svcComfy.Settings.Accounts = []core.AccountProfile{acc}
	svcComfy.Settings.SelectedAccountID = acc.ID

	openedMu.Lock()
	openedURLs = nil
	openedMu.Unlock()
	svcComfy.mu.Lock()
	rt = core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-ssh-fail"
	rt.ServerHealthy = true
	rt.DeployRunning = false
	rt.DeployFailed = false
	rt.SSHTunnelActive = false
	rt.ActiveSSHTunnelPort = nil
	svcComfy.Runtime[acc.ID] = rt
	svcComfy.mu.Unlock()

	svcComfy.OpenComfyUI(acc.ID)
	openedMu.Lock()
	openedAfterDefault := append([]string(nil), openedURLs...)
	openedMu.Unlock()
	if len(openedAfterDefault) != 0 {
		t.Fatalf("video mode must NEVER auto-open unauthenticated cloudflared URL, got %+v", openedAfterDefault)
	}
	if svcComfy.StateFor(acc.ID).ComfyOpening {
		t.Fatal("ComfyOpening must reset to false after OpenComfyUI finishes")
	}
	helpPrompt := svcComfy.CurrentActionPrompt()
	if helpPrompt == nil || helpPrompt.Kind != core.PromptComfyHelp || helpPrompt.SecondaryAction == "enable_cloudflared" {
		t.Fatalf("expected PromptComfyHelp without unauthenticated cloudflared option, got %+v", helpPrompt)
	}
	if strings.Contains(helpPrompt.Message, "8188") {
		t.Fatalf("PromptComfyHelp must avoid technical 8188 port jargon, got %q", helpPrompt.Message)
	}
}

func TestRequestConfirmStopAndResolveLifecycle(t *testing.T) {
	svc := NewService(true)
	defer svc.Shutdown()
	svc.NotifySender = func(_, _ string) {}

	acc := core.NewDefaultAccountProfile("ConfirmStop", "cs@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID
	svc.Runtime[acc.ID] = core.NewAccountRuntimeState()

	serverAlive := true
	stopCalls := 0
	var mu sync.Mutex
	fr := &fakeRunner{whoamiEmail: acc.Email}
	fr.onShell = func(cmd string) runner.Result {
		switch {
		case strings.Contains(cmd, "rm") || strings.Contains(cmd, "stop"):
			mu.Lock()
			stopCalls++
			serverAlive = false
			mu.Unlock()
			return runner.Result{ExitCode: 0}
		case strings.Contains(cmd, "usage"):
			return runner.Result{ExitCode: 0, Stdout: "Current balance: 800.0 compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n"}
		case strings.Contains(cmd, "sessions"):
			mu.Lock()
			alive := serverAlive
			mu.Unlock()
			if alive {
				return runner.Result{ExitCode: 0, Stdout: "[" + acc.SessionName + "] m-s-stop1 | Hardware: A100 | Shape: High-RAM | Variant: GPU\n"}
			}
			return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
		default:
			return runner.Result{ExitCode: 0}
		}
	}
	svc.Engine = colab.NewEngine(fr, svc.Vault)

	// 1. Offline / non-running phase must NOT open PromptConfirmStop
	svc.RequestConfirmStop(acc.ID)
	if svc.CurrentActionPrompt() != nil {
		t.Fatal("RequestConfirmStop must be ignored when account is not running")
	}

	// 2. Running phase opens PromptConfirmStop with expected GPU / duration / rate details
	svc.mu.Lock()
	rt := svc.Runtime[acc.ID]
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "m-s-stop1"
	rt.ActiveHardware = "A100"
	rt.GPUName = "NVIDIA A100"
	rt.SessionUptimeSec = 3661 // 01:01:01
	rt.CURatePerHour = 12.0
	svc.Runtime[acc.ID] = rt
	svc.mu.Unlock()

	svc.RequestConfirmStop(acc.ID)
	prompt := svc.CurrentActionPrompt()
	if prompt == nil || prompt.Kind != core.PromptConfirmStop {
		t.Fatalf("expected PromptConfirmStop, got %+v", prompt)
	}
	if !strings.Contains(prompt.Title, "A100") ||
		!strings.Contains(prompt.Message, "01:01:01") ||
		!strings.Contains(prompt.Message, "12.00 CU/h") ||
		prompt.PrimaryLabel != "确认关机止损" ||
		prompt.CancelLabel != "继续运行" {
		t.Fatalf("unexpected PromptConfirmStop payload: %+v", prompt)
	}

	// 3. Cancel closes prompt without triggering stop
	svc.ResolveActionPrompt("cancel")
	if svc.CurrentActionPrompt() != nil {
		t.Fatal("cancel must dismiss PromptConfirmStop")
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	callsAfterCancel := stopCalls
	mu.Unlock()
	if callsAfterCancel != 0 || !svc.StateFor(acc.ID).Phase.IsRunning() {
		t.Fatalf("cancel must not stop session, stopCalls=%d phase=%+v", callsAfterCancel, svc.StateFor(acc.ID).Phase)
	}

	// 4. Primary closes prompt and triggers StopAccountSession with verification to PhaseOffline
	svc.RequestConfirmStop(acc.ID)
	if svc.CurrentActionPrompt() == nil {
		t.Fatal("expected PromptConfirmStop before primary confirm")
	}
	svc.ResolveActionPrompt("primary")
	if svc.CurrentActionPrompt() != nil {
		t.Fatal("primary must dismiss PromptConfirmStop immediately")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if svc.StateFor(acc.ID).Phase.Kind == core.PhaseOffline {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := svc.StateFor(acc.ID); got.Phase.Kind != core.PhaseOffline {
		t.Fatalf("expected PhaseOffline after primary confirm stop, got %+v", got.Phase)
	}
	mu.Lock()
	callsAfterPrimary := stopCalls
	mu.Unlock()
	if callsAfterPrimary == 0 {
		t.Fatal("expected StopAccountSession to execute CLI stop command")
	}
}

func TestUpdateAccountRespectsPersistentHoursAndSyncsIdle(t *testing.T) {
	svc := NewService(true)
	acc := core.NewDefaultAccountProfile("Normalize", "norm@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	svc.Settings.Accounts = []core.AccountProfile{acc}

	dirty := acc
	dirty.DeployRecipe = core.RecipeH3Video
	dirty.EnableLLMModule = false
	dirty.UseGoogleDrive = true
	dirty.QueuePersistentMode = true
	dirty.QueuePersistentMaxHours = 12
	dirty.AutoShutdownEnabled = false
	dirty.IdleTimeoutMinutes = 15

	svc.UpdateAccount(dirty)
	got, ok := svc.accountByID(acc.ID)
	if !ok {
		t.Fatal("expected account to exist after UpdateAccount")
	}
	if got.QueuePersistentMaxHours != 12 || !got.AutoShutdownEnabled {
		t.Fatalf("expected persistent mode to preserve maxHours=12 and enable AutoShutdownEnabled, got maxHours=%d autoShut=%v", got.QueuePersistentMaxHours, got.AutoShutdownEnabled)
	}
	if got.IdleTimeoutMinutes != 15 {
		t.Fatalf("expected IdleTimeoutMinutes=15, got %d", got.IdleTimeoutMinutes)
	}
	if eff := core.EffectiveIdleTimeoutMinutes(got); eff != 15 {
		t.Fatalf("expected EffectiveIdleTimeoutMinutes=15, got %d", eff)
	}
}

func TestOpenWorkloadWebUIAutoSSHTunnel(t *testing.T) {
	svc := NewService(true)
	defer svc.Shutdown()
	svc.NotifySender = func(_, _ string) {}
	svc.comfyTunnelWaitTimeout = 2 * time.Second

	acc := core.NewDefaultAccountProfile("WebUIUser", "webui@example.com", core.TierColabPro, core.AuthSystemDefaultOAuth2)
	acc.DeployRecipe = core.RecipeNone
	acc.WorkloadKind = core.WorkloadGeneral
	acc.EnableLLMModule = false
	acc.RemoteServicePort = 8888
	acc.Sanitize()

	// Reserve a local free port for test, close it right before startSSHTunnelInternal picks it, then listen inside sshStarter
	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	targetPort := probeLn.Addr().(*net.TCPAddr).Port
	_ = probeLn.Close()

	acc.LocalSSHTunnelPort = targetPort
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID

	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-webui-1"
	rt.CUBalance = 100
	svc.Runtime[acc.ID] = rt

	var lnMu sync.Mutex
	var mockTunnelLn net.Listener
	defer func() {
		lnMu.Lock()
		if mockTunnelLn != nil {
			_ = mockTunnelLn.Close()
		}
		lnMu.Unlock()
	}()

	svc.sshStarter = func(_ *runner.OSRunner, _ core.AccountProfile, localPort, _ int, _ string) (*exec.Cmd, *tunnelStderrBuffer, error) {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", localPort))
		if err != nil {
			return nil, nil, err
		}
		lnMu.Lock()
		mockTunnelLn = ln
		lnMu.Unlock()
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				_ = c.Close()
			}
		}()
		cmd := exec.Command("sh", "-c", "sleep 5")
		if err := cmd.Start(); err != nil {
			return nil, nil, err
		}
		return cmd, &tunnelStderrBuffer{}, nil
	}

	var openedMu sync.Mutex
	var openedURLs []string
	svc.URLOpener = func(u string) {
		openedMu.Lock()
		openedURLs = append(openedURLs, u)
		openedMu.Unlock()
	}

	svc.OpenWorkloadWebUI(acc.ID)

	wantURL := fmt.Sprintf("http://127.0.0.1:%d", targetPort)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		openedMu.Lock()
		gotLen := len(openedURLs)
		openedMu.Unlock()
		if gotLen > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	openedMu.Lock()
	var gotURL string
	if len(openedURLs) > 0 {
		gotURL = openedURLs[0]
	}
	openedMu.Unlock()
	if gotURL != wantURL {
		t.Fatalf("expected OpenWorkloadWebUI to auto-tunnel and open %q, got %v", wantURL, openedURLs)
	}
	if !svc.StateFor(acc.ID).SSHTunnelActive {
		t.Fatal("expected SSHTunnelActive=true after auto-tunnel")
	}
}

func TestReviewFixesDeployPreLaunchStopCancelAndQueueRace(t *testing.T) {
	// 1. DeployPreLaunch protects active Drive-auth preparation from healthy old ComfyUI telemetry,
	// and StopAccountSession immediately cancels the pending Drive-auth deploy flow without pushing script.
	svc := NewService(true)
	defer svc.Shutdown()
	svc.NotifySender = func(_, _ string) {}

	var scriptPushed int
	var mu sync.Mutex
	shimDir := t.TempDir()
	shimColab := filepath.Join(shimDir, "colab")
	shimBody := "#!/bin/sh\necho 'REQUIRED: Google Drive Authorization needed'\necho 'https://accounts.google.com/o/oauth2/auth?test=1'\necho 'Press Enter after authorizing'\nread line\nexit 0\n"
	if err := os.WriteFile(shimColab, []byte(shimBody), 0o755); err != nil {
		t.Fatal(err)
	}
	cliFixture, err := runner.CLIPath(t.Context(), shimColab)
	if err != nil {
		t.Fatal(err)
	}
	fr := &fakeRunner{colabPath: cliFixture}
	fr.onShellOpts = func(cmd string, opts runner.RunOptions) runner.Result {
		if strings.Contains(opts.Stdin, "colab-tools-deploy.sh") && strings.Contains(opts.Stdin, "DEPLOY_LAUNCHED=1") {
			mu.Lock()
			scriptPushed++
			mu.Unlock()
			return runner.Result{ExitCode: 0, Stdout: "DEPLOY_LAUNCHED=1\n"}
		}
		if strings.Contains(opts.Stdin, "DRIVE_MOUNTED=1") {
			return runner.Result{ExitCode: 0, Stdout: "DRIVE_MOUNTED=0\n"}
		}
		if strings.Contains(cmd, "exec") {
			return runner.Result{ExitCode: 0, Stdout: "COMFY_QUEUE={\"queue_running\":[],\"queue_pending\":[]}\nHEALTH=ok\nDEPLOY_ALIVE=0\n"}
		}
		if strings.Contains(cmd, "stop") {
			return runner.Result{ExitCode: 0, Stdout: "Stopped.\n"}
		}
		if strings.Contains(cmd, "usage") {
			return runner.Result{ExitCode: 0, Stdout: "Current balance: 95.0 compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n"}
		}
		if strings.Contains(cmd, "sessions") {
			return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
		}
		return runner.Result{ExitCode: 0}
	}
	svc.Engine = colab.NewEngine(fr, svc.Vault)

	acc := core.NewDefaultAccountProfile("ReDeployUser", "redeploy@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	fr.whoamiEmail = acc.Email
	acc.UseGoogleDrive = true
	acc.DeployRecipe = core.RecipeH3Video
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID
	savedAcc := acc

	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-live-1"
	rt.ServerHealthy = true
	svc.Runtime[acc.ID] = rt

	deployDone := make(chan struct{})
	go func() {
		defer close(deployDone)
		svc.launchVideoDeployFlow(savedAcc)
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if p := svc.CurrentActionPrompt(); p != nil && p.URL != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if p := svc.CurrentActionPrompt(); p == nil || p.Kind != core.PromptDriveAuth || p.URL == "" {
		t.Fatalf("expected PromptDriveAuth during redeploy, got %+v", p)
	}

	// Telemetry arrives while old ComfyUI is still healthy -> must NOT clear DeployRunning during DeployPreLaunch!
	svc.fetchAndApplyTelemetry(savedAcc, "ep-live-1")
	midState := svc.StateFor(acc.ID)
	if !midState.DeployRunning || !midState.DeployPreLaunch {
		t.Fatalf("expected DeployRunning & DeployPreLaunch to stay true against old healthy service, got %+v", midState)
	}

	// Stopping the session while PromptDriveAuth is open must dismiss modal and abort launchVideoDeployFlow without pushing script
	svc.StopAccountSession(acc.ID, "", "")
	select {
	case <-deployDone:
	case <-time.After(3 * time.Second):
		t.Fatal("expected launchVideoDeployFlow to abort promptly when StopAccountSession runs")
	}
	if svc.CurrentActionPrompt() != nil {
		t.Fatalf("expected PromptDriveAuth to be cleared on StopAccountSession, got %+v", svc.CurrentActionPrompt())
	}
	mu.Lock()
	pushed := scriptPushed
	mu.Unlock()
	if pushed != 0 {
		t.Fatalf("expected 0 deploy scripts pushed after StopAccountSession, got %d", pushed)
	}

	// 2. CancelQueue racing with an in-flight `colab new` success must NOT trigger auto-deploy, while surfacing live instance
	svcQ := NewService(true)
	defer svcQ.Shutdown()
	svcQ.NotifySender = func(_, _ string) {}
	var opened int
	svcQ.URLOpener = func(_ string) {
		mu.Lock()
		opened++
		mu.Unlock()
	}

	newStarted := make(chan struct{})
	allowNewFinish := make(chan struct{})
	var allocated bool
	qr := &fakeRunner{}
	qr.onShell = func(cmd string) runner.Result {
		if strings.Contains(cmd, "new") && strings.Contains(cmd, "--gpu") {
			select {
			case <-newStarted:
			default:
				close(newStarted)
			}
			<-allowNewFinish
			mu.Lock()
			allocated = true
			mu.Unlock()
			return runner.Result{ExitCode: 0, Stdout: "Created session.\n"}
		}
		if strings.Contains(cmd, "usage") {
			mu.Lock()
			isUp := allocated
			mu.Unlock()
			if isUp {
				return runner.Result{ExitCode: 0, Stdout: "Current balance: 200.0 compute units\nUsage rate: 7.00/hr\nActive assignments: 1\n"}
			}
			return runner.Result{ExitCode: 0, Stdout: "Current balance: 200.0 compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n"}
		}
		if strings.Contains(cmd, "sessions") {
			mu.Lock()
			isUp := allocated
			mu.Unlock()
			if isUp {
				return runner.Result{ExitCode: 0, Stdout: "[" + acc.SessionName + "] m-s-raced | Hardware: G4 | Shape: High-RAM | Variant: GPU\n"}
			}
			return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
		}
		if strings.Contains(cmd, "DEPLOY_LAUNCHED") {
			mu.Lock()
			scriptPushed++
			mu.Unlock()
		}
		return runner.Result{ExitCode: 0}
	}
	svcQ.Engine = colab.NewEngine(qr, svcQ.Vault)
	qAcc := acc
	qAcc.UseGoogleDrive = false
	svcQ.Settings.Accounts = []core.AccountProfile{qAcc}
	svcQ.Settings.SelectedAccountID = qAcc.ID
	svcQ.Runtime[qAcc.ID] = core.NewAccountRuntimeState()

	svcQ.StartAccountSession(qAcc.ID)
	<-newStarted
	svcQ.CancelQueue(qAcc.ID)
	close(allowNewFinish)

	// Wait briefly for runPoliteQueue goroutine to settle
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !svcQ.StateFor(qAcc.ID).Phase.IsRunning() {
		time.Sleep(20 * time.Millisecond)
	}
	qState := svcQ.StateFor(qAcc.ID)
	if !qState.Phase.IsRunning() || qState.ActiveEndpoint != "m-s-raced" {
		t.Fatalf("expected cancelled-but-allocated instance to remain visible as running for billing safety, got %+v", qState)
	}
	if qState.DeployRunning {
		t.Fatalf("cancelled queue must NOT start automatic video deployment, got %+v", qState)
	}
	mu.Lock()
	gotOpened := opened
	mu.Unlock()
	if gotOpened != 0 {
		t.Fatalf("cancelled queue must NOT auto-open ComfyUI browser, got %d opens", gotOpened)
	}
}

func TestStopSessionFlushesWorkspaceAndOpenCloudTerminal(t *testing.T) {
	svc := NewService(true)
	defer svc.Shutdown()
	svc.NotifySender = func(_, _ string) {}

	var mu sync.Mutex
	var events []string
	var serverAlive = true
	fr := &fakeRunner{}
	fr.onShellOpts = func(cmd string, opts runner.RunOptions) runner.Result {
		switch {
		case strings.Contains(cmd, "exec") && strings.Contains(opts.Stdin, "colab-tools-flush.py"):
			mu.Lock()
			events = append(events, "flush")
			mu.Unlock()
			return runner.Result{ExitCode: 1, Stderr: "transient flush timeout"} // best-effort must never block stop
		case strings.Contains(cmd, "stop"):
			mu.Lock()
			events = append(events, "stop")
			serverAlive = false
			mu.Unlock()
			return runner.Result{ExitCode: 0, Stdout: "Stopped.\n"}
		case strings.Contains(cmd, "usage"):
			return runner.Result{ExitCode: 0, Stdout: "Current balance: 150.0 compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n"}
		case strings.Contains(cmd, "sessions"):
			mu.Lock()
			up := serverAlive
			mu.Unlock()
			if up {
				return runner.Result{ExitCode: 0, Stdout: "[colab-flush] ep-flush | Hardware: A100 | Shape: High-RAM | Variant: GPU\n"}
			}
			return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
		default:
			return runner.Result{ExitCode: 0}
		}
	}
	svc.Engine = colab.NewEngine(fr, svc.Vault)
	svc.OSRunner = nil // Isolate unit test from host colab CLI installation.

	acc := core.NewDefaultAccountProfile("FlushAcc", "flush@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	fr.whoamiEmail = acc.Email
	acc.SessionName = "colab-flush"
	acc.UseGoogleDrive = true
	acc.DeployRecipe = core.RecipeH3Video
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-flush"
	svc.Runtime[acc.ID] = rt

	var termCmds []string
	svc.terminalOpener = func(shellCmd string) error {
		mu.Lock()
		termCmds = append(termCmds, shellCmd)
		mu.Unlock()
		return nil
	}

	// OpenCloudTerminal opens terminal for paid running account
	svc.OpenCloudTerminal(acc.ID)
	mu.Lock()
	gotTerms := len(termCmds)
	firstTerm := ""
	if gotTerms > 0 {
		firstTerm = termCmds[0]
	}
	mu.Unlock()
	if gotTerms != 1 || !strings.Contains(firstTerm, "ssh") || !strings.Contains(firstTerm, acc.SessionName) {
		t.Fatalf("expected OpenCloudTerminal to invoke ssh command for %q, got %+v", acc.SessionName, termCmds)
	}

	// Free tier must be blocked with plain hint without launching terminal
	freeAcc := core.NewDefaultAccountProfile("FreeAcc", "free@example.com", core.TierFree, core.AuthSystemDefaultOAuth2)
	svc.Settings.Accounts = append(svc.Settings.Accounts, freeAcc)
	freeRT := core.NewAccountRuntimeState()
	freeRT.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	freeRT.CUBalance = 0
	svc.Runtime[freeAcc.ID] = freeRT
	svc.OpenCloudTerminal(freeAcc.ID)
	mu.Lock()
	afterFree := len(termCmds)
	mu.Unlock()
	if afterFree != 1 {
		t.Fatalf("free tier OpenCloudTerminal must not launch terminal, got %d calls", afterFree)
	}
	if p := svc.ViewState().Problem; !strings.Contains(p.Title, "免费版") || !svc.DismissProblem(p.ID) {
		t.Fatalf("missing free tier explanation: %+v", p)
	}

	var notices []string
	svc.NotifySender = func(title, body string) {
		mu.Lock()
		notices = append(notices, title+": "+body)
		mu.Unlock()
	}

	// Isolated ADC account without vault credentials must abort OpenCloudTerminal (never fall back to default ADC)
	isoAcc := core.NewDefaultAccountProfile("IsoAcc", "iso@example.com", core.TierColabPro, core.AuthIsolatedVaultADC)
	isoAcc.SessionName = "colab-iso"
	svc.Settings.Accounts = append(svc.Settings.Accounts, isoAcc)
	isoRT := core.NewAccountRuntimeState()
	isoRT.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	isoRT.CUBalance = 80
	svc.Runtime[isoAcc.ID] = isoRT
	svc.OpenCloudTerminal(isoAcc.ID)
	mu.Lock()
	afterIsoMissing := len(termCmds)
	mu.Unlock()
	if afterIsoMissing != 1 {
		t.Fatalf("isolated ADC account with missing credentials must NOT launch terminal, got %d calls", afterIsoMissing)
	}
	credentialProblem := svc.ViewState().Problem
	if !strings.Contains(credentialProblem.Message, "凭据") {
		t.Fatalf("expected credential error for missing isolated ADC, got %+v", credentialProblem)
	}
	svc.DismissProblem(credentialProblem.ID)

	// StopAccountSession triggers flush BEFORE stop, still stops on flush error, and notifies user of flush failure
	svc.StopAccountSession(acc.ID, "", "测试关机")
	mu.Lock()
	gotEvents := append([]string(nil), events...)
	gotNotices := append([]string(nil), notices...)
	mu.Unlock()
	if len(gotEvents) < 2 || gotEvents[0] != "flush" || gotEvents[1] != "stop" {
		t.Fatalf("expected [flush stop] sequence, got %+v", gotEvents)
	}
	if svc.StateFor(acc.ID).Phase.Kind != core.PhaseOffline {
		t.Fatalf("expected PhaseOffline after stop even when flush failed, got %+v", svc.StateFor(acc.ID).Phase)
	}
	if p := svc.ViewState().Problem; !strings.Contains(p.Title, "工作流最终同步未完成") || !strings.Contains(p.Message, "确认关机") {
		t.Fatalf("expected separate flush and stop outcomes, got %+v", p)
	}
	hasFlushNotice := false
	for _, n := range gotNotices {
		if strings.Contains(n, "工作流最终同步未完成") {
			hasFlushNotice = true
			break
		}
	}
	if !hasFlushNotice {
		t.Fatalf("expected notification when pre-stop flush fails, got %+v", gotNotices)
	}

	// Verify sshControlSocketPath isolation & macOS <104-byte safety
	p1 := sshControlSocketPath("acc-1", "sess-a")
	p2 := sshControlSocketPath("acc-2", "sess-a")
	if p1 == p2 {
		t.Fatalf("socket paths must be isolated across accounts: %q", p1)
	}
	if p1 != "" && len(p1) >= 60 {
		t.Fatalf("unix socket path too long (%d bytes): %q", len(p1), p1)
	}
}

func TestV0320SafetyGuardsLedgerRecoveryAndDriveOutputs(t *testing.T) {
	// 1. StopAccountManagedSessions scopes strictly to target account (never touches other accounts)
	svc := NewService(true)
	defer svc.Shutdown()
	svc.NotifySender = func(_, _ string) {}

	acc1 := core.NewDefaultAccountProfile("Acc1", "acc1@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc1.SessionName = "sess-one"
	acc1.DriveOutputDir = "/content/drive/MyDrive/MyStudio/outputs"
	acc2 := core.NewDefaultAccountProfile("Acc2", "acc2@example.com", core.TierColabPro, core.AuthSystemDefaultOAuth2)
	acc2.SessionName = "sess-two"
	svc.Settings.Accounts = []core.AccountProfile{acc1, acc2}
	svc.Settings.SelectedAccountID = acc1.ID

	rt1 := core.NewAccountRuntimeState()
	rt1.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt1.ActiveEndpoint = "ep-1"
	rt1.Sessions = []core.ColabSessionItem{
		{Name: "sess-one", Endpoint: "ep-1", Hardware: "A100"},
		{Name: "sess-one-extra", Endpoint: "ep-1b", Hardware: "L4"},
	}
	rt2 := core.NewAccountRuntimeState()
	rt2.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt2.ActiveEndpoint = "ep-2"
	rt2.Sessions = []core.ColabSessionItem{{Name: "sess-two", Endpoint: "ep-2", Hardware: "L4"}}
	svc.Runtime[acc1.ID] = rt1
	svc.Runtime[acc2.ID] = rt2

	var mu sync.Mutex
	var stoppedCmds []string
	fr := &fakeRunner{whoamiEmail: acc1.Email}
	fr.onShell = func(cmd string) runner.Result {
		switch {
		case strings.Contains(cmd, "stop"):
			mu.Lock()
			stoppedCmds = append(stoppedCmds, cmd)
			mu.Unlock()
			return runner.Result{ExitCode: 0, Stdout: "Stopped.\n"}
		case strings.Contains(cmd, "usage"):
			return runner.Result{ExitCode: 0, Stdout: "Current balance: 100.0 compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n"}
		case strings.Contains(cmd, "sessions"):
			return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
		default:
			return runner.Result{ExitCode: 0}
		}
	}
	svc.Engine = colab.NewEngine(fr, svc.Vault)

	svc.StopAccountManagedSessions(acc1.ID)
	mu.Lock()
	cmds := append([]string(nil), stoppedCmds...)
	mu.Unlock()
	if len(cmds) != 2 {
		t.Fatalf("expected exactly 2 stops for acc1 (primary + extra), got %+v", cmds)
	}
	for _, c := range cmds {
		if strings.Contains(c, "sess-two") {
			t.Fatalf("StopAccountManagedSessions must never touch acc2 session, got %q", c)
		}
	}
	if !svc.StateFor(acc2.ID).Phase.IsRunning() {
		t.Fatal("acc2 must remain untouched and running")
	}

	// 2. RequestConfirmRemoveAccount prompts for running acc2, and removes idle acc1 directly
	svc.RequestConfirmRemoveAccount(acc2.ID)
	rmPrompt := svc.CurrentActionPrompt()
	if rmPrompt == nil || rmPrompt.Kind != core.PromptConfirmRemoveAccount || rmPrompt.AccountID != acc2.ID {
		t.Fatalf("expected PromptConfirmRemoveAccount for running acc2, got %+v", rmPrompt)
	}
	svc.ResolveActionPrompt("cancel")
	if _, ok := svc.accountByID(acc2.ID); !ok {
		t.Fatal("cancel must keep running acc2")
	}

	// 3. RequestConfirmQuit prompts when acc2 is running; secondary invokes quit callback without stopping
	quitCalled := false
	svc.RequestConfirmQuit(func() { quitCalled = true })
	qPrompt := svc.CurrentActionPrompt()
	if qPrompt == nil || qPrompt.Kind != core.PromptConfirmQuit {
		t.Fatalf("expected PromptConfirmQuit when GPU running, got %+v", qPrompt)
	}
	svc.ResolveActionPrompt("secondary")
	if !quitCalled {
		t.Fatal("expected secondary action on PromptConfirmQuit to invoke quit callback")
	}

	// 4. OpenDriveOutputs honors custom DriveOutputDir and authuser email
	var openedDriveURL string
	svc.URLOpener = func(u string) { openedDriveURL = u }
	svc.OpenDriveOutputs(acc1.ID)
	if !strings.Contains(openedDriveURL, "q=MyStudio") || !strings.Contains(openedDriveURL, "authuser=acc1%40example.com") {
		t.Fatalf("unexpected Drive URL: %q", openedDriveURL)
	}

	// 5. Watchdog temp-output guard defers auto-shutdown when Drive is unmounted and temp videos exist
	now := time.Now()
	svc.mu.Lock()
	acc2Mod := acc2
	acc2Mod.UseGoogleDrive = true
	acc2Mod.EnableLLMModule = false
	acc2Mod.AutoShutdownEnabled = true
	acc2Mod.IdleTimeoutMinutes = 10
	svc.Settings.Accounts = []core.AccountProfile{acc1, acc2Mod}
	rt2Guard := svc.Runtime[acc2.ID]
	rt2Guard.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt2Guard.DriveMountedKnown = true
	rt2Guard.DriveActuallyMounted = false
	rt2Guard.RenderedVideoCount = 2
	rt2Guard.SignalSource = core.SignalSourceComfyQueue
	rt2Guard.ActivitySignal = core.ActivitySignal{Kind: core.SignalIdle, ObservedAt: now}
	rt2Guard.IdleSeconds = 600 // hits 10m threshold
	svc.Runtime[acc2.ID] = rt2Guard
	svc.mu.Unlock()

	svc.handleOneSecondTick(now)
	if !svc.StateFor(acc2.ID).WatchdogDeferredForTempOutputs {
		t.Fatal("expected watchdog to defer shutdown when temp disk holds rendered videos")
	}
	if p := svc.CurrentActionPrompt(); p == nil || p.Kind != core.PromptTempOutputGuard {
		t.Fatalf("expected PromptTempOutputGuard, got %+v", p)
	}

	// 6. Single HistoryStore InFlight recovery on restart (resume live endpoint + backfill dead endpoint)
	dir := t.TempDir()
	histPath := filepath.Join(dir, "history.json")
	started := now.Add(-30 * time.Minute)
	sampleLive := now.Add(-5 * time.Minute)
	sampleDead := now.Add(-2 * time.Minute)
	store := core.LoadHistoryStore(histPath)
	if err := store.UpsertInFlight(core.HistoryRecord{
		ID:                 "sess-live-1",
		AccountID:          "acc-live",
		AccountName:        "Live",
		SessionName:        "s-live",
		Endpoint:           "ep-live-keep",
		Hardware:           "A100",
		StartedAt:          started,
		ConsumedCU:         6.0,
		StartBalance:       200.0,
		StartBalanceValid:  true,
		MeasuredSingleRate: 12.0,
		LastSampleAt:       &sampleLive,
		LastUptimeSec:      1500,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertInFlight(core.HistoryRecord{
		ID:                 "sess-dead-1",
		AccountID:          "acc-dead",
		AccountName:        "Dead",
		SessionName:        "s-dead",
		Endpoint:           "ep-dead-gone",
		Hardware:           "L4",
		StartedAt:          started,
		ConsumedCU:         1.0,
		MeasuredSingleRate: 2.0,
		LastSampleAt:       &sampleDead,
		LastUptimeSec:      1680,
	}); err != nil {
		t.Fatal(err)
	}
	svcR := NewService(true)
	defer svcR.Shutdown()
	svcR.History = core.LoadHistoryStore(histPath)
	inFlightMap := svcR.History.InFlightByAccount()
	aLive := core.NewDefaultAccountProfile("Live", "live@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	aLive.ID = "acc-live"
	aLive.SessionName = "s-live"
	aDead := core.NewDefaultAccountProfile("Dead", "dead@example.com", core.TierColabPro, core.AuthSystemDefaultOAuth2)
	aDead.ID = "acc-dead"
	aDead.SessionName = "s-dead"
	svcR.Settings.Accounts = []core.AccountProfile{aLive, aDead}
	svcR.Runtime[aLive.ID] = core.NewAccountRuntimeState()
	svcR.Runtime[aDead.ID] = core.NewAccountRuntimeState()

	liveIF := inFlightMap[aLive.ID]
	deadIF := inFlightMap[aDead.ID]
	svcR.mu.Lock()
	_, isLiveRun, closedLive, nextLiveIF := svcR.applyServerSnapshotLocked(aLive.ID, aLive, &colab.UsageSnapshot{Balance: 193.0, RatePerHour: 12.0, ActiveAssignments: 1}, []core.ColabSessionItem{{Name: "s-live", Endpoint: "ep-live-keep", Hardware: "A100"}}, &liveIF, now, false, "")
	_, isDeadRun, closedDead, _ := svcR.applyServerSnapshotLocked(aDead.ID, aDead, &colab.UsageSnapshot{Balance: 98.0, RatePerHour: 0, ActiveAssignments: 0}, nil, &deadIF, now, false, "")
	svcR.mu.Unlock()
	if !isLiveRun || closedLive != nil || nextLiveIF == nil {
		t.Fatalf("expected live endpoint resumed without closing, isLiveRun=%v closed=%+v nextIF=%+v", isLiveRun, closedLive, nextLiveIF)
	}
	resumedRT := svcR.StateFor(aLive.ID)
	if resumedRT.SessionEstimatedCU < 6.9 || resumedRT.SessionStartBalance != 200.0 || resumedRT.SessionAdopted {
		t.Fatalf("expected seamless HistoryStore InFlight resumption, got estCU=%.2f startBal=%.2f adopted=%v", resumedRT.SessionEstimatedCU, resumedRT.SessionStartBalance, resumedRT.SessionAdopted)
	}
	if isDeadRun || closedDead == nil || closedDead.Endpoint != "ep-dead-gone" || closedDead.ConsumedCU < 0.99 || closedDead.BillingBasis != core.BillingEstimated {
		t.Fatalf("expected dead in-flight record backfilled as BillingEstimated, got run=%v rec=%+v", isDeadRun, closedDead)
	}
}

func TestV0320CodexReviewFixesStopGuardPromptIDAndTempDir(t *testing.T) {
	// 1. Stop failure must NOT remove account or invoke quit callback
	svc := NewService(true)
	defer svc.Shutdown()
	svc.NotifySender = func(_, _ string) {}

	acc := core.NewDefaultAccountProfile("GuardAcc", "guard@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc.SessionName = "sess-guard"
	acc.UseGoogleDrive = true
	acc.AutoShutdownEnabled = true
	acc.IdleTimeoutMinutes = 10
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID

	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-guard-1"
	rt.Sessions = []core.ColabSessionItem{{Name: "sess-guard", Endpoint: "ep-guard-1", Hardware: "A100"}}
	svc.Runtime[acc.ID] = rt

	fr := &fakeRunner{whoamiEmail: acc.Email}
	fr.onShell = func(cmd string) runner.Result {
		switch {
		case strings.Contains(cmd, "stop"):
			return runner.Result{ExitCode: 1, Stderr: "transient stop error"}
		case strings.Contains(cmd, "usage"):
			return runner.Result{ExitCode: 0, Stdout: "Current balance: 100.0 compute units\nUsage rate: 12.00/hr\nActive assignments: 1\n"}
		case strings.Contains(cmd, "sessions"):
			// Server still reports session alive!
			return runner.Result{ExitCode: 0, Stdout: "[sess-guard] ep-guard-1 | Hardware: A100 | Shape: High-RAM | Variant: GPU\n"}
		default:
			return runner.Result{ExitCode: 0}
		}
	}
	svc.Engine = colab.NewEngine(fr, svc.Vault)

	// Remove with primary ("先停机再移除") must keep account when stop verification fails
	svc.RequestConfirmRemoveAccount(acc.ID)
	pRm := svc.CurrentActionPrompt()
	if pRm == nil || pRm.Kind != core.PromptConfirmRemoveAccount {
		t.Fatalf("expected PromptConfirmRemoveAccount, got %+v", pRm)
	}
	// Stale prompt ID click must be ignored
	svc.ResolveActionPromptByID("wrong-id", "secondary")
	if svc.CurrentActionPrompt() == nil {
		t.Fatal("stale prompt ID must NOT resolve active prompt")
	}
	waitForStopResult := func(message string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			vs := svc.ViewState()
			p := vs.Problem
			if p.ID != 0 {
				if vs.ProblemCount != 1 || !strings.Contains(p.Message, message) || !strings.Contains(p.Message, "扣点") || !strings.Contains(p.Message, "Colab") {
					t.Fatalf("expected one explanation including %q, billing and recovery: %+v (%d)", message, p, vs.ProblemCount)
				}
				svc.DismissProblem(p.ID)
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("stop verification did not finish: %+v", p)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	svc.ResolveActionPromptByID(pRm.ID, "primary")
	waitForStopResult("已保留账号配置")
	if _, stillExists := svc.accountByID(acc.ID); !stillExists {
		t.Fatal("account must NOT be removed when StopAccountManagedSessions fails to verify offline")
	}

	// Quit with primary ("先全部关机再退出") must NOT invoke quitFn when stop fails
	var quitCalled bool
	svc.RequestConfirmQuit(func() { quitCalled = true })
	pQuit := svc.CurrentActionPrompt()
	svc.ResolveActionPromptByID(pQuit.ID, "primary")
	waitForStopResult("已暂缓退出")
	if quitCalled {
		t.Fatal("quit callback must NOT fire when StopAllManagedSessions fails to verify offline")
	}

	// 2. Endpoint-bound PromptConfirmStop refuses to stop a newer replacement endpoint
	svc.RequestConfirmStop(acc.ID)
	pStop := svc.CurrentActionPrompt()
	if pStop == nil || pStop.ExpectedEndpoint != "ep-guard-1" {
		t.Fatalf("expected PromptConfirmStop bound to ep-guard-1, got %+v", pStop)
	}
	svc.mu.Lock()
	cur := svc.Runtime[acc.ID]
	cur.ActiveEndpoint = "ep-guard-2-newer"
	svc.Runtime[acc.ID] = cur
	svc.mu.Unlock()
	svc.ResolveActionPromptByID(pStop.ID, "primary")
	if p := svc.ViewState().Problem; !strings.Contains(p.Message, "已取消本次过期停机确认") {
		t.Fatalf("expected stale endpoint guard, got %+v", p)
	}

	// 3. Even after Drive remount succeeds, non-zero TempOutputVideos in /content/output still defers auto-shutdown
	now := time.Now()
	svc.mu.Lock()
	cur = svc.Runtime[acc.ID]
	cur.DriveMountedKnown = true
	cur.DriveActuallyMounted = true // Drive remounted later, but temp dir still holds unsaved video!
	cur.TempOutputScanKnown = true
	cur.TempOutputVideos = 1
	cur.WatchdogDeferredForTempOutputs = false
	cur.SignalSource = core.SignalSourceComfyQueue
	cur.ActivitySignal = core.ActivitySignal{Kind: core.SignalIdle, ObservedAt: now}
	cur.IdleSeconds = 600
	svc.Runtime[acc.ID] = cur
	svc.mu.Unlock()

	svc.handleOneSecondTick(now)
	if !svc.StateFor(acc.ID).WatchdogDeferredForTempOutputs {
		t.Fatal("expected watchdog to remain deferred while /content/output still holds unsaved videos even after Drive remount")
	}
}

func TestRequestWebStopGuideAndOpenColabWebHome(t *testing.T) {
	svc := NewService(true)
	defer svc.Shutdown()
	svc.NotifySender = func(_, _ string) {}

	var opened []string
	svc.URLOpener = func(u string) {
		opened = append(opened, u)
	}

	acc := core.NewDefaultAccountProfile("主账号", "demo+user@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID
	svc.Runtime[acc.ID] = core.NewAccountRuntimeState()

	sess := core.ColabSessionItem{
		Name:     "?",
		Endpoint: "ep-web-t4",
		Hardware: "T4",
		Shape:    "High-RAM",
		IsOrphan: true,
	}
	svc.RequestWebStopGuide(acc.ID, sess, "1.87 CU/h")
	p := svc.CurrentActionPrompt()
	if p == nil || p.Kind != core.PromptWebStopGuide {
		t.Fatalf("expected PromptWebStopGuide, got %+v", p)
	}
	for _, want := range []string{
		"这台 T4 需到 Colab 网页手动关闭",
		"T4 · High-RAM（1.87 CU/h）",
		"demo+user@example.com",
		"第 1 步",
		"核对页面右上角登录的是上方账号",
		"第 2 步",
		"Runtime → Manage sessions",
		"第 3 步",
		"核对笔记本名称与显卡型号（T4）",
		"终止 / TERMINATE",
	} {
		if !strings.Contains(p.Title+"\n"+p.Message, want) {
			t.Fatalf("missing %q in web stop guide prompt: title=%q msg=%q", want, p.Title, p.Message)
		}
	}

	// Cancel closes modal without opening browser
	svc.ResolveActionPromptByID(p.ID, "cancel")
	if svc.CurrentActionPrompt() != nil || len(opened) != 0 {
		t.Fatalf("expected cancel to dismiss prompt without opening URL, prompt=%+v opened=%+v", svc.CurrentActionPrompt(), opened)
	}

	// Primary dismisses modal and opens Colab web home with authuser query parameter
	svc.RequestWebStopGuide(acc.ID, sess, "1.87 CU/h")
	p2 := svc.CurrentActionPrompt()
	svc.ResolveActionPromptByID(p2.ID, "primary")
	if svc.CurrentActionPrompt() != nil {
		t.Fatal("expected primary action to dismiss PromptWebStopGuide")
	}
	if len(opened) != 1 || opened[0] != "https://colab.research.google.com/?authuser=demo%2Buser%40example.com" {
		t.Fatalf("expected Colab web home with escaped authuser, got %+v", opened)
	}

	// Active waiting Drive auth prompt must NOT be overwritten/aborted by RequestWebStopGuide
	waitCh := make(chan bool, 1)
	svc.mu.Lock()
	svc.driveAuthResultCh = waitCh
	svc.actionPrompt = &core.UserActionPrompt{
		ID:    "drive-auth-live",
		Kind:  core.PromptDriveAuth,
		Title: "Drive Auth",
	}
	svc.mu.Unlock()
	svc.RequestWebStopGuide(acc.ID, sess, "1.87 CU/h")
	if cur := svc.CurrentActionPrompt(); cur == nil || cur.ID != "drive-auth-live" {
		t.Fatalf("expected active PromptDriveAuth preserved, got %+v", cur)
	}
	select {
	case v := <-waitCh:
		t.Fatalf("expected driveAuthResultCh NOT triggered when web stop guide defers, got %v", v)
	default:
	}
}

func TestLLMDeployUsesBuiltinScriptAndHonorsCustomDriveOverride(t *testing.T) {
	svc := NewService(true)
	defer svc.Shutdown()
	svc.NotifySender = func(_, _ string) {}

	acc := core.NewDefaultAccountProfile("LLMUser", "llm@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc.DeployRecipe = core.RecipeLLMProxy
	acc.WorkloadKind = core.WorkloadLLM
	acc.EnableLLMModule = true
	acc.UseGoogleDrive = false
	acc.LLMHFRepo = "bartowski/Qwen2.5-14B-Instruct-GGUF"
	acc.LLMModelAlias = "qwen2.5-14b-custom"
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-llm-builtin"
	svc.Runtime[acc.ID] = rt

	var mu sync.Mutex
	var pushedEnv map[string]string
	pushedBuiltin := false
	fr := &fakeRunner{}
	fr.onShellOpts = func(cmd string, opts runner.RunOptions) runner.Result {
		if strings.Contains(cmd, "exec") && strings.Contains(opts.Stdin, "DEPLOY_LAUNCHED") {
			re := regexp.MustCompile(`extra = json\.loads\(base64\.b64decode\("([^"]+)"\)\.decode\("utf-8"\)\)`)
			if m := re.FindStringSubmatch(opts.Stdin); len(m) == 2 {
				if rawEnv, err := base64.StdEncoding.DecodeString(m[1]); err == nil {
					var envMap map[string]string
					if json.Unmarshal(rawEnv, &envMap) == nil {
						mu.Lock()
						pushedEnv = envMap
						pushedBuiltin = true
						mu.Unlock()
					}
				}
			}
			return runner.Result{ExitCode: 0, Stdout: "DEPLOY_LAUNCHED=1\n"}
		}
		return runner.Result{ExitCode: 0, Stdout: "HEALTH=\nDEPLOY_ALIVE=1\n"}
	}
	svc.Engine = colab.NewEngine(fr, svc.Vault)

	svc.launchLLMDeployFlow(acc)
	svc.cancelDeployWatcher(acc.ID)

	mu.Lock()
	defer mu.Unlock()
	if !pushedBuiltin {
		t.Fatal("expected built-in LLMProxyScript pushed when no custom Drive script exists")
	}
	if pushedEnv["HF_REPO"] != "bartowski/Qwen2.5-14B-Instruct-GGUF" || pushedEnv["MODEL_ALIAS"] != "qwen2.5-14b-custom" {
		t.Fatalf("expected parameterized LLM env vars, got %+v", pushedEnv)
	}
}

func TestStopVerificationRejectsStillAliveOrphanEndpointAndPreservesVideoGuard(t *testing.T) {
	svc := NewService(true)
	defer svc.Shutdown()
	svc.NotifySender = func(_, _ string) {}

	acc := core.NewDefaultAccountProfile("GuardUser", "guard@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc.DeployRecipe = core.RecipeH3Video
	acc.UseGoogleDrive = true
	acc.AutoShutdownEnabled = true
	acc.IdleTimeoutMinutes = 10
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID

	now := time.Now()
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-still-billing"
	rt.ActiveHardware = "A100"
	rt.SessionIsVideoComfy = true
	rt.DriveMountedKnown = true
	rt.DriveActuallyMounted = false
	rt.TempOutputScanKnown = true
	rt.TempOutputVideos = 2
	rt.IdleSeconds = 40 * 60
	rt.ActivitySignal = core.ActivitySignal{Kind: core.SignalIdle, ObservedAt: now}
	svc.Runtime[acc.ID] = rt

	// Switching task preset for next run to LLM Proxy must NOT strip temp-output guard from the live video session
	svc.ApplyDeployRecipe(acc.ID, core.RecipeLLMProxy)
	svc.handleOneSecondTick(now)
	if !svc.StateFor(acc.ID).WatchdogDeferredForTempOutputs {
		t.Fatal("switching task to LLM while video ComfyUI session has temp outputs must NOT bypass WatchdogDeferredForTempOutputs")
	}

	// Stop verification: even if session name turns into [?], matching endpoint still present MUST return false (not confirmed stopped)
	flushed := false
	fr := &fakeRunner{whoamiEmail: acc.Email}
	fr.onShell = func(cmd string) runner.Result {
		switch {
		case strings.Contains(cmd, "exec"):
			flushed = true
			return runner.Result{ExitCode: 0, Stdout: "FLUSH_OK workflows=1 snapshot_nodes=0\n"}
		case strings.Contains(cmd, "stop"):
			return runner.Result{ExitCode: 0, Stdout: "Stopped.\n"}
		case strings.Contains(cmd, "usage"):
			return runner.Result{ExitCode: 0, Stdout: "Current balance: 100.0 compute units\nUsage rate: 8.88/hr\nActive assignments: 1\n"}
		case strings.Contains(cmd, "sessions"):
			return runner.Result{ExitCode: 0, Stdout: "[?] ep-still-billing | Hardware: A100 | Shape: High-RAM | Variant: GPU\n"}
		default:
			return runner.Result{ExitCode: 0}
		}
	}
	svc.Engine = colab.NewEngine(fr, svc.Vault)

	ok := svc.stopAccountSessionVerified(acc.ID, acc.SessionName, "测试停机")
	if ok {
		t.Fatal("expected stopAccountSessionVerified to return false when original endpoint still appears as orphan [?]")
	}
	if !flushed {
		t.Fatal("expected pre-stop workflow flush to still run for live video ComfyUI session even after user switched next-run recipe to LLM")
	}
}

func TestBindingUsesEligibleGPUsAndPopulatesInitialBalance(t *testing.T) {
	svc := NewService(true)
	defer svc.Shutdown()

	fr := &fakeRunner{}
	fr.onShell = func(cmd string) runner.Result {
		switch {
		case strings.Contains(cmd, "whoami"):
			return runner.Result{ExitCode: 0, Stdout: "Auth provider: oauth2\nEmail: aipro200@example.com\nExpires in: 59m\n"}
		case strings.Contains(cmd, "usage"):
			return runner.Result{
				ExitCode: 0,
				Stdout:   "Current balance: 200.00 compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n",
				Stderr:   "DEBUG - Response Body: )]}'\n{\"currentBalance\":200.0,\"consumptionRateHourly\":0,\"assignmentsCount\":0,\"eligibleGpus\":[\"A100\",\"L4\",\"T4\"],\"eligibleTpus\":[\"V5E1\"]}\n",
			}
		case strings.Contains(cmd, "sessions"):
			return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
		default:
			return runner.Result{ExitCode: 0}
		}
	}
	svc.Engine = colab.NewEngine(fr, svc.Vault)

	if ok := svc.TryImportSystemDefaultAccount(); !ok {
		t.Fatal("expected TryImportSystemDefaultAccount to succeed")
	}
	acc, ok := svc.SelectedAccount()
	if !ok {
		t.Fatal("expected imported account selected")
	}
	if acc.Tier == core.TierColabProPlus {
		t.Fatalf("200 CU account with only A100/L4/T4 eligible must NOT be misclassified as Pro+, got %v", acc.Tier)
	}
	if acc.HasHighTierGPU() {
		t.Fatalf("expected HasHighTierGPU=false, eligible=%v", acc.EligibleAccelerators)
	}
	if targets := core.EffectiveQueueTargets(acc); len(targets) != 3 || targets[0] != core.AccA100High || targets[1] != core.AccA100Std || targets[2] != core.AccL4 {
		t.Fatalf("expected A100_HIGH->A100_STD->L4 queue targets, got %v", targets)
	}
	rt := svc.StateFor(acc.ID)
	if rt.LastUsageFetchAt == nil || rt.CUBalance != 200.0 {
		t.Fatalf("expected initial runtime immediately populated with 200.0 CU, got bal=%.2f fetchAt=%v", rt.CUBalance, rt.LastUsageFetchAt)
	}
}

func TestRunningModeSwitchPromptPreservesSessionWatchdogAndSupportsRedeploy(t *testing.T) {
	svc := NewService(true)
	defer svc.Shutdown()
	svc.NotifySender = func(_, _ string) {}

	acc := core.NewDefaultAccountProfile("SwitchUser", "switch@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	acc.DeployRecipe = core.RecipeH3Video
	acc.H3Variant = core.H3VariantFlash
	acc.WorkloadKind = core.WorkloadVideo
	acc.EnableLLMModule = false
	acc.IdleTimeoutMinutes = 10
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID

	now := time.Now()
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-video-1"
	rt.ActiveHardware = "A100"
	rt.SessionLocked = true
	rt.SessionRecipe = core.RecipeH3Video
	rt.SessionH3Variant = core.H3VariantFlash
	rt.SessionWorkloadKind = core.WorkloadVideo
	rt.SessionEnableLLM = false
	rt.SessionIdleTimeoutMin = 10
	rt.SessionIsVideoComfy = true
	rt.QueueRunning = 1
	rt.QueuePending = 2
	rt.TempOutputScanKnown = true
	rt.TempOutputVideos = 2
	svc.Runtime[acc.ID] = rt

	// Clicking LLM Proxy while video is running must prompt user with two choices and risk summary
	svc.RequestSelectTaskPreset(acc.ID, core.RecipeLLMProxy, "")
	p := svc.CurrentActionPrompt()
	if p == nil || p.Kind != core.PromptSwitchModeWhileRunning {
		t.Fatalf("expected PromptSwitchModeWhileRunning, got %+v", p)
	}
	if !strings.Contains(p.Message, "1 条正在渲染") || !strings.Contains(p.Message, "2 条排队中") || !strings.Contains(p.Message, "临时盘有 2 条成片") || !strings.Contains(p.Message, "先下载") {
		t.Fatalf("expected active risk details in switch prompt, got %q", p.Message)
	}

	// Primary action: next boot only -> profile updates to LLM Proxy, running session stays video + 10m + ComfyUI telemetry works
	svc.ResolveActionPrompt("primary")
	updatedAcc, _ := svc.SelectedAccount()
	if updatedAcc.DeployRecipe != core.RecipeLLMProxy || !updatedAcc.EnableLLMModule {
		t.Fatalf("expected next-boot preset saved as LLM Proxy, got %+v", updatedAcc)
	}
	liveRT := svc.StateFor(acc.ID)
	if liveRT.EffectiveSessionEnableLLM(updatedAcc) {
		t.Fatal("running video session must stay non-LLM after choosing next-boot only")
	}
	if liveRT.EffectiveSessionIdleTimeout(updatedAcc) != 10 {
		t.Fatalf("running video idle timeout must stay 10m, got %d", liveRT.EffectiveSessionIdleTimeout(updatedAcc))
	}
	if !liveRT.HasPendingModeSwitch(updatedAcc) {
		t.Fatal("expected HasPendingModeSwitch=true")
	}

	// Verify fetchAndApplyTelemetry still polls ComfyUI queue signal for the locked video session despite acc.EnableLLMModule=true
	fr := &fakeRunner{}
	fr.onShell = func(_ string) runner.Result {
		return runner.Result{
			ExitCode: 0,
			Stdout:   "HEALTH=ok\nCOMFY_QUEUE={\"queue_running\":[],\"queue_pending\":[]}\n",
		}
	}
	svc.Engine = colab.NewEngine(fr, svc.Vault)
	svc.fetchAndApplyTelemetry(updatedAcc, "ep-video-1")
	afterTel := svc.StateFor(acc.ID)
	if afterTel.SignalSource != core.SignalSourceComfyQueue || afterTel.ActivitySignal.Kind != core.SignalIdle {
		t.Fatalf("expected locked video session to keep refreshing ComfyUI idle signal, got src=%v kind=%v", afterTel.SignalSource, afterTel.ActivitySignal.Kind)
	}
	_ = now
}

func TestTempOutputGuardWithDriveDisabledEnforcesGraceExpiryAndManualStopWarning(t *testing.T) {
	svc := NewService(true)
	defer svc.Shutdown()
	svc.NotifySender = func(_, _ string) {}
	svc.tempOutputGraceDuration = 15 * time.Minute

	acc := core.NewDefaultAccountProfile("TempUser", "temp@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	acc.DeployRecipe = core.RecipeH3Video
	acc.UseGoogleDrive = false // user explicitly turned off Drive autosave
	acc.AutoShutdownEnabled = true
	acc.IdleTimeoutMinutes = 10
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID

	now := time.Now()
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-temp-1"
	rt.ActiveHardware = "L4"
	rt.CURatePerHour = 2.33
	rt.SessionLocked = true
	rt.SessionRecipe = core.RecipeH3Video
	rt.SessionH3Variant = core.H3VariantFlash
	rt.SessionWorkloadKind = core.WorkloadVideo
	rt.SessionEnableLLM = false
	rt.SessionIdleTimeoutMin = 10
	rt.SessionIsVideoComfy = true
	rt.EffectiveOutputDir = "/content/output"
	rt.TempOutputScanKnown = true
	rt.TempOutputVideos = 2
	rt.SessionNewVideoCount = 2
	rt.SessionOutputs = []core.SessionVideoOutput{{Filename: "clip_01.mp4", Type: "output", SavedToDrive: false}}
	rt.QueueRunning = 1
	rt.QueuePending = 3
	rt.IdleSeconds = 10 * 60
	rt.ActivitySignal = core.ActivitySignal{Kind: core.SignalIdle, ObservedAt: now}
	svc.Runtime[acc.ID] = rt

	// Manual stop confirmation must surface queue + temp outputs and offer 3 buttons
	svc.RequestConfirmStop(acc.ID)
	stopPrompt := svc.CurrentActionPrompt()
	if stopPrompt == nil || stopPrompt.Kind != core.PromptConfirmStop {
		t.Fatalf("expected PromptConfirmStop, got %+v", stopPrompt)
	}
	if !strings.Contains(stopPrompt.Message, "1 条正在生成") || !strings.Contains(stopPrompt.Message, "3 条排队等待") || !strings.Contains(stopPrompt.Message, "临时盘有 2 条成片") {
		t.Fatalf("expected queue & temp risks in manual stop modal, got %q", stopPrompt.Message)
	}
	if stopPrompt.SecondaryLabel != "先下载到本机" || stopPrompt.PrimaryLabel != "放弃并立刻关机" {
		t.Fatalf("expected 3-button risk modal labels, got primary=%q secondary=%q", stopPrompt.PrimaryLabel, stopPrompt.SecondaryLabel)
	}
	svc.PresentActionPrompt(nil)

	// Idle shutdown tick with Drive disabled + temp videos MUST first defer with 15m grace (not instant stop)
	stoppedCh := make(chan string, 1)
	fr := &fakeRunner{whoamiEmail: acc.Email}
	fr.onShell = func(cmd string) runner.Result {
		if strings.Contains(cmd, "stop") {
			select {
			case stoppedCh <- cmd:
			default:
			}
			return runner.Result{ExitCode: 0, Stdout: "Stopped.\n"}
		}
		if strings.Contains(cmd, "usage") {
			return runner.Result{ExitCode: 0, Stdout: "Current balance: 199.0 compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n"}
		}
		if strings.Contains(cmd, "sessions") {
			return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
		}
		return runner.Result{ExitCode: 0}
	}
	svc.Engine = colab.NewEngine(fr, svc.Vault)

	svc.handleOneSecondTick(now)
	st := svc.StateFor(acc.ID)
	if !st.WatchdogDeferredForTempOutputs || st.TempGuardGraceUntil.IsZero() {
		t.Fatalf("expected temp-output grace period activated even when UseGoogleDrive=false, got %+v", st)
	}
	guardPrompt := svc.CurrentActionPrompt()
	if guardPrompt == nil || guardPrompt.Kind != core.PromptTempOutputGuard || !strings.Contains(guardPrompt.Message, "宽限 15 分钟") {
		t.Fatalf("expected PromptTempOutputGuard with 15m grace notice, got %+v", guardPrompt)
	}

	// Once 15m grace period expires with fresh idle signal, watchdog MUST force stop to prevent CU burn
	expiredAt := now.Add(16 * time.Minute)
	svc.mu.Lock()
	cur := svc.Runtime[acc.ID]
	cur.ActivitySignal = core.ActivitySignal{Kind: core.SignalIdle, ObservedAt: expiredAt}
	svc.Runtime[acc.ID] = cur
	svc.mu.Unlock()

	svc.handleOneSecondTick(expiredAt)
	select {
	case <-stoppedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("expected forced stop after 15m temp-output grace expiry")
	}
}

func TestSessionVideoPreviewDownloadAndExactDriveSearch(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/queue":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"queue_running":[],"queue_pending":[]}`))
		case "/view":
			if r.URL.Query().Get("filename") == "demo_clip.mp4" {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("FAKE_MP4_PAYLOAD"))
				return
			}
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	_, portStr, err := net.SplitHostPort(strings.TrimPrefix(ts.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	var port int
	_, _ = fmt.Sscanf(portStr, "%d", &port)

	svc := NewService(true)
	defer svc.Shutdown()
	dlDir := t.TempDir()
	svc.downloadBaseDir = dlDir

	var openedURL string
	svc.URLOpener = func(u string) { openedURL = u }
	var revealed string
	svc.revealFileFn = func(p string) { revealed = p }

	acc := core.NewDefaultAccountProfile("MediaUser", "media@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID

	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-media-1"
	rt.SSHTunnelActive = true
	rt.ActiveSSHTunnelPort = &port
	rt.SessionNewVideoCount = 1
	rt.SessionOutputs = []core.SessionVideoOutput{
		{Filename: "demo_clip.mp4", Subfolder: "h3", Type: "output", SavedToDrive: true},
	}
	svc.Runtime[acc.ID] = rt

	// 1. Preview opens local ComfyUI /view URL
	svc.PreviewLatestSessionVideo(acc.ID)
	wantPreview := fmt.Sprintf("http://127.0.0.1:%d/view?filename=demo_clip.mp4&subfolder=h3&type=output", port)
	if openedURL != wantPreview {
		t.Fatalf("expected preview URL %q, got %q", wantPreview, openedURL)
	}

	// 2. Download streams MP4 into downloadBaseDir and deduplicates on repeat download
	svc.DownloadLatestSessionVideo(acc.ID)
	firstPath := filepath.Join(dlDir, "demo_clip.mp4")
	raw, err := os.ReadFile(firstPath)
	if err != nil || string(raw) != "FAKE_MP4_PAYLOAD" {
		t.Fatalf("expected downloaded MP4 payload at %s, err=%v raw=%q", firstPath, err, string(raw))
	}
	if revealed != firstPath {
		t.Fatalf("expected revealFileFn called with %q, got %q", firstPath, revealed)
	}
	svc.DownloadLatestSessionVideo(acc.ID)
	secondPath := filepath.Join(dlDir, "demo_clip-2.mp4")
	if _, err := os.Stat(secondPath); err != nil {
		t.Fatalf("expected duplicate download saved to %s, err=%v", secondPath, err)
	}

	// 3. OpenDriveOutputs searches exact filename when newest output is saved to Drive
	svc.OpenDriveOutputs(acc.ID)
	if !strings.Contains(openedURL, "q=demo_clip.mp4") || !strings.Contains(openedURL, "authuser=media%40example.com") {
		t.Fatalf("expected exact filename Drive search URL, got %q", openedURL)
	}
}

func TestCodexReviewHardeningGraceDownloadStalePromptAndIncompatibleHardware(t *testing.T) {
	// 1. Grace expiry reason maps to ShutdownAutoIdle (never ShutdownManual)
	if got := mapShutdownReason("临时盘宽限到期自动关机"); got != core.ShutdownAutoIdle {
		t.Fatalf("expected ShutdownAutoIdle for grace expiry, got %v", got)
	}

	// 2. Active download suppresses grace-expiry shutdown; stale temp-guard prompt cannot stop a new instance
	svc := NewService(true)
	defer svc.Shutdown()
	svc.NotifySender = func(_, _ string) {}
	acc := core.NewDefaultAccountProfile("Harden", "harden@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	acc.UseGoogleDrive = false
	acc.AutoShutdownEnabled = true
	acc.IdleTimeoutMinutes = 10
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID

	now := time.Now()
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-old"
	rt.SessionLocked = true
	rt.SessionRecipe = core.RecipeH3Video
	rt.SessionH3Variant = core.H3VariantFlash
	rt.SessionWorkloadKind = core.WorkloadVideo
	rt.SessionEnableLLM = false
	rt.SessionIdleTimeoutMin = 10
	rt.TempOutputScanKnown = true
	rt.TempOutputVideos = 1
	rt.IdleSeconds = 12 * 60
	rt.ActivitySignal = core.ActivitySignal{Kind: core.SignalIdle, ObservedAt: now}
	rt.WatchdogDeferredForTempOutputs = true
	rt.TempGuardGraceUntil = now.Add(-1 * time.Second)
	rt.DownloadingOutput = true
	svc.Runtime[acc.ID] = rt

	stopCalled := false
	fr := &fakeRunner{onShell: func(cmd string) runner.Result {
		if strings.Contains(cmd, "stop") {
			stopCalled = true
		}
		return runner.Result{ExitCode: 0}
	}}
	svc.Engine = colab.NewEngine(fr, svc.Vault)

	svc.handleOneSecondTick(now)
	time.Sleep(50 * time.Millisecond)
	if stopCalled {
		t.Fatal("grace-expiry shutdown must NOT interrupt an active temporary-video download")
	}

	// Stale PromptTempOutputGuard bound to ep-old must NOT stop a newer ep-new instance
	svc.PresentActionPrompt(&core.UserActionPrompt{
		ID:               "stale-guard",
		Kind:             core.PromptTempOutputGuard,
		AccountID:        acc.ID,
		ExpectedEndpoint: "ep-old",
		PrimaryLabel:     "保存",
		SecondaryLabel:   "关机",
	})
	svc.mu.Lock()
	cur := svc.Runtime[acc.ID]
	cur.ActiveEndpoint = "ep-new"
	svc.Runtime[acc.ID] = cur
	svc.mu.Unlock()
	svc.ResolveActionPrompt("secondary")
	time.Sleep(50 * time.Millisecond)
	if stopCalled {
		t.Fatal("stale PromptTempOutputGuard for ep-old must NOT stop ep-new")
	}

	// 3. Incompatible hardware (H3 31B Original on L4/T4-only account without cross-model fallback) blocks start
	incompat := core.NewDefaultAccountProfile("L4Only", "l4@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	incompat.EligibleAccelerators = []core.AcceleratorOption{core.AccL4, core.AccT4}
	incompat.DeployRecipe = core.RecipeH3Video
	incompat.H3Variant = core.H3VariantOriginal
	incompat.AllowCrossModelFallback = false
	svc.Settings.Accounts = append(svc.Settings.Accounts, incompat)
	svc.Runtime[incompat.ID] = core.NewAccountRuntimeState()

	svc.StartAccountSession(incompat.ID)
	if svc.StateFor(incompat.ID).Phase.IsQueuing() {
		t.Fatal("StartAccountSession must block H3 31B Original when account only has L4/T4 and cross-model fallback is off")
	}
}

func TestGPUOverridePostAllocationVRAMDispatchAndSessionLock(t *testing.T) {
	svc := NewService(true)
	defer svc.Shutdown()
	var notifications []string
	svc.NotifySender = func(title, body string) {
		notifications = append(notifications, title+"|"+body)
	}

	// Default preset is H3 Flash, but A100_HIGH maps to Qwen3-32B LLM and A100_STD maps to Qwen2.5-Coder-14B LLM.
	// Simulate requesting A100_HIGH and Colab allocating a 40GB VRAM A100 -> must dispatch A100_STD rule (14B) without mutating default preset!
	acc := core.NewDefaultAccountProfile("OverrideUser", "ov@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc.DeployRecipe = core.RecipeH3Video
	acc.H3Variant = core.H3VariantFlash
	acc.UseGoogleDrive = false
	acc.EnableGPUOverrides = true
	acc.GPUOverrides = []core.GPUOverrideRule{
		{ID: "r-a100-80", Accelerators: []core.AcceleratorOption{core.AccA100High}, DeployRecipe: core.RecipeLLMProxy, LLMPreset: core.LLMPresetQwen3_32B},
		{ID: "r-a100-40", Accelerators: []core.AcceleratorOption{core.AccA100Std}, DeployRecipe: core.RecipeLLMProxy, LLMPreset: core.LLMPresetCoder14B},
	}
	acc.Sanitize()
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID
	svc.Runtime[acc.ID] = core.NewAccountRuntimeState()

	var capturedDeployEnv map[string]string
	b64Re := regexp.MustCompile(`base64\.b64decode\("([A-Za-z0-9+/=]+)"\)`)
	fr := &fakeRunner{}
	fr.onShellOpts = func(cmd string, opts runner.RunOptions) runner.Result {
		switch {
		case strings.Contains(cmd, "usage"):
			return runner.Result{ExitCode: 0, Stdout: "Current balance: 500.00 compute units\nUsage rate: 12.00/hr\nActive assignments: 1\n"}
		case strings.Contains(cmd, "sessions"):
			return runner.Result{ExitCode: 0, Stdout: "[" + acc.SessionName + "] ep-a100-40 | Hardware: A100 | Shape: High-RAM | Variant: GPU\n"}
		case strings.Contains(cmd, "exec") && strings.Contains(opts.Stdin, "nvidia-smi"):
			return runner.Result{ExitCode: 0, Stdout: "NV=NVIDIA A100-SXM4-40GB, 512, 40960, 2\nCPU=5\nMEM=4096,85504\nUPTIME=30\nHEALTH=\nDEPLOY_ALIVE=0\nDRIVE_MOUNTED=0\nTEMP_OUT_VIDEOS=0\n"}
		case strings.Contains(cmd, "exec") && strings.Contains(opts.Stdin, "DEPLOY_LAUNCHED=1"):
			matches := b64Re.FindAllStringSubmatch(opts.Stdin, -1)
			if len(matches) >= 2 {
				if rawEnv, err := base64.StdEncoding.DecodeString(matches[1][1]); err == nil {
					_ = json.Unmarshal(rawEnv, &capturedDeployEnv)
				}
			}
			return runner.Result{ExitCode: 0, Stdout: "DEPLOY_LAUNCHED=1\n"}
		default:
			return runner.Result{ExitCode: 0}
		}
	}
	svc.Engine = colab.NewEngine(fr, svc.Vault)

	svc.handlePostAllocation(acc, "A100 高配", false, false, core.AccA100High)

	if capturedDeployEnv == nil {
		t.Fatal("expected built-in LLM deploy script launched for matched A100_STD rule")
	}
	if capturedDeployEnv["HF_REPO"] != "bartowski/Qwen2.5-Coder-14B-Instruct-GGUF" || capturedDeployEnv["MODEL_ALIAS"] != "qwen2.5-coder-14b" {
		t.Fatalf("expected 40GB A100 to dispatch A100_STD 14B rule instead of 32B, got env=%+v", capturedDeployEnv)
	}
	if capturedDeployEnv["COLAB_MATCHED_RULE_ID"] != "r-a100-40" {
		t.Fatalf("expected COLAB_MATCHED_RULE_ID=r-a100-40, got %+v", capturedDeployEnv)
	}
	// Verify default next-boot preset on AccountProfile remained H3 Flash untouched
	savedAcc, _ := svc.SelectedAccount()
	if savedAcc.DeployRecipe != core.RecipeH3Video || savedAcc.H3Variant != core.H3VariantFlash {
		t.Fatalf("default account preset must NOT be mutated by GPU override dispatch, got recipe=%v variant=%v", savedAcc.DeployRecipe, savedAcc.H3Variant)
	}
	// Verify running session is locked to LLM Proxy + matched rule + InFlight persisted
	rt := svc.StateFor(acc.ID)
	if !rt.SessionLocked || rt.SessionRecipe != core.RecipeLLMProxy || !rt.SessionEnableLLM || rt.SessionMatchedRuleID != "r-a100-40" {
		t.Fatalf("expected session locked to matched LLM rule, got locked=%v recipe=%v llm=%v rule=%q", rt.SessionLocked, rt.SessionRecipe, rt.SessionEnableLLM, rt.SessionMatchedRuleID)
	}
	found40GNotice := false
	for _, n := range notifications {
		if strings.Contains(n, "40G") {
			found40GNotice = true
			break
		}
	}
	if !found40GNotice {
		t.Fatalf("expected notification explaining 40G actual VRAM match, got %v", notifications)
	}
}

func TestProvisionReconcilePendingRecoveryProxyVaultAndA100VRAMGuard(t *testing.T) {
	// 1. Uncertain outcome (ReadTimeout) -> 3 bounded reconciles:
	//    Case A: target appears on 2nd reconcile -> allocated once, ZERO extra `colab new` fired
	t.Run("uncertain_reconcile_late_target", func(t *testing.T) {
		svc := NewService(true)
		defer svc.Shutdown()
		svc.NotifySender = func(_, _ string) {}
		svc.reconcileDelays = []time.Duration{0, 5 * time.Millisecond, 5 * time.Millisecond}

		acc := core.NewDefaultAccountProfile("RecA", "reca@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
		acc.DeployRecipe = core.RecipeNone
		acc.UseGoogleDrive = false
		acc.GPUStrategy = core.GPUStrategyCustom
		acc.QueueTargets = []core.AcceleratorOption{core.AccG4, core.AccL4}
		svc.Settings.Accounts = []core.AccountProfile{acc}
		svc.Settings.SelectedAccountID = acc.ID
		svc.Runtime[acc.ID] = core.NewAccountRuntimeState()

		var mu sync.Mutex
		newCalls := 0
		sessCalls := 0
		fr := &fakeRunner{}
		fr.onShell = func(cmd string) runner.Result {
			switch {
			case strings.Contains(cmd, " new ") || strings.Contains(cmd, "'new'"):
				mu.Lock()
				newCalls++
				mu.Unlock()
				return runner.Result{ExitCode: 1, Stderr: "requests.exceptions.ReadTimeout: Read timed out"}
			case strings.Contains(cmd, "usage"):
				mu.Lock()
				sc := sessCalls
				mu.Unlock()
				if sc >= 3 {
					return runner.Result{ExitCode: 0, Stdout: "Current balance: 100.0 compute units\nUsage rate: 7.00/hr\nActive assignments: 1\n"}
				}
				return runner.Result{ExitCode: 0, Stdout: "Current balance: 100.0 compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n"}
			case strings.Contains(cmd, "sessions"):
				mu.Lock()
				sessCalls++
				sc := sessCalls
				mu.Unlock()
				// call 1 = preflight empty; call 2 = 1st reconcile empty; call 3+ = target online
				if sc >= 3 {
					return runner.Result{ExitCode: 0, Stdout: "[" + acc.SessionName + "] m-s-late-g4 | Hardware: G4 | Shape: High-RAM | Variant: GPU\n"}
				}
				return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
			default:
				return runner.Result{ExitCode: 0}
			}
		}
		svc.Engine = colab.NewEngine(fr, svc.Vault)

		svc.StartAccountSession(acc.ID)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) && !svc.StateFor(acc.ID).Phase.IsRunning() {
			time.Sleep(10 * time.Millisecond)
		}
		rt := svc.StateFor(acc.ID)
		if !rt.Phase.IsRunning() || rt.ActiveEndpoint != "m-s-late-g4" || rt.PendingProvisionCheck {
			t.Fatalf("expected late target recovered as running without pending lock, got %+v", rt)
		}
		mu.Lock()
		gotNew := newCalls
		mu.Unlock()
		if gotNew != 1 {
			t.Fatalf("expected exactly 1 colab new call during uncertain reconciliation, got %d", gotNew)
		}
	})

	//    Case B: new `[?]` orphan appears during reconcile -> surfaces risk, never fires 2nd `new`, never auto-stops
	t.Run("uncertain_reconcile_new_orphan", func(t *testing.T) {
		svc := NewService(true)
		defer svc.Shutdown()
		svc.NotifySender = func(_, _ string) {}
		svc.reconcileDelays = []time.Duration{0, 5 * time.Millisecond, 5 * time.Millisecond}

		acc := core.NewDefaultAccountProfile("RecB", "recb@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
		acc.DeployRecipe = core.RecipeNone
		acc.UseGoogleDrive = false
		acc.GPUStrategy = core.GPUStrategyCustom
		acc.QueueTargets = []core.AcceleratorOption{core.AccG4, core.AccL4}
		svc.Settings.Accounts = []core.AccountProfile{acc}
		svc.Settings.SelectedAccountID = acc.ID
		svc.Runtime[acc.ID] = core.NewAccountRuntimeState()

		var mu sync.Mutex
		newCalls := 0
		stopCalls := 0
		sessCalls := 0
		fr := &fakeRunner{}
		fr.onShell = func(cmd string) runner.Result {
			switch {
			case strings.Contains(cmd, " new ") || strings.Contains(cmd, "'new'"):
				mu.Lock()
				newCalls++
				mu.Unlock()
				return runner.Result{ExitCode: -15, TimedOut: true}
			case strings.Contains(cmd, "stop"):
				mu.Lock()
				stopCalls++
				mu.Unlock()
				return runner.Result{ExitCode: 0}
			case strings.Contains(cmd, "usage"):
				return runner.Result{ExitCode: 0, Stdout: "Current balance: 100.0 compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n"}
			case strings.Contains(cmd, "sessions"):
				mu.Lock()
				sessCalls++
				sc := sessCalls
				mu.Unlock()
				if sc >= 2 {
					return runner.Result{ExitCode: 0, Stdout: "[?] m-s-orphan-g4 | Hardware: G4 | Shape: High-RAM | Variant: GPU\n"}
				}
				return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
			default:
				return runner.Result{ExitCode: 0}
			}
		}
		svc.Engine = colab.NewEngine(fr, svc.Vault)

		svc.StartAccountSession(acc.ID)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) && svc.StateFor(acc.ID).LastErrorAction != "reconcile" {
			time.Sleep(10 * time.Millisecond)
		}
		rt := svc.StateFor(acc.ID)
		if rt.LastErrorAction != "reconcile" || !rt.PendingProvisionCheck || len(rt.Sessions) != 1 || !rt.Sessions[0].IsOrphan {
			t.Fatalf("expected visible orphan keeping PendingProvisionCheck=true and reconcile action, got %+v", rt)
		}
		// RemoveAccount MUST refuse to wipe credentials while PendingProvisionCheck is active
		svc.RemoveAccount(acc.ID)
		if _, exists := svc.accountByID(acc.ID); !exists {
			t.Fatalf("RemoveAccount must NOT remove account while pending provision check is active")
		}
		mu.Lock()
		gotNew, gotStop := newCalls, stopCalls
		mu.Unlock()
		if gotNew != 1 || gotStop != 0 {
			t.Fatalf("expected 1 new call and 0 auto-stops on orphan detection, got new=%d stop=%d", gotNew, gotStop)
		}
	})

	//    Case C: stays unknown after 3 reconciles -> keeps PendingProvisionCheck=true, blocks duplicate StartAccountSession until manual reconcile clears
	t.Run("uncertain_stays_pending_blocks_duplicate", func(t *testing.T) {
		svc := NewService(true)
		defer svc.Shutdown()
		svc.NotifySender = func(_, _ string) {}
		svc.reconcileDelays = []time.Duration{0, 5 * time.Millisecond, 5 * time.Millisecond}

		acc := core.NewDefaultAccountProfile("RecC", "recc@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
		acc.DeployRecipe = core.RecipeNone
		acc.UseGoogleDrive = false
		acc.GPUStrategy = core.GPUStrategyCustom
		acc.QueueTargets = []core.AcceleratorOption{core.AccG4}
		svc.Settings.Accounts = []core.AccountProfile{acc}
		svc.Settings.SelectedAccountID = acc.ID
		svc.Runtime[acc.ID] = core.NewAccountRuntimeState()

		var mu sync.Mutex
		newCalls := 0
		fr := &fakeRunner{}
		fr.onShell = func(cmd string) runner.Result {
			switch {
			case strings.Contains(cmd, " new ") || strings.Contains(cmd, "'new'"):
				mu.Lock()
				newCalls++
				mu.Unlock()
				return runner.Result{ExitCode: 1, Stderr: "HTTP 504 Gateway Timeout"}
			case strings.Contains(cmd, "usage"):
				return runner.Result{ExitCode: 0, Stdout: "Current balance: 100.0 compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n"}
			case strings.Contains(cmd, "sessions"):
				return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
			default:
				return runner.Result{ExitCode: 0}
			}
		}
		svc.Engine = colab.NewEngine(fr, svc.Vault)

		svc.StartAccountSession(acc.ID)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) && !svc.StateFor(acc.ID).PendingProvisionCheck {
			time.Sleep(10 * time.Millisecond)
		}
		if !svc.StateFor(acc.ID).PendingProvisionCheck || svc.StateFor(acc.ID).LastErrorAction != "reconcile" {
			t.Fatalf("expected PendingProvisionCheck=true after 3 inconclusive checks, got %+v", svc.StateFor(acc.ID))
		}
		// Attempting to start again MUST NOT fire a second `colab new`
		svc.StartAccountSession(acc.ID)
		time.Sleep(60 * time.Millisecond)
		mu.Lock()
		gotNew := newCalls
		mu.Unlock()
		if gotNew != 1 {
			t.Fatalf("pending check must block duplicate colab new, got %d calls", gotNew)
		}
		// Manual reconcile clears pending check when server confirms empty
		svc.ReconcilePendingProvision(acc.ID)
		if svc.StateFor(acc.ID).PendingProvisionCheck {
			t.Fatalf("expected ReconcilePendingProvision to clear pending check on confirmed empty server")
		}
	})

	// 2. Proxy URL with credentials stored in Vault and redacted in Settings
	t.Run("proxy_credentials_stored_in_vault", func(t *testing.T) {
		svc := NewService(true)
		defer svc.Shutdown()
		if err := svc.SetProvisionProxyURL("http://bob:p4ssw0rd@127.0.0.1:7890"); err != nil {
			t.Fatalf("SetProvisionProxyURL failed: %v", err)
		}
		vs := svc.ViewState()
		if !vs.ProvisionProxyHasAuth || strings.Contains(vs.ProvisionProxyURL, "p4ssw0rd") {
			t.Fatalf("settings must store only redacted proxy, got hasAuth=%v url=%q", vs.ProvisionProxyHasAuth, vs.ProvisionProxyURL)
		}
		resolved, err := svc.resolveProvisionProxyURL()
		if err != nil || resolved != "http://bob:p4ssw0rd@127.0.0.1:7890" {
			t.Fatalf("expected full proxy restored from vault, got %q err=%v", resolved, err)
		}
		if err := svc.SetProvisionProxyURL(""); err != nil {
			t.Fatalf("clearing proxy failed: %v", err)
		}
		if got, err := svc.resolveProvisionProxyURL(); err != nil || got != "" {
			t.Fatalf("expected empty proxy after clear, got %q err=%v", got, err)
		}
	})

	// 3. A100 40GB blocks incompatible 31B H3 Original auto-deploy instead of OOMing
	t.Run("a100_40gb_blocks_31b_original_deploy", func(t *testing.T) {
		svc := NewService(true)
		defer svc.Shutdown()
		svc.NotifySender = func(_, _ string) {}
		acc := core.NewDefaultAccountProfile("H3Orig", "orig@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
		acc.DeployRecipe = core.RecipeH3Video
		acc.H3Variant = core.H3VariantOriginal
		acc.UseGoogleDrive = false
		acc.AllowCrossModelFallback = false
		acc.EnableGPUOverrides = false
		svc.Settings.Accounts = []core.AccountProfile{acc}
		svc.Settings.SelectedAccountID = acc.ID
		svc.Runtime[acc.ID] = core.NewAccountRuntimeState()

		deployCalled := false
		fr := &fakeRunner{}
		fr.onShell = func(cmd string) runner.Result {
			switch {
			case strings.Contains(cmd, "usage"):
				return runner.Result{ExitCode: 0, Stdout: "Current balance: 300.0 compute units\nUsage rate: 12.00/hr\nActive assignments: 1\n"}
			case strings.Contains(cmd, "sessions"):
				return runner.Result{ExitCode: 0, Stdout: "[" + acc.SessionName + "] m-s-a100-40g | Hardware: A100 | Shape: High-RAM | Variant: GPU\n"}
			case strings.Contains(cmd, "exec") && !strings.Contains(cmd, "DEPLOY_LAUNCHED"):
				return runner.Result{ExitCode: 0, Stdout: "NV=NVIDIA A100-SXM4-40GB, 512, 40960, 0\nRAM=4096, 85500\nCPU=3\nCUDA_PROCS=0\nUPTIME=30\nHEALTH=ok\n"}
			default:
				deployCalled = true
				return runner.Result{ExitCode: 0, Stdout: "DEPLOY_LAUNCHED=1\n"}
			}
		}
		svc.Engine = colab.NewEngine(fr, svc.Vault)

		svc.handlePostAllocation(acc, "A100 高配", false, false, core.AccA100High)
		rt := svc.StateFor(acc.ID)
		if !rt.DeployFailed || !strings.Contains(rt.DeployError, "40GB") || deployCalled {
			t.Fatalf("expected 40GB A100 to block 31B Original deploy safely, got deployFailed=%v err=%q deployCalled=%v", rt.DeployFailed, rt.DeployError, deployCalled)
		}
		// Manual DeployNow on the same 40GB A100 must ALSO stay blocked
		svc.DeployNow(acc.ID)
		time.Sleep(30 * time.Millisecond)
		if deployCalled {
			t.Fatalf("DeployNow must NOT bypass 40GB A100 VRAM guard for 31B H3 Original")
		}
	})

	// 4. In-flight CancelQueue keeps ActiveQueueAccountID locked until worker finishes reconciliation, preventing duplicate StartAccountSession
	t.Run("in_flight_cancel_holds_lock_until_reconciled", func(t *testing.T) {
		svc := NewService(true)
		defer svc.Shutdown()
		svc.NotifySender = func(_, _ string) {}
		svc.reconcileDelays = []time.Duration{0, 5 * time.Millisecond, 5 * time.Millisecond}

		acc := core.NewDefaultAccountProfile("CancelLock", "cl@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
		acc.DeployRecipe = core.RecipeNone
		acc.UseGoogleDrive = false
		acc.GPUStrategy = core.GPUStrategyCustom
		acc.QueueTargets = []core.AcceleratorOption{core.AccG4}
		svc.Settings.Accounts = []core.AccountProfile{acc}
		svc.Settings.SelectedAccountID = acc.ID
		svc.Runtime[acc.ID] = core.NewAccountRuntimeState()

		enteredNew := make(chan struct{})
		releaseNew := make(chan struct{})
		var mu sync.Mutex
		newCalls := 0
		fr := &fakeRunner{}
		fr.onShell = func(cmd string) runner.Result {
			switch {
			case strings.Contains(cmd, " new ") || strings.Contains(cmd, "'new'"):
				mu.Lock()
				newCalls++
				mu.Unlock()
				select {
				case <-enteredNew:
				default:
					close(enteredNew)
				}
				<-releaseNew
				return runner.Result{ExitCode: -2, Canceled: true}
			case strings.Contains(cmd, "usage"):
				return runner.Result{ExitCode: 0, Stdout: "Current balance: 100.0 compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n"}
			case strings.Contains(cmd, "sessions"):
				return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
			default:
				return runner.Result{ExitCode: 0}
			}
		}
		svc.Engine = colab.NewEngine(fr, svc.Vault)

		svc.StartAccountSession(acc.ID)
		<-enteredNew
		svc.CancelQueue(acc.ID)
		// Immediately attempting to start again while in-flight cancel is still finishing MUST NOT spawn a 2nd `colab new`
		svc.StartAccountSession(acc.ID)
		close(releaseNew)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			svc.mu.RLock()
			active := svc.ActiveQueueAccountID
			svc.mu.RUnlock()
			if active == "" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		mu.Lock()
		gotNew := newCalls
		mu.Unlock()
		if gotNew != 1 {
			t.Fatalf("expected exactly 1 colab new while in-flight cancel held lock, got %d", gotNew)
		}
		if !svc.StateFor(acc.ID).PendingProvisionCheck {
			t.Fatalf("expected PendingProvisionCheck=true after in-flight cancel with inconclusive reconcile")
		}
	})

	// 5. Known active endpoint turning into unnamed `[?]` orphan must NOT be settled as shut down
	t.Run("known_endpoint_turning_orphan_never_settled", func(t *testing.T) {
		svc := NewService(true)
		defer svc.Shutdown()
		acc := core.NewDefaultAccountProfile("OrphKeep", "ok@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
		svc.Settings.Accounts = []core.AccountProfile{acc}
		rt := core.NewAccountRuntimeState()
		rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
		rt.ActiveEndpoint = "ep-still-billing"
		rt.ActiveHardware = "G4"
		rt.SessionStartedAt = time.Now().Add(-10 * time.Minute)
		svc.Runtime[acc.ID] = rt

		svc.mu.Lock()
		ep, canTelemetry, closedRec, nextIF := svc.applyServerSnapshotLocked(
			acc.ID, acc,
			&colab.UsageSnapshot{Balance: 198.0, RatePerHour: 7.0, ActiveAssignments: 1},
			[]core.ColabSessionItem{{Name: "?", Endpoint: "ep-still-billing", Hardware: "G4", Shape: "High-RAM", Variant: "GPU", IsOrphan: true}},
			nil, time.Now(), false, "",
		)
		svc.mu.Unlock()
		afterRT := svc.StateFor(acc.ID)
		if !afterRT.Phase.IsRunning() || ep != "ep-still-billing" || canTelemetry || closedRec != nil || nextIF == nil {
			t.Fatalf("known endpoint still alive as [?] must remain running and unsettled without named telemetry, got phase=%v ep=%q tel=%v closed=%v nextIF=%v", afterRT.Phase.Kind, ep, canTelemetry, closedRec, nextIF)
		}
	})
}

func TestQwen4DoesNotSyncStaleCredentials(t *testing.T) {
	tmp := t.TempDir()
	for _, name := range []string{"COLAB_TOOLS_CONFIG_DIR", "HOME", "USERPROFILE", "CLAUDE_CONFIG_DIR"} {
		t.Setenv(name, tmp)
	}
	svc := NewService(true)
	defer svc.Shutdown()
	acc := core.NewDefaultAccountProfile("Qwen", "qwen@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	acc.LLMModelFile, acc.LLMContextSize = "old.gguf", 4096
	acc = buildLLMPresetProfile(acc, core.LLMPresetQwen4Uncensored, true)
	if acc.LLMModelFile != "" || acc.LLMContextSize != 0 || !acc.AutoSyncCCSwitch {
		t.Fatal("previous model overrides leaked into Qwen4")
	}
	svc.Settings.Accounts = []core.AccountProfile{acc}
	rt := core.NewAccountRuntimeState()
	rt.Phase.Kind, rt.ServerHealthy = core.PhaseRunning, true
	rt.ActiveEndpoint, rt.LLMURLBoundEndpoint = "ep-new", "ep-new"
	rt.PublicURL = "https://current.trycloudflare.com"
	rt.ModelAlias, rt.ContextLimit = core.LLMPresetQwen4Uncensored, 32768
	svc.Runtime[acc.ID] = rt
	if err := svc.Vault.SaveLLMAPIKey(acc.ID, "old-test-key"); err != nil {
		t.Fatal(err)
	}
	svc.Engine = colab.NewEngine(&fakeRunner{onShell: func(string) runner.Result { return runner.Result{ExitCode: 1} }}, svc.Vault)
	if key, err := svc.modelKeyForConnection(acc, rt); err == nil || key != "" {
		t.Fatal("reused a key from a previous session")
	}
	if runtime.GOOS == "windows" {
		return
	} // Native Windows uses WSL path translation.
	svc.Engine = colab.NewEngine(&fakeRunner{onShell: func(cmd string) runner.Result {
		if !strings.Contains(cmd, "download") {
			return runner.Result{ExitCode: 1}
		}
		parts := strings.Split(cmd, "'")
		if len(parts) < 3 || filepath.Base(parts[len(parts)-2]) != "api_key.txt" || !strings.Contains(parts[len(parts)-2], "keydl") {
			return runner.Result{ExitCode: 1}
		}
		if err := os.WriteFile(parts[len(parts)-2], []byte("fresh-test-key"), 0600); err != nil {
			t.Fatal(err)
		}
		return runner.Result{}
	}}, svc.Vault)
	if key, err := svc.modelKeyForConnection(acc, rt); err != nil || key != "fresh-test-key" {
		t.Fatalf("failed to bind current key: %v", err)
	}
	cur := svc.StateFor(acc.ID)
	if cur.LLMKeyURL != rt.PublicURL {
		t.Fatal("key not bound to new URL")
	}
	cur.CCSwitchSynced = true
	resetModelConnection(&cur)
	if cur.LLMKeyURL != "" || cur.CCSwitchSynced || cur.ContextLimit != 0 {
		t.Fatal("connection state survived redeployment")
	}
}

func TestRefreshErrorSeparationAndQwen4CCSwitchPresetSelection(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	svc := NewService(true)
	defer svc.Shutdown()

	acc := core.NewDefaultAccountProfile("Main", "main@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	svc.Settings.Accounts = []core.AccountProfile{acc}
	now := time.Now()
	rt := core.NewAccountRuntimeState()
	rt.LastUsageFetchAt = &now
	rt.CUBalance = 120.5
	svc.Runtime[acc.ID] = rt

	mode := "transient_fail"
	fr := &fakeRunner{
		onShell: func(_ string) runner.Result {
			if mode == "auth_fail" {
				return runner.Result{ExitCode: 1, Stderr: "HTTPError: 401 Unauthorized - invalid_grant"}
			}
			return runner.Result{ExitCode: 1, Stderr: "connection timed out"}
		},
	}
	svc.Engine = colab.NewEngine(fr, svc.Vault)

	// 1. Silent background refresh transient failure with existing cached usage must NOT surface an error banner
	svc.RefreshAccount(acc.ID, false, true)
	if st := svc.StateFor(acc.ID); st.LastError != "" {
		t.Fatalf("expected silent transient refresh failure suppressed when cache exists, got LastError=%q", st.LastError)
	}

	// Background polls must not overwrite the action for a previous failure.
	rt.LastErrorAction, rt.LastError, rt.LastErrorRaw = "stop_existing", "已有实例", "original"
	svc.Runtime[acc.ID] = rt
	svc.RefreshAccount(acc.ID, false, true)
	if st := svc.StateFor(acc.ID); st.LastErrorAction != "stop_existing" || st.LastErrorRaw != "original" {
		t.Errorf("background refresh replaced a pending action with %q", st.LastErrorAction)
	}
	svc.ClearAccountError(acc.ID)
	// Manual refresh exposes a refresh action and keeps technical output in details.
	svc.RefreshAccount(acc.ID, true, false)
	stManual := svc.StateFor(acc.ID)
	if stManual.LastErrorAction != "refresh" || stManual.LastErrorTitle != "账号状态暂未更新" || !strings.Contains(stManual.LastErrorRaw, "timed out") {
		t.Fatalf("unexpected manual refresh error state: title=%q action=%q err=%q raw=%q",
			stManual.LastErrorTitle, stManual.LastErrorAction, stManual.LastError, stManual.LastErrorRaw)
	}

	// 3. Auth failure surfaces action="reauth" even on silent background refresh
	svc.ClearAccountError(acc.ID)
	mode = "auth_fail"
	svc.RefreshAccount(acc.ID, false, true)
	stAuth := svc.StateFor(acc.ID)
	if stAuth.LastErrorAction != "reauth" || stAuth.LastErrorTitle != "Google 登录已过期" {
		t.Fatalf("expected auth error routed to reauth, got title=%q action=%q", stAuth.LastErrorTitle, stAuth.LastErrorAction)
	}

	// 4. One-click RequestSelectLLMPreset configures Qwen4 35B Uncensored + CC Switch sync automatically
	svc.RequestSelectLLMPreset(acc.ID, core.LLMPresetQwen4Uncensored, true)
	updated, _ := svc.SelectedAccount()
	if updated.DeployRecipe != core.RecipeLLMProxy || !updated.EnableLLMModule || updated.LLMPreset != core.LLMPresetQwen4Uncensored || !updated.AutoSyncCCSwitch {
		t.Fatalf("expected Qwen4 Uncensored & AutoSyncCCSwitch enabled, got %+v", updated)
	}
	if !strings.Contains(updated.CCSwitchName, "Qwen4 35B 无审查") {
		t.Fatalf("expected intuitive CCSwitchName for Qwen4 Uncensored, got %q", updated.CCSwitchName)
	}
}
