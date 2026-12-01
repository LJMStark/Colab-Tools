package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/runner"
	"golang.org/x/sys/windows"
)

func TestClaudeConsoleCommandLineLaunchesLiteralPaths(t *testing.T) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	cmdExe := filepath.Join(system, "cmd.exe")
	for _, directory := range []string{"Native Claude With Spaces", "literal %TEMP%", "literal !PATH!", "literal & caret^ (parentheses)", "all %TEMP% !PATH! & ^ (spaces)"} {
		for _, extension := range []string{".exe", ".cmd", ".bat"} {
			t.Run(directory+extension, func(t *testing.T) {
				dir := filepath.Join(t.TempDir(), directory)
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(dir, "claude"+extension)
				content := []byte("@echo resolved-native-claude\r\n")
				if extension == ".exe" {
					content, err = os.ReadFile(filepath.Join(system, "whoami.exe"))
					if err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(path, content, 0o755); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				command := exec.CommandContext(ctx, cmdExe)
				// A stale value containing quotes must be removed before cmd sees it.
				inherited := append(os.Environ(), `colab_tools_claude_exe=" & echo injected & rem "`, `QUOTED_FIXTURE="value & echo injected"`)
				command.Env, err = claudeConsoleEnvironment(inherited, path)
				if err != nil {
					t.Fatal(err)
				}
				// /c uses the same /s quote stripping as /k but exits after the fixture.
				line := strings.Replace(claudeConsoleCommandLine(cmdExe), " /k ", " /c ", 1)
				// /v:off must override an earlier request for delayed expansion.
				line = strings.Replace(line, " /d ", " /d /v:on ", 1)
				command.SysProcAttr = &syscall.SysProcAttr{CmdLine: line}
				output, err := command.CombinedOutput()
				if err != nil || strings.TrimSpace(string(output)) == "" {
					t.Fatalf("native %s launch failed: err=%v output=%q", extension, err, output)
				}
				if extension != ".exe" && strings.TrimSpace(string(output)) != "resolved-native-claude" {
					t.Fatalf("unexpected launcher output: %q", output)
				}
				if extension == ".exe" {
					want, err := exec.Command(filepath.Join(system, "whoami.exe")).Output()
					if err != nil || string(output) != string(want) {
						t.Fatalf("unexpected executable output: %q, want %q (err=%v)", output, want, err)
					}
				}
			})
		}
	}
}

func TestClaudeConsoleEnvironmentRejectsUnsafePaths(t *testing.T) {
	for _, path := range []string{`C:\bad" & echo injected`, "C:\\bad\rpath", "C:\\bad\npath"} {
		if _, err := claudeConsoleEnvironment(nil, path); err == nil {
			t.Fatalf("accepted invalid path %q", path)
		}
	}
	env, err := claudeConsoleEnvironment([]string{"OTHER=kept", `COLAB_TOOLS_CLAUDE_EXE="bad"`, "Colab_Tools_Claude_Exe=stale"}, `C:\literal %TEMP% !PATH! &\claude.cmd`)
	if err != nil || len(env) != 2 || env[0] != "OTHER=kept" || env[1] != `COLAB_TOOLS_CLAUDE_EXE=C:\literal %TEMP% !PATH! &\claude.cmd` {
		t.Fatalf("unexpected environment: %q, %v", env, err)
	}
	if got := claudeConsoleCommandLine(`C:\Windows\System32\cmd.exe`); got != `C:\Windows\System32\cmd.exe /d /v:off /s /k ""%COLAB_TOOLS_CLAUDE_EXE%""` {
		t.Fatalf("unexpected command line: %q", got)
	}
}

func TestWindowsIndependentCloudConsole(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "console-result")
	adc := filepath.Join(dir, "temporary-login.json")
	if err := os.WriteFile(adc, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	path, err := runner.CLIPath(t.Context(), marker)
	if err != nil {
		t.Fatal(err)
	}
	command := `if [[ -t 0 && -t 1 && -t 2 ]]; then result=interactive; else result=redirected; fi; printf %s "$result" > ` + runner.ShellEscapePOSIX(path)
	if err := openCloudTerminalCommand(command, adc); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		result, err := os.ReadFile(marker)
		if err == nil && len(result) > 0 {
			if string(result) != "interactive" {
				t.Fatalf("independent console input or output was redirected: %q", result)
			}
			if _, err := os.Stat(adc); os.IsNotExist(err) {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("independent WSL console did not complete and clean up its login file")
}
