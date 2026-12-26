package integrations

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/runner"
	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

var (
	ErrInvalidEndpoint    = errors.New("服务端点地址格式无效")
	ErrInvalidModelAlias  = errors.New("模型别名包含非法字符")
	ErrInvalidIdentifier  = errors.New("配置标识符不合法")
	ErrUnmanagedConflict  = errors.New("检测到非本应用托管的同名配置，为安全已取消写入")
	ErrMalformedConfig    = errors.New("现有配置文件格式异常或读取失败，已保留原文件")
	ErrUnsafeFilePath     = errors.New("目标路径或备份目录不安全，已取消写入")
	ErrDatabaseNotFound   = errors.New("未检测到 CC Switch 数据库 (~/.cc-switch/cc-switch.db)")
	ErrActiveProviderLock = errors.New("目标渠道当前处于激活或官方状态，已跳过覆写以保护配置")
	ErrCCSwitchProxy      = errors.New("CC Switch 正在代理 Claude Code，请在 CC Switch 中选择此渠道")
	ErrBackupFailed       = errors.New("数据库在线备份失败，已中止写入")
	ErrIO                 = errors.New("读写配置文件失败")
)

var (
	keyRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	envRe = regexp.MustCompile(`^[A-Z0-9_]{1,80}$`)
	mu    sync.Mutex
)

type DetectionSnapshot struct {
	CCSwitchInstalled   bool
	OpenCodeInstalled   bool
	CodexInstalled      bool
	ClaudeCodeInstalled bool
}

type AccountIdentifiers struct {
	OpenCodeProviderKey string
	CodexTableKey       string
	EnvKey              string
}

func IdentifiersForAccount(accountID string) AccountIdentifiers {
	compact := strings.ToLower(strings.ReplaceAll(accountID, "-", ""))
	if compact == "" {
		compact = "default"
	}
	return AccountIdentifiers{
		OpenCodeProviderKey: "colab-tools-" + compact,
		CodexTableKey:       "colab_tools_" + compact,
		EnvKey:              "COLAB_TOOLS_API_KEY_" + strings.ToUpper(compact),
	}
}

type CopyProtocolKind string

const (
	ProtocolOpenAI    CopyProtocolKind = "OpenAI (/v1)"
	ProtocolAnthropic CopyProtocolKind = "Anthropic"
)

func userHome() string {
	h, _ := os.UserHomeDir()
	return h
}

func DefaultCCSwitchDBPath() string {
	return filepath.Join(userHome(), ".cc-switch", "cc-switch.db")
}

func DefaultCCSwitchBackupDir() string {
	return filepath.Join(userHome(), ".cc-switch", "backups")
}

func DefaultClaudeSettingsPath() string {
	if claudeDir := os.Getenv("CLAUDE_CONFIG_DIR"); claudeDir != "" {
		return filepath.Join(claudeDir, "settings.json")
	}
	return filepath.Join(userHome(), ".claude", "settings.json")
}

func DefaultOpenCodeConfigPath() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "opencode", "opencode.json")
	}
	return filepath.Join(userHome(), ".config", "opencode", "opencode.json")
}

func DefaultCodexConfigPath() string {
	if codexHome := os.Getenv("CODEX_HOME"); codexHome != "" {
		return filepath.Join(codexHome, "config.toml")
	}
	return filepath.Join(userHome(), ".codex", "config.toml")
}

func DefaultBackupDir() string {
	return filepath.Join(core.ConfigDir(), "backups")
}

// ResolveNativeToolPath finds host tools without relying on a GUI application's PATH.
func ResolveNativeToolPath(name string) string {
	if path, err := exec.LookPath(name); err == nil {
		if absolute, err := filepath.Abs(path); err == nil {
			return absolute
		}
	}
	home := userHome()
	dirs := []string{filepath.Join(home, ".local", "bin"), "/opt/homebrew/bin", "/usr/local/bin"}
	extensions := []string{""}
	if runtime.GOOS == "windows" {
		dirs = []string{filepath.Join(home, ".local", "bin")}
		if appData := os.Getenv("APPDATA"); appData != "" {
			dirs = append(dirs, filepath.Join(appData, "npm"))
		}
		if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
			dirs = append(dirs, filepath.Join(localAppData, "Programs", "claude"), filepath.Join(localAppData, "Programs", name))
		}
		if filepath.Ext(name) == "" {
			extensions = strings.Split(os.Getenv("PATHEXT"), ";")
			extensions = append(extensions, ".exe", ".cmd", ".bat")
		}
	}
	for _, dir := range dirs {
		for _, extension := range extensions {
			if runtime.GOOS == "windows" && !strings.HasPrefix(extension, ".") && extension != "" {
				continue
			}
			candidate := filepath.Join(dir, name+extension)
			info, err := os.Stat(candidate)
			if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0) {
				continue
			}
			if absolute, err := filepath.Abs(candidate); err == nil {
				return absolute
			}
		}
	}
	return ""
}

