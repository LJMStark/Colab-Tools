package app

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/colab"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/scripts/templates"
	"github.com/google/uuid"
)

// Post-Allocation Dispatch, Interactive Drive Mount, Video/LLM Deploy & Logs

// checkIncompatibleA100ForH3Original guards against launching 31B H3 Original on an A100 whose VRAM is measured <64GB or unknown,
// regardless of whether the deployment came from default settings, a GPU override rule, or manual DeployNow.
func checkIncompatibleA100ForH3Original(deployAcc core.AccountProfile, hwProbe string, vramTotalMB int, actualOpt core.AcceleratorOption) (bool, string) {
	if deployAcc.DeployRecipe != core.RecipeH3Video || deployAcc.H3Variant != core.H3VariantOriginal || deployAcc.EnableLLMModule {
		return false, ""
	}
	if !strings.Contains(strings.ToUpper(hwProbe), "A100") {
		return false, ""
	}
	if vramTotalMB > 0 && vramTotalMB < 64000 {
		return true, fmt.Sprintf("分到 A100 %.0fGB（不够跑 31B 原版），已暂停部署；可改用轻量 GGUF 或立即关机止损。", float64(vramTotalMB)/1024.0)
	}
	if actualOpt == core.AccA100Std || vramTotalMB == 0 {
		return true, "分到 A100 但未能确认是 80GB 显存，已暂停部署防爆显存；可改用轻量 GGUF 或立即关机止损。"
	}
	return false, ""
}

func (s *Service) handlePostAllocation(acc core.AccountProfile, hardware string, usedFallback, usedStandardRAM bool, requestedOpt core.AcceleratorOption) {
	estRate := core.EstimatedHourlyCU(hardware)
	hwTitle := strings.TrimSpace(hardware)
	if hwTitle == "" {
		hwTitle = "云端显卡"
	}

	// Always settle transitional PhaseStarting / PhaseQueuing via authoritative server fetch first
	// so we also collect live measured VRAM (needed to distinguish 80GB vs 40GB A100 before dispatching overrides).
	if !s.refreshAccount(acc.ID, true) {
		usage, sessions, err := s.Engine.FetchUsageAndSessions(context.Background(), acc)
		if err == nil {
			inFlight := s.inFlightForAccount(acc.ID)
			s.mu.Lock()
			ep, running, closedRec, nextInFlight := s.applyServerSnapshotLocked(acc.ID, acc, usage, sessions, inFlight, time.Now(), true, "")
			s.mu.Unlock()
			s.commitSnapshotHistory(acc, closedRec, nextInFlight, false)
			if running {
				s.fetchAndApplyTelemetry(acc, ep)
			}
		} else {
			s.mutateAndNotify(func() {
				rt := s.Runtime[acc.ID]
				if rt.Phase.Kind == core.PhaseStarting || rt.Phase.Kind == core.PhaseQueuing {
					rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
					rt.ActiveHardware = hardware
					s.Runtime[acc.ID] = rt
				}
			})
		}
	}

	rtAfter := s.StateFor(acc.ID)
	hwProbe := strings.TrimSpace(rtAfter.GPUName)
	if hwProbe == "" {
		hwProbe = strings.TrimSpace(rtAfter.ActiveHardware)
	}
	if hwProbe == "" {
		hwProbe = hardware
	}
	// If A100 VRAM was not yet measured on the first telemetry attempt, retry once before dispatching overrides
	if strings.Contains(strings.ToUpper(hwProbe), "A100") && rtAfter.VRAMTotalMB == 0 && rtAfter.ActiveEndpoint != "" {
		s.fetchAndApplyTelemetry(acc, rtAfter.ActiveEndpoint)
		rtAfter = s.StateFor(acc.ID)
		if name := strings.TrimSpace(rtAfter.GPUName); name != "" {
			hwProbe = name
		}
	}
	actualOpt := core.ResolveAllocatedAccelerator(hwProbe, rtAfter.VRAMTotalMB, usedStandardRAM, requestedOpt)
	// Conservative VRAM guard: when A100 VRAM could not be measured and rules distinguish 40G vs 80G,
	// prefer AccA100Std so we never blindly launch an 80GB-only payload on an unverified 40GB card.
	vramProbeFallback40G := false
	if strings.Contains(strings.ToUpper(hwProbe), "A100") && rtAfter.VRAMTotalMB == 0 && acc.EnableGPUOverrides && actualOpt == core.AccA100High {
		_, highRule := core.ResolveProfileForAccelerator(acc, core.AccA100High)
		_, stdRule := core.ResolveProfileForAccelerator(acc, core.AccA100Std)
		if (highRule != nil && stdRule == nil) || (stdRule != nil && (highRule == nil || highRule.ID != stdRule.ID)) {
			actualOpt = core.AccA100Std
			vramProbeFallback40G = true
		}
	}
	deployAcc, matchedRule := core.ResolveProfileForAccelerator(acc, actualOpt)

	downgraded := false
	if matchedRule == nil && core.ShouldCrossModelDowngrade(acc, hwProbe) {
		downgraded = true
		deployAcc.H3Variant = core.H3VariantFlashGGUF
	} else if matchedRule != nil && acc.DeployRecipe == core.RecipeH3Video && acc.H3Variant == core.H3VariantOriginal && deployAcc.DeployRecipe == core.RecipeH3Video && deployAcc.H3Variant == core.H3VariantFlashGGUF {
		downgraded = true
	}

	a100Actual40G := requestedOpt == core.AccA100High && actualOpt == core.AccA100Std && (rtAfter.VRAMTotalMB > 0 || vramProbeFallback40G)
	matchedRuleID := ""
	if matchedRule != nil {
		matchedRuleID = matchedRule.ID
	}

	// Guard against launching 31B H3 Original on a 40GB (or unverified) A100 across both default config and GPU override rules.
	incompatibleA100VRAM, incompatibleA100Reason := false, ""
	if !downgraded {
		incompatibleA100VRAM, incompatibleA100Reason = checkIncompatibleA100ForH3Original(deployAcc, hwProbe, rtAfter.VRAMTotalMB, actualOpt)
	}

	willAutoDeploy := !incompatibleA100VRAM && (deployAcc.DeployRecipe.IsVideoComfy() ||
		deployAcc.EnableLLMModule ||
		(deployAcc.WorkloadKind != core.WorkloadGeneral && strings.TrimSpace(deployAcc.DriveScriptPath) != "") ||
		(matchedRule != nil && deployAcc.DeployRecipe == core.RecipeNone && strings.TrimSpace(deployAcc.DriveScriptPath) != ""))

	notifyTitle := fmt.Sprintf("抢到 %s 了！", hwTitle)
	notifyBody := fmt.Sprintf("%s 已开机就绪（约 %.2f CU/h），可以开始使用", acc.DisplayName, estRate)
	if willAutoDeploy {
		notifyBody = fmt.Sprintf("%s 已开机（约 %.2f CU/h），正在部署%s。", acc.DisplayName, estRate, recipeLabelForSession(deployAcc, false))
	}
	if incompatibleA100VRAM {
		if rtAfter.VRAMTotalMB > 0 {
			notifyTitle = fmt.Sprintf("已抢到 A100（实测 %.0fG，低于 31B 所需显存）", float64(rtAfter.VRAMTotalMB)/1024.0)
		} else {
			notifyTitle = "已抢到 A100（未能确认 80G 显存）"
		}
		notifyBody = fmt.Sprintf("%s 已暂停自动部署 H3 原版以防爆显存；可在主控制台一键切轻量 GGUF，或立即关机止损", acc.DisplayName)
	} else if a100Actual40G {
		if vramProbeFallback40G {
			notifyTitle = "已抢到 A100（未测得显存，按 40G 保守分流）"
		} else {
			notifyTitle = "已抢到 A100（实测 40G 显存）"
		}
		if matchedRule != nil {
			notifyBody = fmt.Sprintf("%s 已自动按「%s」配置部署以防爆显存", acc.DisplayName, matchedRule.DisplaySummary())
		} else {
			notifyBody = fmt.Sprintf("%s 已自动回退按默认配置部署以防爆显存", acc.DisplayName)
		}
	} else if downgraded {
		notifyTitle = fmt.Sprintf("抢到保底 %s（已自动切轻量 GGUF）", hwTitle)
		notifyBody = fmt.Sprintf("%s 已开机（约 %.2f CU/h），已自动切轻量 GGUF 部署，完成后会自动打开", acc.DisplayName, estRate)
	} else if matchedRule != nil {
		notifyTitle = fmt.Sprintf("抢到 %s（已命中专属配置）", actualOpt.ShortChipLabel())
		notifyBody = fmt.Sprintf("%s 已开机（约 %.2f CU/h），正按显卡指定规则加载「%s」", acc.DisplayName, estRate, matchedRule.DisplaySummary())
	} else if usedFallback {
		notifyBody += "（保底显卡）"
	}
	s.SendNotification(notifyTitle, notifyBody, true)

	// Lock the resolved deployment profile onto the active session without mutating next-boot defaults.
	var inFlightSnap *core.HistoryRecord
	s.mu.Lock()
	if cur, ok := s.Runtime[acc.ID]; ok {
		cur.LastAllocHadShortage = false
		if cur.Phase.IsRunning() {
			cur.SessionFallbackUsed = usedFallback
			cur.SessionModelDowngraded = downgraded
			cur.SessionUsedStandardRAM = usedStandardRAM
			cur.SessionLocked = true
			cur.SessionProfileComplete = true
			cur.SessionRecipe = deployAcc.DeployRecipe
			cur.SessionH3Variant = deployAcc.H3Variant
			cur.SessionH3GGUFQuant = deployAcc.H3GGUFQuant
			cur.SessionH3CustomHFRepo = deployAcc.H3CustomHFRepo
			cur.SessionH3CustomHFFiles = deployAcc.H3CustomHFFiles
			cur.SessionH3DriveOnly = deployAcc.H3DriveOnly
			cur.SessionWorkloadKind = deployAcc.WorkloadKind
			cur.SessionEnableLLM = deployAcc.EnableLLMModule
			cur.SessionIsVideoComfy = !deployAcc.EnableLLMModule && deployAcc.DeployRecipe.IsVideoComfy()
			cur.SessionRemoteServicePort = deployAcc.RemoteServicePort
			cur.SessionDriveScriptPath = deployAcc.DriveScriptPath
			cur.SessionLLMPreset = deployAcc.LLMPreset
			cur.SessionLLMHFRepo = deployAcc.LLMHFRepo
			cur.SessionLLMModelAlias = deployAcc.LLMModelAlias
			cur.SessionLLMModelFile = deployAcc.LLMModelFile
			cur.SessionLLMContextSize = deployAcc.LLMContextSize
			cur.SessionMatchedRuleID = matchedRuleID
			cur.SessionAllocatedOpt = actualOpt
			if cur.SessionIdleTimeoutMin < 5 {
				cur.SessionIdleTimeoutMin = core.EffectiveIdleTimeoutMinutes(deployAcc)
			}
			if incompatibleA100VRAM {
				cur.DeployFailed = true
				cur.DeployError = incompatibleA100Reason
			}
			inFlightSnap = buildInFlightRecordLocked(acc, cur, time.Now())
		}
		s.Runtime[acc.ID] = cur
	}
	s.mu.Unlock()
	if inFlightSnap != nil {
		s.upsertInFlight(*inFlightSnap)
	}
	s.notifyUI()

	if incompatibleA100VRAM {
		return
	}

	runtimeEnv := map[string]string{
		"COLAB_ALLOCATED_GPU": hwProbe,
	}
	if rtAfter.VRAMTotalMB > 0 {
		runtimeEnv["COLAB_VRAM_MB"] = fmt.Sprintf("%d", rtAfter.VRAMTotalMB)
	}
	if matchedRuleID != "" {
		runtimeEnv["COLAB_MATCHED_RULE_ID"] = matchedRuleID
	}

	if deployAcc.DeployRecipe.IsVideoComfy() {
		s.launchVideoDeployFlowWithEnv(deployAcc, runtimeEnv)
		return
	}

	if deployAcc.EnableLLMModule {
		s.launchLLMDeployFlowWithEnv(deployAcc, runtimeEnv)
		return
	}

	if deployAcc.DeployRecipe == core.RecipeNone && strings.TrimSpace(deployAcc.DriveScriptPath) != "" {
		svcCtx, cancelSvcCtx := s.serviceContext()
		defer cancelSvcCtx()
		mounted, reason, decision := s.runInteractiveDriveMountWithPrompt(svcCtx, deployAcc, "", "", false)
		if mounted {
			ok, _, errMsg := s.Engine.RunDriveStartScriptWithEnv(svcCtx, deployAcc, runtimeEnv)
			if ok {
				_ = s.refreshAccount(acc.ID, true)
			} else if errMsg != "" {
				s.ShowProblemWithDetail("启动脚本未能运行", "算力实例已开机，仍在计费。请检查脚本和 Drive 连接，不再使用时请关机。", errMsg)
			}
		} else if decision == driveSkipped {
			s.ShowToast("已跳过 Drive，本次不运行启动脚本。")
		} else {
			s.ShowProblemWithDetail("启动脚本未能运行", "未连接 Drive，算力实例仍在计费。请重新连接 Drive 后再试。", reason)
		}
	}
}

