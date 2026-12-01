package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/colab"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/runner"
	"github.com/LJMStark/Colab-Tools/internal/updater"
	"github.com/LJMStark/Colab-Tools/internal/vault"
)

func newMockReleaseServer(t *testing.T, tag, shaHex string) *httptest.Server {
	t.Helper()
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": tag,
			"name":     "Colab Tools " + tag,
			"body":     "- 新增应用内自动升级与热重启交接\n- 拆分 A100 高配与标准池",
			"html_url": "https://github.com/LJMStark/Colab-Tools/releases/tag/" + tag,
			"assets": []map[string]any{
				{
					"name":                 "Colab-Tools-" + tag + "-macOS-arm64.zip",
					"browser_download_url": srvURL + "/arm64.zip",
					"digest":               "sha256:" + shaHex,
					"size":                 9_600_000,
				},
				{
					"name":                 "Colab-Tools-" + tag + "-macOS-x86_64.zip",
					"browser_download_url": srvURL + "/x86_64.zip",
					"digest":               "sha256:" + shaHex,
					"size":                 10_400_000,
				},
			},
		})
	}))
	srvURL = srv.URL
	t.Cleanup(srv.Close)
	return srv
}

func TestAutoUpdateCheckSkipAndManualRecheck(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	srv := newMockReleaseServer(t, "v9.9.9", strings.Repeat("b", 64))

	svc := NewService(true)
	defer svc.Shutdown()
	svc.UpdateClient = &updater.Client{
		LatestReleaseURL: srv.URL,
		HTTPClient:       srv.Client(),
		Platform:         "darwin",
		Arch:             "arm64",
	}

	// 1. Background check discovers newer release
	svc.CheckForUpdates(false)
	vs := svc.ViewState()
	if vs.AvailableUpdate == nil || vs.AvailableUpdate.Version != "9.9.9" {
		t.Fatalf("expected AvailableUpdate v9.9.9, got %+v", vs.AvailableUpdate)
	}

	// 2. Skip this version hides banner and suppresses future background checks
	svc.SkipAvailableUpdate()
	vs = svc.ViewState()
	if vs.AvailableUpdate != nil || vs.SkippedUpdateVersion != "9.9.9" {
		t.Fatalf("expected skipped v9.9.9 cleared from banner, got avail=%+v skipped=%q", vs.AvailableUpdate, vs.SkippedUpdateVersion)
	}
	svc.CheckForUpdates(false)
	if svc.ViewState().AvailableUpdate != nil {
		t.Fatalf("background check must keep skipped version hidden, got %+v", svc.ViewState().AvailableUpdate)
	}

	// 3. Manual check surfaces skipped version again and clears SkippedUpdateVersion
	svc.CheckForUpdates(true)
	vs = svc.ViewState()
	if vs.AvailableUpdate == nil || vs.AvailableUpdate.Version != "9.9.9" || vs.SkippedUpdateVersion != "" {
		t.Fatalf("manual check should re-display skipped release and clear skip marker, got avail=%+v skipped=%q", vs.AvailableUpdate, vs.SkippedUpdateVersion)
	}
}

