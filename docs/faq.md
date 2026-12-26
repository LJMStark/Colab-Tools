# Google Colab GPU and ComfyUI FAQ

## What is Colab Tools, and is it an official Google app?

Colab Tools is an independent, MIT-licensed desktop app for managing Google Colab GPU workloads. LJMStark maintains the project at `LJMStark/Colab-Tools`. Google runs the hosted notebook service and maintains the official `google-colab-cli` that Colab Tools uses for runtime operations. The desktop app adds workflow setup, monitoring, and idle shutdown. [Colab Tools desktop app](https://colab.tools/en/).

## Can I run Colab Tools on Windows, Apple silicon, or an Intel Mac?

Yes. Use the Windows package on Windows 11 x64 with WSL 2 and Ubuntu 24.04. The two Mac packages support macOS 14 or later on Apple silicon and Intel, respectively. The first-launch wizard checks the local environment and helps you install the official Google Colab CLI. [Download and setup instructions](../README.md#download--install).

## How do I stop a Google Colab GPU automatically after ComfyUI finishes?

Leave idle auto-shutdown enabled and keep Colab Tools running with your computer awake. For a managed runtime, the default wait is 10 minutes of confirmed idle time. When the timer expires, Colab Tools requests shutdown through the official CLI and rechecks the Colab session list. [Idle shutdown and verification](compute-units-benchmark.md#how-idle-auto-shutdown-works).

## Will auto-shutdown interrupt a render or model download?

Colab Tools treats active deployment and a running or pending ComfyUI queue as busy in the built-in video workflow. It can use GPU and CPU load when workload-specific signals are unavailable. Activity resets the idle timer, and stale or unknown activity pauses it. Unusual custom workloads can declare their own busy state. [Workload status protocol](WORKLOAD_PROTOCOL.md).

## Can the app shut down a GPU I started in a browser notebook?

Colab Tools can show other active Colab runtimes it sees on your account. If the app marks a browser-started runtime for manual shutdown, open Colab with the matching Google account, select **Runtime → Manage sessions**, and terminate that runtime there. Save all files still on its temporary disk first. [Google Colab runtime management FAQ](https://research.google.com/colaboratory/faq.html).

## How do I run MiniMax H3 Flash in ComfyUI on Google Colab?

Bind your Google account in Colab Tools, choose H3 Flash on Home, and start the runtime. Approve Google Drive access if you want persistent output storage. Once deployment finishes, open ComfyUI from the app, load the supplied starter workflow, add your inputs, and queue your first generation. [First H3 clip walkthrough](https://colab.tools/en/guide/).

## Can I choose H3 Original, lightweight GGUF, or my own H3 weights?

Colab Tools offers H3 Original, H3 Flash, lightweight GGUF, and custom H3 deployment options. Choose a workflow that fits the VRAM of an eligible GPU and the weights you plan to use. Colab can assign different VRAM configurations for A100. [Deployment and GPU selection details](../README.md#resume-a-saved-workflow).

## What if I select H3 Original and my account only offers T4 and v5e-1?

Colab Tools stops before requesting a runtime, so this attempt uses no compute units. The message stays open until you respond. Choose **更换方案** (Change plan), then **轻量 GGUF** for the T4. Review the plan and choose **启动 ComfyUI** when you are ready to start.

## Can I reuse a workflow and its input images?

Save the workflow in ComfyUI with Drive connected. On the next deployment, Home offers a shortcut when the app finds a compatible H3 file. To include images in future backups, turn on the optional input backup in advanced settings before deploying. If the canvas asks you to verify an image, select the correct file and save again before running. [Workflow and input backup](../README.md#resume-a-saved-workflow).

## Can I queue an A100 or H100 and fall back to a different GPU?

Yes. Colab Tools can try eligible GPU targets in your preferred order and try the next option when the preferred target is unavailable. Google controls account eligibility and supply, so a queue can finish without an assignment. Configure the fallback order around the VRAM needs of your workflow. [GPU management options](comparisons.md).

## Does Google Colab use Compute Units while the GPU is idle?

An assigned paid Google Colab GPU can keep consuming Compute Units even when it is idle. Hardware and total assigned time affect usage. During one MiniMax H3 production run, 18 clips used about 17 CU, and leaving the GPU assigned overnight used about 54 additional CU. [Production run and limitations](compute-units-benchmark.md).

## Do I pay Colab Tools for compute or need a paid Colab plan?

Colab Tools is free under the MIT License. Google provides and meters Colab compute through your own Google account, including any paid plan or units purchased from Google. Available hardware, usage limits, and eligibility vary by account. Check what Google makes available before choosing a model or GPU. [Google Colab plans and usage limits](https://research.google.com/colaboratory/faq.html).

## Where are ComfyUI videos saved, and what if Drive fails to mount?

When Google Drive is enabled and mounted successfully, Colab Tools saves finished clips to `ColabTools/outputs` by default. If Drive is off or unavailable, finished clips can remain on the runtime’s temporary disk. Download them to your computer and check the files before shutdown, which clears temporary storage. [Output and backup walkthrough](https://colab.tools/en/guide/).

## How can I check that a Colab runtime has really stopped?

Check Colab Tools for a confirmed stop. The app checks the Colab session list independently after requesting a shutdown and alerts you if it cannot verify the result. You can also open **Runtime → Manage sessions** in Colab with the same account and look for the runtime yourself. [Shutdown verification and usage records](compute-units-benchmark.md#how-idle-auto-shutdown-works).

## Can I use `runtime.unassign()` or the official CLI instead?

Yes. A Colab notebook can call `runtime.unassign()` after its code finishes and its outputs are saved. The official CLI can stop a managed session and run finite scripts with automatic teardown. If you need queue-aware shutdown for an interactive ComfyUI session, use a monitor or implement your own activity checks. [Notebook, CLI, and desktop comparison](comparisons.md).

## Can I run an LLM on Colab and connect it to a local coding tool?

Yes. Colab Tools’ LLM Proxy task can deploy a `llama.cpp` model on the assigned Colab GPU and provide authenticated access for supported local clients. It offers presets such as Qwen2.5-Coder and Qwen3, supports custom GGUF model repositories, and backs up supported client configurations before modifying them. [LLM proxy mode and supported clients](../README.md#also-works-great-for-self-hosted-llm-proxies).