func buildTaskPresetProfile(acc core.AccountProfile, recipe core.DeployRecipe, variant core.H3Variant) core.AccountProfile {
	prevLLM := acc.EnableLLMModule
	acc.DeployRecipe = recipe
	switch recipe {
	case core.RecipeH3Video, core.RecipeComfyUIGeneral:
		if recipe == core.RecipeH3Video {
			if variant != "" {
				acc.H3Variant = variant
			} else if acc.H3Variant == "" {
				acc.H3Variant = core.H3VariantFlash
			}
		}
		acc.WorkloadKind = core.WorkloadVideo
		acc.EnableLLMModule = false
		acc.RemoteServicePort = 8188
		acc.LocalSSHTunnelPort = 8188
		if prevLLM && acc.IdleTimeoutMinutes == 40 {
			acc.IdleTimeoutMinutes = 10
		}
	case core.RecipeLLMProxy:
		acc.WorkloadKind = core.WorkloadLLM
		acc.EnableLLMModule = true
		acc.RemoteServicePort = 18080
		acc.LocalSSHTunnelPort = 18080
		if acc.IdleTimeoutMinutes <= 15 {
			acc.IdleTimeoutMinutes = 40
		}
	default:
		acc.WorkloadKind = core.WorkloadGeneral
		acc.EnableLLMModule = false
	}
	return acc
}

