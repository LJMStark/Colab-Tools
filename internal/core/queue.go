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
)

var (
	QueuePreSubmitRetryDelays     = []time.Duration{15 * time.Second, 45 * time.Second}
	QueueUncertainReconcileDelays = []time.Duration{0, 30 * time.Second, 90 * time.Second}
)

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
	return writeJSONAtomic(path, ".pending_provision-*.tmp", items, true)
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
	return DefaultFallbackTargetWithAllowed(excluding, tier.QueueableAccelerators())
}

func DefaultFallbackTargetWithAllowed(excluding, allowed []AcceleratorOption) AcceleratorOption {
	if len(allowed) == 1 && allowed[0] == AccT4 {
		return AccT4
	}
	candidates := EligibleFallbackTargetsWithAllowed(excluding, allowed)
	for _, pref := range []AcceleratorOption{AccL4, AccT4} {
		if slices.Contains(candidates, pref) {
			return pref
		}
	}
	// Never pick high-cost cards (H100/G4/A100) as a fallback when L4/T4 are already present or excluded.
	for _, pref := range []AcceleratorOption{AccT4, AccL4} {
		if slices.Contains(allowed, pref) {
			return pref
		}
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

var (
	standardQueueWindows   = [][2]float64{{30, 60}, {60, 90}, {90, 180}}
	persistentQueueWindows = [][2]float64{{30, 60}, {60, 90}, {90, 180}, {240, 360}}
)

// NextQueueDelay computes bounded uniform sprint/standard backoff delay (30-60s -> 60-90s -> 90-180s),
// returning (0, false) when attempt caps or total wait budget (including one full provision attempt) are exhausted.
func NextQueueDelay(completedAttempts int, startedAt, now time.Time, unitRandom float64) (time.Duration, bool) {
	return NextQueueDelayForMode(completedAttempts, startedAt, now, unitRandom, false, 0)
}

// NextQueueDelayForMode 根据标准模式或持续守候模式计算下一轮排队退避时间。
// 前两轮自动冲刺（30-60s / 60-90s），第 3 轮后 90-180s；持续守候第 4 轮起进入 4-6 分钟区间。
// 休眠唤醒后只检查实际总经过时长 elapsed，不补发积压请求。
func NextQueueDelayForMode(completedAttempts int, startedAt, now time.Time, unitRandom float64, persistent bool, maxHours int) (time.Duration, bool) {
	if completedAttempts < 1 || (!persistent && completedAttempts >= QueueMaxAttempts) {
		return 0, false
	}
	windows, maxWait := standardQueueWindows, QueueMaxTotalWait
	if persistent {
		windows = persistentQueueWindows
		maxWait = time.Duration(clampInt(maxHours, 1, 24)) * time.Hour
	}
	w := windows[min(completedAttempts-1, len(windows)-1)]
	r := min(1.0, max(0.0, unitRandom))
	delaySec := math.Round(w[0] + r*(w[1]-w[0]))
	elapsed := max(0.0, now.Sub(startedAt).Seconds())
	if elapsed+delaySec+QueueMinProvisionBudget.Seconds() > maxWait.Seconds() {
		return 0, false
	}
	return time.Duration(delaySec) * time.Second, true
}

// InterTargetDelay returns a 5-10s uniform pause between distinct targets or high-RAM -> standard-RAM fallback within one round.
func InterTargetDelay(unitRandom float64) time.Duration {
	r := min(1.0, max(0.0, unitRandom))
	return time.Duration(math.Round(5.0+r*5.0)) * time.Second
}

func compileHTTPStatusRe(codes, phrases string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:http(?:/[0-9.]+)?\s+|status(?:\s+code)?[:=\s]+|\()` + codes + `\b|` + phrases)
}

var (
	retryAfterSecRe = regexp.MustCompile(`(?i)['"]?retry-after['"]?\s*[:=]\s*['"]?(\d+)['"]?`)
	http429Re       = compileHTTPStatusRe(`429`, `\b429\s+too\s+many`)
	http401403Re    = compileHTTPStatusRe(`(?:401|403)`, `\b401\s+unauthorized\b|\b403\s+forbidden\b`)
	http412Re       = compileHTTPStatusRe(`412`, `\b412\s+precondition\b`)
	http400Re       = compileHTTPStatusRe(`400`, `\b400\s+bad\s+request\b`)
	http502504Re    = compileHTTPStatusRe(`(?:502|504)`, `\b502\s+bad\s+gateway\b|\b504\s+gateway\s+timeout\b`)
	http503Re       = compileHTTPStatusRe(`503`, `\b503\s+service\s+unavailable\b`)
	word502Re       = regexp.MustCompile(`(?i)\b502\b`)
	word504Re       = regexp.MustCompile(`(?i)\b504\b`)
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
	isCLINotice := func(ln string) bool {
		low := strings.ToLower(ln)
		return strings.HasPrefix(low, "[colab] creating session") ||
			strings.HasPrefix(low, "[colab] a new version") ||
			strings.HasPrefix(low, "[colab] new version") ||
			(strings.HasPrefix(low, "[colab] ") && containsAny(low, "upgrade", "update", "pipx", "uv tool"))
	}
	pick := func(raw string) string {
		lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			ln := strings.TrimSpace(lines[i])
			if ln == "" || strings.HasPrefix(ln, "Traceback ") || strings.HasPrefix(ln, "File \"") || isCLINotice(ln) {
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

type provisionFailureRule struct {
	re       *regexp.Regexp
	keywords []string
	kind     ProvisionOutcomeKind
	code     string
	msg      string
	withTgt  bool
}

var provisionFailureRules = []provisionFailureRule{
	{http412Re, []string{"precondition failed", "too many assignments", "allocation refused"}, OutcomePrecondition412, "412", "当前账号已有运行中的算力实例，达到上限（未新开实例）。可点右侧先关闭旧实例。", true},
	{http400Re, []string{"backend rejected accelerator", "not have quota or entitlement", "bad request"}, OutcomeUnsupportedTier400, "400", "当前账号暂无 %s 配额（未扣费），将自动改试下一张卡。", true},
	// Explicit capacity exhaustion: server definitively rejected allocation (0 VMs created).
	{http503Re, []string{"service unavailable", "insufficient capacity", "cannot connect to gpu backend"}, OutcomeCapacity503, "503", "%s 暂时没货（未扣费），将自动改试下一张卡。", true},
	// Provable proxy failure before reaching Google: stop immediately and guide user (never silently bypass proxy).
	{nil, []string{"proxyerror", "cannot connect to proxy", "unable to connect to proxy", "tunnel connection failed", "missing dependencies for socks", "sockshttpconnectionpool", "sockshttpsconnectionpool"}, OutcomePreSubmitError, "PROXY_ERROR", "连不上你设置的开机代理（未扣费）。请点「检查代理」修改或清空后重试。", false},
	// Provable pre-submit network failure (DNS / refused / connect timeout before request delivery).
	{nil, []string{"failed to resolve", "nodename nor servname", "name or service not known", "temporary failure in name resolution", "connection refused", "connecttimeout", "connect timed out", "network is unreachable"}, OutcomePreSubmitError, "PRE_SUBMIT", "申请 %s 前网络连接失败（未扣费），请检查本机网络后重试。", true},
}

// ClassifyProvisionFailure classifies a failed `colab new` run against real google-colab-cli 0.8.x outputs.
// Strictly separates definite capacity rejections (503) from uncertain outcomes (TIMEOUT/ReadTimeout/502/504/post-submit disconnect)
// and provable pre-submit transport/proxy errors so unknown outcomes never blindly fire a duplicate allocation.
func ClassifyProvisionFailure(exitCode int, timedOut bool, stdout, stderr, targetDisplay string) ProvisionOutcome {
	raw := SanitizeRawErrorSnippet(stdout, stderr)
	mkOutcome := func(kind ProvisionOutcomeKind, code, msg string) ProvisionOutcome {
		return ProvisionOutcome{Kind: kind, Hardware: targetDisplay, Code: code, Message: msg, RawDetail: raw}
	}
	if timedOut {
		return mkOutcome(OutcomeUncertain, "TIMEOUT", fmt.Sprintf("申请 %s 等待超时，正在确认云端是否已开机（防止重复扣费）。", targetDisplay))
	}
	cleaned := stripSessionBannerLines(stderr) + "\n" + stripSessionBannerLines(stdout)
	combined := strings.ToLower(cleaned)
	if containsAny(combined, "abusive", "blocked from accessing") {
		return mkOutcome(OutcomeRateLimited, "ABUSE_BLOCK", "Google 暂时限制了申请请求（未新扣费），自动暂停 15 分钟保护账号。")
	}
	if http429Re.MatchString(cleaned) || containsAny(combined, "too many requests", "rate limit") {
		ra := ParseRetryAfterDuration(cleaned)
		waitMin := int(QueueCircuitBreakerCooldown.Minutes())
		if ra > QueueCircuitBreakerCooldown {
			waitMin = max(waitMin, int(math.Ceil(ra.Minutes())))
		}
		out := mkOutcome(OutcomeRateLimited, "429", fmt.Sprintf("请求较频繁（未新扣费），自动暂停约 %d 分钟保护账号。", waitMin))
		out.RetryAfter = ra
		return out
	}
	if http401403Re.MatchString(cleaned) || containsAny(combined, "unauthorized", "forbidden", "invalid_grant", "reauthenticate", "to authorize colab-cli", "no valid default credentials") {
		return mkOutcome(OutcomeAuthError, "AUTH", "Google 登录已过期（未扣费），请点「重新授权」登录后再开机。")
	}
	// Uncertain delivery outcomes MUST be checked before generic 400/503 matching so timeouts/disconnects
	// are never misclassified as safe-to-retry rejections.
	if http502504Re.MatchString(cleaned) || containsAny(combined, "readtimeout", "read timed out", "bad gateway", "gateway timeout", "remotedisconnected", "remote end closed connection", "connection reset by peer", "broken pipe", "unexpected eof") {
		code := "UNCERTAIN"
		switch {
		case containsAny(combined, "readtimeout", "read timed out"):
			code = "READ_TIMEOUT"
		case strings.Contains(combined, "bad gateway") || word502Re.MatchString(cleaned):
			code = "502"
		case strings.Contains(combined, "gateway timeout") || word504Re.MatchString(cleaned):
			code = "504"
		}
		return mkOutcome(OutcomeUncertain, code, fmt.Sprintf("申请 %s 时连接中断，请点「确认状态」核实是否已开机（防重复扣费）。", targetDisplay))
	}
	for _, rule := range provisionFailureRules {
		if (rule.re != nil && rule.re.MatchString(cleaned)) || containsAny(combined, rule.keywords...) {
			msg := rule.msg
			if rule.withTgt {
				msg = fmt.Sprintf(msg, targetDisplay)
			}
			return mkOutcome(rule.kind, rule.code, msg)
		}
	}
	return mkOutcome(OutcomeTransientError, fmt.Sprintf("ERR_%d", exitCode), fmt.Sprintf("申请 %s 异常退出，请点「确认状态」核实云端是否已开机。", targetDisplay))
}

func QueueTargetsSummary(targets []AcceleratorOption) string {
	parts := make([]string, 0, len(targets))
	for _, t := range targets {
		parts = append(parts, t.ShortChipLabel())
	}
	return strings.Join(parts, " → ")
}
