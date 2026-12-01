package integrations

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestConfigPathEnvironmentOverrides(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	if got := DefaultCodexConfigPath(); got != filepath.Join(home, ".codex", "config.toml") {
		t.Fatalf("default Codex path = %q", got)
	}
	if got := DefaultOpenCodeConfigPath(); got != filepath.Join(home, ".config", "opencode", "opencode.json") {
		t.Fatalf("default OpenCode path = %q", got)
	}
	codexHome := filepath.Join(home, "custom codex")
	xdg := filepath.Join(home, "custom config")
	t.Setenv("CODEX_HOME", codexHome)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if got := DefaultCodexConfigPath(); got != filepath.Join(codexHome, "config.toml") {
		t.Fatalf("overridden Codex path = %q", got)
	}
	if got := DefaultOpenCodeConfigPath(); got != filepath.Join(xdg, "opencode", "opencode.json") {
		t.Fatalf("overridden OpenCode path = %q", got)
	}
}

func TestResolveNativeToolPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "local"))
	pathDir := filepath.Join(home, "path bin")
	fallback := filepath.Join(home, ".local", "bin")
	for _, dir := range []string{pathDir, fallback} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", pathDir)
	name := "colab-tools-native-test"
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	if got := ResolveNativeToolPath(name); got != "" {
		t.Fatalf("missing tool resolved as %q", got)
	}
	writeTool := func(dir string) string {
		t.Helper()
		path := filepath.Join(dir, name+ext)
		if err := os.WriteFile(path, []byte("test"), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	fallbackPath := writeTool(fallback)
	if got := ResolveNativeToolPath(name); got != fallbackPath && (runtime.GOOS != "windows" || !strings.EqualFold(got, fallbackPath)) {
		t.Fatalf("fallback path = %q, want %q", got, fallbackPath)
	}
	pathTool := writeTool(pathDir)
	if got := ResolveNativeToolPath(name); got != pathTool && (runtime.GOOS != "windows" || !strings.EqualFold(got, pathTool)) {
		t.Fatalf("PATH must take priority: got %q, want %q", got, pathTool)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(pathTool, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(fallbackPath, 0o644); err != nil {
			t.Fatal(err)
		}
		if got := ResolveNativeToolPath(name); got != "" {
			t.Fatalf("non-executable file resolved as %q", got)
		}
	}
}

func TestOpenCCSwitchDBEscapesPathAndRequiresExistingFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "profile # %20 with spaces")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "cc # %20.db")
	uriPath := filepath.ToSlash(path)
	if runtime.GOOS == "windows" {
		uriPath = "/" + uriPath
	}
	uri := url.URL{Scheme: "file", Path: uriPath}
	fixture, err := sql.Open("sqlite", uri.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.Exec("CREATE TABLE marker (value TEXT); INSERT INTO marker VALUES ('original')"); err != nil {
		fixture.Close()
		t.Fatal(err)
	}
	if err := fixture.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := openCCSwitchDB(path)
	if err != nil {
		t.Fatal(err)
	}
	var value string
	if err := db.QueryRow("SELECT value FROM marker").Scan(&value); err != nil || value != "original" {
		t.Fatalf("wrong database opened: value=%q err=%v", value, err)
	}
	var timeout int
	if err := db.QueryRow("PRAGMA busy_timeout").Scan(&timeout); err != nil || timeout != 5000 {
		t.Fatalf("busy timeout=%d err=%v", timeout, err)
	}
	db.Close()
	missing := filepath.Join(dir, "missing # %20.db")
	if db, err := openCCSwitchDB(missing); err == nil {
		db.Close()
		t.Fatal("opening a missing database must fail")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		t.Fatalf("unexpected side database created: %v", entries)
	}
}
