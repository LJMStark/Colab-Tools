<div align="center">

<img src="assets/AppIcon.png" width="120" height="120" alt="Colab Tools App Icon" />

# Colab Tools

**Use Google Colab as an AI workstation on your Mac or Windows PC.** Start ComfyUI, resume a saved workflow, find your clips, and check that the GPU stopped. You can also connect a model running on Colab to your local coding tools. Colab Tools is free and open source. Google meters compute on your account.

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
<img src="docs/images/preview-deploy-h3.png" alt="Video mode and startup settings on Home" width="840" />

</div>

## Generate your first clip

1. Install the app and connect your Google account. Google meters Compute Units (CU) once it allocates a paid GPU.
2. Choose **视频创作** on Home. Keep H3 Flash selected and click **启动 ComfyUI**. Change the GPU, model, or output location only when needed.
3. When Google Drive asks for permission, check the account and click **Allow**. Return to Colab Tools and click **我已允许**. If you use temporary storage, download clips before shutdown. In persistent waiting mode, the app skips Drive if you do not confirm within 90 seconds of the authorization page opening.
4. When a new H3 deployment is ready and its queue is empty, the app tries to open a matching workflow. For your first clip, replace the first frame in the starter template, enter a prompt and click **Run**. If you see only the canvas, check Home for **打开起步模板** or import your own workflow. Opening the canvas submits no jobs.
5. Check the queue and outputs on Home. By default, after 10 minutes of confirmed idle time, the app requests shutdown and checks the session list. Keep the computer awake and the app running. If shutdown is unconfirmed, check **Manage sessions** in Colab for a GPU that might still be consuming CU.

![ComfyUI queue and output location](docs/images/preview-main-status.png)

## Resume a saved workflow

Save your workflow in ComfyUI. With Drive connected, Colab Tools backs up workflows to `ColabTools/workflows` and copies them back at startup. On Home, **继续上次工作流** opens the most recent saved workflow matching the current H3 model in a new tab. Save your edits before leaving it. Some third-party dependencies may need reinstalling.

To bring back reference images, enable Drive in video mode. Go to **设置 → 展开高级参数** and turn on **把工作流用到的原图备份到 Google Drive**. This option defaults to off and takes effect on the next deployment. It covers PNG, JPEG and WebP files referenced by active top-level Load Image nodes in saved workflows. If two different images share a name, rename the new one, upload it again, select it and save the workflow.

The default Drive output folder is `ColabTools/outputs`. Reconnecting Drive does not move previous clips. Click **全部下载** to download temporary files before redeploying to change the output location. After shutdown, open **查看成片** on Home or check **记录** for each session’s file locations and shutdown status. Check the original folder if the file list is incomplete.

<details>
<summary>GPU, model and connection settings</summary>

Before starting, open **调整设置** to choose GPU priority, idle time and storage. Use **自定义顺序** to set an explicit order. Open **高级设置** for persistent retries and per-GPU deployment rules. A high-memory A100 request does not guarantee 80 GB of VRAM. Home shows the actual VRAM after allocation.

Video options include H3 Flash, H3 Original, lightweight GGUF, custom H3, and general ComfyUI. H3 models share about 21.5 GB of base weights. With Drive connected, the app copies the required H3 weights to the runtime disk. You can place additional models in `ColabTools/models`. Colab Tools uses the official `google-colab-cli` to open an encrypted local tunnel on port `8188` or another available port.

![GPU preferences](docs/images/preview-settings-queue.png)

</details>

LJMStark maintains Colab Tools (`colab.tools`, `LJMStark/Colab-Tools`) as an open-source project independent of Google. Google operates the Google Colab notebook service and maintains the CLI. CoLab Software (`colabsoftware.com`) offers CAD design review, and Colab tools (`colabtools.com`) offers construction management software.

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

Choose **大模型代理** on Home, then select a model.
- **Deploy Qwen4**. Select **Qwen4 35B 无审查** and click **开机并部署**. The built-in script selects both [AtomicChat v6](https://huggingface.co/AtomicChat/Qwen4-35B-A3B-Uncensored-GGUF) shards for the available VRAM, loads the Repair LoRA and adjusts the context window. The initial download takes about 24–60 GB. After a successful test reply, Colab Tools syncs the URL, key, model and context to [CC Switch](https://github.com/farion1231/cc-switch).
- **Switch Claude Code**. Initial sync keeps your current provider. Click **启用 CC Switch** to use Qwen4 in new Claude Code sessions. In CC Switch proxy mode, select the synced provider in CC Switch. Colab Tools backs up settings before changes. CC Switch and the activated Claude Code settings store the key in plaintext.
- The **Qwen2.5-Coder 14B / 32B**, **Qwen3 32B** and custom GGUF options still prefer your Google Drive startup script when present. **OpenCode** and **Codex CLI** reference keys via environment variables.
- One-click terminal launcher for **Claude Code**, plus safe-by-default **OpenAI (`/v1`) & Anthropic** copy templates for Cherry Studio, Cline, Roo Code, and Cursor.

---

## Download & Install

### Prerequisites
- **Windows 11 x64** (Intel or AMD) with **WSL 2 and Ubuntu 24.04** for the official Google CLI.
- **macOS 14 or later** on an Apple silicon or Intel Mac.
- The first-launch wizard checks for the **official Google Colab CLI** and installs it if needed. On Intel Macs it sets up a private Python environment for the app.

### Option 1: Download Prebuilt App (Recommended)

On Windows, check **Settings → System → About → System type**. On a Mac, open **Apple menu → About This Mac**.

| What you see | v0.3.37 download |
| --- | --- |
| Windows 11 on an x64-based processor | [Windows x64 ZIP](https://github.com/LJMStark/Colab-Tools/releases/download/v0.3.37/Colab-Tools-v0.3.37-Windows-x86_64.zip) |
| **Chip** shows Apple M1, M2 or another M-series chip | [Apple silicon ZIP (arm64)](https://github.com/LJMStark/Colab-Tools/releases/download/v0.3.37/Colab-Tools-v0.3.37-macOS-arm64.zip) |
| **Processor** shows Intel | [Intel ZIP (x86_64)](https://github.com/LJMStark/Colab-Tools/releases/download/v0.3.37/Colab-Tools-v0.3.37-macOS-x86_64.zip) |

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
2. Finish setup and connect your Google account. Click **启动 ComfyUI** on Home. Earlier releases use the power button in the upper left.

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
