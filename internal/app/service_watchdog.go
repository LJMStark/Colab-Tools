package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/colab"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/google/uuid"
)

// History / Single-Store Crash Recovery, Telemetry, Stop Verification, Watchdog & Action Prompts

func (s *Service) recordHistory(rec core.HistoryRecord) {
	if s.History != nil {
		if err := s.History.AddRecord(rec); err != nil {
			s.ShowProblemWithDetail("账单记录未保存", "本机记录可能不完整。请检查可用空间，并到 Colab 网页核对实际用量。", err.Error())
		}
	}
}

func normalizeSessionHardware(hw, gpu string, fallbackGPU bool) string {
	if n := core.NormalizeHardwareKey(hw); n != "" {
		return n
	}
	if n := core.NormalizeHardwareKey(gpu); n != "" {
		return n
	}
	if s := strings.TrimSpace(hw); s != "" || !fallbackGPU {
		return s
	}
	return strings.TrimSpace(gpu)
}

func accrueEstimatedCU(curCU, measuredRate float64, hw string, lastSample, now time.Time) float64 {
	if lastSample.IsZero() || !now.After(lastSample) {
		return curCU
	}
	rate := measuredRate
	if rate <= 0 {
		rate = core.EstimatedHourlyCU(hw)
	}
	return curCU + rate*now.Sub(lastSample).Seconds()/3600.0
}

func mergeSessionUsageStats(rt *core.AccountRuntimeState, usage *colab.UsageSnapshot) {
	if usage == nil {
		return
	}
	if usage.ActiveAssignments > rt.SessionMaxAssignments {
		rt.SessionMaxAssignments = usage.ActiveAssignments
	}
	if usage.ActiveAssignments <= 1 && usage.RatePerHour > 0 {
		rt.SessionMeasuredSingleRate = usage.RatePerHour
	}
}

func clampSessionDuration(startedAt, endedAt time.Time, minUptime int) int {
	return max(0, max(minUptime, int(endedAt.Sub(startedAt).Seconds())))
}

func isEndpointStale(rt core.AccountRuntimeState, expectedEndpoint string) bool {
	return !rt.Phase.IsRunning() || (expectedEndpoint != "" && rt.ActiveEndpoint != "" && rt.ActiveEndpoint != expectedEndpoint)
}

func resetIdleState(rt *core.AccountRuntimeState) {
	rt.IdleSeconds = 0
	rt.WarnedForCurrentIdle = false
	rt.WatchdogDeferredForTempOutputs = false
	rt.TempGuardGraceUntil = time.Time{}
}

func resetModelConnection(rt *core.AccountRuntimeState) {
	rt.PublicURL, rt.LLMURLBoundEndpoint, rt.LLMKeyURL = "", "", ""
	rt.CCSwitchSynced, rt.OpenCodeSynced, rt.CodexSynced = false, false, false
	rt.ModelAlias, rt.ModelFile, rt.ContextLimit, rt.KVQuant = "", "", 0, ""
	rt.AutoOpenedEndpoint = ""
}

// Locked Session* profile fields remain directly written in applyServerSnapshotLocked for AST parity checks.
func resetEndpointTelemetryAndDeploy(rt *core.AccountRuntimeState) {
	rt.GPUName = ""
	rt.VRAMUsedMB = 0
	rt.VRAMTotalMB = 0
	rt.RAMUsedMB = 0
	rt.RAMTotalMB = 0
	rt.GPUUtilPercent = 0
	resetModelConnection(rt)
	rt.DisplayUIURL = ""
	rt.ServerHealthy = false
	rt.DeployRunning = false
	rt.DeployPreLaunch = false
	rt.DeployFailed = false
	rt.DeployError = ""
	rt.DeployStartingUntil = time.Time{}
	rt.DeployNotifiedFailEndpoint = ""
	rt.DeployLogTail = ""
	rt.DeployLogLoading = false
	rt.RenderedVideoCount = 0
	rt.SessionNewVideoCount = 0
	rt.SessionOutputs = nil
	rt.H3Workflow = core.H3WorkflowTarget{}
	rt.VideoResult = nil
	rt.DownloadingOutput = false
	rt.AutoOpenedEndpoint = ""
	rt.DriveMountedKnown = false
	rt.DriveActuallyMounted = false
	rt.EffectiveOutputDir = ""
	rt.TempOutputVideos = 0
	rt.TempOutputScanKnown = false
}

func buildWatchdogInput(acc core.AccountProfile, rt core.AccountRuntimeState, now time.Time) core.WatchdogInput {
	return core.WatchdogInput{
		IsRunning:             rt.Phase.IsRunning(),
		EnableLLMModule:       rt.EffectiveSessionEnableLLM(acc),
		ActivitySignal:        rt.ActivitySignal,
		AutoShutdownEnabled:   acc.AutoShutdownEnabled,
		IdleSeconds:           rt.IdleSeconds,
		TimeoutMinutes:        rt.EffectiveSessionIdleTimeout(acc),
		WarnBeforeMinutes:     acc.WarnBeforeMinutes,
		AlreadyWarned:         rt.WarnedForCurrentIdle,
		Now:                   now,
		AllowHardwareFallback: true,
	}
}

func (s *Service) upsertInFlight(rec core.HistoryRecord) {
	if s.History != nil {
		_ = s.History.UpsertInFlight(rec)
	}
}

