package colab

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/runner"
	"github.com/LJMStark/Colab-Tools/internal/vault"
)

type UsageSnapshot struct {
	Balance              float64
	RatePerHour          float64
	ActiveAssignments    int
	EligibleAccelerators []core.AcceleratorOption
	EligibleKnown        bool
}

type WhoamiInfo struct {
	Provider  string
	Email     string
	ExpiresIn string
}

type RemoteTelemetry struct {
	GPUName            string
	VRAMUsedMB         int
	VRAMTotalMB        int
	RAMUsedMB          int
	RAMTotalMB         int
	GPUUtil            *int
	CPUUtil            *int
	CUDAProcessCount   int
	PublicURL          string
	DisplayUIURL       string
	ModelFile          string
	ModelAlias         string
	ContextLimit       int
	KVQuant            string
	Healthy            bool
	UptimeSeconds      int
	StatusPayload      *core.WorkloadStatusPayload
	StatusAgeSeconds   *int
	ComfyQueue         *core.ComfyQueueSummary
	DetectedWebPort    *int
	DeployAlive        bool
	RenderedVideoCount int
	SessionNewVideos   *int
	SessionOutputs     []core.SessionVideoOutput
	DriveMounted       *bool
	EffectiveOutputDir string
	TempOutputVideos   *int
}

var ErrSessionParseFailed = errors.New("colab sessions 输出格式异常，已保留上次状态防止误判离线")

type ProvisionRoundResult struct {
	Outcome           core.ProvisionOutcome
	UnsupportedValues map[string]bool
	UsedStandardRAM   bool
	AllocatedOption   core.AcceleratorOption
}

type ProvisionOptions struct {
	OverrideTargets      []core.ProbeTarget
	Deadline             *time.Time
	InterTargetDelay     func() time.Duration
	OnProgress           func(string)
	ProxyURL             string
	StepTimeout          time.Duration
	MinBudget            time.Duration
	PreSubmitRetryDelays []time.Duration
	BeforeAttempt        func(target core.ProbeTarget, highMem bool) error
	OnDefiniteNoAlloc    func()
}

type OAuthSessionTicket struct {
	AuthURL         string
	CodeVerifier    string
	ColabPythonPath string
}

type Engine struct {
	Runner runner.Runner
	Vault  *vault.Vault

	colabPathMu     sync.RWMutex
	colabPath       string
	colabPathRunner runner.Runner
}

func (e *Engine) InvalidateColabPathCache() {
	e.colabPathMu.Lock()
	defer e.colabPathMu.Unlock()
	e.colabPath = ""
	e.colabPathRunner = nil
}

func (e *Engine) cachedColabPath(ctx context.Context, r runner.Runner) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// Runner implementations normally use pointers. Non-comparable value
	// implementations remain usable, but cannot safely share cached paths.
	cacheable := reflect.ValueOf(r).Comparable()
	e.colabPathMu.RLock()
	if cacheable && e.colabPathRunner == r && e.colabPath != "" {
		cached := e.colabPath
		e.colabPathMu.RUnlock()
		return cached, nil
	}
	e.colabPathMu.RUnlock()
	e.colabPathMu.Lock()
	defer e.colabPathMu.Unlock()
	if cacheable && e.colabPathRunner == r && e.colabPath != "" {
		return e.colabPath, nil
	}
	found, err := runner.LookPathContext(ctx, r, "colab")
	if err != nil {
		return "", err
	}
	if !path.IsAbs(found) || strings.ContainsAny(found, "\r\n") {
		return "", errors.New("工具定位未返回单个绝对路径")
	}
	e.colabPath, e.colabPathRunner = found, r
	return found, nil
}

func NewEngine(r runner.Runner, v *vault.Vault) *Engine {
	if r == nil {
		r = runner.NewOSRunner()
	}
	if v == nil {
		v = vault.New(nil)
	}
	return &Engine{Runner: r, Vault: v}
}

// AuthArgs selects the same account and private session file for every official CLI entry point.
func AuthArgs(ctx context.Context, profile core.AccountProfile) ([]string, error) {
	switch profile.AuthMode {
	case core.AuthIsolatedVaultADC:
		args := []string{"--auth=adc"}
		if cfg := profile.IsolatedConfigFilePath(); cfg != "" {
			if err := vault.EnsurePrivateDir(filepath.Dir(cfg)); err != nil {
				return nil, err
			}
			cfg, err := runner.CLIPath(ctx, cfg)
			if err != nil {
				return nil, err
			}
			args = append(args, "--config", cfg)
		}
		return args, nil
	case core.AuthSystemDefaultOAuth2, "":
		return []string{"--auth=oauth2"}, nil
	default:
		return nil, fmt.Errorf("无法识别账号认证模式 %q，已拒绝回退至系统默认账号", profile.AuthMode)
	}
}

func (e *Engine) RunColab(ctx context.Context, profile core.AccountProfile, subArgs []string, stdin string, timeout time.Duration) runner.Result {
	return e.RunColabWithEnv(ctx, profile, subArgs, stdin, timeout, nil)
}

func (e *Engine) RunColabWithEnv(ctx context.Context, profile core.AccountProfile, subArgs []string, stdin string, timeout time.Duration, extraEnv map[string]string) runner.Result {
	prefix, err := AuthArgs(ctx, profile)
	if err != nil {
		return runner.Result{ExitCode: -1, Stderr: err.Error()}
	}
	cliArgs := append(prefix, subArgs...)
	r := e.Runner
	colabPath, err := e.cachedColabPath(ctx, r)
	if err != nil {
		return runner.Result{ExitCode: -1, Stderr: fmt.Sprintf("定位官方 Colab 工具失败：%v", err), TimedOut: errors.Is(err, context.DeadlineExceeded), Canceled: errors.Is(err, context.Canceled)}
	}

	execWithEnv := func(env map[string]string) runner.Result {
		opts := runner.RunOptions{Stdin: stdin, ExtraEnv: env, Timeout: timeout}
		run := func(cliPath string) runner.Result {
			allArgs := append([]string{cliPath}, cliArgs...)
			escaped := make([]string, len(allArgs))
			for i, a := range allArgs {
				escaped[i] = runner.ShellEscapePOSIX(a)
			}
			return r.RunShell(ctx, strings.Join(escaped, " "), opts)
		}
		res := run(colabPath)
		if (res.ExitCode != 127 && res.ExitCode != 126) || res.TimedOut || res.Canceled || ctx.Err() != nil {
			return res
		}
		e.colabPathMu.Lock()
		if reflect.ValueOf(r).Comparable() && e.colabPathRunner == r && e.colabPath == colabPath {
			e.colabPath = ""
			e.colabPathRunner = nil
		}
		e.colabPathMu.Unlock()
		newPath, err := e.cachedColabPath(ctx, r)
		if err != nil {
			return runner.Result{ExitCode: -1, Stderr: fmt.Sprintf("重新定位官方 Colab 工具失败：%v", err), TimedOut: errors.Is(err, context.DeadlineExceeded), Canceled: errors.Is(err, context.Canceled)}
		}
		if newPath != colabPath {
			return run(newPath)
		}
		return res
	}

	mergeEnv := func(adcPath string) map[string]string {
		if len(extraEnv) == 0 && adcPath == "" {
			return nil
		}
		merged := make(map[string]string, len(extraEnv)+1)
		for k, v := range extraEnv {
			merged[k] = v
		}
		if adcPath != "" {
			merged["GOOGLE_APPLICATION_CREDENTIALS"] = adcPath
		}
		return merged
	}

	if profile.AuthMode != core.AuthIsolatedVaultADC {
		return execWithEnv(mergeEnv(""))
	}
	var res runner.Result
	err = e.Vault.WithEphemeralADCFile(profile.ID, func(adcPath string) error {
		res = execWithEnv(mergeEnv(adcPath))
		return nil
	})
	if err != nil {
		return runner.Result{ExitCode: -1, Stderr: err.Error()}
	}
	return res
}

// BuildProvisionEnv returns process-scoped environment variables injected exclusively into `colab new`.
// Always disables CLI internal multi-retry and aligns request timeout; optionally routes provision requests
// through a fixed user-configured proxy while keeping loopback addresses bypassed.
func BuildProvisionEnv(proxyURL string) map[string]string {
	env := map[string]string{
		"COLAB_CLI_ASSIGN_RETRIES":  "0",
		"COLAB_CLI_REQUEST_TIMEOUT": strconv.Itoa(core.QueueProvisionHTTPTimeoutSec),
	}
	p := strings.TrimSpace(proxyURL)
	if p == "" {
		return env
	}
	env["HTTP_PROXY"] = p
	env["HTTPS_PROXY"] = p
	env["http_proxy"] = p
	env["https_proxy"] = p
	env["ALL_PROXY"] = p
	env["all_proxy"] = p

	// Strictly bypass only loopback so host NO_PROXY wildcards (e.g. `.google.com` or `*`)
	// cannot silently override the user's explicit provision proxy.
	const loopbackOnly = "localhost,127.0.0.1,::1"
	env["NO_PROXY"] = loopbackOnly
	env["no_proxy"] = loopbackOnly
	return env
}

// Strict official CLI output parsers

func ParseWhoami(stdout string) (*WhoamiInfo, bool) {
	var provider, email, expires string
	for _, raw := range strings.Split(runner.StripCR(stdout), "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case strings.HasPrefix(line, "Auth provider:"):
			provider = strings.TrimSpace(strings.TrimPrefix(line, "Auth provider:"))
		case strings.HasPrefix(line, "Email:"):
			email = strings.TrimSpace(strings.TrimPrefix(line, "Email:"))
		case strings.HasPrefix(line, "Expires in:"):
			expires = strings.TrimSpace(strings.TrimPrefix(line, "Expires in:"))
		}
	}
	if email == "" || !strings.Contains(email, "@") {
		return nil, false
	}
	return &WhoamiInfo{Provider: provider, Email: email, ExpiresIn: expires}, true
}

func ParseUsage(stdout string) (*UsageSnapshot, bool) {
	var bal, rate *float64
	var active *int
	for _, raw := range strings.Split(runner.StripCR(stdout), "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case strings.HasPrefix(line, "Current balance:"):
			num := strings.TrimSpace(strings.ReplaceAll(strings.TrimPrefix(line, "Current balance:"), "compute units", ""))
			if v, err := strconv.ParseFloat(num, 64); err == nil {
				bal = &v
			}
		case strings.HasPrefix(line, "Usage rate:"):
			num := strings.TrimSpace(strings.ReplaceAll(strings.TrimPrefix(line, "Usage rate:"), "/hr", ""))
			if v, err := strconv.ParseFloat(num, 64); err == nil {
				rate = &v
			}
		case strings.HasPrefix(line, "Active assignments:"):
			num := strings.TrimSpace(strings.TrimPrefix(line, "Active assignments:"))
			if v, err := strconv.Atoi(num); err == nil {
				active = &v
			}
		}
	}
	if bal == nil || rate == nil || active == nil {
		return nil, false
	}
	return &UsageSnapshot{Balance: *bal, RatePerHour: *rate, ActiveAssignments: *active}, true
}

func isExplicitEmptySessionsLine(lower string) bool {
	if strings.Contains(lower, "no active sessions") || strings.Contains(lower, "no sessions") {
		return true
	}
	return lower == "0 active sessions" ||
		strings.HasPrefix(lower, "0 active ") ||
		strings.Contains(lower, ": 0 active") ||
		strings.Contains(lower, "(0 active")
}

func isSessionHeaderOrDecorLine(lower string) bool {
	if lower == "" {
		return true
	}
	if strings.HasPrefix(lower, "active sessions:") ||
		strings.HasPrefix(lower, "sessions:") ||
		strings.HasPrefix(lower, "hint:") ||
		strings.HasPrefix(lower, "tip:") ||
		(strings.HasPrefix(lower, "[colab] pruned ") && !strings.Contains(lower, "|")) {
		return true
	}
	return strings.Trim(lower, "-=_ ") == ""
}

