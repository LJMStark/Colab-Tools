package runner_test

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/runner"
)

func TestWindowsCancellationBeforeWSLStarts(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "late-start")
	path, err := runner.CLIPath(t.Context(), marker)
	if err != nil {
		t.Fatal(err)
	}
	cmd, release := runner.CommandContext(t.Context(), "touch", []string{path}, nil)
	defer release()
	if cmd.Err != nil {
		t.Fatal(cmd.Err)
	}
	_ = cmd.Cancel()
	if err := cmd.Run(); err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 130 {
		t.Fatalf("a revoked WSL launch should exit with 130, got %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("revoked command created a file or lookup failed: %v", err)
	}
}

// A local disposable listener exercises the same WSL forwarding and process
// group ownership as the video tunnel without provisioning a Colab runtime.
func TestWindowsLoopbackAndCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd, release := runner.CommandContext(ctx, "python3", []string{"-u", "-c", `from http.server import HTTPServer, BaseHTTPRequestHandler
class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(204)
        self.end_headers()
server = HTTPServer(("127.0.0.1", 0), Handler)
print(server.server_port, flush=True)
server.serve_forever()`}, nil)
	defer release()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { runner.KillProcessGroup(cmd); _ = cmd.Wait() }()
	port, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	addr := net.JoinHostPort("127.0.0.1", strings.TrimSpace(port))
	client := http.Client{Timeout: time.Second}
	deadline := time.Now().Add(6 * time.Second)
	for {
		resp, err := client.Get("http://" + addr)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusNoContent {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("Windows could not reach Ubuntu loopback listener: %v", err)
		}
		time.Sleep(120 * time.Millisecond)
	}
	runner.KillProcessGroup(cmd)
	deadline = time.Now().Add(4 * time.Second)
	for {
		// A WSL localhost relay may still accept a TCP handshake while it
		// detaches. No Linux worker should still be able to answer a request.
		resp, err := client.Get("http://" + addr)
		if err != nil {
			break
		}
		resp.Body.Close()
		if resp.StatusCode != 204 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the Linux listener survived cancellation")
		}
		time.Sleep(100 * time.Millisecond)
	}
}