func (s *Service) flushInFlightSessions() error {
	if s.History == nil {
		return nil
	}
	now := time.Now()
	s.mu.RLock()
	var recs []core.HistoryRecord
	for _, acc := range s.Settings.Accounts {
		rt := s.Runtime[acc.ID]
		if rec := buildInFlightRecordLocked(acc, rt, now); rec != nil {
			recs = append(recs, *rec)
		}
	}
	s.mu.RUnlock()
	var firstErr error
	for _, rec := range recs {
		if err := s.History.UpsertInFlight(rec); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func mapShutdownReason(reason string) core.ShutdownReason {
	switch strings.TrimSpace(reason) {
	case "空闲自动关机", "临时盘宽限到期自动关机":
		return core.ShutdownAutoIdle
	case "全部关机止损":
		return core.ShutdownBatchStop
	default:
		return core.ShutdownManual
	}
}

func recipeLabelForSession(acc core.AccountProfile, downgraded bool) string {
	if acc.DeployRecipe == core.RecipeH3Video {
		if downgraded {
			return core.H3VariantFlashGGUF.DisplayName() + "（自动降级）"
		}
		return acc.H3Variant.DisplayName()
	}
	if acc.DeployRecipe == core.RecipeLLMProxy || acc.EnableLLMModule {
		if spec, ok := core.LookupLLMPreset(acc.LLMPreset); ok {
			return spec.Label
		}
	}
	return acc.DeployRecipe.DisplayName()
}

func deterministicSessionRecordID(accountID, endpoint string, startedAt time.Time) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d", accountID, endpoint, startedAt.UTC().Unix())))
	return "sess-" + hex.EncodeToString(sum[:8])
}

func computeSessionBilling(
	tier core.SubscriptionTier,
	hw string,
	durSec int,
	estCU float64,
	measuredRate float64,
	startBalance float64,
	startBalanceValid bool,
	adopted bool,
	maxAssignments int,
	allowMeasured bool,
	usage *colab.UsageSnapshot,
) (core.BillingBasis, float64) {
	// Never zero out billing purely from an optional Free note when measured CU burn actually occurred.
	hasMeasuredDelta := allowMeasured && usage != nil && maxAssignments <= 1 && !adopted && startBalanceValid && (startBalance-usage.Balance) > 0.01
	if tier == core.TierFree && measuredRate <= 0 && estCU <= 0 && !hasMeasuredDelta {
		return core.BillingFree, 0
	}
	est := estCU
	if est <= 0 && durSec > 0 {
		rate := measuredRate
		if rate <= 0 {
			rate = core.EstimatedHourlyCU(hw)
		}
		est = rate * float64(durSec) / 3600.0
	}
	if allowMeasured && usage != nil && maxAssignments <= 1 && !adopted && startBalanceValid {
		delta := startBalance - usage.Balance
		if delta > 0 && (est <= 0.05 || (delta >= est*0.3 && delta <= est*2.5)) {
			return core.BillingMeasured, delta
		}
	}
	return core.BillingEstimated, est
}

func buildInFlightRecordLocked(acc core.AccountProfile, rt core.AccountRuntimeState, now time.Time) *core.HistoryRecord {
	if rt.ActiveEndpoint == "" || (!rt.Phase.IsRunning() && rt.Phase.Kind != core.PhaseStopping) {
		return nil
	}
	hw := normalizeSessionHardware(rt.ActiveHardware, rt.GPUName, false)
	startedAt := rt.SessionStartedAt
	if startedAt.IsZero() {
		startedAt = now.Add(-time.Duration(max(0, rt.SessionUptimeSec)) * time.Second)
	}
	estCU := accrueEstimatedCU(rt.SessionEstimatedCU, rt.SessionMeasuredSingleRate, hw, rt.SessionLastSampleAt, now)
	sampleAt := now
	effAcc := core.SessionEffectiveProfile(acc, rt)
	var gracePtr *time.Time
	if rt.WatchdogDeferredForTempOutputs && !rt.TempGuardGraceUntil.IsZero() {
		g := rt.TempGuardGraceUntil
		gracePtr = &g
	}
	return &core.HistoryRecord{
		ID:                       deterministicSessionRecordID(acc.ID, rt.ActiveEndpoint, startedAt),
		Kind:                     core.HistoryKindSession,
		InFlight:                 true,
		AccountID:                acc.ID,
		AccountName:              acc.DisplayName,
		AccountColor:             acc.ColorTag,
		SessionName:              acc.SessionName,
		Endpoint:                 rt.ActiveEndpoint,
		StartedAt:                startedAt,
		Hardware:                 hw,
		HighMem:                  core.EffectiveUseHighMem(effAcc) && !rt.SessionUsedStandardRAM,
		RecipeLabel:              recipeLabelForSession(effAcc, rt.SessionModelDowngraded),
		ConsumedCU:               estCU,
		FallbackUsed:             rt.SessionFallbackUsed,
		ModelDowngraded:          rt.SessionModelDowngraded,
		VideoResult:              videoResultSnapshot(acc, rt),
		StartBalance:             rt.SessionStartBalance,
		StartBalanceValid:        rt.SessionStartBalanceValid,
		Adopted:                  rt.SessionAdopted,
		MaxAssignments:           rt.SessionMaxAssignments,
		MeasuredSingleRate:       rt.SessionMeasuredSingleRate,
		LastSampleAt:             &sampleAt,
		LastUptimeSec:            rt.SessionUptimeSec,
		UsedStandardRAM:          rt.SessionUsedStandardRAM,
		SessionRecipe:            effAcc.DeployRecipe,
		SessionH3Variant:         effAcc.H3Variant,
		SessionH3GGUFQuant:       effAcc.H3GGUFQuant,
		SessionH3CustomHFRepo:    effAcc.H3CustomHFRepo,
		SessionH3CustomHFFiles:   effAcc.H3CustomHFFiles,
		SessionH3DriveOnly:       effAcc.H3DriveOnly,
		SessionProfileComplete:   rt.SessionProfileComplete,
		SessionWorkloadKind:      effAcc.WorkloadKind,
		SessionEnableLLM:         effAcc.EnableLLMModule,
		SessionIdleTimeoutMin:    rt.EffectiveSessionIdleTimeout(acc),
		SessionRemoteServicePort: effAcc.RemoteServicePort,
		SessionDriveScriptPath:   effAcc.DriveScriptPath,
		SessionLLMPreset:         effAcc.LLMPreset,
		SessionLLMHFRepo:         effAcc.LLMHFRepo,
		SessionLLMModelAlias:     effAcc.LLMModelAlias,
		SessionLLMModelFile:      effAcc.LLMModelFile,
		SessionLLMContextSize:    effAcc.LLMContextSize,
		SessionMatchedRuleID:     rt.SessionMatchedRuleID,
		SessionAllocatedOpt:      rt.SessionAllocatedOpt,
		TempGuardGraceUntil:      gracePtr,
	}
}

func buildClosedSessionRecordLocked(
	acc core.AccountProfile,
	rt *core.AccountRuntimeState,
	prevEndpoint string,
	prevHardware string,
	prevGPUName string,
	prevUptime int,
	usage *colab.UsageSnapshot,
	reason core.ShutdownReason,
	now time.Time,
) core.HistoryRecord {
	hw := normalizeSessionHardware(prevHardware, prevGPUName, true)
	rt.SessionEstimatedCU = accrueEstimatedCU(rt.SessionEstimatedCU, rt.SessionMeasuredSingleRate, hw, rt.SessionLastSampleAt, now)

	startedAt := rt.SessionStartedAt
	if startedAt.IsZero() {
		startedAt = now.Add(-time.Duration(max(0, prevUptime)) * time.Second)
	}
	durSec := clampSessionDuration(startedAt, now, prevUptime)

	if reason == "" {
		if durSec >= acc.MaxSessionHours()*3600-300 {
			reason = core.ShutdownCapReached
		} else {
			reason = core.ShutdownExternalOrLost
		}
	}

	effAcc := core.SessionEffectiveProfile(acc, *rt)
	billingTier := effAcc.Tier
	if !effAcc.IsFreeOnly() && billingTier == core.TierFree {
		billingTier = core.TierAIPro
	}
	basis, consumed := computeSessionBilling(
		billingTier, hw, durSec,
		rt.SessionEstimatedCU, rt.SessionMeasuredSingleRate,
		rt.SessionStartBalance, rt.SessionStartBalanceValid,
		rt.SessionAdopted, rt.SessionMaxAssignments,
		true, usage,
	)

	endedAt := now
	rec := core.HistoryRecord{
		ID:              deterministicSessionRecordID(acc.ID, prevEndpoint, startedAt),
		Kind:            core.HistoryKindSession,
		AccountID:       acc.ID,
		AccountName:     acc.DisplayName,
		AccountColor:    acc.ColorTag,
		SessionName:     acc.SessionName,
		Endpoint:        prevEndpoint,
		StartedAt:       startedAt,
		EndedAt:         &endedAt,
		DurationSec:     durSec,
		Hardware:        hw,
		HighMem:         core.EffectiveUseHighMem(effAcc) && !rt.SessionUsedStandardRAM,
		RecipeLabel:     recipeLabelForSession(effAcc, rt.SessionModelDowngraded),
		ConsumedCU:      consumed,
		BillingBasis:    basis,
		ShutdownReason:  reason,
		FallbackUsed:    rt.SessionFallbackUsed,
		ModelDowngraded: rt.SessionModelDowngraded,
		VideoResult:     videoResultSnapshot(acc, *rt),
	}

	rt.SessionStartedAt = time.Time{}
	rt.SessionStartBalance = 0
	rt.SessionStartBalanceValid = false
	rt.SessionAdopted = false
	rt.SessionMaxAssignments = 0
	rt.SessionMeasuredSingleRate = 0
	rt.SessionEstimatedCU = 0
	rt.SessionLastSampleAt = time.Time{}
	rt.SessionFallbackUsed = false
	rt.SessionModelDowngraded = false
	rt.SessionUsedStandardRAM = false
	return rec
}

func buildClosedRecordFromInFlight(
	entry core.HistoryRecord,
	acc core.AccountProfile,
	usage *colab.UsageSnapshot,
	now time.Time,
) core.HistoryRecord {
	var endedAt time.Time
	if entry.LastSampleAt != nil {
		endedAt = *entry.LastSampleAt
	}
	if endedAt.IsZero() || endedAt.Before(entry.StartedAt) {
		endedAt = now
	}
	startedAt := entry.StartedAt
	if startedAt.IsZero() {
		startedAt = endedAt.Add(-time.Duration(max(0, entry.LastUptimeSec)) * time.Second)
	}
	durSec := clampSessionDuration(startedAt, endedAt, entry.LastUptimeSec)
	basis, consumed := computeSessionBilling(
		acc.Tier, entry.Hardware, durSec,
		entry.ConsumedCU, entry.MeasuredSingleRate,
		entry.StartBalance, entry.StartBalanceValid,
		entry.Adopted, entry.MaxAssignments,
		false, usage,
	)
	reason := core.ShutdownExternalOrLost
	if durSec >= acc.Tier.MaxSessionHours()*3600-300 {
		reason = core.ShutdownCapReached
	}
	id := entry.ID
	if id == "" {
		id = deterministicSessionRecordID(acc.ID, entry.Endpoint, startedAt)
	}
	return core.HistoryRecord{
		ID:              id,
		Kind:            core.HistoryKindSession,
		AccountID:       acc.ID,
		AccountName:     acc.DisplayName,
		AccountColor:    acc.ColorTag,
		SessionName:     entry.SessionName,
		Endpoint:        entry.Endpoint,
		StartedAt:       startedAt,
		EndedAt:         &endedAt,
		DurationSec:     durSec,
		Hardware:        entry.Hardware,
		HighMem:         entry.HighMem,
		RecipeLabel:     entry.RecipeLabel,
		ConsumedCU:      consumed,
		BillingBasis:    basis,
		ShutdownReason:  reason,
		FallbackUsed:    entry.FallbackUsed,
		ModelDowngraded: entry.ModelDowngraded,
		VideoResult:     entry.VideoResult.Clone(),
		Detail:          "重启后由运行记录自动补记",
	}
}

func (s *Service) applyServerSnapshotLocked(
	accountID string,
	acc core.AccountProfile,
	usage *colab.UsageSnapshot,
	sessions []core.ColabSessionItem,
	inFlight *core.HistoryRecord,
	now time.Time,
	settleBusy bool,
	shutdownHint core.ShutdownReason,
) (primaryEndpoint string, isRunning bool, closedRec *core.HistoryRecord, nextInFlight *core.HistoryRecord) {
	rt := s.ensureRuntimeLocked(accountID)
	if rt.Phase.Kind == core.PhaseStopping && !settleBusy {
		return rt.ActiveEndpoint, false, nil, nil
	}

	prevEndpoint := rt.ActiveEndpoint
	prevHardware := rt.ActiveHardware
	prevGPUName := rt.GPUName
	prevBalance := rt.CUBalance
	prevBalanceValid := rt.LastUsageFetchAt != nil
	prevUptime := rt.SessionUptimeSec

	if !rt.PendingProvisionCheck {
		clearLastError(&rt)
	}
	if usage != nil {
		rt.CUBalance = usage.Balance
		rt.CURatePerHour = usage.RatePerHour
		rt.ActiveAssignments = usage.ActiveAssignments
	}
	rt.Sessions = sessions
	tsNow := now
	rt.LastUsageFetchAt = &tsNow
	tsSess := now
	rt.LastSessionFetchAt = &tsSess

	var primary *core.ColabSessionItem
	for i := range sessions {
		if !sessions[i].IsOrphan && sessions[i].Name == acc.SessionName {
			primary = &sessions[i]
			break
		}
	}

	if primary != nil {
		if prevEndpoint == primary.Endpoint {
			if usage != nil {
				mergeSessionUsageStats(&rt, usage)
				rt.SessionEstimatedCU = accrueEstimatedCU(rt.SessionEstimatedCU, rt.SessionMeasuredSingleRate, primary.Hardware, rt.SessionLastSampleAt, now)
				rt.SessionLastSampleAt = now
			}
		} else {
			if prevEndpoint != "" {
				prevStillAlive := false
				for i := range sessions {
					if sessions[i].Endpoint == prevEndpoint {
						prevStillAlive = true
						break
					}
				}
				if !prevStillAlive {
					rec := buildClosedSessionRecordLocked(acc, &rt, prevEndpoint, prevHardware, prevGPUName, prevUptime, usage, core.ShutdownExternalOrLost, now)
					closedRec = &rec
				}
			}
			if inFlight != nil && inFlight.Endpoint == primary.Endpoint {
				// Seamlessly resume billing & uptime after app restart/crash from HistoryStore InFlight record
				rt.SessionStartedAt = inFlight.StartedAt
				if rt.SessionStartedAt.IsZero() {
					rt.SessionStartedAt = now.Add(-time.Duration(max(0, inFlight.LastUptimeSec)) * time.Second)
				}
				rt.SessionUptimeSec = max(inFlight.LastUptimeSec, int(now.Sub(rt.SessionStartedAt).Seconds()))
				rt.IdleSeconds = 0
				rt.WarnedForCurrentIdle = false
				rt.SessionStartBalance = inFlight.StartBalance
				rt.SessionStartBalanceValid = inFlight.StartBalanceValid
				rt.SessionAdopted = inFlight.Adopted
				rt.SessionMaxAssignments = inFlight.MaxAssignments
				rt.SessionMeasuredSingleRate = inFlight.MeasuredSingleRate
				rt.SessionEstimatedCU = inFlight.ConsumedCU
				rt.SessionFallbackUsed = inFlight.FallbackUsed
				rt.SessionModelDowngraded = inFlight.ModelDowngraded
				rt.SessionUsedStandardRAM = inFlight.UsedStandardRAM
				if inFlight.LastSampleAt != nil {
					rt.SessionEstimatedCU = accrueEstimatedCU(rt.SessionEstimatedCU, rt.SessionMeasuredSingleRate, primary.Hardware, *inFlight.LastSampleAt, now)
				}
				rt.SessionLastSampleAt = now
				mergeSessionUsageStats(&rt, usage)
			} else {
				if inFlight != nil && closedRec == nil {
					rec := buildClosedRecordFromInFlight(*inFlight, acc, usage, now)
					closedRec = &rec
				}
				isFreshAlloc := rt.Phase.Kind == core.PhaseStarting || rt.Phase.Kind == core.PhaseQueuing
				rt.SessionUptimeSec = 0
				rt.IdleSeconds = 0
				rt.WarnedForCurrentIdle = false
				rt.SessionStartedAt = now
				rt.SessionLastSampleAt = now
				rt.SessionEstimatedCU = 0
				rt.SessionAdopted = !isFreshAlloc
				rt.SessionFallbackUsed = false
				rt.SessionModelDowngraded = false
				rt.SessionUsedStandardRAM = false
				if isFreshAlloc && prevBalanceValid {
					rt.SessionStartBalance = prevBalance
					rt.SessionStartBalanceValid = true
				} else {
					rt.SessionStartBalance = 0
					rt.SessionStartBalanceValid = false
				}
				rt.SessionMaxAssignments = 0
				rt.SessionMeasuredSingleRate = 0
				mergeSessionUsageStats(&rt, usage)
			}

			s.cancelDeployFlowLocked(accountID)
			s.clearStaleEndpointPromptsLocked(accountID, primary.Endpoint)
			// Clear prior endpoint hardware telemetry so a newly assigned GPU never inherits an old 80GB VRAM reading
			resetEndpointTelemetryAndDeploy(&rt)
			rt.SessionLocked = true
			if inFlight != nil && inFlight.Endpoint == primary.Endpoint {
				rt.VideoResult = inFlight.VideoResult.Clone()
			}
			if inFlight != nil && inFlight.Endpoint == primary.Endpoint && inFlight.SessionRecipe != "" {
				rt.SessionRecipe = inFlight.SessionRecipe
				rt.SessionH3Variant = inFlight.SessionH3Variant
				rt.SessionH3GGUFQuant = inFlight.SessionH3GGUFQuant
				rt.SessionH3CustomHFRepo = inFlight.SessionH3CustomHFRepo
				rt.SessionH3CustomHFFiles = inFlight.SessionH3CustomHFFiles
				rt.SessionH3DriveOnly = inFlight.SessionH3DriveOnly
				rt.SessionProfileComplete = inFlight.SessionProfileComplete
				rt.SessionWorkloadKind = inFlight.SessionWorkloadKind
				rt.SessionEnableLLM = inFlight.SessionEnableLLM
				rt.SessionIdleTimeoutMin = inFlight.SessionIdleTimeoutMin
				if rt.SessionIdleTimeoutMin < 5 {
					rt.SessionIdleTimeoutMin = core.EffectiveIdleTimeoutMinutes(acc)
				}
				rt.SessionRemoteServicePort = inFlight.SessionRemoteServicePort
				rt.SessionDriveScriptPath = inFlight.SessionDriveScriptPath
				rt.SessionLLMPreset = inFlight.SessionLLMPreset
				rt.SessionLLMHFRepo = inFlight.SessionLLMHFRepo
				rt.SessionLLMModelAlias = inFlight.SessionLLMModelAlias
				rt.SessionLLMModelFile = inFlight.SessionLLMModelFile
				rt.SessionLLMContextSize = inFlight.SessionLLMContextSize
				rt.SessionMatchedRuleID = inFlight.SessionMatchedRuleID
				rt.SessionAllocatedOpt = inFlight.SessionAllocatedOpt
				rt.SessionIsVideoComfy = !rt.SessionEnableLLM && rt.SessionRecipe.IsVideoComfy()
				if inFlight.TempGuardGraceUntil != nil && !inFlight.TempGuardGraceUntil.IsZero() {
					rt.WatchdogDeferredForTempOutputs = true
					rt.TempGuardGraceUntil = *inFlight.TempGuardGraceUntil
				} else {
					rt.WatchdogDeferredForTempOutputs = false
					rt.TempGuardGraceUntil = time.Time{}
				}
			} else {
				rt.SessionIsVideoComfy = !acc.EnableLLMModule && acc.DeployRecipe.IsVideoComfy()
				rt.SessionRecipe = acc.DeployRecipe
				rt.SessionH3Variant = acc.H3Variant
				rt.SessionH3GGUFQuant = acc.H3GGUFQuant
				rt.SessionH3CustomHFRepo = acc.H3CustomHFRepo
				rt.SessionH3CustomHFFiles = acc.H3CustomHFFiles
				rt.SessionH3DriveOnly = acc.H3DriveOnly
				rt.SessionProfileComplete = true
				rt.SessionWorkloadKind = acc.WorkloadKind
				rt.SessionEnableLLM = acc.EnableLLMModule
				rt.SessionIdleTimeoutMin = core.EffectiveIdleTimeoutMinutes(acc)
				rt.SessionRemoteServicePort = acc.RemoteServicePort
				rt.SessionDriveScriptPath = acc.DriveScriptPath
				rt.SessionLLMPreset = acc.LLMPreset
				rt.SessionLLMHFRepo = acc.LLMHFRepo
				rt.SessionLLMModelAlias = acc.LLMModelAlias
				rt.SessionLLMModelFile = acc.LLMModelFile
				rt.SessionLLMContextSize = acc.LLMContextSize
				rt.SessionMatchedRuleID = ""
				rt.SessionAllocatedOpt = ""
				rt.WatchdogDeferredForTempOutputs = false
				rt.TempGuardGraceUntil = time.Time{}
			}
			if h, ok := s.upgradeHandover[accountID]; ok {
				delete(s.upgradeHandover, accountID)
				if h.Endpoint == "" || h.Endpoint == primary.Endpoint {
					// Suppress redundant browser auto-open / ready alert right after an in-app restart upgrade.
					rt.AutoOpenedEndpoint = primary.Endpoint
					if h.WasSSHTunnel && h.IsVideoComfy && h.LocalSSHPort > 0 {
						if s.pendingHandoverTunnel == nil {
							s.pendingHandoverTunnel = map[string]upgradeHandoverTunnelTask{}
						}
						s.pendingHandoverTunnel[accountID] = upgradeHandoverTunnelTask{
							endpoint: primary.Endpoint,
							port:     h.LocalSSHPort,
						}
					}
					if h.IsLLMProxy {
						if s.pendingHandoverLLMKey == nil {
							s.pendingHandoverLLMKey = map[string]string{}
						}
						s.pendingHandoverLLMKey[accountID] = primary.Endpoint
					}
				}
			}
		}
		if settleBusy || !rt.Phase.IsBusy() {
			rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
		}
		rt.LastUnexpectedStopMsg = ""
		rt.QueueStartedAt = time.Time{}
		rt.ActiveEndpoint = primary.Endpoint
		rt.ActiveHardware = primary.Hardware
		s.Runtime[accountID] = rt
		nextInFlight = buildInFlightRecordLocked(acc, rt, now)
		return primary.Endpoint, true, closedRec, nextInFlight
	}

	trackEndpoint := prevEndpoint
	if trackEndpoint == "" && inFlight != nil {
		trackEndpoint = strings.TrimSpace(inFlight.Endpoint)
	}
	if trackEndpoint != "" {
		// If the original endpoint (from memory or crash-recovered InFlight ledger) is still alive on server
		// as an unnamed `[?]` orphan, NEVER prematurely settle it as shut down; keep billing visible and warn the user.
		for i := range sessions {
			if sessions[i].Endpoint == trackEndpoint {
				if settleBusy || !rt.Phase.IsBusy() {
					rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
				}
				rt.ActiveEndpoint = trackEndpoint
				if strings.TrimSpace(sessions[i].Hardware) != "" {
					rt.ActiveHardware = sessions[i].Hardware
				} else if rt.ActiveHardware == "" && inFlight != nil {
					rt.ActiveHardware = inFlight.Hardware
				}
				if rt.SessionStartedAt.IsZero() && inFlight != nil && !inFlight.StartedAt.IsZero() {
					rt.VideoResult = inFlight.VideoResult.Clone()
					rt.SessionStartedAt = inFlight.StartedAt
					rt.SessionUptimeSec = max(inFlight.LastUptimeSec, int(now.Sub(inFlight.StartedAt).Seconds()))
					rt.SessionStartBalance = inFlight.StartBalance
					rt.SessionStartBalanceValid = inFlight.StartBalanceValid
					rt.SessionEstimatedCU = inFlight.ConsumedCU
					rt.SessionMeasuredSingleRate = inFlight.MeasuredSingleRate
					rt.SessionLastSampleAt = now
				}
				rt.LastErrorTitle = "当前算力实例仍在云端计费"
				rt.LastError = "该实例已转为网页托管，本软件无法直接关机。请点「打开 Colab 网页」手动终止以防继续扣费。"
				rt.LastErrorAction = "open_colab_web"
				s.Runtime[accountID] = rt
				nextInFlight = buildInFlightRecordLocked(acc, rt, now)
				// Return false for telemetry launch since an unnamed [?] orphan cannot be queried via `colab exec -s <name>`.
				return trackEndpoint, false, nil, nextInFlight
			}
		}
	}
	if prevEndpoint != "" {
		rec := buildClosedSessionRecordLocked(acc, &rt, prevEndpoint, prevHardware, prevGPUName, prevUptime, usage, shutdownHint, now)
		closedRec = &rec
		if shutdownHint == "" {
			hwLbl := strings.TrimSpace(rec.Hardware)
			if hwLbl == "" {
				hwLbl = "云端显卡"
			}
			rt.LastUnexpectedStopMsg = fmt.Sprintf("%s 时，云端列表里已找不到 %s。请打开 Colab 检查是否仍在计费。", now.Format("15:04"), hwLbl)
		} else {
			rt.LastUnexpectedStopMsg = ""
		}
	} else if inFlight != nil {
		rec := buildClosedRecordFromInFlight(*inFlight, acc, usage, now)
		closedRec = &rec
	}

	if settleBusy || (!rt.Phase.IsBusy() && !rt.Phase.IsQueuing()) {
		rt.Phase = core.InstancePhase{Kind: core.PhaseOffline}
	}
	rt.ActiveEndpoint = ""
	rt.ActiveHardware = ""
	rt.SessionUptimeSec = 0
	s.cancelDeployFlowLocked(accountID)
	s.clearStaleEndpointPromptsLocked(accountID, "")
	resetEndpointTelemetryAndDeploy(&rt)
	rt.SessionIsVideoComfy = false
	rt.SessionLocked = false
	rt.SessionProfileComplete = false
	rt.SessionRecipe = ""
	rt.SessionH3Variant = ""
	rt.SessionH3GGUFQuant = ""
	rt.SessionH3CustomHFRepo = ""
	rt.SessionH3CustomHFFiles = ""
	rt.SessionH3DriveOnly = false
	rt.SessionWorkloadKind = ""
	rt.SessionEnableLLM = false
	rt.SessionIdleTimeoutMin = 0
	rt.SessionRemoteServicePort = 0
	rt.SessionDriveScriptPath = ""
	rt.SessionLLMPreset = ""
	rt.SessionLLMHFRepo = ""
	rt.SessionLLMModelAlias = ""
	rt.SessionLLMModelFile = ""
	rt.SessionLLMContextSize = 0
	rt.SessionMatchedRuleID = ""
	rt.SessionAllocatedOpt = ""
	delete(s.upgradeHandover, accountID)
	delete(s.pendingHandoverTunnel, accountID)
	delete(s.handoverTunnelInFlight, accountID)
	delete(s.pendingHandoverLLMKey, accountID)
	rt.QueueRunning = 0
	rt.QueuePending = 0
	resetIdleState(&rt)
	rt.ActivitySignal = core.ActivitySignal{Kind: core.SignalUnknown}
	rt.SignalSource = core.SignalSourceNone
	s.Runtime[accountID] = rt
	return "", false, closedRec, nil
}

func (s *Service) clearStaleEndpointPromptsLocked(accountID, currentEndpoint string) {
	if s.actionPrompt == nil || s.actionPrompt.AccountID != accountID {
		return
	}
	switch s.actionPrompt.Kind {
	case core.PromptConfirmStop, core.PromptTempOutputGuard, core.PromptSwitchModeWhileRunning:
		if currentEndpoint == "" || (s.actionPrompt.ExpectedEndpoint != "" && s.actionPrompt.ExpectedEndpoint != currentEndpoint) {
			s.actionPrompt = nil
		}
	}
}

func (s *Service) fetchAndApplyTelemetry(acc core.AccountProfile, expectedEndpoint string) {
	liveRT := s.StateFor(acc.ID)
	probeProfile := core.SessionEffectiveProfile(acc, liveRT)
	tel := s.Engine.FetchRemoteTelemetry(context.Background(), probeProfile)
	if tel == nil {
		return
	}
	now := time.Now()
	s.mu.Lock()
	rt := s.Runtime[acc.ID]
	if rt.ActiveEndpoint != expectedEndpoint || !sameSession(rt, liveRT) {
		s.mu.Unlock()
		return
	}
	if tel.GPUName != "" {
		rt.GPUName = tel.GPUName
	}
	rt.VRAMUsedMB = tel.VRAMUsedMB
	rt.VRAMTotalMB = tel.VRAMTotalMB
	if tel.RAMTotalMB > 0 {
		rt.RAMUsedMB = tel.RAMUsedMB
		rt.RAMTotalMB = tel.RAMTotalMB
	}
	if tel.GPUUtil != nil {
		rt.GPUUtilPercent = *tel.GPUUtil
		rt.AppendTelemetrySample(*tel.GPUUtil, rt.VRAMRatio())
	}
	if tel.CPUUtil != nil {
		rt.CPUUtilPercent = *tel.CPUUtil
	}
	rt.CUDAProcessCount = tel.CUDAProcessCount
	if tel.UptimeSeconds > 0 {
		rt.SessionUptimeSec = tel.UptimeSeconds
	}
	if tel.PublicURL != "" && !rt.DeployPreLaunch && !tel.DeployAlive {
		if rt.PublicURL != "" && rt.PublicURL != tel.PublicURL {
			resetModelConnection(&rt)
		}
		rt.PublicURL = tel.PublicURL
		rt.LLMURLBoundEndpoint = expectedEndpoint
	}
	if tel.DisplayUIURL != "" && !strings.Contains(tel.DisplayUIURL, "trycloudflare.com") {
		rt.DisplayUIURL = tel.DisplayUIURL
	}
	rt.ServerHealthy = tel.Healthy
	if tel.ModelFile != "" {
		rt.ModelFile = tel.ModelFile
	}
	if tel.ModelAlias != "" {
		rt.ModelAlias = tel.ModelAlias
	}
	if tel.ContextLimit > 0 {
		rt.ContextLimit = tel.ContextLimit
	}
	if tel.KVQuant != "" {
		rt.KVQuant = tel.KVQuant
	}
	rt.DetectedServicePort = tel.DetectedWebPort
	inStartingGrace := !rt.DeployStartingUntil.IsZero() && now.Before(rt.DeployStartingUntil)
	deployFailed := core.IsDeployFailedStatus(tel.StatusPayload) && !tel.DeployAlive && !tel.Healthy

	wasDeploying := rt.DeployRunning && !rt.DeployPreLaunch
	if rt.DeployPreLaunch {
		rt.DeployRunning = true
	} else if tel.DeployAlive {
		rt.DeployRunning = true
		rt.DeployFailed = false
		rt.DeployError = ""
		rt.DeployStartingUntil = time.Time{}
	} else if deployFailed {
		rt.DeployRunning = false
		rt.DeployFailed = true
		rt.DeployStartingUntil = time.Time{}
	} else if tel.Healthy {
		rt.DeployRunning = false
		rt.DeployFailed = false
		rt.DeployError = ""
		rt.DeployStartingUntil = time.Time{}
	} else if inStartingGrace {
		rt.DeployRunning = true
	} else {
		rt.DeployRunning = false
	}
	rt.RenderedVideoCount = tel.RenderedVideoCount
	outputsChanged := tel.SessionNewVideos != nil &&
		(rt.SessionNewVideoCount != *tel.SessionNewVideos || !slices.Equal(rt.SessionOutputs, tel.SessionOutputs))
	tempChanged := tel.TempOutputVideos != nil && (!rt.TempOutputScanKnown || rt.TempOutputVideos != *tel.TempOutputVideos ||
		rt.VideoResult != nil && rt.VideoResult.TempCount != *tel.TempOutputVideos)
	if tel.SessionNewVideos != nil {
		rt.SessionNewVideoCount = *tel.SessionNewVideos
		rt.SessionOutputs = tel.SessionOutputs
	}
	if tel.TempOutputVideos != nil {
		rt.TempOutputScanKnown = true
		rt.TempOutputVideos = *tel.TempOutputVideos
		if *tel.TempOutputVideos > 0 {
			rt.SessionIsVideoComfy = true
		} else if *tel.TempOutputVideos == 0 {
			rt.WatchdogDeferredForTempOutputs = false
			rt.TempGuardGraceUntil = time.Time{}
		}
	}
	if tel.DriveMounted != nil {
		rt.DriveMountedKnown = true
		rt.DriveActuallyMounted = *tel.DriveMounted
	}
	if tel.EffectiveOutputDir != "" {
		rt.EffectiveOutputDir = tel.EffectiveOutputDir
	}

	statusFresh := tel.StatusPayload != nil && tel.StatusAgeSeconds != nil && *tel.StatusAgeSeconds <= core.StatusFileMaxAgeSec
	shouldNotifyDeployFail := false
	deployFailDetail := ""
	if !rt.DeployPreLaunch && deployFailed {
		detail := strings.TrimSpace(tel.StatusPayload.Detail)
		if detail == "" {
			detail = "云端部署中断，请点「查看日志」排查原因"
		}
		rt.WorkloadName = tel.StatusPayload.Name
		rt.WorkloadMetricLabel = tel.StatusPayload.MetricLabel
		rt.WorkloadMetricValue = tel.StatusPayload.MetricValue
		rt.WorkloadMetricUnit = tel.StatusPayload.MetricUnit
		zero := 0.0
		rt.WorkloadMetricRatio = &zero
		rt.WorkloadDetail = detail
		rt.DeployError = detail
		if rt.DeployNotifiedFailEndpoint != expectedEndpoint {
			rt.DeployNotifiedFailEndpoint = expectedEndpoint
			shouldNotifyDeployFail = true
			deployFailDetail = detail
		}
	} else if !rt.DeployPreLaunch && statusFresh {
		if k, ok := tel.StatusPayload.ParsedKind(); ok {
			rt.DetectedWorkloadKind = &k
		}
		rt.WorkloadName = tel.StatusPayload.Name
		rt.WorkloadMetricLabel = tel.StatusPayload.MetricLabel
		rt.WorkloadMetricValue = tel.StatusPayload.MetricValue
		rt.WorkloadMetricUnit = tel.StatusPayload.MetricUnit
		rt.WorkloadMetricRatio = tel.StatusPayload.MetricRatio
		rt.WorkloadDetail = tel.StatusPayload.Detail
		if tel.StatusPayload.UIURL == "" {
			rt.DisplayUIURL = ""
		}
	}
	if tel.ComfyQueue != nil {
		rt.QueueRunning = tel.ComfyQueue.Running
		rt.QueuePending = tel.ComfyQueue.Pending
		rt.SessionIsVideoComfy = true
	}

	sessionRecipe, _, _, sessionEnableLLM := rt.EffectiveSessionState(acc)
	if !sessionEnableLLM {
		applySignal := func(src core.ActivitySignalSource, busy bool) {
			rt.SignalSource = src
			if busy {
				rt.ActivitySignal = core.ActivitySignal{Kind: core.SignalBusy, ObservedAt: now}
				resetIdleState(&rt)
			} else {
				rt.ActivitySignal = core.ActivitySignal{Kind: core.SignalIdle, ObservedAt: now}
			}
		}
		handled := false
		if rt.DeployRunning {
			handled = true
			applySignal(core.SignalSourceStatusFile, true)
		}
		if !handled && statusFresh {
			if busy, ok := tel.StatusPayload.IsWorkloadBusy(); ok {
				handled = true
				applySignal(core.SignalSourceStatusFile, busy)
			}
		}
		if !handled && tel.ComfyQueue != nil {
			handled = true
			applySignal(core.SignalSourceComfyQueue, tel.ComfyQueue.IsBusy())
		}
		if !handled {
			sig := core.EvaluateHardwareActivity(tel.GPUUtil, tel.CPUUtil, rt.IsTPUHardware(), now)
			rt.ActivitySignal = sig
			if sig.Kind != core.SignalUnknown {
				rt.SignalSource = core.SignalSourceHardwareDualLowLoad
				if sig.IsBusy() {
					resetIdleState(&rt)
				}
			}
		}
	}

	rt.H3Workflow = core.H3WorkflowTarget{}
	if tel.H3Workflow != nil && sessionRecipe == core.RecipeH3Video && !sessionEnableLLM && !rt.DeployRunning {
		rt.H3Workflow = *tel.H3Workflow
	}
	shouldAutoOpenComfy := rt.Phase.IsRunning() && sessionRecipe.IsVideoComfy() &&
		!sessionEnableLLM &&
		tel.ComfyQueue != nil &&
		!rt.DeployRunning &&
		!rt.DeployPreLaunch &&
		rt.AutoOpenedEndpoint != expectedEndpoint
	shouldSyncLLMReady := sessionEnableLLM &&
		tel.Healthy &&
		tel.PublicURL != "" && rt.PublicURL == tel.PublicURL && rt.ModelAlias != "" && rt.ContextLimit > 0 &&
		!rt.DeployRunning &&
		!rt.DeployPreLaunch &&
		rt.AutoOpenedEndpoint != expectedEndpoint
	if shouldAutoOpenComfy || shouldSyncLLMReady {
		rt.AutoOpenedEndpoint = expectedEndpoint
	}

	var videoSnapshot *core.HistoryRecord
	if outputsChanged || tempChanged {
		rt.VideoResult = videoResultSnapshot(acc, rt)
		if rt.VideoResult != nil {
			if tel.TempOutputVideos != nil {
				rt.VideoResult.TempCount = *tel.TempOutputVideos
			}
			videoSnapshot = buildInFlightRecordLocked(acc, rt, now)
		}
	}
	s.Runtime[acc.ID] = rt
	s.mu.Unlock()
	if videoSnapshot != nil {
		s.upsertInFlight(*videoSnapshot)
	}
	s.notifyUI()

	if shouldNotifyDeployFail {
		s.cancelDeployWatcher(acc.ID)
		s.SendNotification("云端部署中断", fmt.Sprintf("%s 部署未完成：%s", acc.DisplayName, deployFailDetail), true)
	}
	if shouldAutoOpenComfy {
		s.cancelDeployWatcher(acc.ID)
		label, workflowID := "画布", ""
		if wasDeploying && rt.H3Workflow.Valid() && rt.QueueRunning+rt.QueuePending == 0 && rt.SessionNewVideoCount == 0 {
			workflowID = rt.H3Workflow.ID
			label = "起步模板"
			if rt.H3Workflow.Kind == core.H3WorkflowSaved {
				label = "最近保存的工作流"
			}
		}
		go func() {
			s.SendNotification("ComfyUI 已就绪", fmt.Sprintf("%s 正在打开%s。请在画布中确认后点「运行」。", acc.DisplayName, label), true)
			s.openCanvas(acc.ID, expectedEndpoint, workflowID)
		}()
	}
	if shouldSyncLLMReady {
		s.cancelDeployWatcher(acc.ID)
		go func() {
			s.SyncAllEnabledClients(acc.ID, true)
			current := s.StateFor(acc.ID)
			if current.PublicURL != rt.PublicURL || current.ActiveEndpoint != expectedEndpoint {
				return
			}
			body := fmt.Sprintf("%s 的 %s 已上线。", acc.DisplayName, rt.ModelAlias)
			if acc.AutoSyncCCSwitch {
				switch {
				case current.CCSwitchSynced:
					body = "已同步到 CC Switch。点「启用 CC Switch」即可切换。"
				case !s.ViewState().ClientDetection.CCSwitchInstalled:
					body = "请先打开一次 CC Switch，再点「启用 CC Switch」。"
				default:
					body = "CC Switch 同步失败。点「启用 CC Switch」重试。"
				}
			}
			s.SendNotification("模型已就绪", body, true)
		}()
	}
}

func (s *Service) pollRunningLLMSlots() {
	accounts := s.AccountsSnapshot()
	for _, acc := range accounts {
		rt := s.StateFor(acc.ID)
		if !rt.EffectiveSessionEnableLLM(acc) {
			continue
		}
		if !rt.Phase.IsRunning() || rt.PublicURL == "" || rt.LLMURLBoundEndpoint != rt.ActiveEndpoint || rt.LLMKeyURL != rt.PublicURL {
			continue
		}
		apiKey, _ := s.Vault.LoadLLMAPIKey(acc.ID)
		slots, ok := colab.FetchSlots(context.Background(), rt.PublicURL, apiKey)
		if !ok {
			s.mu.Lock()
			cur := s.Runtime[acc.ID]
			if cur.ActiveEndpoint == rt.ActiveEndpoint {
				cur.ServerHealthy = false
				cur.ActivitySignal = core.ActivitySignal{Kind: core.SignalUnknown}
				s.Runtime[acc.ID] = cur
			}
			s.mu.Unlock()
			s.notifyUI()
			continue
		}
		now := time.Now()
		eval := core.EvaluateLLMSlots(slots, now)

		s.mu.Lock()
		cur := s.Runtime[acc.ID]
		if cur.ActiveEndpoint == rt.ActiveEndpoint {
			cur.ServerHealthy = true
			cur.PromptTokens = eval.MaxPromptTokens
			if eval.MaxContext > 0 {
				cur.ContextLimit = eval.MaxContext
			}
			taskProgressed := eval.LatestTaskID >= 0 && cur.LastTaskID >= 0 && eval.LatestTaskID != cur.LastTaskID
			if eval.LatestTaskID >= 0 {
				cur.LastTaskID = eval.LatestTaskID
			}
			cur.ActivitySignal = eval.Signal
			cur.SignalSource = core.SignalSourceLLMSlots
			if eval.Signal.IsBusy() || taskProgressed {
				cur.IdleSeconds = 0
				cur.WarnedForCurrentIdle = false
			}
			s.Runtime[acc.ID] = cur
		}
		s.mu.Unlock()
		s.notifyUI()
	}
}

// Verified Stop & Batch Stop

func (s *Service) StopAccountSession(accountID, specificSession, reason string) {
	_ = s.stopAccountSessionVerified(accountID, specificSession, reason)
}

func (s *Service) stopIdentityIssue(acc core.AccountProfile, runningTarget *core.ColabSessionItem) string {
	email := strings.TrimSpace(acc.Email)
	if acc.AuthMode == core.AuthIsolatedVaultADC || email == "" {
		return ""
	}
	if who, ok := s.Engine.Whoami(context.Background(), acc); ok {
		if strings.EqualFold(strings.TrimSpace(who.Email), email) {
			return ""
		}
		return "本机默认账号与开机账号不符"
	}
	if runningTarget != nil && runningTarget.Endpoint != "" {
		if sessions, err := s.Engine.FetchSessions(context.Background(), acc); err == nil {
			for _, sess := range sessions {
				if !sess.IsOrphan && sess.Name == runningTarget.Name && sess.Endpoint == runningTarget.Endpoint {
					return ""
				}
			}
		}
	}
	return "暂时无法核对本机默认账号"
}

func (s *Service) stopAccountSessionVerified(accountID, specificSession, reason string) bool {
	return s.stopSessionWithFeedback(accountID, specificSession, reason, s.ShowProblem)
}

func (s *Service) stopSessionWithFeedback(accountID, specificSession, reason string, reportFailure func(string, string)) bool {
	s.mu.Lock()
	idx := s.findAccountIndexLocked(accountID)
	if idx < 0 {
		s.mu.Unlock()
		return true
	}
	acc := s.Settings.Accounts[idx]
	targetSession := specificSession
	if targetSession == "" {
		targetSession = acc.SessionName
	}
	if s.upgradeExiting {
		s.mu.Unlock()
		s.ShowToast("正在重启安装更新，待新版本启动后可继续操作")
		return false
	}
	stopKey := accountID + "|" + targetSession
	if s.stoppingSessions[stopKey] {
		s.mu.Unlock()
		s.ShowToast("正在停止该会话并核验中，请稍候…")
		return false
	}
	s.stoppingSessions[stopKey] = true
	prevRT := s.Runtime[accountID]
	prevPhase := prevRT.Phase
	targetEndpoint := ""
	if targetSession == acc.SessionName {
		targetEndpoint = strings.TrimSpace(prevRT.ActiveEndpoint)
	}
	if targetEndpoint == "" {
		for _, sess := range prevRT.Sessions {
			if !sess.IsOrphan && sess.Name == targetSession {
				targetEndpoint = strings.TrimSpace(sess.Endpoint)
				break
			}
		}
	}
	shouldFlushVideo := prevPhase.IsRunning() && acc.UseGoogleDrive &&
		(prevRT.SessionIsVideoComfy || (!acc.EnableLLMModule && acc.DeployRecipe.IsVideoComfy()))
	var beforeStop *core.HistoryRecord
	if targetSession == acc.SessionName {
		beforeStop = buildInFlightRecordLocked(acc, prevRT, time.Now())
		rt := prevRT
		rt.Phase = core.InstancePhase{Kind: core.PhaseStopping, Detail: "停止计费实例…"}
		s.Runtime[accountID] = rt
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.stoppingSessions, stopKey)
		s.mu.Unlock()
	}()
	s.notifyUI()

	failStop := func(title, raw string) bool {
		s.mu.Lock()
		rt, exists := s.Runtime[accountID]
		if !exists || !sameSession(rt, prevRT) {
			s.mu.Unlock()
			return false
		}
		if targetSession == acc.SessionName && rt.Phase.Kind == core.PhaseStopping {
			if prevPhase.IsRunning() {
				rt.Phase = prevPhase
			} else {
				rt.Phase = core.InstancePhase{Kind: core.PhaseError, Detail: title}
			}
		}
		rt.LastErrorTitle = title
		rt.LastError = "原算力实例可能仍在扣点。请用开机账号打开 Colab 网页检查。"
		rt.LastErrorAction = "open_colab_web"
		rt.LastErrorRaw = raw
		s.Runtime[accountID] = rt
		s.mu.Unlock()
		msg := fmt.Sprintf("%s %s。%s", acc.DisplayName, title, rt.LastError)
		reportFailure(title, acc.DisplayName+" · "+rt.LastError)
		s.SendNotification(title, msg, true)
		return false
	}
	if beforeStop != nil && beforeStop.VideoResult != nil {
		s.upsertInFlight(*beforeStop)
	}
	target := &core.ColabSessionItem{Name: targetSession, Endpoint: targetEndpoint}
	canStop := func() bool {
		if issue := s.stopIdentityIssue(acc, target); issue != "" {
			return failStop(issue+"，未执行关机", "")
		}
		s.mu.RLock()
		defer s.mu.RUnlock()
		rt, exists := s.Runtime[accountID]
		return exists && sameSession(rt, prevRT)
	}
	if !canStop() {
		return false
	}
	flushFailed := false
	if targetSession == acc.SessionName {
		s.cancelDeployFlow(accountID)
		s.cancelDeployWatcher(accountID)
		if shouldFlushVideo {
			flushCtx, cancelFlush := context.WithTimeout(context.Background(), 25*time.Second)
			if err := s.Engine.FlushWorkspaceToDrive(flushCtx, acc); err != nil {
				flushFailed = true
			}
			cancelFlush()
			if !canStop() {
				return false
			}
		}
		s.StopSSHTunnel(accountID)
	}
	stopRes := s.Engine.StopSession(context.Background(), acc, targetSession)

	// Independent authoritative server-side verification
	usage, sessions, verifyErr := s.Engine.FetchUsageAndSessions(context.Background(), acc)
	if verifyErr == nil {
		if issue := s.stopIdentityIssue(acc, nil); issue != "" {
			return failStop(issue+"，未能确认关机", "")
		}
	}
	inFlight := s.inFlightForAccount(accountID)
	if targetEndpoint == "" && inFlight != nil && inFlight.SessionName == targetSession {
		targetEndpoint = inFlight.Endpoint
	}
	stillAlive, stillOrphan := false, false
	for _, sess := range sessions {
		if sess.Name == targetSession || (targetEndpoint != "" && strings.TrimSpace(sess.Endpoint) == targetEndpoint) {
			stillAlive, stillOrphan = true, sess.IsOrphan
			break
		}
	}
	if verifyErr == nil && targetEndpoint == "" && !stillAlive && len(sessions) > 0 {
		verifyErr = fmt.Errorf("缺少原实例标识，无法排除仍在运行的会话")
	}
	if verifyErr != nil {
		raw := verifyErr.Error()
		if stopRes.ExitCode != 0 {
			raw = fmt.Sprintf("stop exit %d · %s", stopRes.ExitCode, raw)
		}
		return failStop("未能确认关机", raw)
	}
	s.mu.Lock()
	if rt, exists := s.Runtime[accountID]; !exists || !sameSession(rt, prevRT) {
		s.mu.Unlock()
		return false
	}

	shutdownHint := core.ShutdownReason("")
	if targetSession == acc.SessionName && !stillAlive && targetEndpoint != "" {
		shutdownHint = mapShutdownReason(reason)
	}
	ep, isRunning, closedRec, nextInFlight := s.applyServerSnapshotLocked(accountID, acc, usage, sessions, inFlight, time.Now(), true, shutdownHint)
	if shutdownHint != "" && closedRec != nil && closedRec.Endpoint == targetEndpoint && closedRec.SessionName == targetSession {
		closedRec.ShutdownReason = shutdownHint
		if closedRec.VideoResult != nil {
			closedRec.VideoResult.StopVerified = true
		}
	}
	if stillAlive && !stillOrphan {
		current := s.Runtime[accountID]
		current.LastErrorTitle = "还不能确认是否已关机"
		current.LastError = "云端仍有同名会话或原算力实例，可能继续计费。请打开 Colab 网页检查。"
		current.LastErrorAction = "open_colab_web"
		s.Runtime[accountID] = current
	}
	s.mu.Unlock()
	s.commitSnapshotHistory(acc, closedRec, nextInFlight, true)
	if isRunning {
		go s.fetchAndApplyTelemetry(acc, ep)
	}

	flushWarnSuffix := ""
	if flushFailed {
		flushWarnSuffix = "\n工作流未完成最后一次同步，请在 Drive 核对。"
		s.SendNotification("工作流最终同步未完成", fmt.Sprintf("%s 已继续执行关机止损，但关机前最后一次工作流同步到 Drive 失败，请核对最新工作流是否已保存。", acc.DisplayName), true)
	}
	if stillAlive {
		msg := fmt.Sprintf("%s 的会话 %s 可能仍在扣点。请到 Colab 网页核对并手动断开。", acc.DisplayName, targetSession)
		if stillOrphan {
			msg = fmt.Sprintf("%s 的算力实例已转到 Colab 网页，仍在扣点。请到网页手动断开。", acc.DisplayName)
		}
		reportFailure("未能确认关机", msg+flushWarnSuffix)
		s.SendNotification("停机核验异常", msg, true)
		return false
	} else if flushFailed {
		s.ShowProblem("工作流最终同步未完成", fmt.Sprintf("%s 已确认关机。请在 Google Drive 中核对最新工作流是否已保存。", targetSession))
	} else if reason != "" {
		s.ShowToast(fmt.Sprintf("%s：%s 已确认关机止损", reason, targetSession))
	} else {
		s.ShowToast(fmt.Sprintf("%s 已确认关机止损", targetSession))
	}
	return true
}

