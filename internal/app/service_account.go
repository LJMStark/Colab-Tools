package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/colab"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/doctor"
	"github.com/LJMStark/Colab-Tools/internal/integrations"
	"github.com/google/uuid"
)

// Navigation, Environment Doctor, Account Import & OAuth

func (s *Service) SetSection(sec MainSection) {
	s.mutateAndNotify(func() {
		s.SelectedSection = sec
		s.ShowingOnboarding = false
	})
}

func (s *Service) ReopenOnboarding() {
	s.mutateAndNotify(func() {
		s.ShowingOnboarding = true
		s.OnboardingStep = 1
	})
	go s.RefreshEnvironmentCheck()
}

func (s *Service) CompleteOnboarding() {
	s.mu.Lock()
	s.Settings.HasCompletedOnboarding = true
	s.ShowingOnboarding = false
	s.SelectedSection = SectionHome
	s.mu.Unlock()
	s.saveSettings()
	s.notifyUI()
}

func (s *Service) RefreshClientDetection() {
	snap := integrations.DetectInstalledTools()
	s.mutateAndNotify(func() { s.ClientDetection = snap })
}

func (s *Service) RefreshEnvironmentCheck() {
	s.mu.Lock()
	if s.IsCheckingEnv {
		s.mu.Unlock()
		return
	}
	s.IsCheckingEnv = true
	s.mu.Unlock()
	s.notifyUI()

	rep := doctor.Inspect(context.Background(), s.OSRunner)

	s.mu.Lock()
	s.EnvReport = rep
	s.CLIInstalled = rep.ColabInstalled
	s.IsCheckingEnv = false
	s.mu.Unlock()
	s.notifyUI()
}

func (s *Service) InstallColabCLIAutomatically() {
	s.mu.Lock()
	if s.IsInstallingCLI || s.IsCancellingCLIInstall {
		s.mu.Unlock()
		return
	}
	method := s.EnvReport.RecommendedMethod
	token := uuid.New().String()
	ctx, cancel := context.WithCancel(context.Background())
	s.cliInstallToken = token
	s.cliInstallCancel = cancel
	s.IsInstallingCLI = true
	s.IsCancellingCLIInstall = false
	s.CLIInstallError = ""
	s.CLIInstallLogs = []string{"正在准备安装：" + method.DisplayTitle() + "…"}
	s.mu.Unlock()
	s.notifyUI()

	go func() {
		res := doctor.InstallColabCLI(ctx, s.OSRunner, method, 0, func(line string) {
			s.mu.Lock()
			if s.cliInstallToken != token {
				s.mu.Unlock()
				return
			}
			s.CLIInstallLogs = append(s.CLIInstallLogs, line)
			if len(s.CLIInstallLogs) > 300 {
				s.CLIInstallLogs = s.CLIInstallLogs[len(s.CLIInstallLogs)-300:]
			}
			s.mu.Unlock()
			s.notifyUI()
		})

		s.mu.Lock()
		if s.cliInstallToken != token {
			s.mu.Unlock()
			return
		}
		s.IsInstallingCLI = false
		s.IsCancellingCLIInstall = false
		s.cliInstallCancel = nil
		s.cliInstallToken = ""
		s.EnvReport = res.Report
		s.CLIInstalled = res.Report.ColabInstalled
		emptyAcc := len(s.Settings.Accounts) == 0
		if res.Succeeded {
			s.CLIInstallError = ""
		} else {
			s.CLIInstallError = res.Message
		}
		s.mu.Unlock()

		if res.Succeeded || ctx.Err() != nil {
			s.ShowToast(res.Message)
		} else {
			s.ShowProblemWithDetail("安装未完成", "本次未开机，不扣点。请检查网络后点「重新安装」。", res.Message)
		}
		if res.Succeeded && emptyAcc {
			_ = s.TryImportSystemDefaultAccount()
		}
	}()
}

func (s *Service) CancelCLIInstall() {
	s.mu.Lock()
	if !s.IsInstallingCLI || s.IsCancellingCLIInstall {
		s.mu.Unlock()
		return
	}
	s.IsCancellingCLIInstall = true
	s.CLIInstallLogs = append(s.CLIInstallLogs, "[正在终止安装进程组，请稍候…]")
	cancel := s.cliInstallCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.notifyUI()
}

