package core_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/core"
)

func TestInputValidatorBlocksShellInjection(t *testing.T) {
	if !core.IsValidSessionName("llm-coder_01.prod") {
		t.Fatal("valid session name rejected")
	}
	for _, bad := range []string{"foo; rm -rf /", "$(whoami)", "../etc/passwd", ""} {
		if core.IsValidSessionName(bad) {
			t.Fatalf("expected invalid session name: %q", bad)
		}
	}
	if !core.IsValidEndpointURL("https://demo-node.trycloudflare.com") {
		t.Fatal("valid URL rejected")
	}
	for _, bad := range []string{"javascript:alert(1)", "https://evil.com;rm -rf /", "file:///etc/passwd"} {
		if core.IsValidEndpointURL(bad) {
			t.Fatalf("expected invalid URL: %q", bad)
		}
	}
}

func TestSubscriptionTierAndOfflineHoursEstimation(t *testing.T) {
	if core.SuggestedTier(1000) != core.TierAIUltra {
		t.Fatal("expected AI Ultra for 1000 CU")
	}
	if core.SuggestedTier(200) != core.TierColabProPlus {
		t.Fatal("expected Pro+ for 200 CU")
	}
	if core.SuggestedTier(0) != core.TierFree {
		t.Fatal("expected Free for 0 CU")
	}

	acc := core.NewDefaultAccountProfile("Ultra", "u@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc.GPUStrategy = core.GPUStrategyCustom
	acc.QueueTargets = []core.AcceleratorOption{core.AccL4}
	rt := core.NewAccountRuntimeState()
	rt.CUBalance = 2362.2

	// Offline custom queue targeting L4 uses L4 baseline (2.33 CU/h -> ~1014h), never CPU 0.1 CU/h (23622h)
	hrs, basis, ok := rt.EstimatedHoursRemaining(acc)
	if !ok || basis != "L4" || int(hrs+0.5) != 1014 {
		t.Fatalf("unexpected offline estimate: hrs=%.1f basis=%s ok=%v", hrs, basis, ok)
	}

	// Custom queue targeting G4 first uses G4 (7.0 CU/h -> ~337h)
	acc.QueueTargets = []core.AcceleratorOption{core.AccG4, core.AccH100}
	hrs, basis, ok = rt.EstimatedHoursRemaining(acc)
	if !ok || basis != "G4" || int(hrs+0.5) != 337 {
		t.Fatalf("unexpected queue estimate: hrs=%.1f basis=%s ok=%v", hrs, basis, ok)
	}

	// Smart strategy auto-adapts GPU priority per scenario:
	// H3 Flash / ComfyUI / LLM / None -> primary [G4, A100_HIGH, A100_STD] with L4 fallback from round 3;
	// H3 Original -> G4 -> A100_HIGH -> H100 (no fallback by default); GGUF -> L4 -> G4 -> A100_HIGH -> A100_STD (no fallback)
	acc.GPUStrategy = core.GPUStrategyAutoSmart
	acc.DeployRecipe = core.RecipeH3Video
	acc.H3Variant = core.H3VariantFlash
	if got := core.EffectiveQueueTargets(acc); len(got) != 3 || got[0] != core.AccG4 || got[1] != core.AccA100High || got[2] != core.AccA100Std {
		t.Fatalf("expected H3 Flash smart primary order G4->A100_HIGH->A100_STD, got %v", got)
	}
	if fbOn, fbAfter, fbTarget := core.EffectiveFallback(acc); !fbOn || fbAfter != 2 || fbTarget != core.AccL4 {
		t.Fatalf("expected H3 Flash Ultra fallback (true, 2, L4), got (%v, %d, %v)", fbOn, fbAfter, fbTarget)
	}
	acc.DeployRecipe = core.RecipeComfyUIGeneral
	if got := core.EffectiveQueueTargets(acc); len(got) != 3 || got[0] != core.AccG4 || got[1] != core.AccA100High || got[2] != core.AccA100Std {
		t.Fatalf("expected General ComfyUI smart primary order G4->A100_HIGH->A100_STD, got %v", got)
	}
	acc.DeployRecipe = core.RecipeLLMProxy
	if got := core.EffectiveQueueTargets(acc); len(got) != 3 || got[0] != core.AccG4 || got[1] != core.AccA100High || got[2] != core.AccA100Std {
		t.Fatalf("expected LLM Proxy smart primary order G4->A100_HIGH->A100_STD, got %v", got)
	}
	acc.DeployRecipe = core.RecipeNone
	if got := core.EffectiveQueueTargets(acc); len(got) != 3 || got[0] != core.AccG4 || got[1] != core.AccA100High || got[2] != core.AccA100Std {
		t.Fatalf("expected Pure Compute smart primary order G4->A100_HIGH->A100_STD, got %v", got)
	}
	acc.DeployRecipe = core.RecipeH3Video
	acc.H3Variant = core.H3VariantOriginal
	if got := core.EffectiveQueueTargets(acc); len(got) != 3 || got[0] != core.AccG4 || got[1] != core.AccA100High || got[2] != core.AccH100 {
		t.Fatalf("expected H3 Original smart order G4->A100_HIGH->H100, got %v", got)
	}
	if fbEnabled, _, _ := core.EffectiveFallback(acc); fbEnabled {
		t.Fatal("expected EffectiveFallback to stay disabled for H3 Original under auto_smart by default")
	}
	acc.H3Variant = core.H3VariantFlashGGUF
	if got := core.EffectiveQueueTargets(acc); len(got) != 4 || got[0] != core.AccL4 || got[1] != core.AccG4 || got[2] != core.AccA100High || got[3] != core.AccA100Std {
		t.Fatalf("expected H3 GGUF smart order L4->G4->A100_HIGH->A100_STD, got %v", got)
	}
	if fbEnabled, _, _ := core.EffectiveFallback(acc); fbEnabled {
		t.Fatal("expected EffectiveFallback to stay disabled for H3 GGUF under auto_smart")
	}

	// Free tier without paid balance is restricted from SSH/WebUI
	freeAcc := core.NewDefaultAccountProfile("Free", "f@example.com", core.TierFree, core.AuthSystemDefaultOAuth2)
	freeRT := core.NewAccountRuntimeState()
	if !freeRT.IsFreeRuntimeRestricted(freeAcc) {
		t.Fatal("expected free tier without CU balance to be restricted")
	}
}

func TestPoliteQueueEqualJitterFallbackAndScheduleGrace(t *testing.T) {
	now := time.Date(2026, 11, 25, 7, 0, 0, 0, time.Local)

	// Sprint round 1 [30, 60], round 2 [60, 90], round 3+ [90, 180]
	if dMin, ok := core.NextQueueDelay(1, now, now, 0.0); !ok || dMin != 30*time.Second {
		t.Fatalf("expected 30s min delay for round 1, got %v %v", dMin, ok)
	}
	if dMax, ok := core.NextQueueDelay(1, now, now, 1.0); !ok || dMax != 60*time.Second {
		t.Fatalf("expected 60s max delay for round 1, got %v %v", dMax, ok)
	}
	if dMin2, ok := core.NextQueueDelay(2, now, now, 0.0); !ok || dMin2 != 60*time.Second {
		t.Fatalf("expected 60s min delay for round 2, got %v %v", dMin2, ok)
	}
	if dMax2, ok := core.NextQueueDelay(2, now, now, 1.0); !ok || dMax2 != 90*time.Second {
		t.Fatalf("expected 90s max delay for round 2, got %v %v", dMax2, ok)
	}
	if dMin3, ok := core.NextQueueDelay(3, now, now, 0.0); !ok || dMin3 != 90*time.Second {
		t.Fatalf("expected 90s min delay for round 3, got %v %v", dMin3, ok)
	}
	if dMax3, ok := core.NextQueueDelay(3, now, now, 1.0); !ok || dMax3 != 180*time.Second {
		t.Fatalf("expected 180s max delay for round 3, got %v %v", dMax3, ok)
	}
	if _, ok := core.NextQueueDelay(core.QueueMaxAttempts, now, now, 0.5); ok {
		t.Fatal("expected nil after max attempts")
	}
	// Remaining budget must cover one full 240s provision attempt
	if _, ok := core.NextQueueDelay(1, now.Add(-26*time.Minute), now, 1.0); ok {
		t.Fatal("expected nil when elapsed + delay + 240s budget exceeds 30m total wait")
	}
	if d := core.InterTargetDelay(0.0); d != 5*time.Second {
		t.Fatalf("expected 5s min InterTargetDelay, got %v", d)
	}
	if d := core.InterTargetDelay(1.0); d != 10*time.Second {
		t.Fatalf("expected 10s max InterTargetDelay, got %v", d)
	}

	// Two-stage fallback
	r2 := core.QueueTargetsForRound(2, []core.AcceleratorOption{core.AccG4, core.AccH100}, true, 2, core.AccL4, core.TierAIUltra)
	if len(r2) != 2 {
		t.Fatalf("round 2 must not append fallback yet: %v", r2)
	}
	r3 := core.QueueTargetsForRound(3, []core.AcceleratorOption{core.AccG4, core.AccH100}, true, 2, core.AccL4, core.TierAIUltra)
	if len(r3) != 3 || r3[2] != core.AccL4 {
		t.Fatalf("round 3 must append L4 fallback: %v", r3)
	}
	r6 := core.QueueTargetsForRound(6, []core.AcceleratorOption{core.AccG4, core.AccH100}, true, 2, core.AccL4, core.TierAIUltra)
	if len(r6) != 3 || r6[2] != core.AccL4 {
		t.Fatalf("round 6+ in persistent mode must keep L4 fallback active: %v", r6)
	}

	// Real google-colab-cli 0.8.x error classification
	if core.ClassifyProvisionFailure(1, false, "", "HTTP 503 Service Unavailable", "G4").Kind != core.OutcomeCapacity503 {
		t.Fatal("503 should allow queue/fallback")
	}
	for _, uncertainMsg := range []string{
		"requests.exceptions.ReadTimeout: Read timed out",
		"HTTP 502 Bad Gateway",
		"HTTP 504 Gateway Timeout",
		"RemoteDisconnected: Remote end closed connection without response",
	} {
		if got := core.ClassifyProvisionFailure(1, false, "", uncertainMsg, "G4").Kind; got != core.OutcomeUncertain {
			t.Fatalf("%q must classify as OutcomeUncertain to force reconciliation, got %v", uncertainMsg, got)
		}
	}
	if core.ClassifyProvisionFailure(1, true, "", "", "G4").Kind != core.OutcomeUncertain {
		t.Fatal("command timeout must classify as OutcomeUncertain without 15m lock")
	}
	if got := core.ClassifyProvisionFailure(1, false, "", "ProxyError: Cannot connect to proxy", "G4"); got.Kind != core.OutcomePreSubmitError || got.Code != "PROXY_ERROR" {
		t.Fatalf("proxy failure must classify as OutcomePreSubmitError(PROXY_ERROR), got %+v", got)
	}
	if got := core.ClassifyProvisionFailure(1, false, "", "Failed to resolve 'colab.research.google.com'", "G4"); got.Kind != core.OutcomePreSubmitError || got.Code != "PRE_SUBMIT" {
		t.Fatalf("DNS failure must classify as OutcomePreSubmitError(PRE_SUBMIT), got %+v", got)
	}
	if core.ClassifyProvisionFailure(1, false, "", "[colab] Backend rejected accelerator 'G4'. You may not have quota or entitlement for this accelerator on your account.", "G4").Kind != core.OutcomeUnsupportedTier400 {
		t.Fatal("google-colab-cli 0.8.0 Backend rejected accelerator must classify as single-card unsupported 400")
	}
	if core.ClassifyProvisionFailure(1, false, "", "[colab] Allocation refused (precondition failed). This can mean too many active sessions, or a temporary usage or capacity limit.", "G4").Kind != core.OutcomePrecondition412 {
		t.Fatal("412 Allocation refused must classify as OutcomePrecondition412 for active-session inspection")
	}
	if core.ClassifyProvisionFailure(1, false, "", "HTTP 401 Unauthorized", "G4").Kind != core.OutcomeAuthError {
		t.Fatal("401 must classify as OutcomeAuthError without 15m lock")
	}
	rl := core.ClassifyProvisionFailure(1, false, "", "HTTP 429 Too Many Requests\nRetry-After: 1800", "G4")
	if rl.Kind != core.OutcomeRateLimited || rl.RetryAfter != 30*time.Minute {
		t.Fatalf("429 with Retry-After must preserve 30m cooldown hint, got %+v", rl)
	}
	rlDict := core.ClassifyProvisionFailure(1, false, "", "Response: 429 Too Many Requests\nResponse Headers: {'Retry-After': '1800'}", "G4")
	if rlDict.Kind != core.OutcomeRateLimited || rlDict.RetryAfter != 30*time.Minute {
		t.Fatalf("429 with dict-formatted Retry-After must preserve 30m cooldown hint, got %+v", rlDict)
	}
	if got := core.ClassifyProvisionFailure(1, false, "[colab] Creating session 'colab-400abc'...\n", "requests.exceptions.ReadTimeout: Read timed out", "G4"); got.Kind != core.OutcomeUncertain {
		t.Fatalf("session name containing '400' must NOT misclassify ReadTimeout as 400, got %+v", got)
	}
	if core.ClassifyProvisionFailure(1, false, "", "Your account is blocked from accessing Colab due to abusive usage", "G4").Kind != core.OutcomeRateLimited {
		t.Fatal("abuse warning must trigger rate-limit cooldown")
	}

	// Proxy URL validation & redaction + pending provision atomic persistence
	if norm, hasAuth, red, err := core.ValidateProvisionProxyURL("http://alice:topsecret@127.0.0.1:7890"); err != nil || !hasAuth || norm == red || strings.Contains(red, "topsecret") {
		t.Fatalf("expected valid redacted auth proxy, got norm=%q hasAuth=%v red=%q err=%v", norm, hasAuth, red, err)
	}
	if _, _, _, err := core.ValidateProvisionProxyURL("https://proxy.example/?token=secret123"); err == nil {
		t.Fatal("expected proxy URL with query params to be rejected")
	}
	if _, _, _, err := core.ValidateProvisionProxyURL("ftp://127.0.0.1:21"); err == nil {
		t.Fatal("expected unsupported proxy scheme to be rejected")
	}
	if scrubbed := core.RedactProxyInText("dial http://alice:topsecret@127.0.0.1:7890 failed", "http://alice:topsecret@127.0.0.1:7890"); strings.Contains(scrubbed, "topsecret") {
		t.Fatalf("expected proxy password redacted from log snippet, got %q", scrubbed)
	}
	pendingPath := filepath.Join(t.TempDir(), "pending_provision.json")
	if err := core.SavePendingProvisions(pendingPath, map[string]core.PendingProvision{
		"acc-1": {AccountID: "acc-1", SessionName: "colab-tools", TargetDisplay: "G4", StartedAt: now, BaselineEndpoints: []string{"ep-old"}},
	}); err != nil {
		t.Fatalf("SavePendingProvisions failed: %v", err)
	}
	loaded, err := core.LoadPendingProvisions(pendingPath)
	if err != nil || len(loaded) != 1 || loaded["acc-1"].TargetDisplay != "G4" {
		t.Fatalf("LoadPendingProvisions mismatch: %+v err=%v", loaded, err)
	}
	if err := core.SavePendingProvisions(pendingPath, nil); err != nil {
		t.Fatalf("clearing pending provisions failed: %v", err)
	}
	if _, err := os.Stat(pendingPath); !os.IsNotExist(err) {
		t.Fatalf("expected pending_provision.json removed when empty, err=%v", err)
	}
}

func TestWatchdogDualLowLoadAndMultiSlotAggregation(t *testing.T) {
	now := time.Now()
	// Missing reading or TPU never maps to idle
	low := 2
	highCPU := 60
	if core.EvaluateHardwareActivity(&low, nil, false, now).Kind != core.SignalUnknown {
		t.Fatal("nil CPU must be unknown")
	}
	if core.EvaluateHardwareActivity(&low, &low, true, now).Kind != core.SignalUnknown {
		t.Fatal("TPU must be unknown")
	}
	// GPU < 5% but CPU = 60% (weight download / FFmpeg transcode) -> busy
	if core.EvaluateHardwareActivity(&low, &highCPU, false, now).Kind != core.SignalBusy {
		t.Fatal("high CPU during download must stay busy")
	}
	// Both low -> idle
	if core.EvaluateHardwareActivity(&low, &low, false, now).Kind != core.SignalIdle {
		t.Fatal("dual low load must be idle")
	}

	// Multi-slot LLM aggregation: slot 0 idle, slot 1 busy -> overall busy
	f, tr := false, true
	eval := core.EvaluateLLMSlots([]core.SlotInfo{
		{IsProcessing: &f},
		{IsProcessing: &tr},
	}, now)
	if eval.Signal.Kind != core.SignalBusy {
		t.Fatal("second busy slot must keep LLM busy")
	}

	// Never shut down without fresh verified idle signal
	stale := core.ActivitySignal{Kind: core.SignalIdle, ObservedAt: now.Add(-120 * time.Second)}
	act := core.EvaluateWatchdog(core.WatchdogInput{
		IsRunning:           true,
		EnableLLMModule:     true,
		ActivitySignal:      stale,
		AutoShutdownEnabled: true,
		IdleSeconds:         9999,
		TimeoutMinutes:      15,
		WarnBeforeMinutes:   2,
		Now:                 now,
	})
	if act.Kind != core.WatchdogPausedNoSignal {
		t.Fatalf("stale idle signal must pause watchdog, got %+v", act)
	}

	// Status JSON & ComfyUI queue parsing
	status, ok := core.ParseWorkloadStatusJSON(`{"kind":"video","busy":true,"queue_running":1,"port":8188}`)
	if !ok {
		t.Fatal("failed to parse workload status json")
	}
	if b, known := status.IsWorkloadBusy(); !known || !b {
		t.Fatal("expected busy workload")
	}
	cq, ok := core.ParseComfyQueueJSON(`{"queue_running":[["a"]],"queue_pending":[]}`)
	if !ok || !cq.IsBusy() || cq.Running != 1 {
		t.Fatal("expected busy ComfyUI queue")
	}
}

func TestLegacyOnboardingMigrationAndNormalizeHardwareKey(t *testing.T) {
	if got := core.NormalizeHardwareKey("NVIDIA RTX PRO 6000"); got != "G4" {
		t.Fatalf("expected G4, got %q", got)
	}

	// Legacy config migration skips onboarding for existing account users, shows for fresh users
	tmp := t.TempDir()
	withAcc := filepath.Join(tmp, "existing.json")
	_ = os.WriteFile(withAcc, []byte(`{"accounts":[{"id":"11111111-1111-1111-1111-111111111111","displayName":"Old","tier":"colab_pro","queueFallbackTarget":"FUTURE_B200"}]}`), 0o600)
	s1 := core.LoadAppSettings(withAcc)
	if !s1.HasCompletedOnboarding || len(s1.Accounts) != 1 || s1.Accounts[0].QueueFallbackTarget == "FUTURE_B200" {
		t.Fatalf("unexpected legacy load: %+v", s1)
	}

	emptyCfg := filepath.Join(tmp, "empty.json")
	_ = os.WriteFile(emptyCfg, []byte(`{}`), 0o600)
	s2 := core.LoadAppSettings(emptyCfg)
	if s2.HasCompletedOnboarding {
		t.Fatal("fresh empty config must show onboarding")
	}

	// Swift JSONEncoder numeric reference-date migration, isolated_adc identity preservation, cooldown carryover, & corrupt backup
	futureAppleSec := time.Now().Add(12 * time.Minute).Sub(time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)).Seconds()
	swiftCfg := filepath.Join(tmp, "swift-036.json")
	swiftPayload := fmt.Sprintf(`{
		"accounts": [{
			"id": "22222222-2222-2222-2222-222222222222",
			"displayName": "Work",
			"authMode": "isolated_adc",
			"tier": "colab_pro_plus",
			"scheduledStartEnabled": true,
			"scheduledNextFireAt": %.3f
		}],
		"circuitBreakUntilByAccount": {
			"22222222-2222-2222-2222-222222222222": %.3f
		}
	}`, futureAppleSec, futureAppleSec)
	_ = os.WriteFile(swiftCfg, []byte(swiftPayload), 0o600)
	s3 := core.LoadAppSettings(swiftCfg)
	if len(s3.Accounts) != 1 {
		t.Fatalf("Swift 0.3.6 config failed to load: %+v", s3)
	}
	if s3.Accounts[0].AuthMode != core.AuthIsolatedVaultADC {
		t.Fatalf("legacy isolated_adc must migrate to %q, got %q", core.AuthIsolatedVaultADC, s3.Accounts[0].AuthMode)
	}
	if cd, ok := s3.QueueCooldownsByAccount["22222222-2222-2222-2222-222222222222"]; !ok || !cd.After(time.Now()) {
		t.Fatalf("legacy circuitBreakUntilByAccount cooldown must survive upgrade: %+v", s3.QueueCooldownsByAccount)
	}

	// Unknown authMode must NEVER silently downgrade to system default OAuth2
	unknownAcc := core.NewDefaultAccountProfile("Future", "future@example.com", core.TierColabPro, core.AccountAuthMode("future_enterprise_sso"))
	unknownAcc.Sanitize()
	if unknownAcc.AuthMode == core.AuthSystemDefaultOAuth2 {
		t.Fatal("unknown authMode must not downgrade to system default oauth2")
	}

	// Corrupt existing config must be preserved as a .corrupt.<ts> backup
	corruptCfg := filepath.Join(tmp, "corrupt.json")
	_ = os.WriteFile(corruptCfg, []byte(`{"accounts":[broken`), 0o600)
	_ = core.LoadAppSettings(corruptCfg)
	matches, _ := filepath.Glob(corruptCfg + ".corrupt.*")
	if len(matches) == 0 {
		t.Fatal("expected corrupt config backup file to be written")
	}
}