func DetectInstalledTools() DetectionSnapshot {
	home := userHome()
	exists := func(p string) bool {
		_, err := os.Stat(p)
		return err == nil
	}

	return DetectionSnapshot{
		CCSwitchInstalled:   exists(DefaultCCSwitchDBPath()),
		OpenCodeInstalled:   exists(DefaultOpenCodeConfigPath()) || exists(filepath.Dir(DefaultOpenCodeConfigPath())) || ResolveNativeToolPath("opencode") != "",
		CodexInstalled:      exists(DefaultCodexConfigPath()) || exists(filepath.Dir(DefaultCodexConfigPath())) || ResolveNativeToolPath("codex") != "",
		ClaudeCodeInstalled: ResolveNativeToolPath("claude") != "" || exists(filepath.Join(home, ".claude")),
	}
}

type resolvedTarget struct {
	ResolvedPath string
	Exists       bool
	FileMode     os.FileMode
}

func trimBaseURL(baseURL string) string {
	return strings.TrimRight(strings.TrimSpace(baseURL), "/")
}

func sanitizeEnvKey(envKey string) string {
	if envRe.MatchString(envKey) {
		return envKey
	}
	return "COLAB_TOOLS_API_KEY"
}

func ensureMap(parent map[string]any, key string) map[string]any {
	m, _ := parent[key].(map[string]any)
	if m == nil {
		m = map[string]any{}
	}
	return m
}

func OpenAIBaseURL(baseURL string) string {
	clean := trimBaseURL(baseURL)
	if strings.HasSuffix(clean, "/v1") {
		return clean
	}
	return clean + "/v1"
}

func syncManagedFile(
	baseURL, modelAlias, idKey, envKey string,
	configPath, defaultConfigPath, backupDir, backupPrefix, backupExt string,
	transform func(exists bool, raw []byte) (out []byte, parseErr error),
) (string, error) {
	if !core.IsValidEndpointURL(baseURL) {
		return "", ErrInvalidEndpoint
	}
	if !core.IsValidModelAlias(modelAlias) {
		return "", ErrInvalidModelAlias
	}
	if !keyRe.MatchString(idKey) || !envRe.MatchString(envKey) {
		return "", ErrInvalidIdentifier
	}
	if configPath == "" {
		configPath = defaultConfigPath
	}
	if backupDir == "" {
		backupDir = DefaultBackupDir()
	}

	mu.Lock()
	defer mu.Unlock()

	target, err := resolveSafeWritableTarget(configPath)
	if err != nil {
		return "", err
	}
	var raw []byte
	if target.Exists {
		raw, err = os.ReadFile(target.ResolvedPath)
		if err != nil {
			return "", fmt.Errorf("%w: %v", ErrMalformedConfig, err)
		}
	} else if err := os.MkdirAll(filepath.Dir(target.ResolvedPath), 0o755); err != nil {
		return "", fmt.Errorf("%w: %v", ErrIO, err)
	}
	outBytes, err := transform(target.Exists, raw)
	if err != nil {
		return "", err
	}
	if target.Exists {
		if err := createPrivateBackup(raw, backupPrefix, backupExt, backupDir); err != nil {
			return "", err
		}
	}
	if err := writeAtomicallyPreservingMode(outBytes, target.ResolvedPath, target.FileMode); err != nil {
		return "", err
	}
	return target.ResolvedPath, nil
}

