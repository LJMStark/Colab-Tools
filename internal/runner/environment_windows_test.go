//go:build windows

package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWSLEnvironmentPreservesUserEntries(t *testing.T) {
	t.Setenv("WsLeNv", "CUSTOM/lp:MixedVar/u:google_application_credentials/u:COLAB_TOOLS_RUN_TOKEN/w:HTTP_PROXY/p")
	t.Setenv("MixedVar", "hello")
	t.Setenv("CUSTOM", "custom-value")
	t.Setenv("COLAB_TOOLS_EXPLICIT_PROXY", "stale")
	dir := t.TempDir()
	env, err := wslEnvironment(map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": filepath.Join(dir, "adc.json"), "HTTP_PROXY": "http://proxy.invalid", "ALL_PROXY": "http://proxy.invalid"}, filepath.Join(dir, "token"))
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{}
	for _, item := range env {
		key, val, _ := strings.Cut(item, "=")
		if _, ok := values[strings.ToUpper(key)]; ok {
			t.Fatalf("duplicate environment key %s", key)
		}
		values[strings.ToUpper(key)] = val
	}
	got := values["WSLENV"]
	for _, entry := range []string{"CUSTOM/lp", "MixedVar/u", "GOOGLE_APPLICATION_CREDENTIALS/p", "COLAB_TOOLS_RUN_TOKEN/p", "COLAB_TOOLS_EXPLICIT_PROXY", "HTTP_PROXY"} {
		found := false
		for _, item := range strings.Split(got, ":") {
			if item == entry {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing %s in %s", entry, got)
		}
	}
	if strings.Contains(got, "HTTP_PROXY/p") || strings.Contains(got, "credentials/u") || values["CUSTOM"] != "custom-value" {
		t.Fatalf("merge failed: %s", got)
	}
	foundMixed := false
	for i, item := range env {
		if item == "MixedVar=hello" {
			foundMixed = true
		}
		if item == "MIXEDVAR=hello" {
			t.Fatal("unmanaged environment variable lost its original case")
		}
		if i > 0 && strings.ToUpper(env[i-1]) > strings.ToUpper(item) {
			t.Fatal("environment is not sorted case-insensitively")
		}
	}
	if !foundMixed {
		t.Fatal("MixedVar was not preserved")
	}
	env, err = wslEnvironment(nil, filepath.Join(dir, "token"))
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range env {
		if strings.HasPrefix(item, "COLAB_TOOLS_EXPLICIT_PROXY=") {
			t.Fatal("inherited proxy permission was retained")
		}
	}
}

func TestWSLDistroNativeStatus(t *testing.T) {
	status, err := InspectWSLDistro(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !status.Registered || status.Version != 2 {
		t.Fatalf("CI requires pinned Ubuntu-24.04 WSL 2, got %+v", status)
	}
}

func TestWindowsShortPathsEndToEnd(t *testing.T) {
	longDir := filepath.Join(t.TempDir(), "Colab Tools Long Path Fixture")
	if err := os.MkdirAll(longDir, 0700); err != nil {
		t.Fatal(err)
	}
	ptr, err := windows.UTF16PtrFromString(longDir)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, 32768)
	n, err := windows.GetShortPathName(ptr, &buf[0], uint32(len(buf)))
	if err != nil {
		t.Fatal(err)
	}
	short := windows.UTF16ToString(buf[:n])
	if !strings.Contains(short, "~") {
		if os.Getenv("COLAB_TOOLS_REQUIRE_SHORT_PATH") == "1" {
			t.Fatal("real 8.3 path required; enable NTFS 8dot3 names before creating test directories")
		}
		t.Skip("8.3 aliases are disabled on this volume")
	}
	// Runner %TEMP% itself may already contain an 8.3 segment (e.g. RUNNER~1).
	longBuf := make([]uint16, 32768)
	longN, err := windows.GetLongPathName(ptr, &longBuf[0], uint32(len(longBuf)))
	if err != nil {
		t.Fatal(err)
	}
	wantLongDir := windows.UTF16ToString(longBuf[:longN])
	got, err := normalizeWindowsPath(filepath.Join(short, "new", "output.mp4"))
	if err != nil || strings.Contains(got, "~") || !strings.EqualFold(got, filepath.Join(wantLongDir, "new", "output.mp4")) {
		t.Fatalf("future path: %q (want %q) %v", got, filepath.Join(wantLongDir, "new", "output.mp4"), err)
	}
	t.Setenv("TMP", short)
	t.Setenv("TEMP", short)
	cmd, release := CommandContext(t.Context(), "/bin/true", nil, nil)
	defer release()
	if cmd.Err != nil {
		t.Fatal(cmd.Err)
	}
	for _, item := range cmd.Env {
		if strings.HasPrefix(item, "COLAB_TOOLS_RUN_TOKEN=") && strings.Contains(item, "~") {
			t.Fatalf("token retained an 8.3 alias: %s", item)
		}
	}
	adc := filepath.Join(short, "adc.json")
	if err := os.WriteFile(adc, []byte(`{"fixture":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	cliPath, err := CLIPath(t.Context(), adc)
	if err != nil {
		t.Fatal(err)
	}
	future, err := CLIPath(t.Context(), filepath.Join(short, "new", "output.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cliPath, "~") || strings.Contains(future, "~") {
		t.Fatalf("short alias leaked: %s %s", cliPath, future)
	}
	// Successful execution proves the token created under short TMP was bridged;
	// JSON loading and path equality exercise ADC and CLIPath together.
	res := NewOSRunner().Run(t.Context(), "python3", []string{"-c", `import json,os,sys
assert os.environ["GOOGLE_APPLICATION_CREDENTIALS"] == sys.argv[1]
assert json.load(open(sys.argv[1]))["fixture"] is True
assert "~" not in sys.argv[2]`, cliPath, future}, RunOptions{ExtraEnv: map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": adc}})
	if res.ExitCode != 0 {
		t.Fatalf("short-path token/ADC/CLI bridge: %+v", res)
	}
}
