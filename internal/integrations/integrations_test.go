package integrations_test

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/LJMStark/Colab-Tools/internal/integrations"
	_ "modernc.org/sqlite"
)

func TestOpenCodeCodexPerAccountIsolationAndBackups(t *testing.T) {
	tmp := t.TempDir()
	ocPath := filepath.Join(tmp, "opencode.json")
	cdxPath := filepath.Join(tmp, "config.toml")
	bakDir := filepath.Join(tmp, "backups")

	id1 := integrations.IdentifiersForAccount("11111111-1111-1111-1111-111111111111")
	id2 := integrations.IdentifiersForAccount("22222222-2222-2222-2222-222222222222")
	if id1.OpenCodeProviderKey == id2.OpenCodeProviderKey || id1.EnvKey == id2.EnvKey {
		t.Fatal("distinct accounts must produce isolated keys")
	}

	// Existing user provider in OpenCode must be preserved and raw key never written
	_ = os.WriteFile(ocPath, []byte(`{"provider":{"anthropic":{"name":"Official"}}}`), 0o600)
	if _, err := integrations.SyncOpenCode("https://demo.trycloudflare.com", "qwen3.8", id1.OpenCodeProviderKey, id1.EnvKey, "Acc1", ocPath, bakDir); err != nil {
		t.Fatalf("sync opencode 1 failed: %v", err)
	}
	if _, err := integrations.SyncOpenCode("https://demo2.trycloudflare.com", "qwen3.8", id2.OpenCodeProviderKey, id2.EnvKey, "Acc2", ocPath, bakDir); err != nil {
		t.Fatalf("sync opencode 2 failed: %v", err)
	}
	rawOC, _ := os.ReadFile(ocPath)
	var parsed map[string]any
	if err := json.Unmarshal(rawOC, &parsed); err != nil {
		t.Fatal(err)
	}
	provs := parsed["provider"].(map[string]any)
	if _, ok := provs["anthropic"]; !ok {
		t.Fatal("existing official provider was lost")
	}
	if !strings.Contains(string(rawOC), "{env:"+id1.EnvKey+"}") || !strings.Contains(string(rawOC), "{env:"+id2.EnvKey+"}") {
		t.Fatal("expected env-var-only apiKey references")
	}

	// Unmanaged conflict protection in OpenCode
	_ = os.WriteFile(ocPath, []byte(`{"provider":{"`+id1.OpenCodeProviderKey+`":{"name":"User Custom"}}}`), 0o600)
	if _, err := integrations.SyncOpenCode("https://demo.trycloudflare.com", "qwen3.8", id1.OpenCodeProviderKey, id1.EnvKey, "Acc1", ocPath, bakDir); err == nil {
		t.Fatal("expected unmanaged conflict error for OpenCode")
	}

	// Invalid UTF-8 in Codex config.toml must refuse overwrite
	_ = os.WriteFile(cdxPath, []byte{0xff, 0xfe, 0xfd}, 0o600)
	if _, err := integrations.SyncCodexCLI("https://demo.trycloudflare.com", "qwen3.8", id1.CodexTableKey, id1.EnvKey, "Acc1", cdxPath, bakDir); err == nil {
		t.Fatal("expected invalid UTF-8 rejection")
	}

	// Valid Codex TOML preserves default provider and is idempotent
	_ = os.WriteFile(cdxPath, []byte("model_provider = \"openai\"\n"), 0o600)
	if _, err := integrations.SyncCodexCLI("https://demo.trycloudflare.com", "qwen3.8", id1.CodexTableKey, id1.EnvKey, "Acc1", cdxPath, bakDir); err != nil {
		t.Fatalf("codex sync 1 failed: %v", err)
	}
	if _, err := integrations.SyncCodexCLI("https://demo-new.trycloudflare.com", "qwen3.8", id1.CodexTableKey, id1.EnvKey, "Acc1", cdxPath, bakDir); err != nil {
		t.Fatalf("codex sync 2 failed: %v", err)
	}
	rawCdx, _ := os.ReadFile(cdxPath)
	txt := string(rawCdx)
	if !strings.Contains(txt, `model_provider = "openai"`) {
		t.Fatal("default model_provider altered")
	}
	if strings.Count(txt, "[model_providers."+id1.CodexTableKey+"]") != 1 {
		t.Fatalf("expected exactly one managed table, got:\n%s", txt)
	}
	if st, err := os.Stat(bakDir); err == nil && runtime.GOOS != "windows" && st.Mode().Perm() != 0o700 {
		t.Fatalf("backup dir permissions must be 0700, got %o", st.Mode().Perm())
	}
}

