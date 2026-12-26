package app

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/colab"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/google/uuid"
)

// Polite Queue, Allocation, Pending Provision Persistence & Error Recovery

func (s *Service) SetProvisionProxyURL(raw string) error {
	normalized, hasAuth, redacted, err := core.ValidateProvisionProxyURL(raw)
	if err != nil {
		return err
	}

	s.mu.RLock()
	prevURL := s.Settings.ProvisionProxyURL
	prevHasAuth := s.Settings.ProvisionProxyHasAuth
	s.mu.RUnlock()

	targetURL, targetHasAuth := redacted, hasAuth
	switch {
	case normalized == "":
		if s.Vault != nil {
			if delErr := s.Vault.DeleteProvisionProxyURL(); delErr != nil {
				return fmt.Errorf("清除钥匙串中的开机代理凭据失败：%w", delErr)
			}
		}
		targetURL, targetHasAuth = "", false
	case hasAuth:
		if s.Vault == nil {
			return fmt.Errorf("系统凭据库不可用，无法安全保存带密码的代理地址")
		}
		if err := s.Vault.SaveProvisionProxyURL(normalized); err != nil {
			return fmt.Errorf("保存代理凭据到钥匙串失败：%w", err)
		}
	case s.Vault != nil:
		if delErr := s.Vault.DeleteProvisionProxyURL(); delErr != nil {
			return fmt.Errorf("清理旧的钥匙串代理凭据失败：%w", delErr)
		}
	}
	s.mu.Lock()
	s.Settings.ProvisionProxyURL = targetURL
	s.Settings.ProvisionProxyHasAuth = targetHasAuth
	s.mu.Unlock()
	if saveErr := s.saveSettingsSnapshotE(); saveErr != nil {
		s.mu.Lock()
		s.Settings.ProvisionProxyURL = prevURL
		s.Settings.ProvisionProxyHasAuth = prevHasAuth
		s.mu.Unlock()
		return fmt.Errorf("保存设置失败：%w", saveErr)
	}
	s.notifyUI()
	return nil
}

func (s *Service) resolveProvisionProxyURL() (string, error) {
	s.mu.RLock()
	displayURL := strings.TrimSpace(s.Settings.ProvisionProxyURL)
	hasAuth := s.Settings.ProvisionProxyHasAuth
	s.mu.RUnlock()
	if displayURL == "" && !hasAuth {
		return "", nil
	}
	if hasAuth {
		if s.Vault == nil {
			return "", fmt.Errorf("未找到钥匙串中的开机代理凭据，请到「设置 → 高级选项」重新保存或清空代理")
		}
		raw, err := s.Vault.LoadProvisionProxyURL()
		if err != nil || strings.TrimSpace(raw) == "" {
			return "", fmt.Errorf("读取钥匙串中的开机代理凭据失败，请到「设置 → 高级选项」重新保存或清空代理")
		}
		return strings.TrimSpace(raw), nil
	}
	return displayURL, nil
}

func (s *Service) recordPendingProvision(p core.PendingProvision) error {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	if s.pendingCorrupt {
		return fmt.Errorf("防重记录文件损坏，请先核实云端状态后再发起新申请")
	}
	if s.pendingProvisions == nil {
		s.pendingProvisions = map[string]core.PendingProvision{}
	}
	next := maps.Clone(s.pendingProvisions)
	p.BaselineEndpoints = slices.Clone(p.BaselineEndpoints)
	next[p.AccountID] = p
	if s.persistChanges && s.pendingProvisionPath != "" {
		if err := core.SavePendingProvisions(s.pendingProvisionPath, next); err != nil {
			return err
		}
	}
	s.pendingProvisions = next
	return nil
}

// clearPendingProvisionIfToken clears a pending provision entry only if its token matches expectedToken
// (or expectedToken == "") AND disk persistence succeeds, keeping memory and disk strictly consistent.
func (s *Service) clearPendingProvisionIfToken(accountID, expectedToken string) error {
	s.pendingMu.Lock()
	var writeErr error
	cleared := false
	if s.pendingProvisions != nil {
		if existing, exists := s.pendingProvisions[accountID]; exists {
			if expectedToken != "" && existing.QueueToken != "" && existing.QueueToken != expectedToken {
				s.pendingMu.Unlock()
				return nil
			}
			next := maps.Clone(s.pendingProvisions)
			delete(next, accountID)
			if s.persistChanges && s.pendingProvisionPath != "" {
				writeErr = core.SavePendingProvisions(s.pendingProvisionPath, next)
			}
			if writeErr == nil {
				s.pendingProvisions = next
				cleared = true
			}
		} else {
			cleared = true
		}
	} else {
		cleared = true
	}
	if writeErr == nil && s.pendingCorrupt && len(s.pendingProvisions) == 0 {
		if s.persistChanges && s.pendingProvisionPath != "" {
			writeErr = core.SavePendingProvisions(s.pendingProvisionPath, nil)
		}
		if writeErr == nil {
			s.pendingCorrupt = false
		}
	}
	s.pendingMu.Unlock()

	if writeErr != nil {
		return writeErr
	}
	if cleared {
		s.mu.Lock()
		if rt, ok := s.Runtime[accountID]; ok && (rt.PendingProvisionCheck || rt.PendingProvisionNote != "") {
			rt.PendingProvisionCheck = false
			rt.PendingProvisionNote = ""
			s.Runtime[accountID] = rt
		}
		s.mu.Unlock()
	}
	return nil
}

func (s *Service) getPendingProvision(accountID string) (core.PendingProvision, bool) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	p, ok := s.pendingProvisions[accountID]
	if ok {
		p.BaselineEndpoints = slices.Clone(p.BaselineEndpoints)
	}
	return p, ok
}

func (s *Service) reconcileStartupPendingProvisions() {
	s.pendingMu.Lock()
	corrupt := s.pendingCorrupt
	ids := make([]string, 0, len(s.pendingProvisions))
	for id := range s.pendingProvisions {
		ids = append(ids, id)
	}
	s.pendingMu.Unlock()
	if corrupt {
		// Never auto-clear a corrupt pending file on startup; wait for user-confirmed manual check.
		return
	}
	for _, id := range ids {
		s.reconcilePendingProvision(id, false)
	}
}

func diffNewEndpoints(sessions []core.ColabSessionItem, baseline []string) []core.ColabSessionItem {
	base := make(map[string]bool, len(baseline))
	for _, ep := range baseline {
		if strings.TrimSpace(ep) != "" {
			base[ep] = true
		}
	}
	var added []core.ColabSessionItem
	for _, sess := range sessions {
		if strings.TrimSpace(sess.Endpoint) != "" && !base[sess.Endpoint] {
			added = append(added, sess)
		}
	}
	return added
}

func clearLastError(rt *core.AccountRuntimeState) {
	rt.LastError = ""
	rt.LastErrorTitle = ""
	rt.LastErrorAction = ""
	rt.LastErrorRaw = ""
}

