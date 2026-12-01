package templates

import (
	"encoding/json"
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