func buildLLMPresetProfile(acc core.AccountProfile, llmPreset string, autoCCSwitch bool) core.AccountProfile {
	acc = buildTaskPresetProfile(acc, core.RecipeLLMProxy, "")
	if llmPreset != "" {
		acc.LLMPreset = llmPreset
		acc.LLMHFRepo = ""
		acc.LLMModelAlias = ""
		acc.LLMModelFile = ""
		acc.LLMContextSize = 0
	}
	if autoCCSwitch {
		acc.AutoSyncCCSwitch = true
		defaultName := fmt.Sprintf("Colab (%s)", acc.DisplayName)
		if strings.TrimSpace(acc.CCSwitchName) == "" || acc.CCSwitchName == defaultName {
			if spec, ok := core.LookupLLMPreset(acc.LLMPreset); ok {
				acc.CCSwitchName = fmt.Sprintf("%s (%s)", spec.Label, acc.DisplayName)
			} else {
				acc.CCSwitchName = fmt.Sprintf("Colab Qwen4 (%s)", acc.DisplayName)
			}
		}
	}
	return acc
}

func targetTaskPresetLabel(recipe core.DeployRecipe, variant core.H3Variant) string {
	if recipe == core.RecipeH3Video {
		if variant == "" {
			variant = core.H3VariantFlash
		}
		return variant.DisplayName()
	}
	return recipe.DisplayName()
}

func targetTaskPresetFullLabel(recipe core.DeployRecipe, variant core.H3Variant, llmPreset string) string {
	if recipe == core.RecipeLLMProxy && llmPreset != "" {
		if spec, ok := core.LookupLLMPreset(llmPreset); ok {
			return spec.Label
		}
	}
	return targetTaskPresetLabel(recipe, variant)
}

// RequestSelectLLMPreset selects a specific built-in LLM preset (such as Qwen4 Uncensored) in one click,
// optionally enabling and pre-configuring automatic CC Switch integration.
func (s *Service) RequestSelectLLMPreset(accountID, llmPreset string, autoCCSwitch bool) {
	s.requestSelectTaskPresetInternal(accountID, core.RecipeLLMProxy, "", llmPreset, autoCCSwitch)
}

// RequestSelectTaskPreset updates next-boot preferences immediately when idle,
// or prompts the user to choose "next boot only" vs "redeploy now" when switching modes on a running machine.
func (s *Service) RequestSelectTaskPreset(accountID string, recipe core.DeployRecipe, variant core.H3Variant) {
	s.requestSelectTaskPresetInternal(accountID, recipe, variant, "", false)
}

func (s *Service) requestSelectTaskPresetInternal(accountID string, recipe core.DeployRecipe, variant core.H3Variant, llmPreset string, autoCCSwitch bool) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	if recipe == core.RecipeH3Video && variant == "" {
		variant = core.H3VariantFlash
	}
	rt := s.StateFor(accountID)
	if !rt.Phase.IsRunning() {
		s.applyNextBootPresetInternal(accountID, recipe, variant, llmPreset, autoCCSwitch, false)
		if recipe == core.RecipeLLMProxy && llmPreset == core.LLMPresetQwen4Uncensored && autoCCSwitch {
			s.ShowToast("已选 Qwen4。点「开机并部署」后自动配置 CC Switch。")
		}
		return
	}

	curRecipe, curVariant, _, _ := rt.EffectiveSessionState(acc)
	sameAsRunning := curRecipe == recipe &&
		(recipe != core.RecipeH3Video || curVariant == variant) &&
		(recipe != core.RecipeLLMProxy || llmPreset == "" || rt.SessionLLMPreset == llmPreset)
	if sameAsRunning {
		s.applyNextBootPresetInternal(accountID, recipe, variant, llmPreset, autoCCSwitch, false)
		return
	}

	curLabel := rt.EffectiveSessionTaskLabel(acc)
	targetLabel := targetTaskPresetFullLabel(recipe, variant, llmPreset)
	var riskNotes []string
	if rt.QueueRunning > 0 || rt.QueuePending > 0 {
		riskNotes = append(riskNotes, fmt.Sprintf("当前有 %d 条正在渲染、%d 条排队中", rt.QueueRunning, rt.QueuePending))
	}
	if tempCnt := rt.TemporaryVideoCount(acc); tempCnt > 0 {
		riskNotes = append(riskNotes, fmt.Sprintf("临时盘有 %d 条成片，建议先下载", tempCnt))
	} else if tempCnt < 0 {
		riskNotes = append(riskNotes, "临时盘成片数量未确认，请先检查")
	}
	msg := fmt.Sprintf("「%s」正在运行并计费。现在切换会中断当前任务。", curLabel)
	if len(riskNotes) > 0 {
		msg += "\n\n" + strings.Join(riskNotes, "，") + "。"
	}
	s.PresentActionPrompt(&core.UserActionPrompt{
		ID:                 uuid.New().String(),
		Kind:               core.PromptSwitchModeWhileRunning,
		AccountID:          accountID,
		ExpectedEndpoint:   rt.ActiveEndpoint,
		Title:              fmt.Sprintf("切换到「%s」", targetLabel),
		Message:            msg,
		PrimaryLabel:       "只改下次开机",
		SecondaryLabel:     "立刻重装切过去",
		CancelLabel:        "取消",
		TargetRecipe:       recipe,
		TargetH3Variant:    variant,
		TargetLLMPreset:    llmPreset,
		TargetAutoCCSwitch: autoCCSwitch,
	})
}

func (s *Service) applyNextBootPresetOnly(accountID string, recipe core.DeployRecipe, variant core.H3Variant, showNotice bool) {
	s.applyNextBootPresetInternal(accountID, recipe, variant, "", false, showNotice)
}

func (s *Service) applyNextBootPresetInternal(accountID string, recipe core.DeployRecipe, variant core.H3Variant, llmPreset string, autoCCSwitch, showNotice bool) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	var updated core.AccountProfile
	if recipe == core.RecipeLLMProxy && (llmPreset != "" || autoCCSwitch) {
		updated = buildLLMPresetProfile(acc, llmPreset, autoCCSwitch)
	} else {
		updated = buildTaskPresetProfile(acc, recipe, variant)
	}
	s.updateAccountProfile(updated, false)
	s.ClearAccountError(accountID)
	if showNotice {
		s.ShowToast(fmt.Sprintf("已设为下次开机使用「%s」，当前运行任务不受影响", targetTaskPresetFullLabel(recipe, variant, llmPreset)))
	}
}

func (s *Service) validateH3DeployEnv(acc core.AccountProfile) bool {
	if acc.DeployRecipe != core.RecipeH3Video {
		return true
	}
	if _, err := core.BuildDeployEnv(acc); err != nil {
		if s.StateFor(acc.ID).Phase.IsRunning() {
			s.ShowProblem("自定义 H3 参数不完整", "云端仍在计费。"+err.Error())
		} else {
			s.showProblem(Problem{
				Title: "自定义 H3 参数不完整", Message: "本次未开机，不扣点。\n" + err.Error(),
				AccountID: acc.ID, Action: EditModel,
			})
		}
		return false
	}
	return true
}

