package uiapp_test

import (
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/app"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/uiapp"
	"github.com/egoist/mygo/ui"
)

func TestHomeResultAndLaunch(t *testing.T) {
	svc := workstationScene(t, "idle")
	acc := svc.Settings.Accounts[0]
	end := time.Now()
	rec := core.HistoryRecord{AccountID: acc.ID, AccountName: acc.DisplayName, Kind: core.HistoryKindSession,
		StartedAt: end.Add(-30 * time.Minute), EndedAt: &end, DurationSec: 1800, ConsumedCU: 4.44, BillingBasis: core.BillingEstimated,
		RecipeLabel: "H3 Flash", Hardware: "A100", ShutdownReason: core.ShutdownAutoIdle,
		VideoResult: &core.VideoResult{Outputs: []core.SessionVideoOutput{{Filename: "sunrise.mp4", SavedToDrive: true}}, ObservedCount: 1, StopVerified: true}}
	if err := svc.History.AddRecord(rec); err != nil {
		t.Fatal(err)
	}
	m := uiapp.NewMainUI(svc)
	m.ForceTheme = "dark"
	tt := ui.NewTester(m.View, 980, 660)
	if !tt.HasText("已确认关机") || !tt.HasText("启动 ComfyUI") {
		t.Fatal(tt.Texts())
	}
	out := os.Getenv("COLABTOOLS_WORKSTATION_DIR")
	if out != "" {
		renderPNG(t, m.View, 980, 660, filepath.Join(out, "home-result.png"))
	}
	clickHome(t, tt, "查看成片")
	if !tt.HasText("sunrise.mp4") {
		t.Fatal(tt.Texts())
	}
	clickHome(t, tt, "完成")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	opened := make(chan string, 1)
	svc.URLOpener = func(target string) { opened <- target }
	rt := svc.Runtime[acc.ID]
	rt.Phase.Kind, rt.ActiveEndpoint, rt.ServerHealthy = core.PhaseRunning, "demo-active", true
	rt.SSHTunnelActive, rt.ActiveSSHTunnelPort = true, &port
	rt.GPUName, rt.CURatePerHour, rt.VRAMTotalMB = "NVIDIA A100", 8.88, 81920
	rt.DriveMountedKnown, rt.DriveActuallyMounted, rt.EffectiveOutputDir = true, true, acc.DriveOutputDir
	rt.H3Workflow = core.H3WorkflowTarget{Kind: core.H3WorkflowSaved, Name: "日出 · 第二镜.json", ID: strings.Repeat("ab", 32)}
	svc.Runtime[acc.ID] = rt
	tt = ui.NewTester(m.View, 980, 660)
	if tt.HasText("已确认关机") || !tt.HasText("打开画布") {
		t.Fatal(tt.Texts())
	}
	if out != "" {
		renderPNG(t, m.View, 980, 660, filepath.Join(out, "home-resume.png"))
	}
	clickHome(t, tt, "继续上次工作流")
	select {
	case got := <-opened:
		if got != server.URL+"#colab-tools="+rt.H3Workflow.ID {
			t.Fatal(got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("click did not open the saved workflow")
	}
}

func TestVideoResultInHistory(t *testing.T) {
	svc := makeDemoService(app.SectionHistory, false, true)
	defer svc.Shutdown()
	var opened string
	svc.URLOpener = func(target string) { opened = target }
	acc := svc.Settings.Accounts[0]
	end := time.Now()
	rec := core.HistoryRecord{AccountID: acc.ID, AccountName: acc.DisplayName, Kind: core.HistoryKindSession,
		StartedAt: end.Add(-30 * time.Minute), EndedAt: &end, DurationSec: 1800, ConsumedCU: 4.44, BillingBasis: core.BillingEstimated,
		RecipeLabel: "H3 Flash", Hardware: "A100", ShutdownReason: core.ShutdownManual,
		VideoResult: &core.VideoResult{Outputs: []core.SessionVideoOutput{{Filename: "镜头 1.mp4", Subfolder: "剪辑", SavedToDrive: true}, {Filename: "镜头 2.mp4"}}, Downloads: []string{"镜头 2.mp4"}, ObservedCount: 3, TempCount: 1, Partial: true}}
	if err := svc.History.AddRecord(rec); err != nil {
		t.Fatal(err)
	}
	m := uiapp.NewMainUI(svc)
	m.ForceTheme = "dark"
	tt := ui.NewTester(m.View, 980, 660)
	if !tt.HasText("停机未核实") || tt.HasText("已确认关机") {
		t.Fatalf("unverified session: %q", tt.Texts())
	}
	if err := tt.Click("查看成片"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"成片记录", "剪辑/镜头 1.mp4", "未在 Drive 核实", "在本机显示", "去 Colab 检查"} {
		if !tt.HasText(s) {
			t.Fatalf("missing %s: %q", s, tt.Texts())
		}
	}
	if out := os.Getenv("COLABTOOLS_WORKSTATION_DIR"); out != "" {
		renderPNG(t, m.View, 980, 660, filepath.Join(out, "history-files.png"))
	}
	if err := tt.Click("在 Drive 查找"); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(opened)
	if err != nil || u.Query().Get("authuser") != acc.Email || u.Query().Get("q") != "镜头 1.mp4" {
		t.Fatalf("wrong search %q", opened)
	}
	if err := tt.Click("完成"); err != nil || tt.HasText("成片记录") {
		t.Fatalf("dismiss: %v, %q", err, tt.Texts())
	}
}
