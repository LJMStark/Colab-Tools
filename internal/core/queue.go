package core

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	QueueMaxAttempts             = 8
	QueueMaxTotalWait            = 30 * time.Minute
	QueuePersistentDefaultHours  = 8
	QueueMinProvisionBudget      = 240 * time.Second
	QueueProvisionHTTPTimeoutSec = 180
	QueueProvisionStepTimeout    = 240 * time.Second
	QueueCircuitBreakerCooldown  = 15 * time.Minute
	QueueMaxRetryAfterCooldown   = 2 * time.Hour
	QueueSessionReuseWindow      = 5 * time.Minute
	QueueUsageReuseWindow        = 15 * time.Minute
	QueuePreSubmitRetryMax       = 2
)

var (
	QueuePreSubmitRetryDelays     = []time.Duration{15 * time.Second, 45 * time.Second}
	QueueUncertainReconcileDelays = []time.Duration{0, 30 * time.Second, 90 * time.Second}
)

// QueueRoundBaseDelays is retained for legacy inspection; active backoff uses bounded uniform sprint/standard windows.
var QueueRoundBaseDelays = []time.Duration{
	60 * time.Second,
	90 * time.Second,
	180 * time.Second,
	180 * time.Second,
}

type ProvisionOutcomeKind string

const (
	OutcomeAllocated          ProvisionOutcomeKind = "allocated"
	OutcomeCapacity503        ProvisionOutcomeKind = "capacity_503"
	OutcomeBudgetExhausted    ProvisionOutcomeKind = "budget_exhausted"
	OutcomeUnsupportedTier400 ProvisionOutcomeKind = "unsupported_400"
	OutcomePrecondition412    ProvisionOutcomeKind = "precondition_412"
	OutcomeAuthError          ProvisionOutcomeKind = "auth_error"
	OutcomeTransientError     ProvisionOutcomeKind = "transient_error"
	OutcomePreSubmitError     ProvisionOutcomeKind = "pre_submit_error"
	OutcomeUncertain          ProvisionOutcomeKind = "uncertain"
	OutcomeRateLimited        ProvisionOutcomeKind = "rate_limited"
	// OutcomeCircuitBroken is kept as an alias for OutcomeRateLimited (true rate-limit / abuse block only).
	OutcomeCircuitBroken ProvisionOutcomeKind = OutcomeRateLimited
)

type ProvisionOutcome struct {
	Kind       ProvisionOutcomeKind
	Hardware   string
	Code       string
	Message    string
	RawDetail  string
	RetryAfter time.Duration
}

// PendingProvision records an in-flight or uncertain `colab new` attempt on disk before invoking the CLI,
// preventing duplicate paid allocations across crashes, restarts, or unknown timeouts.
type PendingProvision struct {
	AccountID         string    `json:"accountId"`
	SessionName       string    `json:"sessionName"`
	QueueToken        string    `json:"queueToken,omitempty"`
	TargetDisplay     string    `json:"targetDisplay,omitempty"`
	StartedAt         time.Time `json:"startedAt"`
	BaselineEndpoints []string  `json:"baselineEndpoints,omitempty"`
}

func DefaultPendingProvisionPath() string {
	return filepath.Join(ConfigDir(), "pending_provision.json")
}

func LoadPendingProvisions(path string) (map[string]PendingProvision, error) {
	if strings.TrimSpace(path) == "" {
		return map[string]PendingProvision{}, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]PendingProvision{}, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return map[string]PendingProvision{}, nil
	}
	out := map[string]PendingProvision{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func SavePendingProvisions(path string, items map[string]PendingProvision) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if len(items) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".pending_provision-*.tmp")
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
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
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