func (s *Service) redeploySwitchedMode(accountID string, recipe core.DeployRecipe, variant core.H3Variant, llmPreset string, autoCCSwitch bool, expectedEndpoint string) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	rtSnap := s.StateFor(accountID)
	if isEndpointStale(rtSnap, expectedEndpoint) {
		s.ShowProblem("本次切换已取消", "算力实例状态已变化。请核对正在运行的任务后再试。")
		return
	}

	var updated core.AccountProfile
	if recipe == core.RecipeLLMProxy && (llmPreset != "" || autoCCSwitch) {
		updated = buildLLMPresetProfile(acc, llmPreset, autoCCSwitch)
	} else {
		updated = buildTaskPresetProfile(acc, recipe, variant)
	}
	if !s.validateH3DeployEnv(updated) {
		return
	}

	// Flush pending ComfyUI workflow edits to Drive BEFORE shutting down the video workflow syncer.
	oldSessAcc := core.SessionEffectiveProfile(acc, rtSnap)
	wasVideo := rtSnap.SessionIsVideoComfy || (!oldSessAcc.EnableLLMModule && oldSessAcc.DeployRecipe.IsVideoComfy())
	if wasVideo && acc.UseGoogleDrive && (!rtSnap.DriveMountedKnown || rtSnap.DriveActuallyMounted) {
		flushCtx, cancelFlush := context.WithTimeout(context.Background(), 20*time.Second)
		_ = s.Engine.FlushWorkspaceToDrive(flushCtx, oldSessAcc)
		cancelFlush()
	}

	if updated.DeployRecipe == core.RecipeNone {
		stopCtx, cancelStop := context.WithTimeout(context.Background(), 25*time.Second)
		stopErr := s.Engine.StopRemoteManagedServices(stopCtx, oldSessAcc)
		cancelStop()
		if stopErr != nil {
			s.ShowProblemWithDetail("未能切换部署方案", "无法确认原服务已停止。请检查运行详情，算力实例可能仍在计费。", stopErr.Error())
			return
		}
	}

	s.updateAccountProfile(updated, true)
	s.ClearAccountError(accountID)

	s.cancelDeployFlow(accountID)
	s.cancelDeployWatcher(accountID)
	s.StopSSHTunnel(accountID)

	var switchedInFlight *core.HistoryRecord
	s.mu.Lock()
	cur := s.Runtime[accountID]
	if isEndpointStale(cur, expectedEndpoint) {
		s.mu.Unlock()
		return
	}
	cur.SessionLocked = true
	cur.SessionProfileComplete = true
	cur.SessionRecipe = updated.DeployRecipe
	cur.SessionH3Variant = updated.H3Variant
	cur.SessionH3GGUFQuant = updated.H3GGUFQuant
	cur.SessionH3CustomHFRepo = updated.H3CustomHFRepo
	cur.SessionH3CustomHFFiles = updated.H3CustomHFFiles
	cur.SessionH3DriveOnly = updated.H3DriveOnly
	cur.SessionWorkloadKind = updated.WorkloadKind
	cur.SessionEnableLLM = updated.EnableLLMModule
	cur.SessionIdleTimeoutMin = core.EffectiveIdleTimeoutMinutes(updated)
	cur.SessionIsVideoComfy = updated.DeployRecipe.IsVideoComfy()
	cur.SessionRemoteServicePort = updated.RemoteServicePort
	cur.SessionDriveScriptPath = updated.DriveScriptPath
	cur.SessionLLMPreset = updated.LLMPreset
	cur.SessionLLMHFRepo = updated.LLMHFRepo
	cur.SessionLLMModelAlias = updated.LLMModelAlias
	cur.SessionLLMModelFile = updated.LLMModelFile
	cur.SessionLLMContextSize = updated.LLMContextSize
	cur.SessionMatchedRuleID = ""
	cur.DeployRunning = false
	cur.DeployPreLaunch = false
	cur.DeployFailed = false
	cur.DeployError = ""
	cur.ServerHealthy = false
	resetModelConnection(&cur)
	cur.DisplayUIURL = ""
	cur.AutoOpenedEndpoint = ""
	cur.QueueRunning = 0
	cur.QueuePending = 0
	resetIdleState(&cur)
	cur.ActivitySignal = core.ActivitySignal{Kind: core.SignalUnknown}
	cur.SignalSource = core.SignalSourceNone
	s.Runtime[accountID] = cur
	switchedInFlight = buildInFlightRecordLocked(updated, cur, time.Now())
	s.mu.Unlock()
	if switchedInFlight != nil {
		s.upsertInFlight(*switchedInFlight)
	}
	s.notifyUI()

	if updated.DeployRecipe.IsVideoComfy() {
		s.launchVideoDeployFlow(updated)
	} else if updated.EnableLLMModule {
		s.launchLLMDeployFlow(updated)
	} else {
		s.ShowProblem("算力实例仍在计费", "画布与模型服务已关闭。不再使用时，请回到主页关机。")
	}
}

// ApplyDeployRecipe updates an account's one-click deploy preset and aligns ports/workload/idle defaults cleanly
// without mutating an already-running session's locked mode or idle timeout.
func (s *Service) ApplyDeployRecipe(accountID string, recipe core.DeployRecipe) {
	s.applyNextBootPresetOnly(accountID, recipe, "", false)
}

// DeployNow starts a machine (and deploys after allocation) if offline, or immediately pushes the built-in deploy script if online.
func (s *Service) DeployNow(accountID string) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	rt := s.StateFor(accountID)
	if !rt.Phase.IsRunning() {
		if !s.validateH3DeployEnv(acc) {
			return
		}
		s.StartAccountSession(accountID)
		return
	}
	if rt.HasPendingModeSwitch(acc) {
		target := acc
		if rt.SessionMatchedRuleID != "" && rt.SessionAllocatedOpt != "" {
			target, _ = core.ResolveProfileForAccelerator(acc, rt.SessionAllocatedOpt)
		}
		go s.redeploySwitchedMode(accountID, target.DeployRecipe, target.H3Variant, target.LLMPreset, target.AutoSyncCCSwitch, rt.ActiveEndpoint)
		return
	}
	eff := core.SessionEffectiveProfile(acc, rt)
	hwProbe := strings.TrimSpace(rt.GPUName)
	if hwProbe == "" {
		hwProbe = strings.TrimSpace(rt.ActiveHardware)
	}
	if blocked, reason := checkIncompatibleA100ForH3Original(eff, hwProbe, rt.VRAMTotalMB, rt.SessionAllocatedOpt); blocked {
		s.mutateAndNotify(func() {
			if cur, ok := s.Runtime[accountID]; ok {
				cur.DeployFailed = true
				cur.DeployError = reason
				s.Runtime[accountID] = cur
			}
		})
		s.ShowProblem("算力实例已开机，仍在计费", reason)
		return
	}
	if !s.validateH3DeployEnv(eff) {
		return
	}
	if eff.DeployRecipe.IsVideoComfy() {
		go s.launchVideoDeployFlow(eff)
	} else if eff.EnableLLMModule {
		go s.launchLLMDeployFlow(eff)
	} else {
		s.ShowToast("机器已在运行中")
	}
}

// RedeployWithUpdatedParams refreshes the running session's locked task parameters (GGUF quant,
// Custom H3 source, LLM preset/repo) and redeploys in place, or delegates to DeployNow when offline.
func (s *Service) RedeployWithUpdatedParams(accountID string) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	rt := s.StateFor(accountID)
	if !rt.Phase.IsRunning() {
		s.DeployNow(accountID)
		return
	}
	// The saved profile already contains the user's model file and context overrides.
	go s.redeploySwitchedMode(accountID, acc.DeployRecipe, acc.H3Variant, "", false, rt.ActiveEndpoint)
}

func (s *Service) bringMainWindowToFront() {
	s.mu.RLock()
	openFn := s.OnOpenMainWin
	onboarding := s.ShowingOnboarding
	s.mu.RUnlock()
	if openFn != nil && !onboarding {
		openFn(SectionHome, false)
	}
}

