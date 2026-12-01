package doctor

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/runner"
)

type inspectionRunner struct {
	paths       map[string]string
	lookupError error
	run         func(string, []string, runner.RunOptions) runner.Result
	shell       func(string, runner.RunOptions) runner.Result
	calls       []string
}

func (r *inspectionRunner) Run(_ context.Context, name string, args []string, opts runner.RunOptions) runner.Result {
	r.calls = append(r.calls, name)
	if r.run != nil {
		return r.run(name, args, opts)
	}
	return runner.Result{}
}
func (r *inspectionRunner) RunShell(_ context.Context, command string, opts runner.RunOptions) runner.Result {
	r.calls = append(r.calls, command)
	if r.shell != nil {
		return r.shell(command, opts)
	}
	return runner.Result{}
}
func (r *inspectionRunner) RunStreamingShell(context.Context, string, time.Duration, func(string)) runner.Result {
	panic("unexpected installation")
}
func (r *inspectionRunner) LookPath(name string) string { return r.paths[name] }
func (r *inspectionRunner) LookPathContext(_ context.Context, name string) (string, error) {
	r.calls = append(r.calls, "lookup:"+name)
	if r.lookupError != nil {
		return "", r.lookupError
	}
	if path := r.paths[name]; path != "" {
		return path, nil
	}
	return "", exec.ErrNotFound
}

func TestInspectWindowsDistroClassification(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status runner.WSLDistroStatus
		err    error
		method InstallMethod
		detail string
	}{
		{name: "missing", method: MethodWSLRequired, detail: "尚未安装"},
		{name: "other Ubuntu", status: runner.WSLDistroStatus{OtherUbuntu: []string{"Ubuntu"}}, method: MethodWSLRequired, detail: "检测到其他发行版如 Ubuntu，本应用固定使用 Ubuntu-24.04"},
		{name: "WSL1", status: runner.WSLDistroStatus{Registered: true, Version: 1}, method: MethodWSLVersion, detail: "WSL 1"},
		{name: "unknown version", status: runner.WSLDistroStatus{Registered: true, Version: 9}, method: MethodWSLRetry, detail: "无法确认"},
		{name: "native API failure", err: errors.New("WSL service unavailable"), method: MethodWSLRetry, detail: "暂时无法检查"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &inspectionRunner{}
			rep := inspect(context.Background(), r, "windows", "amd64", func(context.Context) (runner.WSLDistroStatus, error) { return tc.status, tc.err })
			if rep.RecommendedMethod != tc.method || !strings.Contains(rep.PackageManagerSummary(), tc.detail) {
				t.Fatalf("report: %+v", rep)
			}
			if len(r.calls) != 0 {
				t.Fatalf("queried Linux before registration/version check: %v", r.calls)
			}
			if tc.err != nil && !strings.Contains(rep.DiagnosticDetail, tc.err.Error()) {
				t.Fatalf("missing API diagnostics: %+v", rep)
			}
		})
	}
}

func wsl2Status(context.Context) (runner.WSLDistroStatus, error) {
	return runner.WSLDistroStatus{Registered: true, Version: 2}, nil
}

func TestInspectWindowsColdStartFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result runner.Result
		reason string
	}{
		{"timeout", runner.Result{ExitCode: -15, TimedOut: true}, "启动超时"},
		{"file bridge", runner.Result{ExitCode: 130}, "文件互通异常"},
		{"service", runner.Result{ExitCode: 50, Stderr: "WSL service\n unavailable"}, "启动失败"},
		{"cancel", runner.Result{ExitCode: -2, Canceled: true}, "已取消"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &inspectionRunner{run: func(name string, args []string, opts runner.RunOptions) runner.Result {
				if name != "/bin/true" || opts.Timeout != 35*time.Second {
					t.Fatalf("cold-start probe: %s %+v", name, opts)
				}
				return tc.result
			}}
			rep := inspect(context.Background(), r, "windows", "amd64", wsl2Status)
			if rep.RecommendedMethod != MethodWSLRetry || !strings.Contains(rep.WSLFailureReason, tc.reason) || !strings.Contains(rep.DiagnosticDetail, "退出码") {
				t.Fatalf("report: %+v", rep)
			}
			if len(r.calls) != 1 {
				t.Fatalf("continued after failed boot: %v", r.calls)
			}
			if tc.result.Stderr != "" && !strings.Contains(rep.DiagnosticDetail, "WSL service unavailable") {
				t.Fatalf("stderr omitted: %+v", rep)
			}
			if rep.RecommendedMethod.ManualShellCommand() != "" {
				t.Fatal("retry must not suggest installation")
			}
		})
	}
}

