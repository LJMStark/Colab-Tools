package colab_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/colab"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/doctor"
	"github.com/LJMStark/Colab-Tools/internal/runner"
	"github.com/LJMStark/Colab-Tools/internal/vault"
)

func TestInstalledIntelCLI(t *testing.T) {
	if os.Getenv("COLAB_TOOLS_TEST_INTEL_CLI") != "1" {
		t.Skip("requires the packaged Intel setup")
	}
	r := runner.NewOSRunner()
	report := doctor.Inspect(t.Context(), r)
	if report.RecommendedMethod != doctor.MethodIntelMac || !report.ColabInstalled || report.ColabPath != filepath.Join(runner.IntelCLIBinDir(), "colab") {
		t.Fatalf("Intel setup was not detected: %+v", report)
	}
	ticket, err := colab.NewEngine(r, nil).BeginOfficialOAuthFlow(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ticket.AuthURL, "https://accounts.google.com/") {
		t.Fatal("expected a Google authorization URL")
	}
	t.Logf("Detected Colab %s and initialized Google sign-in", report.ColabVersion)
}

type mockRunner struct {
	mu                sync.Mutex
	onShell           func(cmd string) runner.Result
	onShellOpts       func(cmd string, opts runner.RunOptions) runner.Result
	onLookPath        func(name string) string
	onLookPathContext func(context.Context, string) (string, error)
	commands          []string
}

func (m *mockRunner) Run(_ context.Context, name string, args []string, opts runner.RunOptions) runner.Result {
	cmd := name + " " + strings.Join(args, " ")
	m.mu.Lock()
	m.commands = append(m.commands, cmd)
	fn := m.onShell
	fnOpts := m.onShellOpts
	m.mu.Unlock()
	if fnOpts != nil {
		return fnOpts(cmd, opts)
	}
	if fn != nil {
		return fn(cmd)
	}
	return runner.Result{}
}

func (m *mockRunner) RunShell(_ context.Context, shellCmd string, opts runner.RunOptions) runner.Result {
	m.mu.Lock()
	m.commands = append(m.commands, shellCmd)
	fn := m.onShell
	fnOpts := m.onShellOpts
	m.mu.Unlock()
	if fnOpts != nil {
		return fnOpts(shellCmd, opts)
	}
	if fn != nil {
		return fn(shellCmd)
	}
	return runner.Result{}
}

func (m *mockRunner) RunStreamingShell(_ context.Context, _ string, _ time.Duration, _ func(string)) runner.Result {
	return runner.Result{}
}

func (m *mockRunner) LookPath(name string) string {
	if m.onLookPath != nil {
		return m.onLookPath(name)
	}
	return "/usr/local/bin/colab"
}

func (m *mockRunner) LookPathContext(ctx context.Context, name string) (string, error) {
	if m.onLookPathContext != nil {
		return m.onLookPathContext(ctx, name)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if found := m.LookPath(name); found != "" {
		return found, nil
	}
	return "", exec.ErrNotFound
}

func TestRunColabCachesPathAndTracksRunner(t *testing.T) {
	var lookups atomic.Int32
	newRunner := func(cliPath string) *mockRunner {
		return &mockRunner{onLookPathContext: func(context.Context, string) (string, error) {
			lookups.Add(1)
			return cliPath, nil
		}}
	}
	first := newRunner("/first/colab")
	e := colab.NewEngine(first, nil)
	profile := core.AccountProfile{}
	for range 2 {
		if res := e.RunColab(t.Context(), profile, []string{"sessions"}, "", time.Second); res.ExitCode != 0 {
			t.Fatal(res)
		}
	}
	if lookups.Load() != 1 {
		t.Fatalf("two calls performed %d lookups, want 1", lookups.Load())
	}
	e.InvalidateColabPathCache()
	e.RunColab(t.Context(), profile, nil, "", time.Second)
	if lookups.Load() != 2 {
		t.Fatal("explicit invalidation did not refresh path")
	}
	second := newRunner("/second/colab")
	e.Runner = second
	e.RunColab(t.Context(), profile, nil, "", time.Second)
	if lookups.Load() != 3 || !strings.HasPrefix(second.recordedCommands()[0], "'/second/colab' ") {
		t.Fatal("runner replacement reused a stale path")
	}
}

func TestRunColabRefreshesInvalidPathOnce(t *testing.T) {
	for _, tc := range []struct {
		name        string
		failure     runner.Result
		newPath     string
		wantLookups int32
		wantRuns    int
	}{
		{"missing", runner.Result{ExitCode: 127}, "/new/colab", 2, 2},
		{"not_executable", runner.Result{ExitCode: 126}, "/new/colab", 2, 2},
		{"same_path", runner.Result{ExitCode: 127}, "/old/colab", 2, 1},
		{"timeout", runner.Result{ExitCode: 127, TimedOut: true}, "/new/colab", 1, 1},
		{"canceled", runner.Result{ExitCode: 126, Canceled: true}, "/new/colab", 1, 1},
		{"ordinary_failure", runner.Result{ExitCode: 1}, "/new/colab", 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lookups atomic.Int32
			mr := &mockRunner{onLookPathContext: func(context.Context, string) (string, error) {
				if lookups.Add(1) == 1 {
					return "/old/colab", nil
				}
				return tc.newPath, nil
			}, onShellOpts: func(cmd string, opts runner.RunOptions) runner.Result {
				if opts.Stdin != "input" || opts.ExtraEnv["FIXTURE"] != "kept" {
					t.Fatalf("retry lost stdin/environment: %+v", opts)
				}
				if strings.HasPrefix(cmd, "'/new/colab' ") {
					return runner.Result{Stdout: "retried"}
				}
				return tc.failure
			}}
			e := colab.NewEngine(mr, nil)
			res := e.RunColabWithEnv(t.Context(), core.AccountProfile{}, []string{"sessions"}, "input", time.Second, map[string]string{"FIXTURE": "kept"})
			if lookups.Load() != tc.wantLookups || len(mr.recordedCommands()) != tc.wantRuns {
				t.Fatalf("lookups=%d commands=%v", lookups.Load(), mr.recordedCommands())
			}
			if tc.wantRuns == 2 {
				if res.ExitCode != 0 || res.Stdout != "retried" {
					t.Fatalf("retry failed: %+v", res)
				}
			} else if res != tc.failure {
				t.Fatalf("original failure changed: %+v", res)
			}
		})
	}
}

func TestRunColabDoesNotRetryTwice(t *testing.T) {
	var lookups atomic.Int32
	mr := &mockRunner{
		onLookPathContext: func(context.Context, string) (string, error) {
			return fmt.Sprintf("/path%d/colab", lookups.Add(1)), nil
		},
		onShell: func(string) runner.Result { return runner.Result{ExitCode: 127} },
	}
	res := colab.NewEngine(mr, nil).RunColab(t.Context(), core.AccountProfile{}, nil, "", time.Second)
	if res.ExitCode != 127 || lookups.Load() != 2 || len(mr.recordedCommands()) != 2 {
		t.Fatalf("retry was not bounded: %+v, lookups=%d", res, lookups.Load())
	}
}

func TestRunColabConcurrentPathCache(t *testing.T) {
	var lookups atomic.Int32
	mr := &mockRunner{onLookPathContext: func(context.Context, string) (string, error) {
		lookups.Add(1)
		return "/cached/colab", nil
	}}
	e := colab.NewEngine(mr, nil)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 32 {
		wg.Go(func() {
			<-start
			if res := e.RunColab(t.Context(), core.AccountProfile{}, nil, "", time.Second); res.ExitCode != 0 {
				t.Errorf("concurrent call failed: %+v", res)
			}
		})
	}
	close(start)
	wg.Wait()
	if lookups.Load() != 1 {
		t.Fatalf("concurrent calls performed %d lookups", lookups.Load())
	}
	for range 16 {
		wg.Go(func() { e.InvalidateColabPathCache() })
		wg.Go(func() { e.RunColab(t.Context(), core.AccountProfile{}, nil, "", time.Second) })
	}
	wg.Wait()
}