func driveAuthAccountLabel(acc core.AccountProfile) string {
	name := strings.TrimSpace(acc.DisplayName)
	email := strings.TrimSpace(acc.Email)
	switch {
	case name != "" && email != "":
		return fmt.Sprintf("%s（%s）", name, email)
	case email != "":
		return email
	case name != "":
		return name
	default:
		return "当前 Google 账号"
	}
}

func (s *Service) needsInteractiveDriveOnStart(acc core.AccountProfile) bool {
	if acc.DeployRecipe.IsVideoComfy() || acc.EnableLLMModule {
		return acc.UseGoogleDrive
	}
	return acc.WorkloadKind != core.WorkloadGeneral && strings.TrimSpace(acc.DriveScriptPath) != ""
}

func signalDriveAuth(ch chan bool, proceed bool) {
	if ch == nil {
		return
	}
	select {
	case ch <- proceed:
	default:
	}
}

func cancelHandleLocked(m map[string]deployWatchHandle, accountID string) {
	if h, ok := m[accountID]; ok {
		if h.cancel != nil {
			h.cancel()
		}
		delete(m, accountID)
	}
}

func (s *Service) clearHandleIfToken(m map[string]deployWatchHandle, accountID, token string) {
	s.mu.Lock()
	if h, ok := m[accountID]; ok && h.token == token {
		if h.cancel != nil {
			h.cancel()
		}
		delete(m, accountID)
	}
	s.mu.Unlock()
}

func (s *Service) isDrivePrepPromptForLocked(accountID string) bool {
	return s.actionPrompt != nil && s.actionPrompt.Kind == core.PromptDriveAuth && s.actionPrompt.AccountID == accountID && s.driveAuthResultCh == nil
}

func (s *Service) clearDriveAuthActionPromptLocked(accountID string) bool {
	if s.actionPrompt == nil || s.actionPrompt.Kind != core.PromptDriveAuth || s.actionPrompt.AccountID != accountID {
		return false
	}
	s.actionPrompt = nil
	ch := s.driveAuthResultCh
	s.driveAuthResultCh = nil
	signalDriveAuth(ch, false)
	return true
}

func (s *Service) clearDriveAuthPromptLocked(accountID string) {
	cancelHandleLocked(s.driveMountCancels, accountID)
	s.clearDriveAuthActionPromptLocked(accountID)
}

func (s *Service) driveAuthSecondaryLabel(acc core.AccountProfile, isRemount bool) string {
	if isRemount {
		return "暂不连接"
	}
	if acc.EnableLLMModule {
		return "跳过云盘，直接启动"
	}
	if !acc.DeployRecipe.IsVideoComfy() {
		return "跳过云盘"
	}
	return "改用临时盘"
}

const driveApprovalTimeout = 90 * time.Second

func driveApprovalNote(acc core.AccountProfile, isRemount bool) string {
	switch {
	case isRemount:
		return "重新连接不会转移已有成片。请先下载临时盘里的文件。"
	case acc.EnableLLMModule:
		if acc.QueuePersistentMode {
			return fmt.Sprintf("授权页打开后 %d 秒内未确认，将跳过 Drive 继续启动。", int(driveApprovalTimeout.Seconds()))
		}
		return "连接后可复用 Drive 里的模型。跳过也会继续启动。"
	case !acc.DeployRecipe.IsVideoComfy():
		return "连接后可读取 Drive 里的启动脚本。"
	case acc.QueuePersistentMode:
		return fmt.Sprintf("授权页打开后 %d 秒内未确认，将改用临时盘。关机前请下载成片。", int(driveApprovalTimeout.Seconds()))
	default:
		return "如改用临时盘，请先下载成片。关机会清空临时盘。"
	}
}

func (s *Service) buildDriveAuthPreparingPrompt(acc core.AccountProfile, startingMachine, isRemount bool) *core.UserActionPrompt {
	step1 := "第 1 步：正在获取授权链接，稍后自动打开浏览器…"
	if startingMachine {
		step1 = "第 1 步：开机后将自动打开浏览器授权页…"
	}
	msg := fmt.Sprintf(
		"账号：%s\n%s\n%s\n第 2 步：核对账号，点击「允许」。\n第 3 步：回到这里点击「我已允许」。",
		driveAuthAccountLabel(acc),
		driveApprovalNote(acc, isRemount),
		step1,
	)
	secondary := s.driveAuthSecondaryLabel(acc, isRemount)
	if isRemount {
		secondary = ""
	}
	return &core.UserActionPrompt{
		ID:             uuid.New().String(),
		Kind:           core.PromptDriveAuth,
		AccountID:      acc.ID,
		Title:          "即将打开浏览器授权 Google Drive",
		Message:        msg,
		SecondaryLabel: secondary,
		CancelLabel:    "收起",
	}
}

func (s *Service) presentDriveAuthPreparingPrompt(acc core.AccountProfile, startingMachine bool) {
	prompt := s.buildDriveAuthPreparingPrompt(acc, startingMachine, false)
	s.mu.Lock()
	if s.actionPrompt != nil && !s.isDrivePrepPromptForLocked(acc.ID) {
		s.mu.Unlock()
		return
	}
	s.actionPrompt = prompt
	s.mu.Unlock()
	s.bringMainWindowToFront()
	s.notifyUI()
}

func (s *Service) canOccupyDriveAuthPromptLocked(accountID string) bool {
	if s.actionPrompt == nil {
		return true
	}
	return s.actionPrompt.Kind == core.PromptDriveAuth && s.actionPrompt.AccountID == accountID
}

type driveMountDecision uint8

const (
	driveNotSkipped driveMountDecision = iota
	driveSkipped
	driveApprovalExpired
)

