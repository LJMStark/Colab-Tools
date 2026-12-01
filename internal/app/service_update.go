package app

import (
	"context"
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
	stageRetryCooldown          = 1 * time.Hour
)

func sameReleaseAsset(a, b updater.ReleaseInfo) bool {
	return a.Version == b.Version &&
		a.AssetName == b.AssetName &&
		a.SHA256 == b.SHA256 &&
		a.DownloadURL == b.DownloadURL
}

func stagedFilesPresent(st *stagedUpdate) bool {
	if st == nil {
		return false
	}
	if st.CustomPrepared {
		return true
	}
	if st.WorkDir == "" || st.NewAppPath == "" {
		return false
	}
	if _, err := os.Stat(st.WorkDir); err != nil {
		return false
	}
	if _, err := os.Stat(st.NewAppPath); err != nil {
		return false
	}
	return true
}

type upgradeHandoverTunnelTask struct {
	endpoint string
	port     int
}

type stagedUpdate struct {
	Info           updater.ReleaseInfo
	CurrentAppPath string
	NewAppPath     string
	WorkDir        string
	CustomPrepared bool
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
// When a newer version is found and auto-update is enabled (or triggered manually), it silently stages
// (downloads + SHA-256 + zip safety + codesign/BundleID/arch verify) in the background so the top-right
// button flips cleanly to "重启以安装更新" without blocking dialogs.
func (s *Service) CheckForUpdates(manual bool) {
	s.mu.Lock()
	if s.UpdateChecking || s.UpdateInstalling || s.serviceClosed {
		s.mu.Unlock()
		return
	}
	s.UpdateChecking = true
	if manual {
		s.UpdateError = ""
		s.lastStageFailVer = ""
		s.lastStageFailAt = time.Time{}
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
	var stageCandidate *updater.ReleaseInfo
	var staleWorkDir string
	var cancelOldStage context.CancelFunc

	s.mu.Lock()
	s.UpdateChecking = false
	if s.UpdateInstalling || s.serviceClosed {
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

	if hasUpdate && info != nil {
		if !manual && s.Settings.SkippedUpdateVersion == info.Version {
			s.UpdateError = ""
			s.AvailableUpdate = nil
			if s.stagedUpdate != nil {
				staleWorkDir = s.stagedUpdate.WorkDir
				s.stagedUpdate = nil
			}
		} else {
			cp := *info
			s.AvailableUpdate = &cp
			if manual && s.Settings.SkippedUpdateVersion == info.Version {
				s.Settings.SkippedUpdateVersion = ""
				snap := s.cloneSettingsLocked()
				saveSnap = &snap
			}
			alreadyStaged := s.stagedUpdate != nil && sameReleaseAsset(s.stagedUpdate.Info, cp) && stagedFilesPresent(s.stagedUpdate)
			if !alreadyStaged && s.stagedUpdate != nil {
				staleWorkDir = s.stagedUpdate.WorkDir
				s.stagedUpdate = nil
			}
			if cli.ForWindows() {
				s.UpdateError = ""
				s.updateManualRequired = true
				if manual {
					toast = fmt.Sprintf("发现 Windows 版 v%s，可打开 GitHub 下载新版", cp.Version)
				}
			} else if alreadyStaged {
				s.UpdateError = ""
				if manual {
					toast = fmt.Sprintf("v%s 已就绪，点击右上角「重启以安装更新」即可完成升级", cp.Version)
				}
			} else {
				sameStaging := s.updateStaging && sameReleaseAsset(s.stagingInfo, cp)
				inCooldown := !manual && s.lastStageFailVer == cp.Version && time.Since(s.lastStageFailAt) < stageRetryCooldown
				if sameStaging {
					if manual {
						toast = fmt.Sprintf("正在后台下载并校验 v%s…", cp.Version)
					}
				} else if manual || (s.Settings.AutoCheckUpdates && !inCooldown) {
					if s.updateStaging {
						s.stageGen++
						cancelOldStage = s.stageCancel
						s.stageCancel = nil
						s.updateStaging = false
					}
					s.UpdateError = ""
					cand := cp
					stageCandidate = &cand
					if manual {
						toast = fmt.Sprintf("发现新版本 v%s，正在后台下载并校验…", cp.Version)
					}
				} else if manual {
					toast = fmt.Sprintf("发现新版本 v%s", cp.Version)
				}
			}
		}
	} else {
		s.UpdateError = ""
		s.AvailableUpdate = nil
		s.updateManualRequired = false
		if s.updateStaging {
			s.stageGen++
			cancelOldStage = s.stageCancel
			s.stageCancel = nil
			s.updateStaging = false
			s.UpdateProgress = 0
			s.UpdateStatusText = ""
		}
		if s.stagedUpdate != nil {
			staleWorkDir = s.stagedUpdate.WorkDir
			s.stagedUpdate = nil
		}
		if manual {
			toast = fmt.Sprintf("当前已是最新版本 v%s", AppVersion)
		}
	}
	s.mu.Unlock()

	if cancelOldStage != nil {
		cancelOldStage()
	}
	if staleWorkDir != "" {
		_ = os.RemoveAll(staleWorkDir)
	}
	if saveSnap != nil {
		s.saveSettingsSnapshot(*saveSnap)
	}
	s.notifyUI()
	if toast != "" {
		s.ShowToast(toast)
	}
	if stageCandidate != nil {
		go s.prepareStagedUpdate(*stageCandidate, manual)
	}
}

// prepareStagedUpdate silently downloads and verifies an update package so restarting is instantaneous.
// Returns (true, "") when staged and ready to install; returns (false, errMsg) otherwise.
func (s *Service) prepareStagedUpdate(info updater.ReleaseInfo, manual bool) (bool, string) {
	svcCtx, svcCancel := s.serviceContext()
	stageCtx, stageCancel := context.WithCancel(svcCtx)

	s.mu.Lock()
	if s.serviceClosed {
		s.mu.Unlock()
		stageCancel()
		svcCancel()
		return false, ""
	}
	if s.stagedUpdate != nil && sameReleaseAsset(s.stagedUpdate.Info, info) && stagedFilesPresent(s.stagedUpdate) {
		s.mu.Unlock()
		stageCancel()
		svcCancel()
		return true, ""
	}
	if s.updateStaging && sameReleaseAsset(s.stagingInfo, info) {
		s.mu.Unlock()
		stageCancel()
		svcCancel()
		return false, ""
	}
	var prevCancel context.CancelFunc
	if s.updateStaging {
		prevCancel = s.stageCancel
	}
	s.stageGen++
	myGen := s.stageGen
	s.stageCancel = stageCancel
	s.stagingInfo = info
	installer := s.UpdateInstaller
	cli := s.updateClientLocked()
	s.updateStaging = true
	s.updateManualRequired = false
	s.UpdateProgress = 0.02
	s.UpdateError = ""
	s.UpdateStatusText = fmt.Sprintf("正在后台准备 v%s…", info.Version)
	s.stageWG.Add(1)
	s.mu.Unlock()

	if prevCancel != nil {
		prevCancel()
	}
	defer func() {
		stageCancel()
		svcCancel()
		s.mu.Lock()
		if s.stageGen == myGen {
			s.stageCancel = nil
		}
		s.mu.Unlock()
		s.stageWG.Done()
	}()
	s.notifyUI()

	isCurrentLocked := func() bool {
		return !s.serviceClosed &&
			s.stageGen == myGen &&
			s.AvailableUpdate != nil &&
			sameReleaseAsset(*s.AvailableUpdate, info) &&
			s.Settings.SkippedUpdateVersion != info.Version
	}

	finishFail := func(msg string, manualRequired bool) (bool, string) {
		s.mu.Lock()
		active := isCurrentLocked()
		if s.stageGen == myGen {
			s.updateStaging = false
			s.UpdateProgress = 0
			s.UpdateStatusText = ""
		}
		if active {
			s.updateManualRequired = manualRequired
			if !manualRequired {
				s.lastStageFailVer = info.Version
				s.lastStageFailAt = time.Now()
			}
			s.UpdateError = msg
		}
		s.mu.Unlock()
		s.notifyUI()
		if active && manual && !manualRequired {
			s.ShowToast("准备更新失败：" + msg)
		}
		return false, msg
	}

	setStage := func(progress float64, text string) {
		s.mu.Lock()
		if isCurrentLocked() {
			s.UpdateProgress = progress
			s.UpdateStatusText = text
		}
		s.mu.Unlock()
		s.notifyUI()
	}

	onProgress := func(downloaded, total int64) {
		if total <= 0 {
			setStage(0.35, fmt.Sprintf("正在后台下载 v%s…", info.Version))
			return
		}
		ratio := float64(downloaded) / float64(total)
		if ratio < 0 {
			ratio = 0
		}
		if ratio > 1 {
			ratio = 1
		}
		setStage(0.05+ratio*0.80, fmt.Sprintf("正在后台下载 v%s（%.0f%%）…", info.Version, ratio*100))
	}

	var staged *stagedUpdate
	if installer != nil {
		setStage(0.20, fmt.Sprintf("正在准备 v%s…", info.Version))
		if err := installer(stageCtx, info, onProgress); err != nil {
			return finishFail(err.Error(), false)
		}
		staged = &stagedUpdate{Info: info, CustomPrepared: true}
	} else {
		// Pre-check writability BEFORE spending bandwidth downloading the zip
		currentAppPath, err := updater.CheckInstallTargetWritable("")
		if err != nil {
			return finishFail(err.Error(), true)
		}
		setStage(0.06, fmt.Sprintf("正在后台下载 v%s…", info.Version))
		zipPath, workDir, err := cli.DownloadAndVerifySHA256(stageCtx, info, onProgress)
		if err != nil {
			if workDir != "" {
				_ = os.RemoveAll(workDir)
			}
			return finishFail(err.Error(), false)
		}
		setStage(0.90, "正在校验安装包签名与架构…")
		newAppPath, err := updater.ExtractAndVerifyAppBundle(stageCtx, zipPath, workDir, updater.DefaultBundleID, info.Version, currentAppPath)
		if err != nil {
			_ = os.RemoveAll(workDir)
			return finishFail(err.Error(), false)
		}
		// Remove redundant archive once verified .app is extracted to avoid keeping extra disk footprint
		_ = os.Remove(zipPath)
		staged = &stagedUpdate{
			Info:           info,
			CurrentAppPath: currentAppPath,
			NewAppPath:     newAppPath,
			WorkDir:        workDir,
		}
	}

	var discardDir string
	var prevDir string
	s.mu.Lock()
	if s.stageGen == myGen {
		s.updateStaging = false
	}
	if !isCurrentLocked() {
		discardDir = staged.WorkDir
		if s.stageGen == myGen {
			s.UpdateProgress = 0
			s.UpdateStatusText = ""
		}
		s.mu.Unlock()
		if discardDir != "" {
			_ = os.RemoveAll(discardDir)
		}
		s.notifyUI()
		return false, ""
	}
	if s.stagedUpdate != nil && s.stagedUpdate.WorkDir != "" && s.stagedUpdate.WorkDir != staged.WorkDir {
		prevDir = s.stagedUpdate.WorkDir
	}
	s.stagedUpdate = staged
	s.updateManualRequired = false
	s.UpdateError = ""
	s.lastStageFailVer = ""
	s.lastStageFailAt = time.Time{}
	s.UpdateProgress = 1.0
	s.UpdateStatusText = fmt.Sprintf("v%s 已就绪，点击右上角「重启以安装更新」", info.Version)
	s.mu.Unlock()

	if prevDir != "" {
		_ = os.RemoveAll(prevDir)
	}
	s.notifyUI()
	return true, ""
}

// SkipAvailableUpdate persists the currently advertised version as skipped, cancels any in-flight staging,
// and cleans any staged archive.
func (s *Service) SkipAvailableUpdate() {
	var cleanWorkDir string
	var cancelStage context.CancelFunc
	s.mu.Lock()
	if s.AvailableUpdate == nil || s.UpdateInstalling {
		s.mu.Unlock()
		return
	}
	ver := s.AvailableUpdate.Version
	s.Settings.SkippedUpdateVersion = ver
	s.AvailableUpdate = nil
	s.updateManualRequired = false
	s.stageGen++
	cancelStage = s.stageCancel
	s.stageCancel = nil
	s.updateStaging = false
	s.UpdateProgress = 0
	s.UpdateStatusText = ""
	s.UpdateError = ""
	if s.stagedUpdate != nil {
		cleanWorkDir = s.stagedUpdate.WorkDir
		s.stagedUpdate = nil
	}
	snap := s.cloneSettingsLocked()
	s.mu.Unlock()

	if cancelStage != nil {
		cancelStage()
	}
	if cleanWorkDir != "" {
		_ = os.RemoveAll(cleanWorkDir)
	}
	s.saveSettingsSnapshot(snap)
	s.notifyUI()
	s.ShowToast(fmt.Sprintf("已跳过 v%s，后续可在「设置」或点右上角版本号重新检查", ver))
}

func (s *Service) hasActiveStoppingLocked() (bool, string) {
	seen := map[string]bool{}
	var names []string
	addName := func(name string) {
		if name == "" {
			name = "当前账号"
		}
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	accNames := make(map[string]string, len(s.Settings.Accounts))
	for _, acc := range s.Settings.Accounts {
		accNames[acc.ID] = acc.DisplayName
		rt := s.Runtime[acc.ID]
		if rt.Phase.Kind == core.PhaseStopping {
			addName(acc.DisplayName)
		}
	}
	for stopKey, active := range s.stoppingSessions {
		if !active {
			continue
		}
		accID := stopKey
		if idx := strings.IndexByte(stopKey, '|'); idx >= 0 {
			accID = stopKey[:idx]
		}
		if name, ok := accNames[accID]; ok {
			addName(name)
		} else {
			addName(accID)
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
	if stoppingActive, stoppingNames := s.hasActiveStoppingLocked(); stoppingActive {
		reasons = append(reasons, fmt.Sprintf("%s 正在关机止损（切勿打断以防云端继续计费）", stoppingNames))
	}
	for _, acc := range s.Settings.Accounts {
		rt := s.Runtime[acc.ID]
		switch {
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

// RequestInstallUpdate applies the staged verified macOS update (or stages & applies it),
// guarding active Drive auth, stopping/billing verification, and risky queuing/deployment states.
func (s *Service) RequestInstallUpdate() {
	s.mu.RLock()
	if s.AvailableUpdate == nil || s.UpdateInstalling || s.serviceClosed {
		s.mu.RUnlock()
		return
	}
	info := *s.AvailableUpdate
	manualRequired := s.updateManualRequired
	manualErr := s.UpdateError
	windowsDownload := s.updateClientLocked().ForWindows()
	staging := s.updateStaging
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

	if manualRequired {
		if windowsDownload {
			if s.URLOpener != nil {
				s.URLOpener(updater.SafeReleasePageURL(info.HTMLURL))
			}
			return
		}
		if manualErr == "" {
			manualErr = "当前应用所在位置无法自动覆盖替换，请先拖入 /Applications 或前往 GitHub 手动下载新版。"
		}
		s.PresentActionPromptIfNoDriveAuth(&core.UserActionPrompt{
			ID:           uuid.New().String(),
			Kind:         core.PromptUpdateManualGuide,
			Title:        "当前位置无法自动替换更新",
			Message:      manualErr,
			URL:          updater.SafeReleasePageURL(info.HTMLURL),
			PrimaryLabel: "打开 GitHub 下载页",
			CancelLabel:  "关闭",
		}, "正在等待 Google Drive 授权，请先完成或跳过授权后再查看更新指引")
		return
	}

	if staging {
		s.ShowToast(fmt.Sprintf("正在后台下载校验 v%s，就绪后右上角将显示「重启以安装更新」", info.Version))
		return
	}

	if risky, reason := s.HasRiskyUpgradeActivity(); risky {
		s.PresentActionPromptIfNoDriveAuth(&core.UserActionPrompt{
			ID:           uuid.New().String(),
			Kind:         core.PromptConfirmUpgrade,
			Title:        fmt.Sprintf("确认现在重启升级到 v%s？", info.Version),
			Message:      fmt.Sprintf("检测到当前有进行中的任务：%s。\n\n继续升级会重启本软件并中断上述排队或部署步骤（已稳定运行中的云端机器不会被关机）。建议等当前步骤完成后再升级，或点击下方强制立即升级。", reason),
			PrimaryLabel: "仍要重启升级",
			CancelLabel:  "暂缓升级",
		}, "正在等待 Google Drive 授权，请先完成或跳过授权后再点击升级")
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
	if s.AvailableUpdate == nil || s.UpdateInstalling || s.serviceClosed {
		s.mu.Unlock()
		return
	}
	info := *s.AvailableUpdate
	hasStaged := s.stagedUpdate != nil && sameReleaseAsset(s.stagedUpdate.Info, info) && stagedFilesPresent(s.stagedUpdate)
	var brokenDir string
	if !hasStaged && s.stagedUpdate != nil {
		brokenDir = s.stagedUpdate.WorkDir
		s.stagedUpdate = nil
	}
	s.mu.Unlock()
	if brokenDir != "" {
		_ = os.RemoveAll(brokenDir)
	}

	// If not yet staged (or cached files disappeared from /tmp), prepare synchronously first
	if !hasStaged {
		ok, errMsg := s.prepareStagedUpdate(info, true)
		if !ok {
			s.mu.RLock()
			manualReq := s.updateManualRequired
			s.mu.RUnlock()
			if manualReq {
				s.PresentActionPromptIfNoDriveAuth(&core.UserActionPrompt{
					ID:           uuid.New().String(),
					Kind:         core.PromptUpdateManualGuide,
					Title:        "当前位置无法自动替换更新",
					Message:      errMsg,
					URL:          updater.SafeReleasePageURL(info.HTMLURL),
					PrimaryLabel: "打开 GitHub 下载页",
					CancelLabel:  "关闭",
				}, "正在等待 Google Drive 授权，请先完成或跳过授权后再查看更新指引")
			}
			return
		}
	}

	// Atomically guard against concurrent stopping & take exclusive ownership of stagedUpdate
	// before writing handover / launching helper so Shutdown cannot delete our in-use WorkDir.
	s.mu.Lock()
	if s.serviceClosed || s.UpdateInstalling || s.stagedUpdate == nil || !sameReleaseAsset(s.stagedUpdate.Info, info) {
		s.mu.Unlock()
		return
	}
	if stoppingActive, stoppingNames := s.hasActiveStoppingLocked(); stoppingActive {
		s.mu.Unlock()
		msg := fmt.Sprintf("%s 正在关机止损，已暂缓本次重启以防云端漏关机；待停机完成后可再次点升级", stoppingNames)
		s.mu.Lock()
		s.UpdateError = msg
		s.mu.Unlock()
		s.notifyUI()
		s.ShowToast("自动升级暂缓：" + msg)
		return
	}
	if !stagedFilesPresent(s.stagedUpdate) {
		stale := s.stagedUpdate.WorkDir
		s.stagedUpdate = nil
		s.UpdateError = "已暂存的安装包文件失效，请再点一次重新下载"
		s.UpdateProgress = 0
		s.UpdateStatusText = ""
		s.mu.Unlock()
		if stale != "" {
			_ = os.RemoveAll(stale)
		}
		s.notifyUI()
		s.ShowToast("已暂存的安装包已失效，请再次点击重试下载")
		return
	}
	staged := *s.stagedUpdate
	s.stagedUpdate = nil
	s.UpdateInstalling = true
	s.upgradeExiting = true
	s.UpdateProgress = 0.95
	s.UpdateError = ""
	s.UpdateStatusText = "正在保存运行状态并准备重启…"
	s.mu.Unlock()
	s.notifyUI()

	failApply := func(msg string) {
		var discardDir string
		s.mu.Lock()
		s.UpdateInstalling = false
		s.upgradeExiting = false
		s.UpdateError = msg
		if s.serviceClosed {
			discardDir = staged.WorkDir
		} else if stagedFilesPresent(&staged) && s.AvailableUpdate != nil && sameReleaseAsset(*s.AvailableUpdate, staged.Info) {
			cp := staged
			s.stagedUpdate = &cp
			s.UpdateProgress = 1.0
			s.UpdateStatusText = fmt.Sprintf("v%s 已就绪，点击右上角「重启以安装更新」", info.Version)
		} else {
			discardDir = staged.WorkDir
			s.UpdateProgress = 0
			s.UpdateStatusText = ""
		}
		s.mu.Unlock()
		if discardDir != "" {
			_ = os.RemoveAll(discardDir)
		}
		s.notifyUI()
		s.ShowToast("自动升级暂缓：" + msg)
	}

	handoverPath, hErr := s.prepareUpgradeHandoverAndFlush(info.Version)
	if hErr != nil {
		failApply(hErr.Error() + "（已保留当前运行进程与本地通道）")
		return
	}

	if !staged.CustomPrepared {
		if err := updater.LaunchReplaceHelper(os.Getpid(), staged.CurrentAppPath, staged.NewAppPath, staged.WorkDir, handoverPath); err != nil {
			if handoverPath != "" {
				_ = os.Remove(handoverPath)
			}
			failApply(err.Error())
			return
		}
	}

	s.mu.Lock()
	s.UpdateProgress = 1.0
	s.UpdateStatusText = fmt.Sprintf("正在重启安装 v%s…", info.Version)
	quitFn := s.OnRequestUpgradeQuit
	s.mu.Unlock()
	s.notifyUI()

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
