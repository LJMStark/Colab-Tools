package uiapp_test

import (
	"testing"

	"github.com/LJMStark/Colab-Tools/internal/app"
	"github.com/LJMStark/Colab-Tools/internal/uiapp"
	"github.com/egoist/mygo/ui"
)

func TestInputBackupIsAnAdvancedAccountPreference(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	svc := makeDemoService(app.SectionSettings, false, true)
	view := uiapp.NewMainUI(svc)
	screen := ui.NewTester(view.View, 1160, 1060)
	const option = "把工作流用到的原图备份到 Google Drive"
	if screen.HasText(option) {
		t.Fatal("input backup should be in advanced settings")
	}
	if err := screen.Click("展开高级参数 ▾"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{true, false} {
		if err := screen.Click(option); err != nil {
			t.Fatal(err)
		}
		if acc, ok := svc.SelectedAccount(); !ok || acc.BackupWorkflowInputs != want {
			t.Fatalf("expected input backup = %v on selected account", want)
		}
	}
}