func (s *Service) runInteractiveDriveMountWithPrompt(
	parentCtx context.Context,
	acc core.AccountProfile,
	flowToken string,
	expectedEndpoint string,
	isRemount bool,
) (bool, string, driveMountDecision) {
	mountCtx, cancelMount := context.WithCancel(parentCtx)
	mountToken := uuid.New().String()
	prepPrompt := s.buildDriveAuthPreparingPrompt(acc, false, isRemount)
	var prevCancel context.CancelFunc
	shownPrep := false

	s.mu.Lock()
	if !isRemount && s.skipNextDriveMount[acc.ID] {
		delete(s.skipNextDriveMount, acc.ID)
		if s.isDrivePrepPromptForLocked(acc.ID) {
			s.actionPrompt = nil
		}
		s.mu.Unlock()
		cancelMount()
		s.notifyUI()
		return false, "", driveSkipped
	}
	if prev, ok := s.driveMountCancels[acc.ID]; ok && prev.cancel != nil {
		prevCancel = prev.cancel
	}
	s.driveMountCancels[acc.ID] = deployWatchHandle{token: mountToken, cancel: cancelMount}
	if s.actionPrompt == nil || s.isDrivePrepPromptForLocked(acc.ID) {
		s.actionPrompt = prepPrompt
		shownPrep = true
	}
	s.mu.Unlock()

	if prevCancel != nil {
		prevCancel()
	}
	if shownPrep {
		s.bringMainWindowToFront()
		s.notifyUI()
	}

	defer func() {
		cancelMount()
		cleared := false
		s.mu.Lock()
		if cur, ok := s.driveMountCancels[acc.ID]; ok && cur.token == mountToken {
			delete(s.driveMountCancels, acc.ID)
			cleared = s.clearDriveAuthActionPromptLocked(acc.ID)
		}
		s.mu.Unlock()
		if cleared {
			s.notifyUI()
		}
	}()

	title := "请在浏览器允许访问 Google Drive"
	secondaryLabel := s.driveAuthSecondaryLabel(acc, isRemount)
	if isRemount {
		title = "请重新授权 Google Drive"
	}

	// The engine runs the authorization callback separately. Both declining and
	// timing out answer false, but only the latter calls for a warning.
	decision := driveNotSkipped // guarded by s.mu
	mounted, reason := s.Engine.EnsureDriveMountedInteractive(mountCtx, acc, func(authURL string) bool {
		if strings.TrimSpace(authURL) == "" {
			return false
		}
		ch := make(chan bool, 1)
		var opener func(string)
		for {
			s.mu.Lock()
			if flowToken != "" && (!s.isDeployFlowOwnerLocked(acc.ID, flowToken, expectedEndpoint) || parentCtx.Err() != nil) {
				s.mu.Unlock()
				return false
			}
			curHandle, ownsMount := s.driveMountCancels[acc.ID]
			if !ownsMount || curHandle.token != mountToken || mountCtx.Err() != nil {
				s.mu.Unlock()
				return false
			}
			if !s.canOccupyDriveAuthPromptLocked(acc.ID) {
				s.mu.Unlock()
				select {
				case <-time.After(200 * time.Millisecond):
					continue
				case <-mountCtx.Done():
					return false
				case <-s.stopLoops:
					return false
				}
			}
			signalDriveAuth(s.driveAuthResultCh, false)
			s.driveAuthResultCh = ch
			msg := fmt.Sprintf(
				"账号：%s\n%s\n第 1 步：切到自动打开的浏览器。\n第 2 步：核对账号，点击「允许」。\n第 3 步：回到这里点击「我已允许」。",
				driveAuthAccountLabel(acc),
				driveApprovalNote(acc, isRemount),
			)
			s.actionPrompt = &core.UserActionPrompt{
				ID:             uuid.New().String(),
				Kind:           core.PromptDriveAuth,
				AccountID:      acc.ID,
				Title:          title,
				Message:        msg,
				URL:            authURL,
				PrimaryLabel:   "我已允许",
				SecondaryLabel: secondaryLabel,
			}
			opener = s.URLOpener
			s.mu.Unlock()
			break
		}

		s.bringMainWindowToFront()
		s.notifyUI()
		if opener != nil {
			opener(authURL)
		}
		s.SendNotification("请在浏览器允许访问 Google Drive", fmt.Sprintf("核对账号 %s 后点击「允许」，再回到 Colab Tools 点「我已允许」。", driveAuthAccountLabel(acc)), true)

		var timeoutCh <-chan time.Time
		if acc.QueuePersistentMode && !isRemount {
			autoSkip := time.NewTimer(driveApprovalTimeout)
			defer autoSkip.Stop()
			timeoutCh = autoSkip.C
		}
		select {
		case proceed := <-ch:
			if !proceed {
				s.mu.Lock()
				decision = driveSkipped
				s.mu.Unlock()
			}
			return proceed
		case <-timeoutCh:
			s.mu.Lock()
			decision = driveApprovalExpired
			s.mu.Unlock()
			return false
		case <-mountCtx.Done():
			return false
		case <-s.stopLoops:
			return false
		}
	})
	if mounted {
		return true, "", driveNotSkipped
	}
	s.mu.Lock()
	result := decision
	if s.skipNextDriveMount[acc.ID] {
		result = driveSkipped
		delete(s.skipNextDriveMount, acc.ID)
	}
	s.mu.Unlock()
	if result == driveApprovalExpired {
		reason = "授权超时，已跳过 Drive 继续启动。"
	}
	return false, reason, result
}

func (s *Service) cancelDeployFlowLocked(accountID string) {
	cancelHandleLocked(s.deployFlowCancels, accountID)
	s.clearDriveAuthPromptLocked(accountID)
}

func (s *Service) cancelDeployFlow(accountID string) {
	s.mutateAndNotify(func() {
		s.cancelDeployFlowLocked(accountID)
		if cur, ok := s.Runtime[accountID]; ok && cur.DeployPreLaunch {
			cur.DeployPreLaunch = false
			cur.DeployRunning = false
			cur.DeployStartingUntil = time.Time{}
			s.Runtime[accountID] = cur
		}
	})
}

func (s *Service) clearDeployFlowIfToken(accountID, token string) {
	s.clearHandleIfToken(s.deployFlowCancels, accountID, token)
}

func (s *Service) isDeployFlowOwnerLocked(accountID, token, expectedEndpoint string) bool {
	fh, ok := s.deployFlowCancels[accountID]
	if !ok || fh.token != token {
		return false
	}
	rt, exists := s.Runtime[accountID]
	if !exists || !rt.Phase.IsRunning() {
		return false
	}
	return rt.ActiveEndpoint == expectedEndpoint
}

func (s *Service) cancelDeployWatcher(accountID string) {
	s.cancelDeployFlow(accountID)
	s.mu.Lock()
	cancelHandleLocked(s.deployWatchCancels, accountID)
	s.mu.Unlock()
}

func (s *Service) clearDeployWatcherIfToken(accountID, token string) {
	s.clearHandleIfToken(s.deployWatchCancels, accountID, token)
}

func (s *Service) startDeployProgressWatcher(accountID string) {
	s.cancelDeployWatcher(accountID)
	watchToken := uuid.New().String()
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.deployWatchCancels[accountID] = deployWatchHandle{token: watchToken, cancel: cancel}
	s.mu.Unlock()

	go func() {
		defer s.clearDeployWatcherIfToken(accountID, watchToken)
		firstCheck := time.NewTimer(4 * time.Second)
		defer firstCheck.Stop()
		tk := time.NewTicker(12 * time.Second)
		defer tk.Stop()
		deadline := time.Now().Add(18 * time.Minute)
		pollOnce := func() bool {
			latestAcc, ok := s.accountByID(accountID)
			if !ok {
				return true
			}
			rt := s.StateFor(accountID)
			if !rt.Phase.IsRunning() || rt.ActiveEndpoint == "" {
				return true
			}
			s.fetchAndApplyTelemetry(latestAcc, rt.ActiveEndpoint)
			after := s.StateFor(accountID)
			return !after.DeployRunning && (after.ServerHealthy || after.DeployFailed)
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.stopLoops:
				return
			case <-firstCheck.C:
				if pollOnce() {
					return
				}
			case <-tk.C:
				if time.Now().After(deadline) {
					return
				}
				if pollOnce() {
					return
				}
			}
		}
	}()
}

type builtinDeploySpec struct {
	alreadyRunningToast string
	initUnit            string
	initDetail          string
	initSession         func(rt *core.AccountRuntimeState)
	mountStartToast     string
	onDriveMounted      func(rt *core.AccountRuntimeState, mounted bool, reason string) string
	beforePush          func(flowCtx context.Context, flowToken, expectedEndpoint string, mounted bool) bool
	script              string
	buildEnv            func() map[string]string
	readyUnit           string
	readyDetail         string
	readyToast          string
}

