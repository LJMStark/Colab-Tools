package app

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/updater"
	"github.com/google/uuid"
)

const (
	defaultUpdateCheckInitDelay = 8 * time.Second
	defaultUpdateCheckInterval  = 12 * time.Hour
)

type upgradeHandoverTunnelTask struct {
	endpoint string
	port     int
}

func (s *Service) updateClientLocked() *updater.Client {
	if s.UpdateClient != nil {
		return s.UpdateClient
	}
	return &updater.Client{}
}

// LoadUpgradeHandover atomically claims and consumes any unexpired one-shot upgrade_handover.json
// written right before an in-app restart upgrade. Must be called only after single-instance lock is acquired.
func (s *Service) LoadUpgradeHandover() {
	h := updater.ConsumeUpgradeHandover(updater.UpgradeHandoverPath(), time.Now())
	if h == nil || len(h.Accounts) == 0 {
		return
	}
	s.mu.Lock()
	if s.upgradeHandover == nil {
		s.upgradeHandover = map[string]updater.UpgradeHandoverAccount{}
	}
	for _, item := range h.Accounts {
		if strings.TrimSpace(item.AccountID) == "" {
			continue
		}
		s.upgradeHandover[item.AccountID] = item
	}
	s.mu.Unlock()
}

func (s *Service) startUpdateCheckLoop() {
	initDelay := s.updateCheckInitDelay
	if initDelay <= 0 {
		initDelay = defaultUpdateCheckInitDelay
	}
	interval := s.updateCheckInterval
	if interval <= 0 {
		interval = defaultUpdateCheckInterval
	}
	go func() {
		select {
		case <-s.stopLoops:
			return
		case <-time.After(initDelay):
		}
		s.mu.RLock()
		autoCheck := s.Settings.AutoCheckUpdates
		s.mu.RUnlock()
		if autoCheck {
			s.CheckForUpdates(false)
		}
		tk := time.NewTicker(interval)
		defer tk.Stop()
		for {
			select {
			case <-s.stopLoops:
				return
			case <-tk.C:
				s.mu.RLock()
				enabled := s.Settings.AutoCheckUpdates
				s.mu.RUnlock()
				if enabled {
					s.CheckForUpdates(false)
				}
			}
		}
	}()
}

// CheckForUpdates checks GitHub Releases for a newer macOS release matching the host architecture.
func (s *Service) CheckForUpdates(manual bool) {
	s.mu.Lock()
	if s.UpdateChecking || s.UpdateInstalling {
		s.mu.Unlock()
		return
	}
	s.UpdateChecking = true
	if manual {
		s.UpdateError = ""
	}
	cli := s.updateClientLocked()
	s.mu.Unlock()
	s.notifyUI()

	ctx, cancel := s.serviceContext()
	defer cancel()
	info, hasUpdate, err := cli.CheckLatest(ctx, AppVersion)
	now := time.Now()

	var saveSnap *core.AppSettings
	var toast string

	s.mu.Lock()
	s.UpdateChecking = false
	if s.UpdateInstalling {
		s.mu.Unlock()
		s.notifyUI()
		return
	}
	s.LastUpdateCheckAt = &now
	if err != nil {
		s.UpdateError = err.Error()
		if manual {
			toast = "检查更新失败：" + err.Error()
		}
		s.mu.Unlock()
		s.notifyUI()
		if toast != "" {
			s.ShowToast(toast)
		}
		return
	}

	s.UpdateError = ""
	if hasUpdate && info != nil {
		if !manual && s.Settings.SkippedUpdateVersion == info.Version {
			s.AvailableUpdate = nil
		} else {
			cp := *info
			s.AvailableUpdate = &cp
			if manual && s.Settings.SkippedUpdateVersion == info.Version {
				s.Settings.SkippedUpdateVersion = ""
				snap := s.cloneSettingsLocked()
				saveSnap = &snap
			}
			if manual {
				toast = fmt.Sprintf("发现新版本 v%s，点击顶部升级条即可重启更新", info.Version)
			}
		}
	} else {
		s.AvailableUpdate = nil
		if manual {
			toast = fmt.Sprintf("当前已是最新版本 v%s", AppVersion)
		}
	}
	s.mu.Unlock()

	if saveSnap != nil {
		s.saveSettingsSnapshot(*saveSnap)
	}
	s.notifyUI()
	if toast != "" {
		s.ShowToast(toast)
	}
}

