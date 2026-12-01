//go:build windows

package integrations

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveNativeToolPathWindowsExtensionsAndDirectories(t *testing.T) {
	for _, test := range []struct {
		name, directory, extension string
	}{
		{"local-exe", "localbin", ".exe"},
		{"npm-cmd", "npm", ".cmd"},
		{"claude-bat", "claude", ".bat"},
		{"generic-program", "generic", ".cmd"},
		{"pathext", "localbin", ".custom"},
	} {
		t.Run(test.name, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "Profile With Spaces")
			t.Setenv("USERPROFILE", home)
			t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
			t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
			t.Setenv("PATH", filepath.Join(home, "empty path"))
			t.Setenv("PATHEXT", ".CUSTOM")
			name := "claude"
			dir := filepath.Join(home, ".local", "bin")
			switch test.directory {
			case "npm":
				dir = filepath.Join(os.Getenv("APPDATA"), "npm")
			case "claude":
				dir = filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "claude")
			case "generic":
				name = "codex"
				dir = filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", name)
			}
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, name+test.extension)
			if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := ResolveNativeToolPath(name); !strings.EqualFold(got, path) {
				t.Fatalf("resolved %q, want %q", got, path)
			}
			if name == "claude" && !DetectInstalledTools().ClaudeCodeInstalled {
				t.Fatal("tool detection did not use the native resolver")
			}
		})
	}
}
