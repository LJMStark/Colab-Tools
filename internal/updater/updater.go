package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/runner"
	"github.com/google/uuid"
)

const (
	DefaultLatestReleaseURL = "https://api.github.com/repos/LJMStark/Colab-Tools/releases/latest"
	DefaultReleasesWebURL   = "https://github.com/LJMStark/Colab-Tools/releases/latest"
	DefaultBundleID         = "io.github.ljmstark.colabtools"
	MaxDownloadBytes        = 256 << 20 // 256 MiB compressed zip hard ceiling
	MaxExtractBytes         = 512 << 20 // 512 MiB uncompressed ceiling (anti zip-bomb)
	MaxExtractEntries       = 20000
	MaxChecksumFileBytes    = 1 << 20 // 1 MiB ceiling for SHA256SUMS files
	UpgradeHandoverTTL      = 3 * time.Minute
)

// ReleaseInfo describes a verified GitHub Release candidate matching the host architecture.
type ReleaseInfo struct {
	Version     string `json:"version"`
	TagName     string `json:"tagName"`
	Name        string `json:"name"`
	Body        string `json:"body"`
	HTMLURL     string `json:"htmlUrl"`
	AssetName   string `json:"assetName"`
	DownloadURL string `json:"downloadUrl"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
}

// SummaryLine extracts a concise single-line release highlight for the update banner.
func (r ReleaseInfo) SummaryLine() string {
	for _, raw := range strings.Split(r.Body, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		line = strings.TrimLeft(line, "#-*•> ")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		runes := []rune(line)
		if len(runes) > 72 {
			return string(runes[:71]) + "…"
		}
		return line
	}
	if name := strings.TrimSpace(r.Name); name != "" {
		return name
	}
	return "点击右侧即可下载校验并原地重启升级"
}

// Client queries GitHub Releases and downloads verified macOS update archives.
type Client struct {
	LatestReleaseURL string
	HTTPClient       *http.Client
	Arch             string
	Platform         string
	UserAgent        string
}

func isLoopbackHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "http" {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validateTransportURL(raw string, allowLoopbackHTTP bool) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return errors.New("更新地址格式无效")
	}
	if u.Scheme == "https" {
		return nil
	}
	if allowLoopbackHTTP && isLoopbackHTTPURL(raw) {
		return nil
	}
	return errors.New("更新地址必须使用 HTTPS 安全连接")
}

// SafeReleasePageURL ensures any external browser link points only to this repository's HTTPS GitHub pages.
func SafeReleasePageURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err == nil && u.Scheme == "https" && strings.EqualFold(u.Hostname(), "github.com") &&
		strings.HasPrefix(strings.ToLower(u.Path), "/ljmstark/colab-tools/") {
		return u.String()
	}
	return DefaultReleasesWebURL
}

func wrapSafeClient(base *http.Client, timeout time.Duration, allowLoopbackHTTP bool) *http.Client {
	var cp http.Client
	if base != nil {
		cp = *base
	} else {
		cp = http.Client{Timeout: timeout}
	}
	origRedirect := cp.CheckRedirect
	cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("重定向次数过多")
		}
		if err := validateTransportURL(req.URL.String(), allowLoopbackHTTP); err != nil {
			return errors.New("已拦截不安全的 HTTP 降级重定向")
		}
		if origRedirect != nil {
			return origRedirect(req, via)
		}
		return nil
	}
	return &cp
}

func (c *Client) allowLoopbackHTTP() bool {
	return isLoopbackHTTPURL(c.releaseURL())
}

func (c *Client) httpClient() *http.Client {
	var base *http.Client
	if c != nil {
		base = c.HTTPClient
	}
	return wrapSafeClient(base, 20*time.Second, c.allowLoopbackHTTP())
}

func (c *Client) downloadHTTPClient() *http.Client {
	var base *http.Client
	if c != nil {
		base = c.HTTPClient
	}
	return wrapSafeClient(base, 10*time.Minute, c.allowLoopbackHTTP())
}

func (c *Client) releaseURL() string {
	if c != nil && strings.TrimSpace(c.LatestReleaseURL) != "" {
		return strings.TrimSpace(c.LatestReleaseURL)
	}
	return DefaultLatestReleaseURL
}

func (c *Client) arch() string {
	if c != nil && strings.TrimSpace(c.Arch) != "" {
		return strings.TrimSpace(c.Arch)
	}
	return runtime.GOARCH
}

func (c *Client) userAgent() string {
	if c != nil && strings.TrimSpace(c.UserAgent) != "" {
		return strings.TrimSpace(c.UserAgent)
	}
	return "Colab-Tools-Updater"
}

type githubReleasePayload struct {
	TagName    string               `json:"tag_name"`
	Name       string               `json:"name"`
	Body       string               `json:"body"`
	HTMLURL    string               `json:"html_url"`
	Draft      bool                 `json:"draft"`
	Prerelease bool                 `json:"prerelease"`
	Assets     []githubReleaseAsset `json:"assets"`
}

type githubReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Digest             string `json:"digest"`
	Size               int64  `json:"size"`
}

func (c *Client) ForWindows() bool {
	return c.Platform == "windows" || (c.Platform == "" && runtime.GOOS == "windows")
}

func assetSuffixForArch(arch string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "arm64":
		return "macos-arm64.zip", nil
	case "amd64", "x86_64":
		return "macos-x86_64.zip", nil
	default:
		return "", fmt.Errorf("暂不支持当前处理器架构的自动升级：%s", arch)
	}
}

func normalizeVersionString(raw string) string {
	v := strings.TrimSpace(raw)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	if idx := strings.IndexByte(v, '+'); idx >= 0 {
		v = v[:idx]
	}
	return strings.TrimSpace(v)
}

func splitSemver(raw string) (nums []int, prerelease []string) {
	v := normalizeVersionString(raw)
	corePart := v
	prePart := ""
	if idx := strings.IndexByte(v, '-'); idx >= 0 {
		corePart = v[:idx]
		prePart = v[idx+1:]
	}
	for _, seg := range strings.Split(corePart, ".") {
		n, err := strconv.Atoi(strings.TrimSpace(seg))
		if err != nil {
			n = 0
		}
		nums = append(nums, n)
	}
	for len(nums) < 3 {
		nums = append(nums, 0)
	}
	if prePart != "" {
		prerelease = strings.Split(prePart, ".")
	}
	return nums, prerelease
}

// CompareVersions compares two semver-like version strings.
// Returns -1 if a < b, 0 if a == b, and 1 if a > b.
func CompareVersions(a, b string) int {
	na, pa := splitSemver(a)
	nb, pb := splitSemver(b)
	maxLen := max(len(na), len(nb))
	for i := 0; i < maxLen; i++ {
		va, vb := 0, 0
		if i < len(na) {
			va = na[i]
		}
		if i < len(nb) {
			vb = nb[i]
		}
		if va < vb {
			return -1
		}
		if va > vb {
			return 1
		}
	}
	if len(pa) == 0 && len(pb) == 0 {
		return 0
	}
	if len(pa) == 0 {
		return 1
	}
	if len(pb) == 0 {
		return -1
	}
	maxPre := max(len(pa), len(pb))
	for i := 0; i < maxPre; i++ {
		if i >= len(pa) {
			return -1
		}
		if i >= len(pb) {
			return 1
		}
		ia, erra := strconv.Atoi(pa[i])
		ib, errb := strconv.Atoi(pb[i])
		if erra == nil && errb == nil {
			if ia < ib {
				return -1
			}
			if ia > ib {
				return 1
			}
			continue
		}
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	return 0
}

func parseSHA256Digest(raw string) string {
	s := strings.TrimSpace(raw)
	lower := strings.ToLower(s)
	lower = strings.TrimPrefix(lower, "sha256:")
	lower = strings.TrimSpace(lower)
	if !isValidSHA256Hex(lower) {
		return ""
	}
	return lower
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func parseChecksumForAsset(body, assetName string) string {
	targetLower := strings.ToLower(strings.TrimSpace(assetName))
	var singleHex string
	nonEmptyLines := 0
	for _, rawLine := range strings.Split(body, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		nonEmptyLines++
		fields := strings.Fields(line)
		if len(fields) == 1 && isValidSHA256Hex(strings.ToLower(fields[0])) {
			singleHex = strings.ToLower(fields[0])
			continue
		}
		if len(fields) >= 2 {
			candHex := strings.ToLower(strings.TrimPrefix(fields[0], "sha256:"))
			if !isValidSHA256Hex(candHex) {
				continue
			}
			name := strings.TrimPrefix(fields[len(fields)-1], "*")
			name = filepath.Base(name)
			if strings.ToLower(name) == targetLower {
				return candHex
			}
		}
	}
	if nonEmptyLines == 1 && singleHex != "" {
		return singleHex
	}
	return ""
}

func isChecksumAsset(assetName, targetZipName string) bool {
	lower := strings.ToLower(strings.TrimSpace(assetName))
	if lower == "" {
		return false
	}
	if lower == strings.ToLower(targetZipName)+".sha256" || lower == strings.ToLower(targetZipName)+".sha256sum" {
		return true
	}
	switch lower {
	case "sha256sums", "sha256sums.txt", "checksums.txt", "checksums.sha256":
		return true
	}
	return strings.Contains(lower, "sha256") && strings.HasSuffix(lower, ".txt")
}

// CheckLatest fetches the latest GitHub Release metadata and matches the current host architecture.
func (c *Client) CheckLatest(ctx context.Context, currentVersion string) (*ReleaseInfo, bool, error) {
	wantSuffix, err := assetSuffixForArch(c.arch())
	if c.ForWindows() {
		if c.arch() != "amd64" && c.arch() != "x86_64" {
			return nil, false, fmt.Errorf("暂未提供此架构的 Windows 安装包：%s", c.arch())
		}
		wantSuffix = "windows-x86_64.zip"
	}
	if err != nil {
		return nil, false, err
	}
	endpoint := c.releaseURL()
	allowLoopback := c.allowLoopbackHTTP()
	if err := validateTransportURL(endpoint, allowLoopback); err != nil {
		return nil, false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, false, errors.New("无法构造更新检查请求")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", c.userAgent())

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, false, errors.New("暂时无法连接 GitHub Releases，请检查网络或代理后重试")
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return nil, false, fmt.Errorf("GitHub API 请求受限（HTTP %d），请稍后再试", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false, fmt.Errorf("检查更新返回异常状态（HTTP %d）", resp.StatusCode)
	}

	var payload githubReleasePayload
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&payload); err != nil {
		return nil, false, errors.New("解析 GitHub 发行版信息失败，请稍后重试")
	}
	if payload.Draft || payload.Prerelease {
		return nil, false, nil
	}
	latestVer := normalizeVersionString(payload.TagName)
	if latestVer == "" {
		return nil, false, errors.New("未读取到有效发布版本号")
	}

	var matched *githubReleaseAsset
	for i := range payload.Assets {
		a := &payload.Assets[i]
		if strings.HasSuffix(strings.ToLower(a.Name), wantSuffix) {
			matched = a
			break
		}
	}
	if matched == nil || strings.TrimSpace(matched.BrowserDownloadURL) == "" {
		return nil, false, fmt.Errorf("最新发行版 v%s 尚未提供当前架构（%s）的安装包", latestVer, c.arch())
	}
	if err := validateTransportURL(matched.BrowserDownloadURL, allowLoopback); err != nil {
		return nil, false, err
	}

	sha := parseSHA256Digest(matched.Digest)
	if sha == "" {
		for _, a := range payload.Assets {
			if !isChecksumAsset(a.Name, matched.Name) || strings.TrimSpace(a.BrowserDownloadURL) == "" {
				continue
			}
			if validateTransportURL(a.BrowserDownloadURL, allowLoopback) != nil {
				continue
			}
			if sum, fetchErr := c.fetchChecksum(ctx, a.BrowserDownloadURL, matched.Name); fetchErr == nil && sum != "" {
				sha = sum
				break
			}
		}
	}

	info := &ReleaseInfo{
		Version:     latestVer,
		TagName:     payload.TagName,
		Name:        strings.TrimSpace(payload.Name),
		Body:        strings.TrimSpace(payload.Body),
		HTMLURL:     SafeReleasePageURL(payload.HTMLURL),
		AssetName:   matched.Name,
		DownloadURL: matched.BrowserDownloadURL,
		SHA256:      sha,
		Size:        matched.Size,
	}
	hasUpdate := CompareVersions(currentVersion, info.Version) < 0
	return info, hasUpdate, nil
}

func (c *Client) fetchChecksum(ctx context.Context, rawURL, assetName string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", c.userAgent())
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("checksum HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxChecksumFileBytes))
	if err != nil {
		return "", err
	}
	return parseChecksumForAsset(string(raw), assetName), nil
}

// DownloadAndVerifySHA256 downloads the release archive into an isolated temp directory and verifies its SHA-256 digest.
// On any error, the temporary directory is guaranteed to be removed before returning.
func (c *Client) DownloadAndVerifySHA256(
	ctx context.Context,
	info ReleaseInfo,
	onProgress func(downloaded, total int64),
) (string, string, error) {
	expectedHex := parseSHA256Digest(info.SHA256)
	if expectedHex == "" {
		return "", "", errors.New("发行版缺少有效的 SHA-256 校验摘要，为确保安全已中止自动更新")
	}
	if err := validateTransportURL(info.DownloadURL, c.allowLoopbackHTTP()); err != nil {
		return "", "", err
	}

	tmpDir, err := os.MkdirTemp("", "colab-tools-update-*")
	if err != nil {
		return "", "", errors.New("创建更新临时目录失败，请检查本机磁盘空间与权限")
	}
	cleanup := true
	defer func() {
		if cleanup && tmpDir != "" {
			_ = os.RemoveAll(tmpDir)
		}
	}()
	_ = os.Chmod(tmpDir, 0o700)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, info.DownloadURL, nil)
	if err != nil {
		return "", "", errors.New("无法构造下载请求")
	}
	req.Header.Set("User-Agent", c.userAgent())

	resp, err := c.downloadHTTPClient().Do(req)
	if err != nil {
		return "", "", errors.New("下载更新包失败，请检查网络或代理后重试")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", fmt.Errorf("下载更新包失败（HTTP %d）", resp.StatusCode)
	}

	baseName := filepath.Base(strings.TrimSpace(info.AssetName))
	if baseName == "" || baseName == "." || baseName == ".." {
		baseName = "update.zip"
	}
	zipPath := filepath.Join(tmpDir, baseName)
	f, err := os.OpenFile(zipPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", "", errors.New("创建临时安装包文件失败")
	}

	total := resp.ContentLength
	if total <= 0 && info.Size > 0 {
		total = info.Size
	}
	hasher := sha256.New()
	buf := make([]byte, 32*1024)
	var written int64
	lastReport := time.Time{}

	limited := io.LimitReader(resp.Body, MaxDownloadBytes+1)
	for {
		n, rerr := limited.Read(buf)
		if n > 0 {
			written += int64(n)
			if written > MaxDownloadBytes {
				_ = f.Close()
				return "", "", errors.New("更新包体积超过安全上限，已中止下载")
			}
			if _, werr := f.Write(buf[:n]); werr != nil {
				_ = f.Close()
				return "", "", errors.New("写入更新包失败，请检查磁盘空间")
			}
			_, _ = hasher.Write(buf[:n])
			if onProgress != nil && (lastReport.IsZero() || time.Since(lastReport) >= 120*time.Millisecond) {
				onProgress(written, total)
				lastReport = time.Now()
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			_ = f.Close()
			return "", "", errors.New("下载更新包中断，请重试")
		}
	}
	if err := f.Close(); err != nil {
		return "", "", errors.New("保存临时安装包失败")
	}
	if onProgress != nil {
		onProgress(written, max(total, written))
	}

	actualHex := hex.EncodeToString(hasher.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(actualHex), []byte(expectedHex)) != 1 {
		return "", "", fmt.Errorf("安装包 SHA-256 校验不匹配（预期 %s…，实际 %s…），已自动丢弃", expectedHex[:12], actualHex[:12])
	}

	cleanup = false
	return zipPath, tmpDir, nil
}

// inspectZipArchiveSafety scans the zip central directory before extraction to block Zip Slip,
// zip bombs, and out-of-root symlinks.
func inspectZipArchiveSafety(zipPath string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return errors.New("更新压缩包已损坏或格式不受支持")
	}
	defer zr.Close()

	if len(zr.File) == 0 {
		return errors.New("更新压缩包为空")
	}
	if len(zr.File) > MaxExtractEntries {
		return errors.New("更新压缩包文件数量超出安全上限")
	}

	var totalUncompressed uint64
	for _, f := range zr.File {
		name := filepath.ToSlash(f.Name)
		if strings.HasPrefix(name, "/") || strings.Contains(name, `\`) {
			return errors.New("更新压缩包包含非法绝对路径，已拒绝解压")
		}
		cleaned := filepath.Clean(name)
		if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
			return errors.New("更新压缩包包含越界路径，已拒绝解压")
		}
		totalUncompressed += f.UncompressedSize64
		if totalUncompressed > MaxExtractBytes {
			return errors.New("更新压缩包解压后体积超过安全上限，已中止")
		}
		if f.Mode()&os.ModeSymlink != 0 {
			rc, oerr := f.Open()
			if oerr != nil {
				return errors.New("无法校验压缩包内符号链接")
			}
			linkBytes, rerr := io.ReadAll(io.LimitReader(rc, 4096))
			_ = rc.Close()
			if rerr != nil {
				return errors.New("无法读取压缩包内符号链接目标")
			}
			target := strings.TrimSpace(string(linkBytes))
			if filepath.IsAbs(target) {
				return errors.New("更新压缩包包含绝对路径符号链接，已拒绝解压")
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(cleaned), target))
			if resolved == ".." || strings.HasPrefix(resolved, "../") {
				return errors.New("更新压缩包包含越界符号链接，已拒绝解压")
			}
		}
	}
	return nil
}

// ExtractAndVerifyAppBundle inspects and extracts the zip archive via macOS ditto,
// validates CFBundleIdentifier, CFBundleShortVersionString (if expectedVersion is set),
// host architecture support, and codesign integrity (plus Team ID match if currentAppPath is Developer ID signed).
func ExtractAndVerifyAppBundle(ctx context.Context, zipPath, workDir, expectedBundleID, expectedVersion, currentAppPath string) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", errors.New("应用内自动替换仅支持 macOS")
	}
	if strings.TrimSpace(expectedBundleID) == "" {
		expectedBundleID = DefaultBundleID
	}
	if err := inspectZipArchiveSafety(zipPath); err != nil {
		return "", err
	}

	extractDir := filepath.Join(workDir, "extracted")
	if err := os.MkdirAll(extractDir, 0o700); err != nil {
		return "", errors.New("创建解压目录失败")
	}

	dittoCmd := exec.CommandContext(ctx, "ditto", "-x", "-k", zipPath, extractDir)
	if out, err := dittoCmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("解压更新包失败：%s", strings.TrimSpace(string(out)))
	}

	appPath, err := locateExtractedAppBundle(extractDir)
	if err != nil {
		return "", err
	}

	meta, err := readBundleMetadata(ctx, filepath.Join(appPath, "Contents", "Info.plist"))
	if err != nil {
		return "", fmt.Errorf("读取新版本 Info.plist 失败：%w", err)
	}
	if meta.BundleID != expectedBundleID {
		return "", fmt.Errorf("安装包 Bundle ID 校验失败（预期 %s，实际 %s）", expectedBundleID, meta.BundleID)
	}
	if strings.TrimSpace(expectedVersion) != "" && CompareVersions(meta.ShortVersion, expectedVersion) != 0 {
		return "", fmt.Errorf("安装包内版本号不匹配（预期 v%s，实际 v%s）", normalizeVersionString(expectedVersion), normalizeVersionString(meta.ShortVersion))
	}
	if err := verifyMainExecutableArch(ctx, appPath, meta.Executable, runtime.GOARCH); err != nil {
		return "", err
	}

	verifyCmd := exec.CommandContext(ctx, "codesign", "--verify", "--deep", "--strict", appPath)
	if out, err := verifyCmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("新版本代码签名校验失败：%s", strings.TrimSpace(string(out)))
	}
	if strings.TrimSpace(currentAppPath) != "" {
		curTeam := readCodesignTeamID(ctx, currentAppPath)
		if curTeam != "" {
			newTeam := readCodesignTeamID(ctx, appPath)
			if newTeam != curTeam {
				return "", fmt.Errorf("新版本签名发布者与当前应用不一致（预期 Team %s，实际 %q）", curTeam, newTeam)
			}
		}
	}
	return appPath, nil
}

func verifyMainExecutableArch(ctx context.Context, appPath, executableName, goarch string) error {
	if strings.TrimSpace(executableName) == "" {
		return errors.New("新版本 Info.plist 缺少 CFBundleExecutable")
	}
	execPath := filepath.Join(appPath, "Contents", "MacOS", filepath.Base(executableName))
	info, err := os.Lstat(execPath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
		return errors.New("新版本缺少有效主程序二进制文件")
	}
	wantArch := "arm64"
	if goarch == "amd64" || goarch == "x86_64" {
		wantArch = "x86_64"
	}
	out, err := exec.CommandContext(ctx, "lipo", "-archs", execPath).Output()
	if err != nil {
		return errors.New("无法检测新版本主程序芯片架构")
	}
	archs := strings.Fields(string(out))
	if !slices.Contains(archs, wantArch) {
		return fmt.Errorf("安装包主程序架构不匹配（需要 %s，实际 %s）", wantArch, strings.Join(archs, ","))
	}
	return nil
}

func readCodesignTeamID(ctx context.Context, appPath string) string {
	out, err := exec.CommandContext(ctx, "codesign", "-dv", "--verbose=2", appPath).CombinedOutput()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "TeamIdentifier=") {
			val := strings.TrimSpace(strings.TrimPrefix(line, "TeamIdentifier="))
			if val != "" && !strings.EqualFold(val, "not set") {
				return val
			}
		}
	}
	return ""
}

func locateExtractedAppBundle(extractDir string) (string, error) {
	realRoot, err := filepath.EvalSymlinks(extractDir)
	if err != nil {
		return "", errors.New("无法校验解压根目录")
	}
	checkCandidate := func(p string) (string, error) {
		info, lerr := os.Lstat(p)
		if lerr != nil {
			return "", lerr
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", errors.New("更新包顶层应用路径非法（禁止符号链接）")
		}
		realP, rerr := filepath.EvalSymlinks(p)
		if rerr != nil {
			return "", errors.New("无法解析解压应用包路径")
		}
		rel, relErr := filepath.Rel(realRoot, realP)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, "../") {
			return "", errors.New("解压应用包越出安全目录范围")
		}
		return realP, nil
	}

	preferred := filepath.Join(extractDir, "Colab Tools.app")
	if _, lerr := os.Lstat(preferred); lerr == nil {
		return checkCandidate(preferred)
	}
	entries, err := os.ReadDir(extractDir)
	if err != nil {
		return "", errors.New("读取解压目录失败")
	}
	var apps []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".app") {
			apps = append(apps, filepath.Join(extractDir, e.Name()))
		}
	}
	if len(apps) == 1 {
		return checkCandidate(apps[0])
	}
	if len(apps) == 0 {
		return "", errors.New("更新压缩包内未找到有效的 .app 应用包")
	}
	return "", errors.New("更新压缩包内存在多个 .app，无法安全判定替换目标")
}

type bundleMetadata struct {
	BundleID     string
	ShortVersion string
	Executable   string
}

func readBundleMetadata(ctx context.Context, plistPath string) (bundleMetadata, error) {
	var meta bundleMetadata
	info, err := os.Lstat(plistPath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		return meta, errors.New("Info.plist 不存在或为非法符号链接")
	}
	raw, err := os.ReadFile(plistPath)
	if err != nil {
		return meta, err
	}
	if bytes.HasPrefix(raw, []byte("bplist")) {
		converted, convErr := exec.CommandContext(ctx, "plutil", "-convert", "xml1", "-o", "-", plistPath).Output()
		if convErr != nil {
			return meta, convErr
		}
		raw = converted
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dictDepth := 0
	var inKey, inString bool
	var curKey, pendingKey, curVal strings.Builder

	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return meta, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "dict":
				dictDepth++
				if dictDepth > 1 {
					pendingKey.Reset()
				}
			case "key":
				if dictDepth == 1 {
					inKey = true
					curKey.Reset()
				}
			case "string":
				if dictDepth == 1 && pendingKey.Len() > 0 {
					inString = true
					curVal.Reset()
				}
			default:
				if dictDepth == 1 {
					pendingKey.Reset()
				}
			}
		case xml.CharData:
			if inKey {
				curKey.Write(t)
			} else if inString {
				curVal.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "dict":
				dictDepth--
			case "key":
				if inKey {
					inKey = false
					pendingKey.Reset()
					pendingKey.WriteString(strings.TrimSpace(curKey.String()))
				}
			case "string":
				if inString {
					inString = false
					val := strings.TrimSpace(curVal.String())
					switch pendingKey.String() {
					case "CFBundleIdentifier":
						meta.BundleID = val
					case "CFBundleShortVersionString":
						meta.ShortVersion = val
					case "CFBundleExecutable":
						meta.Executable = val
					}
					pendingKey.Reset()
				}
			}
		}
	}
	if meta.BundleID == "" {
		return meta, errors.New("Info.plist 中未找到顶层 CFBundleIdentifier")
	}
	return meta, nil
}

// CheckInstallTargetWritable resolves the enclosing .app bundle path and ensures execPath sits under
// <bundle>/Contents/MacOS/ and the target parent directory is writable for atomic same-volume swap.
func CheckInstallTargetWritable(execPath string) (string, error) {
	if strings.TrimSpace(execPath) == "" {
		p, err := os.Executable()
		if err != nil {
			return "", errors.New("无法定位当前应用路径")
		}
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			p = resolved
		}
		execPath = p
	}
	clean := filepath.Clean(execPath)
	if strings.Contains(clean, "/AppTranslocation/") {
		return "", errors.New("当前应用正运行在 macOS 安全随机路径（App Translocation）下，无法原地覆盖。请先将「Colab Tools.app」拖入「应用程序（/Applications）」文件夹后重新打开，或前往 GitHub 手动下载新版")
	}

	bundlePath := findEnclosingAppBundle(clean)
	if bundlePath == "" {
		return "", errors.New("当前不是从 macOS .app 应用包运行，无法自动原地升级。请使用正式安装包或前往 GitHub Releases 手动下载")
	}
	if strings.HasPrefix(bundlePath, "/Volumes/") {
		return "", errors.New("当前应用运行在只读磁盘映像或外部卷（/Volumes）中，无法原地替换。请先拖入 /Applications 后再升级")
	}

	parentDir := filepath.Dir(bundlePath)
	probe, err := os.CreateTemp(parentDir, ".colab-tools-writecheck-*")
	if err != nil {
		return "", fmt.Errorf("当前应用目录（%s）没有写入权限，请先将应用移至 /Applications 或手动下载新版", parentDir)
	}
	probePath := probe.Name()
	_ = probe.Close()
	_ = os.Remove(probePath)
	return bundlePath, nil
}

func findEnclosingAppBundle(execPath string) string {
	// Require canonical macOS bundle executable layout: <bundle>.app/Contents/MacOS/<binary>
	macOSDir := filepath.Dir(execPath)
	if filepath.Base(macOSDir) != "MacOS" {
		return ""
	}
	contentsDir := filepath.Dir(macOSDir)
	if filepath.Base(contentsDir) != "Contents" {
		return ""
	}
	bundleDir := filepath.Dir(contentsDir)
	if !strings.HasSuffix(bundleDir, ".app") || len(bundleDir) <= len(".app") {
		return ""
	}
	return bundleDir
}

// BuildReplaceAndRelaunchScript generates a detached POSIX shell script that stages the verified new bundle
// on the same filesystem volume, waits for oldPID to exit, performs atomic same-volume mv swap,
// rolls back if launch fails, and only deletes backup/workDir once the new app successfully opens.
func BuildReplaceAndRelaunchScript(pid int, currentAppPath, newAppPath, workDir, handoverPath string) string {
	parentDir := filepath.Dir(currentAppPath)
	appBase := filepath.Base(currentAppPath)
	stagedNew := filepath.Join(parentDir, fmt.Sprintf(".%s.new.%d", appBase, pid))
	backupApp := filepath.Join(parentDir, fmt.Sprintf(".%s.bak.%d", appBase, pid))

	escCurrent := runner.ShellEscapePOSIX(currentAppPath)
	escNew := runner.ShellEscapePOSIX(newAppPath)
	escStaged := runner.ShellEscapePOSIX(stagedNew)
	escBackup := runner.ShellEscapePOSIX(backupApp)
	escWork := runner.ShellEscapePOSIX(workDir)
	escHandover := runner.ShellEscapePOSIX(handoverPath)

	cleanupHandoverLine := ""
	if strings.TrimSpace(handoverPath) != "" {
		cleanupHandoverLine = fmt.Sprintf("rm -f %s 2>/dev/null || true", escHandover)
	}

	return fmt.Sprintf(`#!/bin/sh
set -u
OLD_PID=%d

# 1. Stage new verified app on the same volume while the old app is still intact
rm -rf %s %s 2>/dev/null || true
if ! ditto %s %s; then
  rm -rf %s %s 2>/dev/null || true
  %s
  exit 1
fi
xattr -dr com.apple.quarantine %s 2>/dev/null || true

# 2. Wait for old app process to exit cleanly
i=0
while kill -0 "$OLD_PID" 2>/dev/null; do
  i=$((i + 1))
  if [ "$i" -ge 60 ]; then
    rm -rf %s %s 2>/dev/null || true
    %s
    exit 1
  fi
  sleep 0.5
done
sleep 0.3

# 3. Atomic same-volume swap with rollback on failure
if ! mv %s %s; then
  rm -rf %s %s 2>/dev/null || true
  %s
  open %s 2>/dev/null || true
  exit 1
fi

if ! mv %s %s; then
  mv %s %s 2>/dev/null || true
  rm -rf %s %s 2>/dev/null || true
  %s
  open %s 2>/dev/null || true
  exit 1
fi

# 4. Launch updated bundle; only discard backup after open succeeds
if open %s; then
  rm -rf %s %s 2>/dev/null || true
  exit 0
else
  rm -rf %s 2>/dev/null || true
  mv %s %s 2>/dev/null || true
  rm -rf %s 2>/dev/null || true
  %s
  open %s 2>/dev/null || true
  exit 1
fi
`,
		pid,
		escStaged, escBackup,
		escNew, escStaged,
		escStaged, escWork,
		cleanupHandoverLine,
		escStaged,
		escStaged, escWork,
		cleanupHandoverLine,
		escCurrent, escBackup,
		escStaged, escWork,
		cleanupHandoverLine,
		escCurrent,
		escStaged, escCurrent,
		escBackup, escCurrent,
		escStaged, escWork,
		cleanupHandoverLine,
		escCurrent,
		escCurrent,
		escBackup, escWork,
		escCurrent,
		escBackup, escCurrent,
		escWork,
		cleanupHandoverLine,
		escCurrent,
	)
}

// UpgradeHandoverAccount records an active running session's local state right before an in-app restart upgrade.
type UpgradeHandoverAccount struct {
	AccountID    string `json:"accountId"`
	Endpoint     string `json:"endpoint"`
	LocalSSHPort int    `json:"localSshPort,omitempty"`
	WasSSHTunnel bool   `json:"wasSshTunnel,omitempty"`
	IsVideoComfy bool   `json:"isVideoComfy,omitempty"`
	IsLLMProxy   bool   `json:"isLlmProxy,omitempty"`
}

// UpgradeHandover is a short-lived one-shot snapshot read by the newly launched version after an in-app upgrade.
type UpgradeHandover struct {
	CreatedAt     time.Time                `json:"createdAt"`
	ExpiresAt     time.Time                `json:"expiresAt"`
	FromVersion   string                   `json:"fromVersion"`
	TargetVersion string                   `json:"targetVersion"`
	Accounts      []UpgradeHandoverAccount `json:"accounts"`
}

// UpgradeHandoverPath returns the canonical path for the temporary upgrade handover snapshot.
func UpgradeHandoverPath() string {
	return filepath.Join(core.ConfigDir(), "upgrade_handover.json")
}

// SaveUpgradeHandover atomically writes the handover snapshot with 0600 permissions.
func SaveUpgradeHandover(path string, h UpgradeHandover) error {
	if strings.TrimSpace(path) == "" {
		path = UpgradeHandoverPath()
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".upgrade_handover.%s.tmp", uuid.New().String()[:8]))
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// ConsumeUpgradeHandover atomically claims and deletes the handover snapshot file.
// Returns nil if the file does not exist, cannot be parsed, or has expired.
func ConsumeUpgradeHandover(path string, now time.Time) *UpgradeHandover {
	if strings.TrimSpace(path) == "" {
		path = UpgradeHandoverPath()
	}
	claimed := fmt.Sprintf("%s.claimed.%d.%s", path, os.Getpid(), uuid.New().String()[:6])
	if err := os.Rename(path, claimed); err != nil {
		return nil
	}
	raw, err := os.ReadFile(claimed)
	_ = os.Remove(claimed)
	if err != nil {
		return nil
	}
	var h UpgradeHandover
	if err := json.Unmarshal(raw, &h); err != nil {
		return nil
	}
	if !h.ExpiresAt.IsZero() && now.After(h.ExpiresAt) {
		return nil
	}
	return &h
}
