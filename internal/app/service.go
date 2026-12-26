package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/colab"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/doctor"
	"github.com/LJMStark/Colab-Tools/internal/integrations"
	"github.com/LJMStark/Colab-Tools/internal/runner"
	"github.com/LJMStark/Colab-Tools/internal/updater"
	"github.com/LJMStark/Colab-Tools/internal/vault"
	"github.com/egoist/mygo"
)

const AppVersion = "0.3.37"

var errSSHTunnelStarting = errors.New("本机加密通道正在建立中，请稍候")

type MainSection int

const (
	SectionHome MainSection = iota
	SectionHistory
	SectionAccounts
	SectionSettings
)

var MainSectionTitles = []string{"主页", "记录", "账号", "设置"}

type deployWatchHandle struct {
	token  string
	cancel context.CancelFunc
}

// ViewStateSnapshot provides a lock-safe snapshot of Service UI state for concurrent rendering.
type ViewStateSnapshot struct {
	SelectedSection        MainSection
	ShowingOnboarding      bool
	OnboardingStep         int
	ThemePreference        string
	StatusBarMode          core.StatusBarDisplayMode
	EnableNotifications    bool
	AutoCheckUpdates       bool
	ProvisionProxyURL      string
	ProvisionProxyHasAuth  bool
	SkippedUpdateVersion   string
	AvailableUpdate        *updater.ReleaseInfo
	UpdateChecking         bool
	UpdateStaging          bool
	UpdateReady            bool
	UpdateManualRequired   bool
	UpdateInstalling       bool
	UpdateProgress         float64
	UpdateStatusText       string
	UpdateError            string
	LastUpdateCheckAt      *time.Time
	CLIInstalled           bool
	IsCheckingEnv          bool
	IsInstallingCLI        bool
	IsCancellingCLIInstall bool
	IsImportingDefault     bool
	CLIInstallLogs         []string
	CLIInstallError        string
	ToastMessage           string
	Problem                Problem
	ProblemCount           int
	EnvReport              doctor.Report
	ClientDetection        integrations.DetectionSnapshot
}

type queueHandle struct {
	token          string
	cancel         context.CancelFunc
	startedAt      time.Time
	targetsSummary string
	rounds         int
	allocLogged    bool
	cancelling     bool
}

type Service struct {
	mu         sync.RWMutex
	modelKeyMu sync.Mutex

	Settings        core.AppSettings
	Runtime         map[string]core.AccountRuntimeState
	History         *core.HistoryStore
	EnvReport       doctor.Report
	ClientDetection integrations.DetectionSnapshot

	SelectedSection   MainSection
	ShowingOnboarding bool
	OnboardingStep    int

	CLIInstalled           bool
	IsCheckingEnv          bool
	IsInstallingCLI        bool
	IsCancellingCLIInstall bool
	IsImportingDefault     bool
	CLIInstallLogs         []string
	CLIInstallError        string

	ToastMessage string
	toastTimer   *time.Timer
	problems     []Problem
	problemSeq   uint64

	AvailableUpdate        *updater.ReleaseInfo
	UpdateChecking         bool
	UpdateInstalling       bool
	UpdateProgress         float64
	UpdateStatusText       string
	UpdateError            string
	LastUpdateCheckAt      *time.Time
	UpdateClient           *updater.Client
	UpdateInstaller        func(ctx context.Context, info updater.ReleaseInfo, onProgress func(downloaded, total int64)) error
	OnRequestUpgradeQuit   func()
	stagedUpdate           *stagedUpdate
	stagingInfo            updater.ReleaseInfo
	stageGen               uint64
	stageCancel            context.CancelFunc
	stageWG                sync.WaitGroup
	updateStaging          bool
	updateManualRequired   bool
	lastStageFailVer       string
	lastStageFailAt        time.Time
	upgradeExiting         bool
	serviceClosed          bool
	upgradeHandover        map[string]updater.UpgradeHandoverAccount
	pendingHandoverTunnel  map[string]upgradeHandoverTunnelTask
	handoverTunnelInFlight map[string]string
	pendingHandoverLLMKey  map[string]string
	updateCheckInitDelay   time.Duration
	updateCheckInterval    time.Duration

	ActiveQueueAccountID string
	activeQueueToken     string
	queueCancels         map[string]queueHandle
	pendingMu            sync.Mutex
	pendingProvisionPath string
	pendingProvisions    map[string]core.PendingProvision
	pendingCorrupt       bool
	reconciling          map[string]bool
	reconcileDelays      []time.Duration
	provisionStepTimeout time.Duration
	provisionMinBudget   time.Duration
	preSubmitRetryDelays []time.Duration

	cliInstallCancel context.CancelFunc
	cliInstallToken  string

	refreshing              map[string]bool
	stoppingSessions        map[string]bool
	sshStarting             map[string]bool
	lastManualFetch         time.Time
	sshTunnels              map[string]*exec.Cmd
	sshADCPaths             map[string]string
	deployFlowCancels       map[string]deployWatchHandle
	deployWatchCancels      map[string]deployWatchHandle
	driveMountCancels       map[string]deployWatchHandle
	skipNextDriveMount      map[string]bool
	pendingOAuth            *colab.OAuthSessionTicket
	actionPrompt            *core.UserActionPrompt
	pendingQuitCallback     func()
	driveAuthResultCh       chan bool
	comfyTunnelWaitTimeout  time.Duration
	comfyRetryPause         time.Duration
	tempOutputGraceDuration time.Duration
	sshStarter              func(r *runner.OSRunner, profile core.AccountProfile, localPort, remotePort int, adcPath string) (*exec.Cmd, *tunnelStderrBuffer, error)
	terminalOpener          func(shellCmd string) error
	revealFileFn            func(localPath string)
	downloadBaseDir         string

	OSRunner *runner.OSRunner
	Engine   *colab.Engine
	Vault    *vault.Vault

	persistChanges bool
	saveMu         sync.Mutex
	configPath     string
	stopLoops      chan struct{}
	stopOnce       sync.Once

	OnUIInvalidate  func()
	OnTrayUpdate    func()
	OnOpenMainWin   func(sec MainSection, onboarding bool)
	NotifySender    func(title, body string)
	ClipboardWriter func(text string)
	URLOpener       func(url string)
}