// inferInitialTierNote picks a non-authoritative display tier note when the user did not manually pick one.
// Hardware eligibility always comes from server-reported eligibleGpus/eligibleTpus when present.
func inferInitialTierNote(usage *colab.UsageSnapshot) core.SubscriptionTier {
	if usage == nil {
		return core.TierAIPro
	}
	elig := usage.EligibleAccelerators
	if slices.Contains(elig, core.AccG4) || slices.Contains(elig, core.AccH100) {
		if usage.Balance > 700 {
			return core.TierAIUltra
		}
		return core.TierColabProPlus
	}
	if slices.ContainsFunc(elig, func(a core.AcceleratorOption) bool {
		return a == core.AccA100High || a == core.AccA100Std || a == core.AccA100 || a == core.AccL4
	}) {
		return core.TierAIPro
	}
	if usage.Balance <= 0.01 {
		return core.TierFree
	}
	return core.TierAIPro
}

func applyInitialEligibility(acc *core.AccountProfile, usage *colab.UsageSnapshot) bool {
	if usage == nil || !usage.EligibleKnown {
		return false
	}
	acc.EligibleAccelerators = slices.Clone(usage.EligibleAccelerators)
	switch {
	case acc.HasHighTierGPU():
		acc.PreferredAccelerator = core.AccAutoBest
	case acc.IsFreeOnly():
		acc.PreferredAccelerator = core.AccT4
	default:
		acc.PreferredAccelerator = core.AccAutoPro
	}
	acc.HighMem = acc.SupportsHighMem()
	return true
}

func (s *Service) selectExistingAccountByEmailLocked(normEmail string, matchEmptyDefault bool) (string, bool) {
	for _, existing := range s.Settings.Accounts {
		if strings.ToLower(strings.TrimSpace(existing.Email)) == normEmail ||
			(matchEmptyDefault && existing.AuthMode == core.AuthSystemDefaultOAuth2 && existing.Email == "") {
			s.Settings.SelectedAccountID = existing.ID
			return existing.ID, true
		}
	}
	return "", false
}

func (s *Service) selectExistingAccountByEmail(normEmail string) bool {
	s.mu.Lock()
	id, ok := s.selectExistingAccountByEmailLocked(normEmail, false)
	s.mu.Unlock()
	if !ok {
		return false
	}
	s.saveSettings()
	s.RefreshAccount(id, true, true)
	return true
}

func seedInitialRuntimeFromUsage(usage *colab.UsageSnapshot, sessions []core.ColabSessionItem, now time.Time) core.AccountRuntimeState {
	rt := core.NewAccountRuntimeState()
	if usage != nil {
		rt.CUBalance = usage.Balance
		rt.CURatePerHour = usage.RatePerHour
		rt.ActiveAssignments = usage.ActiveAssignments
		rt.Sessions = slices.Clone(sessions)
		ts := now
		rt.LastUsageFetchAt = &ts
		tsSess := now
		rt.LastSessionFetchAt = &tsSess
	}
	return rt
}

// TryImportSystemDefaultAccount is serialized and re-deduplicated before append to prevent duplicate configs on double-click.
func (s *Service) TryImportSystemDefaultAccount() bool {
	s.mu.Lock()
	if !s.CLIInstalled || s.IsImportingDefault {
		s.mu.Unlock()
		return false
	}
	s.IsImportingDefault = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.IsImportingDefault = false
		s.mu.Unlock()
		s.notifyUI()
	}()

	probe := core.NewDefaultAccountProfile("默认账号", "", core.TierColabPro, core.AuthSystemDefaultOAuth2)
	who, ok := s.Engine.Whoami(context.Background(), probe)
	if !ok {
		return false
	}
	normEmail := strings.ToLower(strings.TrimSpace(who.Email))

	if s.selectExistingAccountByEmail(normEmail) {
		return true
	}

	usage, sessions, sessErr := s.Engine.FetchUsageAndSessions(context.Background(), probe)
	if sessErr != nil {
		sessions = nil
	}
	tier := inferInitialTierNote(usage)
	name := strings.Split(who.Email, "@")[0]
	if name == "" {
		name = "主账号"
	}
	detected := core.NewDefaultAccountProfile(name, who.Email, tier, core.AuthSystemDefaultOAuth2)
	detected.TierUserConfirmed = false
	if applyInitialEligibility(&detected, usage) {
		detected.Sanitize()
	}
	for _, sess := range sessions {
		if !sess.IsOrphan {
			detected.SessionName = core.SanitizeSessionName(sess.Name)
			break
		}
	}

	s.mu.Lock()
	if existingID, ok := s.selectExistingAccountByEmailLocked(normEmail, true); ok {
		s.mu.Unlock()
		s.saveSettings()
		s.RefreshAccount(existingID, true, true)
		return true
	}
	s.Settings.Accounts = append(s.Settings.Accounts, detected)
	s.Settings.SelectedAccountID = detected.ID
	s.Runtime[detected.ID] = seedInitialRuntimeFromUsage(usage, sessions, time.Now())
	s.mu.Unlock()
	s.saveSettings()

	s.RefreshAccount(detected.ID, true, true)
	s.ShowToast("已导入默认账号：" + detected.DisplayName)
	return true
}

