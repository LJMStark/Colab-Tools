//go:build windows

package colab_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/LJMStark/Colab-Tools/internal/colab"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/doctor"
	"github.com/LJMStark/Colab-Tools/internal/runner"
	"github.com/LJMStark/Colab-Tools/internal/vault"
	"golang.org/x/sys/windows"
)

func TestWindowsIsolatedSessionFileACL(t *testing.T) {
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", t.TempDir())
	profile := core.AccountProfile{ID: "private", AuthMode: core.AuthIsolatedVaultADC}
	if _, err := colab.AuthArgs(t.Context(), profile); err != nil {
		t.Fatal(err)
	}
	path := profile.IsolatedConfigFilePath()
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount != 2 {
		t.Fatalf("session file must inherit only two permission entries: %v", err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{}
	for i := uint16(0); i < acl.AceCount; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, uint32(i), &ace); err != nil {
			t.Fatal(err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			t.Fatal("expected allowed access entry")
		}
		allowed[(*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()] = true
	}
	if !allowed[user.User.Sid.String()] || !allowed["S-1-5-18"] {
		t.Fatal("only the signed-in user and LocalSystem should have access")
	}
}

func TestWindowsWSL(t *testing.T) {
	r := runner.NewOSRunner()
	ctx := t.Context()
	// Exercise the same install and sign-in paths used by the setup wizard.
	rep := doctor.Inspect(ctx, r)
	if os.Getenv("COLAB_TOOLS_TEST_WSL_INSTALL") == "1" && !rep.ColabInstalled {
		result := doctor.InstallColabCLI(ctx, r, rep.RecommendedMethod, 8*time.Minute, func(line string) { t.Log(line) })
		if !result.Succeeded {
			t.Fatal(result.Message)
		}
		rep = result.Report
	}
	if !rep.ColabInstalled {
		if os.Getenv("COLAB_TOOLS_TEST_WSL_INSTALL") == "1" {
			t.Fatal("required WSL CLI unavailable")
		}
		t.Skip("requires the official Colab CLI in Ubuntu 24.04")
	}
	ticket, err := colab.NewEngine(r, nil).BeginOfficialOAuthFlow(ctx)
	if err != nil || ticket == nil || !strings.HasPrefix(ticket.AuthURL, "https://accounts.google.com/") {
		t.Fatalf("Google sign-in initialization failed: %v", err)
	}
	t.Logf("Ubuntu CLI %s initialized Google sign-in", rep.ColabVersion)

	dir := filepath.Join(t.TempDir(), "O'Brien 空格")
	t.Setenv("COLAB_TOOLS_CONFIG_DIR", dir)
	v := vault.New(vault.NewMemoryBackend())
	if err := v.SaveADCCredentials("fixture", `{"client_id":"bridge-test","refresh_token":"fixture"}`); err != nil {
		t.Fatal(err)
	}
	var ephemeral string
	err = v.WithEphemeralADCFile("fixture", func(adc string) error {
		ephemeral = adc
		src, err := runner.CLIPath(ctx, adc)
		if err != nil {
			return err
		}
		res := r.Run(ctx, "python3", []string{"-c", `import json, os, sys
assert os.environ["GOOGLE_APPLICATION_CREDENTIALS"] == sys.argv[1]
assert json.load(open(sys.argv[1]))["client_id"] == "bridge-test"
assert os.environ["HTTP_PROXY"] == os.environ["http_proxy"] == "http://fixture.invalid:8080"
assert os.environ["COLAB_CLI_ASSIGN_RETRIES"] == "0"
assert sys.stdin.read() == "two lines\n第二行"`, src}, runner.RunOptions{Stdin: "two lines\n第二行", ExtraEnv: map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": adc, "HTTP_PROXY": "http://fixture.invalid:8080", "ALL_PROXY": "http://fixture.invalid:8080"}})
		if res.ExitCode != 0 {
			t.Fatalf("WSL environment/path/stdin bridge: %s", res.Stderr)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ephemeral); !os.IsNotExist(err) {
		t.Fatal("credential survived command")
	}
}