func NewService(skipBootstrap bool) *Service {
	r := runner.NewOSRunner()
	var v *vault.Vault
	var hist *core.HistoryStore
	if skipBootstrap {
		v = vault.New(vault.NewMemoryBackend())
		hist = core.NewMemoryHistoryStore()
	} else {
		v = vault.New(nil)
		hist = core.LoadHistoryStore(core.HistoryFilePath())
		_ = hist.ImportLegacyActiveSessions(filepath.Join(core.ConfigDir(), "active_sessions.json"))
	}
	s := &Service{
		Settings:               core.DefaultAppSettings(),
		Runtime:                map[string]core.AccountRuntimeState{},
		History:                hist,
		CLIInstalled:           true,
		OnboardingStep:         1,
		queueCancels:           map[string]queueHandle{},
		pendingProvisions:      map[string]core.PendingProvision{},
		reconciling:            map[string]bool{},
		refreshing:             map[string]bool{},
		stoppingSessions:       map[string]bool{},
		sshStarting:            map[string]bool{},
		sshTunnels:             map[string]*exec.Cmd{},
		sshADCPaths:            map[string]string{},
		deployFlowCancels:      map[string]deployWatchHandle{},
		deployWatchCancels:     map[string]deployWatchHandle{},
		driveMountCancels:      map[string]deployWatchHandle{},
		skipNextDriveMount:     map[string]bool{},
		upgradeHandover:        map[string]updater.UpgradeHandoverAccount{},
		pendingHandoverTunnel:  map[string]upgradeHandoverTunnelTask{},
		handoverTunnelInFlight: map[string]string{},
		pendingHandoverLLMKey:  map[string]string{},
		sshStarter:             startSSHTunnelProcess,
		revealFileFn: func(localPath string) {
			if !skipBootstrap && strings.TrimSpace(localPath) != "" {
				mygo.Shell.ShowItemInFolder(localPath)
			}
		},
		OSRunner:       r,
		Engine:         colab.NewEngine(r, v),
		Vault:          v,
		persistChanges: !skipBootstrap,
		configPath:     core.DefaultConfigPath(),
		stopLoops:      make(chan struct{}),
		ClipboardWriter: func(text string) {
			if mygo.App.IsReady() {
				mygo.Clipboard.WriteText(text)
			}
		},
		URLOpener: func(u string) {
			if mygo.App.IsReady() {
				_ = mygo.Shell.OpenExternal(u)
			}
		},
	}

	s.NotifySender = func(title, body string) {
		if skipBootstrap {
			return
		}
		if runtime.GOOS == "darwin" && mygo.App.IsReady() {
			mygo.App.Dock.Bounce(false)
		}
		var showErr error
		supported := mygo.App.IsReady() && mygo.NotificationsSupported()
		if supported {
			n := mygo.NewNotification(mygo.NotificationOptions{
				Title:  title,
				Body:   body,
				Silent: false,
			})
			n.OnClick(func() {
				s.mu.RLock()
				openFn := s.OnOpenMainWin
				s.mu.RUnlock()
				if openFn != nil {
					openFn(SectionHome, false)
				}
			})
			showErr = n.Show()
		}
		if runtime.GOOS == "darwin" && (!supported || showErr != nil) {
			go sendMacOSAppleScriptNotification(title, body)
		}
	}

	if !skipBootstrap {
		s.pendingProvisionPath = core.DefaultPendingProvisionPath()
		s.Settings = core.LoadAppSettings(s.configPath)
		s.ClientDetection = integrations.DetectInstalledTools()
		loadedPending, pErr := core.LoadPendingProvisions(s.pendingProvisionPath)
		if pErr != nil {
			log.Printf("[colab-tools] load pending_provision.json failed: %v", pErr)
			s.pendingCorrupt = true
			loadedPending = map[string]core.PendingProvision{}
		}
		s.pendingProvisions = loadedPending
		for _, acc := range s.Settings.Accounts {
			rt := core.NewAccountRuntimeState()
			if until, ok := s.Settings.QueueCooldownsByAccount[acc.ID]; ok && until.After(time.Now()) {
				u := until
				rt.QueueCircuitBreakTill = &u
				rt.LastRateLimitCode = "429"
			}
			var pendingTitle, pendingNote string
			if s.pendingCorrupt {
				pendingTitle = "请先确认云端是否已开机"
				pendingNote = "上次开机记录读取异常。为防重复开机扣费，请先点「确认状态」。"
			} else if pending, ok := s.pendingProvisions[acc.ID]; ok {
				pendingTitle = "正在确认上次是否已开机"
				pendingNote = fmt.Sprintf("上次退出前有 %s 申请未确认结果，正在检查云端状态…", nonEmptyOrDefault(pending.TargetDisplay, "云端显卡"))
			}
			if pendingNote != "" {
				rt.PendingProvisionCheck = true
				rt.PendingProvisionNote = pendingNote
				rt.LastErrorTitle = pendingTitle
				rt.LastError = pendingNote
				rt.LastErrorAction = "reconcile"
			}
			s.Runtime[acc.ID] = rt
		}
		if s.Settings.SelectedAccountID == "" && len(s.Settings.Accounts) > 0 {
			s.Settings.SelectedAccountID = s.Settings.Accounts[0].ID
		}
	}
	return s
}