func TestCCSwitchZeroCGOWALBackupAndActiveProtection(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", tmp)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(tmp, ".claude"))
	device := filepath.Join(tmp, "settings.json")
	if err := os.WriteFile(device, []byte(`{"currentProviderClaude":"official-claude","keep":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(tmp, "cc-switch.db")
	bakDir := filepath.Join(tmp, "backups")

	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
		PRAGMA journal_mode=WAL;
		CREATE TABLE providers (
			id TEXT PRIMARY KEY,
			app_type TEXT NOT NULL,
			name TEXT NOT NULL,
			settings_config TEXT NOT NULL,
			website_url TEXT,
			category TEXT,
			created_at INTEGER,
			sort_index INTEGER,
			notes TEXT,
			icon TEXT,
			icon_color TEXT,
			meta TEXT,
			is_current INTEGER NOT NULL DEFAULT 0,
			in_failover_queue INTEGER DEFAULT 0,
			cost_multiplier TEXT,
			provider_type TEXT
		);
		INSERT INTO providers (id, app_type, name, settings_config, category, sort_index, is_current)
		VALUES ('official-claude', 'claude', 'Official', '{"env":{"A":"1"}}', 'official', 1, 1);
	`)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	// Refuses overwriting active/official provider
	if _, err := integrations.SyncCCSwitch("official-claude", "Bad", "https://demo.trycloudflare.com", "sk-test", "qwen", 262144, "L4", "Acc", dbPath, bakDir); err == nil {
		t.Fatal("must refuse overwriting active/official provider")
	}

	// Inserts new standby provider cleanly and writes WAL-safe backup
	if _, err := integrations.SyncCCSwitch("colab-standby", "Colab Qwen", "https://demo.trycloudflare.com", "sk-test", "qwen4-35b-uncensored", 131072, "A100", "Acc", dbPath, bakDir); err != nil {
		t.Fatalf("standby insert failed: %v", err)
	}
	entries, _ := os.ReadDir(bakDir)
	if len(entries) == 0 {
		t.Fatal("expected VACUUM INTO WAL-safe backup file")
	}

	// Activating our managed CC Switch provider sets is_current=1, demotes previous current provider,
	// writes full Claude Code env (including API_TIMEOUT_MS), and mirrors ~/.claude/settings.json.
	claudeSettings := filepath.Join(tmp, ".claude", "settings.json")
	if _, err := os.Stat(claudeSettings); !os.IsNotExist(err) {
		t.Fatal("standby sync touched Claude settings")
	}
	if err := os.MkdirAll(filepath.Dir(claudeSettings), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claudeSettings, []byte("null"), 0600); err != nil {
		t.Fatal(err)
	}
	activate := func() error {
		_, err := integrations.ActivateCCSwitch("colab-standby", "Qwen4", "https://live1.trycloudflare.com", "sk-live-1", "qwen4-35b-uncensored", 131072, "A100", "Acc", dbPath, bakDir, claudeSettings)
		return err
	}
	if activate() == nil {
		t.Fatal("must not report success with malformed Claude settings")
	}
	if err := os.WriteFile(claudeSettings, []byte(`{"env":{"ANTHROPIC_AUTH_TOKEN":"PROXY_MANAGED"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if activate() != integrations.ErrCCSwitchProxy {
		t.Fatal("must not hijack CC Switch proxy mode")
	}
	db, err = sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	assertCurrent := func(id string) {
		t.Helper()
		var got string
		if err := db.QueryRow("SELECT GROUP_CONCAT(id) FROM providers WHERE app_type='claude' AND is_current=1").Scan(&got); err != nil || got != id {
			t.Fatalf("current provider %q, expected %q, err=%v", got, id, err)
		}
		raw, err := os.ReadFile(device)
		var prefs map[string]any
		if err != nil || json.Unmarshal(raw, &prefs) != nil || prefs["currentProviderClaude"] != id || prefs["keep"] != true {
			t.Fatalf("device pointer or unrelated values lost: %v", err)
		}
	}
	assertCurrent("official-claude")
	if err := os.WriteFile(claudeSettings, []byte(`{"env":{"ANTHROPIC_API_KEY":"old","keep":"yes"},"permissions":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := integrations.ActivateCCSwitch("colab-standby", "Qwen4 无审查", "https://live1.trycloudflare.com/", "sk-live-1", "qwen4-35b-uncensored", 131072, "A100", "Acc", dbPath, bakDir, claudeSettings); err != nil {
		t.Fatalf("ActivateCCSwitch failed: %v", err)
	}
	rawClaude1, err := os.ReadFile(claudeSettings)
	assertCurrent("colab-standby")
	if strings.Contains(string(rawClaude1), "ANTHROPIC_API_KEY") || !strings.Contains(string(rawClaude1), `"keep": "yes"`) {
		t.Fatal("conflicting auth or unrelated setting lost")
	}
	if err != nil {
		t.Fatalf("expected ~/.claude/settings.json created: %v", err)
	}
	if !strings.Contains(string(rawClaude1), `"ANTHROPIC_BASE_URL": "https://live1.trycloudflare.com"`) ||
		!strings.Contains(string(rawClaude1), `"ANTHROPIC_MODEL": "qwen4-35b-uncensored"`) ||
		!strings.Contains(string(rawClaude1), `"API_TIMEOUT_MS": "600000"`) {
		t.Fatalf("unexpected mirrored claude settings: %s", string(rawClaude1))
	}

	// Subsequent SyncCCSwitch on an ALREADY-ACTIVE managed provider must hot-update the new Cloudflare URL
	// instead of failing with ErrActiveProviderLock, while also refreshing ~/.claude/settings.json!
	if _, err := integrations.SyncCCSwitch("colab-standby", "Qwen4 无审查", "https://live2.trycloudflare.com", "sk-live-2", "qwen4-35b-uncensored", 131072, "H100", "Acc", dbPath, bakDir); err != nil {
		t.Fatalf("hot-updating active managed CC Switch provider must succeed, got: %v", err)
	}
	rawClaude2, _ := os.ReadFile(claudeSettings)
	if !strings.Contains(string(rawClaude2), `"ANTHROPIC_BASE_URL": "https://live2.trycloudflare.com"`) ||
		!strings.Contains(string(rawClaude2), `"ANTHROPIC_AUTH_TOKEN": "sk-live-2"`) {
		t.Fatalf("expected active claude settings hot-updated to live2 URL/key, got:\n%s", string(rawClaude2))
	}

	// Local settings take priority over a stale database pointer.
	if err := os.WriteFile(device, []byte(`{"currentProviderClaude":"official-claude"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := integrations.SyncCCSwitch("colab-standby", "Qwen4", "https://live3.trycloudflare.com", "sk-live-3", "qwen4-35b-uncensored", 8192, "T4", "Acc", dbPath, bakDir); err != nil {
		t.Fatal(err)
	}
	if after, err := os.ReadFile(claudeSettings); err != nil || string(after) != string(rawClaude2) {
		t.Fatal("standby update changed another provider's settings")
	}
	var cfg string
	if err := db.QueryRow("SELECT settings_config FROM providers WHERE id='colab-standby'").Scan(&cfg); err != nil {
		t.Fatal(err)
	}
	var provider struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(cfg), &provider); err != nil {
		t.Fatal(err)
	}
	if provider.Env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] != "8192" || provider.Env["CLAUDE_CODE_AUTO_COMPACT_WINDOW"] != "6144" || provider.Env["ANTHROPIC_AUTH_TOKEN"] != "sk-live-3" {
		t.Fatal("provider did not receive actual serving limits or rotated credentials")
	}
	// Refuses writing when CC Switch schema changed (missing expected columns)
	badDBPath := filepath.Join(tmp, "cc-switch-changed.db")
	badDB, err := sql.Open("sqlite", "file:"+filepath.ToSlash(badDBPath))
	if err != nil {
		t.Fatal(err)
	}
	_, err = badDB.Exec(`CREATE TABLE providers (id TEXT PRIMARY KEY, name TEXT);`)
	if err != nil {
		t.Fatal(err)
	}
	_ = badDB.Close()
	if _, err := integrations.SyncCCSwitch("colab-standby", "Colab Qwen", "https://demo.trycloudflare.com", "sk-test", "qwen", 262144, "L4", "Acc", badDBPath, bakDir); err == nil {
		t.Fatal("must refuse writing when CC Switch providers table schema is incompatible")
	}
}

func TestSafeDefaultCopySnippetsNeverLeakSecret(t *testing.T) {
	safe := integrations.ExportEnvSnippet(integrations.ProtocolOpenAI, "https://demo.trycloudflare.com", "qwen", "sk-secret-token", "COLAB_TOOLS_API_KEY_TEST", false)
	if strings.Contains(safe, "sk-secret-token") {
		t.Fatal("default safe snippet leaked raw secret")
	}
	raw := integrations.ExportEnvSnippet(integrations.ProtocolOpenAI, "https://demo.trycloudflare.com", "qwen", "sk-secret-token", "COLAB_TOOLS_API_KEY_TEST", true)
	if !strings.Contains(raw, "sk-secret-token") {
		t.Fatal("explicit secret snippet missing secret")
	}
}
