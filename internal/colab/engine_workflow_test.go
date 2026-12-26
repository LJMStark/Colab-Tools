package colab_test

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LJMStark/Colab-Tools/internal/colab"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/runner"
	"github.com/LJMStark/Colab-Tools/internal/vault"
)

func TestH3WorkflowTelemetry(t *testing.T) {
	acc := core.NewDefaultAccountProfile("Test", "test@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	id := strings.Repeat("abc1", 16)
	const queue = "COMFY_QUEUE={\"queue_running\":[],\"queue_pending\":[]}\n"
	for _, tc := range []struct {
		label, kind, name, id, variant, quant string
		want                                  bool
	}{
		{"starter", "starter", "01_H3_Flash_起步模板.json", id, "flash", "", true},
		{"saved", "saved", "片段/镜头 1.json", id, "flash", "", true},
		{"unknown kind", "opened", "a.json", id, "flash", "", false},
		{"relative traversal", "saved", "a/../outside.json", id, "flash", "", false},
		{"hidden", "saved", ".cache/wf.json", id, "flash", "", false},
		{"wrong extension", "saved", "clip.png", id, "flash", "", false},
		{"wrong variant", "saved", "clip.json", id, "original", "", false},
		{"bad id", "saved", "clip.json", id[:62] + "#x", "flash", "", false},
		{"control characters", "saved", "a\nclip.json", id, "flash", "", false},
		{"wrong quant", "saved", "clip.json", id, "flash_gguf", "Q6_K", false},
		{"right quant", "saved", "clip.json", id, "flash_gguf", "Q4_K_M", true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			profile := acc
			if tc.variant == "flash_gguf" {
				profile.H3Variant = core.H3VariantFlashGGUF
			}
			data, err := json.Marshal(map[string]string{"kind": tc.kind, "name": tc.name, "id": tc.id, "variant": tc.variant, "quant": tc.quant})
			if err != nil {
				t.Fatal(err)
			}
			output := "H3_WORKFLOW=" + string(data) + "\n"
			mr := &mockRunner{onShell: func(string) runner.Result {
				return runner.Result{Stdout: output}
			}}
			engine := colab.NewEngine(mr, vault.New(vault.NewMemoryBackend()))
			if got := engine.FetchRemoteTelemetry(t.Context(), profile).H3Workflow; got != nil {
				t.Fatalf("offline canvas advertised %+v", got)
			}
			output = queue + output
			got := engine.FetchRemoteTelemetry(t.Context(), profile).H3Workflow
			if (got != nil) != tc.want || got != nil && (string(got.Kind) != tc.kind || got.Name != tc.name || got.ID != tc.id) {
				t.Fatalf("workflow = %+v, expected available = %v", got, tc.want)
			}
			profile.DeployRecipe = core.RecipeComfyUIGeneral
			if got := engine.FetchRemoteTelemetry(t.Context(), profile).H3Workflow; got != nil {
				t.Fatalf("general ComfyUI advertised %+v", got)
			}
		})
	}
}

func TestLiveH3WorkflowProbe(t *testing.T) {
	// Reproduce the Windows pipe encoding even on a UTF-8 development machine.
	t.Setenv("PYTHONIOENCODING", "cp1252")
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	id := strings.Repeat("d", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/queue":
			fmt.Fprint(w, `{"queue_running":[],"queue_pending":[]}`)
		case "/api/colab-tools/h3-workflow":
			fmt.Fprintf(w, `{"kind":"saved","name":"作品.json","variant":"flash","id":"%s"}`, id)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	profile := core.NewDefaultAccountProfile("Test", "test@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	profile.RemoteServicePort = server.Listener.Addr().(*net.TCPAddr).Port
	tmp := filepath.ToSlash(t.TempDir())
	mr := &mockRunner{onShellOpts: func(_ string, opts runner.RunOptions) runner.Result {
		cmd := exec.CommandContext(t.Context(), python, "-")
		code := strings.NewReplacer(`"/tmp/`, `"`+tmp+`/`, `"/content/`, `"`+tmp+`/`).Replace(opts.Stdin)
		cmd.Stdin = strings.NewReader(code)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("probe failed: %v\n%s", err, out)
		}
		return runner.Result{Stdout: string(out)}
	}}
	eng := colab.NewEngine(mr, vault.New(vault.NewMemoryBackend()))
	got := eng.FetchRemoteTelemetry(t.Context(), profile).H3Workflow
	if got == nil || got.ID != id || got.Kind != core.H3WorkflowSaved || got.Name != "作品.json" {
		t.Fatalf("live workflow = %+v", got)
	}
}