func nonEmptyOrDefault(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}

func (s *Service) notifyUI() {
	if fn := s.OnUIInvalidate; fn != nil {
		fn()
	}
	if fn := s.OnTrayUpdate; fn != nil {
		fn()
	}
}

func (s *Service) mutateAndNotify(fn func()) {
	s.mu.Lock()
	fn()
	s.mu.Unlock()
	s.notifyUI()
}

func (s *Service) openURL(u string) bool {
	s.mu.RLock()
	opener := s.URLOpener
	s.mu.RUnlock()
	if opener == nil {
		return false
	}
	opener(u)
	return true
}

func cloneAccountProfile(acc core.AccountProfile) core.AccountProfile {
	acc.QueueTargets = slices.Clone(acc.QueueTargets)
	acc.EligibleAccelerators = slices.Clone(acc.EligibleAccelerators)
	acc.GPUOverrides = core.CloneGPUOverrideRules(acc.GPUOverrides)
	return acc
}

func (s *Service) cloneAccountsLocked() []core.AccountProfile {
	out := make([]core.AccountProfile, len(s.Settings.Accounts))
	for i, acc := range s.Settings.Accounts {
		out[i] = cloneAccountProfile(acc)
	}
	return out
}

func (s *Service) findAccountIndexLocked(id string) int {
	for i := range s.Settings.Accounts {
		if s.Settings.Accounts[i].ID == id {
			return i
		}
	}
	return -1
}

func (s *Service) ensureRuntimeLocked(accountID string) core.AccountRuntimeState {
	rt, ok := s.Runtime[accountID]
	if !ok {
		return core.NewAccountRuntimeState()
	}
	return rt
}