// Collect the result of one user action before presenting it. In particular,
// "stop and quit" must explain both the failed stop and why the app stayed open.
type stopFailures []Problem

func (failures *stopFailures) add(title, message string) {
	*failures = append(*failures, Problem{Title: title, Message: message})
}

func (s *Service) reportStopFailures(failures stopFailures, consequence string) {
	title := "未能确认关机"
	lines := []string{consequence}
	switch len(failures) {
	case 0:
		lines = append(lines, "算力实例可能仍在扣点，请在 Colab 网页核对。")
	case 1:
		title = failures[0].Title
		lines = append(lines, failures[0].Message)
	default:
		for _, p := range failures {
			lines = append(lines, p.Title+"。"+p.Message)
		}
	}
	s.ShowProblem(title, strings.Join(lines, "\n"))
}

func (s *Service) StopAccountManagedSessions(accountID string) bool {
	return s.stopAccountManagedSessions(accountID, "")
}

func (s *Service) stopAccountManagedSessions(accountID, consequence string) bool {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return true
	}
	s.mu.RLock()
	sessions := managedSessionsForAccountLocked(acc, s.Runtime[accountID])
	s.mu.RUnlock()

	if len(sessions) == 0 {
		sessions = append(sessions, acc.SessionName)
	}
	allStopped := true
	var failures stopFailures
	for _, name := range sessions {
		if !s.stopSessionWithFeedback(accountID, name, "停止旧会话", failures.add) {
			allStopped = false
		}
	}
	if !allStopped {
		s.reportStopFailures(failures, consequence)
	}
	return allStopped
}

