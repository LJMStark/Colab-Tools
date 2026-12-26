package core_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/LJMStark/Colab-Tools/internal/core"
)

func TestWorkflowInputsRequireOptInAndDrive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"accounts":[{"useGoogleDrive":true}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	settings := core.LoadAppSettings(path)
	acc := core.NewDefaultAccountProfile("Studio", "", core.TierColabPro, core.AuthIsolatedVaultADC)
	if len(settings.Accounts) != 1 || settings.Accounts[0].BackupWorkflowInputs || acc.BackupWorkflowInputs {
		t.Fatal("new and upgraded accounts must leave input backup off")
	}
	checkFlag := func(want string) {
		t.Helper()
		env, err := core.BuildDeployEnv(acc)
		if err != nil || env["BACKUP_WORKFLOW_INPUTS"] != want {
			t.Fatalf("input backup flag got %q, want %q, err=%v", env["BACKUP_WORKFLOW_INPUTS"], want, err)
		}
	}
	checkFlag("0")
	acc.BackupWorkflowInputs = true
	settings.Accounts = append(settings.Accounts, acc)
	if err := settings.Save(path); err != nil {
		t.Fatal(err)
	}
	settings = core.LoadAppSettings(path)
	if len(settings.Accounts) != 2 || settings.Accounts[0].BackupWorkflowInputs {
		t.Fatal("the preference belongs to the selected account")
	}
	acc = settings.Accounts[1]
	checkFlag("1")
	acc.DeployRecipe = core.RecipeComfyUIGeneral
	checkFlag("1")
	acc.DeployRecipe = core.RecipeLLMProxy
	checkFlag("0")
	acc.DeployRecipe = core.RecipeH3Video
	acc.UseGoogleDrive = false
	checkFlag("0")
	acc.Sanitize()
	acc.UseGoogleDrive = true
	checkFlag("0")
}