// Official OAuth2 Multi-Account Binding

func (s *Service) BeginOAuthFlow() (string, error) {
	ticket, err := s.Engine.BeginOfficialOAuthFlow(context.Background())
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.pendingOAuth = ticket
	s.mu.Unlock()
	s.openURL(ticket.AuthURL)
	return ticket.AuthURL, nil
}

func (s *Service) CompleteOAuthFlow(displayName string, tier core.SubscriptionTier, authCode string) error {
	s.mu.RLock()
	ticket := s.pendingOAuth
	s.mu.RUnlock()
	if ticket == nil {
		return fmt.Errorf("请先点击「打开 Google 授权页」获取授权码")
	}
	credJSON, err := s.Engine.CompleteOfficialOAuthFlow(context.Background(), ticket, authCode)
	if err != nil {
		return err
	}

	userPickedTier := tier != ""
	initTier := tier
	if initTier == "" {
		initTier = core.TierAIPro
	}
	acc := core.NewDefaultAccountProfile(strings.TrimSpace(displayName), "", initTier, core.AuthIsolatedVaultADC)
	acc.TierUserConfirmed = userPickedTier
	if err := s.Vault.SaveADCCredentials(acc.ID, credJSON); err != nil {
		return err
	}
	if who, ok := s.Engine.Whoami(context.Background(), acc); ok {
		acc.Email = who.Email
		if strings.TrimSpace(displayName) == "" {
			acc.DisplayName = strings.Split(who.Email, "@")[0]
		}
	}
	var initUsage *colab.UsageSnapshot
	var initSessions []core.ColabSessionItem
	if usage, sessions, uErr := s.Engine.FetchUsageAndSessions(context.Background(), acc); uErr == nil && usage != nil {
		initUsage = usage
		initSessions = sessions
		applyInitialEligibility(&acc, usage)
		if !userPickedTier {
			acc.Tier = inferInitialTierNote(usage)
		}
		acc.Sanitize()
	}

	s.mu.Lock()
	s.pendingOAuth = nil
	s.Settings.Accounts = append(s.Settings.Accounts, acc)
	s.Settings.SelectedAccountID = acc.ID
	s.Runtime[acc.ID] = seedInitialRuntimeFromUsage(initUsage, initSessions, time.Now())
	s.mu.Unlock()
	s.saveSettings()

	go s.RefreshAccount(acc.ID, true, true)
	s.ShowToast("账号已安全绑定：" + acc.DisplayName)
	return nil
}

// Refresh & Account Polling

func (s *Service) RefreshAllAccounts(force, silent bool) {
	s.mu.Lock()
	if !s.CLIInstalled {
		s.mu.Unlock()
		return
	}
	if !force && time.Since(s.lastManualFetch) < time.Duration(s.Settings.ManualRefreshDebounceSec)*time.Second {
		s.mu.Unlock()
		return
	}
	s.lastManualFetch = time.Now()
	accounts := s.cloneAccountsLocked()
	s.mu.Unlock()

	updated := 0
	for i, acc := range accounts {
		if i > 0 {
			time.Sleep(1500 * time.Millisecond)
		}
		if s.refreshAccountWithMode(acc.ID, false, silent) {
			updated++
		}
	}
	if !silent && updated == len(accounts) && updated > 0 {
		s.ShowToast("已刷新全部账号状态")
	} else if !silent && updated > 0 {
		s.ShowToast(fmt.Sprintf("已更新 %d/%d 个账号，其他账号保留上次状态。", updated, len(accounts)))
	}
}

