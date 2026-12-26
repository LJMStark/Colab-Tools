//go:build !windows

package app

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LJMStark/Colab-Tools/internal/core"
)

func TestIsolatedCloudTerminalCleanup(t *testing.T) {
	bin := t.TempDir()
	// Keep a second link to the same inode so unlinking alone cannot pass the test.
	const openStub = `#!/bin/bash
set -eu
files=("$COLAB_TOOLS_CONFIG_DIR"/ephemeral/term-adc-*.json)
ln "${files[0]}" "$TEST_DIR/witness"
[[ "$TEST_EXIT" != refused ]] || exit 1
printf '%s' "$3" > "$TEST_DIR/launcher"
`
	const colabStub = `#!/bin/bash
set -eu
[[ "$1" == --auth=adc ]] && grep -q 'fixture-token' "$GOOGLE_APPLICATION_CREDENTIALS" || exit 99
[[ "$TEST_EXIT" != hangup ]] || kill -HUP "$PPID"
[[ "$TEST_EXIT" != terminated ]] || kill -TERM "$PPID"
[[ "$TEST_EXIT" != failed ]] || exit 23
`
	for name, script := range map[string]string{"open": openStub, "colab": colabStub} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")

	for _, tc := range []struct {
		outcome string
		status  int
	}{
		{"success", 0}, {"failed", 23}, {"hangup", 129}, {"terminated", 143}, {"refused", -1},
	} {
		t.Run(tc.outcome, func(t *testing.T) {
			dir := t.TempDir()
			config := filepath.Join(dir, "Colab's config")
			t.Setenv("COLAB_TOOLS_CONFIG_DIR", config)
			t.Setenv("TEST_DIR", dir)
			t.Setenv("TEST_EXIT", tc.outcome)
			svc := NewService(true)
			defer svc.Shutdown()
			svc.OSRunner = nil // Resolve the test colab from the launcher's PATH.
			acc := core.NewDefaultAccountProfile("Terminal", "test@example.com", core.TierColabPro, core.AuthIsolatedVaultADC)
			svc.Settings.Accounts = []core.AccountProfile{acc}
			svc.Runtime[acc.ID] = core.AccountRuntimeState{Phase: core.InstancePhase{Kind: core.PhaseRunning}, CUBalance: 80}
			const fixture = `{"type":"authorized_user","client_id":"fixture-id","refresh_token":"fixture-token"}`
			if err := svc.Vault.SaveADCCredentials(acc.ID, fixture); err != nil {
				t.Fatal(err)
			}
			original, err := svc.Vault.LoadADCCredentials(acc.ID)
			if err != nil {
				t.Fatal(err)
			}

			svc.OpenCloudTerminal(acc.ID)
			if tc.outcome == "refused" {
				if !strings.Contains(svc.ViewState().Problem.Title, "打开云端终端失败") {
					t.Fatal("Terminal launch failure was not reported")
				}
			} else {
				// LaunchServices has returned. Only now does the independent Terminal run the script.
				launcher, err := os.ReadFile(filepath.Join(dir, "launcher"))
				if err != nil {
					t.Fatal(err)
				}
				command := exec.Command("/bin/bash", string(launcher))
				if err := command.Run(); command.ProcessState == nil || command.ProcessState.ExitCode() != tc.status {
					t.Fatalf("terminal finished with %v (%v), want status %d", command.ProcessState, err, tc.status)
				}
			}
			witness := filepath.Join(dir, "witness")
			info, err := os.Stat(witness)
			if err != nil {
				t.Fatal(err)
			}
			if perm := info.Mode().Perm(); perm != 0o600 {
				t.Fatalf("temporary credential permissions = %o, want 600", perm)
			}
			wiped, err := os.ReadFile(witness)
			if err != nil || len(wiped) != len(original) || bytes.Contains(wiped, []byte("fixture-token")) || bytes.Contains(wiped, []byte("fixture-id")) {
				t.Fatalf("credential was not overwritten in place (size %d, error %v)", len(wiped), err)
			}
			if tc.outcome != "refused" && !bytes.Equal(wiped, make([]byte, len(original))) {
				t.Fatal("the terminal did not overwrite the entire credential")
			}
			for _, name := range []string{"ephemeral", "launchers"} {
				if entries, err := os.ReadDir(filepath.Join(config, name)); err != nil || len(entries) != 0 {
					t.Fatalf("%s cleanup: %d files remain, error = %v", name, len(entries), err)
				}
			}
		})
	}
}