// ParseSessionsStrict parses `colab sessions` output and returns ErrSessionParseFailed if any
// unrecognized/malformed non-header line appears (preventing partial/truncated output from being treated as offline).
func ParseSessionsStrict(stdout string) ([]core.ColabSessionItem, error) {
	var items []core.ColabSessionItem
	unrecognized := 0
	firstUnrecognized := ""

	for _, raw := range strings.Split(runner.StripCR(stdout), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if isExplicitEmptySessionsLine(lower) || isSessionHeaderOrDecorLine(lower) {
			continue
		}
		if !strings.HasPrefix(line, "[") || !strings.Contains(line, "| Hardware:") {
			unrecognized++
			if firstUnrecognized == "" {
				firstUnrecognized = line
			}
			continue
		}
		closeIdx := strings.Index(line, "]")
		if closeIdx <= 1 {
			unrecognized++
			if firstUnrecognized == "" {
				firstUnrecognized = line
			}
			continue
		}
		name := line[1:closeIdx]
		rest := strings.TrimSpace(line[closeIdx+1:])
		parts := strings.Split(rest, "|")
		if len(parts) < 2 {
			unrecognized++
			if firstUnrecognized == "" {
				firstUnrecognized = line
			}
			continue
		}
		endpoint := strings.TrimSpace(parts[0])
		if endpoint == "" {
			unrecognized++
			if firstUnrecognized == "" {
				firstUnrecognized = line
			}
			continue
		}
		hw := ""
		shape := "Standard"
		variant := "DEFAULT"
		for _, p := range parts[1:] {
			p = strings.TrimSpace(p)
			switch {
			case strings.HasPrefix(p, "Hardware:"):
				hw = strings.TrimSpace(strings.TrimPrefix(p, "Hardware:"))
			case strings.HasPrefix(p, "Shape:"):
				shape = strings.TrimSpace(strings.TrimPrefix(p, "Shape:"))
			case strings.HasPrefix(p, "Variant:"):
				variant = strings.TrimSpace(strings.TrimPrefix(p, "Variant:"))
			}
		}
		if hw == "" {
			unrecognized++
			if firstUnrecognized == "" {
				firstUnrecognized = line
			}
			continue
		}
		items = append(items, core.ColabSessionItem{
			Name:     name,
			Endpoint: endpoint,
			Hardware: hw,
			Shape:    shape,
			Variant:  variant,
			IsOrphan: name == "?",
		})
	}
	if unrecognized > 0 {
		if len(firstUnrecognized) > 120 {
			firstUnrecognized = firstUnrecognized[:120] + "…"
		}
		return nil, fmt.Errorf("%w（%s）", ErrSessionParseFailed, firstUnrecognized)
	}
	return items, nil
}

func (e *Engine) Whoami(ctx context.Context, profile core.AccountProfile) (*WhoamiInfo, bool) {
	r := e.RunColab(ctx, profile, []string{"whoami"}, "", 20*time.Second)
	if r.ExitCode != 0 {
		return nil, false
	}
	return ParseWhoami(r.Stdout)
}

// ParseUsageEligibleAccelerators extracts server-reported eligibleGpus/eligibleTpus
// from `colab --logtostderr usage` stderr output while ignoring all other debug lines.
func ParseUsageEligibleAccelerators(stderr string) []core.AcceleratorOption {
	elig, _ := ParseUsageEligibleAcceleratorsWithKnown(stderr)
	return elig
}

// ParseUsageEligibleAcceleratorsWithKnown distinguishes "fields present (possibly empty)" from "fields absent".
func ParseUsageEligibleAcceleratorsWithKnown(stderr string) ([]core.AcceleratorOption, bool) {
	cleaned := runner.StripCR(stderr)
	// First try scanning from the last "Response Body:" marker (handles both single-line and multi-line JSON).
	candidates := []string{}
	if idx := strings.LastIndex(cleaned, "Response Body:"); idx >= 0 {
		candidates = append(candidates, cleaned[idx+len("Response Body:"):])
	}
	for _, raw := range strings.Split(cleaned, "\n") {
		line := strings.TrimSpace(raw)
		if strings.Contains(line, "eligibleGpus") || strings.Contains(line, "eligibleTpus") {
			candidates = append(candidates, line)
		}
	}
	for _, cand := range candidates {
		start := strings.Index(cand, "{")
		if start < 0 {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(cand[start:]))
		var rawMap map[string]json.RawMessage
		if err := dec.Decode(&rawMap); err != nil {
			continue
		}
		rawGPUs, hasGPUs := rawMap["eligibleGpus"]
		rawTPUs, hasTPUs := rawMap["eligibleTpus"]
		if !hasGPUs && !hasTPUs {
			continue
		}
		var gpus, tpus []string
		if hasGPUs {
			_ = json.Unmarshal(rawGPUs, &gpus)
		}
		if hasTPUs {
			_ = json.Unmarshal(rawTPUs, &tpus)
		}
		combined := make([]string, 0, len(gpus)+len(tpus))
		combined = append(combined, gpus...)
		combined = append(combined, tpus...)
		return core.NormalizeEligibleAccelerators(combined), true
	}
	return nil, false
}

var sensitiveQueryRegex = regexp.MustCompile(`(?i)([?&](?:colab-runtime-proxy-token|access_token|proxy[_-]?token|token|auth|key|secret|sig)=[^&\s'"\)\]]+)`)

// SanitizeCLIErrorOutput strips verbose debug/header lines and query-string secrets
// (including Authorization Bearer tokens and colab-runtime-proxy-token) before surfacing errors.
func SanitizeCLIErrorOutput(raw string) string {
	var clean []string
	for _, line := range strings.Split(runner.StripCR(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)
		if strings.Contains(lower, "authorization") ||
			strings.Contains(lower, "bearer ") ||
			strings.Contains(lower, "request headers:") ||
			strings.Contains(lower, "response headers:") ||
			strings.Contains(lower, "x-goog-") ||
			strings.Contains(lower, "cookie") ||
			strings.Contains(lower, "colab-runtime-proxy-token") ||
			strings.Contains(trimmed, " - DEBUG - ") ||
			strings.Contains(trimmed, " - INFO - ") ||
			strings.HasPrefix(trimmed, ")]}'") {
			continue
		}
		trimmed = sensitiveQueryRegex.ReplaceAllString(trimmed, "")
		if trimmed != "" {
			clean = append(clean, trimmed)
		}
	}
	return strings.TrimSpace(strings.Join(clean, "\n"))
}

func hasExplicitEmptySessionsOutput(stdout string) bool {
	for _, raw := range strings.Split(runner.StripCR(stdout), "\n") {
		lower := strings.ToLower(strings.TrimSpace(raw))
		if lower != "" && isExplicitEmptySessionsLine(lower) {
			return true
		}
	}
	return false
}

func hasSessionAuthOrFatalHint(stdout, stderr string) bool {
	combined := strings.ToLower(stderr + "\n" + stdout)
	for _, kw := range []string{
		"to authorize colab-cli",
		"could not read the oauth token",
		"no valid default credentials",
		"could not automatically determine credentials",
		"default credentials were not found",
		"failed to refresh",
		"refresherror",
		"token has been expired",
		"authentication failed",
		"unable to authenticate",
		"invalid_grant",
		"reauthenticate",
		"unauthorized",
		"401 ",
		"403 ",
		"forbidden",
		"traceback (most recent call last)",
	} {
		if strings.Contains(combined, kw) {
			return true
		}
	}
	return false
}

// FetchSessions strictly queries `colab sessions` independently from `colab usage`.
// Guards against empty stdout, header-only output, or CLI 0.8.0 swallowing auth errors as an empty list.
func (e *Engine) FetchSessions(ctx context.Context, profile core.AccountProfile) ([]core.ColabSessionItem, error) {
	s := e.RunColab(ctx, profile, []string{"sessions"}, "", 25*time.Second)
	if s.Canceled || ctx.Err() != nil {
		return nil, errors.New("会话查询已取消")
	}
	if s.TimedOut {
		return nil, errors.New("查询云端运行中机器超时")
	}
	if s.ExitCode != 0 {
		errTxt := SanitizeCLIErrorOutput(s.Stderr)
		if errTxt == "" {
			errTxt = SanitizeCLIErrorOutput(s.Stdout)
		}
		if errTxt == "" {
			errTxt = "colab sessions 查询失败"
		}
		return nil, errors.New(errTxt)
	}
	if hasSessionAuthOrFatalHint(s.Stdout, s.Stderr) {
		errTxt := SanitizeCLIErrorOutput(s.Stderr)
		if errTxt == "" {
			errTxt = SanitizeCLIErrorOutput(s.Stdout)
		}
		if errTxt == "" {
			errTxt = "账号授权异常，无法确认云端会话列表"
		}
		return nil, errors.New(errTxt)
	}
	sessions, parseErr := ParseSessionsStrict(s.Stdout)
	if parseErr != nil {
		return nil, parseErr
	}
	if len(sessions) == 0 && !hasExplicitEmptySessionsOutput(s.Stdout) {
		return nil, fmt.Errorf("%w（返回为空或仅有表头，未确认当前无运行中机器）", ErrSessionParseFailed)
	}
	return sessions, nil
}

func (e *Engine) FetchUsageAndSessions(ctx context.Context, profile core.AccountProfile) (*UsageSnapshot, []core.ColabSessionItem, error) {
	u := e.RunColab(ctx, profile, []string{"--logtostderr", "usage"}, "", 25*time.Second)
	usage, ok := ParseUsage(u.Stdout)
	if (u.ExitCode != 0 || !ok) && strings.Contains(strings.ToLower(u.Stderr), "no such option") {
		u = e.RunColab(ctx, profile, []string{"usage"}, "", 25*time.Second)
		usage, ok = ParseUsage(u.Stdout)
	}
	if u.ExitCode != 0 || !ok {
		errTxt := SanitizeCLIErrorOutput(u.Stderr)
		if errTxt == "" {
			errTxt = SanitizeCLIErrorOutput(u.Stdout)
		}
		if errTxt == "" {
			errTxt = "查询账号点数失败"
		}
		return nil, nil, errors.New(errTxt)
	}
	if elig, known := ParseUsageEligibleAcceleratorsWithKnown(u.Stderr); known {
		usage.EligibleAccelerators = elig
		usage.EligibleKnown = true
	}
	sessions, err := e.FetchSessions(ctx, profile)
	if err != nil {
		return usage, nil, err
	}
	return usage, sessions, nil
}

