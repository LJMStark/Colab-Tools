# Security Policy

## Credential Storage & Isolation

- **Default profile.** The official CLI manages its OAuth2 keyring entry and its default `~/.config/colab-cli/sessions.json`. On a Mac these belong to the macOS user. On Windows they belong to the user inside the configured Ubuntu 24.04 distribution.
- **Isolated Multi-Account Profiles** use macOS Keychain or Windows Credential Manager (`io.github.ljmstark.colabtools`) for OAuth2 credentials and optional LLM API keys. When the official Colab CLI needs an ADC file, the app creates it exclusively with mode `0600` on macOS or inside a Windows directory restricted to the user and SYSTEM in the configuration directory's `ephemeral/` folder. Each command or SSH tunnel overwrites its temporary credentials before removing them when it finishes. A separate Terminal session performs its own cleanup on exit. If Terminal rejects the launch, the app cleans up immediately. The app also checks the temporary directory at startup for leftover files.
- **No Shell Injection**: All session names, model aliases, HuggingFace repos/files, Drive subpaths, and remote endpoints are validated via `internal/core` sanitizers (`IsValidSessionName`, `IsValidEndpointURL`, `IsValidHFRepo`, `SanitizeDriveSubpath`, etc.) and escaped with `runner.ShellEscapePOSIX` before reaching any subprocess. Built-in deployment scripts and environment variables are streamed via Base64 over stdin. The macOS Claude terminal launcher uses a self-deleting `0700` wrapper. On Windows the app passes the Claude API key in the private environment of the new console process. Both launchers keep the API key out of command-line arguments and shell history.
- **Network Exposure Boundaries**:
  - **Video / ComfyUI mode**: Strictly binds ComfyUI to `127.0.0.1` and accesses it through a local encrypted SSH tunnel (`colab ssh --proxy-mode`). Unauthenticated `cloudflared` public tunnels are disabled, and any legacy video tunnel targeting the same port is automatically terminated on redeploy.
  - **LLM Proxy mode**: Generates a cryptographically random Bearer API key (`openssl rand -hex 24` / Python `secrets.token_hex(24)`, `0600` local file) before launching `llama-server` and its authenticated `cloudflared` HTTPS endpoint.
- **CC Switch Database Safety**: Before writing to `~/.cc-switch/cc-switch.db`, Colab Tools performs a pure-Go WAL-safe SQLite online backup (`VACUUM INTO`) and runs inside a short `BEGIN IMMEDIATE` transaction that refuses to modify active (`is_current = 1`) or `official` providers.
- **Billing & Data Protection**: Shutdown commands are independently verified against `colab sessions` (matching both session name and original `endpoint`, including sessions turned into `[?]`), pre-shutdown workflow backups require a strict `FLUSH_OK` line with zero file errors, and idle auto-shutdown defers when unmounted temporary output directories hold unsaved videos.

## Reporting a Vulnerability

Please **do not** open a public GitHub issue for security vulnerabilities. Instead, report privately via X DM to [@starkljm](https://x.com/starkljm) or GitHub Private Vulnerability Reporting, including reproduction steps and affected versions.