// ValidateProvisionProxyURL validates an optional fixed proxy URL scoped strictly to `colab new`.
// Returns normalized URL, whether embedded userinfo/auth is present, a log-safe redacted display URL, and error.
func ValidateProvisionProxyURL(raw string) (string, bool, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false, "", nil
	}
	if strings.ContainsAny(trimmed, "\r\n\t ") {
		return "", false, "", fmt.Errorf("代理地址不能包含空格或换行")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", false, "", fmt.Errorf("代理地址格式无效，请填写如 http://127.0.0.1:7890")
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", false, "", fmt.Errorf("仅支持 http://、https://、socks5:// 或 socks5h:// 代理")
	}
	if strings.TrimSpace(u.Hostname()) == "" {
		return "", false, "", fmt.Errorf("代理地址缺少主机名或端口，如 http://127.0.0.1:7890")
	}
	if u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", false, "", fmt.Errorf("代理地址只需填写协议、主机和端口（例如 http://127.0.0.1:7890），不要附带路径或查询参数")
	}
	u.Path = ""
	u.Scheme = scheme
	normalized := u.String()
	hasAuth := u.User != nil
	redacted := normalized
	if hasAuth {
		cp := *u
		cp.User = url.User("***")
		redacted = cp.String()
	}
	return normalized, hasAuth, redacted, nil
}

// RedactProxyInText scrubs any raw proxy credentials from diagnostic log snippets.
func RedactProxyInText(text, rawProxy string) string {
	if text == "" || strings.TrimSpace(rawProxy) == "" {
		return text
	}
	_, hasAuth, redacted, err := ValidateProvisionProxyURL(rawProxy)
	if err != nil || !hasAuth {
		return text
	}
	out := strings.ReplaceAll(text, rawProxy, redacted)
	if u, err := url.Parse(rawProxy); err == nil && u.User != nil {
		if pw, ok := u.User.Password(); ok && pw != "" {
			out = strings.ReplaceAll(out, pw, "***")
		}
	}
	return out
}

// SanitizedQueueTargets filters and deduplicates against legal subscription tier while preserving user priority order.
func SanitizedQueueTargets(selected []AcceleratorOption, tier SubscriptionTier) []AcceleratorOption {
	return SanitizedQueueTargetsWithAllowed(selected, tier.QueueableAccelerators())
}

// SanitizedQueueTargetsWithAllowed filters and deduplicates against an explicit allowed accelerator pool.
func SanitizedQueueTargetsWithAllowed(selected, allowed []AcceleratorOption) []AcceleratorOption {
	seen := make(map[AcceleratorOption]bool, len(selected))
	ordered := make([]AcceleratorOption, 0, len(selected))
	for _, opt := range selected {
		if slices.Contains(allowed, opt) && !seen[opt] {
			seen[opt] = true
			ordered = append(ordered, opt)
		}
	}
	if len(ordered) > 0 {
		return ordered
	}
	if len(allowed) > 0 {
		return []AcceleratorOption{allowed[0]}
	}
	return []AcceleratorOption{AccT4}
}

// QueueTargetsForRound implements two-stage auto-fallback:
// rounds 1..fallbackAfterRounds chase primary scarce cards exclusively; round fallbackAfterRounds+1 appends fallback card.
func QueueTargetsForRound(
	attempt int,
	primaryTargets []AcceleratorOption,
	fallbackEnabled bool,
	fallbackAfterRounds int,
	fallbackTarget AcceleratorOption,
	tier SubscriptionTier,
) []AcceleratorOption {
	return QueueTargetsForRoundWithAllowed(attempt, primaryTargets, fallbackEnabled, fallbackAfterRounds, fallbackTarget, tier.QueueableAccelerators())
}

// QueueTargetsForRoundWithAllowed implements two-stage auto-fallback against an explicit allowed accelerator pool.
func QueueTargetsForRoundWithAllowed(
	attempt int,
	primaryTargets []AcceleratorOption,
	fallbackEnabled bool,
	fallbackAfterRounds int,
	fallbackTarget AcceleratorOption,
	allowed []AcceleratorOption,
) []AcceleratorOption {
	base := SanitizedQueueTargetsWithAllowed(primaryTargets, allowed)
	threshold := clampInt(fallbackAfterRounds, 1, QueueMaxAttempts-1)
	if fallbackEnabled && attempt > threshold {
		if slices.Contains(allowed, fallbackTarget) && !slices.Contains(base, fallbackTarget) {
			base = append(base, fallbackTarget)
		}
	}
	return base
}

func EligibleFallbackTargets(excluding []AcceleratorOption, tier SubscriptionTier) []AcceleratorOption {
	return EligibleFallbackTargetsWithAllowed(excluding, tier.QueueableAccelerators())
}

