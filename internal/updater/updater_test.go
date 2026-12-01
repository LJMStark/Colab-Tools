package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.3.29", "0.3.30", -1},
		{"v0.3.30", "0.3.30", 0},
		{"0.10.0", "0.3.99", 1},
		{"1.0.0", "0.9.9", 1},
		{"0.3.30-beta.1", "0.3.30", -1},
		{"0.3.30", "0.3.30-rc.1", 1},
	}
	for _, tc := range cases {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Fatalf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestCheckLatestAndDownloadVerifySHA256(t *testing.T) {
	zipBytes := []byte("fake-zip-payload-for-sha256-verification")
	sum := sha256.Sum256(zipBytes)
	goodHex := hex.EncodeToString(sum[:])

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.3.30",
				"name":     "Colab Tools v0.3.30",
				"body":     "- 新增应用内自动升级\n- 拆分 A100 高配/标准",
				"html_url": "https://github.com/LJMStark/Colab-Tools/releases/tag/v0.3.30",
				"assets": []map[string]any{
					{
						"name":                 "Colab-Tools-v0.3.30-macOS-arm64.zip",
						"browser_download_url": srvURL + "/dl/arm64.zip",
						"digest":               "sha256:" + goodHex,
					},
					{
						"name":                 "Colab-Tools-v0.3.30-macOS-x86_64.zip",
						"browser_download_url": srvURL + "/dl/x86_64.zip",
						"digest":               "sha256:" + strings.Repeat("a", 64),
					},
				},
			})
		case "/dl/arm64.zip":
			_, _ = w.Write(zipBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	cli := &Client{
		LatestReleaseURL: srv.URL + "/releases/latest",
		HTTPClient:       srv.Client(),
		Platform:         "darwin",
		Arch:             "arm64",
	}
	info, hasUpdate, err := cli.CheckLatest(context.Background(), "0.3.29")
	if err != nil {
		t.Fatalf("CheckLatest failed: %v", err)
	}
	if !hasUpdate || info == nil || info.Version != "0.3.30" || info.SHA256 != goodHex {
		t.Fatalf("unexpected CheckLatest result: has=%v info=%+v", hasUpdate, info)
	}
	if !strings.HasSuffix(info.AssetName, "macOS-arm64.zip") {
		t.Fatalf("expected arm64 asset, got %q", info.AssetName)
	}

	// Same version must report hasUpdate=false
	if _, newer, err := cli.CheckLatest(context.Background(), "0.3.30"); err != nil || newer {
		t.Fatalf("expected hasUpdate=false for same version, got newer=%v err=%v", newer, err)
	}

	// Verify download succeeds with matching SHA-256
	zipPath, workDir, err := cli.DownloadAndVerifySHA256(context.Background(), *info, nil)
	if err != nil {
		t.Fatalf("DownloadAndVerifySHA256 failed: %v", err)
	}
	defer os.RemoveAll(workDir)
	if _, statErr := os.Stat(zipPath); statErr != nil {
		t.Fatalf("expected downloaded zip at %s, err=%v", zipPath, statErr)
	}

	// Tampered SHA-256 must fail and reject
	bad := *info
	bad.SHA256 = strings.Repeat("0", 64)
	if _, badDir, err := cli.DownloadAndVerifySHA256(context.Background(), bad, nil); err == nil {
		_ = os.RemoveAll(badDir)
		t.Fatal("expected SHA-256 mismatch error")
	}
}