func (e *Engine) FetchRemoteTelemetry(ctx context.Context, profile core.AccountProfile) *RemoteTelemetry {
	port := profile.RemoteServicePort
	py := fmt.Sprintf(`import os, subprocess, json, pathlib, time, urllib.request, re
def sh(cmd):
    r = subprocess.run(["bash", "-c", cmd], text=True, capture_output=True)
    return r.stdout.strip()
def read_cpu():
    def sample():
        parts = pathlib.Path("/proc/stat").read_text().splitlines()[0].split()[1:]
        vals = [int(x) for x in parts[:8]]
        return vals[3] + vals[4], sum(vals)
    try:
        i1, t1 = sample()
        time.sleep(0.35)
        i2, t2 = sample()
        dt = t2 - t1
        if dt <= 0: return ""
        return str(max(0, min(100, int(round(100.0 * (dt - (i2 - i1)) / dt)))))
    except Exception:
        return ""
def http_get(url, timeout=2.0, max_bytes=32768):
    try:
        with urllib.request.urlopen(url, timeout=timeout) as resp:
            if 200 <= resp.status < 400:
                return resp.read(max_bytes).decode("utf-8", errors="ignore")
    except Exception:
        pass
    return ""
print("NV=" + sh("nvidia-smi --query-gpu=name,memory.used,memory.total,utilization.gpu --format=csv,noheader,nounits 2>/dev/null | head -1 || true"))
print("CUDA_PROCS=" + sh("nvidia-smi --query-compute-apps=pid --format=csv,noheader 2>/dev/null | grep -c '[0-9]' || true"))
print("CPU=" + read_cpu())
def read_mem():
    try:
        info = {}
        for ln in pathlib.Path("/proc/meminfo").read_text().splitlines():
            p = ln.split()
            if len(p) >= 2:
                info[p[0].rstrip(":")] = int(p[1])
        tot = info.get("MemTotal", 0)
        avail = info.get("MemAvailable", info.get("MemFree", 0))
        if tot > 0:
            used = max(0, tot - avail)
            return f"{used // 1024},{tot // 1024}"
    except Exception:
        pass
    return ""
print("MEM=" + read_mem())
print("URL=" + sh("cat /tmp/public_url.txt 2>/dev/null || true"))
print("UPTIME=" + sh("awk '{print int($1)}' /proc/uptime 2>/dev/null || echo 0"))
status_p = pathlib.Path("/tmp/colab-tools-status.json")
if status_p.exists():
    try:
        print("STATUS_AGE=" + str(max(0, int(time.time() - status_p.stat().st_mtime))))
    except Exception:
        pass
    raw_s = status_p.read_text(errors="ignore").strip().replace("\n", " ")
    if raw_s:
        print("STATUS_JSON=" + raw_s)
health_ok = False
comfy_port = 0
if http_get("http://127.0.0.1:%d/health"):
    health_ok = True
for cp in ([%d] if %d == 8188 else [%d, 8188]):
    cq = http_get(f"http://127.0.0.1:{cp}/queue")
    if cq and "queue_running" in cq:
        print("COMFY_QUEUE=" + cq.replace("\n", " "))
        print(f"WEB_PORT={cp}")
        comfy_port = cp
        health_ok = True
        break
if not health_ok:
    for wp in ([%d] + [p for p in (7860, 8188) if p != %d]):
        if http_get(f"http://127.0.0.1:{wp}/", timeout=1.2):
            print(f"WEB_PORT={wp}")
            health_ok = True
            break
print("HEALTH=" + ("ok" if health_ok else ""))
deploy_alive = False
pid_p = pathlib.Path("/tmp/colab-tools-deploy.pid")
if pid_p.exists():
    try:
        dpid = int(pid_p.read_text().strip())
        cmd_p = pathlib.Path(f"/proc/{dpid}/cmdline")
        stat_p = pathlib.Path(f"/proc/{dpid}/stat")
        if cmd_p.exists() and "colab-tools-deploy.sh" in cmd_p.read_bytes().decode("utf-8", errors="ignore"):
            st_txt = stat_p.read_text(errors="ignore") if stat_p.exists() else ""
            if ") Z " not in st_txt:
                deploy_alive = True
    except Exception:
        pass
print("DEPLOY_ALIVE=" + ("1" if deploy_alive else "0"))
drive_mounted = pathlib.Path("/content/drive/MyDrive").is_dir()
print("DRIVE_MOUNTED=" + ("1" if drive_mounted else "0"))
video_exts = (".mp4", ".webm", ".mov", ".mkv", ".gif")
def scan_temp_videos(roots, max_files=2000):
    cnt = 0
    seen = 0
    had_err = False
    truncated = False
    for r in roots:
        rp = pathlib.Path(r)
        if not rp.is_dir():
            continue
        def _on_err(_e):
            nonlocal had_err
            had_err = True
        for cur_root, dirs, files in os.walk(rp, topdown=True, onerror=_on_err, followlinks=False):
            dirs[:] = [d for d in dirs if not d.startswith(".")]
            for fn in files:
                seen += 1
                if seen > max_files:
                    truncated = True
                    break
                if fn.startswith("."):
                    continue
                if fn.lower().endswith(video_exts):
                    cnt += 1
            if truncated:
                break
        if truncated:
            break
    if cnt > 0:
        return str(cnt)
    if had_err or truncated:
        return "unknown"
    return "0"
def count_videos_display(root_p, max_entries=400, max_depth=2):
    if not root_p.is_dir():
        return 0
    cnt = 0
    seen = 0
    base_parts = len(root_p.parts)
    for cur_root, dirs, files in os.walk(root_p, topdown=True, followlinks=False):
        depth = len(pathlib.Path(cur_root).parts) - base_parts
        if depth >= max_depth:
            dirs[:] = []
        else:
            dirs[:] = [d for d in dirs if not d.startswith(".")]
        for fn in files:
            seen += 1
            if seen > max_entries:
                return cnt
            if fn.startswith("."):
                continue
            if fn.lower().endswith(video_exts):
                cnt += 1
    return cnt
temp_out_val = scan_temp_videos(["/content/output", "/content/ComfyUI/output"])
print(f"TEMP_OUT_VIDEOS={temp_out_val}")
out_count = 0
eff_out_dir = ""
active_out_p = pathlib.Path("/tmp/colab-tools-output-dir.txt")
if active_out_p.is_file():
    try:
        recorded_out = active_out_p.read_text(encoding="utf-8", errors="ignore").strip()
        if recorded_out and pathlib.Path(recorded_out).is_dir():
            eff_out_dir = recorded_out
            out_count = count_videos_display(pathlib.Path(recorded_out))
    except Exception:
        pass
if not eff_out_dir:
    cand_dirs = [%q, "/content/drive/MyDrive/ColabTools/outputs", "/content/output"] if drive_mounted else ["/content/output"]
    for odir in cand_dirs:
        if not odir:
            continue
        op = pathlib.Path(odir)
        if op.is_dir():
            if not eff_out_dir:
                eff_out_dir = odir
            c_num = count_videos_display(op)
            if c_num > 0:
                out_count = c_num
                eff_out_dir = odir
                break
print("EFFECTIVE_OUT_DIR=" + eff_out_dir)
print(f"OUT_VIDEOS={out_count}")
def is_file_saved_in_drive(fn, sub):
    if not drive_mounted or not eff_out_dir.startswith("/content/drive/"):
        return False
    base = pathlib.Path(eff_out_dir)
    fp = (base / sub / fn) if sub else (base / fn)
    try:
        return fp.is_file() and fp.stat().st_size > 0
    except Exception:
        return False
session_outputs = []
session_total_new = 0
seen_out_keys = set()
if comfy_port:
    hist_raw = http_get(f"http://127.0.0.1:{comfy_port}/history?max_items=50", timeout=2.5, max_bytes=524288)
    if hist_raw:
        try:
            hist_data = json.loads(hist_raw)
            if isinstance(hist_data, dict):
                collected = []
                for _pid, entry in hist_data.items():
                    if not isinstance(entry, dict):
                        continue
                    outs = entry.get("outputs") or {}
                    if not isinstance(outs, dict):
                        continue
                    for _nid, node_out in outs.items():
                        if not isinstance(node_out, dict):
                            continue
                        for key in ("videos", "gifs", "images"):
                            items = node_out.get(key)
                            if not isinstance(items, list):
                                continue
                            for it in items:
                                if not isinstance(it, dict):
                                    continue
                                fn = str(it.get("filename") or "").strip()
                                ftype = str(it.get("type") or "output").strip()
                                sub = str(it.get("subfolder") or "").strip()
                                if not fn or ftype != "output":
                                    continue
                                if fn.lower().endswith(video_exts):
                                    collected.append((fn, sub, ftype))
                for fn, sub, ftype in reversed(collected):
                    k = (sub, fn)
                    if k in seen_out_keys:
                        continue
                    seen_out_keys.add(k)
                    session_total_new += 1
                    if len(session_outputs) < 50:
                        session_outputs.append({
                            "filename": fn,
                            "subfolder": sub,
                            "type": ftype,
                            "savedToDrive": is_file_saved_in_drive(fn, sub),
                        })
        except Exception:
            pass
if session_total_new == 0 and eff_out_dir:
    ts_p = pathlib.Path("/tmp/colab-tools-session-start.ts")
    if ts_p.exists():
        try:
            start_ts = float(ts_p.read_text().strip())
            op = pathlib.Path(eff_out_dir)
            if op.is_dir():
                cands = []
                for cur_root, dirs, files in os.walk(op, topdown=True, followlinks=False):
                    depth = len(pathlib.Path(cur_root).parts) - len(op.parts)
                    if depth >= 3:
                        dirs[:] = []
                    else:
                        dirs[:] = [d for d in dirs if not d.startswith(".")]
                    for fn in files:
                        if fn.startswith(".") or not fn.lower().endswith(video_exts):
                            continue
                        fp = pathlib.Path(cur_root) / fn
                        try:
                            st = fp.stat()
                        except Exception:
                            continue
                        if st.st_mtime >= start_ts and st.st_size > 0:
                            rel_sub = str(pathlib.Path(cur_root).relative_to(op))
                            if rel_sub == ".":
                                rel_sub = ""
                            cands.append((st.st_mtime, fn, rel_sub))
                cands.sort(key=lambda x: x[0], reverse=True)
                session_total_new = len(cands)
                for _mt, fn, rel_sub in cands[:50]:
                    session_outputs.append({
                        "filename": fn,
                        "subfolder": rel_sub,
                        "type": "output",
                        "savedToDrive": is_file_saved_in_drive(fn, rel_sub),
                    })
        except Exception:
            pass
if comfy_port or pathlib.Path("/tmp/colab-tools-session-start.ts").exists():
    print(f"SESSION_NEW_VIDEOS={session_total_new}")
    print("SESSION_OUTPUTS_JSON=" + json.dumps(session_outputs, ensure_ascii=False))
meta_p = pathlib.Path("/tmp/llama-server.meta")
if meta_p.exists():
    print("META=" + meta_p.read_text(errors="ignore").strip())
else:
    cmd = sh("ps -eo args | grep '[l]lama-server' | head -1 || true")
    m = re.search(r'-m\s+(\S+)', cmd)
    c = re.search(r'-c\s+(\d+)', cmd)
    kv = re.search(r'-ctk\s+(\S+)', cmd)
    al = re.search(r'--alias\s+(\S+)', cmd)
    print("META=" + json.dumps({
        "model": pathlib.Path(m.group(1)).name if m else "",
        "ctx": int(c.group(1)) if c else 262144,
        "kv": kv.group(1) if kv else "q4_0",
        "alias": al.group(1) if al else ""
    }))
`, port, port, port, port, port, port, profile.DriveOutputDir)

	r := e.RunColab(ctx, profile, []string{"exec", "-s", profile.SessionName}, py, 30*time.Second)
	if r.ExitCode != 0 {
		return nil
	}
	t := &RemoteTelemetry{ContextLimit: 262144, KVQuant: "q4_0"}
	for _, raw := range strings.Split(runner.StripCR(r.Stdout), "\n") {
		switch {
		case strings.HasPrefix(raw, "NV="):
			parts := strings.Split(strings.TrimPrefix(raw, "NV="), ",")
			if len(parts) >= 4 {
				t.GPUName = strings.TrimSpace(parts[0])
				t.VRAMUsedMB, _ = strconv.Atoi(strings.TrimSpace(parts[1]))
				t.VRAMTotalMB, _ = strconv.Atoi(strings.TrimSpace(parts[2]))
				if g, err := strconv.Atoi(strings.TrimSpace(parts[3])); err == nil {
					t.GPUUtil = &g
				}
			}
		case strings.HasPrefix(raw, "CUDA_PROCS="):
			t.CUDAProcessCount, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(raw, "CUDA_PROCS=")))
		case strings.HasPrefix(raw, "CPU="):
			s := strings.TrimSpace(strings.TrimPrefix(raw, "CPU="))
			if s != "" {
				if c, err := strconv.Atoi(s); err == nil {
					t.CPUUtil = &c
				}
			}
		case strings.HasPrefix(raw, "MEM="):
			parts := strings.Split(strings.TrimPrefix(raw, "MEM="), ",")
			if len(parts) >= 2 {
				t.RAMUsedMB, _ = strconv.Atoi(strings.TrimSpace(parts[0]))
				t.RAMTotalMB, _ = strconv.Atoi(strings.TrimSpace(parts[1]))
			}
		case strings.HasPrefix(raw, "URL="):
			u := strings.TrimSpace(strings.TrimPrefix(raw, "URL="))
			if core.IsValidEndpointURL(u) {
				t.PublicURL = u
			}
		case strings.HasPrefix(raw, "HEALTH="):
			t.Healthy = strings.Contains(raw, "ok")
		case strings.HasPrefix(raw, "DEPLOY_ALIVE="):
			t.DeployAlive = strings.TrimSpace(strings.TrimPrefix(raw, "DEPLOY_ALIVE=")) == "1"
		case strings.HasPrefix(raw, "DRIVE_MOUNTED="):
			val := strings.TrimSpace(strings.TrimPrefix(raw, "DRIVE_MOUNTED=")) == "1"
			t.DriveMounted = &val
		case strings.HasPrefix(raw, "EFFECTIVE_OUT_DIR="):
			t.EffectiveOutputDir = strings.TrimSpace(strings.TrimPrefix(raw, "EFFECTIVE_OUT_DIR="))
		case strings.HasPrefix(raw, "TEMP_OUT_VIDEOS="):
			valStr := strings.TrimSpace(strings.TrimPrefix(raw, "TEMP_OUT_VIDEOS="))
			if valStr == "unknown" {
				neg := -1
				t.TempOutputVideos = &neg
			} else if v, err := strconv.Atoi(valStr); err == nil {
				t.TempOutputVideos = &v
			}
		case strings.HasPrefix(raw, "OUT_VIDEOS="):
			t.RenderedVideoCount, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(raw, "OUT_VIDEOS=")))
		case strings.HasPrefix(raw, "SESSION_NEW_VIDEOS="):
			if v, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(raw, "SESSION_NEW_VIDEOS="))); err == nil && v >= 0 {
				t.SessionNewVideos = &v
			}
		case strings.HasPrefix(raw, "SESSION_OUTPUTS_JSON="):
			var items []core.SessionVideoOutput
			if json.Unmarshal([]byte(strings.TrimPrefix(raw, "SESSION_OUTPUTS_JSON=")), &items) == nil {
				valid := make([]core.SessionVideoOutput, 0, len(items))
				for _, it := range items {
					fn := strings.TrimSpace(it.Filename)
					if fn == "" || strings.Contains(fn, "/") || strings.Contains(fn, `\`) || strings.Contains(fn, "..") || strings.HasPrefix(fn, ".") {
						continue
					}
					sub := strings.TrimSpace(it.Subfolder)
					if sub != "" {
						badSub := strings.HasPrefix(sub, "/") || strings.Contains(sub, `\`)
						if !badSub {
							for _, seg := range strings.Split(sub, "/") {
								if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
									badSub = true
									break
								}
							}
						}
						if badSub {
							continue
						}
					}
					if it.Type == "" {
						it.Type = "output"
					}
					it.Filename = fn
					it.Subfolder = sub
					valid = append(valid, it)
				}
				t.SessionOutputs = valid
			}
		case strings.HasPrefix(raw, "UPTIME="):
			t.UptimeSeconds, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(raw, "UPTIME=")))
		case strings.HasPrefix(raw, "WEB_PORT="):
			if wp, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(raw, "WEB_PORT="))); err == nil {
				t.DetectedWebPort = &wp
			}
		case strings.HasPrefix(raw, "STATUS_AGE="):
			if age, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(raw, "STATUS_AGE="))); err == nil {
				t.StatusAgeSeconds = &age
			}
		case strings.HasPrefix(raw, "STATUS_JSON="):
			if payload, ok := core.ParseWorkloadStatusJSON(strings.TrimPrefix(raw, "STATUS_JSON=")); ok {
				t.StatusPayload = payload
				if payload.UIURL != "" && core.IsValidEndpointURL(payload.UIURL) {
					t.DisplayUIURL = payload.UIURL
				}
				if payload.Port != nil && *payload.Port >= 1024 && *payload.Port <= 65535 {
					p := *payload.Port
					t.DetectedWebPort = &p
				}
			}
		case strings.HasPrefix(raw, "COMFY_QUEUE="):
			if cq, ok := core.ParseComfyQueueJSON(strings.TrimPrefix(raw, "COMFY_QUEUE=")); ok {
				t.ComfyQueue = cq
				t.Healthy = true
			}
		case strings.HasPrefix(raw, "META="):
			var obj struct {
				Model string `json:"model"`
				Ctx   int    `json:"ctx"`
				KV    string `json:"kv"`
				Alias string `json:"alias"`
			}
			if json.Unmarshal([]byte(strings.TrimPrefix(raw, "META=")), &obj) == nil {
				t.ModelFile = obj.Model
				if obj.Ctx > 0 {
					t.ContextLimit = obj.Ctx
				}
				if obj.KV != "" {
					t.KVQuant = obj.KV
				}
				if core.IsValidModelAlias(obj.Alias) {
					t.ModelAlias = obj.Alias
				}
			}
		}
	}
	return t
}

func classifySafeDownloadError(stdout, stderr string) string {
	combined := strings.ToLower(stderr + "\n" + stdout)
	switch {
	case strings.Contains(combined, "401") || strings.Contains(combined, "403") || strings.Contains(combined, "unauthorized") || strings.Contains(combined, "forbidden"):
		return "云端下载授权已过期或无权限，请刷新或重连后再试"
	case strings.Contains(combined, "404") || strings.Contains(combined, "not found") || strings.Contains(combined, "no such file"):
		return "云端未找到对应成片文件（可能已移动或清空）"
	case strings.Contains(combined, "timeout") || strings.Contains(combined, "timed out"):
		return "下载超时，请稍后重试"
	case strings.Contains(combined, "500") || strings.Contains(combined, "502") || strings.Contains(combined, "503") || strings.Contains(combined, "504"):
		return "云端文件服务暂时异常，请稍后重试"
	default:
		return "从云端下载文件失败，请确认机器仍在运行后重试"
	}
}

// DownloadRemoteFile downloads a file from the running Colab session using official `colab download`.
// Error messages never expose raw proxy URLs or query-string tokens.
func (e *Engine) DownloadRemoteFile(ctx context.Context, profile core.AccountProfile, remotePath, localPath string) error {
	if !core.IsValidSessionName(profile.SessionName) {
		return errors.New("会话名不合法")
	}
	if strings.TrimSpace(remotePath) == "" || strings.TrimSpace(localPath) == "" {
		return errors.New("下载路径不能为空")
	}
	dest, err := runner.CLIPath(ctx, localPath)
	if err != nil {
		return err
	}
	r := e.RunColab(ctx, profile, []string{"download", "-s", profile.SessionName, remotePath, dest}, "", 180*time.Second)
	if r.ExitCode == 0 {
		return nil
	}
	return errors.New(classifySafeDownloadError(r.Stdout, r.Stderr))
}

// ListRemoteTempVideos returns the files found on temporary disk. An error means
// the list may be incomplete, but any returned files can still be downloaded.
func (e *Engine) ListRemoteTempVideos(ctx context.Context, profile core.AccountProfile) ([]core.SessionVideoOutput, error) {
	if !core.IsValidSessionName(profile.SessionName) {
		return nil, errors.New("会话名不合法")
	}
	py := `import json, os, pathlib, stat
video_exts = (".mp4", ".webm", ".mov", ".mkv", ".gif")
found = []
complete = True
def scan_error(_err):
    global complete
    complete = False
for root_s in ("/content/output", "/content/ComfyUI/output"):
    rp = pathlib.Path(root_s)
    try:
        if not stat.S_ISDIR(rp.stat().st_mode):
            complete = False
            continue
    except FileNotFoundError:
        continue
    except OSError as err:
        scan_error(err)
        continue
    for cur_root, dirs, files in os.walk(rp, topdown=True, onerror=scan_error, followlinks=False):
        dirs[:] = [d for d in dirs if not d.startswith(".")]
        for fn in files:
            if fn.startswith(".") or not fn.lower().endswith(video_exts):
                continue
            fp = pathlib.Path(cur_root) / fn
            try:
                st = fp.stat()
            except OSError as err:
                scan_error(err)
                continue
            if st.st_size <= 0:
                continue
            rel_sub = str(pathlib.Path(cur_root).relative_to(rp))
            if rel_sub == ".":
                rel_sub = ""
            found.append((st.st_mtime, root_s, rel_sub, fn))
found.sort(key=lambda x: x[0], reverse=True)
out = []
seen = set()
for _mt, root_s, sub, fn in found:
    key = (root_s, sub, fn)
    if key in seen:
        continue
    seen.add(key)
    out.append({"filename": fn, "subfolder": sub, "type": root_s, "savedToDrive": False})
print("TEMP_LIST_JSON=" + json.dumps({"files": out, "complete": complete}, ensure_ascii=False))
`
	r := e.RunColab(ctx, profile, []string{"exec", "-s", profile.SessionName}, py, 25*time.Second)
	if r.ExitCode != 0 || r.TimedOut || r.Canceled {
		return nil, errors.New("读取云端临时盘文件列表失败")
	}
	for _, raw := range strings.Split(runner.StripCR(r.Stdout), "\n") {
		if !strings.HasPrefix(raw, "TEMP_LIST_JSON=") {
			continue
		}
		var listing struct {
			Files    []core.SessionVideoOutput `json:"files"`
			Complete bool                      `json:"complete"`
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(raw, "TEMP_LIST_JSON=")), &listing); err != nil {
			return nil, err
		}
		valid := make([]core.SessionVideoOutput, 0, len(listing.Files))
		for _, it := range listing.Files {
			fn := strings.TrimSpace(it.Filename)
			if fn == "" || strings.Contains(fn, "/") || strings.Contains(fn, `\`) || strings.Contains(fn, "..") || strings.HasPrefix(fn, ".") {
				continue
			}
			sub := strings.TrimSpace(it.Subfolder)
			if sub != "" {
				bad := strings.HasPrefix(sub, "/") || strings.Contains(sub, `\`)
				if !bad {
					for _, seg := range strings.Split(sub, "/") {
						if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
							bad = true
							break
						}
					}
				}
				if bad {
					continue
				}
			}
			valid = append(valid, it)
		}
		if !listing.Complete || listing.Files == nil || len(valid) != len(listing.Files) {
			return valid, errors.New("云端临时盘文件列表不完整")
		}
		return valid, nil
	}
	return nil, errors.New("未收到云端临时盘文件列表")
}

// StopRemoteManagedServices cleanly terminates managed ComfyUI / LLM / tunnel processes when switching to bare compute mode.
func (e *Engine) StopRemoteManagedServices(ctx context.Context, profile core.AccountProfile) error {
	if !core.IsValidSessionName(profile.SessionName) {
		return errors.New("会话名不合法")
	}
	py := `import os, pathlib, signal, subprocess, time
def stop_pidfile(pf, token):
    p = pathlib.Path(pf)
    if not p.is_file():
        return
    try:
        pid = int(p.read_text().strip())
        cmd_p = pathlib.Path(f"/proc/{pid}/cmdline")
        if cmd_p.is_file() and token in cmd_p.read_bytes().decode("utf-8", errors="ignore"):
            os.kill(pid, signal.SIGTERM)
            for _ in range(10):
                if not pathlib.Path(f"/proc/{pid}").exists():
                    break
                time.sleep(0.2)
    except Exception:
        pass
    p.unlink(missing_ok=True)
stop_pidfile("/tmp/colab-tools-wf-sync.pid", "colab-tools-wf-sync.py")
stop_pidfile("/tmp/colab-tools-cloudflared.pid", "cloudflared")
stop_pidfile("/tmp/colab-tools-llama.pid", "llama-server")
subprocess.run(["pkill", "-TERM", "-f", "/content/ComfyUI/main.py"], check=False)
subprocess.run(["pkill", "-TERM", "-f", "/content/bin/llama-server"], check=False)
pathlib.Path("/tmp/public_url.txt").unlink(missing_ok=True)
pathlib.Path("/tmp/colab-tools-status.json").unlink(missing_ok=True)
print("SERVICES_STOPPED=1")
`
	r := e.RunColab(ctx, profile, []string{"exec", "-s", profile.SessionName}, py, 25*time.Second)
	if r.ExitCode == 0 && strings.Contains(r.Stdout, "SERVICES_STOPPED=1") {
		return nil
	}
	return errors.New("停止云端旧服务失败，请稍后重试或直接关机")
}

func (e *Engine) FetchRemoteAPIKeySafely(ctx context.Context, profile core.AccountProfile) string {
	tmpDir, err := e.Vault.MkdirEphemeral("keydl")
	if err != nil {
		return ""
	}
	tmp := filepath.Join(tmpDir, "api_key.txt")
	defer func() {
		vault.ShredAndRemove(tmp)
		_ = os.RemoveAll(tmpDir)
	}()
	dest, err := runner.CLIPath(ctx, tmp)
	if err != nil {
		return ""
	}
	for _, remotePath := range []string{"/tmp/colab-tools-api-key.txt", "/content/drive/MyDrive/colab-llm/api_key.txt"} {
		r := e.RunColab(ctx, profile, []string{"download", "-s", profile.SessionName, remotePath, dest}, "", 25*time.Second)
		if r.ExitCode != 0 {
			continue
		}
		raw, err := os.ReadFile(tmp)
		if err != nil {
			continue
		}
		key := strings.TrimSpace(string(raw))
		if key != "" && !strings.ContainsAny(key, " \t\r\n") {
			return key
		}
	}
	return ""
}

func originKey(u *url.URL) string {
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return scheme + "://" + host + ":" + port
}

// FetchSlots queries llama-server `/slots` and strictly blocks cross-origin redirects so `x-api-key` never leaks.
func FetchSlots(ctx context.Context, baseURL, apiKey string) ([]core.SlotInfo, bool) {
	if !core.IsValidEndpointURL(baseURL) {
		return nil, false
	}
	target := strings.TrimRight(baseURL, "/") + "/slots"
	parsed, err := url.Parse(target)
	if err != nil {
		return nil, false
	}
	allowed := originKey(parsed)
	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if originKey(req.URL) != allowed {
				return http.ErrUseLastResponse
			}
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, false
	}
	if apiKey != "" {
		req.Header.Set("x-api-key", apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return nil, false
	}
	var slots []core.SlotInfo
	if err := json.Unmarshal(body, &slots); err != nil {
		return nil, false
	}
	return slots, true
}

func (e *Engine) ProvisionSession(
	ctx context.Context,
	profile core.AccountProfile,
	overrideTargets []core.ProbeTarget,
	deadline *time.Time,
	interTargetDelay func() time.Duration,
	onProgress func(string),
) ProvisionRoundResult {
	return e.ProvisionSessionWithOptions(ctx, profile, ProvisionOptions{
		OverrideTargets:  overrideTargets,
		Deadline:         deadline,
		InterTargetDelay: interTargetDelay,
		OnProgress:       onProgress,
	})
}

func (e *Engine) ProvisionSessionWithOptions(
	ctx context.Context,
	profile core.AccountProfile,
	opts ProvisionOptions,
) ProvisionRoundResult {
	res := ProvisionRoundResult{UnsupportedValues: map[string]bool{}}
	if !core.IsValidSessionName(profile.SessionName) {
		res.Outcome = core.ProvisionOutcome{Kind: core.OutcomeTransientError, Code: "INVALID_SESSION", Message: "会话名不合法（仅允许字母、数字、._-）"}
		return res
	}
	targets := opts.OverrideTargets
	if len(targets) == 0 {
		for _, opt := range core.EffectiveQueueTargets(profile) {
			targets = append(targets, opt.ProbeTargets()...)
		}
	}
	if len(targets) == 0 {
		res.Outcome = core.ProvisionOutcome{Kind: core.OutcomeTransientError, Code: "NO_TARGET", Message: "未选择任何目标算力卡"}
		return res
	}

	stepTimeout := opts.StepTimeout
	if stepTimeout <= 0 {
		stepTimeout = core.QueueProvisionStepTimeout
	}
	minBudget := opts.MinBudget
	if minBudget <= 0 {
		minBudget = core.QueueMinProvisionBudget
	}
	preSubmitDelays := opts.PreSubmitRetryDelays
	if preSubmitDelays == nil {
		preSubmitDelays = core.QueuePreSubmitRetryDelays
	}
	provEnv := BuildProvisionEnv(opts.ProxyURL)

	lastOutcome := core.ProvisionOutcome{Kind: core.OutcomeCapacity503, Message: "当前目标算力暂时没货"}
	sawCapacity := false
	useHighMem := core.EffectiveUseHighMem(profile)
	attempted := map[string]bool{}
	attemptsExecuted := 0

	sleepWithBudget := func(d time.Duration, progressMsg string) (bool, core.ProvisionOutcome) {
		if d <= 0 {
			return true, core.ProvisionOutcome{}
		}
		if opts.Deadline != nil && time.Until(*opts.Deadline)-d < minBudget {
			return false, core.ProvisionOutcome{Kind: core.OutcomeBudgetExhausted, Message: "剩余排队预算不足一次完整申请"}
		}
		if opts.OnProgress != nil && progressMsg != "" {
			opts.OnProgress(progressMsg)
		}
		select {
		case <-time.After(d):
			return true, core.ProvisionOutcome{}
		case <-ctx.Done():
			return false, core.ProvisionOutcome{Kind: core.OutcomeTransientError, Code: "CANCELLED", Message: "已取消申请"}
		}
	}

	clearDefinite := func() {
		if opts.OnDefiniteNoAlloc != nil {
			opts.OnDefiniteNoAlloc()
		}
	}

	// runSingleAttempt executes one deduplicated (accelerator, system RAM shape) provision attempt,
	// applying full budget guard, pending persistence, proxy-scoped env, and bounded pre-submit retries.
	runSingleAttempt := func(target core.ProbeTarget, targetUseHighMem bool, isStdFallback bool) (skipped bool, out core.ProvisionOutcome) {
		dedupKey := fmt.Sprintf("%s|%s|%t", target.Flag, strings.ToUpper(target.Value), targetUseHighMem)
		if attempted[dedupKey] {
			return true, core.ProvisionOutcome{}
		}
		if ctx.Err() != nil {
			return false, core.ProvisionOutcome{Kind: core.OutcomeTransientError, Code: "CANCELLED", Message: "已取消申请"}
		}
		if opts.Deadline != nil && time.Until(*opts.Deadline) < minBudget {
			return false, core.ProvisionOutcome{Kind: core.OutcomeBudgetExhausted, Message: "剩余排队预算不足一次完整申请"}
		}
		if attemptsExecuted > 0 && opts.InterTargetDelay != nil {
			pause := opts.InterTargetDelay()
			label := fmt.Sprintf("自动改试 %s（间隔 %ds）…", target.Display, max(1, int(math.Round(pause.Seconds()))))
			if isStdFallback {
				label = fmt.Sprintf("%s 高内存暂缺，%ds 后改试标准系统内存…", target.Display, max(1, int(math.Round(pause.Seconds()))))
			}
			if ok, stopOut := sleepWithBudget(pause, label); !ok {
				return false, stopOut
			}
		}

		attempted[dedupKey] = true
		args := []string{"new", "-s", profile.SessionName}
		if target.Flag != "" && target.Value != "" {
			args = append(args, target.Flag, target.Value)
		}
		if targetUseHighMem {
			args = append(args, "--high-mem")
		}

		for preRetry := 0; ; preRetry++ {
			if ctx.Err() != nil {
				return false, core.ProvisionOutcome{Kind: core.OutcomeTransientError, Code: "CANCELLED", Message: "已取消申请"}
			}
			if opts.Deadline != nil && time.Until(*opts.Deadline) < minBudget {
				return false, core.ProvisionOutcome{Kind: core.OutcomeBudgetExhausted, Message: "剩余排队预算不足一次完整申请"}
			}
			if opts.OnProgress != nil {
				if isStdFallback {
					opts.OnProgress(fmt.Sprintf("正在申请 %s（标准系统内存）…", target.Display))
				} else {
					opts.OnProgress(fmt.Sprintf("正在申请 %s…", target.Display))
				}
			}
			if opts.BeforeAttempt != nil {
				if err := opts.BeforeAttempt(target, targetUseHighMem); err != nil {
					return false, core.ProvisionOutcome{
						Kind:      core.OutcomeTransientError,
						Hardware:  target.Display,
						Code:      "PENDING_WRITE_FAILED",
						Message:   "写入开机防重记录失败，已取消本次申请以防重复计费",
						RawDetail: err.Error(),
					}
				}
			}
			attemptsExecuted++
			r := e.RunColabWithEnv(ctx, profile, args, "", stepTimeout, provEnv)
			if r.ExitCode == 0 {
				if isStdFallback || target.Option == core.AccA100Std || !targetUseHighMem {
					res.UsedStandardRAM = isStdFallback || target.Option == core.AccA100Std
				}
				res.AllocatedOption = target.Option
				return false, core.ProvisionOutcome{Kind: core.OutcomeAllocated, Hardware: target.Display}
			}
			if r.Canceled {
				// Subprocess was killed mid-flight by cancellation: leave pending marker intact so upper layer reconciles safely.
				return false, core.ProvisionOutcome{Kind: core.OutcomeTransientError, Code: "CANCELLED", Message: "已取消申请"}
			}
			classified := core.ClassifyProvisionFailure(r.ExitCode, r.TimedOut, r.Stdout, r.Stderr, target.Display)
			classified.RawDetail = core.RedactProxyInText(classified.RawDetail, opts.ProxyURL)
			// Only provably non-allocating outcomes may clear the pending marker;
			// unknown generic failures (e.g., CLI saved-state write error after server assigned VM) MUST be treated as uncertain.
			switch classified.Kind {
			case core.OutcomeCapacity503, core.OutcomeUnsupportedTier400, core.OutcomeRateLimited, core.OutcomeAuthError, core.OutcomePrecondition412, core.OutcomePreSubmitError:
				clearDefinite()
			default:
				classified.Kind = core.OutcomeUncertain
				return false, classified
			}
			if ctx.Err() != nil {
				// Server already gave a definite non-allocation response before cancellation took effect.
				return false, core.ProvisionOutcome{Kind: core.OutcomeTransientError, Code: "CANCELLED", Message: "已取消申请"}
			}
			if classified.Kind == core.OutcomePreSubmitError && classified.Code == "PRE_SUBMIT" && preRetry < len(preSubmitDelays) {
				delay := preSubmitDelays[preRetry]
				msg := fmt.Sprintf("申请 %s 前网络连接抖动，%ds 后重试（第 %d/%d 次）…", target.Display, max(1, int(delay.Seconds())), preRetry+1, len(preSubmitDelays))
				if ok, stopOut := sleepWithBudget(delay, msg); !ok {
					return false, stopOut
				}
				continue
			}
			return false, classified
		}
	}

	handle412 := func(target core.ProbeTarget, preOutcome core.ProvisionOutcome) (done bool, shouldContinue bool) {
		// Official google-colab-cli 0.8.x uses HTTP 412 for BOTH "too many active sessions"
		// AND "temporary usage/capacity limit for the requested accelerator".
		// Only proceed to the next card when FetchSessions succeeds AND confirms 0 active sessions.
		activeSessions, checkErr := e.FetchSessions(ctx, profile)
		if checkErr != nil {
			res.Outcome = core.ProvisionOutcome{
				Kind:      core.OutcomeUncertain,
				Hardware:  target.Display,
				Code:      "412_VERIFY_FAILED",
				Message:   fmt.Sprintf("申请 %s 被暂时拒绝，且核对云端机器列表失败；已暂停继续切换以防重复开卡，请先刷新核实", target.Display),
				RawDetail: checkErr.Error(),
			}
			return true, false
		}
		if len(activeSessions) == 0 {
			sawCapacity = true
			lastOutcome = core.ProvisionOutcome{
				Kind:      core.OutcomeCapacity503,
				Hardware:  target.Display,
				Code:      "412_CAPACITY",
				Message:   fmt.Sprintf("%s 暂时受限或满载，将自动改试下一张卡", target.Display),
				RawDetail: preOutcome.RawDetail,
			}
			if opts.OnProgress != nil {
				opts.OnProgress(fmt.Sprintf("%s 暂时受限，自动切换下一张卡…", target.Display))
			}
			return false, true
		}
		preOutcome.Message = fmt.Sprintf("账号里已有 %d 个运行中的机器，达到同时开机上限，请先关掉旧机器", len(activeSessions))
		res.Outcome = preOutcome
		return true, false
	}

	handleOutcome := func(target core.ProbeTarget, outcome core.ProvisionOutcome, allowStdFallback bool) (stopRound bool) {
		switch outcome.Kind {
		case core.OutcomeAllocated:
			res.AllocatedOption = target.Option
			res.Outcome = outcome
			return true
		case core.OutcomeRateLimited, core.OutcomeAuthError, core.OutcomeBudgetExhausted, core.OutcomeUncertain, core.OutcomePreSubmitError:
			res.Outcome = outcome
			return true
		case core.OutcomePrecondition412:
			done, _ := handle412(target, outcome)
			return done
		case core.OutcomeUnsupportedTier400:
			if target.Value != "" {
				res.UnsupportedValues[strings.ToUpper(target.Value)] = true
			}
			if !sawCapacity {
				lastOutcome = outcome
			}
			if opts.OnProgress != nil {
				opts.OnProgress(fmt.Sprintf("当前账号无 %s 配额，自动跳过…", target.Display))
			}
			return false
		case core.OutcomeCapacity503:
			sawCapacity = true
			lastOutcome = outcome
			if allowStdFallback {
				skipped, stdOut := runSingleAttempt(target, false, true)
				if !skipped {
					switch stdOut.Kind {
					case core.OutcomeAllocated:
						res.UsedStandardRAM = true
						res.AllocatedOption = target.Option
						res.Outcome = stdOut
						return true
					case core.OutcomeRateLimited, core.OutcomeAuthError, core.OutcomeBudgetExhausted, core.OutcomeUncertain, core.OutcomePreSubmitError:
						res.Outcome = stdOut
						return true
					case core.OutcomePrecondition412:
						done, _ := handle412(target, stdOut)
						return done
					case core.OutcomeUnsupportedTier400:
						if target.Value != "" {
							res.UnsupportedValues[strings.ToUpper(target.Value)] = true
						}
						if opts.OnProgress != nil {
							opts.OnProgress(fmt.Sprintf("当前账号无 %s 配额，自动跳过…", target.Display))
						}
						return false
					case core.OutcomeCapacity503:
						lastOutcome = stdOut
					default:
						res.Outcome = stdOut
						return true
					}
				}
			}
			if opts.OnProgress != nil {
				opts.OnProgress(fmt.Sprintf("%s 暂时没货，自动切换下一张卡…", target.Display))
			}
			return false
		default:
			// Includes CANCELLED and unknown non-capacity transient errors: stop cleanly instead of firing blind retries.
			res.Outcome = outcome
			return true
		}
	}

	for _, target := range targets {
		targetUseHighMem := useHighMem
		allowStdFallback := useHighMem
		switch target.HighMemMode {
		case core.ProbeHighMemStrict:
			targetUseHighMem = true
			allowStdFallback = false
		case core.ProbeHighMemDisable:
			targetUseHighMem = false
			allowStdFallback = false
		}
		skipped, outcome := runSingleAttempt(target, targetUseHighMem, false)
		if skipped {
			continue
		}
		if handleOutcome(target, outcome, allowStdFallback) {
			return res
		}
	}
	res.Outcome = lastOutcome
	return res
}

func (e *Engine) StopSession(ctx context.Context, profile core.AccountProfile, sessionName string) runner.Result {
	target := sessionName
	if target == "" {
		target = profile.SessionName
	}
	if !core.IsValidSessionName(target) {
		return runner.Result{ExitCode: -1, Stderr: "无效的会话名"}
	}
	return e.RunColab(ctx, profile, []string{"stop", "-s", target}, "", 30*time.Second)
}

// EnsureDriveMountedWithReason mounts Google Drive with a bounded wait and returns a plain-Chinese hint on failure.
func (e *Engine) EnsureDriveMountedWithReason(ctx context.Context, profile core.AccountProfile) (bool, string) {
	checkPy := "import os\nprint('DRIVE_MOUNTED=1' if os.path.isdir('/content/drive/MyDrive') else 'DRIVE_MOUNTED=0')\n"
	check := e.RunColab(ctx, profile, []string{"exec", "-s", profile.SessionName}, checkPy, 20*time.Second)
	if check.ExitCode == 0 && strings.Contains(check.Stdout, "DRIVE_MOUNTED=1") {
		return true, ""
	}
	m := e.RunColab(ctx, profile, []string{"drivemount", "-s", profile.SessionName, "/content/drive"}, "", 35*time.Second)
	combined := m.Stdout + "\n" + m.Stderr
	if m.ExitCode != 0 {
		if strings.Contains(combined, "Authorization needed") || strings.Contains(combined, "Press Enter") {
			return false, "Google Drive 需要首次浏览器授权，本次已自动切纯云端继续部署"
		}
		if m.TimedOut {
			return false, "Google Drive 挂载等待超时，已自动切纯云端继续部署"
		}
		return false, "Google Drive 暂未挂载成功，先直接云端运行（成片请记得保存）"
	}
	verify := e.RunColab(ctx, profile, []string{"exec", "-s", profile.SessionName}, checkPy, 20*time.Second)
	if verify.ExitCode == 0 && strings.Contains(verify.Stdout, "DRIVE_MOUNTED=1") {
		return true, ""
	}
	return false, "Google Drive 暂未完成授权，先直接云端运行（成片请记得保存）"
}

var driveAuthURLRegex = regexp.MustCompile(`https://accounts\.google\.com/[^\s"'<>]+`)

// RemoteFileExists reports whether a regular file exists at remotePath on the running Colab VM.
func (e *Engine) RemoteFileExists(ctx context.Context, profile core.AccountProfile, remotePath string) bool {
	p := strings.TrimSpace(remotePath)
	if p == "" || !core.IsValidSessionName(profile.SessionName) {
		return false
	}
	encoded, err := json.Marshal(p)
	if err != nil {
		return false
	}
	py := fmt.Sprintf("import os\nprint('FILE_EXISTS=1' if os.path.isfile(%s) else 'FILE_EXISTS=0')\n", string(encoded))
	r := e.RunColab(ctx, profile, []string{"exec", "-s", profile.SessionName}, py, 15*time.Second)
	return r.ExitCode == 0 && strings.Contains(r.Stdout, "FILE_EXISTS=1")
}

// EnsureDriveMountedInteractive 以交互管道运行 `colab drivemount`，遇到 Google Drive 浏览器授权提示时通过回调弹窗引导用户一步完成授权。
func (e *Engine) EnsureDriveMountedInteractive(ctx context.Context, profile core.AccountProfile, onAuthRequired func(authURL string) (proceed bool)) (bool, string) {
	if !core.IsValidSessionName(profile.SessionName) {
		return false, "会话名不合法"
	}
	checkPy := "import os\nprint('DRIVE_MOUNTED=1' if os.path.isdir('/content/drive/MyDrive') else 'DRIVE_MOUNTED=0')\n"
	check := e.RunColab(ctx, profile, []string{"exec", "-s", profile.SessionName}, checkPy, 20*time.Second)
	if check.ExitCode == 0 && strings.Contains(check.Stdout, "DRIVE_MOUNTED=1") {
		return true, ""
	}

	var adcPath string
	if profile.AuthMode == core.AuthIsolatedVaultADC {
		var mounted bool
		var reason string
		err := e.Vault.WithEphemeralADCFile(profile.ID, func(p string) error {
			adcPath = p
			mounted, reason = e.runInteractiveDriveMount(ctx, profile, adcPath, checkPy, onAuthRequired)
			return nil
		})
		if err != nil {
			return false, "读取账号凭据失败，先直接云端运行（成片请记得保存）"
		}
		return mounted, reason
	}
	return e.runInteractiveDriveMount(ctx, profile, "", checkPy, onAuthRequired)
}

func (e *Engine) runInteractiveDriveMount(
	ctx context.Context,
	profile core.AccountProfile,
	adcPath string,
	checkPy string,
	onAuthRequired func(authURL string) (proceed bool),
) (bool, string) {
	prefix, err := AuthArgs(ctx, profile)
	if err != nil {
		return false, err.Error()
	}
	cliArgs := append(prefix, "drivemount", "-s", profile.SessionName, "/content/drive")

	colabExe, err := runner.LookPathContext(ctx, e.Runner, "colab")
	if err != nil {
		return false, "定位官方 Colab 工具失败，先直接云端运行（成片请记得保存）"
	}

	mountCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	extraEnv := map[string]string{
		"PYTHONUNBUFFERED": "1",
	}
	if onAuthRequired != nil {
		// Suppress google-colab-cli's internal webbrowser.open() so Colab Tools opens the browser exactly once.
		extraEnv["BROWSER"] = "true"
	}
	if adcPath != "" {
		extraEnv["GOOGLE_APPLICATION_CREDENTIALS"] = adcPath
	}

	cmd, release := runner.CommandContext(mountCtx, colabExe, cliArgs, extraEnv)
	defer release()
	runner.DetachControllingTTY(cmd)
	cmd.WaitDelay = 3 * time.Second

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return false, "Google Drive 挂载启动失败，先直接云端运行（成片请记得保存）"
	}
	defer stdinPipe.Close()
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		_ = pr.Close()
		return false, "Google Drive 挂载启动失败，先直接云端运行（成片请记得保存）"
	}

	chunkCh := make(chan string, 32)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		defer close(chunkCh)
		buf := make([]byte, 4096)
		for {
			n, rErr := pr.Read(buf)
			if n > 0 {
				chunkCh <- string(buf[:n])
			}
			if rErr != nil {
				return
			}
		}
	}()

	waitDone := make(chan error, 1)
	go func() {
		waitErr := cmd.Wait()
		_ = pw.Close()
		waitDone <- waitErr
	}()

	var (
		accumulated     strings.Builder
		accMu           sync.Mutex
		authTriggered   bool
		skippedByUser   bool
		pendingURLFound string
		pendingURLAt    time.Time
		sawAuthHint     bool
		authDecisionCh  chan bool
		timedOutMsg     string
		waitErr         error
		processDone     bool
	)

	preAuthTimeout := 35 * time.Second
	postAuthTimeout := 90 * time.Second
	timeoutTimer := time.NewTimer(preAuthTimeout)
	defer timeoutTimer.Stop()

	flushTicker := time.NewTicker(150 * time.Millisecond)
	defer flushTicker.Stop()

	triggerAuth := func(authURL string) {
		authTriggered = true
		if !timeoutTimer.Stop() {
			select {
			case <-timeoutTimer.C:
			default:
			}
		}
		if onAuthRequired == nil {
			cancel()
			timedOutMsg = "Google Drive 需要首次浏览器授权，本次已自动切纯云端继续部署"
			return
		}
		ch := make(chan bool, 1)
		authDecisionCh = ch
		go func() {
			ch <- onAuthRequired(authURL)
		}()
	}

	checkAuthPrompt := func(now time.Time) {
		if authTriggered {
			return
		}
		accMu.Lock()
		txt := runner.StripCR(accumulated.String())
		accMu.Unlock()

		if loc := driveAuthURLRegex.FindStringIndex(txt); loc != nil {
			u := txt[loc[0]:loc[1]]
			// 若 URL 后面已经出现空白/换行，或者已停顿超过 180ms 未再延长，说明完整 URL 已接收完毕
			if loc[1] < len(txt) {
				triggerAuth(u)
				return
			}
			if pendingURLFound != u {
				pendingURLFound = u
				pendingURLAt = now
			} else if now.Sub(pendingURLAt) >= 180*time.Millisecond {
				triggerAuth(u)
				return
			}
		}

		lower := strings.ToLower(txt)
		if strings.Contains(lower, "authorization needed") || strings.Contains(lower, "press enter") {
			sawAuthHint = true
		}
	}

	for !processDone || chunkCh != nil {
		select {
		case chunk, ok := <-chunkCh:
			if !ok {
				chunkCh = nil
				continue
			}
			accMu.Lock()
			accumulated.WriteString(chunk)
			accMu.Unlock()
			checkAuthPrompt(time.Now())
		case <-flushTicker.C:
			checkAuthPrompt(time.Now())
		case proceed := <-authDecisionCh:
			authDecisionCh = nil
			if !proceed {
				skippedByUser = true
				cancel()
				_ = stdinPipe.Close()
				continue
			}
			_, _ = io.WriteString(stdinPipe, "\n")
			timeoutTimer.Reset(postAuthTimeout)
		case <-timeoutTimer.C:
			if !authTriggered && sawAuthHint {
				timedOutMsg = "未能获取到 Google Drive 授权链接，请稍后重试或点击「重挂 Drive」"
			} else {
				timedOutMsg = "Google Drive 挂载等待超时，已自动切纯云端继续部署"
			}
			cancel()
		case waitErr = <-waitDone:
			waitDone = nil
			processDone = true
		}
	}

	_ = pr.Close()
	<-readDone

	if skippedByUser {
		return false, "已跳过 Google Drive，直接纯云端运行"
	}
	if timedOutMsg != "" {
		return false, timedOutMsg
	}

	accMu.Lock()
	combined := runner.StripCR(accumulated.String())
	accMu.Unlock()

	if waitErr != nil {
		if strings.Contains(combined, "Authorization needed") || strings.Contains(combined, "Press Enter") {
			return false, "Google Drive 需要首次浏览器授权，本次已自动切纯云端继续部署"
		}
		return false, "Google Drive 暂未挂载成功，先直接云端运行（成片请记得保存）"
	}

	verify := e.RunColab(ctx, profile, []string{"exec", "-s", profile.SessionName}, checkPy, 20*time.Second)
	if verify.ExitCode == 0 && strings.Contains(verify.Stdout, "DRIVE_MOUNTED=1") {
		return true, ""
	}
	return false, "Google Drive 暂未完成授权，先直接云端运行（成片请记得保存）"
}