// SyncOpenCode safely merges an isolated standby provider into opencode.json using `{env:<envKey>}` (zero plaintext keys).
func SyncOpenCode(baseURL, modelAlias, providerKey, envKey, displayName, configPath, backupDir string) (string, error) {
	return syncManagedFile(baseURL, modelAlias, providerKey, envKey, configPath, DefaultOpenCodeConfigPath(), backupDir, "opencode", "json", func(exists bool, raw []byte) ([]byte, error) {
		root := map[string]any{}
		if exists {
			if len(strings.TrimSpace(string(raw))) > 0 {
				if err := json.Unmarshal(raw, &root); err != nil || root == nil {
					return nil, fmt.Errorf("%w: opencode.json 解析失败", ErrMalformedConfig)
				}
			}
		} else {
			root["$schema"] = "https://opencode.ai/config.json"
		}

		providers := map[string]any{}
		if existing, ok := root["provider"]; ok {
			pMap, ok := existing.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%w: provider 字段不是 JSON 对象", ErrMalformedConfig)
			}
			providers = pMap
		}

		entry := map[string]any{}
		if existingEntry, ok := providers[providerKey]; ok {
			eMap, ok := existingEntry.(map[string]any)
			if !ok || !isManagedOpenCodeEntry(eMap) {
				return nil, fmt.Errorf("%w: opencode.json 已存在未托管的 provider.%s", ErrUnmanagedConflict, providerKey)
			}
			entry = eMap
		}

		opts := ensureMap(entry, "options")
		opts["baseURL"] = OpenAIBaseURL(baseURL)
		opts["apiKey"] = fmt.Sprintf("{env:%s}", envKey)

		models := ensureMap(entry, "models")
		mEntry := ensureMap(models, modelAlias)
		mEntry["name"] = modelAlias + " (Colab)"
		models[modelAlias] = mEntry

		entry["npm"] = "@ai-sdk/openai-compatible"
		entry["name"] = displayName
		entry["options"] = opts
		entry["models"] = models
		entry["x_colab_tools_managed"] = true
		providers[providerKey] = entry
		root["provider"] = providers

		outBytes, err := json.MarshalIndent(root, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrIO, err)
		}
		return append(outBytes, '\n'), nil
	})
}

// SyncCodexCLI safely upserts an isolated `[model_providers.<tableKey>]` block in config.toml.
func SyncCodexCLI(baseURL, modelAlias, tableKey, envKey, displayName, configPath, backupDir string) (string, error) {
	return syncManagedFile(baseURL, modelAlias, tableKey, envKey, configPath, DefaultCodexConfigPath(), backupDir, "codex-config", "toml", func(exists bool, raw []byte) ([]byte, error) {
		existing := ""
		if exists {
			if !utf8.Valid(raw) {
				return nil, fmt.Errorf("%w: config.toml 包含无效 UTF-8 字节", ErrMalformedConfig)
			}
			existing = string(raw)
		}

		beginMarker := "# BEGIN COLAB-TOOLS MANAGED " + tableKey
		endMarker := "# END COLAB-TOOLS MANAGED " + tableKey
		norm := strings.ReplaceAll(existing, "\r\n", "\n")
		lines := strings.Split(norm, "\n")

		var beginIdxs, endIdxs []int
		inTD, inTS := false, false
		for i, line := range lines {
			trimmed := strings.TrimSpace(line)
			if !inTD && !inTS {
				if trimmed == beginMarker || (tableKey == "colab_tools" && trimmed == "# BEGIN COLAB-TOOLS MANAGED") {
					beginIdxs = append(beginIdxs, i)
				} else if trimmed == endMarker || (tableKey == "colab_tools" && trimmed == "# END COLAB-TOOLS MANAGED") {
					endIdxs = append(endIdxs, i)
				}
			}
			updateMultilineTOML(line, &inTD, &inTS)
		}
		if inTD || inTS {
			return nil, fmt.Errorf("%w: config.toml 存在未闭合的多行字符串", ErrMalformedConfig)
		}
		if len(beginIdxs) != len(endIdxs) || len(beginIdxs) > 1 {
			return nil, fmt.Errorf("%w: config.toml 中 Colab Tools 托管标记不成对或重复", ErrMalformedConfig)
		}
		if len(beginIdxs) == 1 && beginIdxs[0] >= endIdxs[0] {
			return nil, fmt.Errorf("%w: config.toml 中 Colab Tools 托管标记顺序错乱", ErrMalformedConfig)
		}

		hasRange := len(beginIdxs) == 1
		bIdx, eIdx := -1, -1
		if hasRange {
			bIdx, eIdx = beginIdxs[0], endIdxs[0]
		}
		inTD, inTS = false, false
		for i, line := range lines {
			if !(hasRange && i >= bIdx && i <= eIdx) && !inTD && !inTS && isTOMLModelProviderHeader(line, tableKey) {
				return nil, fmt.Errorf("%w: config.toml 已存在未托管的 [model_providers.%s]", ErrUnmanagedConflict, tableKey)
			}
			updateMultilineTOML(line, &inTD, &inTS)
		}

		block := []string{
			beginMarker,
			fmt.Sprintf("[model_providers.%s]", tableKey),
			fmt.Sprintf(`name = "%s"`, escapeTOMLString(displayName)),
			fmt.Sprintf(`base_url = "%s"`, escapeTOMLString(OpenAIBaseURL(baseURL))),
			`wire_api = "responses"`,
			fmt.Sprintf(`env_key = "%s"`, envKey),
			endMarker,
		}
		var updated string
		if hasRange {
			outLines := make([]string, 0, len(lines)-((eIdx-bIdx)+1)+len(block))
			outLines = append(outLines, lines[:bIdx]...)
			outLines = append(outLines, block...)
			outLines = append(outLines, lines[eIdx+1:]...)
			updated = strings.Join(outLines, "\n")
		} else if strings.TrimSpace(norm) == "" {
			updated = strings.Join(block, "\n") + "\n"
		} else {
			sep := "\n\n"
			if strings.HasSuffix(norm, "\n\n") {
				sep = ""
			} else if strings.HasSuffix(norm, "\n") {
				sep = "\n"
			}
			updated = norm + sep + strings.Join(block, "\n") + "\n"
		}
		return []byte(updated), nil
	})
}