func (s *Service) StopAllManagedSessions() bool {
	return s.stopAllManagedSessions("")
}

func (s *Service) stopAllManagedSessions(consequence string) bool {
	type target struct {
		accID   string
		session string
	}
	s.mu.RLock()
	var targets []target
	for _, acc := range s.Settings.Accounts {
		for _, name := range managedSessionsForAccountLocked(acc, s.Runtime[acc.ID]) {
			targets = append(targets, target{acc.ID, name})
		}
	}
	s.mu.RUnlock()

	if len(targets) == 0 {
		if orphans := s.TotalOrphanSessionCount(); orphans > 0 {
			s.ShowProblem("需要在网页上关机", fmt.Sprintf("还有 %d 台算力实例在 Colab 网页运行，可能继续扣点。请在网页上手动断开。", orphans))
		}
		return true
	}
	allVerified := true
	var failures stopFailures
	for _, t := range targets {
		if !s.stopSessionWithFeedback(t.accID, t.session, "全部关机止损", failures.add) {
			allVerified = false
		}
	}
	stillManaged := s.TotalManagedRunningSessionCount()
	orphans := s.TotalOrphanSessionCount()
	if stillManaged > len(failures) {
		failures.add("仍有算力实例需要核对", fmt.Sprintf("还有 %d 台算力实例可能在扣点，请在 Colab 网页核对。", stillManaged))
	}
	if orphans > 0 {
		failures.add("需要在网页上关机", fmt.Sprintf("还有 %d 台算力实例在 Colab 网页运行，可能继续扣点。请在网页上手动断开。", orphans))
	}
	if !allVerified || stillManaged > 0 {
		s.reportStopFailures(failures, consequence)
	} else if orphans > 0 {
		s.reportStopFailures(failures, "")
	} else {
		s.ShowToast(fmt.Sprintf("已关闭全部 %d 台云端机器", len(targets)))
	}
	return allVerified && stillManaged == 0
}