// SkipAvailableUpdate persists the currently advertised version as skipped so background checks hide its banner.
func (s *Service) SkipAvailableUpdate() {
	s.mu.Lock()
	if s.AvailableUpdate == nil || s.UpdateInstalling {
		s.mu.Unlock()
		return
	}
	ver := s.AvailableUpdate.Version
	s.Settings.SkippedUpdateVersion = ver
	s.AvailableUpdate = nil
	snap := s.cloneSettingsLocked()
	s.mu.Unlock()

	s.saveSettingsSnapshot(snap)
	s.notifyUI()
	s.ShowToast(fmt.Sprintf("已跳过 v%s，后续可在「设置」中随时重新检查", ver))
}

func (s *Service) hasActiveStoppingLocked() (bool, string) {
	var names []string
	for _, acc := range s.Settings.Accounts {
		rt := s.Runtime[acc.ID]
		if rt.Phase.Kind == core.PhaseStopping || s.stoppingSessions[acc.ID] {
			names = append(names, acc.DisplayName)
		}
	}
	if len(names) == 0 {
		return false, ""
	}
	return true, strings.Join(names, "、")
}

// HasRiskyUpgradeActivity reports whether restarting now would interrupt active queuing, provisioning,
// stopping/billing protection, Drive mount authorization, or deployment.
func (s *Service) HasRiskyUpgradeActivity() (bool, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var reasons []string
	for _, acc := range s.Settings.Accounts {
		rt := s.Runtime[acc.ID]
		switch {
		case rt.Phase.Kind == core.PhaseStopping || s.stoppingSessions[acc.ID]:
			reasons = append(reasons, fmt.Sprintf("%s 正在关机止损（切勿打断以防云端继续计费）", acc.DisplayName))
		case rt.Phase.Kind == core.PhaseQueuing:
			reasons = append(reasons, fmt.Sprintf("%s 正在排队抢卡", acc.DisplayName))
		case rt.Phase.Kind == core.PhaseStarting:
			reasons = append(reasons, fmt.Sprintf("%s 正在申请开机", acc.DisplayName))
		case rt.DeployRunning || rt.DeployPreLaunch:
			reasons = append(reasons, fmt.Sprintf("%s 正在部署云端环境", acc.DisplayName))
		case s.driveMountCancels[acc.ID].cancel != nil:
			reasons = append(reasons, fmt.Sprintf("%s 正在挂载 Google Drive", acc.DisplayName))
		}
	}
	if s.actionPrompt != nil && s.actionPrompt.Kind == core.PromptDriveAuth {
		reasons = append(reasons, "正在等待 Google Drive 授权确认")
	}
	if len(reasons) == 0 {
		return false, ""
	}
	return true, strings.Join(reasons, "；")
}

// RequestInstallUpdate starts the verified in-place macOS upgrade, or prompts first if risky tasks are in flight.
func (s *Service) RequestInstallUpdate() {
	s.mu.RLock()
	if s.AvailableUpdate == nil || s.UpdateInstalling {
		s.mu.RUnlock()
		return
	}
	info := *s.AvailableUpdate
	driveAuthActive := s.actionPrompt != nil && s.actionPrompt.Kind == core.PromptDriveAuth
	stoppingActive, stoppingNames := s.hasActiveStoppingLocked()
	s.mu.RUnlock()

	// Never overwrite an active Drive auth prompt (which would signal false on driveAuthResultCh)
	if driveAuthActive {
		s.ShowToast("正在等待 Google Drive 授权，请先完成或跳过授权后再点击升级")
		return
	}
	// Never interrupt an in-flight stop/billing-protection operation
	if stoppingActive {
		s.ShowToast(fmt.Sprintf("%s 正在关机止损中，请等待关机确认完成后再升级", stoppingNames))
		return
	}

	if risky, reason := s.HasRiskyUpgradeActivity(); risky {
		s.PresentActionPrompt(&core.UserActionPrompt{
			ID:           uuid.New().String(),
			Kind:         core.PromptConfirmUpgrade,
			Title:        fmt.Sprintf("确认现在重启升级到 v%s？", info.Version),
			Message:      fmt.Sprintf("检测到当前有进行中的任务：%s。\n\n继续升级会重启本软件并中断上述排队或部署步骤（已稳定运行中的云端机器不会被关机）。建议等当前步骤完成后再升级，或点击下方强制立即升级。", reason),
			PrimaryLabel: "仍要重启升级",
			CancelLabel:  "暂缓升级",
		})
		return
	}

	go s.performUpdateInstall()
}

