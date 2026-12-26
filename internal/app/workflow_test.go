package app

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/colab"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/runner"
)

func TestNewH3DeploymentOpensTheMatchingWorkflow(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "{}")
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	id := strings.Repeat("aa", 32)
	for _, tc := range []struct {
		name, kind                  string
		newDeploy, busy, openTarget bool
	}{
		{"first launch", "starter", true, false, true},
		{"saved project", "saved", true, false, true},
		{"already rendering", "saved", true, true, false},
		{"reconnected", "saved", false, false, false},
		{"no template", "", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := NewService(true)
			defer svc.Shutdown()
			acc := core.NewDefaultAccountProfile("Video", "video@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
			svc.Settings.Accounts = []core.AccountProfile{acc}
			opened := make(chan string, 2)
			svc.URLOpener = func(url string) { opened <- url }
			rt := core.NewAccountRuntimeState()
			rt.Phase.Kind, rt.ActiveEndpoint, rt.DeployRunning = core.PhaseRunning, "ep", tc.newDeploy
			rt.SSHTunnelActive, rt.ActiveSSHTunnelPort = true, &port
			svc.Runtime[acc.ID] = rt
			queue := "[]"
			if tc.busy {
				queue = "[[1]]"
			}
			reply := fmt.Sprintf("COMFY_QUEUE={\"queue_running\":%s,\"queue_pending\":[]}\n", queue)
			if tc.kind != "" {
				reply += fmt.Sprintf("H3_WORKFLOW={\"id\":%q,\"name\":\"镜头.json\",\"kind\":%q,\"variant\":\"flash\"}\n", id, tc.kind)
			}
			svc.Engine = colab.NewEngine(&fakeRunner{onRun: func(string, []string) runner.Result { return runner.Result{Stdout: reply} }, onShell: func(string) runner.Result { return runner.Result{Stdout: reply} }}, svc.Vault)
			svc.fetchAndApplyTelemetry(acc, rt.ActiveEndpoint)
			want := server.URL
			if tc.openTarget {
				want += "#colab-tools=" + id
			}
			select {
			case got := <-opened:
				if got != want {
					t.Fatalf("opened %q, want %q", got, want)
				}
			case <-time.After(time.Second):
				t.Fatalf("no canvas opened, want %q", want)
			}
		})
	}
}

func TestOpenWorkflowRequiresExplicitCurrentTarget(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	svc := NewService(true)
	defer svc.Shutdown()
	acc := core.NewDefaultAccountProfile("Test", "test@example.com", core.TierAIUltra, core.AuthSystemDefaultOAuth2)
	svc.Settings.Accounts = []core.AccountProfile{acc}
	var opened []string
	svc.URLOpener = func(u string) { opened = append(opened, u) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/queue" || r.URL.RawQuery != "" {
			t.Errorf("unexpected probe: %s", r.URL)
		}
		fmt.Fprint(w, "{}")
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	rt := core.NewAccountRuntimeState()
	rt.ActiveEndpoint = "test-a"
	rt.AutoOpenedEndpoint = rt.ActiveEndpoint
	rt.Phase.Kind = core.PhaseRunning
	rt.SSHTunnelActive = true
	rt.ActiveSSHTunnelPort = &port
	svc.Runtime[acc.ID] = rt
	id := strings.Repeat("af", 32)
	const queue = "COMFY_QUEUE={\"queue_running\":[],\"queue_pending\":[]}\n"
	reply := queue + fmt.Sprintf("H3_WORKFLOW={\"id\":%q,\"name\":\"作品.json\",\"kind\":\"saved\",\"variant\":\"flash\"}\n", id)
	svc.Engine = colab.NewEngine(&fakeRunner{onRun: func(string, []string) runner.Result { return runner.Result{Stdout: reply} }, onShell: func(string) runner.Result { return runner.Result{Stdout: reply} }}, svc.Vault)
	svc.fetchAndApplyTelemetry(acc, rt.ActiveEndpoint)
	if got := svc.StateFor(acc.ID).H3Workflow; got.ID != id || got.Name != "作品.json" {
		t.Fatalf("target=%+v", got)
	}
	svc.OpenComfyUI(acc.ID)
	svc.OpenH3Workflow(acc.ID, rt.ActiveEndpoint, id)
	svc.OpenH3Workflow(acc.ID, "test-b", id)
	svc.OpenH3Workflow(acc.ID, rt.ActiveEndpoint, "")
	svc.OpenH3Workflow(acc.ID, rt.ActiveEndpoint, strings.Repeat("b", 64))
	reply = queue
	svc.fetchAndApplyTelemetry(acc, rt.ActiveEndpoint)
	svc.OpenH3Workflow(acc.ID, rt.ActiveEndpoint, id)
	if len(opened) != 2 || opened[0] != server.URL || opened[1] != server.URL+"#colab-tools="+id {
		t.Fatalf("unexpected browser actions %v", opened)
	}
}