func TestCheckInstallTargetWritableAndReplaceScript(t *testing.T) {
	// App Translocation must be rejected
	if _, err := CheckInstallTargetWritable("/private/var/folders/xx/AppTranslocation/ABC/d/Colab Tools.app/Contents/MacOS/Colab Tools"); err == nil {
		t.Fatal("expected AppTranslocation path rejected")
	}
	// Non-.app dev binary must be rejected
	if _, err := CheckInstallTargetWritable("/tmp/go-build/exe/colab-tools"); err == nil {
		t.Fatal("expected non-.app executable rejected")
	}
	// Writable temp .app bundle succeeds
	tmpDir := t.TempDir()
	fakeExec := filepath.Join(tmpDir, "Colab Tools.app", "Contents", "MacOS", "Colab Tools")
	if err := os.MkdirAll(filepath.Dir(fakeExec), 0o755); err != nil {
		t.Fatal(err)
	}
	bundlePath, err := CheckInstallTargetWritable(fakeExec)
	if err != nil {
		t.Fatalf("expected writable .app accepted, got %v", err)
	}
	if bundlePath != filepath.Join(tmpDir, "Colab Tools.app") {
		t.Fatalf("unexpected bundlePath: %q", bundlePath)
	}

	script := BuildReplaceAndRelaunchScript(12345, "/Applications/Colab Tools.app", "/tmp/stage/Colab Tools.app", "/tmp/stage", "/tmp/handover.json")
	for _, want := range []string{"OLD_PID=12345", "kill -0 \"$OLD_PID\"", ".Colab Tools.app.new.12345", ".Colab Tools.app.bak.12345", "ditto", "com.apple.quarantine", "if open '/Applications/Colab Tools.app'; then"} {
		if !strings.Contains(script, want) {
			t.Fatalf("expected replace script to contain %q, got:\n%s", want, script)
		}
	}
	// Non-Contents/MacOS binary inside a .app dir must be rejected
	if _, err := CheckInstallTargetWritable(filepath.Join(tmpDir, "Colab Tools.app", "Contents", "Resources", "helper")); err == nil {
		t.Fatal("expected binary outside Contents/MacOS rejected")
	}
}

func TestSecurityGuardsURLZipSlipAndTempCleanup(t *testing.T) {
	// SafeReleasePageURL must block file:// and non-repo hosts
	if got := SafeReleasePageURL("file:///etc/passwd"); got != DefaultReleasesWebURL {
		t.Fatalf("expected file:// rejected, got %q", got)
	}
	if got := SafeReleasePageURL("https://evil.example.com/LJMStark/Colab-Tools/releases"); got != DefaultReleasesWebURL {
		t.Fatalf("expected untrusted host rejected, got %q", got)
	}
	if got := SafeReleasePageURL("https://github.com/LJMStark/Colab-Tools/releases/tag/v0.3.30"); !strings.HasSuffix(got, "/v0.3.30") {
		t.Fatalf("expected valid repo release URL accepted, got %q", got)
	}

	// SHA-256 mismatch must actually remove temp dir on disk (verify no leftover dir)
	tmpRoot := t.TempDir()
	t.Setenv("TMPDIR", tmpRoot)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("tampered-zip-bytes"))
	}))
	defer srv.Close()
	cli := &Client{LatestReleaseURL: srv.URL, HTTPClient: srv.Client(), Platform: "darwin", Arch: "arm64"}
	_, _, err := cli.DownloadAndVerifySHA256(context.Background(), ReleaseInfo{
		Version:     "0.3.30",
		AssetName:   "Colab-Tools-v0.3.30-macOS-arm64.zip",
		DownloadURL: srv.URL + "/bad.zip",
		SHA256:      strings.Repeat("f", 64),
	}, nil)
	if err == nil {
		t.Fatal("expected SHA-256 mismatch error")
	}
	entries, rerr := os.ReadDir(tmpRoot)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if len(entries) != 0 {
		t.Fatalf("expected temp dir cleaned up after SHA-256 mismatch, leftover=%v", entries)
	}
}

func TestCheckLatestFallbackChecksumFileAndRejectMissingSHA256(t *testing.T) {
	zipBytes := []byte("fallback-checksum-zip-data")
	sum := sha256.Sum256(zipBytes)
	goodHex := hex.EncodeToString(sum[:])

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.3.31",
				"name":     "Colab Tools v0.3.31",
				"body":     "### 更新说明\n- 修复热升级隧道恢复",
				"html_url": "https://github.com/LJMStark/Colab-Tools/releases/tag/v0.3.31",
				"assets": []map[string]any{
					{
						"name":                 "Colab-Tools-v0.3.31-macOS-x86_64.zip",
						"browser_download_url": srvURL + "/dl/x86_64.zip",
					},
					{
						"name":                 "SHA256SUMS.txt",
						"browser_download_url": srvURL + "/dl/SHA256SUMS.txt",
					},
				},
			})
		case "/dl/SHA256SUMS.txt":
			_, _ = w.Write([]byte(goodHex + "  Colab-Tools-v0.3.31-macOS-x86_64.zip\n"))
		case "/dl/x86_64.zip":
			_, _ = w.Write(zipBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	cli := &Client{
		LatestReleaseURL: srv.URL + "/releases/latest",
		HTTPClient:       srv.Client(),
		Platform:         "darwin",
		Arch:             "amd64",
	}
	info, hasUpdate, err := cli.CheckLatest(context.Background(), "0.3.29")
	if err != nil {
		t.Fatalf("CheckLatest fallback failed: %v", err)
	}
	if !hasUpdate || info == nil || info.SHA256 != goodHex || info.SummaryLine() != "更新说明" {
		t.Fatalf("unexpected fallback result: has=%v info=%+v summary=%q", hasUpdate, info, info.SummaryLine())
	}

	// Missing SHA-256 must be rejected before download
	noSHA := *info
	noSHA.SHA256 = ""
	if _, dir, err := cli.DownloadAndVerifySHA256(context.Background(), noSHA, nil); err == nil {
		_ = os.RemoveAll(dir)
		t.Fatal("expected missing SHA-256 to be rejected")
	}
}