func (s *Service) prepareUpgradeHandoverAndFlush(targetVersion string) (string, error) {
	if err := s.flushInFlightSessions(); err != nil {
		return "", fmt.Errorf("保存运行中会话账本失败：%w", err)
	}

	s.mu.RLock()
	var items []updater.UpgradeHandoverAccount
	for _, acc := range s.Settings.Accounts {
		rt := s.Runtime[acc.ID]
		if !rt.Phase.IsRunning() || strings.TrimSpace(rt.ActiveEndpoint) == "" {
			continue
		}
		sessionRecipe, _, _, sessionEnableLLM := rt.EffectiveSessionState(acc)
		isVideo := !sessionEnableLLM && (rt.SessionIsVideoComfy || sessionRecipe.IsVideoComfy())
		localPort := 0
		if rt.ActiveSSHTunnelPort != nil {
			localPort = *rt.ActiveSSHTunnelPort
		}
		items = append(items, updater.UpgradeHandoverAccount{
			AccountID:    acc.ID,
			Endpoint:     rt.ActiveEndpoint,
			LocalSSHPort: localPort,
			WasSSHTunnel: rt.SSHTunnelActive && localPort > 0,
			IsVideoComfy: isVideo,
			IsLLMProxy:   sessionEnableLLM,
		})
	}
	s.mu.RUnlock()

	if len(items) == 0 {
		return "", nil
	}
	now := time.Now()
	handover := updater.UpgradeHandover{
		CreatedAt:     now,
		ExpiresAt:     now.Add(updater.UpgradeHandoverTTL),
		FromVersion:   AppVersion,
		TargetVersion: targetVersion,
		Accounts:      items,
	}
	path := updater.UpgradeHandoverPath()
	if err := updater.SaveUpgradeHandover(path, handover); err != nil {
		return "", fmt.Errorf("写入热升级交接快照失败：%w", err)
	}
	return path, nil
}

func (s *Service) performUpdateInstall() {
	s.mu.Lock()
	if s.AvailableUpdate == nil || s.UpdateInstalling {
		s.mu.Unlock()
		return
	}
	info := *s.AvailableUpdate
	installer := s.UpdateInstaller
	cli := s.updateClientLocked()
	s.UpdateInstalling = true
	s.UpdateProgress = 0.02
	s.UpdateError = ""
	s.UpdateStatusText = "正在校验安装环境…"
	s.mu.Unlock()
	s.notifyUI()

	failInstall := func(msg string, showManualGuide bool) {
		s.mu.Lock()
		s.UpdateInstalling = false
		s.UpdateProgress = 0
		s.UpdateStatusText = ""
		s.UpdateError = msg
		s.mu.Unlock()
		s.notifyUI()

		if showManualGuide {
			s.PresentActionPrompt(&core.UserActionPrompt{
				ID:           uuid.New().String(),
				Kind:         core.PromptUpdateManualGuide,
				Title:        "当前位置无法自动替换更新",
				Message:      msg,
				URL:          updater.SafeReleasePageURL(info.HTMLURL),
				PrimaryLabel: "打开 GitHub 下载页",
				CancelLabel:  "关闭",
			})
			return
		}
		s.ShowToast("自动升级失败：" + msg)
	}

	setStage := func(progress float64, text string) {
		s.mu.Lock()
		s.UpdateProgress = progress
		s.UpdateStatusText = text
		s.mu.Unlock()
		s.notifyUI()
	}

	onProgress := func(downloaded, total int64) {
		if total <= 0 {
			setStage(0.35, fmt.Sprintf("正在下载 v%s…", info.Version))
			return
		}
		ratio := float64(downloaded) / float64(total)
		if ratio < 0 {
			ratio = 0
		}
		if ratio > 1 {
			ratio = 1
		}
		setStage(0.05+ratio*0.80, fmt.Sprintf("正在下载 v%s（%.0f%%）…", info.Version, ratio*100))
	}

	ctx, cancel := s.serviceContext()
	defer cancel()

	var currentAppPath, newAppPath, workDir string
	if installer != nil {
		setStage(0.15, fmt.Sprintf("正在下载并校验 v%s…", info.Version))
		if err := installer(ctx, info, onProgress); err != nil {
			failInstall(err.Error(), false)
			return
		}
	} else {
		var err error
		currentAppPath, err = updater.CheckInstallTargetWritable("")
		if err != nil {
			failInstall(err.Error(), true)
			return
		}
		setStage(0.06, fmt.Sprintf("正在下载 v%s…", info.Version))
		var zipPath string
		zipPath, workDir, err = cli.DownloadAndVerifySHA256(ctx, info, onProgress)
		if err != nil {
			failInstall(err.Error(), false)
			return
		}
		setStage(0.90, "正在解压并校验代码签名与架构…")
		newAppPath, err = updater.ExtractAndVerifyAppBundle(ctx, zipPath, workDir, updater.DefaultBundleID, info.Version, currentAppPath)
		if err != nil {
			_ = os.RemoveAll(workDir)
			failInstall(err.Error(), false)
			return
		}
	}

	// Re-check before irreversible exit so an in-flight stop/billing-protection initiated during download is never cut off.
	s.mu.RLock()
	stoppingActive, stoppingNames := s.hasActiveStoppingLocked()
	s.mu.RUnlock()
	if stoppingActive {
		if workDir != "" {
			_ = os.RemoveAll(workDir)
		}
		failInstall(fmt.Sprintf("%s 正在关机止损，已暂缓本次重启以防云端漏关机；待停机完成后可再次点升级", stoppingNames), false)
		return
	}

	setStage(0.96, "正在保存运行状态并准备重启…")
	handoverPath, hErr := s.prepareUpgradeHandoverAndFlush(info.Version)
	if hErr != nil {
		if workDir != "" {
			_ = os.RemoveAll(workDir)
		}
		failInstall(hErr.Error()+"（已保留当前运行进程与本地通道）", false)
		return
	}

	if installer == nil {
		if err := updater.LaunchReplaceHelper(os.Getpid(), currentAppPath, newAppPath, workDir, handoverPath); err != nil {
			if handoverPath != "" {
				_ = os.Remove(handoverPath)
			}
			if workDir != "" {
				_ = os.RemoveAll(workDir)
			}
			failInstall(err.Error(), false)
			return
		}
	}

	setStage(1.0, fmt.Sprintf("v%s 已就绪，正在重启升级…", info.Version))
	s.mu.RLock()
	quitFn := s.OnRequestUpgradeQuit
	s.mu.RUnlock()
	if quitFn != nil {
		quitFn()
		return
	}
	s.Shutdown()
}