func (s *Service) RefreshAccount(accountID string, _, silent bool) {
	_ = s.refreshAccountWithMode(accountID, false, silent)
}

func (s *Service) refreshAccount(accountID string, settleBusy bool) bool {
	return s.refreshAccountWithMode(accountID, settleBusy, false)
}

func isRefreshAuthError(raw string) bool {
	low := strings.ToLower(raw)
	for _, kw := range []string{
		"to authorize colab-cli", "could not read the oauth token", "no valid default credentials",
		"invalid_grant", "reauthenticate", "unauthorized", "authentication failed",
		"token has been expired", "401 ", "账号授权异常",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func (s *Service) refreshAccountWithMode(accountID string, settleBusy, silent bool) bool {
	s.mu.Lock()
	if s.refreshing[accountID] {
		s.mu.Unlock()
		return false
	}
	idx := s.findAccountIndexLocked(accountID)
	if idx < 0 {
		s.mu.Unlock()
		return false
	}
	acc := s.Settings.Accounts[idx]
	s.refreshing[accountID] = true
	rtInit := s.ensureRuntimeLocked(accountID)
	firstFetch := rtInit.LastUsageFetchAt == nil
	rtInit.UsageFetching = true
	s.Runtime[accountID] = rtInit
	s.mu.Unlock()
	if firstFetch {
		s.notifyUI()
	}
	defer func() {
		s.mutateAndNotify(func() {
			delete(s.refreshing, accountID)
			if cur, ok := s.Runtime[accountID]; ok {
				cur.UsageFetching = false
				s.Runtime[accountID] = cur
			}
		})
	}()

	usage, sessions, err := s.Engine.FetchUsageAndSessions(context.Background(), acc)
	now := time.Now()
	inFlight := s.inFlightForAccount(accountID)

	s.mu.Lock()
	if cur, exists := s.Runtime[accountID]; !exists || !sameSession(cur, rtInit) {
		s.mu.Unlock()
		return false
	}
	if err != nil {
		rt := s.ensureRuntimeLocked(accountID)
		rt.UsageFetching = false
		errRaw := strings.TrimSpace(err.Error())
		isAuth := isRefreshAuthError(errRaw)
		// A poll must not replace the action or diagnostics for a pending operation.
		show := !silent || isAuth || rt.LastUsageFetchAt == nil
		if show && !rt.PendingProvisionCheck && (rt.LastError == "" || rt.LastErrorAction == "refresh") {
			rt.LastErrorRaw = errRaw
			if isAuth {
				rt.LastErrorTitle = "Google 登录已过期"
				rt.LastError = "已有实例可能仍在计费。请重新授权后查看。"
				rt.LastErrorAction = "reauth"
			} else {
				rt.LastErrorTitle = "账号状态暂未更新"
				rt.LastError = "暂时查不到云端状态。刷新不会开机或关机。"
				if rt.LastUsageFetchAt != nil {
					rt.LastError = "已保留上次状态。刷新不会开机或关机。"
				}
				rt.LastErrorAction = "refresh"
			}
		}
		s.Runtime[accountID] = rt
		s.mu.Unlock()
		return false
	}
	updatedAcc, needSave := s.syncEligibleAcceleratorsLocked(accountID, usage)
	if needSave {
		acc = updatedAcc
	}
	primaryEndpoint, isRunning, closedRec, nextInFlight := s.applyServerSnapshotLocked(accountID, acc, usage, sessions, inFlight, now, settleBusy, "")
	s.mu.Unlock()
	if needSave {
		s.saveSettings()
	}

	s.commitSnapshotHistory(acc, closedRec, nextInFlight, true)

	if isRunning {
		s.fetchAndApplyTelemetry(acc, primaryEndpoint)
		s.handlePostTelemetryHandover(acc, primaryEndpoint)
	}
	return true
}