func (s *Service) setReconcileError(accountID, title, msg, raw string, markPending bool) {
	s.mutateAndNotify(func() {
		rt := s.Runtime[accountID]
		if markPending {
			rt.PendingProvisionCheck = true
		}
		rt.LastErrorTitle = title
		rt.LastError = msg
		rt.LastErrorRaw = raw
		rt.LastErrorAction = "reconcile"
		s.Runtime[accountID] = rt
	})
}

func (s *Service) storeFetchedSessions(accountID string, sessions []core.ColabSessionItem, now time.Time) {
	s.mu.Lock()
	rt := s.Runtime[accountID]
	rt.Sessions = slices.Clone(sessions)
	ts := now
	rt.LastSessionFetchAt = &ts
	s.Runtime[accountID] = rt
	s.mu.Unlock()
}

func isRealRateLimitCooldown(rt core.AccountRuntimeState, now time.Time) bool {
	return rt.QueueCircuitBreakTill != nil && rt.QueueCircuitBreakTill.After(now) &&
		(rt.LastRateLimitCode == "429" || rt.LastRateLimitCode == "ABUSE_BLOCK")
}

func remainingCooldownMinutes(until time.Time) int {
	return max(1, int(time.Until(until).Minutes())+1)
}

func (s *Service) notifyAllocatedAfterCancel(accountID, hw, actionHint string) {
	_ = s.refreshAccount(accountID, true)
	hwLbl := nonEmptyOrDefault(hw, "云端显卡")
	warn := fmt.Sprintf("取消排队时云端已完成 %s 分配（正在计费），未自动部署；如无需使用%s", hwLbl, actionHint)
	s.ShowProblem("取消排队时已开机", warn)
	s.SendNotification("排队已取消，但机器已开机计费", warn, true)
}

func newAllocationHistoryRecord(
	acc core.AccountProfile,
	accountID string,
	startedAt, endedAt time.Time,
	hw string,
	usedFallback, usedStdRAM bool,
	targetsSummary string,
	rounds int,
	tag core.AllocationOutcomeTag,
	detail string,
) core.HistoryRecord {
	downgraded := usedFallback && core.ShouldCrossModelDowngrade(acc, hw)
	return core.HistoryRecord{
		Kind:            core.HistoryKindAllocation,
		AccountID:       accountID,
		AccountName:     acc.DisplayName,
		AccountColor:    acc.ColorTag,
		SessionName:     acc.SessionName,
		StartedAt:       startedAt,
		EndedAt:         &endedAt,
		DurationSec:     max(0, int(endedAt.Sub(startedAt).Seconds())),
		Hardware:        hw,
		HighMem:         core.EffectiveUseHighMem(acc) && !usedStdRAM,
		RecipeLabel:     recipeLabelForSession(acc, downgraded),
		FallbackUsed:    usedFallback,
		ModelDowngraded: downgraded,
		TargetsSummary:  targetsSummary,
		Rounds:          max(1, rounds),
		AllocOutcome:    tag,
		Detail:          detail,
	}
}

// ReconcilePendingProvision performs a serialized read-only session verification for an account with a pending/uncertain provision.
func (s *Service) ReconcilePendingProvision(accountID string) {
	s.reconcilePendingProvision(accountID, true)
}

func (s *Service) reconcilePendingProvision(accountID string, manual bool) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	// Serialize per-account reconciles so repeated clicks never race or clear a newer queue token.
	s.mu.Lock()
	if s.reconciling == nil {
		s.reconciling = map[string]bool{}
	}
	if s.reconciling[accountID] {
		s.mu.Unlock()
		return
	}
	s.reconciling[accountID] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.reconciling, accountID)
		s.mu.Unlock()
	}()

	pending, hasPending := s.getPendingProvision(accountID)
	expectedToken := pending.QueueToken

	ctx, cancel := s.serviceContext()
	defer cancel()
	sessions, err := s.Engine.FetchSessions(ctx, acc)
	if err != nil {
		s.setReconcileError(accountID, "暂无法确认云端状态",
			"未能连上 Google 查询运行中实例（未新扣费）。请检查网络后点「确认状态」重试。", err.Error(), hasPending)
		return
	}

	s.storeFetchedSessions(accountID, sessions, time.Now())

	// Inspect BOTH matching target sessions and any additional newly-appeared [?]/unexpected endpoints
	// so discovering the target never silently hides a co-occurring orphan machine.
	var matchedTarget *core.ColabSessionItem
	var extraAdded []core.ColabSessionItem
	added := sessions
	if hasPending {
		added = diffNewEndpoints(sessions, pending.BaselineEndpoints)
	}
	for i := range sessions {
		if !sessions[i].IsOrphan && sessions[i].Name == acc.SessionName && matchedTarget == nil {
			cp := sessions[i]
			matchedTarget = &cp
		}
	}
	for _, sess := range added {
		if matchedTarget != nil && sess.Endpoint == matchedTarget.Endpoint {
			continue
		}
		if hasPending || sess.IsOrphan {
			extraAdded = append(extraAdded, sess)
		}
	}

	if len(extraAdded) > 0 {
		// Keep PendingProvisionCheck active while newly-appeared untracked/orphan machines exist
		// so a subsequent StartAccountSession never absorbs them into baseline and opens another VM.
		if matchedTarget != nil {
			_ = s.refreshAccount(accountID, true)
		}
		s.setReconcileError(accountID, "发现新增运行中实例（可能正在计费）",
			fmt.Sprintf("云端出现 %d 台未绑定的运行中实例，已暂停新开机防止多扣费。请点「打开 Colab 网页」关闭多余实例后再点「确认状态」。", len(extraAdded)), "", true)
		s.SendNotification("发现新增云端实例（可能正在计费）", "请打开 Colab 网页确认是否需要关闭", true)
		return
	}

	if matchedTarget != nil {
		if err := s.clearPendingProvisionIfToken(accountID, expectedToken); err != nil {
			s.ShowProblemWithDetail("未能清理本地申请记录", "云端算力实例仍在运行并计费。请刷新状态，核对运行中的实例。", err.Error())
		}
		_ = s.refreshAccount(accountID, true)
		s.ShowToast(fmt.Sprintf("已确认：%s 正在云端运行（计费中）", nonEmptyOrDefault(matchedTarget.Hardware, "云端显卡")))
		s.notifyUI()
		return
	}

	// Startup automatic reconcile right after a crash (<3m since submission) must NOT clear the pending lock
	// on a single empty listing because Colab backend provisioning can still complete asynchronously.
	if !manual && hasPending && time.Since(pending.StartedAt) < 3*time.Minute {
		s.setReconcileError(accountID, "上次开机申请刚发出，请再确认一次",
			"云端可能仍在分配算力实例。请稍等片刻点「确认状态」，确认未开机后再重开。", "", true)
		return
	}

	if err := s.clearPendingProvisionIfToken(accountID, expectedToken); err != nil {
		s.setReconcileError(accountID, "本地记录更新失败",
			"云端确认无新开机实例，但更新本地记录失败，请再点一次「确认状态」。", err.Error(), true)
		return
	}
	s.mutateAndNotify(func() {
		cur := s.Runtime[accountID]
		clearLastError(&cur)
		s.Runtime[accountID] = cur
	})
	s.ShowToast("已确认云端无运行实例，可以放心开机")
}