// Idle Watchdog & 1s Tick

func (s *Service) tempOutputGrace() time.Duration {
	if s.tempOutputGraceDuration > 0 {
		return s.tempOutputGraceDuration
	}
	return 15 * time.Minute
}

func (s *Service) WatchdogStatusFor(acc core.AccountProfile) core.WatchdogAction {
	return core.EvaluateWatchdog(buildWatchdogInput(acc, s.StateFor(acc.ID), time.Now()))
}

func (s *Service) ResetIdleTimer(accountID string) {
	s.mu.Lock()
	if rt, ok := s.Runtime[accountID]; ok {
		resetIdleState(&rt)
		rt.LastActiveAt = time.Now()
		s.Runtime[accountID] = rt
	}
	s.mu.Unlock()
	s.ShowToast("已重新计算空闲时间")
}

func (s *Service) handleOneSecondTick(now time.Time) {
	type graceExpiredItem struct {
		id, name, endpoint string
	}
	type tempGuardItem struct {
		id, name, endpoint string
		videos             int
		rate               float64
		graceMinutes       int
		hasDownloadable    bool
	}
	type idleWarnItem struct {
		name string
		rem  int
	}
	var toShutdown []string
	var toGraceExpiredShutdown []graceExpiredItem
	var toTempGuard []tempGuardItem
	var toWarn []idleWarnItem
	needsRepaint := false
	grace := s.tempOutputGrace()
	graceMins := max(1, int((grace+time.Second*59)/time.Minute))

	s.mu.Lock()
	for i := range s.Settings.Accounts {
		acc := &s.Settings.Accounts[i]
		rt := s.Runtime[acc.ID]

		if rt.Phase.IsQueuing() || rt.Phase.IsRunning() || rt.Phase.Kind == core.PhaseStarting {
			needsRepaint = true
		}

		if rt.Phase.IsRunning() {
			rt.SessionUptimeSec++
			sessionEnableLLM := rt.EffectiveSessionEnableLLM(*acc)
			maxAge := core.DefaultSignalMaxAge
			if !sessionEnableLLM {
				maxAge = core.HardwareSignalMaxAge
			}
			freshIdle := rt.ActivitySignal.Kind == core.SignalIdle &&
				!rt.ActivitySignal.ObservedAt.IsZero() &&
				now.Sub(rt.ActivitySignal.ObservedAt) <= maxAge
			if acc.AutoShutdownEnabled && freshIdle {
				rt.IdleSeconds++
			}
			act := core.EvaluateWatchdog(buildWatchdogInput(*acc, rt, now))
			switch act.Kind {
			case core.WatchdogWarn:
				rt.WarnedForCurrentIdle = true
				toWarn = append(toWarn, idleWarnItem{acc.DisplayName, act.RemainingMinutes})
			case core.WatchdogShutdown:
				isVideoSession := rt.SessionIsVideoComfy || !sessionEnableLLM
				var tempOutputsAtRisk bool
				if rt.TempOutputScanKnown {
					// Authoritative three-state decision: >0 (files exist) or <0 (scan unknown/truncated) protect; ==0 (verified empty) allows stop.
					tempOutputsAtRisk = rt.TempOutputVideos != 0
				} else {
					tempOutputsAtRisk = isVideoSession && rt.IsTempOutputActive(*acc) && (rt.SessionNewVideoCount > 0 || rt.RenderedVideoCount > 0)
				}
				if tempOutputsAtRisk {
					if !rt.WatchdogDeferredForTempOutputs {
						rt.WatchdogDeferredForTempOutputs = true
						rt.TempGuardGraceUntil = now.Add(grace)
						vidCount := rt.TemporaryVideoCount(*acc)
						hasDL := len(rt.SessionOutputs) > 0 || rt.TempOutputVideos != 0
						toTempGuard = append(toTempGuard, tempGuardItem{acc.ID, acc.DisplayName, rt.ActiveEndpoint, vidCount, rt.CURatePerHour, graceMins, hasDL})
					} else if !rt.TempGuardGraceUntil.IsZero() && !now.Before(rt.TempGuardGraceUntil) {
						if rt.DownloadingOutput {
							// Keep the machine alive while user is actively downloading the temporary video.
							rt.TempGuardGraceUntil = now.Add(60 * time.Second)
						} else {
							// Grace period exhausted: enforce shutdown to protect user's compute units.
							rt.TempGuardGraceUntil = now.Add(60 * time.Second)
							toGraceExpiredShutdown = append(toGraceExpiredShutdown, graceExpiredItem{acc.ID, acc.DisplayName, rt.ActiveEndpoint})
						}
					}
				} else {
					toShutdown = append(toShutdown, acc.ID)
				}
			}
			s.Runtime[acc.ID] = rt
		}
	}
	s.mu.Unlock()

	for _, w := range toWarn {
		s.SendNotification("即将自动关机", fmt.Sprintf("%s 将在约 %d 分钟后关机。要继续使用，请在主页点「重新计时」。", w.name, w.rem), true)
	}
	for _, tg := range toTempGuard {
		vidDesc := fmt.Sprintf("临时盘有 %d 条成片", tg.videos)
		if tg.videos <= 0 {
			vidDesc = "临时盘成片数量未确认"
		}
		usage := "仍可能扣点"
		if tg.rate > 0 {
			usage = fmt.Sprintf("账号用量约 %.2f CU/h", tg.rate)
		}
		primaryLbl := "全部下载"
		if !tg.hasDownloadable {
			primaryLbl = "打开画布保存"
		}
		msg := fmt.Sprintf("%s，关机会清空临时盘。\n%s · %s\n已宽限 %d 分钟。点「%s」会重新计时。", vidDesc, tg.name, usage, tg.graceMinutes, primaryLbl)
		s.SendNotification("自动关机已延后", msg, true)
		s.PresentActionPrompt(&core.UserActionPrompt{
			ID:                  uuid.New().String(),
			Kind:                core.PromptTempOutputGuard,
			AccountID:           tg.id,
			ExpectedEndpoint:    tg.endpoint,
			Title:               "自动关机已延后",
			Message:             msg,
			PrimaryLabel:        primaryLbl,
			SecondaryLabel:      "直接关机",
			CancelLabel:         "稍后处理",
			HasDownloadableTemp: tg.hasDownloadable,
		})
	}
	for _, ge := range toGraceExpiredShutdown {
		item := ge
		go func() {
			rtNow := s.StateFor(item.id)
			if isEndpointStale(rtNow, item.endpoint) || rtNow.DownloadingOutput {
				return
			}
			if s.stopAccountSessionVerified(item.id, "", "临时盘宽限到期自动关机") {
				s.SendNotification("宽限期已到，已自动关机止损", fmt.Sprintf("%s 的 %d 分钟临时盘宽限期已结束，已确认停机停止扣点", item.name, graceMins), true)
			} else {
				s.SendNotification("自动关机未能确认，请立即核查", fmt.Sprintf("%s 的临时盘宽限期已到，但未能确认云端停机，请打开软件检查", item.name), true)
			}
		}()
	}
	for _, id := range toShutdown {
		go s.StopAccountSession(id, "", "空闲自动关机")
	}
	if needsRepaint {
		s.notifyUI()
	}
}