func (s *Service) syncEligibleAcceleratorsLocked(accountID string, usage *colab.UsageSnapshot) (core.AccountProfile, bool) {
	if usage == nil || !usage.EligibleKnown {
		return core.AccountProfile{}, false
	}
	idx := s.findAccountIndexLocked(accountID)
	if idx < 0 || slices.Equal(s.Settings.Accounts[idx].EligibleAccelerators, usage.EligibleAccelerators) {
		return core.AccountProfile{}, false
	}
	s.Settings.Accounts[idx].EligibleAccelerators = slices.Clone(usage.EligibleAccelerators)
	// Preserve user's explicit HighMem and legacy/confirmed Tier preferences;
	// only refresh hardware eligibility and re-sanitize legal targets.
	s.Settings.Accounts[idx].Sanitize()
	return s.Settings.Accounts[idx], true
}

func (s *Service) inFlightForAccount(accountID string) *core.HistoryRecord {
	if s.History == nil {
		return nil
	}
	if rec, ok := s.History.InFlightByAccount()[accountID]; ok {
		return &rec
	}
	return nil
}

func (s *Service) commitSnapshotHistory(acc core.AccountProfile, closedRec, nextInFlight *core.HistoryRecord, notifyExternalStop bool) {
	if closedRec != nil {
		s.recordHistory(*closedRec)
		if notifyExternalStop && (closedRec.ShutdownReason == core.ShutdownExternalOrLost || closedRec.ShutdownReason == core.ShutdownCapReached) {
			hwLbl := nonEmptyOrDefault(closedRec.Hardware, "云端机器")
			s.SendNotification("云端会话已断开", fmt.Sprintf("云端列表里已找不到 %s 的 %s。请打开 Colab 检查是否仍在计费。", acc.DisplayName, hwLbl), true)
		}
	}
	if nextInFlight != nil {
		s.upsertInFlight(*nextInFlight)
	}
	s.notifyUI()
}

func (s *Service) startTickerLoop(interval time.Duration, fn func(time.Time)) {
	go func() {
		tk := time.NewTicker(interval)
		defer tk.Stop()
		for {
			select {
			case <-s.stopLoops:
				return
			case now := <-tk.C:
				fn(now)
			}
		}
	}()
}

func cancelAllHandlesLocked(m map[string]deployWatchHandle) {
	for id, h := range m {
		if h.cancel != nil {
			h.cancel()
		}
		delete(m, id)
	}
}

func (s *Service) cloneSettingsLocked() core.AppSettings {
	cp := s.Settings
	cp.Accounts = s.cloneAccountsLocked()
	cp.QueueCooldownsByAccount = maps.Clone(s.Settings.QueueCooldownsByAccount)
	return cp
}

func (s *Service) saveSettingsSnapshotE() error {
	if !s.persistChanges {
		return nil
	}
	// Serialize disk writes and always persist the latest in-memory snapshot under saveMu
	// so slower background goroutines can never overwrite newer user edits with stale state.
	s.saveMu.Lock()
	s.mu.RLock()
	latest := s.cloneSettingsLocked()
	s.mu.RUnlock()
	err := latest.Save(s.configPath)
	s.saveMu.Unlock()
	if err != nil {
		log.Printf("[colab-tools] save config failed: %v", err)
	}
	return err
}

func (s *Service) saveSettings() {
	if err := s.saveSettingsSnapshotE(); err != nil {
		s.ShowProblemWithDetail("设置未保存到本机", "重新打开应用后，这次修改可能会丢失。请检查可用空间和文件权限后重试。", err.Error())
	}
}