// OpenColabWebForAccount guides users to try the Colab web UI for the exact Google account (`authuser`).
// Safely stops idle/backing-off queues first; refuses to interrupt an in-flight `colab new` reconciliation.
func (s *Service) OpenColabWebForAccount(accountID string) {
	s.mu.RLock()
	rt := s.Runtime[accountID]
	inFlight := rt.QueueInFlight
	isQueuing := rt.Phase.IsQueuing()
	s.mu.RUnlock()

	if isQueuing && inFlight {
		s.ShowProblem("请先确认开机状态", "开机请求已发出，可能开始扣点。请先取消排队并等核对完成后再打开网页。")
		return
	}
	if isQueuing {
		s.CancelQueue(accountID)
	}
	s.OpenColabWebHome(accountID)
	s.ShowToast("已打开对应账号的 Colab 网页版（首次付费账号建议先确认网页协议；在网页开机后本应用会自动显示计费状态）")
}

func (s *Service) StartAccountSession(accountID string) {
	s.mu.Lock()
	accIdx := s.findAccountIndexLocked(accountID)
	if accIdx < 0 || !s.CLIInstalled {
		s.mu.Unlock()
		return
	}
	acc := s.Settings.Accounts[accIdx]
	rt := s.Runtime[accountID]
	if rt.Phase.IsBusy() || rt.Phase.IsRunning() || rt.Phase.IsQueuing() {
		s.mu.Unlock()
		return
	}
	if rt.PendingProvisionCheck {
		s.mu.Unlock()
		s.ShowToast("上次开机申请结果待核实，正在自动核对云端状态以防重复计费…")
		go s.ReconcilePendingProvision(accountID)
		return
	}
	if rt.QueueCircuitBreakTill != nil && rt.QueueCircuitBreakTill.After(time.Now()) {
		remMin := remainingCooldownMinutes(*rt.QueueCircuitBreakTill)
		s.mu.Unlock()
		s.ShowProblem("Google 暂时限制了申请次数", fmt.Sprintf("本次未提交开机申请。请在约 %d 分钟后重试。", remMin))
		return
	}
	if s.ActiveQueueAccountID != "" && s.ActiveQueueAccountID != accountID {
		s.mu.Unlock()
		s.ShowProblem("已有其他账号在申请显卡", "本次未开机，不扣点。请等另一个账号完成排队或状态核对后再试。")
		return
	}
	if s.ActiveQueueAccountID == accountID {
		s.mu.Unlock()
		s.ShowToast("上次申请正在停止并核对是否已开机，请稍候…")
		return
	}
	if compatErr := core.CheckTaskHardwareCompatibility(acc); compatErr != nil {
		s.mu.Unlock()
		s.showProblem(hardwareProblem(acc.ID, compatErr))
		return
	}
	delete(s.skipNextDriveMount, accountID)

	// 开启持续守候时自动补开空闲自动关机，防止半夜抢到后无人看管烧光点数
	needSave := false
	if acc.QueuePersistentMode && !acc.AutoShutdownEnabled {
		acc.AutoShutdownEnabled = true
		if acc.IdleTimeoutMinutes < 5 {
			acc.IdleTimeoutMinutes = 40
		}
		s.Settings.Accounts[accIdx] = acc
		needSave = true
	}

	clearLastError(&rt)
	rt.LastAllocHadShortage = false

	needsDrive := s.needsInteractiveDriveOnStart(acc)
	showPreDrivePrompt := needsDrive && !acc.QueuePersistentMode
	warnPersistentDrive := needsDrive && acc.QueuePersistentMode

	token := uuid.New().String()
	ctx, cancel := context.WithCancel(context.Background())
	targets := core.EffectiveQueueTargets(acc)
	targetsSummary := core.QueueTargetsSummary(targets)
	now := time.Now()
	maxHours := core.EffectivePersistentHours(acc)
	queueMax := core.QueueMaxAttempts
	if acc.QueuePersistentMode {
		queueMax = 0
	}
	s.ActiveQueueAccountID = accountID
	s.activeQueueToken = token
	s.queueCancels[accountID] = queueHandle{
		token:          token,
		cancel:         cancel,
		startedAt:      now,
		targetsSummary: targetsSummary,
		rounds:         1,
	}
	rt.Phase = core.InstancePhase{
		Kind:            core.PhaseQueuing,
		QueueAttempt:    1,
		QueueMax:        queueMax,
		QueuePersistent: acc.QueuePersistentMode,
		QueueMaxHours:   maxHours,
		TargetsSummary:  targetsSummary,
	}
	s.Runtime[accountID] = rt
	s.mu.Unlock()

	if needSave {
		s.saveSettings()
	}
	s.notifyUI()
	if showPreDrivePrompt {
		s.presentDriveAuthPreparingPrompt(acc, true)
	} else if warnPersistentDrive {
		s.ShowToast(driveApprovalNote(acc, false))
	}
	go s.runPoliteQueue(ctx, acc, token)
}

func mapAllocOutcomeTag(outcome core.ProvisionOutcome) core.AllocationOutcomeTag {
	if outcome.Code == "CANCELLED" {
		return core.AllocTagCancelled
	}
	switch outcome.Kind {
	case core.OutcomeAllocated:
		return core.AllocTagSuccess
	case core.OutcomeCapacity503, core.OutcomeBudgetExhausted:
		return core.AllocTagShortage
	case core.OutcomeRateLimited:
		return core.AllocTagRateLimited
	default:
		return core.AllocTagError
	}
}

func isHardwareFromOption(hardware string, opt core.AcceleratorOption) bool {
	hwNorm := core.NormalizeHardwareKey(hardware)
	hwRaw := strings.ToUpper(strings.TrimSpace(hardware))
	for _, pt := range opt.ProbeTargets() {
		ptNorm := core.NormalizeHardwareKey(pt.Display)
		if hwNorm != "" && ptNorm != "" && hwNorm == ptNorm {
			return true
		}
		if hwRaw != "" && (strings.EqualFold(hwRaw, pt.Display) || (pt.Value != "" && strings.EqualFold(hwRaw, pt.Value))) {
			return true
		}
	}
	return false
}

func isFallbackAllocation(hardware string, allocatedOpt core.AcceleratorOption, attempt int, primaryTargets []core.AcceleratorOption, fbEnabled bool, fbAfter int, fbTarget core.AcceleratorOption) bool {
	if !fbEnabled || attempt <= max(1, fbAfter) {
		return false
	}
	if allocatedOpt != "" {
		if slices.Contains(primaryTargets, allocatedOpt) {
			return false
		}
		return allocatedOpt == fbTarget
	}
	for _, pt := range primaryTargets {
		if pt == fbTarget || isHardwareFromOption(hardware, pt) {
			return false
		}
	}
	return isHardwareFromOption(hardware, fbTarget)
}