func TestInspectWindowsPackagesBeforeDiscovery(t *testing.T) {
	for _, tc := range []struct {
		name   string
		deps   runner.Result
		method InstallMethod
	}{
		{"missing packages", runner.Result{ExitCode: 1}, MethodWSLPackages},
		{"package probe timeout", runner.Result{ExitCode: -15, TimedOut: true}, MethodWSLRetry},
		{"bridge failure", runner.Result{ExitCode: 130}, MethodWSLRetry},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &inspectionRunner{shell: func(command string, opts runner.RunOptions) runner.Result {
				for _, tool := range []string{"ssh", "ssh-keygen", "curl", "flock"} {
					if !strings.Contains(command, "command -v "+tool) {
						t.Errorf("missing dependency %s", tool)
					}
				}
				return tc.deps
			}}
			rep := inspect(context.Background(), r, "windows", "amd64", wsl2Status)
			if rep.RecommendedMethod != tc.method {
				t.Fatalf("report: %+v", rep)
			}
			if len(r.calls) != 2 {
				t.Fatalf("unexpected discovery before dependencies ready: %v", r.calls)
			}
		})
	}
}

func TestInspectHealthyCLIAndUnixMethods(t *testing.T) {
	for _, tc := range []struct {
		name, goos, goarch, uv, pipx, brew string
		method                             InstallMethod
	}{
		{"Windows custom kernel", "windows", "amd64", "/custom/uv", "", "", MethodUVTool},
		{"Linux pipx", "linux", "amd64", "", "/custom/pipx", "", MethodPipx},
		{"Mac Homebrew", "darwin", "arm64", "", "", "/custom/brew", MethodHomebrewThenUV},
		{"Intel installer", "darwin", "amd64", "/custom/uv", "", "", MethodIntelMac},
		{"official installer", "linux", "amd64", "", "", "", MethodOfficialUVScript},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &inspectionRunner{paths: map[string]string{"colab": "/custom tools/colab", "uv": tc.uv, "pipx": tc.pipx, "brew": tc.brew, "python3": "/usr/bin/python3"}, run: func(name string, args []string, _ runner.RunOptions) runner.Result {
				if name == "/bin/true" {
					return runner.Result{}
				}
				if name != "/custom tools/colab" || len(args) != 1 || args[0] != "version" {
					t.Fatalf("health did not use discovered absolute CLI: %s %v", name, args)
				}
				return runner.Result{Stdout: "google-colab-cli 0.8.2"}
			}}
			rep := inspect(context.Background(), r, tc.goos, tc.goarch, func(ctx context.Context) (runner.WSLDistroStatus, error) {
				if tc.goos != "windows" {
					t.Fatal("Unix inspected WSL")
				}
				return wsl2Status(ctx)
			})
			if !rep.ColabInstalled || rep.ColabPath != "/custom tools/colab" || rep.ColabVersion != "0.8.2" || rep.RecommendedMethod != tc.method {
				t.Fatalf("report: %+v", rep)
			}
			for _, call := range r.calls {
				if call == "uname" {
					t.Fatal("must never infer WSL version from uname")
				}
			}
		})
	}
}