func (s *Service) serviceContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-s.stopLoops:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// StartBackgroundServices runs startup environment inspection, system account import,
// and background watchdog/polling loops.
func (s *Service) StartBackgroundServices() {
	s.LoadUpgradeHandover()
	if s.persistChanges && s.Vault != nil {
		s.Vault.CleanupStaleEphemeralFiles()
	}
	go func() {
		s.RefreshEnvironmentCheck()
		s.mu.RLock()
		cliOK := s.CLIInstalled
		emptyAccounts := len(s.Settings.Accounts) == 0
		completed := s.Settings.HasCompletedOnboarding
		s.mu.RUnlock()

		if cliOK && emptyAccounts {
			if imported := s.TryImportSystemDefaultAccount(); imported {
				s.mu.Lock()
				s.Settings.HasCompletedOnboarding = true
				s.mu.Unlock()
				s.saveSettings()
				completed = true
			}
		}

		if !cliOK || (!completed && len(s.AccountsSnapshot()) == 0) {
			s.mutateAndNotify(func() {
				s.ShowingOnboarding = true
				s.OnboardingStep = 1
			})
			if s.OnOpenMainWin != nil {
				s.OnOpenMainWin(SectionHome, true)
			}
		} else {
			s.RefreshAllAccounts(true, true)
			s.reconcileStartupPendingProvisions()
		}
	}()

	// 1-second tick: watchdog idle counter + stopwatch/queue countdown repaint
	s.startTickerLoop(1*time.Second, s.handleOneSecondTick)

	// Periodic staggered background refresh
	go func() {
		for {
			s.mu.RLock()
			interval := time.Duration(max(60, s.Settings.BackgroundRefreshSeconds)) * time.Second
			s.mu.RUnlock()
			select {
			case <-s.stopLoops:
				return
			case <-time.After(interval):
				s.RefreshAllAccounts(false, true)
			}
		}
	}()

	// Fast 20s LLM /slots probe when running
	s.startTickerLoop(20*time.Second, func(time.Time) {
		s.pollRunningLLMSlots()
	})

	s.startUpdateCheckLoop()
}

func (s *Service) Shutdown() {
	s.flushInFlightSessions()
	s.stopOnce.Do(func() {
		close(s.stopLoops)
	})
	s.mu.Lock()
	for _, h := range s.queueCancels {
		if h.cancel != nil {
			h.cancel()
		}
	}
	cancelAllHandlesLocked(s.deployFlowCancels)
	cancelAllHandlesLocked(s.deployWatchCancels)
	if s.cliInstallCancel != nil {
		s.cliInstallCancel()
	}
	s.serviceClosed = true
	s.clearToastLocked()
	stageCancel := s.cancelStagingLocked(false)
	ids := make([]string, 0, len(s.sshTunnels))
	for id := range s.sshTunnels {
		ids = append(ids, id)
	}
	var unusedStageDir string
	if !s.upgradeExiting {
		unusedStageDir = s.takeStagedWorkDirLocked()
	}
	s.mu.Unlock()
	if stageCancel != nil {
		stageCancel()
	}
	for _, id := range ids {
		s.StopSSHTunnel(id)
	}
	stageDone := make(chan struct{})
	go func() {
		s.stageWG.Wait()
		close(stageDone)
	}()
	select {
	case <-stageDone:
	case <-time.After(2 * time.Second):
	}
	removeDirIfSet(unusedStageDir)
	var lateStageDir string
	s.mu.Lock()
	if !s.upgradeExiting {
		lateStageDir = s.takeStagedWorkDirLocked()
	}
	s.mu.Unlock()
	removeDirIfSet(lateStageDir)
}

func (s *Service) CopyToClipboard(text, label string) {
	if s.ClipboardWriter != nil {
		s.ClipboardWriter(text)
	}
	if label != "" {
		s.ShowToast("已复制：" + label)
	}
}

func (s *Service) SendNotification(title, body string, critical bool) {
	s.mu.RLock()
	enabled := s.Settings.EnableNotifications
	sender := s.NotifySender
	s.mu.RUnlock()
	if !critical && !enabled {
		return
	}
	if sender != nil {
		sender(title, body)
	}
}

// SendTestNotification triggers a critical desktop alert so users can verify popup and sound delivery.
func (s *Service) SendTestNotification() {
	s.SendNotification(
		"Colab Tools 提醒测试",
		"通知正常！抢到卡、装好 ComfyUI 或没抢到时都会这样弹窗响铃通知你。",
		true,
	)
	s.ShowToast("已发送测试通知，请留意屏幕右上角弹窗与提示音")
}

func sanitizeNotificationText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.TrimSpace(s)
}

func sendMacOSAppleScriptNotification(title, body string) {
	script := "on run argv\ndisplay notification (item 2 of argv) with title (item 1 of argv) sound name \"Glass\"\nend run"
	cmd := exec.Command("osascript", "-e", script, "--", sanitizeNotificationText(title), sanitizeNotificationText(body))
	_ = cmd.Run()
}

// TrayStatusSnapshot summarizes live account phases for the menu bar tray title and tooltip.
type TrayStatusSnapshot struct {
	StatusBarMode   string
	RunningCount    int
	TotalBalance    float64
	Queuing         bool
	QueueAttempt    int
	QueueMax        int
	QueuePersistent bool
	QueueMaxHours   int
	TargetsSummary  string
	Deploying       bool
	Starting        bool
	HardwareLabel   string
	FocusHasError   bool
	FocusErrorText  string
}