func EligibleFallbackTargetsWithAllowed(excluding, allowed []AcceleratorOption) []AcceleratorOption {
	primary := SanitizedQueueTargetsWithAllowed(excluding, allowed)
	var out []AcceleratorOption
	for _, opt := range allowed {
		if !slices.Contains(primary, opt) {
			out = append(out, opt)
		}
	}
	return out
}

func DefaultFallbackTarget(excluding []AcceleratorOption, tier SubscriptionTier) AcceleratorOption {
	if tier == TierFree {
		return AccT4
	}
	return DefaultFallbackTargetWithAllowed(excluding, tier.QueueableAccelerators())
}

func DefaultFallbackTargetWithAllowed(excluding, allowed []AcceleratorOption) AcceleratorOption {
	if len(allowed) == 1 && allowed[0] == AccT4 {
		return AccT4
	}
	candidates := EligibleFallbackTargetsWithAllowed(excluding, allowed)
	if slices.Contains(candidates, AccL4) {
		return AccL4
	}
	if slices.Contains(candidates, AccT4) {
		return AccT4
	}
	// Never pick high-cost cards (H100/G4/A100) as a fallback when L4/T4 are already present or excluded.
	if slices.Contains(allowed, AccT4) {
		return AccT4
	}
	if slices.Contains(allowed, AccL4) {
		return AccL4
	}
	if len(allowed) > 0 {
		return allowed[len(allowed)-1]
	}
	return AccT4
}

// EffectivePersistentHours 返回持续守候模式的有效最大守候时长（<=0 默认 8 小时，范围限制在 1..24 小时）。
func EffectivePersistentHours(acc AccountProfile) int {
	if acc.QueuePersistentMaxHours <= 0 {
		return QueuePersistentDefaultHours
	}
	return clampInt(acc.QueuePersistentMaxHours, 1, 24)
}

// NextQueueDelay computes bounded uniform sprint/standard backoff delay (30-60s -> 60-90s -> 90-180s),
// returning (0, false) when attempt caps or total wait budget (including one full provision attempt) are exhausted.
func NextQueueDelay(completedAttempts int, startedAt, now time.Time, unitRandom float64) (time.Duration, bool) {
	if completedAttempts < 1 || completedAttempts >= QueueMaxAttempts {
		return 0, false
	}
	r := math.Min(1.0, math.Max(0.0, unitRandom))
	var minSec, maxSec float64
	switch completedAttempts {
	case 1:
		minSec, maxSec = 30.0, 60.0
	case 2:
		minSec, maxSec = 60.0, 90.0
	default:
		minSec, maxSec = 90.0, 180.0
	}
	delaySec := math.Round(minSec + r*(maxSec-minSec))
	elapsed := now.Sub(startedAt).Seconds()
	if elapsed < 0 {
		elapsed = 0
	}
	if elapsed+delaySec+QueueMinProvisionBudget.Seconds() > QueueMaxTotalWait.Seconds() {
		return 0, false
	}
	return time.Duration(delaySec) * time.Second, true
}

// NextQueueDelayForMode 根据标准模式或持续守候模式计算下一轮排队退避时间。
// 前两轮自动冲刺（30-60s / 60-90s），第 3 轮后 90-180s；持续守候第 4 轮起进入 4-6 分钟区间。
// 休眠唤醒后只检查实际总经过时长 elapsed，不补发积压请求。
func NextQueueDelayForMode(completedAttempts int, startedAt, now time.Time, unitRandom float64, persistent bool, maxHours int) (time.Duration, bool) {
	if !persistent {
		return NextQueueDelay(completedAttempts, startedAt, now, unitRandom)
	}
	if completedAttempts < 1 {
		return 0, false
	}
	r := math.Min(1.0, math.Max(0.0, unitRandom))
	var minSec, maxSec float64
	switch completedAttempts {
	case 1:
		minSec, maxSec = 30.0, 60.0
	case 2:
		minSec, maxSec = 60.0, 90.0
	case 3:
		minSec, maxSec = 90.0, 180.0
	default:
		// 第 4 轮及之后：采用 4~6 分钟/轮（240s..360s）均匀随机间隔
		minSec, maxSec = 240.0, 360.0
	}
	delaySec := math.Round(minSec + r*(maxSec-minSec))
	maxWait := time.Duration(clampInt(maxHours, 1, 24)) * time.Hour
	elapsed := now.Sub(startedAt).Seconds()
	if elapsed < 0 {
		elapsed = 0
	}
	if elapsed+delaySec+QueueMinProvisionBudget.Seconds() > maxWait.Seconds() {
		return 0, false
	}
	return time.Duration(delaySec) * time.Second, true
}

