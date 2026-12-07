# Google Colab GPU management and ComfyUI workflow options

Google Colab browser notebooks and the official VS Code extension are notebook interfaces. `runtime.unassign()` and `google-colab-cli` let you put runtime management into code. Open-source companion tools add interfaces for particular workflows, including desktop GPU management and managed ComfyUI access. Choose based on where you work, how jobs finish, and how outputs need to persist.

| Option | Where you work | GPU lifecycle and cost controls | ComfyUI setup and storage |
| --- | --- | --- | --- |
| [Google Colab browser notebooks](https://research.google.com/colaboratory/faq.html) | Hosted Jupyter notebook in a browser | Select a runtime type and use **Disconnect and delete runtime** or **Manage sessions** when finished | Run your own or a shared notebook's setup cells. Mount Drive or export outputs as needed. |
| [Google Colab VS Code extension](https://github.com/googlecolab/colab-vscode) | Jupyter notebook in VS Code with a Colab kernel | Connect from the kernel picker and use **Colab: Remove Server** to remove assigned runtimes | Use notebook cells for workflow setup. The extension can insert a Drive mount snippet. |
| [Notebook using `runtime.unassign()`](https://github.com/googlecolab/colabtools/blob/main/google/colab/runtime.py) | Python inside a Colab notebook | Requests release of the current runtime when the code reaches the call. A long-lived service needs a separate decision about when to call it. | Set up the workflow and save outputs in earlier cells or in your own completion logic. |
| [Official `google-colab-cli`](https://github.com/googlecolab/google-colab-cli) | Terminal or shell automation | Allocate, inspect, and stop sessions. `colab run` releases the runtime on script completion by default. | Use CLI commands to install dependencies, connect over SSH, mount Drive, or download files. Assemble the steps your workflow needs. |
| [Colab Tools](../README.md) | Desktop app on Windows 11 x64 with WSL 2 and Ubuntu 24.04, or macOS 14+ on Apple silicon or Intel | Tries eligible GPU targets in priority order and monitors managed workloads for idle shutdown with a follow-up stop check | Built-in MiniMax H3 and H3 Flash deployments, a local ComfyUI tunnel, and Drive output backup when enabled and mounted |
| [Colab Playground (`colab-playground`)](https://github.com/scarletkc/colab-playground) | Rust and GPUI desktop app built around the official CLI | Manages multiple accounts and GPU sessions and provides cost guards | Provides port forwarding and a plugin system for bringing your own remote services. See its upstream plugin docs for setup details. |
| [`comfy-gate` (`FireTable/comfy-colab-kit`)](https://github.com/FireTable/comfy-colab-kit) | Self-hosted web gateway that can run locally or on a VPS | Starts a Colab runtime on demand and offers configurable idle, session duration, and Compute Unit budget rules | Provides a gateway to ComfyUI and workflow profiles. See its upstream setup guide for profile storage and access configuration. |

The third-party rows summarize each project's documented workflow. GPU eligibility and availability come from Google Colab and can vary by account. [Google Colab resource limits](https://research.google.com/colaboratory/faq.html).

## Which option fits a finite notebook or script?

Use the Colab website or VS Code extension if the notebook is your main workspace. For a finite notebook job, put `runtime.unassign()` after successful output persistence. For a finite local script that should run on a fresh Colab instance and release it afterward, the official CLI offers `colab run`. Keep a manual shutdown path in reach if a notebook cell errors before cleanup.

## Which option fits interactive ComfyUI runs?

Use Colab Tools if you want a Windows or Mac app that sets up MiniMax H3 in ComfyUI, tries fallback GPUs, and tracks queue and storage state before reacting to idle time. Colab Playground offers a desktop approach centered on CLI session management, port forwarding, and plugins. A self-hosted `comfy-gate` installation suits workflows that need a browser gateway with on-demand wake and configurable budget limits.

## What should I verify before ending a runtime?

Check that the queue has drained, output files are readable outside the runtime, and the runtime has been released in Colab. A closed notebook, browser tab, or tunnel does not establish that the GPU has been released. [Compute Unit usage case study and shutdown checklist](compute-units-benchmark.md).