// FetchDeployLogTail retrieves recent lines of remote deploy & ComfyUI logs plus live process/port summary.
func (e *Engine) FetchDeployLogTail(ctx context.Context, profile core.AccountProfile, lines int) (string, error) {
	if !core.IsValidSessionName(profile.SessionName) {
		return "", errors.New("会话名不合法")
	}
	if lines <= 0 {
		lines = 60
	}
	if lines > 200 {
		lines = 200
	}
	port := profile.RemoteServicePort
	if port <= 0 {
		port = 8188
	}
	py := fmt.Sprintf(`import pathlib, subprocess, json, shutil
lines = %d
port = %d
out = []
status_p = pathlib.Path("/tmp/colab-tools-status.json")
pid_p = pathlib.Path("/tmp/colab-tools-deploy.pid")
wf_pid_p = pathlib.Path("/tmp/colab-tools-wf-sync.pid")
deploy_log = pathlib.Path("/tmp/colab-tools-deploy.log")
comfy_log = pathlib.Path("/tmp/comfyui.log")

alive = False
dpid = ""
if pid_p.exists():
    dpid = pid_p.read_text(errors="ignore").strip()
    if dpid and pathlib.Path(f"/proc/{dpid}/cmdline").exists():
        cmd = pathlib.Path(f"/proc/{dpid}/cmdline").read_bytes().decode("utf-8", errors="ignore")
        if "colab-tools-deploy.sh" in cmd:
            alive = True

wf_alive = False
wf_pid = ""
if wf_pid_p.exists():
    wf_pid = wf_pid_p.read_text(errors="ignore").strip()
    if wf_pid and pathlib.Path(f"/proc/{wf_pid}/cmdline").exists():
        wcmd = pathlib.Path(f"/proc/{wf_pid}/cmdline").read_bytes().decode("utf-8", errors="ignore")
        if "colab-tools-wf-sync.py" in wcmd:
            wf_alive = True

p_check = subprocess.run(["bash", "-c", f"ss -tlnp 2>/dev/null | grep -E ':{port}\\b' || true"], text=True, capture_output=True).stdout.strip()
drive_ok = pathlib.Path("/content/drive/MyDrive").is_dir()
comfy_dir = pathlib.Path("/content/ComfyUI").is_dir()
drive_wf_dir = pathlib.Path("/content/drive/MyDrive/ColabTools/workflows")
wf_count = 0
if drive_wf_dir.is_dir():
    try:
        wf_count = sum(1 for p in drive_wf_dir.rglob("*.json") if p.is_file() and ".part." not in p.name and "examples" not in p.relative_to(drive_wf_dir).parts)
    except Exception:
        pass
try:
    du = shutil.disk_usage("/content")
    disk_line = f"{du.free / (1024**3):.1f} GB / {du.total / (1024**3):.1f} GB"
except Exception:
    disk_line = "未知"

out.append("=== 云端实时状态 ===")
out.append(f"部署进程: {'运行中 (PID ' + dpid + ')' if alive else '未运行'}")
out.append(f"端口 :{port}: {'已监听' if p_check else '未监听'}")
out.append(f"ComfyUI 目录: {'已存在 (/content/ComfyUI)' if comfy_dir else '尚未安装'}")
out.append(f"Google Drive: {'已挂载' if drive_ok else '未挂载'}")
out.append(f"工作流同步: {'运行中 (PID ' + wf_pid + ')' if wf_alive else '未运行'}（Drive workflows 共 {wf_count} 个）")
out.append(f"本地磁盘剩余: {disk_line}")
if status_p.exists():
    raw = status_p.read_text(errors="ignore").strip()
    try:
        obj = json.loads(raw)
        out.append(f"阶段状态: {obj.get('metric_label','')} {obj.get('metric_value','')} {obj.get('metric_unit','')} — {obj.get('detail','')}")
    except Exception:
        out.append(f"阶段状态: {raw[:200]}")

if not deploy_log.exists() and not comfy_log.exists() and not status_p.exists():
    out.append("")
    out.append("云端机器上目前没有任何部署记录。")
    out.append("这台机器是刚开机或之前启动的裸机，尚未安装 ComfyUI，点击「立即部署」即可开始自动安装。")
else:
    if deploy_log.exists():
        text = deploy_log.read_text(errors="ignore").splitlines()
        out.append("")
        out.append(f"=== 部署日志 /tmp/colab-tools-deploy.log（最后 {min(len(text), lines)} 行） ===")
        out.extend(text[-lines:] if text else ["(空文件)"])
    if comfy_log.exists():
        ctext = comfy_log.read_text(errors="ignore").splitlines()
        out.append("")
        out.append(f"=== ComfyUI 日志 /tmp/comfyui.log（最后 {min(len(ctext), 30)} 行） ===")
        out.extend(ctext[-30:] if ctext else ["(空文件)"])

print("\n".join(out))
`, lines, port)

	r := e.RunColab(ctx, profile, []string{"exec", "-s", profile.SessionName}, py, 25*time.Second)
	if r.ExitCode != 0 {
		msg := strings.TrimSpace(r.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(r.Stdout)
		}
		if msg == "" {
			msg = "无法连接云端会话读取日志，请稍后重试"
		}
		return "", errors.New(msg)
	}
	return strings.TrimSpace(runner.StripCR(r.Stdout)), nil
}

