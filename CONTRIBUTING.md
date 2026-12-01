# Contributing to Colab Tools

Thank you for your interest in improving **Colab Tools**!

## Development Setup

- Build on macOS 14+ or Windows 11 x64 with Go. Use WSL 2 with Ubuntu 24.04 to run the official CLI and Windows integration tests. The desktop build uses `CGO_ENABLED=0` and `GOTOOLCHAIN=auto` selects Go 1.27+.
- The first-launch wizard installs the official `google-colab-cli`. On an Intel Mac it uses a private conda-forge Python environment for current Intel cryptography binaries and installs the Google CLI from PyPI.

```bash
git clone https://github.com/LJMStark/Colab-Tools.git
cd Colab-Tools
GOTOOLCHAIN=auto go test -race ./...
chmod +x scripts/package.sh
./scripts/package.sh --mac --zip
```

The script builds for the current Mac by default. To package for another Mac, use `--arch=arm64` for Apple silicon or `--arch=x86_64` for Intel. Each ZIP contains one architecture.

On Windows x64, run `.\scripts\package-windows.ps1` in PowerShell. The ZIP contains the native desktop executable. Install WSL 2 with `wsl --install -d Ubuntu-24.04`, initialize Ubuntu once, then use the app’s environment check to install the official Linux CLI. Windows CI launches the archived executable and exercises Google sign-in initialization, subprocess cancellation and file access in Ubuntu.

Mac CI builds on both architectures, extracts each ZIP, verifies the app signature, and opens the main window. The Intel job also runs the bundled first-time installer and checks that the official Colab CLI can generate a Google sign-in URL. See the [CI workflow](.github/workflows/ci.yml).

## Coding Guidelines

1. **Official CLI Only**: Never add private/undocumented Colab web endpoints, cookie scrapers, or fake kernel keepalive loops.
2. **Privacy & Safety**: Never persist plaintext tokens or API keys outside the system credential vault; validate all remote values through `internal/core` sanitizers before passing to subprocesses.
3. **Verify Before PR**:
   - Run `GOTOOLCHAIN=auto go vet ./...`, `GOTOOLCHAIN=auto go tool mygo vet .`, and `GOTOOLCHAIN=auto go test -race ./...` and ensure all tests pass.
   - Verify LLM script parity (`cmp -s scripts/templates/llm-proxy.sh scripts/remote/start_server.sh`) and run shell syntax checks one file at a time (never `bash -n a.sh b.sh`, which only checks the first file):
     ```bash
     for f in scripts/package.sh scripts/remote/start_server.sh scripts/templates/*.sh resources/darwin-amd64/*.sh docs/examples/*.sh; do bash -n "$f" || exit 1; done
     ```
   - Ensure release binaries do not leak local workspace paths (`./scripts/package.sh --mac --zip`).

## Submitting Changes

- Fork the repo, create a focused feature branch (`feat/...` or `fix/...`), and open a Pull Request with a clear summary and test notes.
- For UI changes, regenerate the official `@2x` screenshots via `COLABTOOLS_EXPORT_DIR="$PWD/docs/images" go test ./internal/uiapp -run '^TestExportOfficialShowcasePreviews$'`.