// TrayLiveStatus returns a lock-safe point-in-time snapshot of all accounts for tray updates.
func (s *Service) TrayLiveStatus() TrayStatusSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	st := TrayStatusSnapshot{
		StatusBarMode: string(s.Settings.StatusBarMode),
	}
	selectedID := s.Settings.SelectedAccountID
	if selectedID == "" && len(s.Settings.Accounts) > 0 {
		selectedID = s.Settings.Accounts[0].ID
	}

	for _, acc := range s.Settings.Accounts {
		rt := s.Runtime[acc.ID]
		st.TotalBalance += rt.CUBalance
		if rt.Phase.IsRunning() {
			st.RunningCount++
		}
		if !st.Queuing && rt.Phase.IsQueuing() {
			st.Queuing = true
			st.QueueAttempt = max(1, rt.Phase.QueueAttempt)
			st.QueuePersistent = rt.Phase.QueuePersistent
			st.QueueMaxHours = rt.Phase.QueueMaxHours
			if rt.Phase.QueuePersistent {
				st.QueueMax = rt.Phase.QueueMax
				if st.QueueMaxHours <= 0 {
					st.QueueMaxHours = core.EffectivePersistentHours(acc)
				}
			} else {
				st.QueueMax = max(1, rt.Phase.QueueMax)
			}
			st.TargetsSummary = rt.Phase.TargetsSummary
		}
		hwLabel := ""
		if rt.GPUName != "" || rt.ActiveHardware != "" {
			hwLabel = rt.ShortGPUName()
		}
		if !st.Deploying && rt.DeployRunning {
			st.Deploying = true
			if hwLabel != "" {
				st.HardwareLabel = hwLabel
			}
		}
		if !st.Starting && rt.Phase.Kind == core.PhaseStarting {
			st.Starting = true
			if st.HardwareLabel == "" && hwLabel != "" {
				st.HardwareLabel = hwLabel
			}
		}
		if acc.ID == selectedID && !rt.Phase.IsRunning() && rt.LastError != "" {
			st.FocusHasError = true
			st.FocusErrorText = rt.LastErrorTitle
			if st.FocusErrorText == "" {
				st.FocusErrorText = rt.LastError
			}
		}
	}
	return st
}

// Snapshot helpers for thread-safe UI reads

func (s *Service) ViewState() ViewStateSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var availCopy *updater.ReleaseInfo
	if s.AvailableUpdate != nil {
		cp := *s.AvailableUpdate
		availCopy = &cp
	}
	var lastCheckCopy *time.Time
	if s.LastUpdateCheckAt != nil {
		t := *s.LastUpdateCheckAt
		lastCheckCopy = &t
	}
	var problem Problem
	if len(s.problems) > 0 {
		problem = s.problems[0]
		if problem.AccountID != "" {
			idx := s.findAccountIndexLocked(problem.AccountID)
			if idx < 0 {
				problem.Action = ""
			} else if len(s.Settings.Accounts) > 1 {
				problem.Message = "账号「" + s.Settings.Accounts[idx].DisplayName + "」\n" + problem.Message
			}
		}
	}
	return ViewStateSnapshot{
		SelectedSection:        s.SelectedSection,
		ShowingOnboarding:      s.ShowingOnboarding,
		OnboardingStep:         s.OnboardingStep,
		ThemePreference:        s.Settings.ThemePreference,
		StatusBarMode:          s.Settings.StatusBarMode,
		EnableNotifications:    s.Settings.EnableNotifications,
		AutoCheckUpdates:       s.Settings.AutoCheckUpdates,
		ProvisionProxyURL:      s.Settings.ProvisionProxyURL,
		ProvisionProxyHasAuth:  s.Settings.ProvisionProxyHasAuth,
		SkippedUpdateVersion:   s.Settings.SkippedUpdateVersion,
		AvailableUpdate:        availCopy,
		UpdateChecking:         s.UpdateChecking,
		UpdateStaging:          s.updateStaging,
		UpdateReady:            s.stagedUpdate != nil && s.AvailableUpdate != nil && sameReleaseAsset(s.stagedUpdate.Info, *s.AvailableUpdate),
		UpdateManualRequired:   s.updateManualRequired,
		UpdateInstalling:       s.UpdateInstalling,
		UpdateProgress:         s.UpdateProgress,
		UpdateStatusText:       s.UpdateStatusText,
		UpdateError:            s.UpdateError,
		LastUpdateCheckAt:      lastCheckCopy,
		CLIInstalled:           s.CLIInstalled,
		IsCheckingEnv:          s.IsCheckingEnv,
		IsInstallingCLI:        s.IsInstallingCLI,
		IsCancellingCLIInstall: s.IsCancellingCLIInstall,
		IsImportingDefault:     s.IsImportingDefault,
		CLIInstallLogs:         slices.Clone(s.CLIInstallLogs),
		CLIInstallError:        s.CLIInstallError,
		ToastMessage:           s.ToastMessage,
		Problem:                problem,
		ProblemCount:           len(s.problems),
		EnvReport:              s.EnvReport,
		ClientDetection:        s.ClientDetection,
	}
}