// FlushWorkspaceToDrive triggers a one-shot workflow & optional custom-node snapshot flush before stopping the VM.
func (e *Engine) FlushWorkspaceToDrive(ctx context.Context, profile core.AccountProfile) error {
	if !core.IsValidSessionName(profile.SessionName) {
		return errors.New("会话名不合法")
	}
	snapFlag := "0"
	if profile.RestoreCustomNodesSnapshot {
		snapFlag = "1"
	}
	py := fmt.Sprintf(`import os, pathlib, subprocess
if not pathlib.Path("/content/drive/MyDrive").is_dir():
    print("FLUSH_NO_DRIVE=1")
    raise SystemExit(2)
p = pathlib.Path("/tmp/colab-tools-flush.py")
if not p.is_file():
    print("FLUSH_SKIP=1")
    raise SystemExit(0)
env = os.environ.copy()
env["RESTORE_CUSTOM_NODES_SNAPSHOT"] = "%s"
r = subprocess.run(["python3", str(p)], env=env, text=True, capture_output=True)
if r.stdout:
    print(r.stdout.strip())
raise SystemExit(r.returncode)
`, snapFlag)
	r := e.RunColab(ctx, profile, []string{"exec", "-s", profile.SessionName}, py, 25*time.Second)
	out := strings.TrimSpace(runner.StripCR(r.Stdout))
	if strings.Contains(out, "FLUSH_SKIP=1") {
		return errors.New("云端未发现工作流同步脚本，无法确认最新工作流已同步")
	}
	if strings.Contains(out, "FLUSH_NO_DRIVE=1") {
		return errors.New("Google Drive 未挂载，工作流未能同步到 Drive")
	}
	hasFlushOK := false
	for _, rawLine := range strings.Split(out, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "FLUSH_OK" || strings.HasPrefix(line, "FLUSH_OK ") {
			hasFlushOK = true
			break
		}
	}
	if r.ExitCode != 0 || !hasFlushOK {
		msg := strings.TrimSpace(r.Stderr)
		if msg == "" {
			msg = out
		}
		if msg == "" {
			msg = "云端工作流同步失败"
		}
		return errors.New(msg)
	}
	return nil
}