func TestUpgradeHandoverSaveConsumeAndTTL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upgrade_handover.json")
	now := time.Now()
	h := UpgradeHandover{
		CreatedAt:     now,
		ExpiresAt:     now.Add(3 * time.Minute),
		FromVersion:   "0.3.29",
		TargetVersion: "0.3.30",
		Accounts: []UpgradeHandoverAccount{
			{AccountID: "acc-1", Endpoint: "ep-1", LocalSSHPort: 8188, WasSSHTunnel: true, IsVideoComfy: true},
		},
	}
	if err := SaveUpgradeHandover(path, h); err != nil {
		t.Fatalf("SaveUpgradeHandover failed: %v", err)
	}
	got := ConsumeUpgradeHandover(path, now.Add(30*time.Second))
	if got == nil || len(got.Accounts) != 1 || got.Accounts[0].LocalSSHPort != 8188 {
		t.Fatalf("expected valid handover consumed, got %+v", got)
	}
	// Second consume must return nil (one-shot)
	if again := ConsumeUpgradeHandover(path, now.Add(35*time.Second)); again != nil {
		t.Fatalf("expected one-shot handover deleted after consume, got %+v", again)
	}
	// Expired handover must return nil
	h.ExpiresAt = now.Add(-1 * time.Second)
	_ = SaveUpgradeHandover(path, h)
	if expired := ConsumeUpgradeHandover(path, now); expired != nil {
		t.Fatalf("expected expired handover ignored, got %+v", expired)
	}
}