func TestUpgradeRiskGuardPromptsWhenQueuingOrDeploying(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	svc := NewService(true)
	defer svc.Shutdown()

	acc := core.NewDefaultAccountProfile("Runner", "runner@example.com", core.TierColabPro, core.AuthSystemDefaultOAuth2)
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseQueuing, QueueAttempt: 3, QueueMax: 10}
	svc.Runtime[acc.ID] = rt
	svc.AvailableUpdate = &updater.ReleaseInfo{
		Version:     "9.9.9",
		TagName:     "v9.9.9",
		AssetName:   "Colab-Tools-v9.9.9-macOS-arm64.zip",
		DownloadURL: "https://example.invalid/update.zip",
		SHA256:      strings.Repeat("c", 64),
	}

	var installed atomic.Bool
	quitCh := make(chan struct{}, 1)
	svc.UpdateInstaller = func(_ context.Context, _ updater.ReleaseInfo, _ func(int64, int64)) error {
		installed.Store(true)
		return nil
	}
	svc.OnRequestUpgradeQuit = func() {
		select {
		case quitCh <- struct{}{}:
		default:
		}
	}

	// While queuing, clicking upgrade must prompt for confirmation instead of immediately installing
	svc.RequestInstallUpdate()
	p := svc.CurrentActionPrompt()
	if p == nil || p.Kind != core.PromptConfirmUpgrade {
		t.Fatalf("expected PromptConfirmUpgrade while queuing, got %+v", p)
	}
	if installed.Load() {
		t.Fatal("installer must not run before user confirms risky upgrade")
	}

	// Cancelling keeps installer idle
	svc.ResolveActionPromptByID(p.ID, "cancel")
	if svc.CurrentActionPrompt() != nil || installed.Load() {
		t.Fatal("cancel must dismiss prompt without installing")
	}

	// Confirming proceeds with installation and triggers upgrade quit callback
	svc.RequestInstallUpdate()
	p = svc.CurrentActionPrompt()
	if p == nil || p.Kind != core.PromptConfirmUpgrade {
		t.Fatalf("expected second PromptConfirmUpgrade, got %+v", p)
	}
	svc.ResolveActionPromptByID(p.ID, "primary")

	select {
	case <-quitCh:
	case <-time.After(3 * time.Second):
		t.Fatal("expected OnRequestUpgradeQuit after confirming risky upgrade")
	}
	if !installed.Load() {
		t.Fatal("expected UpdateInstaller invoked after confirmation")
	}
}