// SyncCCSwitch performs a zero-CGO WAL-safe SQLite online backup (VACUUM INTO) and BEGIN IMMEDIATE standby write.
func SyncCCSwitch(
	providerID, providerName, baseURL, apiKey, modelAlias string,
	contextLimit int,
	gpuLabel, accountLabel string,
	dbPath, backupDir string,
) (string, error) {
	return syncCCSwitchInternal(providerID, providerName, baseURL, apiKey, modelAlias, contextLimit, gpuLabel, accountLabel, dbPath, backupDir, false, "")
}

// ActivateCCSwitch upserts the managed Colab Tools provider in CC Switch, marks it as the active Claude provider,
// and mirrors the live Anthropic-compatible environment directly into ~/.claude/settings.json for instant use.
func ActivateCCSwitch(
	providerID, providerName, baseURL, apiKey, modelAlias string,
	contextLimit int,
	gpuLabel, accountLabel string,
	dbPath, backupDir, claudeSettingsPath string,
) (string, error) {
	return syncCCSwitchInternal(providerID, providerName, baseURL, apiKey, modelAlias, contextLimit, gpuLabel, accountLabel, dbPath, backupDir, true, claudeSettingsPath)
}

func BuildCCSwitchManagedEnv(baseURL, apiKey, modelAlias string, contextLimit int) map[string]string {
	if contextLimit <= 0 {
		contextLimit = 65536
	}
	autoCompact := contextLimit - min(16384, contextLimit/4)
	return map[string]string{
		"ANTHROPIC_BASE_URL":                       trimBaseURL(baseURL),
		"ANTHROPIC_AUTH_TOKEN":                     apiKey,
		"ANTHROPIC_MODEL":                          modelAlias,
		"ANTHROPIC_SMALL_FAST_MODEL":               modelAlias,
		"ANTHROPIC_DEFAULT_HAIKU_MODEL":            modelAlias,
		"ANTHROPIC_DEFAULT_SONNET_MODEL":           modelAlias,
		"ANTHROPIC_DEFAULT_OPUS_MODEL":             modelAlias,
		"ANTHROPIC_DEFAULT_FABLE_MODEL":            modelAlias,
		"CLAUDE_CODE_SUBAGENT_MODEL":               modelAlias,
		"CLAUDE_CODE_MAX_OUTPUT_TOKENS":            fmt.Sprint(min(16384, contextLimit/4)),
		"API_TIMEOUT_MS":                           "600000",
		"CLAUDE_CODE_DISABLE_1M_CONTEXT":           "1",
		"CLAUDE_CODE_MAX_CONTEXT_TOKENS":           fmt.Sprintf("%d", contextLimit),
		"CLAUDE_CODE_AUTO_COMPACT_WINDOW":          fmt.Sprintf("%d", autoCompact),
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
	}
}

func isManagedCCSwitchRow(providerID, category, notes, meta string) bool {
	if strings.EqualFold(strings.TrimSpace(category), "official") {
		return false
	}
	var marker struct {
		Managed bool `json:"x_colab_tools_managed"`
	}
	_ = json.Unmarshal([]byte(meta), &marker)
	return marker.Managed || (strings.HasPrefix(providerID, "colab-tools-") && strings.HasPrefix(notes, "Colab Tools ["))
}

