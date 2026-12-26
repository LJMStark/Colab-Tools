package core

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// SubscriptionTier enumerates official Google AI / Colab subscription tiers.
type SubscriptionTier string

const (
	TierAIUltra      SubscriptionTier = "ai_ultra"
	TierColabProPlus SubscriptionTier = "colab_pro_plus"
	TierAIPro        SubscriptionTier = "ai_pro"
	TierColabPro     SubscriptionTier = "colab_pro"
	TierPayAsYouGo   SubscriptionTier = "pay_as_you_go"
	TierFree         SubscriptionTier = "free"
)

var AllSubscriptionTiers = []SubscriptionTier{
	TierAIUltra,
	TierColabProPlus,
	TierAIPro,
	TierColabPro,
	TierPayAsYouGo,
	TierFree,
}

func lookupLabel[T comparable](m map[T]string, k T, fallback string) string {
	if v, ok := m[k]; ok {
		return v
	}
	return fallback
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func bool01(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func isValidPort(p int) bool { return p >= 1024 && p <= 65535 }

func shortUUIDPrefix(id string) string {
	s := strings.ToLower(strings.ReplaceAll(id, "-", ""))
	if len(s) > 6 {
		return s[:6]
	}
	return s
}

func backupRawFile(path, tag string, raw []byte) string {
	backupPath := fmt.Sprintf("%s.%s.%d", path, tag, time.Now().Unix())
	_ = os.WriteFile(backupPath, raw, 0o600)
	return backupPath
}

func writeJSONAtomic(path, tmpPattern string, v any, syncFile bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, tmpPattern)
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if syncFile {
		if err := tmp.Sync(); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

type tierMetaEntry struct {
	display    string
	badge      string
	queueable  []AcceleratorOption
	defaultAcc AcceleratorOption
}

var (
	tierQueuePro     = []AcceleratorOption{AccA100High, AccA100Std, AccL4, AccT4, AccTPUV5e1}
	tierQueueDefault = []AcceleratorOption{AccA100High, AccA100Std, AccL4, AccT4}
	tierMeta         = map[SubscriptionTier]tierMetaEntry{
		TierAIUltra:      {"Google AI Ultra", "AI Ultra", canonicalEligibleOrder, AccAutoBest},
		TierColabProPlus: {"Colab Pro+", "Pro+", canonicalEligibleOrder, AccAutoBest},
		TierAIPro:        {"Google AI Pro", "AI Pro", tierQueuePro, AccAutoPro},
		TierColabPro:     {"Colab Pro", "Pro", tierQueuePro, AccAutoPro},
		TierPayAsYouGo:   {"Pay As You Go", "PAYG", tierQueuePro, AccAutoPro},
		TierFree:         {"Free 免费版", "Free", []AcceleratorOption{AccT4}, AccT4},
	}
	defaultTierMeta = tierMetaEntry{"Colab Pro", "Pro", tierQueueDefault, AccAutoPro}
)

func (t SubscriptionTier) meta() tierMetaEntry {
	if m, ok := tierMeta[t]; ok {
		return m
	}
	return defaultTierMeta
}

func (t SubscriptionTier) DisplayName() string { return t.meta().display }
func (t SubscriptionTier) ShortBadge() string  { return t.meta().badge }

func (t SubscriptionTier) MaxSessionHours() int {
	if t == TierFree {
		return 12
	}
	return 24
}

func (t SubscriptionTier) SupportsHighMem() bool { return t != TierFree }
func (t SubscriptionTier) QueueableAccelerators() []AcceleratorOption {
	return slices.Clone(t.meta().queueable)
}
func (t SubscriptionTier) DefaultAccelerator() AcceleratorOption { return t.meta().defaultAcc }

func SuggestedTier(balance float64) SubscriptionTier {
	if balance > 700 {
		return TierAIUltra
	}
	if balance > 150 {
		return TierColabProPlus
	}
	if balance > 0.01 {
		return TierColabPro
	}
	return TierFree
}

// AcceleratorOption represents official `colab new` hardware targets.
type AcceleratorOption string

const (
	AccAutoBest AcceleratorOption = "AUTO_BEST"
	AccAutoPro  AcceleratorOption = "AUTO_PRO"
	AccG4       AcceleratorOption = "G4"
	AccH100     AcceleratorOption = "H100"
	AccA100High AcceleratorOption = "A100_HIGH"
	AccA100Std  AcceleratorOption = "A100_STD"
	AccA100     AcceleratorOption = "A100" // 历史单一 A100 兼容别名，Sanitize 时按规则迁移展开
	AccL4       AcceleratorOption = "L4"
	AccT4       AcceleratorOption = "T4"
	AccTPUV6e1  AcceleratorOption = "V6E1"
	AccTPUV5e1  AcceleratorOption = "V5E1"
	AccCPU      AcceleratorOption = "CPU"
)

var canonicalEligibleOrder = []AcceleratorOption{
	AccG4, AccH100, AccA100High, AccA100Std, AccL4, AccT4, AccTPUV6e1, AccTPUV5e1,
}

type ProbeHighMemMode int

const (
	ProbeHighMemAuto    ProbeHighMemMode = iota // 沿用账号 HighMem 开关，503 允许回退标准内存
	ProbeHighMemStrict                          // 严格锁定 --high-mem，503 缺货不回退标准池
	ProbeHighMemDisable                         // 固定申请标准池，不携带 --high-mem
)

type ProbeTarget struct {
	Flag        string // "--gpu", "--tpu", or "" for CPU
	Value       string
	Display     string
	HighMemMode ProbeHighMemMode
	Option      AcceleratorOption
}

type acceleratorSpec struct {
	chip   string
	sub    string
	role   string
	probe  ProbeTarget
	expand []AcceleratorOption
}

var (
	eligibleAliasMap = map[string][]AcceleratorOption{
		"G4": {AccG4}, "H100": {AccH100}, "A100": {AccA100High, AccA100Std},
		"A100HIGH": {AccA100High}, "A100STD": {AccA100Std}, "L4": {AccL4},
		"T4": {AccT4}, "V6E1": {AccTPUV6e1}, "V5E1": {AccTPUV5e1},
	}
	acceleratorSpecs = map[AcceleratorOption]acceleratorSpec{
		AccAutoBest: {"自动高配", "高配优先自动尝试", "", ProbeTarget{}, []AcceleratorOption{AccG4, AccH100, AccA100High, AccA100Std, AccL4}},
		AccAutoPro:  {"自动优选", "常用卡自动优选", "", ProbeTarget{}, []AcceleratorOption{AccA100High, AccA100Std, AccL4, AccT4}},
		AccG4:       {"G4", "96GB 显存 · 约 7 CU/h", "大显存主力", ProbeTarget{Flag: "--gpu", Value: "G4", Display: "G4", Option: AccG4}, nil},
		AccH100:     {"H100", "80GB HBM3 · 约 18 CU/h", "极速旗舰", ProbeTarget{Flag: "--gpu", Value: "H100", Display: "H100", Option: AccH100}, nil},
		AccA100High: {"A100 高配", "请求高系统内存 (High-RAM) · 显存随机 40/80GB · 约 12 CU/h", "高系统内存", ProbeTarget{Flag: "--gpu", Value: "A100", Display: "A100 高配", HighMemMode: ProbeHighMemStrict, Option: AccA100High}, nil},
		AccA100Std:  {"A100 标准", "请求标准系统内存 · 显存随机 40/80GB · 约 12 CU/h", "标准内存", ProbeTarget{Flag: "--gpu", Value: "A100", Display: "A100 标准", HighMemMode: ProbeHighMemDisable, Option: AccA100Std}, nil},
		AccA100:     {"A100", "40/80GB · 约 12 CU/h", "训练/视频", ProbeTarget{Flag: "--gpu", Value: "A100", Display: "A100", Option: AccA100High}, nil},
		AccL4:       {"L4", "24GB 显存 · 约 2.3 CU/h", "性价比保底", ProbeTarget{Flag: "--gpu", Value: "L4", Display: "L4", HighMemMode: ProbeHighMemDisable, Option: AccL4}, nil},
		AccT4:       {"T4", "16GB 显存 · 约 1.3 CU/h", "轻量入门", ProbeTarget{Flag: "--gpu", Value: "T4", Display: "T4", Option: AccT4}, nil},
		AccTPUV6e1:  {"v6e-1", "TPU v6e · 约 6 CU/h", "JAX/新TPU", ProbeTarget{Flag: "--tpu", Value: "v6e1", Display: "TPU v6e-1", HighMemMode: ProbeHighMemDisable, Option: AccTPUV6e1}, nil},
		AccTPUV5e1:  {"v5e-1", "TPU v5e · 约 3 CU/h", "TPU 推理", ProbeTarget{Flag: "--tpu", Value: "v5e1", Display: "TPU v5e-1", HighMemMode: ProbeHighMemDisable, Option: AccTPUV5e1}, nil},
		AccCPU:      {"CPU", "标准 CPU 环境", "", ProbeTarget{Display: "CPU", Option: AccCPU}, nil},
	}
)

// NormalizeEligibleAccelerators parses raw server GPU/TPU codes (from ccu-info eligibleGpus/eligibleTpus)
// into a deduplicated slice ordered from highest-tier GPU to TPU.
func NormalizeEligibleAccelerators(raw []string) []AcceleratorOption {
	present := map[AcceleratorOption]bool{}
	for _, item := range raw {
		u := strings.NewReplacer("-", "", "_", "").Replace(strings.ToUpper(strings.TrimSpace(item)))
		for _, opt := range eligibleAliasMap[u] {
			present[opt] = true
		}
	}
	if len(present) == 0 {
		return nil
	}
	out := make([]AcceleratorOption, 0, len(present))
	for _, opt := range canonicalEligibleOrder {
		if present[opt] {
			out = append(out, opt)
		}
	}
	return out
}

func normalizeAcceleratorSlice(opts []AcceleratorOption) []AcceleratorOption {
	raw := make([]string, len(opts))
	for i, opt := range opts {
		raw[i] = string(opt)
	}
	return NormalizeEligibleAccelerators(raw)
}

func IsValidAccelerator(raw string) bool {
	_, ok := acceleratorSpecs[AcceleratorOption(raw)]
	return ok
}

func (a AcceleratorOption) ShortChipLabel() string {
	if s, ok := acceleratorSpecs[a]; ok {
		return s.chip
	}
	return string(a)
}

func (a AcceleratorOption) SpecSubtitle() string { return acceleratorSpecs[a].sub }
func (a AcceleratorOption) RoleTag() string      { return acceleratorSpecs[a].role }

func (a AcceleratorOption) ProbeTargets() []ProbeTarget {
	spec, ok := acceleratorSpecs[a]
	if !ok {
		return []ProbeTarget{acceleratorSpecs[AccL4].probe}
	}
	if len(spec.expand) > 0 {
		out := make([]ProbeTarget, len(spec.expand))
		for i, opt := range spec.expand {
			out[i] = acceleratorSpecs[opt].probe
		}
		return out
	}
	return []ProbeTarget{spec.probe}
}

type hardwareMatchRule struct {
	tokens    []string
	hourlyCU  float64
	opt       AcceleratorOption
	shortName string
	normKey   string
}

var hardwareMatchRules = []hardwareMatchRule{
	{[]string{"H100"}, 18.0, AccH100, "H100", "H100"},
	{[]string{"G4", "6000"}, 7.0, AccG4, "G4", "G4"},
	{[]string{"A100"}, 12.0, AccA100, "A100", "A100"},
	{[]string{"L4"}, 2.33, AccL4, "L4", "L4"},
	{[]string{"T4"}, 1.3, AccT4, "T4", "T4"},
	{[]string{"V6E"}, 6.0, AccTPUV6e1, "TPU v6e", "v6e-1"},
	{[]string{"V5E"}, 3.0, AccTPUV5e1, "TPU v5e", "v5e-1"},
	{[]string{"CPU"}, 0.1, AccCPU, "CPU", ""},
}

func matchHardwareRule(raw string) (hardwareMatchRule, bool) {
	u := strings.ToUpper(raw)
	for _, r := range hardwareMatchRules {
		if containsAny(u, r.tokens...) {
			return r, true
		}
	}
	return hardwareMatchRule{}, false
}

func EstimatedHourlyCU(rawHardware string) float64 {
	if r, ok := matchHardwareRule(rawHardware); ok {
		return r.hourlyCU
	}
	return 0.1
}

// WorkloadKind represents the 3 active compute workload profiles.
type WorkloadKind string

const (
	WorkloadVideo   WorkloadKind = "video"
	WorkloadLLM     WorkloadKind = "llm"
	WorkloadGeneral WorkloadKind = "general"
)

var AllWorkloadKinds = []WorkloadKind{
	WorkloadVideo,
	WorkloadLLM,
	WorkloadGeneral,
}

func ParseWorkloadKind(raw string) (WorkloadKind, bool) {
	w := WorkloadKind(strings.ToLower(strings.TrimSpace(raw)))
	if slices.Contains(AllWorkloadKinds, w) {
		return w, true
	}
	return WorkloadGeneral, false
}

type workloadSpec struct {
	display     string
	defaultPort int
	webUITitle  string
}

var workloadSpecs = map[WorkloadKind]workloadSpec{
	WorkloadVideo:   {"视频生成", 8188, "WebUI"},
	WorkloadLLM:     {"LLM 大模型", 18080, "网页"},
	WorkloadGeneral: {"训练 / 通用", 8888, "网页"},
}

func (w WorkloadKind) spec() workloadSpec {
	if s, ok := workloadSpecs[w]; ok {
		return s
	}
	return workloadSpecs[WorkloadGeneral]
}

func (w WorkloadKind) DisplayName() string      { return w.spec().display }
func (w WorkloadKind) DefaultRemotePort() int   { return w.spec().defaultPort }
func (w WorkloadKind) WebUIButtonTitle() string { return w.spec().webUITitle }

type AccountAuthMode string

const (
	AuthSystemDefaultOAuth2 AccountAuthMode = "system_oauth2"
	AuthIsolatedVaultADC    AccountAuthMode = "isolated_keychain_adc"
)

type StatusBarDisplayMode string

const (
	StatusBarIconOnly StatusBarDisplayMode = "icon_only"
	StatusBarCompact  StatusBarDisplayMode = "compact"
	StatusBarDetailed StatusBarDisplayMode = "detailed"
)

type AccountColorTag string

const (
	ColorAmber   AccountColorTag = "#F59E0B"
	ColorEmerald AccountColorTag = "#10B981"
	ColorSky     AccountColorTag = "#3B82F6"
	ColorViolet  AccountColorTag = "#8B5CF6"
	ColorCoral   AccountColorTag = "#EF4444"
	ColorCyan    AccountColorTag = "#06B6D4"
)

// DeployRecipe defines one-click built-in deployment presets shipped inside Colab Tools.
type DeployRecipe string

const (
	RecipeNone           DeployRecipe = "none"
	RecipeH3Video        DeployRecipe = "h3_video"
	RecipeComfyUIGeneral DeployRecipe = "comfyui_general"
	RecipeLLMProxy       DeployRecipe = "llm_proxy"
)

var (
	deployRecipeLabels = map[DeployRecipe]string{RecipeH3Video: "H3 视频模型", RecipeComfyUIGeneral: "通用 ComfyUI", RecipeLLMProxy: "大模型代理"}
	h3VariantLabels    = map[H3Variant]string{H3VariantOriginal: "H3 原版 (31B)", H3VariantFlashGGUF: "H3 Flash 轻量 GGUF", H3VariantCustom: "自定义 / 仅用 Drive"}
	gpuStrategyLabels  = map[GPUStrategyMode]string{GPUStrategyEcoSaver: "省点模式", GPUStrategyCustom: "高级自定义"}
)

func (r DeployRecipe) DisplayName() string {
	return lookupLabel(deployRecipeLabels, r, "只开机不装东西")
}
func (r DeployRecipe) IsVideoComfy() bool { return r == RecipeH3Video || r == RecipeComfyUIGeneral }

// H3Variant selects which MiniMax H3 / HyperFlow H3 diffusion weights to deploy on top of the shared 21.5GB base.
type H3Variant string

const (
	H3VariantFlash     H3Variant = "flash"      // HyperFlow H3 Flash 13.7B INT8 fast
	H3VariantOriginal  H3Variant = "original"   // Official MiniMax H3 31B
	H3VariantFlashGGUF H3Variant = "flash_gguf" // HyperFlow H3 Flash GGUF (24GB L4 friendly)
	H3VariantCustom    H3Variant = "custom"     // Custom HuggingFace repo/files or Drive-only
)

func (v H3Variant) DisplayName() string { return lookupLabel(h3VariantLabels, v, "H3 Flash 极速版") }

var (
	hfRepoRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$`)
	hfFileRegex = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
)

func IsValidHFRepo(repo string) bool {
	r := strings.TrimSpace(repo)
	return r != "" && len(r) <= 160 && hfRepoRegex.MatchString(r) && !strings.Contains(r, "..")
}

func SanitizeCustomHFFiles(raw string) string {
	var clean []string
	for _, part := range strings.Split(raw, ",") {
		f := strings.TrimSpace(part)
		if f == "" || len(f) > 220 || strings.HasPrefix(f, "/") || strings.Contains(f, "..") || !hfFileRegex.MatchString(f) {
			continue
		}
		clean = append(clean, f)
	}
	return strings.Join(clean, ",")
}

func SanitizeDriveSubpath(raw, fallback string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return fallback
	}
	if strings.Contains(p, "..") || strings.ContainsAny(p, "\r\n\t;`$|&><\"'") {
		return fallback
	}
	if !strings.HasPrefix(p, "/content/drive/MyDrive") {
		p = "/content/drive/MyDrive/" + strings.TrimLeft(p, "/")
	}
	return strings.TrimRight(p, "/")
}

// BuildDeployEnv constructs validated, injection-safe environment variables for the unified ComfyUI deploy script.
func BuildDeployEnv(acc AccountProfile) (map[string]string, error) {
	acc.Sanitize()
	recipe := "general"
	if acc.DeployRecipe == RecipeH3Video {
		recipe = "h3"
	}
	cloudIdleStop := 0
	if acc.AutoShutdownEnabled {
		cloudIdleStop = max(acc.IdleTimeoutMinutes+15, 30)
	}
	env := map[string]string{
		"COMFY_RECIPE":                  recipe,
		"SERVICE_PORT":                  fmt.Sprintf("%d", acc.RemoteServicePort),
		"WORKLOAD_KIND":                 string(acc.WorkloadKind),
		"USE_GOOGLE_DRIVE":              bool01(acc.UseGoogleDrive),
		"DRIVE_MODELS_DIR":              acc.DriveModelsDir,
		"DRIVE_OUTPUT_DIR":              acc.DriveOutputDir,
		"DRIVE_WHEELS_DIR":              "/content/drive/MyDrive/ColabTools/wheels",
		"CACHE_BASE_TO_DRIVE":           bool01(acc.UseGoogleDrive),
		"BACKUP_WORKFLOW_INPUTS":        bool01(acc.BackupWorkflowInputs && acc.DeployRecipe.IsVideoComfy() && !acc.EnableLLMModule),
		"RESTORE_CUSTOM_NODES_SNAPSHOT": bool01(acc.RestoreCustomNodesSnapshot),
		"IDLE_AUTO_STOP_MINUTES":        fmt.Sprintf("%d", cloudIdleStop),
	}
	if acc.DeployRecipe == RecipeH3Video {
		env["H3_VARIANT"] = string(acc.H3Variant)
		env["H3_GGUF_QUANT"] = acc.H3GGUFQuant
		driveOnly := acc.H3Variant == H3VariantCustom && acc.H3DriveOnly
		env["H3_DRIVE_ONLY"] = bool01(driveOnly)
		env["H3_ENABLE_SOL_ATTN"] = "1"
		if acc.H3Variant == H3VariantCustom && !driveOnly {
			repo := strings.TrimSpace(acc.H3CustomHFRepo)
			files := SanitizeCustomHFFiles(acc.H3CustomHFFiles)
			if !IsValidHFRepo(repo) || files == "" {
				return nil, fmt.Errorf("自定义模式请填合法的 HuggingFace 仓库（如 owner/repo）和文件名，或勾选「只用我 Drive 里的现成模型」")
			}
			env["H3_CUSTOM_HF_REPO"] = repo
			env["H3_CUSTOM_HF_FILES"] = files
		}
	}
	return env, nil
}

const (
	LLMPresetQwen4Uncensored = "qwen4-35b-uncensored"
	LLMPresetDefault14B      = "qwen2.5-14b"
	LLMPresetCoder14B        = "qwen2.5-coder-14b"
	LLMPresetCoder32B        = "qwen2.5-coder-32b"
	LLMPresetQwen3_32B       = "qwen3-32b"
	LLMPresetCustom          = "custom"
)

type LLMPresetSpec struct {
	ID            string
	Label         string
	Subtitle      string
	HFRepo        string
	ModelAlias    string
	SamplingArgs  string
	UseRepairLoRA bool
}

var AllLLMPresets = []LLMPresetSpec{
	{
		ID:            LLMPresetQwen4Uncensored,
		Label:         "Qwen4 35B 无审查",
		Subtitle:      "按显存自动选模型精度和上下文",
		HFRepo:        "AtomicChat/Qwen4-35B-A3B-Uncensored-GGUF",
		ModelAlias:    "qwen4-35b-uncensored",
		SamplingArgs:  "--temp 0.7 --top-p 0.9 --top-k 20 --min-p 0 --repeat-penalty 1 --reasoning-effort high",
		UseRepairLoRA: true,
	},
	{
		ID:         LLMPresetCoder14B,
		Label:      "Qwen2.5-Coder 14B",
		Subtitle:   "轻量 14B 编程 · 适配 L4 24G 长上下文",
		HFRepo:     "bartowski/Qwen2.5-Coder-14B-Instruct-GGUF",
		ModelAlias: "qwen2.5-coder-14b",
	},
	{
		ID:         LLMPresetCoder32B,
		Label:      "Qwen2.5-Coder 32B",
		Subtitle:   "主力 32B 编程 · 适配 A100 / G4 / H100",
		HFRepo:     "bartowski/Qwen2.5-Coder-32B-Instruct-GGUF",
		ModelAlias: "qwen2.5-coder-32b",
	},
	{
		ID:         LLMPresetQwen3_32B,
		Label:      "Qwen3 32B",
		Subtitle:   "通用推理 32B · 适配 A100 / G4 / H100",
		HFRepo:     "unsloth/Qwen3-32B-GGUF",
		ModelAlias: "qwen3-32b",
	},
	{
		ID:         LLMPresetDefault14B,
		Label:      "Qwen2.5 14B",
		Subtitle:   "通用对话 14B · 省显存",
		HFRepo:     "bartowski/Qwen2.5-14B-Instruct-GGUF",
		ModelAlias: "qwen2.5-14b",
	},
}

func LookupLLMPreset(id string) (LLMPresetSpec, bool) {
	key := strings.TrimSpace(id)
	for _, spec := range AllLLMPresets {
		if spec.ID == key {
			return spec, true
		}
	}
	return LLMPresetSpec{}, false
}

var ggufFileRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*\.gguf$`)

func IsValidGGUFFileName(name string) bool {
	f := strings.TrimSpace(name)
	return f != "" && len(f) <= 220 && !strings.Contains(f, "..") && !strings.Contains(f, "/") && ggufFileRegex.MatchString(f)
}

func SanitizeLLMContextSize(ctx int) int {
	if ctx < 4096 || ctx > 524288 {
		return 0
	}
	return ctx
}

// EffectiveLLMConfig resolves the active HF repo, model alias, optional GGUF file, and context size
// from preset selection and custom overrides.
func EffectiveLLMConfig(preset, hfRepo, alias, modelFile string, ctxSize int) (repo, outAlias, file string, ctx int) {
	p := strings.TrimSpace(preset)
	if spec, ok := LookupLLMPreset(p); ok {
		repo, outAlias = spec.HFRepo, spec.ModelAlias
	}
	if p == "" || p == LLMPresetCustom || repo == "" {
		if r := strings.TrimSpace(hfRepo); IsValidHFRepo(r) {
			repo = r
		}
	}
	if a := strings.TrimSpace(alias); IsValidModelAlias(a) {
		outAlias = a
	}
	if f := strings.TrimSpace(modelFile); IsValidGGUFFileName(f) {
		file = f
	}
	return repo, outAlias, file, SanitizeLLMContextSize(ctxSize)
}

// BuildLLMDeployEnv constructs validated environment variables for the built-in LLM proxy deploy script.
func BuildLLMDeployEnv(acc AccountProfile) map[string]string {
	acc.Sanitize()
	env := map[string]string{
		"LLAMA_PORT":       fmt.Sprintf("%d", acc.RemoteServicePort),
		"SERVICE_PORT":     fmt.Sprintf("%d", acc.RemoteServicePort),
		"WORKLOAD_KIND":    string(WorkloadLLM),
		"USE_GOOGLE_DRIVE": bool01(acc.UseGoogleDrive),
	}
	presetID := strings.TrimSpace(acc.LLMPreset)
	if presetID == "" && strings.TrimSpace(acc.LLMHFRepo) == "" {
		presetID = LLMPresetDefault14B
	}
	repo, alias, file, ctx := EffectiveLLMConfig(presetID, acc.LLMHFRepo, acc.LLMModelAlias, acc.LLMModelFile, acc.LLMContextSize)
	if repo != "" {
		env["HF_REPO"] = repo
	}
	if alias != "" {
		env["MODEL_ALIAS"] = alias
	}
	if file != "" {
		env["FORCE_MODEL_FILE"] = file
	}
	if ctx > 0 {
		env["FORCE_CTX"] = fmt.Sprintf("%d:q8_0 %d:q4_0", ctx, ctx)
	}
	if spec, ok := LookupLLMPreset(presetID); ok {
		if spec.SamplingArgs != "" {
			env["SAMPLING_ARGS"] = spec.SamplingArgs
		}
		if spec.UseRepairLoRA {
			env["AUTO_REPAIR_LORA"] = "1"
		}
	}
	return env
}

// GPUStrategyMode unifies card picking into 3 beginner-friendly modes so users never juggle dual settings.
type GPUStrategyMode string

const (
	GPUStrategyAutoSmart GPUStrategyMode = "auto_smart" // 智能挑卡（按所选任务自动配最稳顺位，没货自动顺延）
	GPUStrategyEcoSaver  GPUStrategyMode = "eco_saver"  // 省点模式（优先 L4 / T4）
	GPUStrategyCustom    GPUStrategyMode = "custom"     // 高级自定义（自选顺位 + 保底）
)

func (g GPUStrategyMode) DisplayName() string {
	return lookupLabel(gpuStrategyLabels, g, "智能挑卡")
}

func isH3VideoRecipe(acc AccountProfile) bool {
	return !acc.EnableLLMModule && acc.DeployRecipe == RecipeH3Video
}

// IsSmallVRAMHardware reports whether the hardware label refers to a small-VRAM GPU (L4 or T4).
func IsSmallVRAMHardware(hardware string) bool {
	return containsAny(strings.ToUpper(hardware), "L4", "T4")
}

// GPUOverrideRule maps one or more target accelerators to an alternate deployment preset
// without altering the account's default next-boot preset.
type GPUOverrideRule struct {
	ID                string              `json:"id"`
	Accelerators      []AcceleratorOption `json:"accelerators"`
	DeployRecipe      DeployRecipe        `json:"deployRecipe"`
	H3Variant         H3Variant           `json:"h3Variant,omitempty"`
	H3GGUFQuant       string              `json:"h3GGUFQuant,omitempty"`
	H3CustomHFRepo    string              `json:"h3CustomHFRepo,omitempty"`
	H3CustomHFFiles   string              `json:"h3CustomHFFiles,omitempty"`
	H3DriveOnly       bool                `json:"h3DriveOnly,omitempty"`
	LLMPreset         string              `json:"llmPreset,omitempty"`
	LLMHFRepo         string              `json:"llmHFRepo,omitempty"`
	LLMModelAlias     string              `json:"llmModelAlias,omitempty"`
	LLMModelFile      string              `json:"llmModelFile,omitempty"`
	LLMContextSize    int                 `json:"llmContextSize,omitempty"`
	DriveScriptPath   string              `json:"driveScriptPath,omitempty"`
	RemoteServicePort int                 `json:"remoteServicePort,omitempty"`
}

func CloneGPUOverrideRules(rules []GPUOverrideRule) []GPUOverrideRule {
	if len(rules) == 0 {
		return nil
	}
	out := make([]GPUOverrideRule, len(rules))
	for i, r := range rules {
		r.Accelerators = slices.Clone(r.Accelerators)
		out[i] = r
	}
	return out
}

func (r GPUOverrideRule) DisplaySummary() string {
	switch r.DeployRecipe {
	case RecipeH3Video:
		if r.H3Variant == "" {
			return H3VariantFlash.DisplayName()
		}
		return r.H3Variant.DisplayName()
	case RecipeLLMProxy:
		_, alias, _, _ := EffectiveLLMConfig(r.LLMPreset, r.LLMHFRepo, r.LLMModelAlias, r.LLMModelFile, r.LLMContextSize)
		if alias != "" {
			return "大模型 · " + alias
		}
		return RecipeLLMProxy.DisplayName()
	case RecipeComfyUIGeneral:
		return RecipeComfyUIGeneral.DisplayName()
	default:
		if strings.TrimSpace(r.DriveScriptPath) != "" {
			return "自定义脚本"
		}
		return "纯开机"
	}
}

// ResolveAllocatedAccelerator maps the actually provisioned GPU and measured VRAM into
// the canonical AcceleratorOption (distinguishing 80GB vs 40GB A100 by measured VRAM >= 70GB).
func ResolveAllocatedAccelerator(rawHardware string, vramTotalMB int, usedStandardRAM bool, requestedOpt AcceleratorOption) AcceleratorOption {
	r, ok := matchHardwareRule(rawHardware)
	if !ok {
		return requestedOpt
	}
	if r.opt != AccA100 {
		return r.opt
	}
	if vramTotalMB >= 70000 {
		return AccA100High
	}
	if vramTotalMB > 0 || usedStandardRAM || requestedOpt == AccA100Std {
		return AccA100Std
	}
	return AccA100High
}

// ResolveProfileForAccelerator returns an AccountProfile copy with any matching GPUOverrideRule applied.
// It never mutates the caller's AccountProfile.
func ResolveProfileForAccelerator(acc AccountProfile, opt AcceleratorOption) (AccountProfile, *GPUOverrideRule) {
	if !acc.EnableGPUOverrides || opt == "" || len(acc.GPUOverrides) == 0 {
		return acc, nil
	}
	for _, rule := range acc.GPUOverrides {
		if !slices.Contains(rule.Accelerators, opt) {
			continue
		}
		eff := acc
		eff.DeployRecipe = rule.DeployRecipe
		switch rule.DeployRecipe {
		case RecipeH3Video:
			eff.WorkloadKind = WorkloadVideo
			eff.EnableLLMModule = false
			if rule.H3Variant != "" {
				eff.H3Variant = rule.H3Variant
			} else {
				eff.H3Variant = H3VariantFlash
			}
			if rule.H3GGUFQuant != "" {
				eff.H3GGUFQuant = rule.H3GGUFQuant
			}
			eff.H3DriveOnly = rule.H3DriveOnly
			if rule.H3Variant == H3VariantCustom {
				eff.H3CustomHFRepo = rule.H3CustomHFRepo
				eff.H3CustomHFFiles = rule.H3CustomHFFiles
			}
			eff.RemoteServicePort = 8188
			eff.LocalSSHTunnelPort = 8188
		case RecipeComfyUIGeneral:
			eff.WorkloadKind = WorkloadVideo
			eff.EnableLLMModule = false
			eff.RemoteServicePort = 8188
			eff.LocalSSHTunnelPort = 8188
		case RecipeLLMProxy:
			eff.WorkloadKind = WorkloadLLM
			eff.EnableLLMModule = true
			eff.LLMPreset = rule.LLMPreset
			eff.LLMHFRepo = rule.LLMHFRepo
			eff.LLMModelAlias = rule.LLMModelAlias
			eff.LLMModelFile = rule.LLMModelFile
			eff.LLMContextSize = rule.LLMContextSize
			eff.DriveScriptPath = strings.TrimSpace(rule.DriveScriptPath)
			eff.RemoteServicePort = 18080
			eff.LocalSSHTunnelPort = 18080
		default:
			eff.WorkloadKind = WorkloadGeneral
			eff.EnableLLMModule = false
			eff.DriveScriptPath = strings.TrimSpace(rule.DriveScriptPath)
			if isValidPort(rule.RemoteServicePort) {
				eff.RemoteServicePort = rule.RemoteServicePort
				eff.LocalSSHTunnelPort = rule.RemoteServicePort
			}
		}
		if isValidPort(rule.RemoteServicePort) {
			eff.RemoteServicePort = rule.RemoteServicePort
		}
		matched := rule
		matched.Accelerators = slices.Clone(rule.Accelerators)
		return eff, &matched
	}
	return acc, nil
}

// IsProfileCompatibleWithAccelerator reports whether the effective deployment preset for opt fits its VRAM class.
func IsProfileCompatibleWithAccelerator(acc AccountProfile, opt AcceleratorOption) bool {
	eff, _ := ResolveProfileForAccelerator(acc, opt)
	if isH3VideoRecipe(eff) && eff.H3Variant == H3VariantOriginal {
		return opt == AccG4 || opt == AccH100 || opt == AccA100High || opt == AccA100
	}
	return true
}

// ShouldCrossModelDowngrade reports whether an H3 31B account with explicit cross-model fallback
// was allocated a small-VRAM card (L4/T4) and should automatically downgrade weights.
func ShouldCrossModelDowngrade(acc AccountProfile, allocatedHardware string) bool {
	if isH3VideoRecipe(acc) && acc.H3Variant == H3VariantOriginal && IsSmallVRAMHardware(allocatedHardware) {
		if acc.AllowCrossModelFallback {
			return true
		}
		opt := ResolveAllocatedAccelerator(allocatedHardware, 0, false, "")
		if eff, matched := ResolveProfileForAccelerator(acc, opt); matched != nil && isH3VideoRecipe(eff) && eff.H3Variant == H3VariantFlashGGUF {
			return true
		}
	}
	return false
}

// EffectiveQueueableAccelerators returns the authoritative hardware pool for this account:
// server-reported eligibleGpus/eligibleTpus when available, falling back to Tier presets otherwise.
func (a AccountProfile) EffectiveQueueableAccelerators() []AcceleratorOption {
	if len(a.EligibleAccelerators) > 0 {
		if norm := normalizeAcceleratorSlice(a.EligibleAccelerators); len(norm) > 0 {
			return norm
		}
	}
	return a.Tier.QueueableAccelerators()
}

// HasHighTierGPU reports whether this account is eligible for G4 or H100 high-tier cards.
func (a AccountProfile) HasHighTierGPU() bool {
	return slices.ContainsFunc(a.EffectiveQueueableAccelerators(), func(o AcceleratorOption) bool { return o == AccG4 || o == AccH100 })
}

// IsFreeOnly reports whether this account is restricted to the free T4-only pool.
func (a AccountProfile) IsFreeOnly() bool {
	if len(a.EligibleAccelerators) > 0 {
		allowed := a.EffectiveQueueableAccelerators()
		return len(allowed) == 1 && allowed[0] == AccT4
	}
	return a.Tier == TierFree
}

func (a AccountProfile) SupportsHighMem() bool {
	return !a.IsFreeOnly()
}

func (a AccountProfile) MaxSessionHours() int {
	if a.IsFreeOnly() {
		return 12
	}
	return 24
}

func (a AccountProfile) EligibleCardsSummary() string {
	allowed := a.EffectiveQueueableAccelerators()
	if len(allowed) == 0 {
		return "待识别"
	}
	parts := make([]string, 0, len(allowed))
	seenA100 := false
	for _, opt := range allowed {
		if opt == AccA100High || opt == AccA100Std || opt == AccA100 {
			if seenA100 {
				continue
			}
			seenA100 = true
			parts = append(parts, "A100")
			continue
		}
		parts = append(parts, opt.ShortChipLabel())
	}
	return strings.Join(parts, " / ")
}

func (a AccountProfile) DisplayTierBadge() string {
	if a.TierUserConfirmed {
		return a.Tier.ShortBadge()
	}
	if len(a.EligibleAccelerators) > 0 {
		if a.HasHighTierGPU() {
			return "高配卡池"
		}
		if a.IsFreeOnly() {
			return "免费卡池"
		}
		return "付费卡池"
	}
	return a.Tier.ShortBadge()
}

func (a AccountProfile) expandedQueueTargets() []AcceleratorOption {
	return expandLegacyA100Targets(a.QueueTargets, a.HighMem, isH3VideoRecipe(a) && a.H3Variant == H3VariantOriginal && !a.AllowCrossModelFallback)
}

// SmartQueueTargets derives the most reliable GPU priority order for an account's real hardware eligibility and task.
func SmartQueueTargets(acc AccountProfile) []AcceleratorOption {
	if acc.IsFreeOnly() {
		return []AcceleratorOption{AccT4}
	}
	appendOverrideCompatible := func(base []AcceleratorOption) []AcceleratorOption {
		if !acc.EnableGPUOverrides {
			return base
		}
		allowed := acc.EffectiveQueueableAccelerators()
		out := slices.Clone(base)
		for _, opt := range canonicalEligibleOrder[:6] {
			if slices.Contains(out, opt) || !slices.Contains(allowed, opt) {
				continue
			}
			if _, matched := ResolveProfileForAccelerator(acc, opt); matched != nil && IsProfileCompatibleWithAccelerator(acc, opt) {
				out = append(out, opt)
			}
		}
		return out
	}
	high := acc.HasHighTierGPU()
	if isH3VideoRecipe(acc) {
		switch acc.H3Variant {
		case H3VariantOriginal:
			if high {
				return appendOverrideCompatible([]AcceleratorOption{AccG4, AccA100High, AccH100})
			}
			return appendOverrideCompatible([]AcceleratorOption{AccA100High})
		case H3VariantFlashGGUF:
			if high {
				return []AcceleratorOption{AccL4, AccG4, AccA100High, AccA100Std}
			}
			return []AcceleratorOption{AccL4, AccA100High, AccA100Std}
		}
	}
	if high {
		return []AcceleratorOption{AccG4, AccA100High, AccA100Std}
	}
	return []AcceleratorOption{AccA100High, AccA100Std, AccL4}
}

func ecoSaverQueueTargets(acc AccountProfile) []AcceleratorOption {
	if acc.IsFreeOnly() {
		return []AcceleratorOption{AccT4}
	}
	if isH3VideoRecipe(acc) {
		switch acc.H3Variant {
		case H3VariantOriginal:
			if acc.HasHighTierGPU() {
				return []AcceleratorOption{AccA100High, AccG4}
			}
			return []AcceleratorOption{AccA100High}
		case H3VariantFlash, H3VariantFlashGGUF:
			return []AcceleratorOption{AccL4}
		}
	}
	return []AcceleratorOption{AccL4, AccT4}
}

// EffectiveQueueTargets is the single source of truth for which cards will be attempted and in what order.
func EffectiveQueueTargets(acc AccountProfile) []AcceleratorOption {
	allowed := acc.EffectiveQueueableAccelerators()
	switch acc.GPUStrategy {
	case GPUStrategyEcoSaver:
		return SanitizedQueueTargetsWithAllowed(ecoSaverQueueTargets(acc), allowed)
	case GPUStrategyCustom:
		return SanitizedQueueTargetsWithAllowed(acc.expandedQueueTargets(), allowed)
	default:
		return SanitizedQueueTargetsWithAllowed(SmartQueueTargets(acc), allowed)
	}
}

// EffectiveFallback returns two-stage fallback settings aligned with GPUStrategy.
func EffectiveFallback(acc AccountProfile) (enabled bool, afterRounds int, target AcceleratorOption) {
	switch acc.GPUStrategy {
	case GPUStrategyEcoSaver:
		return false, 2, AccT4
	case GPUStrategyCustom:
		return acc.QueueFallbackEnabled, acc.QueueFallbackAfterRounds, acc.QueueFallbackTarget
	default:
		if acc.IsFreeOnly() {
			return false, 2, AccT4
		}
		if isH3VideoRecipe(acc) {
			switch acc.H3Variant {
			case H3VariantOriginal:
				eff, matched := ResolveProfileForAccelerator(acc, AccL4)
				return acc.AllowCrossModelFallback || (matched != nil && !(isH3VideoRecipe(eff) && eff.H3Variant == H3VariantOriginal)), 2, AccL4
			case H3VariantFlashGGUF:
				return false, 2, AccL4
			case H3VariantFlash:
				return acc.HasHighTierGPU(), 2, AccL4
			}
		}
		if acc.HasHighTierGPU() {
			return true, 2, AccL4
		}
		return true, 2, AccT4
	}
}

// EffectiveUseHighMem determines whether --high-mem should be requested.
func EffectiveUseHighMem(acc AccountProfile) bool {
	if !acc.SupportsHighMem() {
		return false
	}
	switch acc.GPUStrategy {
	case GPUStrategyEcoSaver:
		return false
	case GPUStrategyCustom:
		return acc.HighMem
	default:
		return true
	}
}

// EffectiveGPUPlanSummary returns a concise plain-Chinese description of the active GPU strategy.
func EffectiveGPUPlanSummary(acc AccountProfile) string {
	targets := EffectiveQueueTargets(acc)
	return fmt.Sprintf("%s（%s）", acc.GPUStrategy.DisplayName(), QueueTargetsSummary(targets))
}

type HardwareConflict struct {
	Title, Message string
	Resolution     HardwareResolution
}

type HardwareResolution int

const (
	CheckQuota HardwareResolution = iota
	ChooseTargetGPU
	ChooseCompatiblePlan
)

func (h *HardwareConflict) Error() string { return h.Title + "。" + h.Message }

// CheckTaskHardwareCompatibility blocks starting a billable GPU when the user's selected task/custom targets
// have no valid intersection with the account's eligible hardware pool.
func CheckTaskHardwareCompatibility(acc AccountProfile) *HardwareConflict {
	allowed := acc.EffectiveQueueableAccelerators()
	if len(allowed) == 0 {
		return &HardwareConflict{
			Title: "当前账号暂无可用显卡", Resolution: CheckQuota,
			Message: "本次未开机，不扣点。请刷新账号状态，或到 Colab 网页核对可用额度。",
		}
	}
	if acc.GPUStrategy == GPUStrategyCustom {
		if !slices.ContainsFunc(acc.expandedQueueTargets(), func(o AcceleratorOption) bool { return slices.Contains(allowed, o) }) {
			return &HardwareConflict{
				Title: "这个账号无法申请所选显卡", Resolution: ChooseTargetGPU,
				Message: fmt.Sprintf("本次未开机，不扣点。\n请在「调整设置」的「自定义顺序」里选择可用显卡（%s）。", acc.EligibleCardsSummary()),
			}
		}
		return nil
	}
	if isH3VideoRecipe(acc) && acc.H3Variant == H3VariantOriginal && !acc.AllowCrossModelFallback {
		if !slices.ContainsFunc(allowed, func(o AcceleratorOption) bool { return IsProfileCompatibleWithAccelerator(acc, o) }) {
			suggestion := "建议选 H3 Flash 或轻量 GGUF。"
			if slices.Contains(allowed, AccT4) && !slices.Contains(allowed, AccL4) && !slices.Contains(allowed, AccA100Std) {
				suggestion = "建议选「轻量 GGUF」。"
			}
			return &HardwareConflict{
				Title: "当前显卡无法运行 H3 原版 (31B)", Resolution: ChooseCompatiblePlan,
				Message: fmt.Sprintf("本次未开机，不扣点。\n可用 %s。%s", acc.EligibleCardsSummary(), suggestion),
			}
		}
	}
	return nil
}

func applySessionField[T comparable](dst *T, val T, complete bool) {
	var zero T
	if complete || val != zero {
		*dst = val
	}
}

// SessionEffectiveProfile returns a profile copy anchored to the live running session's locked mode and service port,
// ensuring telemetry probes, auto-redeploy, workflow flush, and billing labels never drift to next-boot edits.
func SessionEffectiveProfile(acc AccountProfile, rt AccountRuntimeState) AccountProfile {
	if !rt.Phase.IsRunning() || !rt.SessionLocked {
		return acc
	}
	eff := acc
	eff.DeployRecipe = rt.SessionRecipe
	eff.H3Variant = rt.SessionH3Variant
	eff.WorkloadKind = rt.SessionWorkloadKind
	eff.EnableLLMModule = rt.SessionEnableLLM
	if rt.SessionIdleTimeoutMin >= 5 {
		eff.IdleTimeoutMinutes = rt.SessionIdleTimeoutMin
	}
	complete := rt.SessionProfileComplete
	applySessionField(&eff.H3GGUFQuant, rt.SessionH3GGUFQuant, complete)
	applySessionField(&eff.H3CustomHFRepo, rt.SessionH3CustomHFRepo, complete)
	applySessionField(&eff.H3CustomHFFiles, rt.SessionH3CustomHFFiles, complete)
	applySessionField(&eff.H3DriveOnly, rt.SessionH3DriveOnly, complete)
	applySessionField(&eff.LLMPreset, rt.SessionLLMPreset, complete)
	applySessionField(&eff.LLMHFRepo, rt.SessionLLMHFRepo, complete)
	applySessionField(&eff.LLMModelAlias, rt.SessionLLMModelAlias, complete)
	applySessionField(&eff.LLMModelFile, rt.SessionLLMModelFile, complete)
	if complete || rt.SessionLLMContextSize > 0 {
		eff.LLMContextSize = rt.SessionLLMContextSize
	}
	applySessionField(&eff.DriveScriptPath, rt.SessionDriveScriptPath, complete)
	if isValidPort(rt.SessionRemoteServicePort) {
		eff.RemoteServicePort = rt.SessionRemoteServicePort
	} else if eff.EnableLLMModule || eff.DeployRecipe == RecipeLLMProxy {
		if eff.RemoteServicePort == 8188 || eff.RemoteServicePort <= 0 {
			eff.RemoteServicePort = 18080
		}
	} else if eff.DeployRecipe.IsVideoComfy() {
		if eff.RemoteServicePort == 18080 || eff.RemoteServicePort <= 0 {
			eff.RemoteServicePort = 8188
		}
	}
	return eff
}

// PrelaunchRateEstimate returns a concise estimated hourly CU rate string for an account's priority targets.
func PrelaunchRateEstimate(acc AccountProfile) string {
	targets := EffectiveQueueTargets(acc)
	if acc.IsFreeOnly() {
		if acc.Tier == TierFree && len(acc.EligibleAccelerators) == 0 {
			return "免费池"
		}
		return "免费池/约 1.3 CU/h"
	}
	if len(targets) == 0 {
		return "费率待定"
	}
	var rates []string
	seenRate := map[string]bool{}
	for _, t := range targets {
		if len(rates) >= 2 {
			break
		}
		r := EstimatedHourlyCU(string(t))
		var s string
		if r == math.Trunc(r) {
			s = fmt.Sprintf("%.0f", r)
		} else {
			s = fmt.Sprintf("%.1f", r)
		}
		if seenRate[s] {
			continue
		}
		seenRate[s] = true
		rates = append(rates, s)
	}
	return fmt.Sprintf("约 %s CU/h", strings.Join(rates, "/"))
}

// PrelaunchSummary returns a concise plain-Chinese pre-start overview: priority GPUs, estimated CU/h, and output destination.
func PrelaunchSummary(acc AccountProfile) string {
	targets := EffectiveQueueTargets(acc)
	tgtText := QueueTargetsSummary(targets)
	rateText := PrelaunchRateEstimate(acc)
	dest := "纯开机"
	switch {
	case acc.EnableLLMModule || acc.DeployRecipe == RecipeLLMProxy:
		dest = "大模型代理"
	case acc.DeployRecipe.IsVideoComfy():
		if acc.UseGoogleDrive {
			dest = "成片存 Google Drive"
		} else {
			dest = "成片仅存云电脑（关机清空）"
		}
	}
	return fmt.Sprintf("优先抢 %s · %s · %s", tgtText, rateText, dest)
}

// EffectiveIdleTimeoutMinutes returns the single unified idle shutdown timeout shared by the watchdog loop and UI countdowns.
func EffectiveIdleTimeoutMinutes(acc AccountProfile) int {
	if acc.IdleTimeoutMinutes < 5 {
		return 40
	}
	return acc.IdleTimeoutMinutes
}

// AccountProfile persists a single Google Colab account's preferences.
type AccountProfile struct {
	ID                   string              `json:"id"`
	DisplayName          string              `json:"displayName"`
	Email                string              `json:"email"`
	ColorTag             AccountColorTag     `json:"colorTag"`
	Tier                 SubscriptionTier    `json:"tier"`
	TierUserConfirmed    bool                `json:"tierUserConfirmed,omitempty"`
	EligibleAccelerators []AcceleratorOption `json:"eligibleAccelerators,omitempty"`
	AuthMode             AccountAuthMode     `json:"authMode"`
	SessionName          string              `json:"sessionName"`
	GPUStrategy          GPUStrategyMode     `json:"gpuStrategy,omitempty"`
	PreferredAccelerator AcceleratorOption   `json:"preferredAccelerator"`
	HighMem              bool                `json:"highMem"`
	WorkloadKind         WorkloadKind        `json:"workloadKind"`
	EnableLLMModule      bool                `json:"enableLLMModule"`

	// Built-in Video / H3 One-Click Deployment & Google Drive Sync
	DeployRecipe               DeployRecipe `json:"deployRecipe,omitempty"`
	H3Variant                  H3Variant    `json:"h3Variant,omitempty"`
	H3GGUFQuant                string       `json:"h3GGUFQuant,omitempty"`
	H3CustomHFRepo             string       `json:"h3CustomHFRepo,omitempty"`
	H3CustomHFFiles            string       `json:"h3CustomHFFiles,omitempty"`
	H3DriveOnly                bool         `json:"h3DriveOnly,omitempty"`
	UseGoogleDrive             bool         `json:"useGoogleDrive"`
	BackupWorkflowInputs       bool         `json:"backupWorkflowInputs,omitempty"`
	DriveModelsDir             string       `json:"driveModelsDir,omitempty"`
	DriveOutputDir             string       `json:"driveOutputDir,omitempty"`
	RestoreCustomNodesSnapshot bool         `json:"restoreCustomNodesSnapshot,omitempty"`

	// Built-in LLM Proxy optional overrides (empty uses generic open defaults)
	LLMPreset      string `json:"llmPreset,omitempty"`
	LLMHFRepo      string `json:"llmHFRepo,omitempty"`
	LLMModelAlias  string `json:"llmModelAlias,omitempty"`
	LLMModelFile   string `json:"llmModelFile,omitempty"`
	LLMContextSize int    `json:"llmContextSize,omitempty"`

	// Polite queue & persistent watch
	QueuePersistentMode      bool                `json:"queuePersistentMode,omitempty"`
	QueuePersistentMaxHours  int                 `json:"queuePersistentMaxHours,omitempty"`
	QueueTargets             []AcceleratorOption `json:"queueTargets"`
	QueueFallbackEnabled     bool                `json:"queueFallbackEnabled"`
	QueueFallbackAfterRounds int                 `json:"queueFallbackAfterRounds"`
	QueueFallbackTarget      AcceleratorOption   `json:"queueFallbackTarget"`
	AllowCrossModelFallback  bool                `json:"allowCrossModelFallback,omitempty"` // 历史字段：Sanitize 自动迁移至 GPUOverrides
	EnableGPUOverrides       bool                `json:"enableGPUOverrides,omitempty"`
	GPUOverrides             []GPUOverrideRule   `json:"gpuOverrides,omitempty"`

	// Idle watchdog
	AutoShutdownEnabled bool `json:"autoShutdownEnabled"`
	IdleTimeoutMinutes  int  `json:"idleTimeoutMinutes"`
	WarnBeforeMinutes   int  `json:"warnBeforeMinutes"`

	// Workload script & client sync
	DriveScriptPath    string `json:"driveScriptPath"`
	AutoSyncCCSwitch   bool   `json:"autoSyncCCSwitch"`
	AutoSyncOpenCode   bool   `json:"autoSyncOpenCode"`
	AutoSyncCodex      bool   `json:"autoSyncCodex"`
	CCSwitchProviderID string `json:"ccSwitchProviderId"`
	CCSwitchName       string `json:"ccSwitchProviderName"`
	LocalSSHTunnelPort int    `json:"localSSHTunnelPort"`
	RemoteServicePort  int    `json:"remoteServicePort"`
}

func NewDefaultAccountProfile(name, email string, tier SubscriptionTier, authMode AccountAuthMode) AccountProfile {
	id := uuid.New().String()
	shortID := shortUUIDPrefix(id)
	if name == "" {
		name = "主账号"
	}
	defaultTargets := tier.QueueableAccelerators()
	if len(defaultTargets) > 2 {
		defaultTargets = defaultTargets[:2]
	}
	fallback := DefaultFallbackTarget(defaultTargets, tier)
	return AccountProfile{
		ID:                         id,
		DisplayName:                name,
		Email:                      email,
		ColorTag:                   ColorAmber,
		Tier:                       tier,
		AuthMode:                   authMode,
		SessionName:                fmt.Sprintf("colab-%s", shortID),
		GPUStrategy:                GPUStrategyAutoSmart,
		PreferredAccelerator:       tier.DefaultAccelerator(),
		HighMem:                    tier.SupportsHighMem(),
		WorkloadKind:               WorkloadVideo,
		EnableLLMModule:            false,
		DeployRecipe:               RecipeH3Video,
		H3Variant:                  H3VariantFlash,
		H3GGUFQuant:                "Q4_K_M",
		UseGoogleDrive:             true,
		BackupWorkflowInputs:       false,
		DriveModelsDir:             "",
		DriveOutputDir:             "/content/drive/MyDrive/ColabTools/outputs",
		RestoreCustomNodesSnapshot: false,
		QueuePersistentMode:        false,
		QueuePersistentMaxHours:    QueuePersistentDefaultHours,
		QueueTargets:               defaultTargets,
		QueueFallbackEnabled:       false,
		QueueFallbackAfterRounds:   2,
		QueueFallbackTarget:        fallback,
		AutoShutdownEnabled:        true,
		IdleTimeoutMinutes:         10,
		WarnBeforeMinutes:          2,
		DriveScriptPath:            "/content/drive/MyDrive/colab-llm/scripts/start_server.sh",
		AutoSyncCCSwitch:           false,
		AutoSyncOpenCode:           false,
		AutoSyncCodex:              false,
		CCSwitchProviderID:         "colab-tools-" + shortID,
		CCSwitchName:               fmt.Sprintf("Colab (%s)", name),
		LocalSSHTunnelPort:         8188,
		RemoteServicePort:          8188,
	}
}

// expandLegacyA100Targets migrates historical single "A100" queue targets into A100_HIGH / A100_STD.
func expandLegacyA100Targets(targets []AcceleratorOption, highMem, isH3OrigNoFallback bool) []AcceleratorOption {
	if len(targets) == 0 {
		return targets
	}
	out := make([]AcceleratorOption, 0, len(targets)+1)
	for _, opt := range targets {
		if opt != AccA100 {
			out = append(out, opt)
			continue
		}
		switch {
		case isH3OrigNoFallback:
			out = append(out, AccA100High)
		case highMem:
			out = append(out, AccA100High, AccA100Std)
		default:
			out = append(out, AccA100Std)
		}
	}
	return out
}

// Sanitize repairs unknown enum values or out-of-range fields after decoding untrusted/future JSON.
func sanitizeOptionalScriptPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "\r\n\x00") {
		return ""
	}
	return s
}

func sanitizeLLMFields(preset, repo, alias, file string, ctx int) (string, string, string, string, int) {
	p := strings.TrimSpace(preset)
	if p != "" && p != LLMPresetCustom {
		if _, ok := LookupLLMPreset(p); !ok {
			p = ""
		}
	}
	r := strings.TrimSpace(repo)
	if r != "" && !IsValidHFRepo(r) {
		r = ""
	}
	al := strings.TrimSpace(alias)
	if al != "" && !IsValidModelAlias(al) {
		al = ""
	}
	f := strings.TrimSpace(file)
	if f != "" && !IsValidGGUFFileName(f) {
		f = ""
	}
	return p, r, al, f, SanitizeLLMContextSize(ctx)
}

func sanitizeH3Fields(variant *H3Variant, quant *string) {
	switch *variant {
	case H3VariantFlash, H3VariantOriginal, H3VariantFlashGGUF, H3VariantCustom:
	default:
		*variant = H3VariantFlash
	}
	switch *quant {
	case "Q4_K_M", "Q6_K", "Q8_0":
	default:
		*quant = "Q4_K_M"
	}
}

func resolveLegacyA100(opt AcceleratorOption, highMem bool) AcceleratorOption {
	if opt != AccA100 {
		return opt
	}
	if highMem {
		return AccA100High
	}
	return AccA100Std
}

func (a *AccountProfile) Sanitize() {
	if a.ID == "" {
		a.ID = uuid.New().String()
	}
	if a.DisplayName == "" {
		a.DisplayName = "主账号"
	}
	if !slices.Contains(AllSubscriptionTiers, a.Tier) {
		a.Tier = TierColabPro
	}
	if a.AuthMode == "isolated_adc" {
		a.AuthMode = AuthIsolatedVaultADC
	} else if a.AuthMode == "" {
		a.AuthMode = AuthSystemDefaultOAuth2
	}
	a.SessionName = SanitizeSessionName(a.SessionName)
	switch a.GPUStrategy {
	case GPUStrategyAutoSmart, GPUStrategyEcoSaver, GPUStrategyCustom:
	default:
		a.GPUStrategy = GPUStrategyAutoSmart
	}
	if !IsValidAccelerator(string(a.PreferredAccelerator)) {
		a.PreferredAccelerator = a.Tier.DefaultAccelerator()
	}
	if _, ok := ParseWorkloadKind(string(a.WorkloadKind)); !ok {
		if a.EnableLLMModule {
			a.WorkloadKind = WorkloadLLM
		} else {
			a.WorkloadKind = WorkloadGeneral
		}
	}
	if a.WorkloadKind == WorkloadLLM {
		a.EnableLLMModule = true
	}
	switch a.DeployRecipe {
	case RecipeNone, RecipeH3Video, RecipeComfyUIGeneral, RecipeLLMProxy:
	default:
		if a.EnableLLMModule {
			a.DeployRecipe = RecipeLLMProxy
		} else {
			a.DeployRecipe = RecipeNone
		}
	}
	sanitizeH3Fields(&a.H3Variant, &a.H3GGUFQuant)
	if !a.UseGoogleDrive {
		a.BackupWorkflowInputs = false
	}
	if a.DriveModelsDir != "" {
		a.DriveModelsDir = SanitizeDriveSubpath(a.DriveModelsDir, "")
	}
	a.DriveOutputDir = SanitizeDriveSubpath(a.DriveOutputDir, "/content/drive/MyDrive/ColabTools/outputs")
	a.DriveScriptPath = sanitizeOptionalScriptPath(a.DriveScriptPath)
	a.LLMPreset, a.LLMHFRepo, a.LLMModelAlias, a.LLMModelFile, a.LLMContextSize = sanitizeLLMFields(
		a.LLMPreset, a.LLMHFRepo, a.LLMModelAlias, a.LLMModelFile, a.LLMContextSize,
	)
	if len(a.EligibleAccelerators) > 0 {
		a.EligibleAccelerators = normalizeAcceleratorSlice(a.EligibleAccelerators)
	}
	a.PreferredAccelerator = resolveLegacyA100(a.PreferredAccelerator, a.HighMem)
	allowed := a.EffectiveQueueableAccelerators()
	a.QueueTargets = SanitizedQueueTargetsWithAllowed(a.expandedQueueTargets(), allowed)
	a.QueueFallbackTarget = resolveLegacyA100(a.QueueFallbackTarget, a.HighMem)
	// Migrate legacy AllowCrossModelFallback once into universal GPUOverrides ONLY when default task is H3 31B Original
	if a.AllowCrossModelFallback && len(a.GPUOverrides) == 0 && isH3VideoRecipe(*a) && a.H3Variant == H3VariantOriginal {
		a.EnableGPUOverrides = true
		a.GPUOverrides = []GPUOverrideRule{{
			ID: "migrated-small-vram-gguf", Accelerators: []AcceleratorOption{AccL4, AccT4},
			DeployRecipe: RecipeH3Video, H3Variant: H3VariantFlashGGUF, H3GGUFQuant: a.H3GGUFQuant,
		}}
	}
	a.AllowCrossModelFallback = false
	// Sanitize GPUOverrides with unique rule IDs and cross-rule mutual exclusion
	if len(a.GPUOverrides) > 0 {
		claimed := map[AcceleratorOption]bool{}
		seenIDs := map[string]bool{}
		cleaned := make([]GPUOverrideRule, 0, len(a.GPUOverrides))
		for _, rule := range a.GPUOverrides {
			rule.ID = strings.TrimSpace(rule.ID)
			if rule.ID == "" || seenIDs[rule.ID] {
				rule.ID = "gpu-rule-" + uuid.New().String()[:8]
			}
			seenIDs[rule.ID] = true
			var uniq []AcceleratorOption
			for _, opt := range expandLegacyA100Targets(rule.Accelerators, true, false) {
				if !IsValidAccelerator(string(opt)) || opt == AccAutoBest || opt == AccAutoPro || opt == AccA100 || claimed[opt] {
					continue
				}
				claimed[opt] = true
				uniq = append(uniq, opt)
			}
			rule.Accelerators = uniq
			switch rule.DeployRecipe {
			case RecipeNone, RecipeH3Video, RecipeComfyUIGeneral, RecipeLLMProxy:
			default:
				rule.DeployRecipe = RecipeH3Video
			}
			if rule.DeployRecipe == RecipeH3Video {
				sanitizeH3Fields(&rule.H3Variant, &rule.H3GGUFQuant)
			}
			rule.LLMPreset, rule.LLMHFRepo, rule.LLMModelAlias, rule.LLMModelFile, rule.LLMContextSize = sanitizeLLMFields(
				rule.LLMPreset, rule.LLMHFRepo, rule.LLMModelAlias, rule.LLMModelFile, rule.LLMContextSize,
			)
			rule.DriveScriptPath = sanitizeOptionalScriptPath(rule.DriveScriptPath)
			if rule.RemoteServicePort != 0 && !isValidPort(rule.RemoteServicePort) {
				rule.RemoteServicePort = 0
			}
			cleaned = append(cleaned, rule)
		}
		a.GPUOverrides = cleaned
	}
	a.QueuePersistentMaxHours = EffectivePersistentHours(*a)
	a.QueueFallbackAfterRounds = clampInt(a.QueueFallbackAfterRounds, 1, QueueMaxAttempts-1)
	if !IsValidAccelerator(string(a.QueueFallbackTarget)) || !slices.Contains(allowed, a.QueueFallbackTarget) {
		a.QueueFallbackTarget = DefaultFallbackTargetWithAllowed(a.QueueTargets, allowed)
	}
	if a.IdleTimeoutMinutes < 5 {
		a.IdleTimeoutMinutes = 40
	}
	if a.WarnBeforeMinutes < 0 {
		a.WarnBeforeMinutes = 2
	}
	if !isValidPort(a.RemoteServicePort) {
		a.RemoteServicePort = a.WorkloadKind.DefaultRemotePort()
	}
	if !isValidPort(a.LocalSSHTunnelPort) {
		a.LocalSSHTunnelPort = a.RemoteServicePort
	}
	if a.CCSwitchProviderID == "" {
		a.CCSwitchProviderID = "colab-tools-" + shortUUIDPrefix(a.ID)
	}
}

func (a AccountProfile) IsolatedConfigFilePath() string {
	if a.AuthMode != AuthIsolatedVaultADC {
		return ""
	}
	return filepath.Join(ConfigDir(), "profiles", a.ID, "sessions.json")
}

const CurrentConfigSchemaVersion = 1

// AppSettings is the root persisted workspace configuration.
type AppSettings struct {
	SchemaVersion            int                  `json:"schemaVersion,omitempty"`
	Accounts                 []AccountProfile     `json:"accounts"`
	SelectedAccountID        string               `json:"selectedAccountId"`
	StatusBarMode            StatusBarDisplayMode `json:"statusBarMode"`
	BackgroundRefreshSeconds int                  `json:"backgroundRefreshSeconds"`
	ManualRefreshDebounceSec int                  `json:"manualRefreshDebounceSeconds"`
	EnableNotifications      bool                 `json:"enableNotifications"`
	AutoCheckUpdates         bool                 `json:"autoCheckUpdates"`
	SkippedUpdateVersion     string               `json:"skippedUpdateVersion,omitempty"`
	HasCompletedOnboarding   bool                 `json:"hasCompletedOnboarding"`
	ThemePreference          string               `json:"themePreference"` // "system", "dark", "light"
	ProvisionProxyURL        string               `json:"provisionProxyUrl,omitempty"`
	ProvisionProxyHasAuth    bool                 `json:"provisionProxyHasAuth,omitempty"`
	QueueCooldownsByAccount  map[string]time.Time `json:"queueCooldownsByAccount,omitempty"`
}

func DefaultAppSettings() AppSettings {
	return AppSettings{
		SchemaVersion:            CurrentConfigSchemaVersion,
		Accounts:                 []AccountProfile{},
		StatusBarMode:            StatusBarCompact,
		BackgroundRefreshSeconds: 180,
		ManualRefreshDebounceSec: 5,
		EnableNotifications:      true,
		AutoCheckUpdates:         true,
		HasCompletedOnboarding:   false,
		ThemePreference:          "dark",
		QueueCooldownsByAccount:  map[string]time.Time{},
	}
}

// ConfigDir returns the unified macOS/Unix config directory (~/.config/colab-tools).
func ConfigDir() string {
	if custom := strings.TrimSpace(os.Getenv("COLAB_TOOLS_CONFIG_DIR")); custom != "" {
		return custom
	}
	if runtime.GOOS == "windows" {
		if dir, err := os.UserConfigDir(); err == nil {
			return filepath.Join(dir, "colab-tools")
		}
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".", ".colab-tools")
	}
	return filepath.Join(home, ".config", "colab-tools")
}

func DefaultConfigPath() string {
	return filepath.Join(ConfigDir(), "config.json")
}

var appleRefEpoch = time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)

func parseFlexTimestamp(v any) (time.Time, bool) {
	switch tv := v.(type) {
	case string:
		if t, err := time.Parse(time.RFC3339Nano, tv); err == nil {
			return t, true
		}
		if t, err := time.Parse(time.RFC3339, tv); err == nil {
			return t, true
		}
	case float64:
		// Swift JSONEncoder default DateEncodingStrategy encodes seconds since 2001-01-01T00:00:00Z.
		// Heuristic: timestamps > 1_000_000_000 (~2001 in Unix) are Unix epoch; smaller modern values (~7e8) are Apple reference epoch.
		sec := int64(tv)
		nsec := int64((tv - float64(sec)) * 1e9)
		if tv > 1_000_000_000 {
			return time.Unix(sec, nsec).UTC(), true
		}
		return appleRefEpoch.Add(time.Duration(sec)*time.Second + time.Duration(nsec)*time.Nanosecond), true
	}
	return time.Time{}, false
}

// normalizeLegacySettingsJSON migrates Swift JSONEncoder numeric dates and legacy cooldown keys
// before Go's typed unmarshal runs so upgrading from v0.3.6 never drops accounts or active cooldowns.
func normalizeLegacySettingsJSON(raw []byte) ([]byte, bool, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, false, err
	}
	_, hasOnboardingKey := doc["hasCompletedOnboarding"]

	if accs, ok := doc["accounts"].([]any); ok {
		for _, item := range accs {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			// Populate friendly video/Drive defaults for accounts upgraded from earlier versions
			if _, hasRecipe := m["deployRecipe"]; !hasRecipe {
				if _, exists := m["useGoogleDrive"]; !exists {
					m["useGoogleDrive"] = true
				}
			}
			m["backupWorkflowInputs"], _ = m["backupWorkflowInputs"].(bool)
			if _, exists := m["queuePersistentMaxHours"]; !exists {
				m["queuePersistentMaxHours"] = QueuePersistentDefaultHours
			}
			// Populate v0.3.10 unified GPU strategy cleanly when upgrading from earlier configs
			if _, hasStrat := m["gpuStrategy"]; !hasStrat {
				if pq, ok := m["enablePoliteQueue"].(bool); ok && pq {
					m["gpuStrategy"] = string(GPUStrategyCustom)
				} else {
					m["gpuStrategy"] = string(GPUStrategyAutoSmart)
				}
			}
		}
	}

	mergedCooldowns := map[string]string{}
	absorbCooldowns := func(key string) {
		rawMap, ok := doc[key].(map[string]any)
		if !ok {
			return
		}
		for accID, rawVal := range rawMap {
			if t, ok := parseFlexTimestamp(rawVal); ok && t.After(time.Now()) {
				if prevStr, exists := mergedCooldowns[accID]; exists {
					if prevT, err := time.Parse(time.RFC3339Nano, prevStr); err == nil && prevT.After(t) {
						continue
					}
				}
				mergedCooldowns[accID] = t.Format(time.RFC3339Nano)
			}
		}
	}
	absorbCooldowns("circuitBreakUntilByAccount")
	absorbCooldowns("queueCooldownsByAccount")
	if len(mergedCooldowns) > 0 {
		doc["queueCooldownsByAccount"] = mergedCooldowns
	} else {
		delete(doc, "queueCooldownsByAccount")
	}
	delete(doc, "circuitBreakUntilByAccount")

	out, err := json.Marshal(doc)
	if err != nil {
		return nil, hasOnboardingKey, err
	}
	return out, hasOnboardingKey, nil
}

func LoadAppSettings(path string) AppSettings {
	if path == "" {
		path = DefaultConfigPath()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return DefaultAppSettings()
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return DefaultAppSettings()
	}

	normalized, hasOnboardingKey, normErr := normalizeLegacySettingsJSON(raw)
	if normErr != nil {
		// Preserve unreadable existing config as a backup instead of silently destroying it
		backupRawFile(path, "corrupt", raw)
		return DefaultAppSettings()
	}

	s := DefaultAppSettings()
	if err := json.Unmarshal(normalized, &s); err != nil {
		backupRawFile(path, "corrupt", raw)
		return DefaultAppSettings()
	}
	if s.SchemaVersion > CurrentConfigSchemaVersion {
		backupRawFile(path, fmt.Sprintf("future-v%d", s.SchemaVersion), raw)
	}
	if s.SchemaVersion <= 0 {
		s.SchemaVersion = CurrentConfigSchemaVersion
	}
	if !hasOnboardingKey && len(s.Accounts) > 0 {
		s.HasCompletedOnboarding = true
	}
	if s.BackgroundRefreshSeconds < 60 {
		s.BackgroundRefreshSeconds = 180
	}
	if s.ManualRefreshDebounceSec < 3 {
		s.ManualRefreshDebounceSec = 5
	}
	if s.QueueCooldownsByAccount == nil {
		s.QueueCooldownsByAccount = map[string]time.Time{}
	}
	for i := range s.Accounts {
		s.Accounts[i].Sanitize()
	}
	return s
}

func (s AppSettings) Save(path string) error {
	if path == "" {
		path = DefaultConfigPath()
	}
	if s.SchemaVersion <= 0 {
		s.SchemaVersion = CurrentConfigSchemaVersion
	}
	return writeJSONAtomic(path, ".config.*.tmp", s, false)
}

// InstancePhase represents the live lifecycle of an account's primary session.
type InstancePhaseKind string

const (
	PhaseOffline  InstancePhaseKind = "offline"
	PhaseQueuing  InstancePhaseKind = "queuing"
	PhaseStarting InstancePhaseKind = "starting"
	PhaseRunning  InstancePhaseKind = "running"
	PhaseStopping InstancePhaseKind = "stopping"
	PhaseError    InstancePhaseKind = "error"
)

type InstancePhase struct {
	Kind            InstancePhaseKind
	Detail          string
	QueueAttempt    int
	QueueMax        int
	QueuePersistent bool
	QueueMaxHours   int
	NextRetryAt     *time.Time
	TargetsSummary  string
}

type ActionPromptKind string

const (
	PromptDriveAuth              ActionPromptKind = "drive_auth"
	PromptComfyHelp              ActionPromptKind = "comfy_help"
	PromptConfirmStop            ActionPromptKind = "confirm_stop"
	PromptConfirmStopAll         ActionPromptKind = "confirm_stop_all"
	PromptConfirmRemoveAccount   ActionPromptKind = "confirm_remove_account"
	PromptConfirmQuit            ActionPromptKind = "confirm_quit"
	PromptTempOutputGuard        ActionPromptKind = "temp_output_guard"
	PromptWebStopGuide           ActionPromptKind = "web_stop_guide"
	PromptSwitchModeWhileRunning ActionPromptKind = "switch_mode_running"
	PromptConfirmUpgrade         ActionPromptKind = "confirm_upgrade"
	PromptUpdateManualGuide      ActionPromptKind = "update_manual_guide"
)

// UserActionPrompt 描述需要用户在桌面弹窗中确认或处理的小白向引导操作。
type UserActionPrompt struct {
	ID                  string
	Kind                ActionPromptKind
	AccountID           string
	SessionName         string
	ExpectedEndpoint    string
	Title               string
	Message             string
	URL                 string
	PrimaryLabel        string
	PrimaryAction       string
	SecondaryLabel      string
	SecondaryAction     string
	CancelLabel         string
	TargetRecipe        DeployRecipe
	TargetH3Variant     H3Variant
	TargetLLMPreset     string
	TargetAutoCCSwitch  bool
	HasDownloadableTemp bool
}

// SessionVideoOutput describes a single video produced during the current running session.
type SessionVideoOutput struct {
	Filename     string `json:"filename"`
	Subfolder    string `json:"subfolder,omitempty"`
	Type         string `json:"type,omitempty"`
	SavedToDrive bool   `json:"savedToDrive"`
}

func (p InstancePhase) IsRunning() bool { return p.Kind == PhaseRunning }
func (p InstancePhase) IsQueuing() bool { return p.Kind == PhaseQueuing }
func (p InstancePhase) IsBusy() bool    { return p.Kind == PhaseStarting || p.Kind == PhaseStopping }

type ColabSessionItem struct {
	Name     string
	Endpoint string
	Hardware string
	Shape    string
	Variant  string
	IsOrphan bool
}

type ActivitySignalKind int

const (
	SignalUnknown ActivitySignalKind = iota
	SignalBusy
	SignalIdle
)

type ActivitySignal struct {
	Kind       ActivitySignalKind
	ObservedAt time.Time
}

func (s ActivitySignal) IsBusy() bool { return s.Kind == SignalBusy }

type ActivitySignalSource string

const (
	SignalSourceNone                ActivitySignalSource = "none"
	SignalSourceLLMSlots            ActivitySignalSource = "llm_slots"
	SignalSourceStatusFile          ActivitySignalSource = "status_file"
	SignalSourceComfyQueue          ActivitySignalSource = "comfy_queue"
	SignalSourceHardwareDualLowLoad ActivitySignalSource = "hardware_dual_low_load"
)

type SlotInfo struct {
	ID            *int  `json:"id"`
	NCtx          *int  `json:"n_ctx"`
	IsProcessing  *bool `json:"is_processing"`
	IDTask        *int  `json:"id_task"`
	NPromptTokens *int  `json:"n_prompt_tokens"`
}

// AccountRuntimeState holds live telemetry and ephemeral runtime bookkeeping for an account.
type AccountRuntimeState struct {
	Phase             InstancePhase
	CUBalance         float64
	CURatePerHour     float64
	ActiveAssignments int
	Sessions          []ColabSessionItem

	ActiveEndpoint   string
	ActiveHardware   string
	GPUName          string
	VRAMUsedMB       int
	VRAMTotalMB      int
	RAMUsedMB        int
	RAMTotalMB       int
	GPUUtilPercent   int
	CPUUtilPercent   int
	CUDAProcessCount int
	SessionUptimeSec int

	// Strictly separated LLM API endpoint vs non-LLM display WebUI URL
	ModelFile           string
	ModelAlias          string
	ContextLimit        int
	KVQuant             string
	PublicURL           string
	LLMURLBoundEndpoint string
	LLMKeyURL           string // Runtime-only binding. A new tunnel must fetch its own key.
	DisplayUIURL        string
	ServerHealthy       bool

	DetectedWorkloadKind           *WorkloadKind
	WorkloadName                   string
	WorkloadMetricLabel            string
	WorkloadMetricValue            string
	WorkloadMetricUnit             string
	WorkloadMetricRatio            *float64
	WorkloadDetail                 string
	QueueRunning                   int
	QueuePending                   int
	DetectedServicePort            *int
	QueueInFlight                  bool
	DeployRunning                  bool
	DeployPreLaunch                bool
	DeployFailed                   bool
	DeployError                    string
	DeployStartingUntil            time.Time
	DeployNotifiedFailEndpoint     string
	DeployLogTail                  string
	DeployLogLoading               bool
	RenderedVideoCount             int
	SessionNewVideoCount           int
	SessionOutputs                 []SessionVideoOutput
	H3Workflow                     H3WorkflowTarget
	VideoResult                    *VideoResult
	DownloadingOutput              bool
	SessionIsVideoComfy            bool
	SessionLocked                  bool
	SessionProfileComplete         bool
	SessionRecipe                  DeployRecipe
	SessionH3Variant               H3Variant
	SessionH3GGUFQuant             string
	SessionH3CustomHFRepo          string
	SessionH3CustomHFFiles         string
	SessionH3DriveOnly             bool
	SessionWorkloadKind            WorkloadKind
	SessionEnableLLM               bool
	SessionIdleTimeoutMin          int
	SessionRemoteServicePort       int
	SessionDriveScriptPath         string
	SessionLLMPreset               string
	SessionLLMHFRepo               string
	SessionLLMModelAlias           string
	SessionLLMModelFile            string
	SessionLLMContextSize          int
	SessionMatchedRuleID           string
	SessionAllocatedOpt            AcceleratorOption
	AutoOpenedEndpoint             string
	ComfyOpening                   bool
	DriveMountedKnown              bool
	DriveActuallyMounted           bool
	EffectiveOutputDir             string
	TempOutputVideos               int
	TempOutputScanKnown            bool
	WatchdogDeferredForTempOutputs bool
	TempGuardGraceUntil            time.Time

	ActivitySignal ActivitySignal
	SignalSource   ActivitySignalSource
	LastTaskID     int
	PromptTokens   int
	GPUUtilHistory []float64
	VRAMHistory    []float64

	LastActiveAt         time.Time
	IdleSeconds          int
	WarnedForCurrentIdle bool

	UsageFetching         bool
	LastUsageFetchAt      *time.Time
	LastSessionFetchAt    *time.Time
	CCSwitchSynced        bool
	OpenCodeSynced        bool
	CodexSynced           bool
	SSHTunnelActive       bool
	ActiveSSHTunnelPort   *int
	QueueCircuitBreakTill *time.Time
	LastRateLimitCode     string
	PendingProvisionCheck bool
	PendingProvisionNote  string
	LastError             string
	LastErrorTitle        string
	LastErrorAction       string // "retry" alone offers another provisioning attempt.
	LastErrorRaw          string

	// In-memory runtime ledger for current active session & last allocation
	SessionStartedAt          time.Time
	SessionStartBalance       float64
	SessionStartBalanceValid  bool
	SessionAdopted            bool
	SessionMaxAssignments     int
	SessionMeasuredSingleRate float64
	SessionEstimatedCU        float64
	SessionLastSampleAt       time.Time
	SessionFallbackUsed       bool
	SessionModelDowngraded    bool
	SessionUsedStandardRAM    bool
	LastAllocHadShortage      bool
	QueueStartedAt            time.Time
	LastUnexpectedStopMsg     string
}

func NewAccountRuntimeState() AccountRuntimeState {
	return AccountRuntimeState{
		Phase:        InstancePhase{Kind: PhaseOffline},
		LastTaskID:   -1,
		LastActiveAt: time.Now(),
	}
}

func appendCapped24(hist []float64, v float64) []float64 {
	hist = append(hist, v)
	if len(hist) > 24 {
		return hist[len(hist)-24:]
	}
	return hist
}

func clampedRatio(num, den int) float64 {
	if den <= 0 {
		return 0
	}
	return min(1.0, max(0.0, float64(num)/float64(den)))
}

func (rt *AccountRuntimeState) AppendTelemetrySample(gpuUtil int, vramRatio float64) {
	rt.GPUUtilHistory = appendCapped24(rt.GPUUtilHistory, min(100.0, max(0.0, float64(gpuUtil))))
	rt.VRAMHistory = appendCapped24(rt.VRAMHistory, min(1.0, max(0.0, vramRatio))*100)
}

func (rt AccountRuntimeState) IsFreeRuntimeRestricted(acc AccountProfile) bool {
	return acc.IsFreeOnly() && rt.CUBalance <= 0.01
}

// EffectiveSessionState returns the active runtime's locked mode when running,
// falling back to account next-boot preferences when offline or unlocked.
func (rt AccountRuntimeState) EffectiveSessionState(acc AccountProfile) (DeployRecipe, H3Variant, WorkloadKind, bool) {
	if rt.Phase.IsRunning() && rt.SessionLocked {
		return rt.SessionRecipe, rt.SessionH3Variant, rt.SessionWorkloadKind, rt.SessionEnableLLM
	}
	return acc.DeployRecipe, acc.H3Variant, acc.WorkloadKind, acc.EnableLLMModule
}

func (rt AccountRuntimeState) EffectiveSessionEnableLLM(acc AccountProfile) bool {
	_, _, _, isLLM := rt.EffectiveSessionState(acc)
	return isLLM
}

func (rt AccountRuntimeState) EffectiveSessionIdleTimeout(acc AccountProfile) int {
	if rt.Phase.IsRunning() && rt.SessionLocked && rt.SessionIdleTimeoutMin >= 5 {
		return rt.SessionIdleTimeoutMin
	}
	return EffectiveIdleTimeoutMinutes(acc)
}

func (rt AccountRuntimeState) EffectiveSessionTaskLabel(acc AccountProfile) string {
	recipe, variant, _, isLLM := rt.EffectiveSessionState(acc)
	if isLLM || recipe == RecipeLLMProxy {
		eff := SessionEffectiveProfile(acc, rt)
		if spec, ok := LookupLLMPreset(eff.LLMPreset); ok {
			return spec.Label
		}
		if _, alias, _, _ := EffectiveLLMConfig(eff.LLMPreset, eff.LLMHFRepo, eff.LLMModelAlias, eff.LLMModelFile, eff.LLMContextSize); alias != "" {
			return alias
		}
		return RecipeLLMProxy.DisplayName()
	}
	if recipe == RecipeH3Video {
		return variant.DisplayName()
	}
	return recipe.DisplayName()
}

// HasPendingModeSwitch reports whether the user changed next-boot task preferences while a different mode is running.
func (rt AccountRuntimeState) HasPendingModeSwitch(acc AccountProfile) bool {
	if !rt.Phase.IsRunning() || !rt.SessionLocked {
		return false
	}
	target := acc
	if rt.SessionMatchedRuleID != "" && rt.SessionAllocatedOpt != "" {
		target, _ = ResolveProfileForAccelerator(acc, rt.SessionAllocatedOpt)
	}
	if rt.SessionRecipe != target.DeployRecipe || rt.SessionEnableLLM != target.EnableLLMModule {
		return true
	}
	if rt.SessionRecipe == RecipeH3Video && rt.SessionH3Variant != target.H3Variant {
		return true
	}
	if (rt.SessionRecipe == RecipeLLMProxy || rt.SessionEnableLLM) && rt.SessionLLMPreset != target.LLMPreset {
		return true
	}
	return false
}

// IsTempOutputActive reports whether the running video session is writing to ephemeral cloud disk.
func (rt AccountRuntimeState) IsTempOutputActive(acc AccountProfile) bool {
	if !rt.Phase.IsRunning() {
		return false
	}
	recipe, _, kind, isLLM := rt.EffectiveSessionState(acc)
	if isLLM || (!recipe.IsVideoComfy() && kind != WorkloadVideo && !rt.SessionIsVideoComfy) {
		return false
	}
	if strings.HasPrefix(rt.EffectiveOutputDir, "/content/output") || strings.HasPrefix(rt.EffectiveOutputDir, "/content/ComfyUI/output") {
		return true
	}
	if !acc.UseGoogleDrive {
		return true
	}
	return rt.DriveMountedKnown && !rt.DriveActuallyMounted
}

// TemporaryVideoCount returns -1 if there may be temporary clips but the count is unknown.
func (rt AccountRuntimeState) TemporaryVideoCount(acc AccountProfile) int {
	if rt.TempOutputScanKnown || rt.TempOutputVideos != 0 {
		return rt.TempOutputVideos
	}
	if !rt.IsTempOutputActive(acc) {
		return 0
	}
	n := max(rt.SessionNewVideoCount, len(rt.SessionOutputs))
	for _, out := range rt.SessionOutputs {
		if out.SavedToDrive {
			n--
		}
	}
	if n > 0 && rt.EffectiveOutputDir != "/content/output" && rt.EffectiveOutputDir != "/content/ComfyUI/output" {
		return -1
	}
	return n
}

func (rt AccountRuntimeState) RemainingTempGuardGraceSeconds(now time.Time) int {
	if !rt.WatchdogDeferredForTempOutputs || rt.TempGuardGraceUntil.IsZero() {
		return 0
	}
	return max(0, int(math.Ceil(rt.TempGuardGraceUntil.Sub(now).Seconds())))
}

func (rt AccountRuntimeState) effectiveHardwareName() string {
	if rt.GPUName != "" {
		return rt.GPUName
	}
	return rt.ActiveHardware
}

func (rt AccountRuntimeState) IsTPUHardware() bool {
	return containsAny(strings.ToUpper(rt.effectiveHardwareName()), "TPU", "V6E", "V5E", "V2-", "V3-")
}

func (rt AccountRuntimeState) VRAMRatio() float64 { return clampedRatio(rt.VRAMUsedMB, rt.VRAMTotalMB) }
func (rt AccountRuntimeState) ContextRatio() float64 {
	return clampedRatio(rt.PromptTokens, rt.ContextLimit)
}

func (rt AccountRuntimeState) ShortGPUName() string {
	src := rt.effectiveHardwareName()
	if r, ok := matchHardwareRule(src); ok {
		return r.shortName
	}
	if src == "" {
		return "Runtime"
	}
	return src
}

// EstimatedHoursRemaining uses live runtime rate when running, and the account's target GPU (or L4 baseline) when offline.
func (rt AccountRuntimeState) EstimatedHoursRemaining(acc AccountProfile) (hours float64, basis string, ok bool) {
	if rt.CUBalance <= 0 {
		return 0, "", false
	}
	if rt.Phase.IsRunning() {
		rate := rt.CURatePerHour
		if rate <= 0 {
			rate = EstimatedHourlyCU(rt.effectiveHardwareName())
		}
		if rate <= 0 {
			return 0, "", false
		}
		return rt.CUBalance / rate, rt.ShortGPUName(), true
	}

	ref := acc.PreferredAccelerator
	if targets := EffectiveQueueTargets(acc); len(targets) > 0 {
		ref = targets[0]
	}
	if r, matched := matchHardwareRule(string(ref)); matched {
		basis = r.shortName
	} else if acc.IsFreeOnly() {
		basis = "T4"
	} else {
		basis = "L4"
	}
	rate := EstimatedHourlyCU(basis)
	if rate <= 0 {
		return 0, "", false
	}
	return rt.CUBalance / rate, basis, true
}

func (rt AccountRuntimeState) RemainingCapSecondsForAccount(acc AccountProfile) int {
	return max(0, acc.MaxSessionHours()*3600-rt.SessionUptimeSec)
}

func (rt AccountRuntimeState) RemainingIdleSeconds(timeoutMinutes int) int {
	return max(0, max(5, timeoutMinutes)*60-rt.IdleSeconds)
}

// IsDeployFailedStatus reports whether a remote /tmp/colab-tools-status.json payload explicitly marks a failed deploy.
func IsDeployFailedStatus(p *WorkloadStatusPayload) bool {
	if p == nil {
		return false
	}
	label := strings.TrimSpace(p.MetricLabel)
	val := strings.TrimSpace(p.MetricValue)
	return label == "部署中断" || val == "失败"
}

// HasVRAMWarningForRecipe flags when the running GPU clearly has insufficient VRAM for the selected H3 video model.
func (rt AccountRuntimeState) HasVRAMWarningForRecipe(acc AccountProfile) (bool, string) {
	if !rt.Phase.IsRunning() || acc.EnableLLMModule || acc.DeployRecipe != RecipeH3Video {
		return false, ""
	}
	isSmallCard := false
	vramGB := float64(rt.VRAMTotalMB) / 1024.0
	if rt.VRAMTotalMB > 0 && rt.VRAMTotalMB <= 26000 {
		isSmallCard = true
	} else {
		hw := strings.ToUpper(rt.ShortGPUName() + " " + rt.ActiveHardware)
		if strings.Contains(hw, "L4") || strings.Contains(hw, "T4") {
			isSmallCard = true
			if vramGB <= 0 {
				if strings.Contains(hw, "T4") {
					vramGB = 15.0
				} else {
					vramGB = 22.5
				}
			}
		}
	}
	if !isSmallCard {
		return false, ""
	}
	switch acc.H3Variant {
	case H3VariantOriginal:
		return true, fmt.Sprintf("当前是 %s（%.1f GB 显存），跑不动 H3 原版 (31B)。建议改用「H3 Flash 轻量 GGUF」或关机重抢 G4/A100/H100。", rt.ShortGPUName(), vramGB)
	case H3VariantFlash:
		if rt.VRAMTotalMB > 0 && rt.VRAMTotalMB <= 17000 {
			return true, fmt.Sprintf("当前 %s 显存仅 %.1f GB，跑 H3 Flash 极速版易爆显存，建议换「H3 Flash 轻量 GGUF」。", rt.ShortGPUName(), vramGB)
		}
	}
	return false, ""
}

// InputValidator blocks shell metacharacters and invalid URLs/identifiers across all platforms.
var (
	sessionNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	modelAliasRe  = regexp.MustCompile(`^[A-Za-z0-9._:@/-]{1,128}$`)
)

func IsValidSessionName(name string) bool {
	return sessionNameRe.MatchString(name)
}

func SanitizeSessionName(raw string) string {
	clean := strings.TrimSpace(raw)
	if IsValidSessionName(clean) {
		return clean
	}
	var b strings.Builder
	for _, r := range clean {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	out := strings.TrimLeft(b.String(), "._-")
	if len(out) > 64 {
		out = out[:64]
	}
	if IsValidSessionName(out) {
		return out
	}
	return "colab-session"
}

func IsValidModelAlias(alias string) bool {
	if alias == "" || strings.Contains(alias, "..") {
		return false
	}
	return modelAliasRe.MatchString(alias)
}

func IsValidEndpointURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n'\"`$;&|<>") {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return false
	}
	return u.Host != ""
}

func FormatCU(v float64) string {
	return fmt.Sprintf("%.1f", v)
}

func FormatDuration(seconds int) string {
	seconds = max(0, seconds)
	h, m := seconds/3600, (seconds%3600)/60
	if h > 0 {
		return fmt.Sprintf("%dh %dm", h, m)
	}
	return fmt.Sprintf("%dm", m)
}

// FormatStopwatch renders elapsed seconds as HH:MM:SS for the live power indicator stopwatch.
func FormatStopwatch(seconds int) string {
	seconds = max(0, seconds)
	return fmt.Sprintf("%02d:%02d:%02d", seconds/3600, (seconds%3600)/60, seconds%60)
}

func FormatTokens(n int) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fK", float64(n)/1000.0)
	}
	return fmt.Sprintf("%d", n)
}

func clampInt(v, lo, hi int) int { return min(hi, max(lo, v)) }