func TestHotUpgradeHandoverVideoSSHTunnelReconnectsSamePortWithoutBrowserPopup(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", cfgDir)

	// Pick a guaranteed free local port to verify exact port preservation across restart
	lnProbe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	origPort := lnProbe.Addr().(*net.TCPAddr).Port
	_ = lnProbe.Close()

	// Process 1: stable running H3 video ComfyUI session with active SSH tunnel on origPort
	svc1 := NewService(false)
	svc1.Vault = vault.New(vault.NewMemoryBackend())
	acc := core.NewDefaultAccountProfile("VideoPro", "video@example.com", core.TierColabPro, core.AuthSystemDefaultOAuth2)
	acc.DeployRecipe = core.RecipeH3Video
	acc.H3Variant = core.H3VariantOriginal
	acc.EnableLLMModule = false
	acc.LocalSSHTunnelPort = 8188 // intentionally different from origPort to verify handover port wins
	svc1.Settings.Accounts = []core.AccountProfile{acc}
	svc1.Settings.SelectedAccountID = acc.ID
	if err := svc1.Settings.Save(svc1.configPath); err != nil {
		t.Fatal(err)
	}

	pPort := origPort
	rt1 := core.NewAccountRuntimeState()
	rt1.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt1.ActiveEndpoint = "m-s-hot-video-1"
	rt1.ActiveHardware = "A100"
	rt1.ServerHealthy = true
	rt1.SessionLocked = true
	rt1.SessionIsVideoComfy = true
	rt1.SessionRecipe = core.RecipeH3Video
	rt1.SessionH3Variant = core.H3VariantOriginal
	rt1.SessionAllocatedOpt = core.AccA100High
	rt1.SessionMatchedRuleID = "rule-a100-80g"
	rt1.SSHTunnelActive = true
	rt1.ActiveSSHTunnelPort = &pPort
	rt1.SessionStartedAt = time.Now().Add(-15 * time.Minute)
	svc1.Runtime[acc.ID] = rt1
	svc1.AvailableUpdate = &updater.ReleaseInfo{
		Version:     "9.9.9",
		TagName:     "v9.9.9",
		AssetName:   "Colab-Tools-v9.9.9-macOS-arm64.zip",
		DownloadURL: "https://example.invalid/update.zip",
		SHA256:      strings.Repeat("d", 64),
	}

	quitCh := make(chan struct{}, 1)
	svc1.UpdateInstaller = func(_ context.Context, _ updater.ReleaseInfo, onProg func(int64, int64)) error {
		onProg(50, 100)
		onProg(100, 100)
		return nil
	}
	svc1.OnRequestUpgradeQuit = func() {
		svc1.Shutdown()
		select {
		case quitCh <- struct{}{}:
		default:
		}
	}

	// Stable running session must upgrade directly without blocking quit or risky prompts
	svc1.RequestInstallUpdate()
	select {
	case <-quitCh:
	case <-time.After(3 * time.Second):
		t.Fatal("expected immediate upgrade quit for stable running video instance")
	}
	if p := svc1.CurrentActionPrompt(); p != nil {
		t.Fatalf("stable running session must not block on confirmation prompt, got %+v", p)
	}
	if _, err := os.Stat(updater.UpgradeHandoverPath()); err != nil {
		t.Fatalf("expected upgrade_handover.json written before relaunch, err=%v", err)
	}

	// Process 2: newly launched version acquires single-instance lock, then loads handover
	svc2 := NewService(false)
	defer svc2.Shutdown()
	svc2.Vault = vault.New(vault.NewMemoryBackend())
	// File must still exist before LoadUpgradeHandover (single-instance lock guard)
	if _, err := os.Stat(updater.UpgradeHandoverPath()); err != nil {
		t.Fatalf("expected handover file untouched before LoadUpgradeHandover, err=%v", err)
	}
	svc2.LoadUpgradeHandover()
	svc2.comfyTunnelWaitTimeout = 3 * time.Second
	svc2.comfyRetryPause = 100 * time.Millisecond
	if _, err := os.Stat(updater.UpgradeHandoverPath()); !os.IsNotExist(err) {
		t.Fatalf("expected upgrade_handover.json consumed after LoadUpgradeHandover, stat err=%v", err)
	}

	var openedURLs []string
	var urlMu sync.Mutex
	svc2.URLOpener = func(u string) {
		urlMu.Lock()
		openedURLs = append(openedURLs, u)
		urlMu.Unlock()
	}
	svc2.NotifySender = func(_, _ string) {}

	// Mock remote telemetry reporting same running A100 ComfyUI endpoint
	fr := &fakeRunner{}
	fr.onShell = func(cmd string) runner.Result {
		switch {
		case strings.Contains(cmd, "usage"):
			return runner.Result{ExitCode: 0, Stdout: "Current balance: 95.00 compute units\nUsage rate: 12.00/hr\nActive assignments: 1\n"}
		case strings.Contains(cmd, "sessions"):
			return runner.Result{ExitCode: 0, Stdout: "[" + acc.SessionName + "] m-s-hot-video-1 | Hardware: A100 | Shape: High-RAM | Variant: GPU\n"}
		case strings.Contains(cmd, "exec"):
			out := strings.Join([]string{
				"NV=NVIDIA A100-SXM4-80GB, 42000, 81920, 8",
				`COMFY_QUEUE={"queue_running":[],"queue_pending":[]}`,
				"WEB_PORT=8188",
				"HEALTH=ok",
			}, "\n")
			return runner.Result{ExitCode: 0, Stdout: out}
		default:
			return runner.Result{ExitCode: 0}
		}
	}
	svc2.Engine = colab.NewEngine(fr, svc2.Vault)

	// Stub SSH starter: verify exact origPort requested and spin up a local HTTP /queue responder on that port
	reconnectedCh := make(chan int, 1)
	var tunnelServer *http.Server
	var tunnelLn net.Listener
	t.Cleanup(func() {
		if tunnelServer != nil {
			_ = tunnelServer.Close()
		}
		if tunnelLn != nil {
			_ = tunnelLn.Close()
		}
	})
	svc2.sshStarter = func(_ *runner.OSRunner, _ core.AccountProfile, localPort, _ int, _ string) (*exec.Cmd, *tunnelStderrBuffer, error) {
		ln, lerr := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", localPort))
		if lerr != nil {
			return nil, nil, lerr
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/queue", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"queue_running":[],"queue_pending":[]}`))
		})
		tunnelLn = ln
		tunnelServer = &http.Server{Handler: mux}
		go func() { _ = tunnelServer.Serve(ln) }()
		select {
		case reconnectedCh <- localPort:
		default:
		}
		return nil, &tunnelStderrBuffer{}, nil
	}

	if ok := svc2.refreshAccount(acc.ID, true); !ok {
		t.Fatal("expected svc2.refreshAccount to succeed")
	}

	select {
	case gotPort := <-reconnectedCh:
		if gotPort != origPort {
			t.Fatalf("expected silent SSH tunnel reconnect on original port %d, got %d", origPort, gotPort)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for silent SSH tunnel reconnect after hot upgrade")
	}

	// Wait briefly for ReconnectSSHTunnelSilently HTTP probe to finish
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := svc2.StateFor(acc.ID)
		if st.SSHTunnelActive && st.ActiveSSHTunnelPort != nil && *st.ActiveSSHTunnelPort == origPort {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	st2 := svc2.StateFor(acc.ID)
	if !st2.SSHTunnelActive || st2.ActiveSSHTunnelPort == nil || *st2.ActiveSSHTunnelPort != origPort {
		t.Fatalf("expected active SSH tunnel on %d, got active=%v port=%v", origPort, st2.SSHTunnelActive, st2.ActiveSSHTunnelPort)
	}
	if !st2.SessionLocked || st2.SessionH3Variant != core.H3VariantOriginal || st2.SessionMatchedRuleID != "rule-a100-80g" {
		t.Fatalf("expected locked session metadata preserved across restart, got %+v", st2)
	}
	urlMu.Lock()
	opened := append([]string(nil), openedURLs...)
	urlMu.Unlock()
	if len(opened) != 0 {
		t.Fatalf("hot upgrade handover must NOT reopen browser tab, got openedURLs=%v", opened)
	}
}

func TestHotUpgradeHandoverLLMProxyRestoresPublicURLAndKeySilently(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", cfgDir)

	svc1 := NewService(false)
	svc1.Vault = vault.New(vault.NewMemoryBackend())
	acc := core.NewDefaultAccountProfile("CoderPro", "coder@example.com", core.TierColabPro, core.AuthSystemDefaultOAuth2)
	acc.DeployRecipe = core.RecipeLLMProxy
	acc.EnableLLMModule = true
	acc.LLMPreset = core.LLMPresetCoder32B
	svc1.Settings.Accounts = []core.AccountProfile{acc}
	svc1.Settings.SelectedAccountID = acc.ID
	if err := svc1.Settings.Save(svc1.configPath); err != nil {
		t.Fatal(err)
	}

	rt1 := core.NewAccountRuntimeState()
	rt1.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt1.ActiveEndpoint = "m-s-hot-llm-1"
	rt1.ActiveHardware = "A100"
	rt1.ServerHealthy = true
	rt1.PublicURL = "https://hot-llm.trycloudflare.com"
	rt1.SessionLocked = true
	rt1.SessionEnableLLM = true
	rt1.SessionRecipe = core.RecipeLLMProxy
	rt1.SessionLLMPreset = core.LLMPresetCoder32B
	rt1.SessionStartedAt = time.Now().Add(-10 * time.Minute)
	svc1.Runtime[acc.ID] = rt1
	svc1.AvailableUpdate = &updater.ReleaseInfo{
		Version:     "9.9.9",
		TagName:     "v9.9.9",
		AssetName:   "Colab-Tools-v9.9.9-macOS-arm64.zip",
		DownloadURL: "https://example.invalid/update.zip",
		SHA256:      strings.Repeat("e", 64),
	}

	quitCh := make(chan struct{}, 1)
	svc1.UpdateInstaller = func(_ context.Context, _ updater.ReleaseInfo, _ func(int64, int64)) error { return nil }
	svc1.OnRequestUpgradeQuit = func() {
		svc1.Shutdown()
		quitCh <- struct{}{}
	}
	svc1.RequestInstallUpdate()
	select {
	case <-quitCh:
	case <-time.After(3 * time.Second):
		t.Fatal("expected upgrade quit for stable running LLM session")
	}

	// Process 2 restores PublicURL and avoids re-notifying LLM ready or opening browser
	svc2 := NewService(false)
	defer svc2.Shutdown()
	svc2.LoadUpgradeHandover()
	// Swap to memory vault pre-seeded with API key so test never touches real macOS Keychain
	svc2.Vault = vault.New(vault.NewMemoryBackend())
	_ = svc2.Vault.SaveLLMAPIKey(acc.ID, "sk-hot-persisted-key")

	var notifCount atomic.Int32
	var openCount atomic.Int32
	svc2.NotifySender = func(_, _ string) { notifCount.Add(1) }
	svc2.URLOpener = func(_ string) { openCount.Add(1) }

	fr := &fakeRunner{}
	fr.onShell = func(cmd string) runner.Result {
		switch {
		case strings.Contains(cmd, "usage"):
			return runner.Result{ExitCode: 0, Stdout: "Current balance: 88.00 compute units\nUsage rate: 12.00/hr\nActive assignments: 1\n"}
		case strings.Contains(cmd, "sessions"):
			return runner.Result{ExitCode: 0, Stdout: "[" + acc.SessionName + "] m-s-hot-llm-1 | Hardware: A100 | Shape: High-RAM | Variant: GPU\n"}
		case strings.Contains(cmd, "exec"):
			out := strings.Join([]string{
				"NV=NVIDIA A100-SXM4-80GB, 31000, 81920, 4",
				"URL=https://hot-llm.trycloudflare.com",
				"HEALTH=ok",
			}, "\n")
			return runner.Result{ExitCode: 0, Stdout: out}
		default:
			return runner.Result{ExitCode: 0}
		}
	}
	svc2.Engine = colab.NewEngine(fr, svc2.Vault)

	if ok := svc2.refreshAccount(acc.ID, true); !ok {
		t.Fatal("expected svc2.refreshAccount for LLM session to succeed")
	}
	time.Sleep(150 * time.Millisecond)

	st2 := svc2.StateFor(acc.ID)
	if st2.PublicURL != "https://hot-llm.trycloudflare.com" || !st2.ServerHealthy {
		t.Fatalf("expected LLM PublicURL and healthy status restored silently, got url=%q healthy=%v", st2.PublicURL, st2.ServerHealthy)
	}
	if key, err := svc2.Vault.LoadLLMAPIKey(acc.ID); err != nil || key != "sk-hot-persisted-key" {
		t.Fatalf("expected persisted API key readable after restart, key=%q err=%v", key, err)
	}
	if notifCount.Load() != 0 || openCount.Load() != 0 {
		t.Fatalf("expected silent LLM handover without redundant alerts or browser popups, notifs=%d opens=%d", notifCount.Load(), openCount.Load())
	}
}

func TestAutoCheckUpdatesLegacyDefaultAndPersist(t *testing.T) {
	cfgDir := t.TempDir()
	cfgPath := cfgDir + "/config.json"
	// Legacy JSON missing autoCheckUpdates must default to true
	if err := os.WriteFile(cfgPath, []byte(`{"accounts":[],"enableNotifications":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := core.LoadAppSettings(cfgPath)
	if !loaded.AutoCheckUpdates {
		t.Fatal("expected legacy config without autoCheckUpdates to default to true")
	}

	// Explicitly turning it off must persist as false
	loaded.AutoCheckUpdates = false
	loaded.SkippedUpdateVersion = "0.3.30"
	if err := loaded.Save(cfgPath); err != nil {
		t.Fatal(err)
	}
	reloaded := core.LoadAppSettings(cfgPath)
	if reloaded.AutoCheckUpdates || reloaded.SkippedUpdateVersion != "0.3.30" {
		t.Fatalf("expected AutoCheckUpdates=false and SkippedUpdateVersion='0.3.30', got auto=%v skipped=%q", reloaded.AutoCheckUpdates, reloaded.SkippedUpdateVersion)
	}
}

func TestUpgradeDoesNotCancelActiveDriveAuthOrInterruptStopping(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	svc := NewService(true)
	defer svc.Shutdown()

	acc := core.NewDefaultAccountProfile("Guarded", "g@example.com", core.TierColabPro, core.AuthSystemDefaultOAuth2)
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.AvailableUpdate = &updater.ReleaseInfo{
		Version:     "9.9.9",
		TagName:     "v9.9.9",
		AssetName:   "Colab-Tools-v9.9.9-macOS-arm64.zip",
		DownloadURL: "https://example.invalid/update.zip",
		SHA256:      strings.Repeat("a", 64),
	}

	// 1. Active Drive auth prompt must NOT be overwritten or signalled false when user clicks upgrade
	driveCh := make(chan bool, 1)
	svc.mu.Lock()
	svc.actionPrompt = &core.UserActionPrompt{ID: "drive-1", Kind: core.PromptDriveAuth, AccountID: acc.ID, Title: "Drive Auth"}
	svc.driveAuthResultCh = driveCh
	svc.mu.Unlock()

	svc.RequestInstallUpdate()
	if p := svc.CurrentActionPrompt(); p == nil || p.Kind != core.PromptDriveAuth {
		t.Fatalf("expected Drive auth prompt preserved untouched, got %+v", p)
	}
	select {
	case v := <-driveCh:
		t.Fatalf("driveAuthResultCh must NOT be signalled when RequestInstallUpdate is deferred, got %v", v)
	default:
	}

	// 2. Active PhaseStopping must block upgrade to protect cloud billing stop verification
	svc.mu.Lock()
	svc.actionPrompt = nil
	svc.driveAuthResultCh = nil
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseStopping}
	svc.Runtime[acc.ID] = rt
	svc.mu.Unlock()

	var installerCalled atomic.Bool
	svc.UpdateInstaller = func(_ context.Context, _ updater.ReleaseInfo, _ func(int64, int64)) error {
		installerCalled.Store(true)
		return nil
	}
	svc.RequestInstallUpdate()
	time.Sleep(80 * time.Millisecond)
	if installerCalled.Load() {
		t.Fatal("installer must not start while an account is in PhaseStopping")
	}
}

func TestSeamlessBackgroundStageReadyAndInstantRestart(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	srv := newMockReleaseServer(t, "v9.9.9", strings.Repeat("e", 64))

	svc := NewService(true)
	defer svc.Shutdown()
	svc.UpdateClient = &updater.Client{
		LatestReleaseURL: srv.URL,
		HTTPClient:       srv.Client(),
		Platform:         "darwin",
		Arch:             "arm64",
	}

	var installerCalls atomic.Int32
	quitCh := make(chan struct{}, 1)
	svc.UpdateInstaller = func(_ context.Context, _ updater.ReleaseInfo, onProg func(int64, int64)) error {
		installerCalls.Add(1)
		onProg(50, 100)
		onProg(100, 100)
		return nil
	}
	svc.OnRequestUpgradeQuit = func() {
		select {
		case quitCh <- struct{}{}:
		default:
		}
	}

	// Background check discovers release and silently stages it without prompting or quitting
	svc.CheckForUpdates(false)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if svc.ViewState().UpdateReady {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	vs := svc.ViewState()
	if !vs.UpdateReady || vs.UpdateStaging || vs.UpdateManualRequired {
		t.Fatalf("expected UpdateReady=true after background staging, got ready=%v staging=%v manual=%v err=%q", vs.UpdateReady, vs.UpdateStaging, vs.UpdateManualRequired, vs.UpdateError)
	}
	if installerCalls.Load() != 1 {
		t.Fatalf("expected UpdateInstaller called once during background staging, got %d", installerCalls.Load())
	}
	select {
	case <-quitCh:
		t.Fatal("background staging must not trigger quit before user clicks restart")
	default:
	}

	// Clicking "重启以安装更新" reuses the staged package and quits immediately without re-downloading
	svc.RequestInstallUpdate()
	select {
	case <-quitCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected immediate OnRequestUpgradeQuit after RequestInstallUpdate on staged update")
	}
	if installerCalls.Load() != 1 {
		t.Fatalf("expected staged update reused without calling installer twice, got %d calls", installerCalls.Load())
	}
}

func TestSkipAndShutdownCleanStagedUpdateWorkDir(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())

	// 1. SkipAvailableUpdate removes unused staged WorkDir
	svc1 := NewService(true)
	defer svc1.Shutdown()
	dir1 := t.TempDir()
	svc1.mu.Lock()
	svc1.AvailableUpdate = &updater.ReleaseInfo{Version: "9.9.9", TagName: "v9.9.9"}
	svc1.stagedUpdate = &stagedUpdate{Info: updater.ReleaseInfo{Version: "9.9.9"}, WorkDir: dir1}
	svc1.mu.Unlock()

	svc1.SkipAvailableUpdate()
	if _, err := os.Stat(dir1); !os.IsNotExist(err) {
		t.Fatalf("expected staged WorkDir removed on skip, stat err=%v", err)
	}

	// 2. Normal Shutdown removes unused staged WorkDir
	svc2 := NewService(true)
	dir2 := t.TempDir()
	svc2.mu.Lock()
	svc2.stagedUpdate = &stagedUpdate{Info: updater.ReleaseInfo{Version: "9.9.9"}, WorkDir: dir2}
	svc2.mu.Unlock()
	svc2.Shutdown()
	if _, err := os.Stat(dir2); !os.IsNotExist(err) {
		t.Fatalf("expected staged WorkDir removed on normal shutdown, stat err=%v", err)
	}

	// 3. Upgrade-exit Shutdown preserves staged WorkDir for the detached replace helper
	svc3 := NewService(true)
	dir3 := t.TempDir()
	svc3.mu.Lock()
	svc3.stagedUpdate = &stagedUpdate{Info: updater.ReleaseInfo{Version: "9.9.9"}, WorkDir: dir3}
	svc3.upgradeExiting = true
	svc3.mu.Unlock()
	svc3.Shutdown()
	if _, err := os.Stat(dir3); err != nil {
		t.Fatalf("expected staged WorkDir preserved during upgrade exit, stat err=%v", err)
	}
}

func TestUpgradeGuardsStoppingCompositeKeyManualGuideDriveAuthAndSkipCancelsStaging(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	svc := NewService(true)
	defer svc.Shutdown()

	acc := core.NewDefaultAccountProfile("Main", "m@example.com", core.TierColabPro, core.AuthSystemDefaultOAuth2)
	svc.Settings.Accounts = []core.AccountProfile{acc}

	// 1. Composite stoppingSessions key ("accID|old-session") must block upgrade even if rt.Phase != PhaseStopping
	svc.mu.Lock()
	svc.stoppingSessions[acc.ID+"|legacy-session"] = true
	svc.AvailableUpdate = &updater.ReleaseInfo{Version: "9.9.9", TagName: "v9.9.9", SHA256: strings.Repeat("a", 64)}
	svc.mu.Unlock()

	var called atomic.Bool
	svc.UpdateInstaller = func(_ context.Context, _ updater.ReleaseInfo, _ func(int64, int64)) error {
		called.Store(true)
		return nil
	}
	svc.RequestInstallUpdate()
	time.Sleep(60 * time.Millisecond)
	if called.Load() {
		t.Fatal("upgrade must be blocked when stoppingSessions holds composite accountID|sessionName key")
	}

	// 2. Manual-guide branch must NOT overwrite active Drive auth prompt or signal driveAuthResultCh
	driveCh := make(chan bool, 1)
	svc.mu.Lock()
	delete(svc.stoppingSessions, acc.ID+"|legacy-session")
	svc.updateManualRequired = true
	svc.actionPrompt = &core.UserActionPrompt{ID: "drive-guard", Kind: core.PromptDriveAuth, AccountID: acc.ID, Title: "Drive Auth"}
	svc.driveAuthResultCh = driveCh
	svc.mu.Unlock()

	svc.RequestInstallUpdate()
	if p := svc.CurrentActionPrompt(); p == nil || p.Kind != core.PromptDriveAuth {
		t.Fatalf("manual guide must not replace active Drive auth prompt, got %+v", p)
	}
	select {
	case v := <-driveCh:
		t.Fatalf("driveAuthResultCh must not be signalled by manual guide branch, got %v", v)
	default:
	}

	// 3. Skipping while staging is in progress cancels context immediately and clears UpdateStaging
	svc.mu.Lock()
	svc.actionPrompt = nil
	svc.driveAuthResultCh = nil
	svc.updateManualRequired = false
	svc.AvailableUpdate = nil
	svc.mu.Unlock()

	srv := newMockReleaseServer(t, "v9.9.9", strings.Repeat("f", 64))
	svc.UpdateClient = &updater.Client{LatestReleaseURL: srv.URL, HTTPClient: srv.Client(), Platform: "darwin", Arch: "arm64"}
	startedCh := make(chan struct{}, 1)
	cancelledCh := make(chan struct{}, 1)
	svc.UpdateInstaller = func(ctx context.Context, _ updater.ReleaseInfo, _ func(int64, int64)) error {
		select {
		case startedCh <- struct{}{}:
		default:
		}
		<-ctx.Done()
		select {
		case cancelledCh <- struct{}{}:
		default:
		}
		return ctx.Err()
	}

	svc.CheckForUpdates(false)
	select {
	case <-startedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected background staging to start")
	}
	svc.SkipAvailableUpdate()
	select {
	case <-cancelledCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected SkipAvailableUpdate to cancel in-flight staging context")
	}
	if vs := svc.ViewState(); vs.UpdateStaging || vs.UpdateReady || vs.AvailableUpdate != nil {
		t.Fatalf("expected clean state after skip during staging, got staging=%v ready=%v avail=%+v", vs.UpdateStaging, vs.UpdateReady, vs.AvailableUpdate)
	}

	// 4. Same version with different SHA-256 invalidates stale staged package
	infoA := updater.ReleaseInfo{Version: "9.9.9", TagName: "v9.9.9", AssetName: "a.zip", SHA256: strings.Repeat("1", 64), DownloadURL: "https://example.invalid/a.zip"}
	infoB := updater.ReleaseInfo{Version: "9.9.9", TagName: "v9.9.9", AssetName: "a.zip", SHA256: strings.Repeat("2", 64), DownloadURL: "https://example.invalid/a.zip"}
	svc.mu.Lock()
	svc.AvailableUpdate = &infoB
	svc.stagedUpdate = &stagedUpdate{Info: infoA, CustomPrepared: true}
	svc.mu.Unlock()
	if svc.ViewState().UpdateReady {
		t.Fatal("UpdateReady must be false when SHA-256 differs for same version")
	}
}