func (s *Service) isQueueTokenOwnerLocked(accountID, token string) bool {
	h, ok := s.queueCancels[accountID]
	return ok && h.token == token
}

func (s *Service) isQueueCancellingLocked(accountID, token string) bool {
	h, ok := s.queueCancels[accountID]
	return ok && h.token == token && h.cancelling
}

func (s *Service) markQueueAllocLoggedLocked(accountID, token string) bool {
	h, ok := s.queueCancels[accountID]
	if !ok || h.token != token || h.allocLogged {
		return false
	}
	h.allocLogged = true
	s.queueCancels[accountID] = h
	return true
}

func (s *Service) reconcileUncertainProvision(
	acc core.AccountProfile,
	token string,
	baselineEndpoints []string,
	wasUserCancel bool,
	origOutcome core.ProvisionOutcome,
	attempt int,
	primaryTargets []core.AcceleratorOption,
	fbEnabled bool,
	fbAfter int,
	fbTarget core.AcceleratorOption,
	usedStdRAM bool,
	allocatedOpt core.AcceleratorOption,
	logQueueOnce func(hw string, usedFallback, usedStdRAM bool, tag core.AllocationOutcomeTag, detail string),
) {
	delays := s.reconcileDelays
	if delays == nil {
		delays = core.QueueUncertainReconcileDelays
	}
	// Use a dedicated bounded context decoupled from the (possibly cancelled) queue ctx.
	recCtx, cancelRec := s.serviceContext()
	defer cancelRec()

	for idx, waitDur := range delays {
		detail := fmt.Sprintf("正在确认云端是否已开机（第 %d/%d 次）…", idx+1, len(delays))
		if waitDur > 0 {
			detail = fmt.Sprintf("%ds 后再次确认云端是否已开机（第 %d/%d 次）…", max(1, int(waitDur.Seconds())), idx+1, len(delays))
		}
		s.mutateAndNotify(func() {
			if s.isQueueTokenOwnerLocked(acc.ID, token) {
				c := s.Runtime[acc.ID]
				c.Phase.Detail = detail
				s.Runtime[acc.ID] = c
			}
		})
		if waitDur > 0 {
			select {
			case <-time.After(waitDur):
			case <-recCtx.Done():
				return
			}
		}

		sessions, err := s.Engine.FetchSessions(recCtx, acc)
		if err != nil {
			continue
		}
		s.storeFetchedSessions(acc.ID, sessions, time.Now())

		added := diffNewEndpoints(sessions, baselineEndpoints)
		var matchedTargets []core.ColabSessionItem
		var strangers []core.ColabSessionItem
		for _, sess := range added {
			if !sess.IsOrphan && sess.Name == acc.SessionName {
				matchedTargets = append(matchedTargets, sess)
			} else {
				strangers = append(strangers, sess)
			}
		}

		// Single unambiguous target machine newly online.
		if len(matchedTargets) == 1 && len(strangers) == 0 {
			sess := matchedTargets[0]
			_ = s.clearPendingProvisionIfToken(acc.ID, token)
			hwLbl := nonEmptyOrDefault(sess.Hardware, "云端显卡")
			// Re-check cancellation right before dispatching post-allocation deployment so a CancelQueue
			// clicked during the 30s/90s reconcile wait can NEVER trigger auto-deployment.
			s.mu.RLock()
			cancelledDuringReconcile := wasUserCancel || s.isQueueCancellingLocked(acc.ID, token) || !s.isQueueTokenOwnerLocked(acc.ID, token)
			s.mu.RUnlock()
			if cancelledDuringReconcile {
				logQueueOnce(hwLbl, false, usedStdRAM, core.AllocTagSuccess, "取消排队时云端已完成开机")
				s.notifyAllocatedAfterCancel(acc.ID, hwLbl, "请立即关机止损")
				return
			}
			usedFallback := isFallbackAllocation(hwLbl, allocatedOpt, attempt, primaryTargets, fbEnabled, fbAfter, fbTarget)
			detail := fmt.Sprintf("第 %d 轮核账确认已抢到 %s", attempt, hwLbl)
			if usedFallback {
				detail += "（保底显卡）"
			}
			logQueueOnce(hwLbl, usedFallback, usedStdRAM, core.AllocTagSuccess, detail)
			s.handlePostAllocation(acc, hwLbl, usedFallback, usedStdRAM, allocatedOpt)
			return
		}

		// New orphan `[?]` or multiple/unexpected new endpoints appeared: surface billing risk immediately,
		// KEEP PendingProvisionCheck active so the next attempt cannot silently absorb the orphan as baseline.
		if len(added) > 0 {
			outcome := core.ProvisionOutcome{
				Kind:    core.OutcomeUncertain,
				Code:    "ORPHAN_OR_UNEXPECTED_SESSION",
				Message: fmt.Sprintf("发现 %d 台新增云端实例（可能正在计费），已停止排队。请点「打开 Colab 网页」检查后再点「确认状态」。", len(added)),
			}
			logQueueOnce("", false, false, core.AllocTagError, outcome.Message)
			s.handleProvisionFailure(acc, outcome)
			s.mu.Lock()
			c := s.Runtime[acc.ID]
			c.PendingProvisionCheck = true
			c.LastErrorAction = "reconcile"
			s.Runtime[acc.ID] = c
			s.mu.Unlock()
			s.notifyUI()
			return
		}
	}

	// Still no reliable evidence after 3 bounded checks: keep pending check active so user never fires blind duplicates.
	s.mu.RLock()
	finalCancelled := wasUserCancel || s.isQueueCancellingLocked(acc.ID, token) || !s.isQueueTokenOwnerLocked(acc.ID, token)
	s.mu.RUnlock()
	if finalCancelled {
		logQueueOnce("", false, false, core.AllocTagCancelled, "排队取消，待确认状态")
		s.mu.Lock()
		rt := s.Runtime[acc.ID]
		rt.Phase = core.InstancePhase{Kind: core.PhaseOffline}
		rt.PendingProvisionCheck = true
		rt.PendingProvisionNote = "取消时刚发出申请，暂未查到新实例。为防延迟开机扣费，请稍后点「确认状态」再重开。"
		rt.LastErrorTitle = "已取消排队，请确认云端未开机"
		rt.LastError = rt.PendingProvisionNote
		rt.LastErrorAction = "reconcile"
		s.Runtime[acc.ID] = rt
		s.mu.Unlock()
		s.notifyUI()
		return
	}

	out := origOutcome
	if strings.TrimSpace(out.Message) == "" {
		out.Message = "开机结果暂未确认（已暂停重试防重复扣费）。请稍后点「确认状态」检查。"
	}
	out.Kind = core.OutcomeUncertain
	logQueueOnce(out.Hardware, false, false, core.AllocTagError, out.Message)
	s.handleProvisionFailure(acc, out)
}