func TestH3DeployEnvValidationAndSanitization(t *testing.T) {
	acc := core.NewDefaultAccountProfile("Video", "v@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc.DeployRecipe = core.RecipeH3Video
	acc.H3Variant = core.H3VariantOriginal
	env, err := core.BuildDeployEnv(acc)
	if err != nil {
		t.Fatalf("unexpected error for original variant: %v", err)
	}
	if _, hasCF := env["ENABLE_CLOUDFLARED"]; hasCF {
		t.Fatalf("video deploy env must not expose ENABLE_CLOUDFLARED: %+v", env)
	}
	if env["COMFY_RECIPE"] != "h3" || env["H3_VARIANT"] != "original" || env["USE_GOOGLE_DRIVE"] != "1" || env["RESTORE_CUSTOM_NODES_SNAPSHOT"] != "0" || env["IDLE_AUTO_STOP_MINUTES"] != "30" {
		t.Fatalf("unexpected deploy env: %+v", env)
	}
	accGeneral := acc
	accGeneral.DeployRecipe = core.RecipeComfyUIGeneral
	if envGen, err := core.BuildDeployEnv(accGeneral); err != nil || envGen["COMFY_RECIPE"] != "general" {
		t.Fatalf("expected COMFY_RECIPE=general for general recipe, got %+v err=%v", envGen, err)
	}
	acc.RestoreCustomNodesSnapshot = true
	if envSnap, err := core.BuildDeployEnv(acc); err != nil || envSnap["RESTORE_CUSTOM_NODES_SNAPSHOT"] != "1" {
		t.Fatalf("expected RESTORE_CUSTOM_NODES_SNAPSHOT=1 when enabled, got %+v err=%v", envSnap, err)
	}
	acc.RestoreCustomNodesSnapshot = false

	// Custom variant rejects command-injection repo / traversal paths
	acc.H3Variant = core.H3VariantCustom
	acc.H3DriveOnly = false
	acc.H3CustomHFRepo = "bad; rm -rf /"
	acc.H3CustomHFFiles = "../evil.safetensors"
	if _, err := core.BuildDeployEnv(acc); err == nil {
		t.Fatal("expected invalid custom HF repo/files to be rejected")
	}

	// Valid custom repo & Drive-only mode both pass cleanly
	acc.H3CustomHFRepo = "VideoRebirthAI/hyperflow-h3-flash"
	acc.H3CustomHFFiles = "fl2va_gguf/model.gguf, ref2va_gguf/model2.gguf"
	env2, err := core.BuildDeployEnv(acc)
	if err != nil || env2["H3_CUSTOM_HF_REPO"] != "VideoRebirthAI/hyperflow-h3-flash" {
		t.Fatalf("expected valid custom HF config, got %+v err=%v", env2, err)
	}

	acc.H3DriveOnly = true
	acc.H3CustomHFRepo = ""
	acc.H3CustomHFFiles = ""
	if env3, err := core.BuildDeployEnv(acc); err != nil || env3["H3_DRIVE_ONLY"] != "1" {
		t.Fatalf("expected drive-only custom mode to pass, got %+v err=%v", env3, err)
	}

	// Switching back to a built-in H3 preset must NOT carry over custom H3DriveOnly=1
	acc.H3Variant = core.H3VariantFlash
	if env4, err := core.BuildDeployEnv(acc); err != nil || env4["H3_DRIVE_ONLY"] != "0" {
		t.Fatalf("built-in H3 preset must force H3_DRIVE_ONLY=0, got %+v err=%v", env4, err)
	}

	// EffectiveIdleTimeoutMinutes uses unified IdleTimeoutMinutes
	acc.IdleTimeoutMinutes = 15
	acc.EnableLLMModule = false
	if got := core.EffectiveIdleTimeoutMinutes(acc); got != 15 {
		t.Fatalf("expected unified 15m idle timeout, got %d", got)
	}
	acc.IdleTimeoutMinutes = 0
	if got := core.EffectiveIdleTimeoutMinutes(acc); got != 40 {
		t.Fatalf("expected fallback 40m idle timeout when <5, got %d", got)
	}

	// Drive subpath sanitizer blocks traversal & shell metacharacters
	if got := core.SanitizeDriveSubpath("/content/drive/MyDrive/../../etc/passwd", "/content/drive/MyDrive/ColabTools/outputs"); got != "/content/drive/MyDrive/ColabTools/outputs" {
		t.Fatalf("traversal must fall back cleanly, got %q", got)
	}
}

func TestVRAMProtectionCrossModelFallbackAndEcoSaver(t *testing.T) {
	// Pro / AI Pro / PAYG VRAM protection under GPUStrategyAutoSmart
	for _, tier := range []core.SubscriptionTier{core.TierAIPro, core.TierColabPro, core.TierPayAsYouGo} {
		acc := core.NewDefaultAccountProfile("Pro", "p@example.com", tier, core.AuthSystemDefaultOAuth2)
		acc.GPUStrategy = core.GPUStrategyAutoSmart
		acc.DeployRecipe = core.RecipeH3Video

		// 31B Original: strictly [A100_HIGH], no L4/T4; fallback disabled by default
		acc.H3Variant = core.H3VariantOriginal
		acc.AllowCrossModelFallback = false
		if got := core.EffectiveQueueTargets(acc); len(got) != 1 || got[0] != core.AccA100High {
			t.Fatalf("tier %s 31B must only queue [A100_HIGH], got %v", tier, got)
		}
		if fbOn, after, target := core.EffectiveFallback(acc); fbOn || after != 2 || target != core.AccL4 {
			t.Fatalf("tier %s 31B default fallback = (%v,%d,%v), want (false,2,L4)", tier, fbOn, after, target)
		}

		// 31B Original with AllowCrossModelFallback=true: primary [A100_HIGH], round 3+ adds L4
		acc.AllowCrossModelFallback = true
		if fbOn, after, target := core.EffectiveFallback(acc); !fbOn || after != 2 || target != core.AccL4 {
			t.Fatalf("tier %s 31B cross-model fallback = (%v,%d,%v), want (true,2,L4)", tier, fbOn, after, target)
		}
		r3 := core.QueueTargetsForRound(3, core.EffectiveQueueTargets(acc), true, 2, core.AccL4, tier)
		if len(r3) != 2 || r3[0] != core.AccA100High || r3[1] != core.AccL4 {
			t.Fatalf("tier %s 31B round 3 expected [A100_HIGH, L4], got %v", tier, r3)
		}

		// H3 Flash: [A100_HIGH, A100_STD, L4], never T4
		acc.H3Variant = core.H3VariantFlash
		if got := core.EffectiveQueueTargets(acc); len(got) != 3 || got[0] != core.AccA100High || got[1] != core.AccA100Std || got[2] != core.AccL4 {
			t.Fatalf("tier %s H3 Flash expected [A100_HIGH, A100_STD, L4], got %v", tier, got)
		}
		if fbOn, _, _ := core.EffectiveFallback(acc); fbOn {
			t.Fatalf("tier %s H3 Flash must not fall back to T4", tier)
		}

		// H3 GGUF: [L4, A100_HIGH, A100_STD], no T4 fallback
		acc.H3Variant = core.H3VariantFlashGGUF
		if got := core.EffectiveQueueTargets(acc); len(got) != 3 || got[0] != core.AccL4 || got[1] != core.AccA100High || got[2] != core.AccA100Std {
			t.Fatalf("tier %s GGUF expected [L4, A100_HIGH, A100_STD], got %v", tier, got)
		}
		if fbOn, _, _ := core.EffectiveFallback(acc); fbOn {
			t.Fatalf("tier %s GGUF must disable fallback", tier)
		}

		// General ComfyUI / LLM Proxy / Pure Compute: [A100_HIGH, A100_STD, L4] with T4 fallback
		for _, recipe := range []core.DeployRecipe{core.RecipeComfyUIGeneral, core.RecipeLLMProxy, core.RecipeNone} {
			acc.DeployRecipe = recipe
			if got := core.EffectiveQueueTargets(acc); len(got) != 3 || got[0] != core.AccA100High || got[1] != core.AccA100Std || got[2] != core.AccL4 {
				t.Fatalf("tier %s recipe %s expected [A100_HIGH, A100_STD, L4], got %v", tier, recipe, got)
			}
			if fbOn, after, target := core.EffectiveFallback(acc); !fbOn || after != 2 || target != core.AccT4 {
				t.Fatalf("tier %s recipe %s expected fallback (true,2,T4), got (%v,%d,%v)", tier, recipe, fbOn, after, target)
			}
		}
	}

	// Free tier under AutoSmart
	freeAcc := core.NewDefaultAccountProfile("Free", "f@example.com", core.TierFree, core.AuthSystemDefaultOAuth2)
	freeAcc.GPUStrategy = core.GPUStrategyAutoSmart
	if got := core.EffectiveQueueTargets(freeAcc); len(got) != 1 || got[0] != core.AccT4 {
		t.Fatalf("free tier expected [T4], got %v", got)
	}
	if fbOn, _, target := core.EffectiveFallback(freeAcc); fbOn || target != core.AccT4 {
		t.Fatalf("free tier fallback expected (false, _, T4), got (%v, %v)", fbOn, target)
	}

	// EcoSaver VRAM protection
	ultraEco := core.NewDefaultAccountProfile("UltraEco", "ue@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	ultraEco.GPUStrategy = core.GPUStrategyEcoSaver
	ultraEco.DeployRecipe = core.RecipeH3Video
	ultraEco.H3Variant = core.H3VariantOriginal
	if got := core.EffectiveQueueTargets(ultraEco); len(got) != 2 || got[0] != core.AccA100High || got[1] != core.AccG4 {
		t.Fatalf("Ultra eco 31B expected [A100_HIGH, G4], got %v", got)
	}
	proEco := core.NewDefaultAccountProfile("ProEco", "pe@example.com", core.TierColabPro, core.AuthSystemDefaultOAuth2)
	proEco.GPUStrategy = core.GPUStrategyEcoSaver
	proEco.DeployRecipe = core.RecipeH3Video
	proEco.H3Variant = core.H3VariantOriginal
	if got := core.EffectiveQueueTargets(proEco); len(got) != 1 || got[0] != core.AccA100High {
		t.Fatalf("Pro eco 31B expected [A100_HIGH], got %v", got)
	}
	proEco.H3Variant = core.H3VariantFlash
	if got := core.EffectiveQueueTargets(proEco); len(got) != 1 || got[0] != core.AccL4 {
		t.Fatalf("Pro eco Flash expected [L4], got %v", got)
	}
	proEco.H3Variant = core.H3VariantFlashGGUF
	if got := core.EffectiveQueueTargets(proEco); len(got) != 1 || got[0] != core.AccL4 {
		t.Fatalf("Pro eco GGUF expected [L4], got %v", got)
	}
	proEco.DeployRecipe = core.RecipeComfyUIGeneral
	if got := core.EffectiveQueueTargets(proEco); len(got) != 2 || got[0] != core.AccL4 || got[1] != core.AccT4 {
		t.Fatalf("Pro eco ComfyUI expected [L4, T4], got %v", got)
	}
	freeAcc.GPUStrategy = core.GPUStrategyEcoSaver
	if got := core.EffectiveQueueTargets(freeAcc); len(got) != 1 || got[0] != core.AccT4 {
		t.Fatalf("Free eco expected [T4], got %v", got)
	}

	// DefaultFallbackTarget must never select H100/A100 when L4 is already in primary list
	if got := core.DefaultFallbackTarget([]core.AcceleratorOption{core.AccL4, core.AccG4, core.AccA100}, core.TierAIUltra); got != core.AccT4 {
		t.Fatalf("DefaultFallbackTarget with L4 present on Ultra must return T4, got %v", got)
	}
	if got := core.DefaultFallbackTarget([]core.AcceleratorOption{core.AccL4, core.AccT4}, core.TierColabPro); got != core.AccT4 {
		t.Fatalf("DefaultFallbackTarget with L4+T4 present on Pro must return T4 (never A100), got %v", got)
	}
	if got := core.DefaultFallbackTarget([]core.AcceleratorOption{core.AccG4, core.AccA100}, core.TierAIUltra); got != core.AccL4 {
		t.Fatalf("DefaultFallbackTarget with G4+A100 on Ultra must return L4, got %v", got)
	}

	// IsSmallVRAMHardware & ShouldCrossModelDowngrade
	if !core.IsSmallVRAMHardware("NVIDIA L4") || !core.IsSmallVRAMHardware("Tesla T4") || core.IsSmallVRAMHardware("NVIDIA A100") {
		t.Fatal("IsSmallVRAMHardware classification mismatch")
	}
	acc31B := core.NewDefaultAccountProfile("31B", "31b@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc31B.DeployRecipe = core.RecipeH3Video
	acc31B.H3Variant = core.H3VariantOriginal
	acc31B.AllowCrossModelFallback = false
	if core.ShouldCrossModelDowngrade(acc31B, "L4") {
		t.Fatal("ShouldCrossModelDowngrade must be false when AllowCrossModelFallback=false")
	}
	acc31B.AllowCrossModelFallback = true
	if !core.ShouldCrossModelDowngrade(acc31B, "L4") || !core.ShouldCrossModelDowngrade(acc31B, "T4") {
		t.Fatal("ShouldCrossModelDowngrade must be true on L4/T4 when AllowCrossModelFallback=true")
	}
	if core.ShouldCrossModelDowngrade(acc31B, "A100") || core.ShouldCrossModelDowngrade(acc31B, "G4") {
		t.Fatal("ShouldCrossModelDowngrade must be false on A100/G4")
	}
	acc31B.EnableLLMModule = true
	if core.ShouldCrossModelDowngrade(acc31B, "L4") {
		t.Fatal("ShouldCrossModelDowngrade must be false when EnableLLMModule=true")
	}
}

func TestNextQueueDelayForModeAndPersistentHours(t *testing.T) {
	now := time.Date(2026, 11, 26, 2, 0, 0, 0, time.Local)

	// EffectivePersistentHours normalizes invalid/default to 8 and clamps to 1..24
	acc := core.NewDefaultAccountProfile("Persist", "p@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	if acc.QueuePersistentMode {
		t.Fatal("QueuePersistentMode must default to false")
	}
	if got := core.EffectivePersistentHours(acc); got != 8 {
		t.Fatalf("expected default persistent hours 8, got %d", got)
	}
	acc.QueuePersistentMaxHours = -3
	if got := core.EffectivePersistentHours(acc); got != 8 {
		t.Fatalf("expected <=0 persistent hours to normalize to 8, got %d", got)
	}
	acc.QueuePersistentMaxHours = 99
	if got := core.EffectivePersistentHours(acc); got != 24 {
		t.Fatalf("expected >24 persistent hours to clamp to 24, got %d", got)
	}
	acc.QueuePersistentMaxHours = 12
	if got := core.EffectivePersistentHours(acc); got != 12 {
		t.Fatalf("expected 12 persistent hours, got %d", got)
	}

	// Standard mode (!persistent): 8 rounds / 30m cap with sprint rounds 1 (30-60s) & 2 (60-90s), then 90-180s
	dStd, ok := core.NextQueueDelayForMode(1, now, now, 0.5, false, 8)
	if !ok || dStd != 45*time.Second {
		t.Fatalf("standard mode round 1 expected 45s, got (%v, %v)", dStd, ok)
	}
	if _, ok := core.NextQueueDelayForMode(core.QueueMaxAttempts, now, now, 0.5, false, 8); ok {
		t.Fatal("standard mode must stop at QueueMaxAttempts")
	}
	if _, ok := core.NextQueueDelayForMode(1, now.Add(-26*time.Minute), now, 1.0, false, 8); ok {
		t.Fatal("standard mode must stop when elapsed + delay + 240s budget exceeds 30m")
	}

	// Persistent mode: rounds 1..3 match standard (30-60s / 60-90s / 90-180s), rounds 4+ stay in 4-6m (240s..360s)
	d1Min, ok := core.NextQueueDelayForMode(1, now, now, 0.0, true, 8)
	if !ok || d1Min != 30*time.Second {
		t.Fatalf("persistent round 1 min expected 30s, got (%v, %v)", d1Min, ok)
	}
	d3Max, ok := core.NextQueueDelayForMode(3, now, now, 1.0, true, 8)
	if !ok || d3Max != 180*time.Second {
		t.Fatalf("persistent round 3 max expected 180s, got (%v, %v)", d3Max, ok)
	}
	for _, attempt := range []int{4, 5, 6, 15} {
		dMin, okMin := core.NextQueueDelayForMode(attempt, now, now, 0.0, true, 8)
		dMax, okMax := core.NextQueueDelayForMode(attempt, now, now, 1.0, true, 8)
		dMid, okMid := core.NextQueueDelayForMode(attempt, now, now, 0.5, true, 8)
		if !okMin || dMin != 240*time.Second {
			t.Fatalf("attempt %d min expected 240s (4m), got (%v, %v)", attempt, dMin, okMin)
		}
		if !okMax || dMax != 360*time.Second {
			t.Fatalf("attempt %d max expected 360s (6m), got (%v, %v)", attempt, dMax, okMax)
		}
		if !okMid || dMid != 300*time.Second {
			t.Fatalf("attempt %d mid expected 300s (5m), got (%v, %v)", attempt, dMid, okMid)
		}
	}

	// Persistent 8h cap & wake-from-sleep resilience (checks total elapsed + 240s budget, stops cleanly past cap)
	if _, ok := core.NextQueueDelayForMode(10, now.Add(-7*time.Hour-53*time.Minute), now, 1.0, true, 8); ok {
		t.Fatal("persistent mode must stop when elapsed + delay + 240s budget exceeds 8h")
	}
	if d, ok := core.NextQueueDelayForMode(10, now.Add(-7*time.Hour-45*time.Minute), now, 0.0, true, 8); !ok || d != 240*time.Second {
		t.Fatalf("persistent mode within 8h expected 240s, got (%v, %v)", d, ok)
	}
}

func TestSettingsSchemaVersionAndHistoryInFlightPersistence(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")

	// Legacy config without schemaVersion loads cleanly and upgrades to CurrentConfigSchemaVersion on save
	legacyJSON := `{"accounts":[],"backgroundRefreshSeconds":180,"manualRefreshDebounceSeconds":5,"enableNotifications":true,"themePreference":"dark"}`
	if err := os.WriteFile(cfgPath, []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := core.LoadAppSettings(cfgPath)
	if loaded.SchemaVersion != core.CurrentConfigSchemaVersion {
		t.Fatalf("expected upgraded schemaVersion=%d, got %d", core.CurrentConfigSchemaVersion, loaded.SchemaVersion)
	}
	if err := loaded.Save(cfgPath); err != nil {
		t.Fatalf("save settings failed: %v", err)
	}
	rawSaved, err := os.ReadFile(cfgPath)
	if err != nil || !strings.Contains(string(rawSaved), `"schemaVersion": 1`) {
		t.Fatalf("expected persisted schemaVersion=1, got %q err=%v", string(rawSaved), err)
	}

	// Single HistoryStore InFlight round-trip: hidden from Query(), persisted across reloads, closed idempotently by AddRecord()
	histPath := filepath.Join(dir, "history.json")
	store := core.LoadHistoryStore(histPath)
	started := time.Now().Add(-25 * time.Minute).UTC().Truncate(time.Second)
	sampleAt := started.Add(25 * time.Minute)
	if err := store.UpsertInFlight(core.HistoryRecord{
		ID:                 "sess-inflight-1",
		AccountID:          "acc-1",
		AccountName:        "Ultra",
		SessionName:        "colab-tools",
		Endpoint:           "m-s-ledger-1",
		Hardware:           "A100",
		StartedAt:          started,
		ConsumedCU:         5.0,
		StartBalance:       400.0,
		StartBalanceValid:  true,
		MeasuredSingleRate: 12.0,
		LastSampleAt:       &sampleAt,
		LastUptimeSec:      1500,
	}); err != nil {
		t.Fatalf("UpsertInFlight failed: %v", err)
	}
	if recs, _ := store.Query(core.HistoryFilter{}, time.Now()); len(recs) != 0 {
		t.Fatalf("InFlight record must NOT appear in closed Query() results, got %d", len(recs))
	}
	reloaded := core.LoadHistoryStore(histPath)
	inFlight := reloaded.InFlightByAccount()
	if len(inFlight) != 1 || inFlight["acc-1"].Endpoint != "m-s-ledger-1" || inFlight["acc-1"].ConsumedCU != 5.0 {
		t.Fatalf("unexpected reloaded in-flight map: %+v", inFlight)
	}
	ended := time.Now().UTC()
	if err := reloaded.AddRecord(core.HistoryRecord{
		ID:             "sess-inflight-1",
		Kind:           core.HistoryKindSession,
		AccountID:      "acc-1",
		AccountName:    "Ultra",
		Endpoint:       "m-s-ledger-1",
		StartedAt:      started,
		EndedAt:        &ended,
		DurationSec:    1500,
		Hardware:       "A100",
		ConsumedCU:     5.2,
		BillingBasis:   core.BillingMeasured,
		ShutdownReason: core.ShutdownManual,
	}); err != nil {
		t.Fatalf("closing in-flight record via AddRecord failed: %v", err)
	}
	if left := reloaded.InFlightByAccount(); len(left) != 0 {
		t.Fatalf("expected 0 in-flight records after closing, got %+v", left)
	}
	if recs, _ := reloaded.Query(core.HistoryFilter{}, time.Now()); len(recs) != 1 || recs[0].ConsumedCU != 5.2 {
		t.Fatalf("expected 1 closed record after AddRecord, got %+v", recs)
	}

	// Late UpsertInFlight for an already settled session ID must NEVER resurrect it
	if err := reloaded.UpsertInFlight(core.HistoryRecord{
		ID:            "sess-inflight-1",
		AccountID:     "acc-1",
		Endpoint:      "m-s-ledger-1",
		StartedAt:     started,
		ConsumedCU:    5.0,
		LastUptimeSec: 1500,
	}); err != nil {
		t.Fatalf("late UpsertInFlight should be ignored without error, got %v", err)
	}
	if left := reloaded.InFlightByAccount(); len(left) != 0 {
		t.Fatalf("settled session must NOT be resurrected by late UpsertInFlight: %+v", left)
	}

	// Legacy active_sessions.json one-time migration into HistoryStore InFlight
	legacyActivePath := filepath.Join(dir, "active_sessions.json")
	legacyActiveJSON := `{"sessions":{"acc-legacy":{"accountId":"acc-legacy","accountName":"Legacy","sessionName":"colab-tools","endpoint":"m-s-old","hardware":"A100","startedAt":"2026-11-28T06:00:00Z","lastSampleAt":"2026-11-28T06:30:00Z","lastUptimeSec":1800,"estimatedCU":4.5}}}`
	if err := os.WriteFile(legacyActivePath, []byte(legacyActiveJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.ImportLegacyActiveSessions(legacyActivePath); err != nil {
		t.Fatalf("ImportLegacyActiveSessions failed: %v", err)
	}
	migrated := reloaded.InFlightByAccount()
	if rec, ok := migrated["acc-legacy"]; !ok || rec.Endpoint != "m-s-old" || rec.ConsumedCU != 4.5 {
		t.Fatalf("expected legacy active session migrated into InFlight, got %+v", migrated)
	}
	if _, err := os.Stat(legacyActivePath + ".migrated"); err != nil {
		t.Fatalf("expected legacy file renamed to .migrated, err=%v", err)
	}
}

func TestEligibleAcceleratorsPrelaunchSummaryAndSessionLock(t *testing.T) {
	norm := core.NormalizeEligibleAccelerators([]string{"T4", "h100", "A100", "g4", "L4", "v6e-1", "V5E1", "A100", "unknown"})
	wantNorm := []core.AcceleratorOption{core.AccG4, core.AccH100, core.AccA100High, core.AccA100Std, core.AccL4, core.AccT4, core.AccTPUV6e1, core.AccTPUV5e1}
	if len(norm) != len(wantNorm) {
		t.Fatalf("expected %v, got %v", wantNorm, norm)
	}
	for i := range wantNorm {
		if norm[i] != wantNorm[i] {
			t.Fatalf("index %d: expected %v, got %v", i, wantNorm[i], norm[i])
		}
	}

	// AI Pro account with 200 CU whose server-reported eligibleGpus only contains A100/L4/T4
	// must NEVER attempt G4 even if Tier note were Pro+.
	aiPro := core.NewDefaultAccountProfile("AIPro200", "aipro@example.com", core.TierColabProPlus, core.AuthIsolatedVaultADC)
	aiPro.EligibleAccelerators = []core.AcceleratorOption{core.AccA100, core.AccL4, core.AccT4}
	aiPro.DeployRecipe = core.RecipeH3Video
	aiPro.H3Variant = core.H3VariantFlash
	aiPro.Sanitize()

	if aiPro.HasHighTierGPU() {
		t.Fatal("account without G4/H100 in EligibleAccelerators must NOT report HasHighTierGPU")
	}
	targets := core.EffectiveQueueTargets(aiPro)
	if len(targets) != 3 || targets[0] != core.AccA100High || targets[1] != core.AccA100Std || targets[2] != core.AccL4 {
		t.Fatalf("expected A100_HIGH->A100_STD->L4 for eligible-only standard paid account, got %v", targets)
	}
	if badge := aiPro.DisplayTierBadge(); badge != "付费卡池" {
		t.Fatalf("expected unconfirmed eligible standard paid badge 付费卡池, got %q", badge)
	}
	aiPro.TierUserConfirmed = true
	if badge := aiPro.DisplayTierBadge(); badge != "Pro+" {
		t.Fatalf("expected user-confirmed badge Pro+, got %q", badge)
	}

	summaryDrive := core.PrelaunchSummary(aiPro)
	if !strings.Contains(summaryDrive, "优先抢 A100 高配 → A100 标准 → L4") || !strings.Contains(summaryDrive, "约 12/2.3 CU/h") || !strings.Contains(summaryDrive, "成片存 Google Drive") {
		t.Fatalf("unexpected Drive PrelaunchSummary: %q", summaryDrive)
	}
	aiPro.UseGoogleDrive = false
	summaryTemp := core.PrelaunchSummary(aiPro)
	if !strings.Contains(summaryTemp, "成片仅存云电脑（关机清空）") {
		t.Fatalf("expected explicit temp-disk warning in PrelaunchSummary, got %q", summaryTemp)
	}

	// Session state lock isolates active running session from next-boot profile mutations.
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.SessionLocked = true
	rt.SessionRecipe = core.RecipeH3Video
	rt.SessionH3Variant = core.H3VariantFlash
	rt.SessionWorkloadKind = core.WorkloadVideo
	rt.SessionEnableLLM = false
	rt.SessionIdleTimeoutMin = 10

	aiPro.DeployRecipe = core.RecipeLLMProxy
	aiPro.EnableLLMModule = true
	aiPro.WorkloadKind = core.WorkloadLLM
	aiPro.IdleTimeoutMinutes = 40

	r, v, k, isLLM := rt.EffectiveSessionState(aiPro)
	if r != core.RecipeH3Video || v != core.H3VariantFlash || k != core.WorkloadVideo || isLLM {
		t.Fatalf("expected locked video session preserved, got (%v, %v, %v, %v)", r, v, k, isLLM)
	}
	if rt.EffectiveSessionIdleTimeout(aiPro) != 10 {
		t.Fatalf("expected locked idle timeout 10m, got %d", rt.EffectiveSessionIdleTimeout(aiPro))
	}
	if !rt.HasPendingModeSwitch(aiPro) {
		t.Fatal("expected HasPendingModeSwitch=true when next-boot preset differs from locked session")
	}
	if !rt.IsTempOutputActive(aiPro) {
		t.Fatal("expected IsTempOutputActive=true when UseGoogleDrive=false on active video session")
	}
	now := time.Now()
	rt.WatchdogDeferredForTempOutputs = true
	rt.TempGuardGraceUntil = now.Add(9 * time.Minute)
	if rem := rt.RemainingTempGuardGraceSeconds(now); rem < 530 || rem > 550 {
		t.Fatalf("unexpected remaining grace seconds: %d", rem)
	}
}

func TestA100SplitTargetsAndLegacyMigration(t *testing.T) {
	// 1. NormalizeEligibleAccelerators expands server "A100" into A100_HIGH + A100_STD
	norm := core.NormalizeEligibleAccelerators([]string{"A100", "L4", "T4"})
	want := []core.AcceleratorOption{core.AccA100High, core.AccA100Std, core.AccL4, core.AccT4}
	if len(norm) != len(want) {
		t.Fatalf("expected %v, got %v", want, norm)
	}
	for i := range want {
		if norm[i] != want[i] {
			t.Fatalf("index %d: expected %v, got %v", i, want[i], norm[i])
		}
	}

	// 2. SmartQueueTargets for Ultra & Pro tiers
	ultraOrig := core.NewDefaultAccountProfile("U31B", "u@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	ultraOrig.DeployRecipe = core.RecipeH3Video
	ultraOrig.H3Variant = core.H3VariantOriginal
	if got := core.EffectiveQueueTargets(ultraOrig); len(got) != 3 || got[0] != core.AccG4 || got[1] != core.AccA100High || got[2] != core.AccH100 {
		t.Fatalf("Ultra H3 31B expected [G4, A100_HIGH, H100], got %v", got)
	}
	ultraFlash := core.NewDefaultAccountProfile("UFlash", "u@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	ultraFlash.DeployRecipe = core.RecipeH3Video
	ultraFlash.H3Variant = core.H3VariantFlash
	if got := core.EffectiveQueueTargets(ultraFlash); len(got) != 3 || got[0] != core.AccG4 || got[1] != core.AccA100High || got[2] != core.AccA100Std {
		t.Fatalf("Ultra H3 Flash expected [G4, A100_HIGH, A100_STD], got %v", got)
	}

	// 3. Legacy single "A100" migration in Sanitize
	legacyHigh := core.NewDefaultAccountProfile("LegHigh", "l@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	legacyHigh.GPUStrategy = core.GPUStrategyCustom
	legacyHigh.HighMem = true
	legacyHigh.DeployRecipe = core.RecipeH3Video
	legacyHigh.H3Variant = core.H3VariantFlash
	legacyHigh.QueueTargets = []core.AcceleratorOption{core.AccG4, core.AccA100, core.AccL4}
	legacyHigh.Sanitize()
	if len(legacyHigh.QueueTargets) != 4 || legacyHigh.QueueTargets[1] != core.AccA100High || legacyHigh.QueueTargets[2] != core.AccA100Std {
		t.Fatalf("expected legacy A100+HighMem expanded to [G4, A100_HIGH, A100_STD, L4], got %v", legacyHigh.QueueTargets)
	}

	legacy31B := core.NewDefaultAccountProfile("Leg31B", "l@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	legacy31B.GPUStrategy = core.GPUStrategyCustom
	legacy31B.HighMem = true
	legacy31B.DeployRecipe = core.RecipeH3Video
	legacy31B.H3Variant = core.H3VariantOriginal
	legacy31B.QueueTargets = []core.AcceleratorOption{core.AccA100}
	legacy31B.Sanitize()
	if len(legacy31B.QueueTargets) != 1 || legacy31B.QueueTargets[0] != core.AccA100High {
		t.Fatalf("expected legacy H3 31B A100 migrated strictly to [A100_HIGH], got %v", legacy31B.QueueTargets)
	}

	legacyStd := core.NewDefaultAccountProfile("LegStd", "l@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	legacyStd.GPUStrategy = core.GPUStrategyCustom
	legacyStd.HighMem = false
	legacyStd.QueueTargets = []core.AcceleratorOption{core.AccA100, core.AccL4}
	legacyStd.Sanitize()
	if len(legacyStd.QueueTargets) != 2 || legacyStd.QueueTargets[0] != core.AccA100Std || legacyStd.QueueTargets[1] != core.AccL4 {
		t.Fatalf("expected legacy A100+StdRAM migrated to [A100_STD, L4], got %v", legacyStd.QueueTargets)
	}

	// 4. EligibleCardsSummary keeps concise "A100 / L4 / T4"
	pro := core.NewDefaultAccountProfile("Pro", "p@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	pro.EligibleAccelerators = []core.AcceleratorOption{core.AccA100High, core.AccA100Std, core.AccL4, core.AccT4}
	if sum := pro.EligibleCardsSummary(); sum != "A100 / L4 / T4" {
		t.Fatalf("expected concise EligibleCardsSummary 'A100 / L4 / T4', got %q", sum)
	}

	// 5. NormalizeHardwareKey keeps history grouping under "A100"
	for _, raw := range []string{"A100_HIGH", "A100_STD", "A100 高配", "A100 标准", "NVIDIA A100-SXM4-80GB"} {
		if k := core.NormalizeHardwareKey(raw); k != "A100" {
			t.Fatalf("NormalizeHardwareKey(%q) = %q, want A100", raw, k)
		}
	}
}

func TestLLMPresetsAndBuildLLMDeployEnv(t *testing.T) {
	pq4, ok := core.LookupLLMPreset(core.LLMPresetQwen4Uncensored)
	if !ok || pq4.HFRepo != "AtomicChat/Qwen4-35B-A3B-Uncensored-GGUF" || pq4.ModelAlias != "qwen4-35b-uncensored" || !pq4.UseRepairLoRA || pq4.SamplingArgs == "" {
		t.Fatalf("expected Qwen4 uncensored preset configured with repair LoRA & sampling args, got %+v ok=%v", pq4, ok)
	}
	p14, ok := core.LookupLLMPreset(core.LLMPresetCoder14B)
	if !ok || p14.HFRepo == "" || p14.ModelAlias == "" {
		t.Fatalf("expected coder 14B preset defined, got %+v ok=%v", p14, ok)
	}
	p32, ok := core.LookupLLMPreset(core.LLMPresetCoder32B)
	if !ok || p32.HFRepo == "" || p32.ModelAlias == "" {
		t.Fatalf("expected coder 32B preset defined, got %+v ok=%v", p32, ok)
	}

	// Existing accounts without a preset keep the previous model until Qwen4 is selected.
	defAcc := core.NewDefaultAccountProfile("LLMDefault", "def@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	defAcc.DeployRecipe = core.RecipeLLMProxy
	defAcc.EnableLLMModule = true
	defAcc.WorkloadKind = core.WorkloadLLM
	if legacy := core.BuildLLMDeployEnv(defAcc); legacy["MODEL_ALIAS"] != "qwen2.5-14b" || legacy["AUTO_REPAIR_LORA"] != "" {
		t.Fatalf("legacy settings unexpectedly switched models: %v", legacy)
	}
	defAcc.LLMPreset = core.LLMPresetQwen4Uncensored
	defEnv := core.BuildLLMDeployEnv(defAcc)
	if defEnv["HF_REPO"] != pq4.HFRepo || defEnv["MODEL_ALIAS"] != pq4.ModelAlias || defEnv["AUTO_REPAIR_LORA"] != "1" || !strings.Contains(defEnv["SAMPLING_ARGS"], "--reasoning-effort high") {
		t.Fatalf("expected Qwen4 Uncensored with full params, got %+v", defEnv)
	}

	acc := core.NewDefaultAccountProfile("LLMUser", "llm@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc.DeployRecipe = core.RecipeLLMProxy
	acc.EnableLLMModule = true
	acc.WorkloadKind = core.WorkloadLLM
	acc.LLMPreset = core.LLMPresetCoder32B
	env := core.BuildLLMDeployEnv(acc)
	if env["HF_REPO"] != p32.HFRepo || env["MODEL_ALIAS"] != p32.ModelAlias {
		t.Fatalf("expected preset repo/alias (%q,%q), got (%q,%q)", p32.HFRepo, p32.ModelAlias, env["HF_REPO"], env["MODEL_ALIAS"])
	}
	if _, exists := env["FORCE_MODEL_FILE"]; exists {
		t.Fatalf("unexpected FORCE_MODEL_FILE when unset: %v", env)
	}

	// Custom overrides + file + context validation
	acc.LLMPreset = core.LLMPresetCustom
	acc.LLMHFRepo = "unsloth/Qwen3-32B-GGUF"
	acc.LLMModelAlias = "qwen3-32b-code"
	acc.LLMModelFile = "Qwen3-32B-Q4_K_M.gguf"
	acc.LLMContextSize = 65536
	env2 := core.BuildLLMDeployEnv(acc)
	if env2["HF_REPO"] != "unsloth/Qwen3-32B-GGUF" || env2["MODEL_ALIAS"] != "qwen3-32b-code" {
		t.Fatalf("expected custom HF_REPO/MODEL_ALIAS, got %+v", env2)
	}
	if env2["FORCE_MODEL_FILE"] != "Qwen3-32B-Q4_K_M.gguf" {
		t.Fatalf("expected FORCE_MODEL_FILE, got %+v", env2)
	}
	if env2["FORCE_CTX"] != "65536:q8_0 65536:q4_0" {
		t.Fatalf("expected FORCE_CTX '65536:q8_0 65536:q4_0', got %q", env2["FORCE_CTX"])
	}

	// Malicious filename or out-of-range context must be stripped
	acc.LLMModelFile = "../etc/passwd;rm -rf /"
	acc.LLMContextSize = 99999999
	env3 := core.BuildLLMDeployEnv(acc)
	if _, exists := env3["FORCE_MODEL_FILE"]; exists {
		t.Fatalf("malicious FORCE_MODEL_FILE must be dropped: %+v", env3)
	}
	if _, exists := env3["FORCE_CTX"]; exists {
		t.Fatalf("out-of-range FORCE_CTX must be dropped: %+v", env3)
	}
}

func TestGPUOverrideRulesMigrationMutualExclusionAndVRAMMatch(t *testing.T) {
	// 1. Legacy AllowCrossModelFallback migrates once to L4/T4 -> H3 Flash GGUF rule
	mig := core.NewDefaultAccountProfile("Mig", "m@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	mig.DeployRecipe = core.RecipeH3Video
	mig.H3Variant = core.H3VariantOriginal
	mig.AllowCrossModelFallback = true
	mig.Sanitize()
	if !mig.EnableGPUOverrides || len(mig.GPUOverrides) != 1 {
		t.Fatalf("expected legacy AllowCrossModelFallback migrated into 1 GPUOverrideRule, got enabled=%v rules=%+v", mig.EnableGPUOverrides, mig.GPUOverrides)
	}
	if mig.AllowCrossModelFallback {
		t.Fatal("expected AllowCrossModelFallback cleared after migration")
	}
	if eff, matched := core.ResolveProfileForAccelerator(mig, core.AccL4); matched == nil || eff.H3Variant != core.H3VariantFlashGGUF {
		t.Fatalf("expected L4 to match migrated GGUF rule, got matched=%+v variant=%v", matched, eff.H3Variant)
	}
	// Idempotent re-sanitize
	mig.Sanitize()
	if len(mig.GPUOverrides) != 1 {
		t.Fatalf("expected idempotent migration with 1 rule, got %d", len(mig.GPUOverrides))
	}

	// 2. Mutual exclusion across rules: L4 appears in rule 1 and rule 2 -> kept only in rule 1
	ex := core.NewDefaultAccountProfile("Ex", "e@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	ex.EnableGPUOverrides = true
	ex.GPUOverrides = []core.GPUOverrideRule{
		{ID: "r1", Accelerators: []core.AcceleratorOption{core.AccL4, core.AccT4}, DeployRecipe: core.RecipeLLMProxy, LLMPreset: core.LLMPresetCoder14B},
		{ID: "r2", Accelerators: []core.AcceleratorOption{core.AccL4, core.AccA100High}, DeployRecipe: core.RecipeH3Video, H3Variant: core.H3VariantOriginal},
	}
	ex.Sanitize()
	if len(ex.GPUOverrides) != 2 || len(ex.GPUOverrides[1].Accelerators) != 1 || ex.GPUOverrides[1].Accelerators[0] != core.AccA100High {
		t.Fatalf("expected L4 deduplicated from rule 2, got %+v", ex.GPUOverrides)
	}

	// 3. Measured VRAM distinguishes A100 80G vs A100 40G even when A100_HIGH was requested
	if got := core.ResolveAllocatedAccelerator("NVIDIA A100-SXM4-80GB", 81920, false, core.AccA100High); got != core.AccA100High {
		t.Fatalf("expected 80G A100 -> A100_HIGH, got %v", got)
	}
	if got := core.ResolveAllocatedAccelerator("NVIDIA A100-SXM4-40GB", 40960, false, core.AccA100High); got != core.AccA100Std {
		t.Fatalf("expected 40G A100 (even when A100_HIGH requested) -> A100_STD, got %v", got)
	}
	if got := core.ResolveAllocatedAccelerator("A100", 0, false, core.AccA100High); got != core.AccA100High {
		t.Fatalf("expected fallback to requestedOpt A100_HIGH when VRAM unknown, got %v", got)
	}

	// 4. Compatibility check passes when default is H3 31B but L4 has a compatible override rule
	l4Only := core.NewDefaultAccountProfile("L4Only", "l4@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	l4Only.EligibleAccelerators = []core.AcceleratorOption{core.AccL4, core.AccT4}
	l4Only.DeployRecipe = core.RecipeH3Video
	l4Only.H3Variant = core.H3VariantOriginal
	l4Only.GPUStrategy = core.GPUStrategyAutoSmart
	if err := core.CheckTaskHardwareCompatibility(l4Only); err == nil {
		t.Fatal("expected compatibility error for H3 31B on L4/T4-only account without override")
	}
	l4Only.EnableGPUOverrides = true
	l4Only.GPUOverrides = []core.GPUOverrideRule{
		{ID: "l4-gguf", Accelerators: []core.AcceleratorOption{core.AccL4}, DeployRecipe: core.RecipeH3Video, H3Variant: core.H3VariantFlashGGUF},
	}
	l4Only.Sanitize()
	if err := core.CheckTaskHardwareCompatibility(l4Only); err != nil {
		t.Fatalf("expected compatibility check to pass with L4 GGUF override, got %v", err)
	}
	if fbOn, _, fbTarget := core.EffectiveFallback(l4Only); !fbOn || fbTarget != core.AccL4 {
		t.Fatalf("expected auto_smart 31B with L4 override to enable L4 fallback, got (%v, %v)", fbOn, fbTarget)
	}

	// 5. Legacy AllowCrossModelFallback=true on non-H3-31B account (e.g., LLM Proxy) must NOT inject a video rule
	llmOld := core.NewDefaultAccountProfile("LLMOld", "lo@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	llmOld.DeployRecipe = core.RecipeLLMProxy
	llmOld.EnableLLMModule = true
	llmOld.AllowCrossModelFallback = true
	llmOld.Sanitize()
	if llmOld.AllowCrossModelFallback || len(llmOld.GPUOverrides) != 0 {
		t.Fatalf("LLM account with stale AllowCrossModelFallback must not gain video rule, got fallback=%v rules=%+v", llmOld.AllowCrossModelFallback, llmOld.GPUOverrides)
	}

	// 6. L4 / TPU targets enforce ProbeHighMemDisable; leading-dash GGUF rejected; duplicate rule IDs deduplicated
	for _, opt := range []core.AcceleratorOption{core.AccL4, core.AccTPUV6e1, core.AccTPUV5e1} {
		pts := opt.ProbeTargets()
		if len(pts) != 1 || pts[0].HighMemMode != core.ProbeHighMemDisable {
			t.Fatalf("expected %s to use ProbeHighMemDisable, got %+v", opt, pts)
		}
	}
	if core.IsValidGGUFFileName("-bad.gguf") || core.IsValidGGUFFileName(".hidden.gguf") {
		t.Fatal("leading dash/dot GGUF names must be rejected")
	}
	dupID := core.NewDefaultAccountProfile("DupID", "d@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	dupID.GPUOverrides = []core.GPUOverrideRule{
		{ID: "same", Accelerators: []core.AcceleratorOption{core.AccL4}, DeployRecipe: core.RecipeH3Video, H3Variant: core.H3VariantFlashGGUF},
		{ID: "same", Accelerators: []core.AcceleratorOption{core.AccT4}, DeployRecipe: core.RecipeLLMProxy, LLMPreset: core.LLMPresetCoder14B},
	}
	dupID.Sanitize()
	if dupID.GPUOverrides[0].ID == dupID.GPUOverrides[1].ID {
		t.Fatalf("expected duplicate rule IDs deduplicated, got %+v", dupID.GPUOverrides)
	}

	// 7. SessionProfileComplete prevents next-boot custom defaults from leaking into locked override session
	base := core.NewDefaultAccountProfile("LeakCheck", "lk@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	base.LLMModelFile = "NextBootOnly.gguf"
	base.LLMContextSize = 131072
	base.DriveScriptPath = "/content/drive/MyDrive/next_boot.sh"
	rtLock := core.NewAccountRuntimeState()
	rtLock.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rtLock.SessionLocked = true
	rtLock.SessionProfileComplete = true
	rtLock.SessionRecipe = core.RecipeLLMProxy
	rtLock.SessionEnableLLM = true
	rtLock.SessionLLMPreset = core.LLMPresetCoder14B
	effLock := core.SessionEffectiveProfile(base, rtLock)
	if effLock.LLMModelFile != "" || effLock.LLMContextSize != 0 || effLock.DriveScriptPath != "" {
		t.Fatalf("next-boot defaults leaked into complete locked session: %+v", effLock)
	}

	// 8. SmartQueueTargets aligns with CheckTaskHardwareCompatibility when only T4 has an override rule
	t4OnlyRule := core.NewDefaultAccountProfile("T4Rule", "t4@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	t4OnlyRule.EligibleAccelerators = []core.AcceleratorOption{core.AccL4, core.AccT4}
	t4OnlyRule.DeployRecipe = core.RecipeH3Video
	t4OnlyRule.H3Variant = core.H3VariantOriginal
	t4OnlyRule.GPUStrategy = core.GPUStrategyAutoSmart
	t4OnlyRule.EnableGPUOverrides = true
	t4OnlyRule.GPUOverrides = []core.GPUOverrideRule{
		{ID: "t4-gguf", Accelerators: []core.AcceleratorOption{core.AccT4}, DeployRecipe: core.RecipeH3Video, H3Variant: core.H3VariantFlashGGUF},
	}
	t4OnlyRule.Sanitize()
	effTargets := core.EffectiveQueueTargets(t4OnlyRule)
	if len(effTargets) != 1 || effTargets[0] != core.AccT4 {
		t.Fatalf("expected EffectiveQueueTargets=[T4] when only T4 has compatible override, got %v", effTargets)
	}
}
