<div align="center">

<img src="assets/AppIcon.png" width="120" height="120" alt="Colab Tools 图标" />

# Colab Tools

**帮你自动抢卡、一键部署 H3 视频模型、跑完自动关机省点的 Windows 和 macOS 桌面工具**

不用敲命令、不用自己传脚本 · 默认选 H3 原版或 Flash 极速版就能跑 · 不用盯屏：菜单栏实时显示抢卡进度，抢到或没抢到都会弹窗响铃通知 · 聪明配合 Google Drive 不掉盘不白跑 · 也能一键切大模型代理给编程工具用

[English](README.md) · [简体中文](README.zh-CN.md) · [官方网站](https://colab.tools/) · [下载最新版](https://github.com/LJMStark/Colab-Tools/releases/latest) · [更新日志](CHANGELOG.md) · [安全说明](SECURITY.md)

[![CI](https://github.com/LJMStark/Colab-Tools/actions/workflows/ci.yml/badge.svg)](https://github.com/LJMStark/Colab-Tools/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/LJMStark/Colab-Tools?color=f59e0b&logo=github)](https://github.com/LJMStark/Colab-Tools/releases/latest)
[![支持 Apple 芯片和 Intel Mac](https://img.shields.io/badge/macOS-Apple%20silicon%20%7C%20Intel-111827?logo=apple&logoColor=white)](https://github.com/LJMStark/Colab-Tools/releases/latest)
[![Windows x64](https://img.shields.io/badge/Windows-x64%20%7C%20WSL%202-0078D4)](https://github.com/LJMStark/Colab-Tools/releases/latest)
[![Go](https://img.shields.io/badge/Go-1.27%20%2B%20MyGo-00ADD8?logo=go&logoColor=white)](https://github.com/egoist/mygo)
[![Colab CLI](https://img.shields.io/badge/google--colab--cli-0.8.x-4285F4)](https://github.com/googlecolab/google-colab-cli)
[![License](https://img.shields.io/badge/License-MIT-10b981)](LICENSE)

<br />

<table>
  <tr>
    <td align="center" colspan="2">
      <img src="docs/images/preview-main-status.png" alt="Colab Tools 大屏状态页（H3 实时渲染与多账号总览）" width="840" /><br />
      <sub><b>大屏控制台</b> · 一眼看清剩余点数、显存、GPU 负载、正在渲染几条/排队几条、已存几条成片，点一下直开 ComfyUI</sub>
    </td>
  </tr>
  <tr>
    <td align="center" width="50%">
      <img src="docs/images/preview-deploy-h3.png" alt="极简主页一屏免配置开机台" width="420" /><br />
      <sub><b>打开主页点 1 下就能跑</b> · 默认已配齐 H3 Flash 极速版 + 智能挑卡（没货自动换下张）+ Drive 存片 + 跑完 10 分钟关机</sub>
    </td>
    <td align="center" width="50%">
      <img src="docs/images/preview-settings-queue.png" alt="按需展开的自定义显卡顺位与持续守候" width="420" /><br />
      <sub><b>老手也能按需展开微调</b> · 平时折叠不打扰，需要时一键切省点模式或自定义多卡顺位、保底与 8 小时低频守候</sub>
    </td>
  </tr>
  <tr>
    <td align="center" width="50%">
      <img src="docs/images/preview-onboarding.png" alt="开箱体检与一键装官方 CLI" width="420" /><br />
      <sub><b>开箱体检一键装好环境</b> · 第一次打开自动检查电脑环境，缺官方 CLI 点一下就能装</sub>
    </td>
    <td align="center" width="50%">
      <img src="docs/images/preview-dashboard.png" alt="顶部菜单栏与系统托盘伴侣" width="320" /><br />
      <sub><b>关掉大窗就安静缩回托盘</b> · 随时瞟一眼进度和每小时扣多少点，点一下开 ComfyUI 或立刻停卡止损</sub>
    </td>
  </tr>
</table>

</div>

---

## 为什么需要它？（说人话版）

在 Google Colab 上租 A100 / G4 / H100 跑视频模型本来非常划算，但裸用最容易踩四个坑：

1. **跑完视频忘关机，一晚上白白扣掉几十点**
   - 真实踩坑账单：跑完 **18 段 H3 有声视频** 实际干活只花了 **17 点**，结果中途等确认忘关机挂了一晚，白白扣掉 **54 点**。
   - **Colab Tools 怎么帮**：盯紧 ComfyUI 队列和显卡状态，下载几十 GB 模型或合成音视频时绝不误关；一旦队列全部跑完并闲下来（默认 10 分钟），**自动停卡，再去官网查一次确认真的停了**，那 54 点一分都不用多花。
2. **每次换新机器都要重新装环境、写脚本、传网盘，太折腾**
   - **Colab Tools 怎么帮**：启动脚本直接内置在软件里，开机自动送上去装。主页「当前任务」卡片通过分组菜单随选 **H3 Flash 极速版**、**H3 原版 (31B)**、**轻量 GGUF**、**大模型代理** 以及进阶的 **自定义 H3 / 通用 ComfyUI / 纯开机**；所有 H3 版本共用同一份 **21.5 GB 通用底座**，换版本不用重下；还支持「按抢到的显卡切换配置」（细分 **A100 高配 80GB** 与 **A100 标准 40GB**，按实测显存自动分流）。
3. **直接拿软链接挂 Google Drive 读几十 GB 大模型，慢到卡死还动不动掉盘**
   - **Colab Tools 怎么帮**：聪明分工——有 Google Drive 时，开机先把 H3 底座与主权重按需顺序拷到云端本地高速盘（并消除 HF 下载双倍占盘），你放进 `ColabTools/models/` 里的其他模型通过 `extra_model_paths.yaml` 零拷贝直挂立即可见；工作流开机从 `ColabTools/workflows/` 拷入本地高速盘，运行期加锁单向增量备份回 Drive 并在关机前冲刷落盘，同时预装官方 **ComfyUI-Manager v4** 与画布内服务端补模插件，**每生成完一条视频立刻自动写进 Drive 的 `outputs` 文件夹**。不想绑 Drive 也能直接纯云端试跑。
4. **Colab 网页一关就断连，原生代理开 ComfyUI 动不动黑屏**
   - **Colab Tools 怎么帮**：装好 ComfyUI 后，自动通过**本机加密通道**帮你弹出浏览器直接用——不暴露任何无认证公网链接，也不会黑屏断流。默认使用 `127.0.0.1:8188`，端口被占用时会自动换一个可用的本机端口。纯 Go 零依赖打包（每个 ZIP 约 10 MB，无 Electron），提供 **Windows 和 macOS** 原生界面。

---

## 除了视频模型，大模型代理照样一键搞定

如果你平时也会把 Colab 的 GPU 拿来跑开源大模型、代理给本机编程工具用，在主页「当前任务」卡片里点一下 **「大模型代理」** 就行：
- **免手动传脚本开箱即用**：内置常用模型预设（**Qwen2.5-Coder 14B / 32B**、**Qwen3 32B** 或自定义 Hugging Face 仓库）与通用 `llama.cpp` 启动脚本，生成强随机 API Key 鉴权保护（如你自己在 Google Drive 放了自定义脚本，仍优先执行你的脚本）；
- 自动探测并安全同步到 **[CC Switch](https://github.com/farion1231/cc-switch)**、**OpenCode**（`opencode.json`）与 **Codex CLI**（`config.toml`），改前自动备份、不改你原本激活的官方订阅，也不往配置文件里写明文密钥；
- 一键拉起 **Claude Code**，还自带 **OpenAI (`/v1`) + Anthropic** 双协议安全复制模板，Cherry Studio、Cline、Roo Code、Cursor 都能直接贴。

---

## 下载与使用

### 准备条件
- **Windows 11 x64**（Intel 或 AMD 处理器），通过 **WSL 2 和 Ubuntu 24.04** 运行 Google 官方工具。
- **macOS 14 或更高版本**，支持 Apple 芯片和 Intel 处理器的 Mac。
- 首次打开会检查**官方 Google Colab 工具**，缺少时可以一键安装。Intel 版会给应用单独安装所需的 Python 环境。

### 方式一：直接下载安装包（推荐）

Windows 用户打开「设置 → 系统 → 系统信息」查看系统类型。Mac 用户打开苹果菜单中的「关于本机」查看芯片。

| 电脑类型 | v0.3.35 安装包 |
| --- | --- |
| Windows 11，基于 x64 的处理器 | [下载 Windows x64 版 ZIP](https://github.com/LJMStark/Colab-Tools/releases/download/v0.3.35/Colab-Tools-v0.3.35-Windows-x86_64.zip) |
| 「芯片」显示 Apple M1、M2 等 M 系列型号 | [下载 Apple 芯片版 ZIP（arm64）](https://github.com/LJMStark/Colab-Tools/releases/download/v0.3.35/Colab-Tools-v0.3.35-macOS-arm64.zip) |
| 「处理器」显示 Intel | [下载 Intel 版 ZIP（x86_64）](https://github.com/LJMStark/Colab-Tools/releases/download/v0.3.35/Colab-Tools-v0.3.35-macOS-x86_64.zip) |

**Windows 安装**

1. 将 ZIP 解压到准备长期使用的文件夹，双击 `Colab Tools.exe`。
2. 如果开箱向导提示缺少 Ubuntu，在管理员 PowerShell 中执行 `wsl --install -d Ubuntu-24.04`，按提示重启。首次打开 Ubuntu 24.04 并创建 Linux 用户，然后回到应用点「重新体检」。
3. 点向导中的按钮安装 Google 官方工具并绑定账号。下载的成片保存在 Windows「下载」下的 `ColabTools` 文件夹。更新时先完成正在执行的任务，从系统托盘退出应用，再用新版本替换原来的 EXE。

[微软 WSL 安装指南](https://learn.microsoft.com/zh-cn/windows/wsl/install)

<details>
<summary>Windows 首次启动向导</summary>

![Windows 首次启动向导](docs/images/preview-windows-onboarding.png)

</details>

**Mac 安装**

1. 解压下载的 ZIP，把 **`Colab Tools.app`** 拖进「应用程序」后打开（后续新版本会在后台静默下载验签，就绪后点击右上角「重启以安装更新」即可无痛升级，不会关停运行中的云端机器）。
2. 跟着 2 步开箱引导（环境体检 + 绑定账号）进入「**主页**」，默认已经选好 **H3 Flash 极速版 + 智能挑卡 + Drive 存片 + 跑完自动关机**，直接点左上角 **云端电源发光圆钮（点击开机）** 就行。

> **系统弹窗提示**：开源工具使用自签发布。首次打开如遇提示，请右键应用点「打开」（或在终端执行 `xattr -cr "/Applications/Colab Tools.app"`）。

### 方式二：自己从源码编译（纯 Go，无需 Xcode）
```bash
git clone https://github.com/LJMStark/Colab-Tools.git
cd Colab-Tools

# 跑全量测试（含并发检测）
GOTOOLCHAIN=auto go test -race ./...

# 打包 macOS .app + zip 并安装到 /Applications
chmod +x scripts/package.sh
./scripts/package.sh --mac --zip --install
```

---

## 安全与合规承诺

- **全部走 Google 官方 `google-colab-cli`**：开机、停机、查点数、SSH 加密通道（`colab ssh --proxy-mode`）和打开网页都调用官方命令，不碰任何私密接口。
- **账号凭证**保存在 macOS 钥匙串或 Windows 凭据管理器。命令运行期间的临时登录文件仅向当前用户及必要的系统账户开放，用完后覆写并删除。
- **前两轮自动冲刺与防重复计费护栏**：标准排队最多 **8 轮 / 30 分钟**（前两轮 `30–60s` / `60–90s` 自动冲刺，随后 `90–180s`；持续守候 `4–6 分钟/轮`），给足 `180s/240s` 慢分配超时保护，遇超时或断连自动三次只读核账防止开出双机，支持「开机请求代理」与「去网页试试」；遇真实 `429` 限流立即冷静保护（至少 15 分钟，遵从更长 `Retry-After`）。请遵守 [Google Colab 官方服务条款](https://research.google.com/colaboratory/faq.html)，切勿用多账号绕过免费配额。详情见 [SECURITY.md](SECURITY.md)。

---

## 联系作者与交流群

> 如果它帮你省下了点数或少踩了坑，欢迎点个 ⭐ Star！遇到问题直接提 Issue 或进群交流。

- **X (Twitter)**：[https://x.com/starkljm](https://x.com/starkljm)
- **联系方式**：X 私信 [`@starkljm`](https://x.com/starkljm)（群二维码过期请私信拉群）
- **微信交流群（Colab Tools 交流群）**：

<p align="left">
  <img src="assets/wechat-qr.png" width="220" alt="Colab Tools 微信交流群二维码" />
</p>

---

## License

基于 [MIT License](LICENSE) 开源。Copyright © 2026 [LJMStark](https://github.com/LJMStark).