func (s *Service) SetShowingOnboarding(show bool) {
	s.mutateAndNotify(func() { s.ShowingOnboarding = show })
}

func (s *Service) SetOnboardingStep(step int) {
	s.mutateAndNotify(func() { s.OnboardingStep = step })
}

func (s *Service) AccountsSnapshot() []core.AccountProfile {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cloneAccountsLocked()
}

func (s *Service) SelectedAccount() (core.AccountProfile, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if idx := s.findAccountIndexLocked(s.Settings.SelectedAccountID); idx >= 0 {
		return cloneAccountProfile(s.Settings.Accounts[idx]), true
	}
	if len(s.Settings.Accounts) > 0 {
		return cloneAccountProfile(s.Settings.Accounts[0]), true
	}
	return core.AccountProfile{}, false
}

func (s *Service) StateFor(accountID string) core.AccountRuntimeState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if rt, ok := s.Runtime[accountID]; ok {
		rt.Sessions = slices.Clone(rt.Sessions)
		rt.SessionOutputs = slices.Clone(rt.SessionOutputs)
		rt.VideoResult = rt.VideoResult.Clone()
		rt.GPUUtilHistory = slices.Clone(rt.GPUUtilHistory)
		rt.VRAMHistory = slices.Clone(rt.VRAMHistory)
		return rt
	}
	return core.NewAccountRuntimeState()
}

func (s *Service) HistorySnapshot(filter core.HistoryFilter) ([]core.HistoryRecord, core.HistorySummary) {
	if s.History == nil {
		return []core.HistoryRecord{}, core.HistorySummary{}
	}
	return s.History.Query(filter, time.Now())
}

var lookupLocalDownloadsDir = localDownloadsDir

func (s *Service) ExportHistoryCSV(filter core.HistoryFilter) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", fmt.Errorf("无法定位用户主目录")
	}
	targetDir, downloadErr := lookupLocalDownloadsDir()
	if info, statErr := os.Stat(targetDir); downloadErr != nil || statErr != nil || !info.IsDir() {
		targetDir = home
	}
	store := s.History
	if store == nil {
		store = core.NewMemoryHistoryStore()
	}
	now := time.Now()
	csvContent := store.ExportCSV(filter, now)
	outPath := filepath.Join(targetDir, fmt.Sprintf("colab-tools-history-%s.csv", now.Format("20060102-150405")))
	if err := os.WriteFile(outPath, []byte(csvContent), 0o600); err != nil {
		return "", err
	}
	s.ShowToast("已导出账单至 " + outPath)
	return outPath, nil
}

func (s *Service) SelectAccount(accountID string) {
	s.mu.Lock()
	s.Settings.SelectedAccountID = accountID
	s.mu.Unlock()
	s.saveSettings()
	s.notifyUI()
}

func (s *Service) UpdateAccount(updated core.AccountProfile) {
	s.updateAccountProfile(updated, true)
}

func (s *Service) updateAccountProfile(updated core.AccountProfile, syncRunningIdleTimeout bool) {
	updated.Sanitize()
	if updated.QueuePersistentMode && !updated.AutoShutdownEnabled {
		updated.AutoShutdownEnabled = true
	}
	s.mu.Lock()
	var prev core.AccountProfile
	idx := s.findAccountIndexLocked(updated.ID)
	foundPrev := idx >= 0
	if foundPrev {
		prev = s.Settings.Accounts[idx]
		s.Settings.Accounts[idx] = updated
	}
	if rt, ok := s.Runtime[updated.ID]; ok {
		if rt.Phase.IsQueuing() {
			rt.Phase.QueuePersistent = updated.QueuePersistentMode
			rt.Phase.QueueMaxHours = core.EffectivePersistentHours(updated)
			if updated.QueuePersistentMode {
				rt.Phase.QueueMax = 0
			} else if rt.Phase.QueueMax <= 0 {
				rt.Phase.QueueMax = core.QueueMaxAttempts
			}
			s.Runtime[updated.ID] = rt
		} else if syncRunningIdleTimeout && rt.Phase.IsRunning() && rt.SessionLocked && foundPrev && updated.IdleTimeoutMinutes != prev.IdleTimeoutMinutes {
			rt.SessionIdleTimeoutMin = core.EffectiveIdleTimeoutMinutes(updated)
			s.Runtime[updated.ID] = rt
		}
	}
	s.mu.Unlock()
	s.saveSettings()
	s.notifyUI()
}