// InterTargetDelay returns a 5-10s uniform pause between distinct targets or high-RAM -> standard-RAM fallback within one round.
func InterTargetDelay(unitRandom float64) time.Duration {
	r := math.Min(1.0, math.Max(0.0, unitRandom))
	return time.Duration(math.Round(5.0+r*5.0)) * time.Second
}

var (
	retryAfterSecRe = regexp.MustCompile(`(?i)['"]?retry-after['"]?\s*[:=]\s*['"]?(\d+)['"]?`)
	http429Re       = regexp.MustCompile(`(?i)(?:http(?:/[0-9.]+)?\s+|status(?:\s+code)?[:=\s]+|\()429\b|\b429\s+too\s+many`)
	http401403Re    = regexp.MustCompile(`(?i)(?:http(?:/[0-9.]+)?\s+|status(?:\s+code)?[:=\s]+|\()(?:401|403)\b|\b401\s+unauthorized\b|\b403\s+forbidden\b`)
	http412Re       = regexp.MustCompile(`(?i)(?:http(?:/[0-9.]+)?\s+|status(?:\s+code)?[:=\s]+|\()412\b|\b412\s+precondition\b`)
	http400Re       = regexp.MustCompile(`(?i)(?:http(?:/[0-9.]+)?\s+|status(?:\s+code)?[:=\s]+|\()400\b|\b400\s+bad\s+request\b`)
	http502504Re    = regexp.MustCompile(`(?i)(?:http(?:/[0-9.]+)?\s+|status(?:\s+code)?[:=\s]+|\()(?:502|504)\b|\b502\s+bad\s+gateway\b|\b504\s+gateway\s+timeout\b`)
	http503Re       = regexp.MustCompile(`(?i)(?:http(?:/[0-9.]+)?\s+|status(?:\s+code)?[:=\s]+|\()503\b|\b503\s+service\s+unavailable\b`)
)

// stripSessionBannerLines removes benign CLI progress lines containing user session names
// so session names like "colab-400abc" or "s503" can never trigger false HTTP status matches.
func stripSessionBannerLines(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	kept := make([]string, 0, len(lines))
	for _, ln := range lines {
		trim := strings.TrimSpace(ln)
		if strings.HasPrefix(trim, "[colab] Creating session") {
			continue
		}
		kept = append(kept, ln)
	}
	return strings.Join(kept, "\n")
}

// ParseRetryAfterDuration extracts an integer Retry-After seconds hint from CLI/HTTP diagnostics, capped at QueueMaxRetryAfterCooldown.
func ParseRetryAfterDuration(text string) time.Duration {
	m := retryAfterSecRe.FindStringSubmatch(text)
	if len(m) < 2 {
		return 0
	}
	secs, err := strconv.Atoi(m[1])
	if err != nil || secs <= 0 {
		return 0
	}
	d := time.Duration(secs) * time.Second
	if d > QueueMaxRetryAfterCooldown {
		return QueueMaxRetryAfterCooldown
	}
	return d
}

// SanitizeRawErrorSnippet extracts one compact, readable diagnostic line from CLI output.
func SanitizeRawErrorSnippet(stdout, stderr string) string {
	pick := func(raw string) string {
		lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			ln := strings.TrimSpace(lines[i])
			if ln == "" || strings.HasPrefix(ln, "Traceback ") || strings.HasPrefix(ln, "File \"") || strings.HasPrefix(ln, "[colab] Creating session") {
				continue
			}
			if len(ln) > 180 {
				ln = ln[:177] + "..."
			}
			return ln
		}
		return ""
	}
	if s := pick(stderr); s != "" {
		return s
	}
	return pick(stdout)
}