func (s *Service) handlePostTelemetryHandover(acc core.AccountProfile, expectedEndpoint string) {
	var reconnectPort int
	var checkLLM bool

	s.mu.Lock()
	rt := s.Runtime[acc.ID]
	if task, ok := s.pendingHandoverTunnel[acc.ID]; ok {
		if rt.ActiveEndpoint != task.endpoint {
			delete(s.pendingHandoverTunnel, acc.ID)
			delete(s.handoverTunnelInFlight, acc.ID)
		} else if rt.Phase.IsRunning() && rt.ActiveEndpoint == expectedEndpoint && rt.ServerHealthy && !rt.DeployRunning && !rt.IsFreeRuntimeRestricted(acc) {
			if s.handoverTunnelInFlight[acc.ID] != task.endpoint {
				if s.handoverTunnelInFlight == nil {
					s.handoverTunnelInFlight = map[string]string{}
				}
				s.handoverTunnelInFlight[acc.ID] = task.endpoint
				reconnectPort = task.port
			}
		}
	}
	if llmEP, ok := s.pendingHandoverLLMKey[acc.ID]; ok {
		if rt.ActiveEndpoint != llmEP {
			delete(s.pendingHandoverLLMKey, acc.ID)
		} else if rt.Phase.IsRunning() && rt.ActiveEndpoint == expectedEndpoint && rt.ServerHealthy && rt.PublicURL != "" {
			checkLLM = true
		}
	}
	s.mu.Unlock()

	if reconnectPort > 0 {
		go func(accountID, ep string, port int) {
			ok := s.ReconnectSSHTunnelSilently(accountID, ep, port)
			s.mu.Lock()
			if s.handoverTunnelInFlight[accountID] == ep {
				delete(s.handoverTunnelInFlight, accountID)
			}
			if ok {
				if t, exists := s.pendingHandoverTunnel[accountID]; exists && t.endpoint == ep {
					delete(s.pendingHandoverTunnel, accountID)
				}
			}
			s.mu.Unlock()
		}(acc.ID, expectedEndpoint, reconnectPort)
	}
	if checkLLM {
		go func(account core.AccountProfile, ep string) {
			ctx, cancel := s.serviceContext()
			defer cancel()
			hasKey := false
			if key, err := s.Vault.LoadLLMAPIKey(account.ID); err == nil && strings.TrimSpace(key) != "" {
				hasKey = true
			} else if fetched := s.Engine.FetchRemoteAPIKeySafely(ctx, account); fetched != "" {
				if s.Vault.SaveLLMAPIKey(account.ID, fetched) == nil {
					hasKey = true
				}
			}
			// Silently refresh enabled IDE clients if they have not been synced in this new process yet
			if hasKey {
				s.SyncAllEnabledClients(account.ID, true)
			}
			s.mu.Lock()
			if curEP, exists := s.pendingHandoverLLMKey[account.ID]; exists && curEP == ep {
				delete(s.pendingHandoverLLMKey, account.ID)
			}
			s.mu.Unlock()
		}(acc, expectedEndpoint)
	}
}