// Action Prompts & Safety Confirmations

func (s *Service) CurrentActionPrompt() *core.UserActionPrompt {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.actionPrompt == nil {
		return nil
	}
	cp := *s.actionPrompt
	return &cp
}

func (s *Service) PresentActionPrompt(prompt *core.UserActionPrompt) {
	s.mu.Lock()
	var oldDriveCh chan bool
	if s.actionPrompt != nil && s.actionPrompt.Kind == core.PromptDriveAuth && s.driveAuthResultCh != nil {
		if prompt == nil || prompt.Kind != core.PromptDriveAuth || prompt.ID != s.actionPrompt.ID {
			oldDriveCh = s.driveAuthResultCh
			s.driveAuthResultCh = nil
		}
	}
	if prompt == nil {
		s.actionPrompt = nil
	} else {
		cp := *prompt
		s.actionPrompt = &cp
	}
	s.mu.Unlock()
	signalDriveAuth(oldDriveCh, false)
	s.notifyUI()
}

// PresentActionPromptIfNoDriveAuth atomically presents a prompt only if no Google Drive
// authorization prompt is currently active, preventing update/info dialogs from cancelling Drive mount.
func (s *Service) PresentActionPromptIfNoDriveAuth(prompt *core.UserActionPrompt, busyToast string) bool {
	if prompt == nil {
		return false
	}
	s.mu.Lock()
	if s.actionPrompt != nil && s.actionPrompt.Kind == core.PromptDriveAuth {
		s.mu.Unlock()
		if busyToast != "" {
			s.ShowToast(busyToast)
		}
		return false
	}
	cp := *prompt
	s.actionPrompt = &cp
	s.mu.Unlock()
	s.notifyUI()
	return true
}

