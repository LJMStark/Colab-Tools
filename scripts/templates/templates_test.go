package templates

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func extractBetween(t *testing.T, src, startMarker, endMarker string) string {
	t.Helper()
	i := strings.Index(src, startMarker)
	if i < 0 {
		t.Fatalf("start marker not found: %q", startMarker)
	}
	rest := src[i:]
	j := strings.Index(rest, endMarker)
	if j < 0 {
		t.Fatalf("end marker not found after %q: %q", startMarker, endMarker)
	}
	return rest[:j]
}

func TestComfyUIDeployGGUFNodeInstallBehavior(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	installBlock := extractBetween(t, ComfyUIDeployScript, "# H3-specific custom nodes\n", "\n# Server-side workflow missing-model downloader")
	customVerifyBlock := extractBetween(t, ComfyUIDeployScript, "# Verify required GGUF nodes exist whenever custom weights include .gguf files.\n", "\n      ;;")

	runInstall := func(t *testing.T, variant, failRepo string, withCustomGGUF bool) (string, error) {
		t.Helper()
		tmp := t.TempDir()
		comfyDir := filepath.Join(tmp, "ComfyUI")
		binDir := filepath.Join(tmp, "bin")
		logFile := filepath.Join(tmp, "git.log")
		if err := os.MkdirAll(filepath.Join(comfyDir, "custom_nodes"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(comfyDir, "models", "diffusion_models"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if withCustomGGUF {
			ggufPath := filepath.Join(comfyDir, "models", "diffusion_models", "team", "my.gguf")
			if err := os.MkdirAll(filepath.Dir(ggufPath), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(ggufPath, []byte("gguf"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		fakeGit := `#!/usr/bin/env bash
set -euo pipefail
echo "$*" >> "$FAKE_GIT_LOG"
repo="$4"
dst="$5"
if [ -n "${FAIL_REPO:-}" ] && [[ "$repo" == *"$FAIL_REPO"* ]]; then
  exit 1
fi
mkdir -p "$dst"
`
		if err := os.WriteFile(filepath.Join(binDir, "git"), []byte(fakeGit), 0o755); err != nil {
			t.Fatal(err)
		}
		harness := "#!/usr/bin/env bash\nset -euo pipefail\nfail_deploy() { echo \"FAIL_DEPLOY:$1\" >&2; exit 42; }\n" + installBlock + "\n"
		if withCustomGGUF {
			harness += customVerifyBlock + "\n"
		}
		cmd := exec.Command("bash", "-c", harness)
		cmd.Env = append(os.Environ(),
			"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
			"COMFY_DIR="+comfyDir,
			"COMFY_RECIPE=h3",
			"H3_VARIANT="+variant,
			"FAKE_GIT_LOG="+logFile,
			"FAIL_REPO="+failRepo,
		)
		out, err := cmd.CombinedOutput()
		logBytes, _ := os.ReadFile(logFile)
		return string(logBytes) + "\n" + string(out), err
	}

	t.Run("flash_gguf installs HyperFlow-Flash and ComfyUI-GGUF", func(t *testing.T) {
		out, err := runInstall(t, "flash_gguf", "", false)
		if err != nil {
			t.Fatalf("unexpected error: %v\n%s", err, out)
		}
		if !strings.Contains(out, "Video-Rebirth/ComfyUI-HyperFlow-Flash.git") {
			t.Fatalf("expected HyperFlow-Flash clone, got:\n%s", out)
		}
		if !strings.Contains(out, "city96/ComfyUI-GGUF.git") {
			t.Fatalf("expected city96/ComfyUI-GGUF clone, got:\n%s", out)
		}
	})

	t.Run("flash_gguf aborts when ComfyUI-GGUF clone fails", func(t *testing.T) {
		out, err := runInstall(t, "flash_gguf", "ComfyUI-GGUF", false)
		if err == nil || !strings.Contains(out, "FAIL_DEPLOY:安装必需节点 ComfyUI-GGUF 失败") {
			t.Fatalf("expected fail_deploy on ComfyUI-GGUF failure, err=%v out=%s", err, out)
		}
	})

	t.Run("custom with gguf aborts when ComfyUI-GGUF clone fails", func(t *testing.T) {
		out, err := runInstall(t, "custom", "ComfyUI-GGUF", true)
		if err == nil || !strings.Contains(out, "FAIL_DEPLOY:自定义模式检测到 GGUF 权重") {
			t.Fatalf("expected fail_deploy for custom GGUF missing ComfyUI-GGUF, err=%v out=%s", err, out)
		}
	})
}

func TestComfyUIDeployStarterWorkflowGGUFRewrite(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	pyBlock := extractBetween(t, ComfyUIDeployScript, "python3 - \"$COMFY_DIR\" \"$LOCAL_WF_DIR\" <<'PY' || true\n", "\nPY\n")
	pyCode := strings.TrimPrefix(pyBlock, "python3 - \"$COMFY_DIR\" \"$LOCAL_WF_DIR\" <<'PY' || true\n")

	makeWorkflow := func(tag string) string {
		doc := map[string]any{
			"meta_tag": tag,
			"nodes": []any{
				map[string]any{
					"id":             1,
					"type":           "HyperFlowLoader",
					"widgets_values": []any{"minimax_h3_fl2va_hyperflow_flash_14b-Q4_K_M.gguf"},
					"widgets_values_named": map[string]any{
						"unet_name": "minimax_h3_fl2va_hyperflow_flash_14b-Q4_K_M.gguf",
					},
				},
			},
		}
		b, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	runStarter := func(t *testing.T, variant, quant, actualFl2va string, templates map[string]string, models []string) map[string]any {
		t.Helper()
		tmp := t.TempDir()
		comfyDir := filepath.Join(tmp, "ComfyUI")
		wfDir := filepath.Join(comfyDir, "user", "default", "workflows")
		exDir := filepath.Join(comfyDir, "custom_nodes", "ComfyUI-HyperFlow-Flash", "example_workflows")
		if err := os.MkdirAll(exDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, content := range templates {
			if err := os.WriteFile(filepath.Join(exDir, name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for _, rel := range models {
			p := filepath.Join(comfyDir, "models", "diffusion_models", rel)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		scriptPath := filepath.Join(tmp, "starter.py")
		if err := os.WriteFile(scriptPath, []byte(pyCode), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("python3", scriptPath, comfyDir, wfDir)
		cmd.Env = append(os.Environ(),
			"COMFY_RECIPE=h3",
			"H3_VARIANT="+variant,
			"H3_GGUF_QUANT="+quant,
			"ACTUAL_FL2VA_MODEL="+actualFl2va,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("starter python failed: %v\n%s", err, string(out))
		}
		entries, err := os.ReadDir(wfDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 {
			t.Fatalf("expected 1 generated workflow, got %d", len(entries))
		}
		raw, err := os.ReadFile(filepath.Join(wfDir, entries[0].Name()))
		if err != nil {
			t.Fatal(err)
		}
		var parsed map[string]any
		if err := json.Unmarshal(raw, &parsed); err != nil {
			t.Fatal(err)
		}
		return parsed
	}

	t.Run("flash_gguf falls back to hyperflow_i2v.json and rewrites both widget fields for Q8_0", func(t *testing.T) {
		got := runStarter(t, "flash_gguf", "Q8_0", "minimax_h3_fl2va_hyperflow_flash_14b-Q8_0.gguf", map[string]string{
			"hyperflow_i2v.json":      makeWorkflow("upstream_gguf"),
			"hyperflow_i2v_int8.json": makeWorkflow("wrong_int8"),
		}, nil)
		if got["meta_tag"] != "upstream_gguf" {
			t.Fatalf("expected upstream_gguf template, got %v", got["meta_tag"])
		}
		node := got["nodes"].([]any)[0].(map[string]any)
		wv := node["widgets_values"].([]any)[0].(string)
		wvn := node["widgets_values_named"].(map[string]any)["unet_name"].(string)
		want := "minimax_h3_fl2va_hyperflow_flash_14b-Q8_0.gguf"
		if wv != want || wvn != want {
			t.Fatalf("widget mismatch: widgets_values=%q widgets_values_named=%q want=%q", wv, wvn, want)
		}
	})

	t.Run("flash_gguf prefers legacy hyperflow_i2v_gguf.json when present", func(t *testing.T) {
		got := runStarter(t, "flash_gguf", "Q4_K_M", "minimax_h3_fl2va_hyperflow_flash_14b-Q4_K_M.gguf", map[string]string{
			"hyperflow_i2v_gguf.json": makeWorkflow("legacy_gguf"),
			"hyperflow_i2v.json":      makeWorkflow("upstream_gguf"),
		}, nil)
		if got["meta_tag"] != "legacy_gguf" {
			t.Fatalf("expected legacy_gguf template preference, got %v", got["meta_tag"])
		}
	})

	t.Run("custom drive-only preserves subdirectory path for GGUF weights", func(t *testing.T) {
		got := runStarter(t, "custom", "Q4_K_M", "", map[string]string{
			"hyperflow_i2v.json": makeWorkflow("upstream_gguf"),
		}, []string{"team/my_fl2va.gguf"})
		node := got["nodes"].([]any)[0].(map[string]any)
		wv := node["widgets_values"].([]any)[0].(string)
		wvn := node["widgets_values_named"].(map[string]any)["unet_name"].(string)
		if wv != "team/my_fl2va.gguf" || wvn != "team/my_fl2va.gguf" {
			t.Fatalf("expected subdir relative path preserved, got %q / %q", wv, wvn)
		}
	})
}

func TestComfyUIDeployBuiltinNodesVariantAndCaseSensitivity(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	flushBlock := extractBetween(t, ComfyUIDeployScript, "cat > /tmp/colab-tools-flush.py <<'PY'\n", "\nPY\n")
	flushCode := strings.TrimPrefix(flushBlock, "cat > /tmp/colab-tools-flush.py <<'PY'\n")

	runSnapshot := func(t *testing.T, variant string, dirs []string) []string {
		t.Helper()
		tmp := t.TempDir()
		comfyDir := filepath.Join(tmp, "ComfyUI")
		driveDir := filepath.Join(tmp, "Drive")
		for _, d := range dirs {
			gitCfg := filepath.Join(comfyDir, "custom_nodes", d, ".git", "config")
			if err := os.MkdirAll(filepath.Dir(gitCfg), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(gitCfg, []byte("[remote \"origin\"]\n\turl = https://github.com/example/"+d+".git\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(driveDir, 0o755); err != nil {
			t.Fatal(err)
		}
		scriptPath := filepath.Join(tmp, "flush.py")
		if err := os.WriteFile(scriptPath, []byte(flushCode), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("python3", "-c", `import importlib.util, sys
spec = importlib.util.spec_from_file_location("flush", sys.argv[1])
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
mod.save_custom_nodes_snapshot()`, scriptPath)
		cmd.Env = append(os.Environ(),
			"COMFY_DIR="+comfyDir,
			"COMFY_RECIPE=h3",
			"H3_VARIANT="+variant,
			"DRIVE_WORKSPACE_ROOT="+driveDir,
			"DRIVE_MOUNT_CHECK="+driveDir,
			"RESTORE_CUSTOM_NODES_SNAPSHOT=1",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("flush snapshot failed: %v\n%s", err, string(out))
		}
		raw, err := os.ReadFile(filepath.Join(driveDir, "snapshots", "custom_nodes.json"))
		if err != nil {
			t.Fatal(err)
		}
		var snap struct {
			Nodes []struct {
				Dir string `json:"dir"`
			} `json:"nodes"`
		}
		if err := json.Unmarshal(raw, &snap); err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, n := range snap.Nodes {
			names = append(names, n.Dir)
		}
		return names
	}

	flashNodes := runSnapshot(t, "flash", []string{"ComfyUI-GGUF", "ComfyUI-HyperFlow-Flash", "UserCustomNode"})
	if !strings.Contains(strings.Join(flashNodes, ","), "ComfyUI-GGUF") {
		t.Fatalf("flash variant should preserve user-installed ComfyUI-GGUF in snapshot, got %v", flashNodes)
	}
	ggufNodes := runSnapshot(t, "flash_gguf", []string{"ComfyUI-GGUF", "comfyui-gguf", "ComfyUI-HyperFlow-Flash", "UserCustomNode"})
	if strings.Contains(strings.ToLower(strings.Join(ggufNodes, ",")), "gguf") {
		t.Fatalf("flash_gguf variant should exclude ComfyUI-GGUF (case-insensitive) from snapshot, got %v", ggufNodes)
	}
	if len(ggufNodes) != 1 || ggufNodes[0] != "UserCustomNode" {
		t.Fatalf("expected only UserCustomNode in flash_gguf snapshot, got %v", ggufNodes)
	}
}

func TestLLMProxyQwen4MultiShardAndVRAMBudgetResolver(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	startMarker := "MODEL_PLAN=\"$(python3 - \"$HF_REPO\" \"$VRAM_MB\" \"$VALID_FORCE_FILE\" \"$AUTO_REPAIR_LORA\" \"$MODEL_DIR\" \"$DRIVE_MODELS\" \"$DRIVE_AVAILABLE\" <<'PY'\n"
	pyBlock := extractBetween(t, LLMProxyScript, startMarker, "\nPY\n")
	pyCode := strings.TrimPrefix(pyBlock, startMarker)

	gib := float64(1024 * 1024 * 1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		doc := map[string]any{
			"siblings": []map[string]any{
				{"rfilename": "Qwen4-35B-A3B-Uncensored-AD-IQ2_XS-00001-of-00002.gguf", "size": int64(11.84 * gib)},
				{"rfilename": "Qwen4-35B-A3B-Uncensored-AD-IQ2_XS-00002-of-00002.gguf", "size": int64(10.73 * gib)},
				{"rfilename": "Qwen4-35B-A3B-Uncensored-AD-IQ3_S-00001-of-00002.gguf", "size": int64(18.22 * gib)},
				{"rfilename": "Qwen4-35B-A3B-Uncensored-AD-IQ3_S-00002-of-00002.gguf", "size": int64(10.73 * gib)},
				{"rfilename": "Qwen4-35B-A3B-Uncensored-AD-Q5_K_M-00001-of-00002.gguf", "size": int64(26.35 * gib)},
				{"rfilename": "Qwen4-35B-A3B-Uncensored-AD-Q5_K_M-00002-of-00002.gguf", "size": int64(14.31 * gib)},
				{"rfilename": "Qwen4-35B-A3B-Uncensored-AD-Q6_K-00001-of-00002.gguf", "size": 32381690144},
				{"rfilename": "Qwen4-35B-A3B-Uncensored-AD-Q6_K-00002-of-00002.gguf", "size": 21760487616},
				{"rfilename": "Qwen4-35B-A3B-Uncensored-Q8_0-00001-of-00002.gguf", "size": int64(35.61 * gib)},
				{"rfilename": "Qwen4-35B-A3B-Uncensored-Q8_0-00002-of-00002.gguf", "size": int64(20.27 * gib)},
				{"rfilename": "Qwen4-35B-A3B-Uncensored-Repair-LoRA.gguf", "size": int64(4006208)},
				{"rfilename": "mmproj-Qwen4-35B-A3B-BF16.gguf", "size": int64(0.84 * gib)},
				{"rfilename": "recompute-20261205/gguf/Qwen4-35B-A3B-Uncensored-AD-Q4_K_M.gguf", "size": int64(35.93 * gib)},
			},
		}
		_ = json.NewEncoder(w).Encode(doc)
	}))
	defer srv.Close()

	patchedPy := strings.Replace(pyCode, `https://huggingface.co`, srv.URL, 1)
	tmp := t.TempDir()
	scriptPath := filepath.Join(tmp, "resolve.py")
	if err := os.WriteFile(scriptPath, []byte(patchedPy), 0o600); err != nil {
		t.Fatal(err)
	}

	type planOut struct {
		Primary string   `json:"primary"`
		Shards  []string `json:"shards"`
		LoRA    string   `json:"lora"`
		Qwen4   string   `json:"qwen4"`
	}
	runPlan := func(vramMB string) planOut {
		t.Helper()
		cmd := exec.Command("python3", scriptPath, "AtomicChat/Qwen4-35B-A3B-Uncensored-GGUF", vramMB, "", "1", tmp, tmp, "0")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("resolver failed for vram=%s: %v\n%s", vramMB, err, string(out))
		}
		var p planOut
		if err := json.Unmarshal(out, &p); err != nil {
			t.Fatalf("parse plan JSON %q: %v", string(out), err)
		}
		return p
	}

	// T4 15GB -> picks AD-IQ2_XS (11.84 GiB shard 1) + both shards + Repair LoRA
	pT4 := runPlan("15360")
	if !strings.Contains(pT4.Primary, "AD-IQ2_XS-00001-of-00002.gguf") || len(pT4.Shards) != 2 || pT4.LoRA != "Qwen4-35B-A3B-Uncensored-Repair-LoRA.gguf" || pT4.Qwen4 != "1" {
		t.Fatalf("T4 plan mismatch: %+v", pT4)
	}
	// L4 22.5GB -> picks AD-IQ3_S (18.22 GiB shard 1)
	pL4 := runPlan("23034")
	if !strings.Contains(pL4.Primary, "AD-IQ3_S-00001-of-00002.gguf") || len(pL4.Shards) != 2 {
		t.Fatalf("L4 plan mismatch: %+v", pL4)
	}
	// A100 40GB -> picks AD-Q6_K with room for cache.
	pA100Std := runPlan("40960")
	if !strings.Contains(pA100Std.Primary, "AD-Q6_K-00001-of-00002.gguf") || len(pA100Std.Shards) != 2 {
		t.Fatalf("A100 40GB plan mismatch: %+v", pA100Std)
	}
	// A100/H100 80GB -> picks Q8_0 (35.61 GiB shard 1)
	p80G := runPlan("81920")
	if !strings.Contains(p80G.Primary, "Q8_0-00001-of-00002.gguf") || len(p80G.Shards) != 2 {
		t.Fatalf("80GB plan mismatch: %+v", p80G)
	}
	for _, forced := range []string{"", "missing.gguf"} {
		cmd := exec.Command("python3", scriptPath, "AtomicChat/Qwen4-35B-A3B-Uncensored-GGUF", "8192", forced, "1", tmp, tmp, "0")
		if err := cmd.Run(); err == nil {
			t.Fatal("unexpected success with insufficient VRAM or missing file")
		}
	}
}

func TestQwen4RequiresAuthenticatedTextBeforePublishingURL(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	marker := "if ! python3 - \"$PUBLIC_URL\" \"$LOCAL_KEY_FILE\" \"$ALIAS\" <<'PY'\n"
	code := strings.TrimPrefix(extractBetween(t, LLMProxyScript, marker, "\nPY\n"), marker)
	if strings.Index(LLMProxyScript, marker) >= strings.Index(LLMProxyScript, `echo "$PUBLIC_URL" > /tmp/public_url.txt`) {
		t.Fatal("tunnel published before the smoke test")
	}
	key := filepath.Join(t.TempDir(), "test.key")
	if err := os.WriteFile(key, []byte("test-only\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		response string
		want     bool
	}{
		{`{"type":"message","content":[{"type":"text","text":"OK"}]}`, true},
		{`{"status":"ok"}`, false},
		{`{"type":"message","content":[{"type":"thinking","thinking":"..."}]}`, false},
		{`{"type":"error","error":{"message":"unknown model"}}`, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Model    string
				Messages []any
			}
			if r.Method != "POST" || r.URL.Path != "/v1/messages" || r.Header.Get("Authorization") != "Bearer test-only" ||
				r.Header.Get("anthropic-version") == "" || json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "qwen4-35b-uncensored" || len(body.Messages) == 0 {
				t.Error("incorrect Anthropic request")
				w.WriteHeader(401)
				return
			}
			_, _ = w.Write([]byte(tc.response))
		}))
		cmd := exec.Command("python3", "-c", code, srv.URL, key, "qwen4-35b-uncensored")
		out, err := cmd.CombinedOutput()
		srv.Close()
		if (err == nil) != tc.want || strings.Contains(string(out), "test-only") {
			t.Fatalf("unexpected probe result %v: %s", err, out)
		}
	}
}