func (e *Engine) RunDriveStartScript(ctx context.Context, profile core.AccountProfile) (bool, string, string) {
	return e.RunDriveStartScriptWithEnv(ctx, profile, nil)
}

func (e *Engine) RunDriveStartScriptWithEnv(ctx context.Context, profile core.AccountProfile, extraEnv map[string]string) (bool, string, string) {
	if !core.IsValidSessionName(profile.SessionName) {
		return false, "", "会话名称格式无效，已取消执行远端启动脚本"
	}
	scriptPath := strings.TrimSpace(profile.DriveScriptPath)
	if scriptPath == "" || strings.ContainsAny(scriptPath, "\r\n\x00") {
		return false, "", "远端启动脚本路径无效"
	}
	merged := map[string]string{
		"LLAMA_PORT":    fmt.Sprintf("%d", profile.RemoteServicePort),
		"SERVICE_PORT":  fmt.Sprintf("%d", profile.RemoteServicePort),
		"WORKLOAD_KIND": string(profile.WorkloadKind),
	}
	if profile.EnableLLMModule || profile.DeployRecipe == core.RecipeLLMProxy {
		for k, v := range core.BuildLLMDeployEnv(profile) {
			merged[k] = v
		}
	}
	for k, v := range extraEnv {
		merged[k] = v
	}
	payloadJSON, _ := json.Marshal(map[string]any{
		"script": scriptPath,
		"env":    merged,
	})
	payloadB64 := base64.StdEncoding.EncodeToString(payloadJSON)
	py := fmt.Sprintf(`import base64, json, subprocess, os
cfg = json.loads(base64.b64decode("%s").decode("utf-8"))
env = os.environ.copy()
for k, v in (cfg.get("env") or {}).items():
    env[str(k)] = str(v)
p = subprocess.Popen(["bash", str(cfg["script"])], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, bufsize=1, env=env)
for line in p.stdout:
    print(line, end="", flush=True)
rc = p.wait()
print(f"SCRIPT_EXIT_CODE={rc}", flush=True)
`, payloadB64)
	r := e.RunColab(ctx, profile, []string{"exec", "-s", profile.SessionName}, py, 240*time.Second)
	if r.ExitCode == 0 && strings.Contains(r.Stdout, "SCRIPT_EXIT_CODE=0") &&
		(strings.Contains(r.Stdout, "SERVER_READY=1") || strings.Contains(r.Stdout, "WORKLOAD_READY=1")) {
		return true, r.Stdout, ""
	}
	reason := "远端启动脚本未返回就绪标志"
	if r.TimedOut {
		reason = "启动脚本超时"
	}
	return false, r.Stdout, reason
}