func (s *Service) runPoliteQueue(ctx context.Context, acc core.AccountProfile, token string) {
	startedAt := time.Now()
	pruned := map[string]bool{}
	roundsCompleted := 0
	lastTargetsSummary := core.QueueTargetsSummary(core.EffectiveQueueTargets(acc))
	lastAttemptWasDefinite503 := false
	baselineSet := map[string]bool{}
	var baselineEndpoints []string

	recordBaseline := func(sessions []core.ColabSessionItem) {
		for _, sess := range sessions {
			ep := strings.TrimSpace(sess.Endpoint)
			if ep != "" && !baselineSet[ep] {
				baselineSet[ep] = true
				baselineEndpoints = append(baselineEndpoints, ep)
			}
		}
	}

	logQueueOnce := func(hw string, usedFallback, usedStdRAM bool, tag core.AllocationOutcomeTag, detail string) {
		s.mu.Lock()
		canLog := s.markQueueAllocLoggedLocked(acc.ID, token)
		s.mu.Unlock()
		if !canLog {
			return
		}
		s.recordHistory(newAllocationHistoryRecord(acc, acc.ID, startedAt, time.Now(), hw, usedFallback, usedStdRAM, lastTargetsSummary, roundsCompleted, tag, detail))
	}

	failQueue := func(outcome core.ProvisionOutcome, tag core.AllocationOutcomeTag) {
		logQueueOnce(outcome.Hardware, false, false, tag, outcome.Message)
		s.handleProvisionFailure(acc, outcome)
	}

	claimRunningSession := func(sessions []core.ColabSessionItem) bool {
		for _, sess := range sessions {
			if !sess.IsOrphan && sess.Name == acc.SessionName {
				s.mu.RLock()
				stillOwned := s.isQueueTokenOwnerLocked(acc.ID, token) && !s.isQueueCancellingLocked(acc.ID, token)
				s.mu.RUnlock()
				if !stillOwned || ctx.Err() != nil {
					go s.refreshAccount(acc.ID, true)
					return true
				}
				logQueueOnce(sess.Hardware, false, false, core.AllocTagSuccess, "检测到目标会话已在线")
				s.handlePostAllocation(acc, sess.Hardware, false, false, "")
				return true
			}
		}
		return false
	}

	defer func() {
		s.mu.Lock()
		if s.activeQueueToken == token {
			s.ActiveQueueAccountID = ""
			s.activeQueueToken = ""
		}
		if s.isQueueTokenOwnerLocked(acc.ID, token) {
			delete(s.queueCancels, acc.ID)
			cur := s.Runtime[acc.ID]
			cur.QueueInFlight = false
			if cur.Phase.IsQueuing() {
				cur.Phase = core.InstancePhase{Kind: core.PhaseOffline}
			}
			s.Runtime[acc.ID] = cur
		}
		s.mu.Unlock()
		s.notifyUI()
	}()

	for attempt := 1; ; attempt++ {
		if latest, ok := s.accountByID(acc.ID); ok {
			acc = latest
		}
		maxHours := core.EffectivePersistentHours(acc)
		if !acc.QueuePersistentMode && attempt > core.QueueMaxAttempts {
			return
		}
		deadline := startedAt.Add(core.QueueMaxTotalWait)
		queueMax := core.QueueMaxAttempts
		if acc.QueuePersistentMode {
			deadline = startedAt.Add(time.Duration(maxHours) * time.Hour)
			queueMax = 0
		}

		if ctx.Err() != nil {
			logQueueOnce("", false, false, core.AllocTagCancelled, "排队已取消")
			return
		}

		// Pre-flight session check: mandatory on round 1 or after stale/non-503 window;
		// reuses fresh session (<=5m) & usage (<=15m) snapshots across consecutive definite 503 rounds.
		s.mu.RLock()
		rtSnap := s.Runtime[acc.ID]
		lastSessAt := rtSnap.LastSessionFetchAt
		lastUsageAt := rtSnap.LastUsageFetchAt
		cachedSessions := slices.Clone(rtSnap.Sessions)
		s.mu.RUnlock()

		needSessionCheck := attempt == 1 || !lastAttemptWasDefinite503 || lastSessAt == nil || time.Since(*lastSessAt) >= core.QueueSessionReuseWindow
		needUsageCheck := lastUsageAt == nil || time.Since(*lastUsageAt) >= core.QueueUsageReuseWindow
		cachedActiveAssignments := rtSnap.ActiveAssignments

		if needSessionCheck {
			var preUsage *colab.UsageSnapshot
			var sessions []core.ColabSessionItem
			var sessErr error
			if needUsageCheck {
				preUsage, sessions, sessErr = s.Engine.FetchUsageAndSessions(ctx, acc)
				if sessErr != nil && preUsage == nil {
					// `usage` failed independently; still attempt strict `sessions` verification.
					sessions, sessErr = s.Engine.FetchSessions(ctx, acc)
				}
			} else {
				sessions, sessErr = s.Engine.FetchSessions(ctx, acc)
				// Cross-check contradiction if cached usage still claims ActiveAssignments > 0 while sessions is empty.
				if sessErr == nil && len(sessions) == 0 && cachedActiveAssignments > 0 {
					preUsage, sessions, sessErr = s.Engine.FetchUsageAndSessions(ctx, acc)
				}
			}
			if ctx.Err() != nil {
				logQueueOnce("", false, false, core.AllocTagCancelled, "排队已取消")
				return
			}
			if sessErr != nil {
				if isRefreshAuthError(sessErr.Error()) {
					failQueue(core.ProvisionOutcome{
						Kind:      core.OutcomeAuthError,
						Code:      "AUTH",
						Message:   "Google 登录已过期（未扣费），请点「重新授权」登录后再开机。",
						RawDetail: sessErr.Error(),
					}, core.AllocTagError)
					return
				}
				failQueue(core.ProvisionOutcome{
					Kind:      core.OutcomeUncertain,
					Code:      "PREFLIGHT_SESSIONS_FAILED",
					Message:   "尚未提交开机申请。请刷新状态后再试。",
					RawDetail: sessErr.Error(),
				}, core.AllocTagError)
				return
			}
			effectiveActiveAssignments := cachedActiveAssignments
			if preUsage != nil {
				effectiveActiveAssignments = preUsage.ActiveAssignments
			}
			if effectiveActiveAssignments > 0 && len(sessions) == 0 {
				failQueue(core.ProvisionOutcome{
					Kind:    core.OutcomeUncertain,
					Code:    "SESSION_COUNT_MISMATCH",
					Message: fmt.Sprintf("账号显示已有 %d 台实例在计费，但列表暂未刷出。请点「打开 Colab 网页」或「确认状态」核实。", effectiveActiveAssignments),
				}, core.AllocTagError)
				return
			}

			recordBaseline(sessions)
			if claimRunningSession(sessions) {
				return
			}

			now := time.Now()
			s.mu.Lock()
			if cur, ok := s.Runtime[acc.ID]; ok && !cur.Phase.IsRunning() {
				cur.Sessions = slices.Clone(sessions)
				tsSess := now
				cur.LastSessionFetchAt = &tsSess
				if preUsage != nil {
					cur.CUBalance = preUsage.Balance
					cur.CURatePerHour = preUsage.RatePerHour
					cur.ActiveAssignments = preUsage.ActiveAssignments
					tsUsage := now
					cur.LastUsageFetchAt = &tsUsage
				}
				s.Runtime[acc.ID] = cur
			}
			updatedAcc, needSave := s.syncEligibleAcceleratorsLocked(acc.ID, preUsage)
			if needSave {
				acc = updatedAcc
			}
			s.mu.Unlock()
			if needSave {
				s.saveSettings()
			}
		} else {
			// Reusing fresh session snapshot: still check if a background refresh already spotted our live target session!
			recordBaseline(cachedSessions)
			if claimRunningSession(cachedSessions) {
				return
			}
		}

		if compatErr := core.CheckTaskHardwareCompatibility(acc); compatErr != nil {
			s.mu.RLock()
			owned := s.isQueueTokenOwnerLocked(acc.ID, token)
			s.mu.RUnlock()
			if owned {
				failQueue(core.ProvisionOutcome{
					Kind:    core.OutcomeUnsupportedTier400,
					Code:    "INCOMPATIBLE_HARDWARE",
					Message: compatErr.Error(),
				}, core.AllocTagError)
			}
			return
		}

		proxyURL, proxyErr := s.resolveProvisionProxyURL()
		if proxyErr != nil {
			failQueue(core.ProvisionOutcome{
				Kind:    core.OutcomePreSubmitError,
				Code:    "PROXY_ERROR",
				Message: proxyErr.Error(),
			}, core.AllocTagError)
			return
		}

		primaryTargets := core.EffectiveQueueTargets(acc)
		fbEnabled, fbAfter, fbTarget := core.EffectiveFallback(acc)
		roundAccs := core.QueueTargetsForRoundWithAllowed(attempt, primaryTargets, fbEnabled, fbAfter, fbTarget, acc.EffectiveQueueableAccelerators())
		lastTargetsSummary = core.QueueTargetsSummary(roundAccs)
		roundsCompleted = attempt
		var probeTargets []core.ProbeTarget
		for _, a := range roundAccs {
			for _, pt := range a.ProbeTargets() {
				if pt.Value == "" || !pruned[strings.ToUpper(pt.Value)] {
					probeTargets = append(probeTargets, pt)
				}
			}
		}
		if len(probeTargets) == 0 {
			s.mu.RLock()
			owned := s.isQueueTokenOwnerLocked(acc.ID, token)
			s.mu.RUnlock()
			if owned {
				failQueue(core.ProvisionOutcome{
					Kind:    core.OutcomeUnsupportedTier400,
					Code:    "NO_SUPPORTED_TARGET",
					Message: "当前顺位里的显卡均暂无配额，可切换到「省点模式 (L4)」或「智能挑卡」再试",
				}, core.AllocTagError)
			}
			return
		}

		s.mu.Lock()
		if !s.isQueueTokenOwnerLocked(acc.ID, token) || s.isQueueCancellingLocked(acc.ID, token) {
			s.mu.Unlock()
			return
		}
		h := s.queueCancels[acc.ID]
		h.rounds = attempt
		h.targetsSummary = lastTargetsSummary
		s.queueCancels[acc.ID] = h
		cur := s.Runtime[acc.ID]
		if cur.QueueStartedAt.IsZero() {
			cur.QueueStartedAt = startedAt
		}
		cur.LastUnexpectedStopMsg = ""
		cur.QueueInFlight = true
		cur.Phase = core.InstancePhase{
			Kind:            core.PhaseQueuing,
			QueueAttempt:    attempt,
			QueueMax:        queueMax,
			QueuePersistent: acc.QueuePersistentMode,
			QueueMaxHours:   maxHours,
			TargetsSummary:  lastTargetsSummary,
		}
		s.Runtime[acc.ID] = cur
		s.mu.Unlock()
		s.notifyUI()

		submittedAnyNew := false
		res := s.Engine.ProvisionSessionWithOptions(ctx, acc, colab.ProvisionOptions{
			OverrideTargets: probeTargets,
			Deadline:        &deadline,
			InterTargetDelay: func() time.Duration {
				return core.InterTargetDelay(rand.Float64())
			},
			OnProgress: func(msg string) {
				s.mu.Lock()
				if s.isQueueTokenOwnerLocked(acc.ID, token) && !s.isQueueCancellingLocked(acc.ID, token) {
					c := s.Runtime[acc.ID]
					c.Phase.Detail = msg
					s.Runtime[acc.ID] = c
				}
				s.mu.Unlock()
				s.notifyUI()
			},
			ProxyURL:             proxyURL,
			StepTimeout:          s.provisionStepTimeout,
			MinBudget:            s.provisionMinBudget,
			PreSubmitRetryDelays: s.preSubmitRetryDelays,
			BeforeAttempt: func(target core.ProbeTarget, _ bool) error {
				err := s.recordPendingProvision(core.PendingProvision{
					AccountID:         acc.ID,
					SessionName:       acc.SessionName,
					QueueToken:        token,
					TargetDisplay:     target.Display,
					StartedAt:         time.Now(),
					BaselineEndpoints: slices.Clone(baselineEndpoints),
				})
				if err == nil {
					submittedAnyNew = true
				}
				return err
			},
			OnDefiniteNoAlloc: func() {
				_ = s.clearPendingProvisionIfToken(acc.ID, token)
			},
		})

		_, stillPending := s.getPendingProvision(acc.ID)
		s.mu.Lock()
		owned := s.isQueueTokenOwnerLocked(acc.ID, token)
		wasCancelling := s.isQueueCancellingLocked(acc.ID, token)
		// Keep QueueInFlight=true if we are about to enter bounded reconciliation so CancelQueue
		// clicked during reconciliation CANNOT prematurely unlock the queue or allow a duplicate start.
		willReconcile := res.Outcome.Kind == core.OutcomeUncertain
		if !willReconcile && (!owned || wasCancelling || ctx.Err() != nil) && submittedAnyNew && stillPending {
			willReconcile = true
		}
		if owned && !willReconcile {
			c := s.Runtime[acc.ID]
			c.QueueInFlight = false
			s.Runtime[acc.ID] = c
		}
		s.mu.Unlock()

		for v := range res.UnsupportedValues {
			pruned[v] = true
		}

		if res.Outcome.Kind == core.OutcomeAllocated {
			_ = s.clearPendingProvisionIfToken(acc.ID, token)
			if !owned || wasCancelling || ctx.Err() != nil {
				// Queue was cancelled while `colab new` was in flight: sync live instance so billing is visible, but skip auto-deploy.
				logQueueOnce(res.Outcome.Hardware, false, res.UsedStandardRAM, core.AllocTagSuccess, "取消排队时云端已完成开机")
				s.notifyAllocatedAfterCancel(acc.ID, res.Outcome.Hardware, "请点击关机止损")
				return
			}
			usedFallback := isFallbackAllocation(res.Outcome.Hardware, res.AllocatedOption, attempt, primaryTargets, fbEnabled, fbAfter, fbTarget)
			detail := fmt.Sprintf("第 %d 轮抢到 %s", attempt, res.Outcome.Hardware)
			if usedFallback {
				detail += "（保底显卡）"
			}
			if res.UsedStandardRAM && res.AllocatedOption != core.AccA100Std {
				detail += "（标准系统内存）"
			}
			logQueueOnce(res.Outcome.Hardware, usedFallback, res.UsedStandardRAM, core.AllocTagSuccess, detail)
			s.handlePostAllocation(acc, res.Outcome.Hardware, usedFallback, res.UsedStandardRAM, res.AllocatedOption)
			return
		}

		if willReconcile {
			s.reconcileUncertainProvision(
				acc, token, baselineEndpoints, wasCancelling || ctx.Err() != nil, res.Outcome,
				attempt, primaryTargets, fbEnabled, fbAfter, fbTarget, res.UsedStandardRAM, res.AllocatedOption, logQueueOnce,
			)
			return
		}

		if !owned || wasCancelling || ctx.Err() != nil {
			logQueueOnce("", false, false, core.AllocTagCancelled, "排队已取消")
			return
		}

		// 遇 429 / abusive / 401 / 403 / 真多机 412 / 代理或提交前故障 / 预算耗尽立即停手
		if res.Outcome.Kind != core.OutcomeCapacity503 {
			lastAttemptWasDefinite503 = false
			failQueue(res.Outcome, mapAllocOutcomeTag(res.Outcome))
			return
		}

		lastAttemptWasDefinite503 = true
		if latest, ok := s.accountByID(acc.ID); ok {
			acc = latest
			maxHours = core.EffectivePersistentHours(acc)
			if acc.QueuePersistentMode {
				queueMax = 0
			} else {
				queueMax = core.QueueMaxAttempts
			}
		}

		delay, ok := core.NextQueueDelayForMode(attempt, startedAt, time.Now(), rand.Float64(), acc.QueuePersistentMode, maxHours)
		if !ok {
			msg := fmt.Sprintf("已达 %d 轮 / %d 分钟排队上限，暂未拿到目标卡", core.QueueMaxAttempts, int(core.QueueMaxTotalWait.Minutes()))
			if acc.QueuePersistentMode {
				msg = fmt.Sprintf("已达 %d 小时持续守候上限（共试 %d 轮），暂未拿到目标卡", maxHours, attempt)
			}
			failQueue(core.ProvisionOutcome{Kind: core.OutcomeBudgetExhausted, Message: msg}, core.AllocTagShortage)
			return
		}
		nextAt := time.Now().Add(delay)
		s.mu.Lock()
		if !s.isQueueTokenOwnerLocked(acc.ID, token) || s.isQueueCancellingLocked(acc.ID, token) {
			s.mu.Unlock()
			return
		}
		c := s.Runtime[acc.ID]
		c.Phase = core.InstancePhase{
			Kind:            core.PhaseQueuing,
			QueueAttempt:    attempt,
			QueueMax:        queueMax,
			QueuePersistent: acc.QueuePersistentMode,
			QueueMaxHours:   maxHours,
			NextRetryAt:     &nextAt,
			TargetsSummary:  lastTargetsSummary,
		}
		s.Runtime[acc.ID] = c
		s.mu.Unlock()
		s.notifyUI()

		select {
		case <-time.After(delay):
		case <-ctx.Done():
			logQueueOnce("", false, false, core.AllocTagCancelled, "排队已取消")
			return
		}
	}
}