func (s *Service) ResolveActionPrompt(action string) {
	s.ResolveActionPromptByID("", action)
}

func (s *Service) triggerTempSave(accountID string, hasDownloadable bool) {
	if hasDownloadable {
		go s.DownloadAllTempVideos(accountID)
	} else {
		go s.OpenComfyUI(accountID)
	}
}

func (s *Service) openPromptColabURL(p core.UserActionPrompt, opener func(string)) {
	if p.URL != "" && opener != nil {
		opener(p.URL)
	} else if p.AccountID != "" {
		s.OpenColabInBrowser(p.AccountID)
	}
}

func (s *Service) ResolveActionPromptByID(promptID, action string) {
	s.mu.Lock()
	prompt := s.actionPrompt
	if prompt == nil || (promptID != "" && prompt.ID != promptID) {
		s.mu.Unlock()
		return
	}
	promptCopy := *prompt
	opener := s.URLOpener

	if action == "open_url" && (promptCopy.Kind == core.PromptDriveAuth || promptCopy.Kind == core.PromptComfyHelp) {
		s.mu.Unlock()
		if promptCopy.Kind == core.PromptDriveAuth {
			if promptCopy.URL != "" && opener != nil {
				opener(promptCopy.URL)
			}
		} else {
			s.openPromptColabURL(promptCopy, opener)
		}
		return
	}

	curRT := s.Runtime[promptCopy.AccountID]
	s.actionPrompt = nil
	var driveCh chan bool
	var prepCancel context.CancelFunc
	var quitFn func()
	switch promptCopy.Kind {
	case core.PromptDriveAuth:
		driveCh = s.driveAuthResultCh
		s.driveAuthResultCh = nil
		if driveCh == nil && action == "secondary" && promptCopy.AccountID != "" {
			s.skipNextDriveMount[promptCopy.AccountID] = true
			if mh, ok := s.driveMountCancels[promptCopy.AccountID]; ok && mh.cancel != nil {
				prepCancel = mh.cancel
				delete(s.driveMountCancels, promptCopy.AccountID)
			}
		}
	case core.PromptConfirmQuit:
		quitFn = s.pendingQuitCallback
		s.pendingQuitCallback = nil
	}
	s.mu.Unlock()
	s.notifyUI()

	switch promptCopy.Kind {
	case core.PromptDriveAuth:
		if prepCancel != nil {
			prepCancel()
		}
		if driveCh != nil {
			signalDriveAuth(driveCh, action == "primary")
		} else if action == "secondary" {
			s.ShowToast("本次将跳过 Drive，继续启动。")
		}
	case core.PromptComfyHelp:
		if promptCopy.AccountID == "" {
			return
		}
		switch action {
		case "primary":
			if promptCopy.PrimaryAction == "open_colab" {
				s.openPromptColabURL(promptCopy, opener)
			} else {
				go s.OpenComfyUI(promptCopy.AccountID)
			}
		case "secondary":
			if acc, ok := s.accountByID(promptCopy.AccountID); ok {
				go s.launchVideoDeployFlow(acc)
			}
		}
	case core.PromptConfirmStop:
		if promptCopy.AccountID == "" {
			return
		}
		stale := promptCopy.SessionName == "" && isEndpointStale(curRT, promptCopy.ExpectedEndpoint)
		switch action {
		case "primary":
			if stale {
				s.ShowProblem("未执行这次关机", "云端机器已切换或已关机，已取消本次过期停机确认。请先核对当前算力实例。")
				return
			}
			go s.StopAccountSession(promptCopy.AccountID, promptCopy.SessionName, "")
		case "secondary":
			if stale {
				s.ShowProblem("未能保存成片", "算力实例已停机或已切换。请先在记录中核对成片位置。")
				return
			}
			s.triggerTempSave(promptCopy.AccountID, promptCopy.HasDownloadableTemp)
		}
	case core.PromptConfirmStopAll:
		if action == "primary" {
			go s.StopAllManagedSessions()
		}
	case core.PromptConfirmRemoveAccount:
		if promptCopy.AccountID == "" {
			return
		}
		switch action {
		case "primary":
			go func(accID string) {
				s.CancelQueue(accID)
				if !s.stopAccountManagedSessions(accID, "已保留账号配置。") {
					return
				}
				s.RemoveAccount(accID)
			}(promptCopy.AccountID)
		case "secondary":
			s.RemoveAccount(promptCopy.AccountID)
		}
	case core.PromptConfirmQuit:
		switch action {
		case "primary":
			go func() {
				if !s.stopAllManagedSessions("已暂缓退出，应用会继续监控。") {
					return
				}
				if quitFn != nil {
					quitFn()
				}
			}()
		case "secondary":
			if quitFn != nil {
				quitFn()
			}
		}
	case core.PromptTempOutputGuard:
		if promptCopy.AccountID != "" && (action == "primary" || action == "secondary") {
			if isEndpointStale(curRT, promptCopy.ExpectedEndpoint) {
				s.ShowProblem("未执行这次成片保护操作", "原算力实例已停机或已切换。请到记录中查看成片位置。")
				return
			}
			switch action {
			case "primary":
				s.ResetIdleTimer(promptCopy.AccountID)
				s.triggerTempSave(promptCopy.AccountID, promptCopy.HasDownloadableTemp)
			case "secondary":
				go s.StopAccountSession(promptCopy.AccountID, "", "用户确认跳过临时盘护片关机")
			}
		}
	case core.PromptSwitchModeWhileRunning:
		if promptCopy.AccountID == "" {
			return
		}
		switch action {
		case "primary":
			s.applyNextBootPresetInternal(promptCopy.AccountID, promptCopy.TargetRecipe, promptCopy.TargetH3Variant, promptCopy.TargetLLMPreset, promptCopy.TargetAutoCCSwitch, true)
		case "secondary":
			if isEndpointStale(curRT, promptCopy.ExpectedEndpoint) {
				s.ShowProblem("已取消原地重装", "算力实例已停机或已切换。请先核对当前实例，再决定是否重新部署。")
				return
			}
			go s.redeploySwitchedMode(promptCopy.AccountID, promptCopy.TargetRecipe, promptCopy.TargetH3Variant, promptCopy.TargetLLMPreset, promptCopy.TargetAutoCCSwitch, promptCopy.ExpectedEndpoint)
		}
	case core.PromptWebStopGuide:
		if action == "primary" && promptCopy.AccountID != "" {
			s.OpenColabWebHome(promptCopy.AccountID)
		}
	case core.PromptConfirmUpgrade:
		if action == "primary" {
			go s.performUpdateInstall()
		}
	case core.PromptUpdateManualGuide:
		if (action == "primary" || action == "open_url") && promptCopy.URL != "" && opener != nil {
			opener(promptCopy.URL)
		}
	}
}

