<div align="center">

<img src="assets/AppIcon.png" width="120" height="120" alt="Colab Tools App Icon" />

# Colab Tools

**Colab Tools is a free, MIT-licensed Google Colab desktop app for Windows 11 x64 (WSL 2 with Ubuntu 24.04) and macOS 14+ (Apple silicon and Intel).** Built on the official `google-colab-cli` (0.8.x), it runs MiniMax H3 and H3 Flash workflows in ComfyUI with one-click setup, queues eligible GPUs with automatic fallback, backs up outputs to Google Drive, and shuts down idle runtimes to save Compute Units. LLM proxy mode connects models running on Colab to local coding tools.

In the author's *Swordfall over Qinglan* production run, rendering 18 H3 clips used about **17 Compute Units (CU)**. Leaving the GPU idle overnight used about **54 additional CU**. Actual consumption varies by GPU model, workflow, and runtime duration. See the [Compute Units case study](docs/compute-units-benchmark.md).

[English](README.md) · [简体中文](README.zh-CN.md) · [Colab Tools desktop app](https://colab.tools/en/) · [Download Latest](https://github.com/LJMStark/Colab-Tools/releases/latest) · [Changelog](CHANGELOG.md) · [Security](SECURITY.md)

[![CI](https://github.com/LJMStark/Colab-Tools/actions/workflows/ci.yml/badge.svg)](https://github.com/LJMStark/Colab-Tools/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/LJMStark/Colab-Tools?color=f59e0b&logo=github)](https://github.com/LJMStark/Colab-Tools/releases/latest)
[![macOS on Apple silicon and Intel](https://img.shields.io/badge/macOS-Apple%20silicon%20%7C%20Intel-111827?logo=apple&logoColor=white)](https://github.com/LJMStark/Colab-Tools/releases/latest)
[![Windows x64](https://img.shields.io/badge/Windows-x64%20%7C%20WSL%202-0078D4)](https://github.com/LJMStark/Colab-Tools/releases/latest)
[![Go](https://img.shields.io/badge/Go-1.27%20%2B%20MyGo-00ADD8?logo=go&logoColor=white)](https://github.com/egoist/mygo)
[![Colab CLI](https://img.shields.io/badge/google--colab--cli-0.8.x-4285F4)](https://github.com/googlecolab/google-colab-cli)
[![License](https://img.shields.io/badge/License-MIT-10b981)](LICENSE)

<br />

<table>
  <tr>
    <td align="center" colspan="2">
      <img src="docs/images/preview-main-status.png" alt="Colab Tools Desktop Console Status (H3 Live Queue)" width="840" /><br />
      <sub><b>Desktop Console</b> · Live Compute Units, VRAM, GPU load, ComfyUI running/pending queue, saved clip count & one-click ComfyUI launch</sub>
    </td>
  </tr>
  <tr>
    <td align="center" width="50%">
      <img src="docs/images/preview-deploy-h3.png" alt="Zero-Config Beginner Home Launchpad" width="420" /><br />
      <sub><b>One-Click Zero-Config Home</b> · Pre-configured with <b>H3 Flash</b>, smart GPU auto-fallback, Drive backup & 10m post-queue auto-shutdown</sub>
    </td>
    <td align="center" width="50%">
      <img src="docs/images/preview-settings-queue.png" alt="Optional Custom GPU Priority & Persistent Queue" width="420" /><br />
      <sub><b>Optional Power-User Controls</b> · Quietly collapsed by default; expand anytime for eco mode, custom GPU order, fallback & 8h persistent watch</sub>
    </td>
  </tr>
  <tr>
    <td align="center" width="50%">
      <img src="docs/images/preview-onboarding.png" alt="First-Launch Environment Doctor" width="420" /><br />
      <sub><b>Guided Setup</b> · Checks and installs official <code>google-colab-cli</code> in one click</sub>
    </td>
    <td align="center" width="50%">
      <img src="docs/images/preview-dashboard.png" alt="Quiet System-Tray Companion HUD" width="320" /><br />
      <sub><b>Quiet System-Tray Companion</b> · Close the big window and keep live cost, ComfyUI launch & instant stop one click away</sub>
    </td>
  </tr>
</table>

</div>

LJMStark maintains Colab Tools (`colab.tools`, `LJMStark/Colab-Tools`) as an open-source project independent of Google. Google operates the Google Colab notebook service and maintains the CLI. CoLab Software (`colabsoftware.com`) offers CAD design review, and Colab tools (`colabtools.com`) offers construction management software.

---

## Why Use Colab Tools? (In Plain Words)

When running video models on Google Colab, most of the work outside ComfyUI is getting a suitable GPU, setting up the runtime, saving clips, and releasing the GPU when the batch finishes.

1. **An allocated GPU can keep spending Compute Units while idle**
   - **How Colab Tools helps**. It uses deployment status, the ComfyUI queue, and available GPU and CPU load signals to detect idle time. After 10 minutes of confirmed idleness by default, it requests shutdown and rechecks the Colab session list to verify that the managed runtime has stopped.
2. **Re-installing ComfyUI and uploading bash scripts on every fresh VM gets old fast**
   - **How Colab Tools helps**: Deployment scripts are built straight into the app and sent to the cloud VM automatically. Pick **H3 Original (31B)**, **H3 Flash (13.7B fast)**, **Lightweight GGUF**, **Custom H3**, **General ComfyUI**, **LLM Proxy**, or **Bare Boot** from the Home task dropdown — all H3 variants share the same 21.5 GB base weights (text encoder + audio/video VAE). You can also bind per-GPU override rules (including separate **A100 High-RAM 80GB** vs **A100 Standard 40GB** matching by actual VRAM).
3. **Symlinking 20GB+ weights straight from Google Drive FUSE causes stalls and disconnects**
   - **How Colab Tools helps**: When Google Drive is enabled, Colab Tools sequentially copies active H3 base weights onto the VM's fast local NVMe SSD (`rsync -ahW`) with zero double-copy HF downloads, mounts your custom `ColabTools/models/` subfolders zero-copy via `extra_model_paths.yaml`, seeds workflows on boot and backs up changes incrementally to `ColabTools/workflows/` (`flock`-guarded, plus pre-shutdown flush), pre-installs **ComfyUI-Manager v4** + **Workflow Models Downloader** for in-canvas missing model/node downloads, and **writes every finished video clip straight to Drive `outputs/`**. You can also turn Drive off for quick cloud-only trials.
4. **ComfyUI needs a browser connection to the remote runtime**
   - **How Colab Tools helps**. Once ComfyUI starts, Colab Tools opens it in your browser through a **local encrypted SSH tunnel** using official `colab ssh --proxy-mode`. The tunnel listens on `127.0.0.1`, uses port `8188` by default, and picks another available local port if needed. The Windows and macOS desktop app is built in Go with a GPU-rendered interface.

## Compare Google Colab Shutdown and GPU Management Options

| Task | Manual Google Colab notebook | Notebook with `runtime.unassign()` | Colab Tools desktop app |
| --- | --- | --- | --- |
| Select a GPU | Choose a runtime type in the browser | Choose a runtime type in the browser or use your own automation | Queue eligible GPU targets in priority order and try the next choice when needed |
| Set up MiniMax H3 in ComfyUI | Run setup cells and configure access yourself | Use the notebook's setup cells | Launch a built-in H3 Flash or H3 Original deployment from the app |
| Save finished clips | Configure Drive storage or download manually | Save and verify outputs before calling `unassign()` | Write to Drive when mounted, or download from the runtime to the computer |
| End the runtime after work | Use **Runtime → Disconnect and delete runtime** | Request release when your code reaches the call | Stop the managed runtime after confirmed idleness and verify the stop through the official CLI |

See the [Google Colab GPU management comparison](docs/comparisons.md) for the official CLI, the VS Code extension, and other open-source tools.

---

## Also Works Great for Self-Hosted LLM Proxies

Need a cloud GPU to power your local AI coding tools? Switch the recipe to **大模型代理 (LLM Proxy)** right inside the Home task card:
- **Zero manual script upload**: Ships with built-in model presets (**Qwen2.5-Coder 14B / 32B**, **Qwen3 32B**, or any custom Hugging Face GGUF repo) and an embedded `llama.cpp` proxy starter (protects the HTTPS tunnel with a random Bearer API key); if you place a custom startup script on Google Drive, your Drive script still takes precedence;
- Auto-detects and safely writes standby configs with backups for **[CC Switch](https://github.com/farion1231/cc-switch)**, **OpenCode** (`opencode.json`), and **Codex CLI** (`config.toml`) without touching your active official subscription or storing plaintext keys;
- One-click terminal launcher for **Claude Code**, plus safe-by-default **OpenAI (`/v1`) & Anthropic** copy templates for Cherry Studio, Cline, Roo Code, and Cursor.

---

## Download & Install

### Prerequisites
- **Windows 11 x64** (Intel or AMD) with **WSL 2 and Ubuntu 24.04** for the official Google CLI.
- **macOS 14 or later** on an Apple silicon or Intel Mac.
- The first-launch wizard checks for the **official Google Colab CLI** and installs it if needed. On Intel Macs it sets up a private Python environment for the app.

### Option 1: Download Prebuilt App (Recommended)

On Windows, check **Settings → System → About → System type**. On a Mac, open **Apple menu → About This Mac**.

| What you see | v0.3.35 download |
| --- | --- |
| Windows 11 on an x64-based processor | [Windows x64 ZIP](https://github.com/LJMStark/Colab-Tools/releases/download/v0.3.35/Colab-Tools-v0.3.35-Windows-x86_64.zip) |
| **Chip** shows Apple M1, M2 or another M-series chip | [Apple silicon ZIP (arm64)](https://github.com/LJMStark/Colab-Tools/releases/download/v0.3.35/Colab-Tools-v0.3.35-macOS-arm64.zip) |
| **Processor** shows Intel | [Intel ZIP (x86_64)](https://github.com/LJMStark/Colab-Tools/releases/download/v0.3.35/Colab-Tools-v0.3.35-macOS-x86_64.zip) |

<!-- Source-build assets expected by the version sync check. Update download links after the Release is published.
Colab-Tools-v0.3.36-Windows-x86_64.zip
Colab-Tools-v0.3.36-macOS-arm64.zip
Colab-Tools-v0.3.36-macOS-x86_64.zip
-->

**Windows installation**

1. Extract the ZIP to a folder you want to keep. Open `Colab Tools.exe`.
2. If the setup wizard requests Ubuntu, open PowerShell as administrator and run `wsl --install -d Ubuntu-24.04`. Restart if prompted, then open Ubuntu 24.04 once to create your Linux user. Return to the app and click **重新体检** to check again.
3. Install the official CLI from the wizard and sign in to Google. Finished clips download to your Windows Downloads folder under `ColabTools`. For upgrades, finish any active tasks, quit from the system tray and replace the executable with the new release.

[Microsoft WSL installation guide](https://learn.microsoft.com/windows/wsl/install)

<details>
<summary>Windows first-launch setup</summary>

![Windows first-launch setup](docs/images/preview-windows-onboarding.png)

</details>

**Mac installation**

1. Unzip the download, drag **`Colab Tools.app`** to **Applications** and open it (future updates download and verify silently in the background; click **Restart to update** in the top-right corner when ready without stopping running cloud GPUs).
2. Finish the 2-step setup wizard (environment check + Google account binding), then on the **Home** tab simply click the top-left **Cloud Power orb** (pre-configured out of the box with **H3 Flash**, smart GPU auto-fallback, Drive backup, and auto-shutdown).

> **Signature note:** Community builds are self-signed. On first launch, right-click → **Open** (or run `xattr -cr "/Applications/Colab Tools.app"`).

### Option 2: Build from Source (Pure Go, Zero CGO)
```bash
git clone https://github.com/LJMStark/Colab-Tools.git
cd Colab-Tools
GOTOOLCHAIN=auto go test -race ./...
chmod +x scripts/package.sh
./scripts/package.sh --mac --zip --install
```

---

## Security & Official Policy Compliance

- **Strictly Official CLI Execution**: Runtime start/stop, quota checks, SSH tunnels (`colab ssh --proxy-mode`), and browser links all call official `google-colab-cli` commands.
- **System Credential Vault**: Multi-account OAuth2 credentials and keys stay encrypted in macOS Keychain or Windows Credential Manager. Temporary login files use user-only permissions on macOS and a restricted access control list on Windows. They are overwritten and removed after use.
- **Smart Sprint Queue & Anti-Duplicate Guardrails**: Auto-sprints the first 2 rounds (`30–60s` → `60–90s`, then `90–180s`; up to 8 rounds / 30 min, or `4–6 min` in persistent wait mode) with full `180s/240s` slow-allocation budgets, bounded reconciliation on uncertain timeouts to prevent duplicate paid runtimes, optional provision-only proxy routing, and strict `429` cooldown enforcement (honoring longer `Retry-After`). Please follow the [Google Colab FAQ & Terms of Service](https://research.google.com/colaboratory/faq.html). See [SECURITY.md](SECURITY.md) for full details.

---

## FAQ

### Will idle shutdown interrupt an active ComfyUI render?

Running and pending ComfyUI jobs keep the managed runtime busy. Colab Tools also uses deployment status and available machine load signals. The default 10-minute countdown requires confirmed idleness. If activity cannot be verified, the countdown pauses. Auto-shutdown requires the app to keep monitoring.

### Does Colab Tools support Windows and Intel Macs?

Yes. Windows requires Windows 11 x64, WSL 2, and Ubuntu 24.04. The Mac app supports macOS 14 or later and has separate packages for Apple silicon and Intel. The setup wizard checks or installs the official Google Colab CLI.

### How do I run MiniMax H3 or H3 Flash in ComfyUI on Google Colab?

Bind your Google account in Colab Tools, select H3 Flash or H3 Original on Home, and start the runtime. Authorize Drive if you want cloud backup. When setup finishes, open ComfyUI from the app and use the starter workflow to submit your first job. [First H3 clip walkthrough](https://colab.tools/en/guide/).

### Who charges for Google Colab Compute Units?

Google handles Compute Units through your Google account. Colab Tools is free under the MIT License. An allocated paid GPU can continue spending CU while idle, and consumption depends on the GPU, workflow, and runtime duration. [Measured 17 CU versus 54 CU example](docs/compute-units-benchmark.md).

### Where does Colab Tools save finished clips?

With Drive enabled and successfully mounted, the default destination is `ColabTools/outputs` on Google Drive. With Drive off or unavailable, download clips to `Downloads/ColabTools` before stopping the instance. Temporary runtime storage is cleared on shutdown.

Read the [extended Google Colab desktop app FAQ](docs/faq.md) for GPU availability, account permissions, and LLM proxy setup.

## Guides

- [Set up idle auto-shutdown on Google Colab](https://colab.tools/en/google-colab-auto-shutdown/)
- [Run MiniMax H3 and H3 Flash in ComfyUI on Google Colab](https://colab.tools/en/minimax-h3-comfyui-colab/)
- [![Open In Colab](https://colab.research.google.com/assets/colab-badge.svg)](https://colab.research.google.com/github/LJMStark/Colab-Tools/blob/main/examples/minimax_h3_comfyui_google_colab_2026.ipynb) · [MiniMax H3 & H3 Flash VRAM Check Notebook (GitHub)](examples/minimax_h3_comfyui_google_colab_2026.ipynb)
- [Set up the Google Colab desktop app on Windows or macOS](https://colab.tools/en/google-colab-desktop-app/)
- [Configure the Google Colab GPU queue and fallback order](https://colab.tools/en/google-colab-gpu-queue/)
- [Connect local coding tools to a Colab LLM proxy](https://colab.tools/en/colab-llm-proxy/)

---

## Community & Contact

If **Colab Tools** saves your Compute Units or streamlines your workflow, consider leaving a ⭐ Star!

- **X (Twitter)**: [@starkljm](https://x.com/starkljm)
- **Contact**: DM [@starkljm](https://x.com/starkljm) on X *(if the WeChat QR expires, DM for a fresh invite)*
- **WeChat Community Group (`Colab Tools 交流群`)**:

<p align="left">
  <img src="assets/wechat-qr.png" width="220" alt="Colab Tools WeChat Group QR Code" />
</p>

---

## License

Released under the [MIT License](LICENSE). Copyright © 2026 [LJMStark](https://github.com/LJMStark).