func (s *Service) CancelQueue(accountID string) {
	s.mu.Lock()
	h, hasHandle := s.queueCancels[accountID]
	inFlight := s.Runtime[accountID].QueueInFlight

	// If a `colab new` subprocess is currently in flight, keep queue ownership locked
	// until the worker finishes cancellation + bounded reconciliation so the user cannot fire a duplicate.
	if hasHandle && inFlight {
		h.cancelling = true
		s.queueCancels[accountID] = h
		rt := s.Runtime[accountID]
		rt.Phase.Detail = "正在停止排队并核对本次申请是否已开机…"
		rt.Phase.NextRetryAt = nil
		s.Runtime[accountID] = rt
		s.mu.Unlock()
		if h.cancel != nil {
			h.cancel()
		}
		s.notifyUI()
		s.ShowToast("正在停止排队并核对本次申请结果，请稍候…")
		return
	}

	var cancelRec *core.HistoryRecord
	if hasHandle && !h.allocLogged {
		h.allocLogged = true
		var acc core.AccountProfile
		if idx := s.findAccountIndexLocked(accountID); idx >= 0 {
			acc = s.Settings.Accounts[idx]
		}
		endedAt := time.Now()
		startedAt := h.startedAt
		if startedAt.IsZero() {
			startedAt = endedAt
		}
		targetsSummary := h.targetsSummary
		if targetsSummary == "" && acc.ID != "" {
			targetsSummary = core.QueueTargetsSummary(core.EffectiveQueueTargets(acc))
		}
		rec := newAllocationHistoryRecord(acc, accountID, startedAt, endedAt, "", false, false, targetsSummary, h.rounds, core.AllocTagCancelled, "用户手动取消排队")
		cancelRec = &rec
	}
	delete(s.queueCancels, accountID)
	if s.ActiveQueueAccountID == accountID {
		s.ActiveQueueAccountID = ""
		s.activeQueueToken = ""
	}
	rt := s.Runtime[accountID]
	rt.QueueInFlight = false
	if rt.Phase.IsQueuing() {
		rt.Phase = core.InstancePhase{Kind: core.PhaseOffline}
		s.Runtime[accountID] = rt
	}
	delete(s.skipNextDriveMount, accountID)
	s.clearDriveAuthPromptLocked(accountID)
	s.mu.Unlock()

	if cancelRec != nil {
		s.recordHistory(*cancelRec)
	}
	if h.cancel != nil {
		h.cancel()
	}
	s.notifyUI()
	s.ShowToast("已取消排队")
}