func TestRunColabUsesDiscoveredAbsolutePath(t *testing.T) {
	mr := &mockRunner{onLookPath: func(string) string { return "/custom tool bin/colab" }}
	profile := core.NewDefaultAccountProfile("Test", "test@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	res := colab.NewEngine(mr, nil).RunColab(t.Context(), profile, []string{"sessions"}, "", time.Second)
	commands := mr.recordedCommands()
	if res.ExitCode != 0 || len(commands) != 1 || !strings.HasPrefix(commands[0], "'/custom tool bin/colab' ") {
		t.Fatalf("absolute CLI path was not executed: result=%+v commands=%v", res, commands)
	}
}

func TestRunColabPropagatesDiscoveryFailure(t *testing.T) {
	mr := &mockRunner{onLookPath: func(string) string { return "" }}
	profile := core.NewDefaultAccountProfile("Test", "test@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	res := colab.NewEngine(mr, nil).RunColab(t.Context(), profile, []string{"sessions"}, "", time.Second)
	if res.ExitCode == 0 || res.Stderr == "" || len(mr.recordedCommands()) != 0 {
		t.Fatalf("missing CLI should fail before execution: %+v", res)
	}
}

func TestResolveColabPythonPath(t *testing.T) {
	for _, tc := range []struct {
		name     string
		launcher string
		python   string
		valid    bool
	}{
		{"absolute_shebang", "#!/venv/bin/python3\n", "/venv/bin/python3", true},
		{"env_python3", "#!/usr/bin/env python3\n", "/usr/bin/python3", true},
		{"env_split_string", "#!/usr/bin/env -S python3 -I\n", "/usr/bin/python3", true},
		{"env_quoted_split_string", "#!/usr/bin/env -S 'python3 -I'\n", "/usr/bin/python3", true},
		{"shell_sibling", "#!/bin/sh\n'''exec' \"/venv/bin/python\" \"$0\" \"$@\"\n", "/venv/bin/python", true},
		{"shell_wrapper_spaces", "#!/bin/sh\n'''exec' \"/other venv/bin/python3\" \"$0\" \"$@\"\n", "/other venv/bin/python3", true},
		{"module_missing", "#!/venv/bin/python3\n", "/venv/bin/python3", false},
		{"no_shebang", "print('colab')\n", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			verified := false
			mr := &mockRunner{
				onLookPath: func(name string) string {
					if name == "colab" {
						return "/custom/bin/colab"
					}
					if name == "python3" {
						return "/usr/bin/python3"
					}
					return ""
				},
				onShell: func(cmd string) runner.Result {
					if strings.Contains(cmd, "head -n 20") {
						if !strings.Contains(cmd, "'/custom/bin/colab'") {
							t.Fatal("launcher must use discovered absolute path")
						}
						return runner.Result{Stdout: "/venv/bin/colab\n" + tc.launcher}
					}
					if cmd == tc.python+" -c import colab_cli" {
						verified = true
						if tc.valid {
							return runner.Result{}
						}
					}
					return runner.Result{ExitCode: 1, Stderr: "No module named colab_cli"}
				},
			}
			got := colab.NewEngine(mr, nil).ResolveColabPythonPath(t.Context())
			want := ""
			if tc.valid {
				want = tc.python
			}
			if got != want {
				t.Fatalf("Python path = %q, want %q", got, want)
			}
			if tc.python != "" && !verified {
				t.Fatal("candidate must be checked with import colab_cli")
			}
		})
	}
}

func TestResolveColabPythonPathFollowsRelativeSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix executable fixture; Windows OAuth is exercised by TestWindowsWSL")
	}
	dir := t.TempDir()
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	venv := filepath.Join(dir, "real environment", "bin")
	bin := filepath.Join(dir, "links")
	for _, d := range []string{venv, bin} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	python := filepath.Join(venv, "python")
	if err := os.WriteFile(python, []byte("#!/bin/sh\n[ \"$1\" = -c ] && [ \"$2\" = 'import colab_cli' ]\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(venv, "colab")
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\n'''exec' \""+python+"\" \"$0\" \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../real environment/bin/colab", filepath.Join(bin, "colab")); err != nil {
		t.Fatal(err)
	}
	r := &pythonFixtureRunner{OSRunner: runner.NewOSRunner(), colabPath: filepath.Join(bin, "colab")}
	if got := colab.NewEngine(r, nil).ResolveColabPythonPath(t.Context()); got != python {
		t.Fatalf("resolved interpreter = %q, want %q", got, python)
	}
}

func TestResolveColabPythonPathPrefersExplicitWrapperInterpreter(t *testing.T) {
	mr := &mockRunner{onShell: func(cmd string) runner.Result {
		if strings.Contains(cmd, "head -n 20") {
			return runner.Result{Stdout: "/venv/bin/colab\n#!/bin/sh\nexec \"/explicit python/bin/python\" \"$0\" \"$@\"\n"}
		}
		// Both the sibling and explicit interpreter can import colab_cli.
		if cmd == "/venv/bin/python -c import colab_cli" || cmd == "/explicit python/bin/python -c import colab_cli" {
			return runner.Result{}
		}
		return runner.Result{ExitCode: 1}
	}}
	if got := colab.NewEngine(mr, nil).ResolveColabPythonPath(t.Context()); got != "/explicit python/bin/python" {
		t.Fatalf("selected %q instead of wrapper interpreter", got)
	}
}

type pythonFixtureRunner struct {
	*runner.OSRunner
	colabPath string
}

func (r *pythonFixtureRunner) LookPath(name string) string {
	if name == "colab" {
		return r.colabPath
	}
	return r.OSRunner.LookPath(name)
}

func (r *pythonFixtureRunner) LookPathContext(ctx context.Context, name string) (string, error) {
	if name == "colab" {
		return r.colabPath, nil
	}
	return r.OSRunner.LookPathContext(ctx, name)
}

func (m *mockRunner) recordedCommands() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make([]string, len(m.commands))
	copy(cp, m.commands)
	return cp
}

func TestListRemoteTempVideosReportsPartialScan(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("requires python3 to run the remote scan locally")
	}
	root := t.TempDir()
	output := filepath.Join(root, "output")
	if err := os.Mkdir(output, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(output, "known.mp4"), []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	acc := core.NewDefaultAccountProfile("Media", "media@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	engine := colab.NewEngine(&mockRunner{onShellOpts: func(_ string, opts runner.RunOptions) runner.Result {
		// Redirect both cloud output directories to the temporary fixture.
		script := strings.ReplaceAll(opts.Stdin, `"/content/`, fmt.Sprintf(`"%s/`, filepath.ToSlash(root)))
		cmd := exec.Command(python, "-")
		cmd.Stdin = strings.NewReader(script)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("scan failed: %v: %s", err, out)
		}
		return runner.Result{Stdout: string(out)}
	}}, nil)
	files, err := engine.ListRemoteTempVideos(t.Context(), acc)
	if err != nil || len(files) != 1 || files[0].Filename != "known.mp4" {
		t.Fatalf("complete scan: files %v, error %v", files, err)
	}
	if err := os.Symlink("absent", filepath.Join(output, "unreadable.mp4")); err != nil {
		t.Fatal(err)
	}
	files, err = engine.ListRemoteTempVideos(t.Context(), acc)
	if err == nil || len(files) != 1 || files[0].Filename != "known.mp4" {
		t.Fatalf("partial scan: files %v, error %v", files, err)
	}
}

func TestStrictParsersHandleNamedSessionsAndRejectPartialUsage(t *testing.T) {
	// Partial usage must return false instead of silent zero
	if _, ok := colab.ParseUsage("Current balance: 120.5 compute units\n"); ok {
		t.Fatal("partial usage output must be rejected")
	}
	u, ok := colab.ParseUsage("Current balance: 2374.8 compute units\r\nUsage rate: 2.33/hr\r\nActive assignments: 1\r\n")
	if !ok || u.Balance != 2374.8 || u.RatePerHour != 2.33 || u.ActiveAssignments != 1 {
		t.Fatalf("unexpected parsed usage: %+v %v", u, ok)
	}

	// Sessions parser preserves session literally named `colab` and ignores log lines
	out := `[colab] Pruned 1 stale session
[colab] m-s-abc123 | Hardware: L4 | Shape: Standard | Variant: GPU
[?] m-s-orphan99 | Hardware: A100 | Shape: High-RAM | Variant: GPU
`
	sessions, err := colab.ParseSessionsStrict(out)
	if err != nil || len(sessions) != 2 {
		t.Fatalf("expected 2 sessions, got %d err=%v", len(sessions), err)
	}
	if sessions[0].Name != "colab" || sessions[0].IsOrphan {
		t.Fatalf("unexpected first session: %+v", sessions[0])
	}
	if sessions[1].Name != "?" || !sessions[1].IsOrphan || sessions[1].Hardware != "A100" {
		t.Fatalf("unexpected orphan session: %+v", sessions[1])
	}

	who, ok := colab.ParseWhoami("Auth provider: oauth2\r\nEmail: demo@example.com\r\nExpires in: 55m\r\n")
	if !ok || who.Email != "demo@example.com" {
		t.Fatalf("unexpected whoami: %+v %v", who, ok)
	}
}

func TestProvisionSession_412CheckErrorContinuesQueue(t *testing.T) {
	// Reversed safety contract: 412 with failed sessions check MUST NOT blindly continue to the next card;
	// it must return OutcomeUncertain (412_VERIFY_FAILED) to avoid duplicate billing.
	mr := &mockRunner{}
	mr.onShell = func(cmd string) runner.Result {
		switch {
		case strings.Contains(cmd, "--gpu") && strings.Contains(cmd, "G4"):
			return runner.Result{ExitCode: 1, Stderr: "[colab] Allocation refused (precondition failed)"}
		case strings.Contains(cmd, "sessions"):
			return runner.Result{ExitCode: 1, Stderr: "temporary network error"}
		case strings.Contains(cmd, "--gpu") && strings.Contains(cmd, "L4"):
			return runner.Result{ExitCode: 0, Stdout: "Created session.\n"}
		default:
			return runner.Result{ExitCode: 0}
		}
	}
	eng := colab.NewEngine(mr, vault.New(vault.NewMemoryBackend()))
	acc := core.NewDefaultAccountProfile("Test", "t@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc.HighMem = false
	acc.GPUStrategy = core.GPUStrategyCustom
	acc.QueueTargets = []core.AcceleratorOption{core.AccG4, core.AccL4}

	res := eng.ProvisionSession(context.Background(), acc, nil, nil, nil, nil)
	if res.Outcome.Kind != core.OutcomeUncertain || res.Outcome.Code != "412_VERIFY_FAILED" {
		t.Fatalf("expected 412 with sessions verify error to return OutcomeUncertain(412_VERIFY_FAILED), got %+v", res.Outcome)
	}
	for _, c := range mr.recordedCommands() {
		if strings.Contains(c, "--gpu") && strings.Contains(c, "L4") {
			t.Fatalf("must NOT switch to L4 when 412 verification failed: %v", mr.recordedCommands())
		}
	}

	// Case 2: 412 with verified 0 active sessions treats G4 as capacity-limited and continues to L4
	mrEmpty := &mockRunner{}
	mrEmpty.onShell = func(cmd string) runner.Result {
		switch {
		case strings.Contains(cmd, "--gpu") && strings.Contains(cmd, "G4"):
			return runner.Result{ExitCode: 1, Stderr: "[colab] Allocation refused (precondition failed)"}
		case strings.Contains(cmd, "sessions"):
			return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
		case strings.Contains(cmd, "--gpu") && strings.Contains(cmd, "L4"):
			return runner.Result{ExitCode: 0, Stdout: "Created session.\n"}
		default:
			return runner.Result{ExitCode: 0}
		}
	}
	engEmpty := colab.NewEngine(mrEmpty, vault.New(vault.NewMemoryBackend()))
	resEmpty := engEmpty.ProvisionSession(context.Background(), acc, nil, nil, nil, nil)
	if resEmpty.Outcome.Kind != core.OutcomeAllocated || resEmpty.Outcome.Hardware != "L4" {
		t.Fatalf("expected 412 with verified empty sessions to continue and allocate L4, got %+v", resEmpty.Outcome)
	}

	// Case 3: 412 with active session aborts early with OutcomePrecondition412
	mr2 := &mockRunner{}
	mr2.onShell = func(cmd string) runner.Result {
		switch {
		case strings.Contains(cmd, "--gpu") && strings.Contains(cmd, "G4"):
			return runner.Result{ExitCode: 1, Stderr: "[colab] 412 precondition failed"}
		case strings.Contains(cmd, "sessions"):
			return runner.Result{ExitCode: 0, Stdout: "[other] m-s-old | Hardware: L4 | Shape: Standard | Variant: GPU\n"}
		default:
			return runner.Result{ExitCode: 0}
		}
	}
	eng2 := colab.NewEngine(mr2, vault.New(vault.NewMemoryBackend()))
	res2 := eng2.ProvisionSession(context.Background(), acc, nil, nil, nil, nil)
	if res2.Outcome.Kind != core.OutcomePrecondition412 {
		t.Fatalf("expected 412 with active session to abort early, got %+v", res2.Outcome)
	}
}

func TestProvisionSession_TimeoutDedupAndContinue(t *testing.T) {
	acc := core.NewDefaultAccountProfile("Test", "t@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc.HighMem = false
	acc.GPUStrategy = core.GPUStrategyCustom
	acc.QueueTargets = []core.AcceleratorOption{core.AccG4, core.AccL4}

	// All uncertain delivery failures (Go TIMEOUT, CLI ReadTimeout, 502, 504) MUST return OutcomeUncertain
	// without clearing pending state and without blindly firing L4 (reconciliation happens in Service layer).
	cases := []struct {
		name string
		res  runner.Result
		code string
	}{
		{"go_timeout", runner.Result{ExitCode: -15, TimedOut: true}, "TIMEOUT"},
		{"cli_read_timeout", runner.Result{ExitCode: 1, Stderr: "requests.exceptions.ReadTimeout: Read timed out"}, "READ_TIMEOUT"},
		{"http_502", runner.Result{ExitCode: 1, Stderr: "HTTP 502 Bad Gateway"}, "502"},
		{"http_504", runner.Result{ExitCode: 1, Stderr: "HTTP 504 Gateway Timeout"}, "504"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mr := &mockRunner{}
			mr.onShell = func(cmd string) runner.Result {
				if strings.Contains(cmd, "--gpu") && strings.Contains(cmd, "G4") {
					return tc.res
				}
				return runner.Result{ExitCode: 0}
			}
			cleared := false
			eng := colab.NewEngine(mr, vault.New(vault.NewMemoryBackend()))
			res := eng.ProvisionSessionWithOptions(context.Background(), acc, colab.ProvisionOptions{
				OnDefiniteNoAlloc: func() { cleared = true },
			})
			if res.Outcome.Kind != core.OutcomeUncertain || res.Outcome.Code != tc.code {
				t.Fatalf("expected OutcomeUncertain(%s), got %+v", tc.code, res.Outcome)
			}
			if cleared {
				t.Fatalf("uncertain outcome must NOT clear pending provision marker")
			}
			for _, c := range mr.recordedCommands() {
				if strings.Contains(c, "--gpu") && strings.Contains(c, "L4") {
					t.Fatalf("must NEVER fire L4 after uncertain G4 result: %v", mr.recordedCommands())
				}
			}
		})
	}
}

func TestProvisionSession_EnvProxyIsolationDedupBudgetAndPreSubmitRetries(t *testing.T) {
	// 1. Proxy env + COLAB_CLI_ASSIGN_RETRIES=0 + COLAB_CLI_REQUEST_TIMEOUT=180 + isolated ADC merge ONLY on `new`
	v := vault.New(vault.NewMemoryBackend())
	acc := core.NewDefaultAccountProfile("Iso", "iso@example.com", core.TierAIUltra, core.AuthIsolatedVaultADC)
	if err := v.SaveADCCredentials(acc.ID, `{"type":"authorized_user","client_id":"cid","client_secret":"csec","refresh_token":"rt"}`); err != nil {
		t.Fatal(err)
	}
	acc.HighMem = true
	acc.GPUStrategy = core.GPUStrategyCustom
	acc.QueueTargets = []core.AcceleratorOption{core.AccG4, core.AccG4} // duplicate target tests per-round dedup

	var newEnv map[string]string
	var newTimeout time.Duration
	var sessEnv map[string]string
	newCalls := 0
	mr := &mockRunner{}
	mr.onShellOpts = func(cmd string, opts runner.RunOptions) runner.Result {
		if strings.Contains(cmd, "'new'") || strings.Contains(cmd, " new ") {
			newCalls++
			newEnv = opts.ExtraEnv
			newTimeout = opts.Timeout
			return runner.Result{ExitCode: 0, Stdout: "Created session.\n"}
		}
		if strings.Contains(cmd, "sessions") {
			sessEnv = opts.ExtraEnv
			return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
		}
		return runner.Result{ExitCode: 0}
	}
	eng := colab.NewEngine(mr, v)
	res := eng.ProvisionSessionWithOptions(context.Background(), acc, colab.ProvisionOptions{
		ProxyURL: "http://alice:s3cr3t@127.0.0.1:7890",
	})
	if res.Outcome.Kind != core.OutcomeAllocated || newCalls != 1 {
		t.Fatalf("expected 1 allocated new call, got calls=%d outcome=%+v", newCalls, res.Outcome)
	}
	if newTimeout != core.QueueProvisionStepTimeout {
		t.Fatalf("expected step timeout %v, got %v", core.QueueProvisionStepTimeout, newTimeout)
	}
	if newEnv["COLAB_CLI_ASSIGN_RETRIES"] != "0" || newEnv["COLAB_CLI_REQUEST_TIMEOUT"] != "180" {
		t.Fatalf("missing CLI retry/timeout env: %+v", newEnv)
	}
	if newEnv["HTTPS_PROXY"] != "http://alice:s3cr3t@127.0.0.1:7890" || newEnv["http_proxy"] != "http://alice:s3cr3t@127.0.0.1:7890" {
		t.Fatalf("missing proxy env on new: %+v", newEnv)
	}
	if !strings.Contains(newEnv["NO_PROXY"], "127.0.0.1") || !strings.Contains(newEnv["no_proxy"], "localhost") {
		t.Fatalf("loopback missing from NO_PROXY: %+v", newEnv)
	}
	if newEnv["GOOGLE_APPLICATION_CREDENTIALS"] == "" {
		t.Fatalf("isolated ADC credentials env lost when merging proxy env: %+v", newEnv)
	}
	if _, err := eng.FetchSessions(context.Background(), acc); err != nil {
		t.Fatalf("FetchSessions failed: %v", err)
	}
	if sessEnv["HTTPS_PROXY"] != "" || sessEnv["HTTP_PROXY"] != "" {
		t.Fatalf("proxy env must NOT leak into FetchSessions: %+v", sessEnv)
	}

	// 2. ProxyError stops immediately, redacts credentials, and never retries direct
	mrProxy := &mockRunner{}
	proxyCalls := 0
	mrProxy.onShell = func(cmd string) runner.Result {
		proxyCalls++
		return runner.Result{ExitCode: 1, Stderr: "ProxyError: Cannot connect to proxy http://alice:s3cr3t@127.0.0.1:7890"}
	}
	engProxy := colab.NewEngine(mrProxy, v)
	resProxy := engProxy.ProvisionSessionWithOptions(context.Background(), acc, colab.ProvisionOptions{
		ProxyURL:             "http://alice:s3cr3t@127.0.0.1:7890",
		PreSubmitRetryDelays: []time.Duration{time.Millisecond, time.Millisecond},
	})
	if resProxy.Outcome.Kind != core.OutcomePreSubmitError || resProxy.Outcome.Code != "PROXY_ERROR" || proxyCalls != 1 {
		t.Fatalf("expected immediate stop on ProxyError with 1 call, got calls=%d outcome=%+v", proxyCalls, resProxy.Outcome)
	}
	if strings.Contains(resProxy.Outcome.RawDetail, "s3cr3t") {
		t.Fatalf("proxy password leaked into RawDetail: %q", resProxy.Outcome.RawDetail)
	}

	// 3. Provable pre-submit DNS error retries at most 2 extra times (total 3 attempts)
	mrDNS := &mockRunner{}
	dnsCalls := 0
	mrDNS.onShell = func(cmd string) runner.Result {
		dnsCalls++
		return runner.Result{ExitCode: 1, Stderr: "Failed to resolve 'colab.research.google.com'"}
	}
	engDNS := colab.NewEngine(mrDNS, v)
	resDNS := engDNS.ProvisionSessionWithOptions(context.Background(), acc, colab.ProvisionOptions{
		PreSubmitRetryDelays: []time.Duration{time.Millisecond, time.Millisecond},
	})
	if resDNS.Outcome.Kind != core.OutcomePreSubmitError || resDNS.Outcome.Code != "PRE_SUBMIT" || dnsCalls != 3 {
		t.Fatalf("expected exactly 3 calls (1 + 2 pre-submit retries), got calls=%d outcome=%+v", dnsCalls, resDNS.Outcome)
	}

	// 4. Insufficient remaining budget fires ZERO `new` calls; BeforeAttempt error fires ZERO `new` calls
	mrZero := &mockRunner{}
	engZero := colab.NewEngine(mrZero, v)
	tightDeadline := time.Now().Add(100 * time.Second) // < 240s MinBudget
	resBudget := engZero.ProvisionSessionWithOptions(context.Background(), acc, colab.ProvisionOptions{
		Deadline: &tightDeadline,
	})
	if resBudget.Outcome.Kind != core.OutcomeBudgetExhausted || len(mrZero.recordedCommands()) != 0 {
		t.Fatalf("expected BudgetExhausted with 0 calls, got calls=%d outcome=%+v", len(mrZero.recordedCommands()), resBudget.Outcome)
	}
	resWriteFail := engZero.ProvisionSessionWithOptions(context.Background(), acc, colab.ProvisionOptions{
		BeforeAttempt: func(core.ProbeTarget, bool) error { return fmt.Errorf("disk full") },
	})
	if resWriteFail.Outcome.Code != "PENDING_WRITE_FAILED" || len(mrZero.recordedCommands()) != 0 {
		t.Fatalf("expected PENDING_WRITE_FAILED with 0 calls, got calls=%d outcome=%+v", len(mrZero.recordedCommands()), resWriteFail.Outcome)
	}

	// 5. FetchSessions strictly rejects empty stdout, header-only output, auth-swallowed fake empty output, and 0.8.0 ADC credential failure
	for _, bad := range []runner.Result{
		{ExitCode: 0, Stdout: ""},
		{ExitCode: 0, Stdout: "Active sessions:\n"},
		{ExitCode: 0, Stdout: "No active sessions.\n", Stderr: "To authorize colab-cli, open https://accounts.google.com/..."},
		{ExitCode: 0, Stdout: "No active sessions found on server.\n", Stderr: "No valid default credentials found"},
	} {
		mrBad := &mockRunner{}
		mrBad.onShell = func(string) runner.Result { return bad }
		if _, err := colab.NewEngine(mrBad, v).FetchSessions(context.Background(), acc); err == nil {
			t.Fatalf("expected FetchSessions to reject untrusted output: %+v", bad)
		}
	}

	// 6. Unknown generic failure (e.g. CLI local state disk-full after server assigned VM) MUST be OutcomeUncertain and keep pending marker
	mrDiskFull := &mockRunner{}
	mrDiskFull.onShell = func(string) runner.Result {
		return runner.Result{ExitCode: 1, Stderr: "OSError: [Errno 28] No space left on device"}
	}
	clearedOnDiskErr := false
	resDiskErr := colab.NewEngine(mrDiskFull, v).ProvisionSessionWithOptions(context.Background(), acc, colab.ProvisionOptions{
		OnDefiniteNoAlloc: func() { clearedOnDiskErr = true },
	})
	if resDiskErr.Outcome.Kind != core.OutcomeUncertain || clearedOnDiskErr {
		t.Fatalf("unknown generic exit-1 error must remain OutcomeUncertain without clearing pending marker, got %+v cleared=%v", resDiskErr.Outcome, clearedOnDiskErr)
	}
}

func TestProvisionSession_HighMem503FallbackToStandardRAM(t *testing.T) {
	acc := core.NewDefaultAccountProfile("Test", "t@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc.HighMem = true
	acc.GPUStrategy = core.GPUStrategyCustom
	acc.QueueTargets = []core.AcceleratorOption{core.AccG4, core.AccL4}

	// Case 1: G4 --high-mem returns 503 -> retries G4 without --high-mem and succeeds with UsedStandardRAM=true
	mr1 := &mockRunner{}
	mr1.onShell = func(cmd string) runner.Result {
		if strings.Contains(cmd, "--gpu") && strings.Contains(cmd, "G4") {
			if strings.Contains(cmd, "--high-mem") {
				return runner.Result{ExitCode: 1, Stderr: "503 Service Unavailable"}
			}
			return runner.Result{ExitCode: 0, Stdout: "Created session.\n"}
		}
		return runner.Result{ExitCode: 0}
	}
	eng1 := colab.NewEngine(mr1, vault.New(vault.NewMemoryBackend()))
	res1 := eng1.ProvisionSession(context.Background(), acc, nil, nil, nil, nil)
	if res1.Outcome.Kind != core.OutcomeAllocated || res1.Outcome.Hardware != "G4" || !res1.UsedStandardRAM {
		t.Fatalf("expected G4 standard-RAM fallback allocation with UsedStandardRAM=true, got %+v", res1)
	}

	// Case 2: G4 fails both --high-mem and standard RAM with 503 -> continues to L4 and allocates L4 --high-mem
	mr2 := &mockRunner{}
	mr2.onShell = func(cmd string) runner.Result {
		if strings.Contains(cmd, "--gpu") && strings.Contains(cmd, "G4") {
			return runner.Result{ExitCode: 1, Stderr: "503 Service Unavailable"}
		}
		if strings.Contains(cmd, "--gpu") && strings.Contains(cmd, "L4") {
			return runner.Result{ExitCode: 0, Stdout: "Created session.\n"}
		}
		return runner.Result{ExitCode: 0}
	}
	eng2 := colab.NewEngine(mr2, vault.New(vault.NewMemoryBackend()))
	res2 := eng2.ProvisionSession(context.Background(), acc, nil, nil, nil, nil)
	if res2.Outcome.Kind != core.OutcomeAllocated || res2.Outcome.Hardware != "L4" || res2.UsedStandardRAM {
		t.Fatalf("expected L4 --high-mem allocation after G4 standard fallback 503, got %+v", res2)
	}
}

func TestProvisionSession_A100HighNoStandardFallback(t *testing.T) {
	// Case 1: A100 高配遇到 503 缺货时，绝不回退为不带 --high-mem 的标准池，直接顺延到下一目标
	acc := core.NewDefaultAccountProfile("TestA100", "a100@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	acc.HighMem = true
	acc.GPUStrategy = core.GPUStrategyCustom
	acc.QueueTargets = []core.AcceleratorOption{core.AccA100High, core.AccL4}

	var cmds []string
	mr := &mockRunner{}
	mr.onShell = func(cmd string) runner.Result {
		cmds = append(cmds, cmd)
		if strings.Contains(cmd, "A100") {
			if !strings.Contains(cmd, "--high-mem") {
				t.Fatalf("A100_HIGH must NEVER fall back to standard RAM without --high-mem, got cmd: %s", cmd)
			}
			return runner.Result{ExitCode: 1, Stderr: "503 Service Unavailable"}
		}
		if strings.Contains(cmd, "L4") {
			return runner.Result{ExitCode: 0, Stdout: "Created session.\n"}
		}
		return runner.Result{ExitCode: 0}
	}
	eng := colab.NewEngine(mr, vault.New(vault.NewMemoryBackend()))
	res := eng.ProvisionSession(context.Background(), acc, nil, nil, nil, nil)
	if res.Outcome.Kind != core.OutcomeAllocated || res.Outcome.Hardware != "L4" || res.AllocatedOption != core.AccL4 {
		t.Fatalf("expected direct move to L4 after A100_HIGH 503, got %+v", res)
	}
	if len(cmds) != 2 {
		t.Fatalf("expected exactly 2 commands (A100 --high-mem then L4), got %d: %v", len(cmds), cmds)
	}

	// Case 2: A100 标准申请时不得携带 --high-mem，成功时标记 UsedStandardRAM=true 且 AllocatedOption=AccA100Std
	accStd := core.NewDefaultAccountProfile("TestA100Std", "a100@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	accStd.HighMem = true
	accStd.GPUStrategy = core.GPUStrategyCustom
	accStd.QueueTargets = []core.AcceleratorOption{core.AccA100Std}
	mrStd := &mockRunner{}
	mrStd.onShell = func(cmd string) runner.Result {
		if strings.Contains(cmd, "--high-mem") {
			t.Fatalf("A100_STD must not pass --high-mem, got cmd: %s", cmd)
		}
		if strings.Contains(cmd, "A100") {
			return runner.Result{ExitCode: 0, Stdout: "Created session.\n"}
		}
		return runner.Result{ExitCode: 1}
	}
	engStd := colab.NewEngine(mrStd, vault.New(vault.NewMemoryBackend()))
	resStd := engStd.ProvisionSession(context.Background(), accStd, nil, nil, nil, nil)
	if resStd.Outcome.Kind != core.OutcomeAllocated || !resStd.UsedStandardRAM || resStd.AllocatedOption != core.AccA100Std {
		t.Fatalf("expected A100_STD allocation with UsedStandardRAM=true, got %+v", resStd)
	}
}

type driveTestRunner struct {
	colabExe string
	mounted  bool
}

func (d *driveTestRunner) Run(_ context.Context, _ string, _ []string, _ runner.RunOptions) runner.Result {
	return runner.Result{}
}

func (d *driveTestRunner) RunShell(_ context.Context, shellCmd string, _ runner.RunOptions) runner.Result {
	if strings.Contains(shellCmd, "exec") {
		if d.mounted {
			return runner.Result{ExitCode: 0, Stdout: "DRIVE_MOUNTED=1\n"}
		}
		return runner.Result{ExitCode: 0, Stdout: "DRIVE_MOUNTED=0\n"}
	}
	return runner.Result{}
}

func (d *driveTestRunner) RunStreamingShell(_ context.Context, _ string, _ time.Duration, _ func(string)) runner.Result {
	return runner.Result{}
}

func (d *driveTestRunner) LookPath(name string) string {
	if name == "colab" {
		return d.colabExe
	}
	return ""
}

func TestDriveMountInteractive(t *testing.T) {
	acc := core.NewDefaultAccountProfile("CF", "cf@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)

	// 1. EnsureDriveMountedInteractive triggers auth callback, writes Enter on proceed=true, and verifies mount
	tmpDir := t.TempDir()
	fakeColab := filepath.Join(tmpDir, "colab")
	script := `#!/bin/sh
echo "REQUIRED: Google Drive Authorization needed"
echo "https://accounts.google.com/o/oauth2/auth?client_id=test123"
echo "Press Enter to continue"
if (exec </dev/tty) 2>/dev/null; then
  echo "ERR_CONTROLLING_TTY_NOT_DETACHED" >&2
  exit 99
fi
if [ -z "${WSL_DISTRO_NAME:-}" ] && command -v python3 >/dev/null 2>&1; then
  python3 -c 'import os, sys; sys.exit(0 if os.getsid(0) == int(sys.argv[1]) else 98)' "$$" || exit 98
fi
IFS= read -r line || exit 97
[ -z "$line" ] || exit 96
exit 0
`
	if err := os.WriteFile(fakeColab, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cliFixture, err := runner.CLIPath(t.Context(), fakeColab)
	if err != nil {
		t.Fatal(err)
	}
	dr := &driveTestRunner{colabExe: cliFixture, mounted: false}
	engDrive := colab.NewEngine(dr, vault.New(vault.NewMemoryBackend()))

	var gotURL string
	ok, reason := engDrive.EnsureDriveMountedInteractive(context.Background(), acc, func(authURL string) bool {
		gotURL = authURL
		dr.mounted = true
		return true
	})
	if !ok || reason != "" || gotURL != "https://accounts.google.com/o/oauth2/auth?client_id=test123" {
		t.Fatalf("expected interactive drive mount success, got ok=%v reason=%q url=%q", ok, reason, gotURL)
	}

	// 3. EnsureDriveMountedInteractive skips cleanly without deadlocking even if CLI keeps writing output
	noisyColab := filepath.Join(tmpDir, "colab-noisy")
	noisyScript := `#!/bin/sh
echo "REQUIRED: Google Drive Authorization needed"
echo "https://accounts.google.com/o/oauth2/auth?client_id=noisy"
echo "Press Enter to continue"
trap 'i=0; while [ $i -lt 120 ]; do echo "teardown-noise-line-$i-xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"; i=$((i+1)); done; exit 1' TERM
while :; do
  echo "waiting-noise-line-xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"
  sleep 0.05
done
`
	if err := os.WriteFile(noisyColab, []byte(noisyScript), 0o755); err != nil {
		t.Fatal(err)
	}
	dr.colabExe, err = runner.CLIPath(t.Context(), noisyColab)
	if err != nil {
		t.Fatal(err)
	}
	dr.mounted = false
	skipCtx, skipCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer skipCancel()
	ok2, reason2 := engDrive.EnsureDriveMountedInteractive(skipCtx, acc, func(authURL string) bool {
		return false
	})
	if ok2 || !strings.Contains(reason2, "跳过 Google Drive") {
		t.Fatalf("expected interactive drive mount skip without deadlock, got ok=%v reason=%q", ok2, reason2)
	}
}

func TestSessionsWithColabUpgradeNotice(t *testing.T) {
	const notice = `[colab] A new version of Colab CLI is available: 0.8.1 (current: 0.8.0)
[colab] You can run 'colab update --install' to upgrade in place.
[colab] Run 'uv tool install -U google-colab-cli' to update.
[colab] To silence this check, set "enable_update_check": false in ~/.config/colab-cli/settings.json
`
	const live = "[colab-tools] ep-live | Hardware: L4 | Shape: Standard | Variant: GPU\n"
	for _, output := range []string{notice + live, live + notice} {
		if items, err := colab.ParseSessionsStrict(output); err != nil || len(items) != 1 || items[0].Endpoint != "ep-live" {
			t.Fatalf("lost active session during upgrade notice: %v, %v", items, err)
		}
	}
	if items, err := colab.ParseSessionsStrict(notice + "[colab] No active sessions found on server."); err != nil || len(items) != 0 {
		t.Fatalf("empty sessions with notice: %v, %v", items, err)
	}
	for _, bad := range []string{notice, "[colab] Run diagnostics", "[colab] Notice: incomplete response"} {
		if _, err := colab.ParseSessionsStrict(bad); err == nil {
			t.Fatalf("missing session result treated as offline: %q", bad)
		}
	}
}

func TestParseSessionsStrictFlushValidationAndTelemetryDriveState(t *testing.T) {
	// 1. ParseSessionsStrict accepts empty / known empty hints / valid lines, rejects unknown garbage
	if items, err := colab.ParseSessionsStrict(""); err != nil || len(items) != 0 {
		t.Fatalf("empty output must parse cleanly, got items=%v err=%v", items, err)
	}
	if items, err := colab.ParseSessionsStrict("No active sessions.\n"); err != nil || len(items) != 0 {
		t.Fatalf("known empty hint must parse cleanly, got items=%v err=%v", items, err)
	}
	if items, err := colab.ParseSessionsStrict("[colab-tools] ep-1 | Hardware: A100 | Shape: High-RAM | Variant: GPU\n"); err != nil || len(items) != 1 || items[0].Hardware != "A100" {
		t.Fatalf("valid session line failed: items=%+v err=%v", items, err)
	}
	// Regression for CLI 0.8.x update notification banner polluting `colab sessions` stdout
	withUpdateBanner := "[colab] A new version of Colab CLI is available: 0.8.1 (current: 0.8.0)\n[colab] Run 'uv tool upgrade google-colab-cli' to update.\n0 active sessions\n"
	if items, err := colab.ParseSessionsStrict(withUpdateBanner); err != nil || len(items) != 0 {
		t.Fatalf("CLI update banner must be ignored cleanly, got items=%+v err=%v", items, err)
	}
	withUpdateAndLive := "[colab] A new version of Colab CLI is available: 0.8.1 (current: 0.8.0)\n[colab-tools] ep-live | Hardware: L4 | Shape: Standard | Variant: GPU\n"
	if items, err := colab.ParseSessionsStrict(withUpdateAndLive); err != nil || len(items) != 1 || items[0].Endpoint != "ep-live" {
		t.Fatalf("CLI update banner + live session failed: items=%+v err=%v", items, err)
	}
	for _, bad := range []string{
		"<html><body>502 Bad Gateway</body></html>",
		"[colab-tools] truncated without hardware field",
		"Unexpected CLI v2 JSON format: {\"sessions\":[]}",
		"Active sessions:\n[colab-tools] truncated without hardware",
		"[extra] ep-2 | Hardware: L4 | Shape: Standard | Variant: GPU\n[colab-tools] ep-1 | truncated",
	} {
		if _, err := colab.ParseSessionsStrict(bad); err == nil {
			t.Fatalf("expected ErrSessionParseFailed for %q, got nil", bad)
		}
	}

	// 2. FlushWorkspaceToDrive must reject FLUSH_SKIP=1 and FLUSH_NO_DRIVE=1 and accept FLUSH_OK
	acc := core.NewDefaultAccountProfile("Flush", "flush@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	for _, tc := range []struct {
		name    string
		stdout  string
		wantErr bool
	}{
		{"ok", "FLUSH_OK workflows=2 snapshot_nodes=1\n", false},
		{"substring_false_positive", "ERROR: NOT_FLUSH_OK\n", true},
		{"skip", "FLUSH_SKIP=1\n", true},
		{"no_drive", "FLUSH_NO_DRIVE=1\n", true},
		{"empty", "\n", true},
	} {
		mr := &mockRunner{
			onShell: func(_ string) runner.Result {
				return runner.Result{ExitCode: 0, Stdout: tc.stdout}
			},
		}
		eng := colab.NewEngine(mr, vault.New(vault.NewMemoryBackend()))
		err := eng.FlushWorkspaceToDrive(context.Background(), acc)
		if tc.wantErr && err == nil {
			t.Fatalf("case %s: expected error for stdout=%q", tc.name, tc.stdout)
		}
		if !tc.wantErr && err != nil {
			t.Fatalf("case %s: expected nil error, got %v", tc.name, err)
		}
	}

	// 3. FetchRemoteTelemetry parses DRIVE_MOUNTED, EFFECTIVE_OUT_DIR, TEMP_OUT_VIDEOS
	mrTel := &mockRunner{
		onShell: func(_ string) runner.Result {
			return runner.Result{
				ExitCode: 0,
				Stdout:   "NV=NVIDIA L4, 1200, 23034, 5\nDRIVE_MOUNTED=0\nTEMP_OUT_VIDEOS=4\nEFFECTIVE_OUT_DIR=/content/output\nOUT_VIDEOS=3\nHEALTH=ok\n",
			}
		},
	}
	engTel := colab.NewEngine(mrTel, vault.New(vault.NewMemoryBackend()))
	tel := engTel.FetchRemoteTelemetry(context.Background(), acc)
	if tel == nil || tel.DriveMounted == nil || *tel.DriveMounted != false || tel.TempOutputVideos == nil || *tel.TempOutputVideos != 4 || tel.EffectiveOutputDir != "/content/output" || tel.RenderedVideoCount != 3 {
		t.Fatalf("unexpected telemetry parsed: %+v", tel)
	}

	// 4. ParseSessionsStrict must NOT treat "10 active sessions" as empty
	if _, err := colab.ParseSessionsStrict("10 active sessions\n"); err == nil {
		t.Fatal("expected ParseSessionsStrict to reject malformed '10 active sessions' line instead of treating it as empty")
	}

	// 5. Execute the embedded Python telemetry scanner for real (verifies import os + recursive temp scan)
	var capturedPy string
	mrCap := &mockRunner{
		onShellOpts: func(_ string, opts runner.RunOptions) runner.Result {
			capturedPy = opts.Stdin
			return runner.Result{ExitCode: 0, Stdout: "HEALTH=ok\n"}
		},
	}
	colab.NewEngine(mrCap, vault.New(vault.NewMemoryBackend())).FetchRemoteTelemetry(context.Background(), acc)
	if !strings.Contains(capturedPy, "import os,") {
		t.Fatalf("embedded telemetry Python must explicitly import os")
	}
	if _, err := exec.LookPath("python3"); err == nil {
		tmpScan := t.TempDir()
		nested := filepath.Join(tmpScan, "scene_01")
		if err := os.MkdirAll(nested, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(nested, "clip.mp4"), []byte("mp4"), 0o600); err != nil {
			t.Fatal(err)
		}
		probeScript := strings.ReplaceAll(capturedPy, `"/content/output"`, fmt.Sprintf("%q", tmpScan))
		probeScript = strings.ReplaceAll(probeScript, `"/content/ComfyUI/output"`, fmt.Sprintf("%q", filepath.Join(tmpScan, "none")))
		cmd := exec.Command("python3", "-")
		cmd.Stdin = strings.NewReader(probeScript)
		outBytes, runErr := cmd.CombinedOutput()
		if runErr != nil {
			t.Fatalf("real python3 execution of embedded telemetry script failed: %v\noutput:\n%s", runErr, string(outBytes))
		}
		if !strings.Contains(string(outBytes), "TEMP_OUT_VIDEOS=1") {
			t.Fatalf("expected recursive temp video scan to detect nested clip.mp4, got:\n%s", string(outBytes))
		}
	}
}

func TestParseUsageEligibleAcceleratorsSanitizeErrorAndSessionOutputs(t *testing.T) {
	// 1. Real `--logtostderr usage` stderr payload with XSSI prefix and sensitive Authorization header
	stderr := strings.Join([]string{
		"2026-11-28 23:28:31,100 - colab_cli.client - DEBUG - Request Headers: {'Authorization': 'Bearer ya29.super-secret-token'}",
		"2026-11-28 23:28:31,351 - colab_cli.client - DEBUG - Response: 200 OK",
		"2026-11-28 23:28:31,351 - colab_cli.client - DEBUG - Response Body: )]}'",
		`{"currentBalance":200.0, "consumptionRateHourly":0, "assignmentsCount":0, "eligibleGpus":["A100", "L4", "T4"], "eligibleTpus":["V5E1"]}`,
	}, "\n")
	elig := colab.ParseUsageEligibleAccelerators(stderr)
	want := []core.AcceleratorOption{core.AccA100High, core.AccA100Std, core.AccL4, core.AccT4, core.AccTPUV5e1}
	if len(elig) != len(want) {
		t.Fatalf("expected %v, got %v", want, elig)
	}
	for i := range want {
		if elig[i] != want[i] {
			t.Fatalf("eligible[%d]: want %v, got %v", i, want[i], elig[i])
		}
	}

	// 2. Error sanitization must NEVER leak Authorization Bearer tokens or DEBUG request headers
	errStderr := strings.Join([]string{
		"2026-11-28 23:28:31,100 - colab_cli.client - DEBUG - Request Headers: {'Authorization': 'Bearer ya29.leak-test'}",
		"[colab] Warning: failed to fetch compute-unit info: 401 Unauthorized",
	}, "\n")
	sanitized := colab.SanitizeCLIErrorOutput(errStderr)
	if strings.Contains(sanitized, "ya29.leak-test") || strings.Contains(sanitized, "Authorization") {
		t.Fatalf("SanitizeCLIErrorOutput leaked sensitive header: %q", sanitized)
	}
	if !strings.Contains(sanitized, "401 Unauthorized") {
		t.Fatalf("expected user-facing error preserved, got %q", sanitized)
	}

	// 3. Fallback to plain `colab usage` when older CLI rejects `--logtostderr`
	acc := core.NewDefaultAccountProfile("Compat", "compat@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
	mrFallback := &mockRunner{
		onShell: func(cmd string) runner.Result {
			switch {
			case strings.Contains(cmd, "--logtostderr"):
				return runner.Result{ExitCode: 2, Stderr: "Error: No such option: --logtostderr"}
			case strings.Contains(cmd, "usage"):
				return runner.Result{ExitCode: 0, Stdout: "Current balance: 200.00 compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n"}
			case strings.Contains(cmd, "sessions"):
				return runner.Result{ExitCode: 0, Stdout: "No active sessions.\n"}
			default:
				return runner.Result{ExitCode: 0}
			}
		},
	}
	usage, sessions, err := colab.NewEngine(mrFallback, vault.New(vault.NewMemoryBackend())).FetchUsageAndSessions(context.Background(), acc)
	if err != nil || usage == nil || usage.Balance != 200.0 || len(sessions) != 0 {
		t.Fatalf("expected fallback usage=200.0, got usage=%+v sessions=%+v err=%v", usage, sessions, err)
	}

	// 4. FetchRemoteTelemetry parses SESSION_NEW_VIDEOS, TEMP_OUT_VIDEOS=unknown (-1), & rejects invalid filenames/subfolders
	mrOut := &mockRunner{
		onShell: func(_ string) runner.Result {
			return runner.Result{
				ExitCode: 0,
				Stdout: strings.Join([]string{
					"HEALTH=ok",
					"EFFECTIVE_OUT_DIR=/content/output",
					"TEMP_OUT_VIDEOS=unknown",
					"OUT_VIDEOS=9",
					"SESSION_NEW_VIDEOS=2",
					`SESSION_OUTPUTS_JSON=[{"filename":"clip_002.mp4","subfolder":"","type":"output","savedToDrive":false},{"filename":"../evil.mp4","subfolder":"","type":"output","savedToDrive":false},{"filename":"bad_sub.mp4","subfolder":"../escape","type":"output","savedToDrive":false},{"filename":"clip_001.mp4","subfolder":"scene1","type":"output","savedToDrive":false}]`,
				}, "\n"),
			}
		},
	}
	tel := colab.NewEngine(mrOut, vault.New(vault.NewMemoryBackend())).FetchRemoteTelemetry(context.Background(), acc)
	if tel == nil || tel.SessionNewVideos == nil || *tel.SessionNewVideos != 2 {
		t.Fatalf("expected SessionNewVideos=2, got %+v", tel)
	}
	if tel.TempOutputVideos == nil || *tel.TempOutputVideos != -1 {
		t.Fatalf("expected TEMP_OUT_VIDEOS=unknown mapped to -1, got %+v", tel.TempOutputVideos)
	}
	if len(tel.SessionOutputs) != 2 || tel.SessionOutputs[0].Filename != "clip_002.mp4" || tel.SessionOutputs[1].Filename != "clip_001.mp4" {
		t.Fatalf("expected sanitized 2 outputs (excluding traversal filename & subfolder), got %+v", tel.SessionOutputs)
	}

	// 5. ParseUsageEligibleAcceleratorsWithKnown distinguishes absent field vs explicit empty array
	if _, known := colab.ParseUsageEligibleAcceleratorsWithKnown("DEBUG - Response: 200 OK\n"); known {
		t.Fatal("expected known=false when eligible fields absent")
	}
	if emptyElig, known := colab.ParseUsageEligibleAcceleratorsWithKnown("Response Body: )]}'\n{\"eligibleGpus\":[],\"eligibleTpus\":[]}"); !known || len(emptyElig) != 0 {
		t.Fatalf("expected known=true empty slice for explicit empty arrays, got known=%v elig=%v", known, emptyElig)
	}

	// 6. DownloadRemoteFile must never leak colab-runtime-proxy-token from stdout/stderr
	mrDL := &mockRunner{
		onShell: func(_ string) runner.Result {
			return runner.Result{
				ExitCode: 1,
				Stdout:   "Error downloading https://proxy.example/files?colab-runtime-proxy-token=SECRET_XYZ_999 (403 Forbidden)",
			}
		},
	}
	dlErr := colab.NewEngine(mrDL, vault.New(vault.NewMemoryBackend())).DownloadRemoteFile(context.Background(), acc, "/content/output/a.mp4", filepath.Join(t.TempDir(), "a.mp4"))
	if dlErr == nil || strings.Contains(dlErr.Error(), "SECRET_XYZ_999") || strings.Contains(dlErr.Error(), "proxy-token") {
		t.Fatalf("DownloadRemoteFile leaked proxy token or missed error: %v", dlErr)
	}
}

func TestProvisionSession_RealSubprocessEnvIsolation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix PATH fixture; TestWindowsWSL exercises the Windows environment bridge")
	}
	// Real OSRunner + fake `colab` executable to verify actual child process environment
	// across system OAuth and isolated ADC, plus strict isolation between `new` and `sessions`.
	tmpHome := t.TempDir()
	binDir := filepath.Join(tmpHome, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	envLogPath := filepath.Join(tmpHome, "env.log")
	fakeColab := filepath.Join(binDir, "colab")
	script := fmt.Sprintf(`#!/bin/sh
{
  echo "ARGS=$*"
  echo "RETRIES=$COLAB_CLI_ASSIGN_RETRIES"
  echo "REQ_TIMEOUT=$COLAB_CLI_REQUEST_TIMEOUT"
  echo "HTTPS_PROXY=$HTTPS_PROXY"
  echo "https_proxy=$https_proxy"
  echo "ALL_PROXY=$ALL_PROXY"
  echo "NO_PROXY=$NO_PROXY"
  echo "ADC=$GOOGLE_APPLICATION_CREDENTIALS"
  echo "---"
} >> %q
case "$*" in
  *sessions*) echo "No active sessions." ;;
  *) echo "Created session." ;;
esac
`, envLogPath)
	if err := os.WriteFile(fakeColab, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", tmpHome)
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("PATH", binDir+":/usr/bin:/bin")
	t.Setenv("ALL_PROXY", "socks5://stale-global:1080")
	t.Setenv("NO_PROXY", ".google.com,*")

	v := vault.New(vault.NewMemoryBackend())
	acc := core.NewDefaultAccountProfile("RealSub", "sub@example.com", core.TierAIUltra, core.AuthIsolatedVaultADC)
	if err := v.SaveADCCredentials(acc.ID, `{"type":"authorized_user","client_id":"cid","client_secret":"csec","refresh_token":"rt"}`); err != nil {
		t.Fatal(err)
	}
	acc.HighMem = false
	acc.GPUStrategy = core.GPUStrategyCustom
	acc.QueueTargets = []core.AcceleratorOption{core.AccG4}

	eng := colab.NewEngine(runner.NewOSRunner(), v)
	res := eng.ProvisionSessionWithOptions(context.Background(), acc, colab.ProvisionOptions{
		ProxyURL: "http://127.0.0.1:7890",
	})
	if res.Outcome.Kind != core.OutcomeAllocated {
		t.Fatalf("real subprocess provision failed: %+v", res.Outcome)
	}
	if _, err := eng.FetchSessions(context.Background(), acc); err != nil {
		t.Fatalf("real subprocess FetchSessions failed: %v", err)
	}

	raw, err := os.ReadFile(envLogPath)
	if err != nil {
		t.Fatal(err)
	}
	blocks := strings.Split(strings.TrimSpace(string(raw)), "---")
	if len(blocks) < 2 {
		t.Fatalf("expected 2 logged CLI invocations (new + sessions), got:\n%s", string(raw))
	}
	newBlock := blocks[0]
	sessBlock := blocks[1]
	for _, want := range []string{
		"RETRIES=0",
		"REQ_TIMEOUT=180",
		"HTTPS_PROXY=http://127.0.0.1:7890",
		"https_proxy=http://127.0.0.1:7890",
		"ALL_PROXY=http://127.0.0.1:7890",
		"NO_PROXY=localhost,127.0.0.1,::1",
	} {
		if !strings.Contains(newBlock, want) {
			t.Fatalf("expected %q in `colab new` child env, got:\n%s", want, newBlock)
		}
	}
	if strings.Contains(newBlock, ".google.com") {
		t.Fatalf("explicit provision proxy must NOT inherit host NO_PROXY wildcards like .google.com:\n%s", newBlock)
	}
	if !strings.Contains(newBlock, "ADC=") || strings.Contains(newBlock, "ADC=\n") {
		t.Fatalf("expected isolated ADC file merged into `colab new` env, got:\n%s", newBlock)
	}
	if strings.Contains(sessBlock, "127.0.0.1:7890") || strings.Contains(sessBlock, "stale-global") {
		t.Fatalf("proxy must NOT leak into `colab sessions` env, got:\n%s", sessBlock)
	}
	if !strings.Contains(sessBlock, "RETRIES=0") {
		t.Fatalf("expected RETRIES=0 preserved in BaseEnvironment, got:\n%s", sessBlock)
	}
}