func (s *Service) launchBuiltinDeployFlow(acc core.AccountProfile, extraEnv map[string]string, spec builtinDeploySpec) {
	s.mu.Lock()
	cur := s.Runtime[acc.ID]
	if !cur.Phase.IsRunning() {
		s.mu.Unlock()
		return
	}
	if cur.DeployRunning {
		s.mu.Unlock()
		s.ShowToast(spec.alreadyRunningToast)
		return
	}
	expectedEndpoint := cur.ActiveEndpoint
	flowToken := uuid.New().String()
	flowCtx, cancelFlow := s.serviceContext()
	s.cancelDeployFlowLocked(acc.ID)
	s.deployFlowCancels[acc.ID] = deployWatchHandle{token: flowToken, cancel: cancelFlow}
	cur.DeployRunning = true
	cur.DeployPreLaunch = true
	cur.DeployFailed = false
	cur.DeployError = ""
	cur.DeployNotifiedFailEndpoint = ""
	if cur.LastError == "" {
		cur.LastErrorRaw = ""
	}
	cur.DeployStartingUntil = time.Now().Add(120 * time.Second)
	cur.WorkloadMetricLabel = "正在部署"
	cur.WorkloadMetricValue = "5%"
	cur.WorkloadMetricUnit = spec.initUnit
	initRatio := 0.05
	cur.WorkloadMetricRatio = &initRatio
	cur.WorkloadDetail = spec.initDetail
	cur.AutoOpenedEndpoint = ""
	cur.H3Workflow = core.H3WorkflowTarget{}
	cur.SessionLocked = true
	spec.initSession(&cur)
	if cur.SessionIdleTimeoutMin < 5 {
		cur.SessionIdleTimeoutMin = core.EffectiveIdleTimeoutMinutes(acc)
	}
	s.Runtime[acc.ID] = cur
	s.mu.Unlock()
	defer s.clearDeployFlowIfToken(acc.ID, flowToken)
	s.notifyUI()

	mounted := false
	if acc.UseGoogleDrive {
		if spec.mountStartToast != "" {
			s.ShowToast(spec.mountStartToast)
		}
		var reason string
		var decision driveMountDecision
		mounted, reason, decision = s.runInteractiveDriveMountWithPrompt(flowCtx, acc, flowToken, expectedEndpoint, false)
		s.mu.Lock()
		if !s.isDeployFlowOwnerLocked(acc.ID, flowToken, expectedEndpoint) || flowCtx.Err() != nil {
			s.mu.Unlock()
			return
		}
		var mountMessage string
		if st, ok := s.Runtime[acc.ID]; ok {
			st.DriveMountedKnown = true
			st.DriveActuallyMounted = mounted
			mountMessage = spec.onDriveMounted(&st, mounted, reason)
			s.Runtime[acc.ID] = st
		} else {
			var dummy core.AccountRuntimeState
			mountMessage = spec.onDriveMounted(&dummy, mounted, reason)
		}
		s.mu.Unlock()
		s.notifyUI()
		if mountMessage != "" && decision != driveSkipped {
			title := "未连接 Google Drive"
			if decision == driveApprovalExpired {
				title = "Google Drive 授权超时"
			}
			s.ShowProblem(title, mountMessage)
		}
	}

	if spec.beforePush != nil && spec.beforePush(flowCtx, flowToken, expectedEndpoint, mounted) {
		return
	}

	envVars := spec.buildEnv()
	maps.Copy(envVars, extraEnv)
	if err := s.Engine.StartBuiltinDeployScript(flowCtx, acc, spec.script, envVars); err != nil {
		s.handleDeployPushFailure(acc, flowToken, expectedEndpoint, flowCtx, err)
		return
	}

	s.mu.Lock()
	if !s.isDeployFlowOwnerLocked(acc.ID, flowToken, expectedEndpoint) {
		s.mu.Unlock()
		return
	}
	cur = s.Runtime[acc.ID]
	cur.DeployPreLaunch = false
	cur.DeployRunning = true
	cur.DeployFailed = false
	cur.DeployError = ""
	cur.DeployStartingUntil = time.Now().Add(20 * time.Second)
	cur.WorkloadMetricLabel = "正在部署"
	cur.WorkloadMetricValue = "10%"
	cur.WorkloadMetricUnit = spec.readyUnit
	ratio := 0.10
	cur.WorkloadMetricRatio = &ratio
	cur.WorkloadDetail = spec.readyDetail
	cur.AutoOpenedEndpoint = ""
	s.Runtime[acc.ID] = cur
	s.mu.Unlock()
	s.clearDeployFlowIfToken(acc.ID, flowToken)
	s.notifyUI()
	s.ShowToast(spec.readyToast)

	s.startDeployProgressWatcher(acc.ID)
}

func (s *Service) launchVideoDeployFlow(acc core.AccountProfile) {
	s.launchVideoDeployFlowWithEnv(acc, nil)
}

func (s *Service) launchVideoDeployFlowWithEnv(acc core.AccountProfile, extraEnv map[string]string) {
	envVars, err := core.BuildDeployEnv(acc)
	if err != nil {
		s.ShowProblem("自定义 H3 未能部署", "云端仍在计费。"+err.Error())
		return
	}
	initDetail := fmt.Sprintf("正在向云端发送 %s 部署脚本…", acc.H3Variant.DisplayName())
	if acc.UseGoogleDrive {
		initDetail = "正在检查并挂载 Google Drive…"
	}
	s.launchBuiltinDeployFlow(acc, extraEnv, builtinDeploySpec{
		alreadyRunningToast: "云端正在自动部署中，可点「查看日志」跟踪实时进度",
		initUnit:            "准备环境",
		initDetail:          initDetail,
		initSession: func(rt *core.AccountRuntimeState) {
			rt.SessionIsVideoComfy = true
			rt.SessionRecipe = acc.DeployRecipe
			rt.SessionH3Variant = acc.H3Variant
			rt.SessionWorkloadKind = core.WorkloadVideo
			rt.SessionEnableLLM = false
		},
		mountStartToast: "正在挂载 Google Drive（复用模型并自动存成片）…",
		onDriveMounted: func(st *core.AccountRuntimeState, mounted bool, reason string) string {
			if !mounted {
				st.EffectiveOutputDir = "/content/output"
				st.WorkloadDetail = "未连接 Drive，成片只存临时盘。请在关机前下载。"
				return "本次成片只存临时盘。请在关机前下载，关机后临时盘会清空。"
			}
			st.WatchdogDeferredForTempOutputs = false
			if acc.DriveOutputDir != "" {
				st.EffectiveOutputDir = acc.DriveOutputDir
			}
			return ""
		},
		beforePush: func(flowCtx context.Context, flowToken, expectedEndpoint string, _ bool) bool {
			s.mu.Lock()
			if !s.isDeployFlowOwnerLocked(acc.ID, flowToken, expectedEndpoint) || flowCtx.Err() != nil {
				s.mu.Unlock()
				return true
			}
			if st, ok := s.Runtime[acc.ID]; ok {
				st.WorkloadMetricValue = "8%"
				st.WorkloadMetricUnit = "推送脚本"
				r8 := 0.08
				st.WorkloadMetricRatio = &r8
				st.WorkloadDetail = fmt.Sprintf("正在向云端推送 %s 自动安装脚本…", recipeLabelForSession(acc, false))
				s.Runtime[acc.ID] = st
			}
			s.mu.Unlock()
			s.notifyUI()
			return false
		},
		script:      templates.ComfyUIDeployScript,
		buildEnv:    func() map[string]string { return envVars },
		readyUnit:   "准备中",
		readyDetail: fmt.Sprintf("已启动云端部署 %s，正在安装环境…", recipeLabelForSession(acc, false)),
		readyToast:  "已把部署脚本送到云端，可直接在主屏看到实时进度或点「查看日志」",
	})
}

// launchLLMDeployFlow starts an OpenAI/Anthropic-compatible llama.cpp proxy:
// prefers a user's custom Drive script when present, otherwise pushes the built-in generic LLMProxyScript.
func (s *Service) launchLLMDeployFlow(acc core.AccountProfile) {
	s.launchLLMDeployFlowWithEnv(acc, nil)
}