// StartBuiltinDeployScript uploads a built-in script via Base64 over stdin (no host path/WSL issues,
// immune to shell injection) and launches it detached in the background on the Colab VM.
func (e *Engine) StartBuiltinDeployScript(ctx context.Context, profile core.AccountProfile, scriptBody string, envVars map[string]string) error {
	if !core.IsValidSessionName(profile.SessionName) {
		return errors.New("会话名不合法")
	}
	scriptB64 := base64.StdEncoding.EncodeToString([]byte(scriptBody))
	envJSON, err := json.Marshal(envVars)
	if err != nil {
		return err
	}
	envB64 := base64.StdEncoding.EncodeToString(envJSON)

	py := fmt.Sprintf(`import base64, fcntl, json, os, pathlib, signal, subprocess, time
lock_path = pathlib.Path("/tmp/colab-tools-launcher.lock")
script_path = pathlib.Path("/tmp/colab-tools-deploy.sh")
pid_path = pathlib.Path("/tmp/colab-tools-deploy.pid")
status_path = pathlib.Path("/tmp/colab-tools-status.json")
with lock_path.open("w") as lock_fh:
    fcntl.flock(lock_fh.fileno(), fcntl.LOCK_EX)
    if pid_path.exists():
        try:
            old_pid = int(pid_path.read_text().strip())
            old_cmd_p = pathlib.Path(f"/proc/{old_pid}/cmdline")
            if old_cmd_p.exists() and "colab-tools-deploy.sh" in old_cmd_p.read_bytes().decode("utf-8", errors="ignore"):
                os.killpg(old_pid, signal.SIGTERM)
                for _ in range(15):
                    if not pathlib.Path(f"/proc/{old_pid}").exists():
                        break
                    time.sleep(0.2)
                if pathlib.Path(f"/proc/{old_pid}").exists():
                    try:
                        os.killpg(old_pid, signal.SIGKILL)
                    except Exception:
                        pass
        except Exception:
            pass
    status_path.unlink(missing_ok=True)
    tmp_script = pathlib.Path(f"/tmp/colab-tools-deploy.{os.getpid()}.tmp")
    tmp_script.write_bytes(base64.b64decode("%s"))
    os.chmod(tmp_script, 0o700)
    os.replace(tmp_script, script_path)
    extra = json.loads(base64.b64decode("%s").decode("utf-8"))
    env = os.environ.copy()
    for k, v in extra.items():
        env[str(k)] = str(v)
    logf = open("/tmp/colab-tools-deploy.log", "wb")
    proc = subprocess.Popen(["bash", "/tmp/colab-tools-deploy.sh"], stdout=logf, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL, env=env, start_new_session=True, close_fds=True)
    logf.close()
    tmp_pid = pathlib.Path(f"/tmp/colab-tools-deploy.{os.getpid()}.pid.tmp")
    tmp_pid.write_text(str(proc.pid))
    os.replace(tmp_pid, pid_path)
print("DEPLOY_LAUNCHED=1")
`, scriptB64, envB64)

	r := e.RunColab(ctx, profile, []string{"exec", "-s", profile.SessionName}, py, 40*time.Second)
	if r.ExitCode == 0 && strings.Contains(r.Stdout, "DEPLOY_LAUNCHED=1") {
		return nil
	}
	msg := strings.TrimSpace(r.Stderr)
	if msg == "" {
		msg = strings.TrimSpace(r.Stdout)
	}
	if msg == "" {
		msg = "未能把部署脚本送到云端机器"
	}
	return errors.New(msg)
}