func (s *Service) RequestConfirmStop(accountID string) {
	s.RequestConfirmStopSession(accountID, "")
}

func sessionStopRiskSummary(acc core.AccountProfile, rt core.AccountRuntimeState) (riskLine string, hasRisk bool, hasDownloadable bool) {
	var parts []string
	if rt.QueueRunning > 0 {
		parts = append(parts, fmt.Sprintf("%d 条正在生成", rt.QueueRunning))
	}
	if rt.QueuePending > 0 {
		parts = append(parts, fmt.Sprintf("%d 条排队等待", rt.QueuePending))
	}
	tempCnt := rt.TemporaryVideoCount(acc)
	if tempCnt > 0 {
		parts = append(parts, fmt.Sprintf("临时盘有 %d 条成片，关机会清空临时盘", tempCnt))
	} else if tempCnt < 0 {
		parts = append(parts, "临时盘成片数量未确认，关机会清空临时盘")
	}
	if len(parts) == 0 {
		return "", false, false
	}
	return strings.Join(parts, "，") + "。", true, tempCnt != 0
}

func (s *Service) aggregateManagedStopRisks() string {
	accounts := s.AccountsSnapshot()
	totalRun, totalPend, totalTemp := 0, 0, 0
	unknownTemp := false
	for _, acc := range accounts {
		rt := s.StateFor(acc.ID)
		if !rt.Phase.IsRunning() {
			continue
		}
		totalRun += rt.QueueRunning
		totalPend += rt.QueuePending
		if cnt := rt.TemporaryVideoCount(acc); cnt > 0 {
			totalTemp += cnt
		} else if cnt < 0 {
			unknownTemp = true
		}
	}
	var parts []string
	if totalRun > 0 {
		parts = append(parts, fmt.Sprintf("%d 条正在生成", totalRun))
	}
	if totalPend > 0 {
		parts = append(parts, fmt.Sprintf("%d 条排队中", totalPend))
	}
	if totalTemp > 0 {
		parts = append(parts, fmt.Sprintf("临时盘有 %d 条成片（关机会清空）", totalTemp))
	}
	if unknownTemp {
		parts = append(parts, "部分临时盘的成片数量未确认（关机会清空）")
	}
	if len(parts) == 0 {
		return ""
	}
	return "\n\n⚠ 当前活跃风险：" + strings.Join(parts, "，") + "。"
}

func (s *Service) RequestConfirmStopSession(accountID, specificSession string) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	rt := s.StateFor(accountID)
	target := strings.TrimSpace(specificSession)
	if target == "" || target == acc.SessionName {
		if !rt.Phase.IsRunning() {
			return
		}
		msg := fmt.Sprintf("账号「%s」已运行 %s", acc.DisplayName, core.FormatStopwatch(rt.SessionUptimeSec))
		if rt.CURatePerHour > 0 {
			msg += fmt.Sprintf("，账号用量约 %.2f CU/h", rt.CURatePerHour)
		}
		msg += "。关机后会复查结果，确认前仍可能扣点。"
		primaryLbl := "确认关机止损"
		secondaryLbl := ""
		riskLine, hasRisk, hasDownloadable := sessionStopRiskSummary(acc, rt)
		if hasRisk {
			msg = riskLine + "\n\n" + msg
			primaryLbl = "放弃并立刻关机"
			if hasDownloadable {
				secondaryLbl = "先下载到本机"
			} else if !rt.EffectiveSessionEnableLLM(acc) {
				secondaryLbl = "先打开画布保存"
			}
		}
		s.PresentActionPrompt(&core.UserActionPrompt{
			ID:                  uuid.New().String(),
			Kind:                core.PromptConfirmStop,
			AccountID:           accountID,
			SessionName:         "",
			ExpectedEndpoint:    rt.ActiveEndpoint,
			Title:               fmt.Sprintf("确认关闭当前 %s 云端机器？", rt.ShortGPUName()),
			Message:             msg,
			PrimaryLabel:        primaryLbl,
			SecondaryLabel:      secondaryLbl,
			CancelLabel:         "继续运行",
			HasDownloadableTemp: hasDownloadable,
		})
		return
	}
	s.PresentActionPrompt(&core.UserActionPrompt{
		ID:           uuid.New().String(),
		Kind:         core.PromptConfirmStop,
		AccountID:    accountID,
		SessionName:  target,
		Title:        fmt.Sprintf("确认关闭机器「%s」？", target),
		Message:      fmt.Sprintf("将停止账号「%s」下这台名为 %s 的云端机器并停止扣点。", acc.DisplayName, target),
		PrimaryLabel: "确认关机",
		CancelLabel:  "取消",
	})
}

func (s *Service) RequestWebStopGuide(accountID string, sess core.ColabSessionItem, rateHint string) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	s.mu.RLock()
	driveAuthWaiting := s.actionPrompt != nil && s.actionPrompt.Kind == core.PromptDriveAuth && s.driveAuthResultCh != nil
	s.mu.RUnlock()
	if driveAuthWaiting {
		s.ShowToast("请先完成当前的 Google Drive 授权，再查看手动关机指引")
		return
	}
	hw := strings.TrimSpace(sess.Hardware)
	if hw == "" {
		hw = "云端 GPU"
	}
	spec := hw
	if sh := strings.TrimSpace(sess.Shape); sh != "" {
		spec = fmt.Sprintf("%s · %s", hw, sh)
	}
	machineInfo := spec
	if rh := strings.TrimSpace(rateHint); rh != "" {
		machineInfo = fmt.Sprintf("%s（%s）", spec, rh)
	}
	msg := fmt.Sprintf(
		"实例：%s · 账号：%s\n该实例是在网页端启动的，需去 Colab 网页手动关闭：\n第 1 步：点下方「打开 Colab 网页」，核对页面右上角登录的是上方账号并打开任意笔记本。\n第 2 步：点顶部菜单「代码执行程序 → 管理会话」（Runtime → Manage sessions）。\n第 3 步：核对笔记本名称与显卡型号（%s），点右侧「终止 / TERMINATE」停止扣费。",
		machineInfo,
		driveAuthAccountLabel(acc),
		hw,
	)
	s.PresentActionPrompt(&core.UserActionPrompt{
		ID:           uuid.New().String(),
		Kind:         core.PromptWebStopGuide,
		AccountID:    accountID,
		Title:        fmt.Sprintf("这台 %s 需到 Colab 网页手动关闭", hw),
		Message:      msg,
		PrimaryLabel: "打开 Colab 网页 ↗",
		CancelLabel:  "我知道了",
	})
}

func (s *Service) RequestConfirmStopAll() {
	n := s.TotalManagedRunningSessionCount()
	if n == 0 {
		if orphans := s.TotalOrphanSessionCount(); orphans > 0 {
			s.ShowProblem("需要在网页上关机", fmt.Sprintf("还有 %d 台算力实例在 Colab 网页运行，可能继续扣点。请在网页上手动断开。", orphans))
		}
		return
	}
	_, totalRate := s.TotalBalanceAndRate()
	riskSuffix := s.aggregateManagedStopRisks()
	s.PresentActionPrompt(&core.UserActionPrompt{
		ID:           uuid.New().String(),
		Kind:         core.PromptConfirmStopAll,
		Title:        fmt.Sprintf("确认关闭全部 %d 台运行中的云端机器？", n),
		Message:      fmt.Sprintf("当前所有账号合计消耗约 %.2f CU/h。确认后会先保存工作流，再逐一关闭云端机器。", totalRate) + riskSuffix,
		PrimaryLabel: "全部关机止损",
		CancelLabel:  "先不关",
	})
}

func (s *Service) RequestConfirmRemoveAccount(accountID string) {
	hasPendingInFlight := s.inFlightForAccount(accountID) != nil

	s.mu.RLock()
	idx := s.findAccountIndexLocked(accountID)
	if idx < 0 {
		s.mu.RUnlock()
		return
	}
	acc := s.Settings.Accounts[idx]
	rt := s.Runtime[accountID]
	managedCount := len(managedSessionsForAccountLocked(acc, rt))
	inFlightOrActive := rt.PendingProvisionCheck || rt.QueueInFlight || s.ActiveQueueAccountID == accountID
	s.mu.RUnlock()

	_, hasPendingProvisionDisk := s.getPendingProvision(accountID)
	if inFlightOrActive || hasPendingProvisionDisk {
		s.ShowProblem("暂时无法移除账号", fmt.Sprintf("账号「%s」还有开机申请待核实。请先在 Colab 网页核对运行状态，关机后再移除。", acc.DisplayName))
		return
	}
	if managedCount == 0 && !rt.Phase.IsQueuing() && !rt.Phase.IsBusy() && !hasPendingInFlight {
		s.RemoveAccount(accountID)
		return
	}
	msg := fmt.Sprintf("账号「%s」当前还有 %d 个运行中的云端会话（或正在启动/排队）。直接移除本地配置会导致失去监控与自动关机保护，建议先停机再移除。", acc.DisplayName, managedCount)
	if managedCount == 0 && hasPendingInFlight {
		msg = fmt.Sprintf("账号「%s」上次退出前仍有未核验的云端计费记录，建议先停机核验后再移除，或确认仅移除本地配置。", acc.DisplayName)
	} else if managedCount == 0 {
		msg = fmt.Sprintf("账号「%s」当前正在申请或排队显卡。确认后将取消申请并移除该账号与本地凭据。", acc.DisplayName)
	}
	s.PresentActionPrompt(&core.UserActionPrompt{
		ID:             uuid.New().String(),
		Kind:           core.PromptConfirmRemoveAccount,
		AccountID:      accountID,
		Title:          fmt.Sprintf("账号「%s」尚有活跃任务，如何移除？", acc.DisplayName),
		Message:        msg,
		PrimaryLabel:   "先停机再移除",
		SecondaryLabel: "仅移除本地配置",
		CancelLabel:    "取消",
	})
}

func (s *Service) RequestConfirmQuit(onConfirmedQuit func()) {
	n := s.TotalManagedRunningSessionCount()
	if n == 0 {
		if onConfirmedQuit != nil {
			onConfirmedQuit()
		}
		return
	}
	_, totalRate := s.TotalBalanceAndRate()
	riskSuffix := s.aggregateManagedStopRisks()
	s.mu.Lock()
	s.pendingQuitCallback = onConfirmedQuit
	s.actionPrompt = &core.UserActionPrompt{
		ID:             uuid.New().String(),
		Kind:           core.PromptConfirmQuit,
		Title:          fmt.Sprintf("还有 %d 台云端显卡正在计费，确定退出？", n),
		Message:        fmt.Sprintf("当前消耗约 %.2f CU/h。退出桌面端后，本地空闲自动关机监控将停止（云端将依赖 Colab 官方闲置超时回收）。", totalRate) + riskSuffix,
		PrimaryLabel:   "先全部关机再退出",
		SecondaryLabel: "保持云端运行，仅退出",
		CancelLabel:    "留在后台继续监控",
	}
	s.mu.Unlock()
	s.notifyUI()
}