// ClassifyProvisionFailure classifies a failed `colab new` run against real google-colab-cli 0.8.x outputs.
// Strictly separates definite capacity rejections (503) from uncertain outcomes (TIMEOUT/ReadTimeout/502/504/post-submit disconnect)
// and provable pre-submit transport/proxy errors so unknown outcomes never blindly fire a duplicate allocation.
func ClassifyProvisionFailure(exitCode int, timedOut bool, stdout, stderr, targetDisplay string) ProvisionOutcome {
	raw := SanitizeRawErrorSnippet(stdout, stderr)
	if timedOut {
		return ProvisionOutcome{
			Kind:      OutcomeUncertain,
			Hardware:  targetDisplay,
			Code:      "TIMEOUT",
			Message:   fmt.Sprintf("申请 %s 等待响应超时，结果暂未确认，正在核实云端是否已分配机器以防重复计费", targetDisplay),
			RawDetail: raw,
		}
	}
	cleaned := stripSessionBannerLines(stderr) + "\n" + stripSessionBannerLines(stdout)
	combined := strings.ToLower(cleaned)
	if strings.Contains(combined, "abusive") || strings.Contains(combined, "blocked from accessing") {
		return ProvisionOutcome{
			Kind:      OutcomeRateLimited,
			Hardware:  targetDisplay,
			Code:      "ABUSE_BLOCK",
			Message:   "Google 提示当前账号访问受限，为保护账号先暂停自动申请 15 分钟",
			RawDetail: raw,
		}
	}
	if http429Re.MatchString(cleaned) || strings.Contains(combined, "too many requests") || strings.Contains(combined, "rate limit") {
		ra := ParseRetryAfterDuration(cleaned)
		waitMin := int(QueueCircuitBreakerCooldown.Minutes())
		if ra > QueueCircuitBreakerCooldown {
			waitMin = max(waitMin, int(math.Ceil(ra.Minutes())))
		}
		return ProvisionOutcome{
			Kind:       OutcomeRateLimited,
			Hardware:   targetDisplay,
			Code:       "429",
			Message:    fmt.Sprintf("Google 提示请求偏频繁 (429)，已自动冷静等待约 %d 分钟以保护账号", waitMin),
			RawDetail:  raw,
			RetryAfter: ra,
		}
	}
	if http401403Re.MatchString(cleaned) || strings.Contains(combined, "unauthorized") || strings.Contains(combined, "forbidden") || strings.Contains(combined, "invalid_grant") || strings.Contains(combined, "reauthenticate") || strings.Contains(combined, "to authorize colab-cli") || strings.Contains(combined, "no valid default credentials") {
		return ProvisionOutcome{
			Kind:      OutcomeAuthError,
			Hardware:  targetDisplay,
			Code:      "AUTH",
			Message:   "Google 账号登录已过期或无权限，请去「账号」页重新授权后再开机",
			RawDetail: raw,
		}
	}
	// Uncertain delivery outcomes MUST be checked before generic 400/503 matching so timeouts/disconnects
	// are never misclassified as safe-to-retry rejections.
	if strings.Contains(combined, "readtimeout") ||
		strings.Contains(combined, "read timed out") ||
		http502504Re.MatchString(cleaned) ||
		strings.Contains(combined, "bad gateway") ||
		strings.Contains(combined, "gateway timeout") ||
		strings.Contains(combined, "remotedisconnected") ||
		strings.Contains(combined, "remote end closed connection") ||
		strings.Contains(combined, "connection reset by peer") ||
		strings.Contains(combined, "broken pipe") ||
		strings.Contains(combined, "unexpected eof") {
		code := "UNCERTAIN"
		switch {
		case strings.Contains(combined, "readtimeout") || strings.Contains(combined, "read timed out"):
			code = "READ_TIMEOUT"
		case strings.Contains(combined, "bad gateway") || regexp.MustCompile(`(?i)\b502\b`).MatchString(cleaned):
			code = "502"
		case strings.Contains(combined, "gateway timeout") || regexp.MustCompile(`(?i)\b504\b`).MatchString(cleaned):
			code = "504"
		}
		return ProvisionOutcome{
			Kind:      OutcomeUncertain,
			Hardware:  targetDisplay,
			Code:      code,
			Message:   fmt.Sprintf("申请 %s 时网络或网关响应中断，结果待核实，正在确认云端是否已开机以防重复计费", targetDisplay),
			RawDetail: raw,
		}
	}
	if http412Re.MatchString(cleaned) || strings.Contains(combined, "precondition failed") || strings.Contains(combined, "too many assignments") || strings.Contains(combined, "allocation refused") {
		return ProvisionOutcome{
			Kind:      OutcomePrecondition412,
			Hardware:  targetDisplay,
			Code:      "412",
			Message:   fmt.Sprintf("Google 暂时拒绝了 %s 申请（可能已有运行中机器，或该卡暂时满载）", targetDisplay),
			RawDetail: raw,
		}
	}
	if strings.Contains(combined, "backend rejected accelerator") || strings.Contains(combined, "not have quota or entitlement") || http400Re.MatchString(cleaned) || strings.Contains(combined, "bad request") {
		return ProvisionOutcome{
			Kind:      OutcomeUnsupportedTier400,
			Hardware:  targetDisplay,
			Code:      "400",
			Message:   fmt.Sprintf("当前账号暂不支持或暂无 %s 配额，将自动改试下一张卡", targetDisplay),
			RawDetail: raw,
		}
	}
	// Explicit capacity exhaustion: server definitively rejected allocation (0 VMs created).
	if http503Re.MatchString(cleaned) || strings.Contains(combined, "service unavailable") || strings.Contains(combined, "insufficient capacity") || strings.Contains(combined, "cannot connect to gpu backend") {
		return ProvisionOutcome{
			Kind:      OutcomeCapacity503,
			Hardware:  targetDisplay,
			Code:      "503",
			Message:   fmt.Sprintf("%s 当前暂时没货，将自动改试下一张卡", targetDisplay),
			RawDetail: raw,
		}
	}
	// Provable proxy failure before reaching Google: stop immediately and guide user (never silently bypass proxy).
	if strings.Contains(combined, "proxyerror") ||
		strings.Contains(combined, "cannot connect to proxy") ||
		strings.Contains(combined, "unable to connect to proxy") ||
		strings.Contains(combined, "tunnel connection failed") ||
		strings.Contains(combined, "missing dependencies for socks") ||
		strings.Contains(combined, "sockshttpconnectionpool") ||
		strings.Contains(combined, "sockshttpsconnectionpool") {
		return ProvisionOutcome{
			Kind:      OutcomePreSubmitError,
			Hardware:  targetDisplay,
			Code:      "PROXY_ERROR",
			Message:   "开机请求代理连接失败，请到「设置 → 高级选项」检查代理地址与端口（或清空代理）后重试",
			RawDetail: raw,
		}
	}
	// Provable pre-submit network failure (DNS / refused / connect timeout before request delivery).
	if strings.Contains(combined, "failed to resolve") ||
		strings.Contains(combined, "nodename nor servname") ||
		strings.Contains(combined, "name or service not known") ||
		strings.Contains(combined, "temporary failure in name resolution") ||
		strings.Contains(combined, "connection refused") ||
		strings.Contains(combined, "connecttimeout") ||
		strings.Contains(combined, "connect timed out") ||
		strings.Contains(combined, "network is unreachable") {
		return ProvisionOutcome{
			Kind:      OutcomePreSubmitError,
			Hardware:  targetDisplay,
			Code:      "PRE_SUBMIT",
			Message:   fmt.Sprintf("申请 %s 前网络连接失败，未向云端重复提交，请检查网络后重试", targetDisplay),
			RawDetail: raw,
		}
	}
	return ProvisionOutcome{
		Kind:      OutcomeTransientError,
		Hardware:  targetDisplay,
		Code:      fmt.Sprintf("ERR_%d", exitCode),
		Message:   fmt.Sprintf("申请 %s 异常中断（退出码 %d），结果待核实以防云端已开机", targetDisplay, exitCode),
		RawDetail: raw,
	}
}

func QueueTargetsSummary(targets []AcceleratorOption) string {
	parts := make([]string, 0, len(targets))
	for _, t := range targets {
		parts = append(parts, t.ShortChipLabel())
	}
	return strings.Join(parts, " → ")
}
