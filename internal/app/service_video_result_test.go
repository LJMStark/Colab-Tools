package app

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/colab"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/runner"
)

func newResultService(t *testing.T, acc core.AccountProfile, historyPath string, run func(string, runner.RunOptions) runner.Result) *Service {
	t.Helper()
	svc := NewService(true)
	t.Cleanup(svc.Shutdown)
	svc.Settings.Accounts = []core.AccountProfile{acc}
	svc.Settings.SelectedAccountID = acc.ID
	svc.downloadBaseDir = filepath.Join(filepath.Dir(historyPath), "downloads")
	svc.History = core.LoadHistoryStore(historyPath)
	svc.Engine = colab.NewEngine(&fakeRunner{onShellOpts: run}, svc.Vault)
	return svc
}

func TestVideoResultRecordsPublishedDownloadsAndRevealsOnlyExistingVideos(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/queue":
			fmt.Fprint(w, `{"queue_running":[],"queue_pending":[]}`)
		case r.URL.Query().Get("filename") == "new.mp4":
			fmt.Fprint(w, "content")
		case r.URL.Query().Get("filename") == "missing.mp4":
			w.WriteHeader(http.StatusPartialContent)
			fmt.Fprint(w, "partial")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	acc := core.NewDefaultAccountProfile("Video", "video@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	path := filepath.Join(t.TempDir(), "history.json")
	stopRunner := resultRunner(acc, "No active sessions.\n", "")
	svc := newResultService(t, acc, path, func(cmd string, opts runner.RunOptions) runner.Result {
		if strings.Contains(opts.Stdin, "TEMP_LIST_JSON") || strings.Contains(cmd, "download") {
			return runner.Result{ExitCode: 1}
		}
		return stopRunner(cmd, opts)
	})
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-video"
	rt.SessionStartedAt = time.Now().Add(-time.Hour)
	rt.SSHTunnelActive, rt.ActiveSSHTunnelPort = true, &port
	rt.SessionNewVideoCount = 2
	rt.SessionOutputs = []core.SessionVideoOutput{{Filename: "new.mp4"}, {Filename: "missing.mp4"}}
	svc.Runtime[acc.ID] = rt
	if err := os.MkdirAll(svc.downloadBaseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(svc.downloadBaseDir, "new.mp4"), []byte("older"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc.DownloadAllTempVideos(acc.ID)
	svc.StopAccountSession(acc.ID, "", "")
	restarted := newResultService(t, acc, path, stopRunner)
	rec, ok := restarted.LatestVideoResult(acc.ID)
	if !ok || !rec.VideoResult.StopVerified || !rec.VideoResult.Partial ||
		strings.Join(rec.VideoResult.Downloads, ",") != "new-2.mp4" {
		t.Fatalf("incorrect download evidence: %+v", rec.VideoResult)
	}
	var revealed string
	restarted.revealFileFn = func(name string) { revealed = name }
	restarted.RevealVideoDownload(rec)
	if revealed != filepath.Join(svc.downloadBaseDir, "new-2.mp4") {
		t.Fatalf("did not reveal the actual download: %q", revealed)
	}
	if err := os.Remove(revealed); err != nil {
		t.Fatal(err)
	}
	revealed = ""
	otherFile := filepath.Join(filepath.Dir(path), "outside.mp4")
	if err := os.WriteFile(otherFile, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(otherFile, filepath.Join(svc.downloadBaseDir, "link.mp4")); err != nil {
		t.Logf("symlinks unavailable: %v", err)
	}
	rec.VideoResult.Downloads = append(rec.VideoResult.Downloads, "../outside.mp4", otherFile, "link.mp4")
	restarted.RevealVideoDownload(rec)
	if revealed != "" {
		t.Fatalf("revealed an unrelated file: %q", revealed)
	}
}

func TestVideoResultKeepsSameNameInDifferentOutputDirectories(t *testing.T) {
	acc := core.NewDefaultAccountProfile("Video", "video@example.com", core.TierFree, core.AuthSystemDefaultOAuth2)
	runnerFn := resultRunner(acc, "No active sessions.\n", "")
	svc := newResultService(t, acc, filepath.Join(t.TempDir(), "history.json"), func(cmd string, opts runner.RunOptions) runner.Result {
		if strings.Contains(opts.Stdin, "TEMP_LIST_JSON") {
			return runner.Result{Stdout: `TEMP_LIST_JSON={"files":[{"filename":"same.mp4","type":"/content/output"},{"filename":"same.mp4","type":"/content/ComfyUI/output"}],"complete":false}`}
		}
		if strings.Contains(cmd, "download") {
			return runner.Result{ExitCode: 1}
		}
		return runnerFn(cmd, opts)
	})
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.SessionStartedAt = time.Now().Add(-time.Hour)
	rt.ActiveEndpoint = "ep-video"
	rt.EffectiveOutputDir = "/content/drive/MyDrive/ColabTools/outputs"
	rt.SessionOutputs = []core.SessionVideoOutput{{Filename: "same.mp4", SavedToDrive: true}}
	svc.Runtime[acc.ID] = rt
	svc.DownloadAllTempVideos(acc.ID)
	svc.StopAccountSession(acc.ID, "", "")
	rec, ok := svc.LatestVideoResult(acc.ID)
	v := rec.VideoResult
	if !ok || v.TempCount != 2 || !v.Partial || len(v.Outputs) != 3 || !v.Outputs[0].SavedToDrive ||
		v.Outputs[1].SavedToDrive || v.Outputs[2].SavedToDrive || len(v.Downloads) != 0 {
		t.Fatalf("same-named temp files lost or treated as saved: %+v", v)
	}
}

func TestManualStopUsesTheSameTemporaryEvidenceAsHome(t *testing.T) {
	acc := core.NewDefaultAccountProfile("Video", "", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	svc := newResultService(t, acc, filepath.Join(t.TempDir(), "history.json"), nil)
	rt := core.NewAccountRuntimeState()
	rt.Phase.Kind, rt.ActiveEndpoint = core.PhaseRunning, "video"
	rt.DriveMountedKnown, rt.DriveActuallyMounted = true, false
	rt.SessionNewVideoCount, rt.TempOutputScanKnown = 4, true
	for _, count := range []int{0, -1, 2} {
		rt.TempOutputVideos = count
		svc.Runtime[acc.ID] = rt
		svc.RequestConfirmStop(acc.ID)
		p := svc.CurrentActionPrompt()
		if p == nil || strings.Contains(p.Message, "0.00 CU/h") || strings.Contains(p.Message, "立即释放") ||
			strings.Contains(p.Message, "4 条") || (p.SecondaryLabel == "先下载到本机") != (count != 0) ||
			(count < 0 && !strings.Contains(p.Message, "未确认")) || (count > 0 && !strings.Contains(p.Message, "2 条")) {
			t.Fatalf("temporary scan %d: %+v", count, p)
		}
		svc.PresentActionPrompt(nil)
	}
}

func TestAllDownloadsProtectTheInventoryScanFromIdleShutdown(t *testing.T) {
	acc := core.NewDefaultAccountProfile("Video", "", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	now := time.Now()
	var svc *Service
	scans := 0
	svc = newResultService(t, acc, filepath.Join(t.TempDir(), "history.json"), func(_ string, opts runner.RunOptions) runner.Result {
		if !strings.Contains(opts.Stdin, "TEMP_LIST_JSON") {
			return runner.Result{ExitCode: 1}
		}
		scans++
		if !svc.StateFor(acc.ID).DownloadingOutput {
			t.Fatal("the runtime can shut down while the remote file list is being read")
		}
		svc.handleOneSecondTick(now)
		if !svc.StateFor(acc.ID).TempGuardGraceUntil.After(now) {
			t.Fatal("idle shutdown grace expired during file discovery")
		}
		return runner.Result{Stdout: `TEMP_LIST_JSON={"files":[],"complete":true}`}
	})
	rt := core.NewAccountRuntimeState()
	rt.Phase.Kind, rt.ActiveEndpoint = core.PhaseRunning, "video"
	rt.SessionStartedAt = now.Add(-time.Hour)
	rt.IdleSeconds, rt.TempOutputScanKnown, rt.TempOutputVideos = 3600, true, 1
	rt.ActivitySignal = core.ActivitySignal{Kind: core.SignalIdle, ObservedAt: now}
	rt.WatchdogDeferredForTempOutputs, rt.TempGuardGraceUntil = true, now.Add(-time.Second)
	svc.Runtime[acc.ID] = rt
	svc.DownloadAllTempVideos(acc.ID)
	if scans != 1 || svc.StateFor(acc.ID).DownloadingOutput {
		t.Fatal("an empty list should finish the download and resume the idle timer")
	}
}

func TestVideoResultIgnoresDownloadsFromReplacedSession(t *testing.T) {
	acc := core.NewDefaultAccountProfile("Video", "video@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	svc := newResultService(t, acc, filepath.Join(t.TempDir(), "history.json"), resultRunner(acc, "No active sessions.\n", ""))
	entered := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/queue" {
			fmt.Fprint(w, `{"queue_running":[],"queue_pending":[]}`)
			return
		}
		close(entered)
		<-release
		fmt.Fprint(w, "old-session-video")
	}))
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-video"
	rt.SessionStartedAt = time.Now().Add(-time.Hour)
	rt.SSHTunnelActive, rt.ActiveSSHTunnelPort = true, &port
	rt.SessionOutputs = []core.SessionVideoOutput{{Filename: "previous.mp4"}}
	svc.Runtime[acc.ID] = rt
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.DownloadLatestSessionVideo(acc.ID)
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("download did not start")
	}
	svc.mu.Lock()
	rt.SessionStartedAt = time.Now()
	rt.SessionOutputs = nil
	rt.DownloadingOutput = true
	svc.Runtime[acc.ID] = rt
	svc.mu.Unlock()
	close(release)
	<-done
	if current := svc.StateFor(acc.ID); current.VideoResult != nil || !current.DownloadingOutput {
		t.Fatalf("old download modified new session: %+v", current)
	}
}

func resultRunner(acc core.AccountProfile, sessions, telemetry string) func(string, runner.RunOptions) runner.Result {
	return func(cmd string, opts runner.RunOptions) runner.Result {
		switch {
		case strings.Contains(cmd, "whoami"):
			return runner.Result{Stdout: "Email: " + acc.Email + "\n"}
		case strings.Contains(cmd, "usage"):
			return runner.Result{Stdout: "Current balance: 100.00 compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n"}
		case strings.Contains(cmd, "sessions"):
			return runner.Result{Stdout: strings.ReplaceAll(sessions, "[video]", "["+acc.SessionName+"]")}
		case strings.Contains(opts.Stdin, "SESSION_OUTPUTS_JSON"):
			return runner.Result{Stdout: telemetry}
		case strings.Contains(opts.Stdin, "FLUSH_OK"):
			return runner.Result{Stdout: "FLUSH_OK workflows=1 snapshot_nodes=0\n"}
		}
		return runner.Result{}
	}
}

const liveVideoSession = "[video] ep-video | Hardware: L4 | Shape: Standard | Variant: GPU\n"
const mixedVideoSample = `DRIVE_MOUNTED=1
OUT_VIDEOS=399
SESSION_NEW_VIDEOS=5
SESSION_OUTPUTS_JSON=[{"filename":"new.mp4","savedToDrive":false},{"filename":"on drive.mp4","subfolder":"dir","savedToDrive":true}]
TEMP_OUT_VIDEOS=2
`

func TestVideoResultPersistsAfterVerifiedStopAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	acc := core.NewDefaultAccountProfile("Video", "video@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	svc := newResultService(t, acc, path, resultRunner(acc, liveVideoSession, mixedVideoSample))
	svc.RefreshAccount(acc.ID, true, false)
	if _, ok := svc.LatestVideoResult(acc.ID); ok {
		t.Fatal("active session reported a final result")
	}
	svc.Shutdown()

	resumed := newResultService(t, acc, path, resultRunner(acc, liveVideoSession, "SESSION_NEW_VIDEOS=0\nSESSION_OUTPUTS_JSON=[]\n"))
	resumed.RefreshAccount(acc.ID, true, false)
	resumed.Engine = colab.NewEngine(&fakeRunner{onShellOpts: resultRunner(acc, "No active sessions.\n", "")}, resumed.Vault)
	resumed.StopAccountSession(acc.ID, "", "空闲自动关机")
	if rt := resumed.StateFor(acc.ID); rt.VideoResult != nil || len(rt.SessionOutputs) != 0 || rt.Phase.Kind != core.PhaseOffline {
		t.Fatalf("session was not cleared: %+v", rt)
	}
	resumed.Shutdown()

	restarted := newResultService(t, acc, path, resultRunner(acc, "", ""))
	other := core.NewDefaultAccountProfile("Other", "other@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	restarted.Settings.Accounts = append(restarted.Settings.Accounts, other)
	restarted.Settings.SelectedAccountID = other.ID
	if _, ok := restarted.LatestVideoResult(other.ID); ok {
		t.Fatal("result leaked into a different account")
	}
	rec, ok := restarted.LatestVideoResult(acc.ID)
	if !ok || !rec.VideoResult.StopVerified || rec.ShutdownReason != core.ShutdownAutoIdle {
		t.Fatalf("missing verified automatic stop: %+v", rec)
	}
	v := rec.VideoResult
	if v.ObservedCount != 5 || v.TempCount != 2 || !v.Partial || len(v.Outputs) != 2 ||
		v.Outputs[0].SavedToDrive || !v.Outputs[1].SavedToDrive || v.Outputs[1].Subfolder != "dir" {
		t.Fatalf("expected only observed files from this session: %+v", v)
	}
	var opened string
	restarted.URLOpener = func(u string) { opened = u }
	restarted.OpenVideoResultDrive(rec)
	target, err := url.Parse(opened)
	if err != nil || target.Host != "drive.google.com" || target.Query().Get("q") != "on drive.mp4" || target.Query().Get("authuser") != acc.Email {
		t.Fatalf("wrong Drive search: %q, %v", opened, err)
	}
}

func TestVideoResultDoesNotTurnLostOrUnverifiedSessionsIntoSuccess(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply string
	}{
		{"failed verification", "malformed"},
		{"orphan", "[?] ep-video | Hardware: L4\n"},
		{"same name", liveVideoSession},
		{"name reused", "[video] ep-replacement | Hardware: T4\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			acc := core.NewDefaultAccountProfile("Video", "video@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
			path := filepath.Join(t.TempDir(), "history.json")
			svc := newResultService(t, acc, path, resultRunner(acc, liveVideoSession, mixedVideoSample))
			err := svc.History.AddRecord(core.HistoryRecord{
				ID: "older", Kind: core.HistoryKindSession, AccountID: acc.ID, StartedAt: time.Now().Add(-time.Hour),
				VideoResult: &core.VideoResult{StopVerified: true},
			})
			if err != nil {
				t.Fatal(err)
			}
			svc.RefreshAccount(acc.ID, true, false)
			svc.Engine = colab.NewEngine(&fakeRunner{onShellOpts: resultRunner(acc, tc.reply, "")}, svc.Vault)
			if svc.stopAccountSessionVerified(acc.ID, "", "") {
				t.Fatal("reported stop without evidence")
			}
			if _, ok := svc.LatestVideoResult(acc.ID); ok {
				t.Fatal("showed an old successful stop while verification was unresolved")
			}
			if got := svc.StateFor(acc.ID).LastErrorAction; got != "open_colab_web" {
				t.Fatalf("expected Colab recovery action, got %q", got)
			}
			if tc.name != "failed verification" {
				return
			}
			restarted := newResultService(t, acc, path, resultRunner(acc, "No active sessions.\n", ""))
			if _, ok := restarted.LatestVideoResult(acc.ID); ok {
				t.Fatal("unsettled session fell through to previous successful stop after restart")
			}
			restarted.RefreshAccount(acc.ID, true, false)
			rec, ok := restarted.LatestVideoResult(acc.ID)
			if !ok || rec.VideoResult.StopVerified || rec.ShutdownReason != core.ShutdownExternalOrLost || len(rec.VideoResult.Outputs) != 2 {
				t.Fatalf("lost session must preserve files without claiming a verified stop: %+v", rec)
			}
		})
	}
}

func TestVideoResultSeparatesProbeLimitMountAndInventory(t *testing.T) {
	acc := core.NewDefaultAccountProfile("Video", "video@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	for _, n := range []int{0, 1, 50} {
		t.Run(fmt.Sprintf("listed-%d", n), func(t *testing.T) {
			svc := newResultService(t, acc, filepath.Join(t.TempDir(), "history.json"), resultRunner(acc, "No active sessions.\n", ""))
			rt := core.NewAccountRuntimeState()
			rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
			rt.SessionStartedAt = time.Now().Add(-time.Hour)
			rt.ActiveEndpoint = "ep"
			rt.DriveMountedKnown, rt.DriveActuallyMounted = true, true
			rt.RenderedVideoCount = 420
			rt.SessionNewVideoCount = n
			for i := range n {
				rt.SessionOutputs = append(rt.SessionOutputs, core.SessionVideoOutput{Filename: fmt.Sprintf("file-%d.mp4", i)})
			}
			svc.Runtime[acc.ID] = rt
			svc.StopAccountSession(acc.ID, "", "")
			rec, ok := svc.LatestVideoResult(acc.ID)
			if !ok || rec.VideoResult.ObservedCount != n || len(rec.VideoResult.Outputs) != n || rec.VideoResult.TempCount != -1 ||
				rec.VideoResult.Partial != (n == 50) {
				t.Fatalf("session count or coverage inferred from wrong source: %+v", rec.VideoResult)
			}
			svc.URLOpener = func(string) { t.Error("mount was treated as a checked file") }
			svc.OpenVideoResultDrive(rec)
		})
	}
}

func TestVideoResultIgnoresStaleStopAndTelemetry(t *testing.T) {
	for _, operation := range []string{"stop", "telemetry", "refresh"} {
		t.Run(operation, func(t *testing.T) {
			acc := core.NewDefaultAccountProfile("Video", "video@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
			entered := make(chan struct{})
			release := make(chan struct{})
			fake := resultRunner(acc, "No active sessions.\n", mixedVideoSample)
			svc := newResultService(t, acc, filepath.Join(t.TempDir(), "history.json"), func(cmd string, opts runner.RunOptions) runner.Result {
				if strings.Contains(cmd, "sessions") || strings.Contains(opts.Stdin, "SESSION_OUTPUTS_JSON") {
					close(entered)
					<-release
				}
				return fake(cmd, opts)
			})
			rt := core.NewAccountRuntimeState()
			rt.ActiveEndpoint = "reused"
			rt.SessionStartedAt = time.Now().Add(-time.Hour)
			rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
			rt.SessionOutputs = []core.SessionVideoOutput{{Filename: "old.mp4"}}
			svc.Runtime[acc.ID] = rt
			done := make(chan struct{})
			go func() {
				defer close(done)
				switch operation {
				case "stop":
					svc.StopAccountSession(acc.ID, "", "")
				case "telemetry":
					svc.fetchAndApplyTelemetry(acc, "reused")
				case "refresh":
					svc.RefreshAccount(acc.ID, true, false)
				}
			}()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				close(release)
				t.Fatal("probe did not start")
			}
			rt.SessionStartedAt = time.Now()
			rt.SessionOutputs = []core.SessionVideoOutput{{Filename: "current.mp4"}}
			svc.mu.Lock()
			svc.Runtime[acc.ID] = rt
			svc.mu.Unlock()
			close(release)
			<-done
			current := svc.StateFor(acc.ID)
			if !current.Phase.IsRunning() || len(current.SessionOutputs) != 1 || current.SessionOutputs[0].Filename != "current.mp4" {
				t.Fatalf("late response replaced the new session: %+v", current)
			}
			if records, _ := svc.HistorySnapshot(core.HistoryFilter{}); len(records) != 0 {
				t.Fatalf("late response created a closed record: %+v", records)
			}
		})
	}
}