func syncCCSwitchInternal(
	providerID, providerName, baseURL, apiKey, modelAlias string,
	contextLimit int,
	gpuLabel, accountLabel string,
	dbPath, backupDir string,
	activate bool,
	claudeSettingsPath string,
) (string, error) {
	if dbPath == "" {
		dbPath = DefaultCCSwitchDBPath()
	}
	if backupDir == "" {
		backupDir = DefaultCCSwitchBackupDir()
	}
	if _, err := os.Stat(dbPath); err != nil {
		return "", ErrDatabaseNotFound
	}
	if !keyRe.MatchString(providerID) {
		return "", ErrInvalidIdentifier
	}
	if !core.IsValidEndpointURL(baseURL) || strings.TrimSpace(apiKey) == "" || !core.IsValidModelAlias(modelAlias) {
		return "", ErrInvalidEndpoint
	}
	if strings.TrimSpace(providerName) == "" {
		providerName = "Colab " + modelAlias
	}

	mu.Lock()
	defer mu.Unlock()

	if err := ensurePrivateBackupDir(backupDir); err != nil {
		return "", err
	}

	db, err := openCCSwitchDB(dbPath)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrIO, err)
	}
	defer db.Close()

	// Verify expected CC Switch providers schema before writing so upstream schema changes never corrupt user data.
	if err := verifyCCSwitchSchema(db); err != nil {
		return "", err
	}

	// Daily WAL-safe online backup via SQLite VACUUM INTO (includes committed WAL pages cleanly without CGO)
	dayPrefix := "cc-switch.db.bak-colabtools-" + time.Now().Format("20060102")
	entries, _ := os.ReadDir(backupDir)
	hasDaily := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), dayPrefix) {
			hasDaily = true
			break
		}
	}
	if !hasDaily {
		bakPath := filepath.Join(backupDir, fmt.Sprintf("cc-switch.db.bak-colabtools-%s-%s",
			time.Now().Format("20060102-150405"), uuid.New().String()[:6]))
		if _, err := db.Exec("VACUUM INTO ?", bakPath); err != nil {
			_ = os.Remove(bakPath)
			return "", fmt.Errorf("%w: %v", ErrBackupFailed, err)
		}
		_ = os.Chmod(bakPath, 0o600)
	}

	managedEnv := BuildCCSwitchManagedEnv(baseURL, apiKey, modelAlias, contextLimit)
	if gpuLabel == "" {
		gpuLabel = "GPU"
	}
	effCtx := contextLimit
	if effCtx <= 0 {
		effCtx = 65536
	}
	notes := fmt.Sprintf("Colab Tools [%s] · %s · %s (%dK) · 自动同步", accountLabel, modelAlias, gpuLabel, effCtx/1024)
	managedMeta := `{"x_colab_tools_managed":true}`

	if _, err := db.Exec("BEGIN IMMEDIATE"); err != nil {
		return "", fmt.Errorf("%w: %v", ErrIO, err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = db.Exec("ROLLBACK")
		}
	}()

	var isCurrent int
	var rawCfg, category, existingNotes, existingMeta string
	rowErr := db.QueryRow(
		"SELECT is_current, settings_config, COALESCE(category, ''), COALESCE(notes, ''), COALESCE(meta, '') FROM providers WHERE id=? AND app_type='claude'",
		providerID,
	).Scan(&isCurrent, &rawCfg, &category, &existingNotes, &existingMeta)

	// CC Switch reads the per-device selection before falling back to is_current.
	device, err := readClientSettings(filepath.Join(filepath.Dir(dbPath), "settings.json"))
	if err != nil {
		return "", err
	}
	selected, _ := device.root["currentProviderClaude"].(string)
	shouldMirrorLiveClaude := activate
	previousURL := ""
	msg := "已写入 CC Switch 渠道"
	if rowErr == nil {
		isManaged := isManagedCCSwitchRow(providerID, category, existingNotes, existingMeta)
		if !isManaged {
			return "", ErrActiveProviderLock
		}
		rootObj := map[string]any{}
		if json.Unmarshal([]byte(rawCfg), &rootObj) != nil || rootObj == nil {
			return "", ErrMalformedConfig
		}
		envObj := ensureMap(rootObj, "env")
		previousURL, _ = envObj["ANTHROPIC_BASE_URL"].(string)
		applyClaudeEnv(envObj, managedEnv)
		rootObj["env"] = envObj
		mergedBytes, _ := json.Marshal(rootObj)

		metaToSave := existingMeta
		if strings.TrimSpace(metaToSave) == "" || strings.TrimSpace(metaToSave) == "{}" {
			metaToSave = managedMeta
		}
		targetCurrent := isCurrent
		if activate {
			if _, err := db.Exec("UPDATE providers SET is_current=0 WHERE app_type='claude' AND id<>?", providerID); err != nil {
				return "", fmt.Errorf("%w: %v", ErrIO, err)
			}
			targetCurrent = 1
		}
		shouldMirrorLiveClaude = activate || selected == providerID || (selected == "" && targetCurrent != 0)

		res, err := db.Exec(
			"UPDATE providers SET name=?, settings_config=?, notes=?, meta=?, is_current=? WHERE id=? AND app_type='claude'",
			providerName, string(mergedBytes), notes, metaToSave, targetCurrent, providerID,
		)
		if err != nil {
			return "", fmt.Errorf("%w: %v", ErrIO, err)
		}
		if affected, _ := res.RowsAffected(); affected != 1 {
			return "", ErrActiveProviderLock
		}
		if activate {
			msg = "已直连并激活 CC Switch 渠道，可直接打开 Claude Code 使用"
		} else if shouldMirrorLiveClaude {
			msg = "已热更新当前激活的 CC Switch 渠道参数"
		} else {
			msg = "已更新 CC Switch 待机渠道（不影响当前官方订阅）"
		}
	} else if !errors.Is(rowErr, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: %v", ErrIO, rowErr)
	} else {
		targetCurrent := 0
		if activate {
			if _, err := db.Exec("UPDATE providers SET is_current=0 WHERE app_type='claude'"); err != nil {
				return "", fmt.Errorf("%w: %v", ErrIO, err)
			}
			targetCurrent = 1
		}
		newBytes, _ := json.Marshal(map[string]any{"env": managedEnv})
		var maxSort int
		_ = db.QueryRow("SELECT COALESCE(MAX(sort_index), 0) FROM providers WHERE app_type='claude'").Scan(&maxSort)
		if _, err := db.Exec(`
			INSERT INTO providers (
				id, app_type, name, settings_config, website_url, category,
				created_at, sort_index, notes, icon, icon_color, meta,
				is_current, in_failover_queue, cost_multiplier, provider_type
			) VALUES (?, 'claude', ?, ?, 'https://colab.research.google.com', 'custom', ?, ?, ?, 'google', '#F59E0B', ?, ?, 0, '0.0', NULL)
		`, providerID, providerName, string(newBytes), time.Now().UnixMilli(), maxSort+1, notes, managedMeta, targetCurrent); err != nil {
			return "", fmt.Errorf("%w: %v", ErrIO, err)
		}
		if activate {
			msg = "已新增并激活 CC Switch 渠道，可直接打开 Claude Code 使用"
		} else {
			msg = "已新增 CC Switch 待机渠道（官方订阅保持激活）"
		}
	}
	if shouldMirrorLiveClaude {
		if claudeSettingsPath == "" {
			claudeSettingsPath = DefaultClaudeSettingsPath()
			if dir, ok := device.root["claudeConfigDir"].(string); ok && dir != "" {
				if strings.HasPrefix(dir, "~/") {
					dir = filepath.Join(userHome(), dir[2:])
				}
				if !filepath.IsAbs(dir) {
					return "", ErrUnsafeFilePath
				}
				claudeSettingsPath = filepath.Join(dir, "settings.json")
			}
		}
		live, err := readClientSettings(claudeSettingsPath)
		if err != nil {
			return "", err
		}
		env, ok := live.root["env"].(map[string]any)
		if !ok && live.root["env"] != nil {
			return "", ErrMalformedConfig
		}
		currentURL, _ := env["ANTHROPIC_BASE_URL"].(string)
		proxied := env["ANTHROPIC_AUTH_TOKEN"] == "PROXY_MANAGED" || env["ANTHROPIC_API_KEY"] == "PROXY_MANAGED"
		if proxied && activate {
			return "", ErrCCSwitchProxy
		}
		// Never take over a live file that has independently switched to another channel.
		if activate || (!proxied && previousURL != "" && currentURL == previousURL) {
			env = ensureMap(live.root, "env")
			applyClaudeEnv(env, managedEnv)
			live.root["env"] = env
			if err := live.save("claude-settings", backupDir); err != nil {
				return "", err
			}
			defer func() {
				if !committed {
					live.restore()
				}
			}()
			if activate && selected != providerID {
				device.root["currentProviderClaude"] = providerID
				if err := device.save("cc-switch-settings", backupDir); err != nil {
					return "", err
				}
				defer func() {
					if !committed {
						device.restore()
					}
				}()
			}
		} else {
			msg = "已同步到 CC Switch，保留当前连接"
		}
	}
	if _, err := db.Exec("COMMIT"); err != nil {
		return "", fmt.Errorf("%w: %v", ErrIO, err)
	}
	committed = true

	return msg, nil
}

