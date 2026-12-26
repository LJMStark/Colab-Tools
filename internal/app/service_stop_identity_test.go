package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/runner"
)

func TestStopRejectsSwitchedDefaultGoogleAccount(t *testing.T) {
	acc := core.NewDefaultAccountProfile("Original", "a@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	acc.UseGoogleDrive = true
	server := resultRunner(acc, "No active sessions.\n", "")
	var flushed, stopped bool
	svc := newResultService(t, acc, filepath.Join(t.TempDir(), "history.json"), func(cmd string, opts runner.RunOptions) runner.Result {
		switch {
		case strings.Contains(cmd, "whoami"):
			return runner.Result{Stdout: "Email: b@example.com\n"}
		case strings.Contains(cmd, "exec"):
			flushed = true
		case strings.Contains(cmd, "stop"):
			stopped = true
		}
		return server(cmd, opts)
	})
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-a"
	rt.SessionStartedAt = time.Now().Add(-time.Hour)
	rt.SessionIsVideoComfy = true
	svc.Runtime[acc.ID] = rt
	var notice string
	svc.NotifySender = func(title, body string) { notice = title + body }

	svc.StopAccountSession(acc.ID, "", "空闲自动关机")
	rec, ok := svc.LatestVideoResult(acc.ID)
	if flushed || stopped || ok {
		t.Fatalf("other account received flush=%v stop=%v, original account result=%+v", flushed, stopped, rec.VideoResult)
	}
	rt = svc.StateFor(acc.ID)
	if !rt.Phase.IsRunning() || rt.ActiveEndpoint != "ep-a" || rt.LastErrorAction != "open_colab_web" {
		t.Fatalf("lost original session or recovery action: phase=%v endpoint=%s action=%s", rt.Phase, rt.ActiveEndpoint, rt.LastErrorAction)
	}
	problem := svc.ViewState().Problem
	for _, msg := range []string{rt.LastErrorTitle + rt.LastError, notice, problem.Title + problem.Message} {
		if !strings.Contains(msg, "账号") || !strings.Contains(msg, "扣点") || !strings.Contains(msg, "Colab") {
			t.Errorf("missing account, billing or recovery advice: %q", msg)
		}
	}
}

func TestStopRechecksAccountAndFallsBackOnlyToOriginalSession(t *testing.T) {
	for _, tc := range []struct {
		name             string
		before, after    string
		liveEndpoint     string
		wantStop, wantOK bool
	}{
		{"matching email", "A@Example.com", "a@example.com", "", true, true},
		{"switched after stop", "a@example.com", "b@example.com", "", true, false},
		{"lost identity after stop", "a@example.com", "", "", true, false},
		{"whoami down but original session matched", "", "", "ep-a", true, false},
		{"whoami recovered", "", "a@example.com", "ep-a", true, true},
		{"whoami down and name reused", "", "", "ep-b", false, false},
		{"no identity or session data", "", "", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			acc := core.NewDefaultAccountProfile("Original", "a@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
			acc.UseGoogleDrive = false
			server := resultRunner(acc, "No active sessions.\n", "")
			stopped := false
			svc := newResultService(t, acc, filepath.Join(t.TempDir(), "history.json"), func(cmd string, opts runner.RunOptions) runner.Result {
				switch {
				case strings.Contains(cmd, "whoami"):
					email := tc.before
					if stopped {
						email = tc.after
					}
					if email == "" {
						return runner.Result{ExitCode: 1, TimedOut: true}
					}
					return runner.Result{Stdout: "Email: " + email + "\n"}
				case strings.Contains(cmd, "sessions") && !stopped:
					if tc.liveEndpoint == "" {
						return runner.Result{ExitCode: 1, TimedOut: true}
					}
					return runner.Result{Stdout: "[" + acc.SessionName + "] " + tc.liveEndpoint + " | Hardware: L4\n"}
				case strings.Contains(cmd, "stop"):
					stopped = true
				}
				return server(cmd, opts)
			})
			rt := core.NewAccountRuntimeState()
			rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
			rt.ActiveEndpoint = "ep-a"
			rt.SessionStartedAt = time.Now().Add(-time.Hour)
			svc.Runtime[acc.ID] = rt
			ok := svc.stopAccountSessionVerified(acc.ID, "", "空闲自动关机")
			rec, settled := svc.LatestVideoResult(acc.ID)
			if stopped != tc.wantStop || ok != tc.wantOK || settled != tc.wantOK || settled && !rec.VideoResult.StopVerified {
				t.Fatalf("stop=%v verified=%v settled=%v result=%+v", stopped, ok, settled, rec.VideoResult)
			}
			if !tc.wantOK {
				current := svc.StateFor(acc.ID)
				if !current.Phase.IsRunning() || current.LastErrorAction != "open_colab_web" ||
					svc.History.InFlightByAccount()[acc.ID].Endpoint != "ep-a" {
					t.Fatal("could not recover original running session after failed identity check")
				}
			}
		})
	}
}

func TestStopChecksDefaultAccountAgainAfterDriveFlush(t *testing.T) {
	acc := core.NewDefaultAccountProfile("Original", "a@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	acc.UseGoogleDrive = true
	server := resultRunner(acc, "No active sessions.\n", "")
	var flushed, stopped bool
	svc := newResultService(t, acc, filepath.Join(t.TempDir(), "history.json"), func(cmd string, opts runner.RunOptions) runner.Result {
		switch {
		case strings.Contains(cmd, "exec"):
			flushed = true
			return runner.Result{Stdout: "FLUSH_OK\n"}
		case strings.Contains(cmd, "whoami") && flushed:
			return runner.Result{Stdout: "Email: other@example.com\n"}
		case strings.Contains(cmd, "stop"):
			stopped = true
		}
		return server(cmd, opts)
	})
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-a"
	rt.SessionStartedAt = time.Now().Add(-time.Hour)
	svc.Runtime[acc.ID] = rt
	if svc.StopAllManagedSessions() || !flushed || stopped {
		t.Fatalf("account switched while saving workflow: flush=%v stop=%v", flushed, stopped)
	}
}

func TestStopIsolatedAccountUsesBoundCredentials(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	acc := core.NewDefaultAccountProfile("Isolated", "bound@example.com", core.TierAIPro, core.AuthIsolatedVaultADC)
	acc.UseGoogleDrive = false
	server := resultRunner(acc, "No active sessions.\n", "")
	stopped := false
	svc := newResultService(t, acc, filepath.Join(t.TempDir(), "history.json"), func(cmd string, opts runner.RunOptions) runner.Result {
		if strings.Contains(cmd, "whoami") || !strings.Contains(cmd, "--auth=adc") {
			t.Fatal("isolated shutdown consulted the system default account")
		}
		if strings.Contains(cmd, "stop") {
			stopped = true
		}
		return server(cmd, opts)
	})
	if err := svc.Vault.SaveADCCredentials(acc.ID, `{"client_id":"test","refresh_token":"test"}`); err != nil {
		t.Fatal(err)
	}
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-bound"
	rt.SessionStartedAt = time.Now().Add(-time.Hour)
	svc.Runtime[acc.ID] = rt
	if !svc.StopAccountManagedSessions(acc.ID) || !stopped {
		t.Fatal("isolated account did not stop via its own credentials")
	}
}

func TestStopSkipsReplacementWhileCheckingIdentity(t *testing.T) {
	acc := core.NewDefaultAccountProfile("Original", "a@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	acc.UseGoogleDrive = true
	server := resultRunner(acc, "No active sessions.\n", "")
	var svc *Service
	svc = newResultService(t, acc, filepath.Join(t.TempDir(), "history.json"), func(cmd string, opts runner.RunOptions) runner.Result {
		switch {
		case strings.Contains(cmd, "whoami"):
			svc.mu.Lock()
			replacement := core.NewAccountRuntimeState()
			replacement.Phase = core.InstancePhase{Kind: core.PhaseRunning}
			replacement.ActiveEndpoint = "ep-replacement"
			replacement.SessionStartedAt = time.Now()
			svc.Runtime[acc.ID] = replacement
			svc.mu.Unlock()
		case strings.Contains(cmd, "exec"), strings.Contains(cmd, "stop"):
			t.Error("stale stop operated on the replacement session")
		}
		return server(cmd, opts)
	})
	rt := core.NewAccountRuntimeState()
	rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
	rt.ActiveEndpoint = "ep-original"
	rt.SessionStartedAt = time.Now().Add(-time.Hour)
	svc.Runtime[acc.ID] = rt
	if svc.stopAccountSessionVerified(acc.ID, "", "") || svc.StateFor(acc.ID).ActiveEndpoint != "ep-replacement" {
		t.Fatal("replacement session was treated as the original")
	}
}