func TestInspectDiscoveryFailureIsNotMissing(t *testing.T) {
	for _, goos := range []string{"windows", "linux"} {
		t.Run(goos, func(t *testing.T) {
			r := &inspectionRunner{lookupError: context.DeadlineExceeded}
			rep := inspect(context.Background(), r, goos, "amd64", wsl2Status)
			if rep.ColabBrokenReason == "" || !strings.Contains(rep.DiagnosticDetail, "deadline exceeded") {
				t.Fatalf("lookup failure lost: %+v", rep)
			}
			if goos == "windows" && rep.RecommendedMethod != MethodWSLRetry {
				t.Fatalf("misclassified lookup timeout: %+v", rep)
			}
		})
	}
}

func TestProbeColabHealthFallbackAndBrokenCLI(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fallback runner.Result
		healthy  bool
	}{
		{"legacy version flag", runner.Result{Stdout: "Version: 0.9.1"}, true},
		{"broken install", runner.Result{ExitCode: 1}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &inspectionRunner{run: func(name string, args []string, _ runner.RunOptions) runner.Result {
				if name != "/venv/bin/colab" {
					t.Fatalf("wrong command %s", name)
				}
				if args[0] == "version" {
					return runner.Result{ExitCode: 1}
				}
				return tc.fallback
			}}
			ok, version, broken, _ := probeColabHealth(context.Background(), r, "/venv/bin/colab")
			if ok != tc.healthy || (ok && version != "0.9.1") || (!ok && broken == "") {
				t.Fatalf("health %v %q %q", ok, version, broken)
			}
		})
	}
	r := &inspectionRunner{}
	if ok, _, reason, _ := probeColabHealth(context.Background(), r, ""); ok || reason != "" || len(r.calls) != 0 {
		t.Fatal("missing CLI should not be probed")
	}
}

func TestInstallCommandsUseLocatedToolsAndFixedOfficialDirectories(t *testing.T) {
	r := &inspectionRunner{paths: map[string]string{"uv": "/custom tools/uv", "pipx": "/custom tools/pipx"}}
	for method, want := range map[InstallMethod]string{
		MethodUVTool: "'/custom tools/uv' tool install --upgrade google-colab-cli",
		MethodPipx:   "'/custom tools/pipx' install --force google-colab-cli",
	} {
		got, err := installShellCommand(context.Background(), r, method)
		if err != nil || got != want {
			t.Fatalf("%s: %q %v", method, got, err)
		}
	}
	command, err := installShellCommand(context.Background(), r, MethodOfficialUVScript)
	for _, part := range []string{`UV_INSTALL_DIR="$HOME/.local/bin"`, `UV_TOOL_BIN_DIR="$HOME/.local/bin"`, `"$HOME/.local/bin/uv" tool install --upgrade google-colab-cli`} {
		if err != nil || !strings.Contains(command, part) {
			t.Fatalf("official install not deterministic: %q (%v)", command, err)
		}
	}
	r.paths = nil
	if _, err := installShellCommand(context.Background(), r, MethodUVTool); err == nil {
		t.Fatal("missing uv must not execute a bare command")
	}
	if MethodWSLRequired.ManualShellCommand() != "wsl --install -d Ubuntu-24.04" || MethodWSLVersion.ManualShellCommand() != "wsl --set-version Ubuntu-24.04 2" {
		t.Fatal("changed pinned distro")
	}
}

func TestInspectWindowsHealthBridgeFailureDoesNotSuggestReinstall(t *testing.T) {
	for _, result := range []runner.Result{{ExitCode: 130}, {ExitCode: -15, TimedOut: true}, {ExitCode: -2, Canceled: true}} {
		r := &inspectionRunner{paths: map[string]string{"colab": "/tools/colab"}, run: func(name string, args []string, _ runner.RunOptions) runner.Result {
			if name == "/bin/true" {
				return runner.Result{}
			}
			return result
		}}
		rep := inspect(context.Background(), r, "windows", "amd64", wsl2Status)
		if rep.RecommendedMethod != MethodWSLRetry || rep.ColabBrokenReason != "" || strings.Contains(rep.DiagnosticDetail, "重装") {
			t.Fatalf("health infrastructure failure should retry: %+v", rep)
		}
	}
}