func applyClaudeEnv(env map[string]any, managed map[string]string) {
	for _, key := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_CUSTOM_HEADERS", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
		delete(env, key)
	}
	for k, v := range managed {
		env[k] = v
	}
}

type clientSettings struct {
	resolvedTarget
	raw  []byte
	root map[string]any
}

func readClientSettings(path string) (*clientSettings, error) {
	target, err := resolveSafeWritableTarget(path)
	if err != nil {
		return nil, err
	}
	cfg := &clientSettings{resolvedTarget: target, root: map[string]any{}}
	if target.Exists {
		cfg.raw, err = os.ReadFile(target.ResolvedPath)
		if err != nil {
			return nil, err
		}
		if json.Unmarshal(cfg.raw, &cfg.root) != nil || cfg.root == nil {
			return nil, ErrMalformedConfig
		}
	}
	return cfg, nil
}

func (c *clientSettings) save(prefix, backupDir string) error {
	if c.Exists {
		if err := createPrivateBackup(c.raw, prefix, "json", backupDir); err != nil {
			return err
		}
	} else if err := os.MkdirAll(filepath.Dir(c.ResolvedPath), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c.root, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicallyPreservingMode(append(data, '\n'), c.ResolvedPath, 0o600)
}

func (c *clientSettings) restore() {
	if c.Exists {
		_ = writeAtomicallyPreservingMode(c.raw, c.ResolvedPath, c.FileMode)
	} else {
		_ = os.Remove(c.ResolvedPath)
	}
}

func openCCSwitchDB(path string) (*sql.DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uriPath := filepath.ToSlash(absolute)
	if runtime.GOOS == "windows" && !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	uri := url.URL{Scheme: "file", Path: uriPath}
	query := url.Values{"mode": {"rw"}, "_pragma": {"busy_timeout(5000)"}}
	uri.RawQuery = query.Encode()
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func verifyCCSwitchSchema(db *sql.DB) error {
	rows, err := db.Query("PRAGMA table_info(providers)")
	if err != nil {
		return fmt.Errorf("%w: 无法读取 CC Switch 表结构：%v", ErrMalformedConfig, err)
	}
	defer rows.Close()

	cols := map[string]bool{}
	for rows.Next() {
		var name string
		var ignored any
		if err := rows.Scan(&ignored, &name, &ignored, &ignored, &ignored, &ignored); err != nil {
			return fmt.Errorf("%w: 解析 CC Switch 表结构失败：%v", ErrMalformedConfig, err)
		}
		cols[strings.ToLower(strings.TrimSpace(name))] = true
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("%w: 校验 CC Switch 表结构失败：%v", ErrMalformedConfig, err)
	}
	required := []string{
		"id", "app_type", "name", "settings_config", "website_url", "category",
		"created_at", "sort_index", "notes", "icon", "icon_color", "meta",
		"is_current", "in_failover_queue", "cost_multiplier", "provider_type",
	}
	var missing []string
	for _, col := range required {
		if !cols[col] {
			missing = append(missing, col)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: CC Switch 数据库结构已变更（缺少列 %s），已中止写入以保护配置", ErrMalformedConfig, strings.Join(missing, ", "))
	}
	return nil
}

// ExportEnvSnippet builds safe-by-default shell export templates (never leaks raw secret unless includeRawSecret=true).
func ExportEnvSnippet(kind CopyProtocolKind, baseURL, modelAlias, apiKey, envKey string, includeRawSecret bool) string {
	safeEnv := sanitizeEnvKey(envKey)
	useSecret := includeRawSecret && strings.TrimSpace(apiKey) != ""
	if runtime.GOOS == "windows" {
		quote := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'" }
		secret := "<your-colab-api-key>"
		if useSecret {
			secret = apiKey
		}
		if kind == ProtocolOpenAI {
			return fmt.Sprintf("$env:%s = %s\n$env:OPENAI_BASE_URL = %s\n$env:OPENAI_API_KEY = $env:%s", safeEnv, quote(secret), quote(OpenAIBaseURL(baseURL)), safeEnv)
		}
		return fmt.Sprintf("$env:%s = %s\n$env:ANTHROPIC_BASE_URL = %s\n$env:ANTHROPIC_AUTH_TOKEN = $env:%s\n$env:ANTHROPIC_MODEL = %s", safeEnv, quote(secret), quote(trimBaseURL(baseURL)), safeEnv, quote(modelAlias))
	}
	if kind == ProtocolOpenAI {
		keyLine := fmt.Sprintf("export %s='<your-colab-api-key>'", safeEnv)
		if useSecret {
			keyLine = fmt.Sprintf("export %s=%s", safeEnv, runner.ShellEscapePOSIX(apiKey))
		}
		return fmt.Sprintf("%s\nexport OPENAI_BASE_URL=%s\nexport OPENAI_API_KEY=\"$%s\"\n# Model: %s",
			keyLine, runner.ShellEscapePOSIX(OpenAIBaseURL(baseURL)), safeEnv, modelAlias)
	}
	tokLine := fmt.Sprintf(`export ANTHROPIC_AUTH_TOKEN="${%s:-your-colab-api-key}"`, safeEnv)
	if useSecret {
		tokLine = fmt.Sprintf("export ANTHROPIC_AUTH_TOKEN=%s", runner.ShellEscapePOSIX(apiKey))
	}
	return fmt.Sprintf("export ANTHROPIC_BASE_URL=%s\n%s\nexport ANTHROPIC_MODEL=%s",
		runner.ShellEscapePOSIX(trimBaseURL(baseURL)), tokLine, runner.ShellEscapePOSIX(modelAlias))
}

func ExportJSONSnippet(kind CopyProtocolKind, baseURL, modelAlias, apiKey, envKey string, includeRawSecret bool) string {
	keyVal := fmt.Sprintf("${%s}", sanitizeEnvKey(envKey))
	if includeRawSecret && strings.TrimSpace(apiKey) != "" {
		keyVal = apiKey
	}
	obj := map[string]any{"name": "Colab Tools", "model": modelAlias}
	if kind == ProtocolOpenAI {
		obj["type"], obj["baseURL"], obj["apiKey"] = "openai-compatible", OpenAIBaseURL(baseURL), keyVal
	} else {
		obj["type"], obj["baseURL"], obj["authToken"] = "anthropic", trimBaseURL(baseURL), keyVal
	}
	b, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(b)
}

func isManagedOpenCodeEntry(m map[string]any) bool {
	if flag, ok := m["x_colab_tools_managed"].(bool); ok && flag {
		return true
	}
	npm, _ := m["npm"].(string)
	opts, _ := m["options"].(map[string]any)
	if npm != "@ai-sdk/openai-compatible" || opts == nil {
		return false
	}
	key, _ := opts["apiKey"].(string)
	return strings.HasPrefix(key, "{env:COLAB_TOOLS_API_KEY") && strings.HasSuffix(key, "}")
}

func isTOMLModelProviderHeader(line, tableKey string) bool {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "[") {
		return false
	}
	if idx := strings.Index(trimmed, "#"); idx >= 0 {
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	return trimmed == fmt.Sprintf("[model_providers.%s]", tableKey) ||
		trimmed == fmt.Sprintf(`[model_providers."%s"]`, tableKey) ||
		trimmed == fmt.Sprintf(`[model_providers.'%s']`, tableKey)
}

func updateMultilineTOML(line string, inTD, inTS *bool) {
	for i := 0; i < len(line); {
		if !*inTD && !*inTS && line[i] == '#' {
			return
		}
		if !*inTS && i+2 < len(line) && line[i:i+3] == `"""` {
			escaped := i > 0 && line[i-1] == '\\'
			if !escaped {
				*inTD = !*inTD
				i += 3
				continue
			}
		}
		if !*inTD && i+2 < len(line) && line[i:i+3] == `'''` {
			*inTS = !*inTS
			i += 3
			continue
		}
		i++
	}
}

func escapeTOMLString(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, `"`, `\"`)
	v = strings.ReplaceAll(v, "\n", " ")
	v = strings.ReplaceAll(v, "\r", " ")
	return v
}

func writeAtomicallyPreservingMode(data []byte, dst string, mode os.FileMode) error {
	if mode == 0 {
		mode = 0o600
	}
	dir := filepath.Dir(dst)
	tmp := filepath.Join(dir, fmt.Sprintf(".%s.colabtools.%s.tmp", filepath.Base(dst), uuid.New().String()[:8]))
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return fmt.Errorf("%w: %v", ErrIO, err)
	}
	_ = os.Chmod(tmp, mode)
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("%w: %v", ErrIO, err)
	}
	return nil
}