type provisionFailureMeta struct{ title, notifyTitle, action string }

var provisionFailureTable = map[core.ProvisionOutcomeKind]provisionFailureMeta{
	core.OutcomeRateLimited:        {"请求较频繁，暂停申请保护账号", "请求较频繁，已暂停自动申请", "rate_limited"},
	core.OutcomePrecondition412:    {"已有运行中的算力实例", "开机未成功：已有实例在运行", "stop_existing"},
	core.OutcomeAuthError:          {"Google 登录已过期", "开机未成功：登录已过期", "reauth"},
	core.OutcomeUnsupportedTier400: {"当前账号暂不支持所选显卡", "开机未成功：不支持所选显卡", "retry"},
	core.OutcomeBudgetExhausted:    {"排队结束，暂未抢到目标显卡", "排队结束，暂未抢到显卡", "retry"},
	core.OutcomeCapacity503:        {"目标显卡暂时没货", "目标显卡暂时没货", "retry"},
	core.OutcomeUncertain:          {"连接中断，请确认云端是否已开机", "开机状态待确认", "reconcile"},
	core.OutcomeTransientError:     {"暂时无法确认是否已开机", "开机状态待确认", "reconcile"},
	core.OutcomePreSubmitError:     {"网络连接失败，申请未发出", "开机未成功：网络连接失败", "retry"},
}