func (e *Engine) ResolveColabURL(ctx context.Context, profile core.AccountProfile, sessionName string) string {
	target := sessionName
	if target == "" {
		target = profile.SessionName
	}
	if !core.IsValidSessionName(target) {
		return ""
	}
	r := e.RunColab(ctx, profile, []string{"url", "-s", target}, "", 15*time.Second)
	for _, raw := range strings.Split(runner.StripCR(r.Stdout), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "https://") && core.IsValidEndpointURL(line) {
			return line
		}
	}
	return ""
}

func (e *Engine) ResolveColabPythonPath(ctx context.Context) string {
	cli, err := runner.LookPathContext(ctx, e.Runner, "colab")
	if err != nil || !path.IsAbs(cli) {
		return ""
	}
	// Resolve the launcher inside the CLI's own OS (Ubuntu on Windows). A pip
	// shell launcher is used when its interpreter path contains spaces.
	script := `cli=` + runner.ShellEscapePOSIX(cli) + `
count=0
while [ -L "$cli" ]; do
    count=$((count + 1))
    [ "$count" -le 40 ] || exit 1
    target=$(readlink "$cli") || exit 1
    case "$target" in /*) cli=$target ;; *) cli=$(dirname "$cli")/$target ;; esac
done
dir=$(CDPATH= cd -P "$(dirname "$cli")" && pwd) || exit 1
cli=$dir/$(basename "$cli")
printf '%s\n' "$cli"
head -n 20 "$cli"`
	res := e.Runner.RunShell(ctx, script, runner.RunOptions{Timeout: 15 * time.Second})
	lines := strings.SplitN(runner.StripCR(res.Stdout), "\n", 3)
	if res.ExitCode != 0 || res.TimedOut || res.Canceled || len(lines) < 2 || !path.IsAbs(lines[0]) || !strings.HasPrefix(lines[1], "#!") {
		return ""
	}
	words := strings.Fields(strings.TrimPrefix(lines[1], "#!"))
	if len(words) == 0 {
		return ""
	}
	var candidates []string
	switch path.Base(words[0]) {
	case "env":
		// env -S permits arguments and quotes in the shebang. Extract only the
		// Python executable; flags must never become part of its program name.
		if match := envPythonPattern.FindStringSubmatch(strings.TrimPrefix(lines[1], "#!")); len(match) == 2 {
			if candidate, err := runner.LookPathContext(ctx, e.Runner, match[1]); err == nil {
				candidates = append(candidates, candidate)
			}
		}
	case "sh", "bash":
		binDir := path.Dir(lines[0])
		if len(lines) == 3 {
			for _, match := range wrapperPythonPattern.FindAllStringSubmatch(lines[2], -1) {
				for _, candidate := range match[1:] {
					if candidate != "" {
						candidates = append(candidates, candidate)
					}
				}
			}
		}
		candidates = append(candidates, path.Join(binDir, "python"), path.Join(binDir, "python3"))
	default:
		if path.IsAbs(words[0]) {
			candidates = append(candidates, words[0])
		}
	}
	seen := make(map[string]bool)
	for _, candidate := range candidates {
		if !path.IsAbs(candidate) || seen[candidate] {
			continue
		}
		seen[candidate] = true
		check := e.Runner.Run(ctx, candidate, []string{"-c", "import colab_cli"}, runner.RunOptions{Timeout: 15 * time.Second})
		if check.ExitCode == 0 && !check.TimedOut && !check.Canceled {
			return candidate
		}
	}
	return ""
}

var envPythonPattern = regexp.MustCompile(`(?:^|[\s'"])([^\s'"]*python(?:[0-9.]*))(?:$|[\s'"])`)
var wrapperPythonPattern = regexp.MustCompile(`\bexec['"]?\s+(?:"(/[^"\n]+)"|'(/[^'\n]+)'|(/[^\s'"\n]+))`)

func (e *Engine) BeginOfficialOAuthFlow(ctx context.Context) (*OAuthSessionTicket, error) {
	pyPath := e.ResolveColabPythonPath(ctx)
	if pyPath == "" {
		return nil, errors.New("未找到官方 google-colab-cli，请先在环境体检页完成安装")
	}
	script := `import json
from importlib import resources
from google_auth_oauthlib.flow import InstalledAppFlow
from colab_cli.auth import PUBLIC_SCOPES, REMOTE_REDIRECT_URI
cfg = json.loads(resources.files("colab_cli").joinpath("oauth_config.json").read_text())
flow = InstalledAppFlow.from_client_config(cfg, PUBLIC_SCOPES)
flow.redirect_uri = REMOTE_REDIRECT_URI
auth_url, _ = flow.authorization_url(prompt="consent", token_usage="remote")
print(json.dumps({"auth_url": auth_url, "code_verifier": flow.code_verifier or ""}))`

	r := e.Runner.Run(ctx, pyPath, []string{"-c", script}, runner.RunOptions{Timeout: 15 * time.Second})
	if r.ExitCode != 0 {
		msg := strings.TrimSpace(r.Stderr)
		if msg == "" {
			msg = "无法初始化官方 OAuth2 流程（需要 google-colab-cli 0.8.x）"
		}
		return nil, errors.New(msg)
	}
	var obj struct {
		AuthURL      string `json:"auth_url"`
		CodeVerifier string `json:"code_verifier"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(r.Stdout)), &obj); err != nil || obj.AuthURL == "" {
		return nil, errors.New("解析官方 OAuth2 链接失败")
	}
	return &OAuthSessionTicket{AuthURL: obj.AuthURL, CodeVerifier: obj.CodeVerifier, ColabPythonPath: pyPath}, nil
}

func (e *Engine) CompleteOfficialOAuthFlow(ctx context.Context, ticket *OAuthSessionTicket, code string) (string, error) {
	if ticket == nil {
		return "", errors.New("缺少授权会话，请重新获取授权链接")
	}
	script := `import json, sys
from importlib import resources
from google_auth_oauthlib.flow import InstalledAppFlow
from colab_cli.auth import PUBLIC_SCOPES, REMOTE_REDIRECT_URI
payload = json.loads(sys.stdin.read())
cfg = json.loads(resources.files("colab_cli").joinpath("oauth_config.json").read_text())
flow = InstalledAppFlow.from_client_config(cfg, PUBLIC_SCOPES)
flow.redirect_uri = REMOTE_REDIRECT_URI
if payload.get("code_verifier"):
    flow.code_verifier = payload["code_verifier"]
flow.fetch_token(code=payload["code"].strip())
print(flow.credentials.to_json())`

	inJSON, _ := json.Marshal(map[string]string{
		"code":          strings.TrimSpace(code),
		"code_verifier": ticket.CodeVerifier,
	})
	r := e.Runner.Run(ctx, ticket.ColabPythonPath, []string{"-c", script}, runner.RunOptions{
		Stdin:   string(inJSON),
		Timeout: 25 * time.Second,
	})
	if r.ExitCode != 0 {
		msg := strings.TrimSpace(r.Stderr)
		if msg == "" {
			msg = "授权码无效或已过期"
		}
		return "", errors.New(msg)
	}
	return strings.TrimSpace(r.Stdout), nil
}