func TestRealMacOSBundleVerifyAndAtomicReplaceScriptE2E(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS-only real ditto/codesign/replace E2E")
	}

	// 1. Execute real replace script via /bin/sh + macOS ditto: success path and open-failure rollback path
	for _, tc := range []struct {
		name       string
		openFail   bool
		wantMarker string
		wantExitOK bool
	}{
		{"atomic_swap_success", false, "new-v2", true},
		{"open_fail_rolls_back_old", true, "old-v1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			appsDir := filepath.Join(root, "Applications")
			workDir := filepath.Join(root, "work")
			binDir := filepath.Join(root, "bin")
			for _, d := range []string{appsDir, workDir, binDir} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}

			curApp := filepath.Join(appsDir, "Colab Tools.app")
			newApp := filepath.Join(workDir, "extracted", "Colab Tools.app")
			if err := os.MkdirAll(filepath.Join(curApp, "Contents"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(newApp, "Contents"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(curApp, "Contents", "marker.txt"), []byte("old-v1"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(newApp, "Contents", "marker.txt"), []byte("new-v2"), 0o644); err != nil {
				t.Fatal(err)
			}

			handoverPath := filepath.Join(root, "upgrade_handover.json")
			if err := os.WriteFile(handoverPath, []byte(`{"accounts":[]}`), 0o600); err != nil {
				t.Fatal(err)
			}

			// Stub `open` in PATH so script exercises real ditto/mv/xattr without popping GUI windows during test
			openLog := filepath.Join(root, "open.log")
			openScript := "#!/bin/sh\necho \"$@\" >> " + openLog + "\nexit 0\n"
			if tc.openFail {
				openScript = "#!/bin/sh\necho \"$@\" >> " + openLog + "\nexit 1\n"
			}
			if err := os.WriteFile(filepath.Join(binDir, "open"), []byte(openScript), 0o700); err != nil {
				t.Fatal(err)
			}

			// Spawn a short-lived dummy process so kill -0 waits for real PID exit
			dummy := exec.Command("/bin/sleep", "0.2")
			if err := dummy.Start(); err != nil {
				t.Fatal(err)
			}
			go func() { _ = dummy.Wait() }()

			script := BuildReplaceAndRelaunchScript(dummy.Process.Pid, curApp, newApp, workDir, handoverPath)
			scriptPath := filepath.Join(workDir, "replace.sh")
			if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}

			cmd := exec.Command("/bin/sh", scriptPath)
			cmd.Env = append(os.Environ(), "PATH="+binDir+":/usr/bin:/bin")
			out, err := cmd.CombinedOutput()
			if tc.wantExitOK && err != nil {
				t.Fatalf("expected replace script success, err=%v out=%s", err, string(out))
			}
			if !tc.wantExitOK && err == nil {
				t.Fatalf("expected replace script failure on open error, out=%s", string(out))
			}

			gotMarker, rerr := os.ReadFile(filepath.Join(curApp, "Contents", "marker.txt"))
			if rerr != nil {
				t.Fatalf("expected app marker readable after %s, err=%v", tc.name, rerr)
			}
			if string(gotMarker) != tc.wantMarker {
				t.Fatalf("after %s: marker=%q, want %q", tc.name, string(gotMarker), tc.wantMarker)
			}
			if _, serr := os.Stat(workDir); !os.IsNotExist(serr) {
				t.Fatalf("expected workDir cleaned up after %s", tc.name)
			}
			if !tc.wantExitOK {
				if _, herr := os.Stat(handoverPath); !os.IsNotExist(herr) {
					t.Fatalf("expected handover file cleaned up on rollback")
				}
			}
		})
	}

	// 2. If a real packaged macOS zip exists under build/, verify CheckLatest -> DownloadAndVerifySHA256 -> ExtractAndVerifyAppBundle end-to-end
	wantSuffix, err := assetSuffixForArch(runtime.GOARCH)
	if err != nil {
		return
	}
	matches, _ := filepath.Glob(filepath.Join("..", "..", "build", "Colab-Tools-v*-"+wantSuffix))
	if len(matches) == 0 {
		// Case-insensitive lookup for macOS-arm64.zip / macOS-x86_64.zip
		allZips, _ := filepath.Glob(filepath.Join("..", "..", "build", "Colab-Tools-v*.zip"))
		for _, z := range allZips {
			if strings.HasSuffix(strings.ToLower(z), wantSuffix) {
				matches = append(matches, z)
			}
		}
	}
	if len(matches) == 0 {
		return
	}
	realZip := matches[0]
	rawZip, err := os.ReadFile(realZip)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(rawZip)
	zipHex := hex.EncodeToString(sum[:])
	zipBase := filepath.Base(realZip)
	ver := strings.TrimPrefix(zipBase, "Colab-Tools-v")
	if idx := strings.Index(ver, "-macOS-"); idx > 0 {
		ver = ver[:idx]
	}

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v" + ver,
				"name":     "Colab Tools v" + ver,
				"html_url": "https://github.com/LJMStark/Colab-Tools/releases/tag/v" + ver,
				"assets": []map[string]any{
					{
						"name":                 zipBase,
						"browser_download_url": srvURL + "/dl/" + zipBase,
						"digest":               "sha256:" + zipHex,
						"size":                 len(rawZip),
					},
				},
			})
		case "/dl/" + zipBase:
			_, _ = w.Write(rawZip)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	cli := &Client{LatestReleaseURL: srv.URL + "/latest", HTTPClient: srv.Client(), Platform: "darwin", Arch: runtime.GOARCH}
	info, hasUpdate, err := cli.CheckLatest(context.Background(), "0.0.1")
	if err != nil || !hasUpdate || info == nil {
		t.Fatalf("real zip CheckLatest failed: has=%v info=%+v err=%v", hasUpdate, info, err)
	}
	zipPath, workDir, err := cli.DownloadAndVerifySHA256(context.Background(), *info, nil)
	if err != nil {
		t.Fatalf("real zip DownloadAndVerifySHA256 failed: %v", err)
	}
	defer os.RemoveAll(workDir)

	appPath, err := ExtractAndVerifyAppBundle(context.Background(), zipPath, workDir, DefaultBundleID, ver, "")
	if err != nil {
		t.Fatalf("real zip ExtractAndVerifyAppBundle failed: %v", err)
	}
	if !strings.HasSuffix(appPath, "Colab Tools.app") {
		t.Fatalf("unexpected extracted app path: %q", appPath)
	}
}