func (s *Service) handleProvisionFailure(acc core.AccountProfile, outcome core.ProvisionOutcome) {
	if outcome.Code == "CANCELLED" {
		return
	}
	meta := provisionFailureMeta{"开机未成功", "开机未成功", "retry"}
	if mapped, ok := provisionFailureTable[outcome.Kind]; ok {
		meta = mapped
	}
	if outcome.Kind == core.OutcomePreSubmitError && outcome.Code == "PROXY_ERROR" {
		meta = provisionFailureMeta{"连不上开机代理，申请未发出", "开机代理连接失败", "open_settings"}
	}
	if outcome.Code == "PREFLIGHT_SESSIONS_FAILED" {
		meta = provisionFailureMeta{"暂时查不到云端状态", "暂时查不到云端状态", "refresh"}
	}
	problem := Problem{Title: meta.title, Message: outcome.Message, AccountID: acc.ID, RawDetail: outcome.RawDetail}
	if outcome.Code == "INCOMPATIBLE_HARDWARE" {
		if conflict := core.CheckTaskHardwareCompatibility(acc); conflict != nil {
			problem = hardwareProblem(acc.ID, conflict)
		}
	}

	_, hasPending := s.getPendingProvision(acc.ID)

	s.mu.Lock()
	rt := s.Runtime[acc.ID]
	rt.Phase = core.InstancePhase{Kind: core.PhaseOffline}
	rt.LastError = problem.Message
	rt.LastErrorTitle = problem.Title
	rt.LastErrorAction = meta.action
	rt.LastErrorRaw = outcome.RawDetail
	rt.LastAllocHadShortage = outcome.Kind == core.OutcomeCapacity503 || outcome.Kind == core.OutcomeBudgetExhausted
	if outcome.Kind == core.OutcomeUncertain && hasPending {
		rt.PendingProvisionCheck = true
		rt.PendingProvisionNote = "刚才申请时连接中断，已停止重试防重复扣费。请点「确认状态」或去 Colab 网页检查。"
	}
	needSave := false
	if outcome.Kind == core.OutcomeRateLimited {
		coolDur := min(core.QueueMaxRetryAfterCooldown, max(core.QueueCircuitBreakerCooldown, outcome.RetryAfter))
		until := time.Now().Add(coolDur)
		rt.QueueCircuitBreakTill = &until
		rt.LastRateLimitCode = outcome.Code
		if s.Settings.QueueCooldownsByAccount == nil {
			s.Settings.QueueCooldownsByAccount = map[string]time.Time{}
		}
		s.Settings.QueueCooldownsByAccount[acc.ID] = until
		needSave = true
	}
	s.Runtime[acc.ID] = rt
	delete(s.skipNextDriveMount, acc.ID)
	s.clearDriveAuthPromptLocked(acc.ID)
	s.mu.Unlock()
	if needSave {
		s.saveSettings()
	}
	s.notifyUI()

	if outcome.Kind == core.OutcomePrecondition412 {
		go s.refreshAccount(acc.ID, true)
	}

	s.showProblem(problem)
	s.SendNotification(meta.notifyTitle, nonEmptyOrDefault(outcome.Message, "请打开主控制台查看详细原因"), true)
}

func (s *Service) ClearCooldown(accountID string) {
	s.mu.Lock()
	rt := s.Runtime[accountID]
	if isRealRateLimitCooldown(rt, time.Now()) {
		remMin := remainingCooldownMinutes(*rt.QueueCircuitBreakTill)
		s.mu.Unlock()
		s.ShowProblem("暂时无法跳过等待", fmt.Sprintf("Google 限制了申请次数。请在约 %d 分钟后重试。", remMin))
		return
	}
	rt.QueueCircuitBreakTill = nil
	rt.LastRateLimitCode = ""
	clearLastError(&rt)
	rt.LastAllocHadShortage = false
	s.Runtime[accountID] = rt
	if s.Settings.QueueCooldownsByAccount != nil {
		delete(s.Settings.QueueCooldownsByAccount, accountID)
	}
	s.mu.Unlock()
	s.saveSettings()
	s.notifyUI()
	s.ShowToast("已解除等待状态，现在可以直接重试")
}

func (s *Service) ClearAccountError(accountID string) {
	s.mutateAndNotify(func() {
		rt := s.Runtime[accountID]
		clearLastError(&rt)
		rt.LastAllocHadShortage = false
		rt.LastUnexpectedStopMsg = ""
		s.Runtime[accountID] = rt
	})
}

func (s *Service) ClearUnexpectedStopNotice(accountID string) {
	s.mutateAndNotify(func() {
		rt := s.Runtime[accountID]
		rt.LastUnexpectedStopMsg = ""
		s.Runtime[accountID] = rt
	})
}

func (s *Service) ResetAccountToRecommendedDefaults(accountID string) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	fresh := core.NewDefaultAccountProfile(acc.DisplayName, acc.Email, acc.Tier, acc.AuthMode)
	fresh.ID = acc.ID
	fresh.ColorTag = acc.ColorTag
	fresh.SessionName = acc.SessionName
	fresh.CCSwitchProviderID = acc.CCSwitchProviderID
	fresh.CCSwitchName = acc.CCSwitchName
	s.UpdateAccount(fresh)
	// Do NOT bypass active real 429 / abuse cooldown when resetting account defaults.
	s.mu.RLock()
	inRealRateLimit := isRealRateLimitCooldown(s.Runtime[accountID], time.Now())
	s.mu.RUnlock()
	if !inRealRateLimit {
		s.ClearCooldown(accountID)
	}
	s.ShowToast("已恢复小白推荐默认配置（H3 Flash 极速版 · 智能挑卡 · 自动存片关机）")
}

func (s *Service) SwitchToLightGGUFAndStart(accountID string) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	acc.H3Variant = core.H3VariantFlashGGUF
	s.UpdateAccount(acc)
	s.ClearAccountError(accountID)
	s.DeployNow(accountID)
}