func (s *Service) UpdateSettings(fn func(*core.AppSettings)) {
	s.mu.Lock()
	fn(&s.Settings)
	s.mu.Unlock()
	s.saveSettings()
	s.notifyUI()
}

func (s *Service) RemoveAccount(accountID string) {
	_, hasPendingDisk := s.getPendingProvision(accountID)
	s.mu.RLock()
	rtCheck := s.Runtime[accountID]
	inFlightQueue := rtCheck.QueueInFlight || s.ActiveQueueAccountID == accountID
	pendingCheck := rtCheck.PendingProvisionCheck || hasPendingDisk
	s.mu.RUnlock()
	if pendingCheck || inFlightQueue {
		s.ShowProblem("暂时无法移除账号", "还有开机申请待核实。请先在 Colab 网页确认算力实例是否运行，关机后再移除账号。")
		return
	}
	s.CancelQueue(accountID)
	s.cancelDeployFlow(accountID)
	s.cancelDeployWatcher(accountID)
	s.StopSSHTunnel(accountID)
	_ = s.Vault.DeleteADCCredentials(accountID)
	_ = s.Vault.DeleteLLMAPIKey(accountID)

	s.mu.Lock()
	s.Settings.Accounts = slices.DeleteFunc(s.Settings.Accounts, func(acc core.AccountProfile) bool {
		return acc.ID == accountID
	})
	delete(s.Runtime, accountID)
	delete(s.Settings.QueueCooldownsByAccount, accountID)
	if s.Settings.SelectedAccountID == accountID {
		if len(s.Settings.Accounts) > 0 {
			s.Settings.SelectedAccountID = s.Settings.Accounts[0].ID
		} else {
			s.Settings.SelectedAccountID = ""
		}
	}
	s.mu.Unlock()
	if s.History != nil {
		_ = s.History.DeleteInFlight(accountID, "")
	}
	s.saveSettings()
	s.ShowToast("已移除账号并清理对应系统凭据")
}

// managedSessionsForAccountLocked returns deduplicated managed (non-orphan) session names for an account.
func managedSessionsForAccountLocked(acc core.AccountProfile, rt core.AccountRuntimeState) []string {
	seen := map[string]bool{}
	var names []string
	if rt.Phase.IsRunning() || rt.Phase.Kind == core.PhaseStopping {
		seen[acc.SessionName] = true
		names = append(names, acc.SessionName)
	}
	for _, sess := range rt.Sessions {
		if !sess.IsOrphan && !seen[sess.Name] {
			seen[sess.Name] = true
			names = append(names, sess.Name)
		}
	}
	return names
}

func (s *Service) TotalManagedRunningSessionCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	total := 0
	for _, acc := range s.Settings.Accounts {
		total += len(managedSessionsForAccountLocked(acc, s.Runtime[acc.ID]))
	}
	return total
}

func (s *Service) TotalOrphanSessionCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	total := 0
	for _, acc := range s.Settings.Accounts {
		for _, sess := range s.Runtime[acc.ID].Sessions {
			if sess.IsOrphan {
				total++
			}
		}
	}
	return total
}

func (s *Service) RunningAccountCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, acc := range s.Settings.Accounts {
		if s.Runtime[acc.ID].Phase.IsRunning() {
			n++
		}
	}
	return n
}

func (s *Service) TotalBalanceAndRate() (float64, float64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var bal, rate float64
	for _, acc := range s.Settings.Accounts {
		rt := s.Runtime[acc.ID]
		bal += rt.CUBalance
		rate += rt.CURatePerHour
	}
	return bal, rate
}

func (s *Service) accountByID(id string) (core.AccountProfile, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if idx := s.findAccountIndexLocked(id); idx >= 0 {
		return cloneAccountProfile(s.Settings.Accounts[idx]), true
	}
	return core.AccountProfile{}, false
}