func (s *Service) launchLLMDeployFlowWithEnv(acc core.AccountProfile, extraEnv map[string]string) {
	s.launchBuiltinDeployFlow(acc, extraEnv, builtinDeploySpec{
		alreadyRunningToast: "大模型服务正在部署中，可点「查看日志」跟踪实时进度",
		initUnit:            "大模型代理",
		initDetail:          "正在准备云端大模型代理环境…",
		initSession: func(rt *core.AccountRuntimeState) {
			resetModelConnection(rt)
			rt.ServerHealthy = false
			rt.SessionIsVideoComfy = false
			rt.SessionRecipe = core.RecipeLLMProxy
			rt.SessionWorkloadKind = core.WorkloadLLM
			rt.SessionEnableLLM = true
		},
		onDriveMounted: func(_ *core.AccountRuntimeState, mounted bool, reason string) string {
			if !mounted {
				return reason
			}
			return ""
		},
		beforePush: func(flowCtx context.Context, flowToken, expectedEndpoint string, mounted bool) bool {
			// An older Drive script can silently ignore the pinned Qwen4 weights and adapter.
			if acc.LLMPreset == core.LLMPresetQwen4Uncensored {
				return false
			}
			customScript := strings.TrimSpace(acc.DriveScriptPath)
			if !mounted || customScript == "" || !s.Engine.RemoteFileExists(flowCtx, acc, customScript) {
				return false
			}
			ok, _, errMsg := s.Engine.RunDriveStartScriptWithEnv(flowCtx, acc, extraEnv)
			s.mu.Lock()
			if !s.isDeployFlowOwnerLocked(acc.ID, flowToken, expectedEndpoint) {
				s.mu.Unlock()
				return true
			}
			if st, exists := s.Runtime[acc.ID]; exists {
				st.DeployPreLaunch = false
				st.DeployRunning = false
				st.DeployStartingUntil = time.Time{}
				if !ok {
					st.DeployFailed = true
					st.DeployError = errMsg
				}
				s.Runtime[acc.ID] = st
			}
			s.mu.Unlock()
			s.clearDeployFlowIfToken(acc.ID, flowToken)
			if ok {
				_ = s.refreshAccount(acc.ID, true)
			} else if errMsg != "" {
				s.ShowProblemWithDetail("启动脚本未能运行", "算力实例已开机，仍在计费。请检查脚本和 Drive 连接，不再使用时请关机。", errMsg)
			}
			s.notifyUI()
			return true
		},
		script:      templates.LLMProxyScript,
		buildEnv:    func() map[string]string { return core.BuildLLMDeployEnv(acc) },
		readyUnit:   "拉取引擎",
		readyDetail: "已推送内置大模型代理脚本，就绪后自动同步客户端…",
		readyToast:  "已启动内置大模型代理部署，可查看主屏进度或日志",
	})
}

func (s *Service) handleDeployPushFailure(acc core.AccountProfile, flowToken, expectedEndpoint string, flowCtx context.Context, err error) {
	s.mu.Lock()
	stillValid := s.isDeployFlowOwnerLocked(acc.ID, flowToken, expectedEndpoint) && flowCtx.Err() == nil
	if !stillValid {
		// Lost ownership to a newer deploy flow or cancelled externally: never clobber the newer flow's state.
		s.mu.Unlock()
		return
	}
	errMsg := "未能启动部署，实例仍在计费。请重新部署或关机。"
	st := s.Runtime[acc.ID]
	st.DeployPreLaunch = false
	st.DeployRunning = false
	st.DeployFailed = true
	st.DeployError = errMsg
	st.LastErrorRaw = colab.SanitizeCLIErrorOutput(err.Error())
	st.DeployStartingUntil = time.Time{}
	st.WorkloadMetricLabel = "部署中断"
	st.WorkloadMetricValue = "失败"
	st.WorkloadMetricUnit = "未启动"
	zero := 0.0
	st.WorkloadMetricRatio = &zero
	st.WorkloadDetail = errMsg
	s.Runtime[acc.ID] = st
	s.mu.Unlock()
	s.notifyUI()
	s.SendNotification("部署未启动", acc.DisplayName+" "+errMsg, true)
}

func (s *Service) RemountDriveNow(accountID string) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	rt := s.StateFor(accountID)
	if !rt.Phase.IsRunning() {
		s.ShowProblem("无法重新连接 Drive", "算力实例尚未运行，请先回到主页开机。")
		return
	}
	expectedEndpoint := rt.ActiveEndpoint
	s.ShowToast("正在重新挂载 Google Drive…")
	svcCtx, cancelSvcCtx := s.serviceContext()
	defer cancelSvcCtx()
	mounted, reason, decision := s.runInteractiveDriveMountWithPrompt(svcCtx, acc, "", "", true)
	s.mu.Lock()
	hasTempVideos := false
	if cur, exists := s.Runtime[accountID]; exists && cur.ActiveEndpoint == expectedEndpoint {
		cur.DriveMountedKnown = true
		cur.DriveActuallyMounted = mounted
		hasTempVideos = cur.TempOutputVideos > 0 || (!cur.TempOutputScanKnown && cur.RenderedVideoCount > 0)
		s.Runtime[accountID] = cur
	}
	s.mu.Unlock()
	s.notifyUI()
	if decision == driveSkipped {
		s.ShowToast("本次暂不连接 Drive。")
	} else if mounted {
		if hasTempVideos {
			s.ShowProblem("已有成片仍在临时盘", "已连接 Drive。请先下载这些成片，再重新部署以更改保存位置。")
		} else {
			s.ShowToast("Google Drive 已挂载；如需让运行中的 ComfyUI 切换输出目录到 Drive，请点击「重新部署」")
		}
	} else {
		if reason == "" {
			reason = "Google Drive 暂未完成挂载，当前仍使用云端临时盘"
		}
		s.ShowProblem("未能重新连接 Drive", reason)
	}
}

func (s *Service) RefreshDeployLog(accountID string) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	rt := s.StateFor(accountID)
	if !rt.Phase.IsRunning() {
		s.mutateAndNotify(func() {
			cur := s.Runtime[accountID]
			cur.DeployLogLoading = false
			cur.DeployLogTail = "当前机器未运行。开机并部署后可在这里实时查看云端安装进度与日志。"
			s.Runtime[accountID] = cur
		})
		return
	}
	s.mu.Lock()
	cur := s.Runtime[accountID]
	if cur.DeployLogLoading {
		s.mu.Unlock()
		return
	}
	cur.DeployLogLoading = true
	s.Runtime[accountID] = cur
	s.mu.Unlock()
	s.notifyUI()

	go func() {
		text, err := s.Engine.FetchDeployLogTail(context.Background(), acc, 80)
		s.mutateAndNotify(func() {
			st := s.Runtime[accountID]
			st.DeployLogLoading = false
			if err != nil {
				st.DeployLogTail = "拉取云端日志失败：" + err.Error()
			} else {
				st.DeployLogTail = text
			}
			s.Runtime[accountID] = st
		})
	}()
}

func (s *Service) RefreshAccountTelemetryNow(accountID string) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	rt := s.StateFor(accountID)
	if !rt.Phase.IsRunning() || rt.ActiveEndpoint == "" {
		go s.RefreshAllAccounts(true, false)
		return
	}
	go func() {
		s.fetchAndApplyTelemetry(acc, rt.ActiveEndpoint)
		s.ShowToast("已刷新云端实时状态")
	}()
}
