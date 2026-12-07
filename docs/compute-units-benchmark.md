# Google Colab Compute Units case study: 17 CU to render, 54 CU idle

The Colab Tools author recorded about **17 Google Colab Compute Units (CU)** to render **18 MiniMax H3 clips** for *Swordfall over Qinglan* (《剑落青岚》). In the same manual production run, leaving the assigned GPU idle overnight used about **54 additional CU**. Actual usage varies by GPU model, workflow, and runtime duration. [Author’s H3 production and billing account](https://colab.tools/en/guide/index.md).

| Part of the production run | Approximate consumption | What happened |
| --- | ---: | --- |
| MiniMax H3 rendering | 17 CU | The author generated 18 clips for the short film. |
| Overnight idle time | 54 additional CU | The GPU stayed assigned after the author left it idle. |

This is a single production observation from a manual workflow. The public account gives approximate phase totals and the clip count. It gives no exact idle duration, complete settings for each clip, or repeat-run data from which to derive an hourly rate or expected savings from enabling Colab Tools.

## How idle auto-shutdown works

On a Colab runtime it manages, Colab Tools uses available activity signals to distinguish idle time from a workload that is deploying or rendering. The default idle wait is **10 minutes**. Keep the desktop app running and the computer awake so it can monitor the runtime.

1. **Identify busy work.** For the built-in video workflow, active deployment and running or pending ComfyUI jobs count as activity. Where workload-specific signals are unavailable, the hardware check uses both GPU and CPU utilization. A fresh busy signal resets the idle timer, and unknown or stale activity pauses it. [Activity signal details](WORKLOAD_PROTOCOL.md).
2. **Protect temporary clips.** If the app finds clips at risk on the runtime's temporary disk, it can warn you and defer automatic shutdown for a limited time. Save the files to Drive or download them promptly. An active app download can extend that grace period.
3. **Release the runtime and verify the result.** The app calls the official `google-colab-cli` to stop the runtime and independently checks Colab's session list for that runtime. If verification fails, the app alerts you to check in Colab. Its local usage history can include estimates, so use your Google account's CU balance for billing reconciliation.

## How to save Compute Units on Colab

- **Choose hardware for the workload.** Start with an eligible GPU that has enough VRAM for your workflow. Check the account's available GPU options and the displayed CU rate before committing to a long batch.
- **Decide where clips go before running the queue.** Use a mounted Drive folder such as `ColabTools/outputs`, or download clips before shutdown. Confirm the finished files exist outside the temporary runtime disk.
- **Release the GPU when you finish.** In Colab Tools, keep idle monitoring active or stop the runtime manually after checking outputs. In a notebook, use **Runtime → Disconnect and delete runtime**, or have a finite job call `runtime.unassign()` after saving outputs. Then confirm the runtime is gone in **Manage sessions**.
- **Measure your own workflow.** Record GPU and VRAM, model and settings, clip count, elapsed time, and CU balance before and after. Note other active runtimes on the account, since they can also draw from its balance. [Google Colab usage and limits](https://research.google.com/colaboratory/faq.html).

[Google Colab GPU management comparison](comparisons.md) · [Colab Tools desktop app FAQ](faq.md)
