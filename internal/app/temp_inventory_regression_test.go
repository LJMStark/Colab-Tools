package app

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/LJMStark/Colab-Tools/internal/colab"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/runner"
)

func TestDownloadAllTempVideosInventory(t *testing.T) {
	clips := map[string]bool{"a.mp4": true, "b.mp4": true, "uncached.mp4": true}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/queue":
			fmt.Fprint(w, `{"queue_running":[],"queue_pending":[]}`)
		case r.URL.Path == "/view" && clips[r.URL.Query().Get("filename")]:
			fmt.Fprint(w, "video")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	unknown := "暂无法确认临时盘其余成片"
	for _, tc := range []struct {
		name    string
		listing runner.Result
		cache   []string
		saved   string // comma-separated local filenames in directory order
		message string
	}{
		{"unavailable", runner.Result{ExitCode: 1}, []string{"a.mp4", "b.mp4"}, "a.mp4,b.mp4", "已保存 2 条。\n" + unknown},
		{"missing reply", runner.Result{}, []string{"a.mp4"}, "a.mp4", "已保存 1 条。\n" + unknown},
		{"some downloads failed", runner.Result{ExitCode: 1}, []string{"a.mp4", "missing.mp4"}, "a.mp4", "已保存 1/2 条，暂勿关机。\n" + unknown + "，请重试下载。\n未保存的文件\nmissing.mp4"},
		{"some failed with full list", runner.Result{Stdout: `TEMP_LIST_JSON={"files":[{"filename":"a.mp4"},{"filename":"missing.mp4"}],"complete":true}`}, nil, "a.mp4", "已保存 1/2 条，暂勿关机。\n请重试下载。\n未保存的文件\nmissing.mp4"},
		{"verified empty", runner.Result{Stdout: `TEMP_LIST_JSON={"files":[],"complete":true}`}, []string{"a.mp4", "b.mp4"}, "", "临时盘未发现成片"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := NewService(true)
			defer svc.Shutdown()
			svc.revealFileFn = nil
			svc.downloadBaseDir = t.TempDir()
			acc := core.NewDefaultAccountProfile("MediaUser", "media@example.com", core.TierAIPro, core.AuthSystemDefaultOAuth2)
			svc.Settings.Accounts = []core.AccountProfile{acc}
			rt := core.NewAccountRuntimeState()
			rt.Phase = core.InstancePhase{Kind: core.PhaseRunning}
			rt.SSHTunnelActive = true
			rt.ActiveSSHTunnelPort = &port
			for _, name := range tc.cache {
				rt.SessionOutputs = append(rt.SessionOutputs, core.SessionVideoOutput{Filename: name, Type: "output"})
			}
			svc.Runtime[acc.ID] = rt
			svc.Engine = colab.NewEngine(&fakeRunner{onShellOpts: func(_ string, opts runner.RunOptions) runner.Result {
				if opts.Stdin != "" {
					return tc.listing
				}
				return runner.Result{ExitCode: 1}
			}}, svc.Vault)

			svc.DownloadAllTempVideos(acc.ID)
			files, err := os.ReadDir(svc.downloadBaseDir)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, file := range files {
				names = append(names, file.Name())
			}
			state := svc.ViewState()
			message := state.ToastMessage
			if tc.saved != "" {
				if state.ProblemCount != 1 || message != "" {
					t.Fatalf("partial downloads need a persistent explanation: %+v", state.Problem)
				}
				message = state.Problem.Message
			}
			if strings.Join(names, ",") != tc.saved || !strings.Contains(message, tc.message) || strings.Contains(message, "已全部") {
				t.Fatalf("files %v, message %q", names, message)
			}
		})
	}
}
