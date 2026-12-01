package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/runner"
)

func TestWindowsIndependentCloudConsole(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "console-result")
	adc := filepath.Join(dir, "temporary-login.json")
	if err := os.WriteFile(adc, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	path, err := runner.CLIPath(t.Context(), marker)
	if err != nil {
		t.Fatal(err)
	}
	command := `if [[ -t 0 && -t 1 && -t 2 ]]; then result=interactive; else result=redirected; fi; printf %s "$result" > ` + runner.ShellEscapePOSIX(path)
	if err := openCloudTerminalCommand(command, adc); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		result, err := os.ReadFile(marker)
		if err == nil && len(result) > 0 {
			if string(result) != "interactive" {
				t.Fatalf("independent console input or output was redirected: %q", result)
			}
			if _, err := os.Stat(adc); os.IsNotExist(err) {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("independent WSL console did not complete and clean up its login file")
}