func createPrivateBackup(raw []byte, prefix, ext, backupDir string) error {
	if err := ensurePrivateBackupDir(backupDir); err != nil {
		return err
	}
	nonce := strings.ToLower(uuid.New().String()[:8])
	dst := filepath.Join(backupDir, fmt.Sprintf("%s-%s-%s.%s.bak", prefix, time.Now().Format("20060102-150405.000"), nonce, ext))
	f, err := openExclusiveNoFollow(dst)
	if err != nil {
		return fmt.Errorf("%w: 无法创建私有备份：%v", ErrUnsafeFilePath, err)
	}
	_, wErr := f.Write(raw)
	cErr := f.Close()
	if wErr != nil || cErr != nil {
		_ = os.Remove(dst)
		return fmt.Errorf("%w: 写入备份失败", ErrIO)
	}
	_ = os.Chmod(dst, 0o600)

	// Retain latest 10 backups per prefix
	entries, err := os.ReadDir(backupDir)
	if err == nil {
		var matches []string
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, prefix+"-") && strings.HasSuffix(name, "."+ext+".bak") {
				matches = append(matches, name)
			}
		}
		sort.Strings(matches)
		if len(matches) > 10 {
			for _, old := range matches[:len(matches)-10] {
				_ = os.Remove(filepath.Join(backupDir, old))
			}
		}
	}
	return nil
}
