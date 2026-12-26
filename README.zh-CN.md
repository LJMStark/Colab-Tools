<div align="center">

<img src="assets/AppIcon.png" width="120" height="120" alt="Colab Tools 图标" />

# Colab Tools

**把 Google Colab 变成你的 AI 工作站。** 在 Mac 或 Windows 上启动 ComfyUI，继续已保存的工作流，查看成片并核对关机结果。也可把 Colab 上的大模型接入本地编程工具。应用免费开源，算力由 Google 按你的账号计量。

作者制作短片《剑落青岚》时，生成 18 段 H3 视频约用 **17 个计算单元（CU）**。同次手动运行中，显卡空转过夜又消耗约 **54 CU**。实际用量因显卡型号、工作流和运行时长而异。参见 [Compute Units 实测记录](docs/compute-units-benchmark.md)。

[English](README.md) · [简体中文](README.zh-CN.md) · [Colab Tools 桌面应用](https://colab.tools/) · [下载最新版](https://github.com/LJMStark/Colab-Tools/releases/latest) · [更新日志](CHANGELOG.md) · [安全说明](SECURITY.md)

[![CI](https://github.com/LJMStark/Colab-Tools/actions/workflows/ci.yml/badge.svg)](https://github.com/LJMStark/Colab-Tools/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/LJMStark/Colab-Tools?color=f59e0b&logo=github)](https://github.com/LJMStark/Colab-Tools/releases/latest)
[![支持 Apple 芯片和 Intel Mac](https://img.shields.io/badge/macOS-Apple%20silicon%20%7C%20Intel-111827?logo=apple&logoColor=white)](https://github.com/LJMStark/Colab-Tools/releases/latest)
[![Windows x64](https://img.shields.io/badge/Windows-x64%20%7C%20WSL%202-0078D4)](https://github.com/LJMStark/Colab-Tools/releases/latest)
[![Go](https://img.shields.io/badge/Go-1.27%20%2B%20MyGo-00ADD8?logo=go&logoColor=white)](https://github.com/egoist/mygo)
[![Colab CLI](https://img.shields.io/badge/google--colab--cli-0.8.x-4285F4)](https://github.com/googlecolab/google-colab-cli)
[![License](https://img.shields.io/badge/License-MIT-10b981)](LICENSE)

<br />
<img src="docs/images/preview-deploy-h3.png" alt="选择视频创作，查看本次启动计划" width="840" />

</div>

## 第一次生成视频

1. 安装应用，按提示连接 Google 账号。算力由 Google 提供，分配付费显卡后会开始消耗计算单元（CU）。
2. 在主页选择 **视频创作**，保留默认的 H3 Flash，点击 **启动 ComfyUI**。需要换显卡、模型或保存位置时再修改方案。
3. 浏览器要求访问 Google Drive 时，核对账号，点击 **允许**，回到应用点击 **我已允许**。如果改用临时盘，请在关机前下载成片。持续守候时，授权页打开后 90 秒内未确认会跳过 Drive。
4. H3 部署完成且队列为空时，应用会尝试打开匹配的工作流。第一次用时，在起步模板里替换首帧、填写提示词，再点 **运行**。如果只打开了画布，回主页看是否有 **打开起步模板**，或导入自己的工作流。打开画布不会提交生成任务。
5. 在主页查看队列和成片。默认确认空闲 10 分钟后，应用会请求关机并复查结果。请保持电脑唤醒、应用运行。若未能确认关机，打开 Colab 的「管理会话」检查是否仍在计费。

![运行中的 ComfyUI 队列与保存位置](docs/images/preview-main-status.png)

## 下次继续创作

在 ComfyUI 里保存工作流。连接 Drive 后，应用会把工作流备份到 `ColabTools/workflows`，下次部署时读回。主页的 **继续上次工作流** 会在新标签中打开最近保存、与当前 H3 模型匹配的文件。未保存的编辑无法恢复。部分插件可能需要重新安装。

如果还想带回首帧，在启用 Drive 的视频账号下，进入 **设置 → 展开高级参数**，打开 **把工作流用到的原图备份到 Google Drive**。默认关闭，下次部署生效。仅处理已保存工作流中启用的顶层「加载图像」引用的 PNG、JPEG 和 WebP。同名文件内容不同，先改名再上传，重新选图并保存工作流。

成片默认保存在 Drive 的 `ColabTools/outputs`。中途重连 Drive 不会转移已有文件。请先点 **全部下载** 取回临时成片，再重新部署以更改后续保存位置。关机后，在主页点 **查看成片**，或从 **记录** 查看每次任务中找到的文件和关机结果。如果提示清单不完整，请核对原目录。

<details>
<summary>显卡、模型和连接设置</summary>

开机前点 **调整设置**，选择目标显卡、空闲关机时间和成片位置。**自定义顺序** 可以指定显卡的尝试顺序。需要持续守候或按显卡切换部署方案时，展开 **高级设置**。申请高内存 A100 并不保证得到 80 GB 显存。分配后在主页查看实际显存。

视频方案包括 H3 Flash、H3 原版、轻量 GGUF、自定义 H3 和通用 ComfyUI。H3 共用约 21.5 GB 的基础权重。连接 Drive 后，应用会把需要的 H3 权重复制到算力实例的本地盘，其他模型可放在 `ColabTools/models`。应用通过官方 `google-colab-cli` 建立本机加密通道，默认端口为 `8188`，占用时会尝试其他可用端口。

![选卡、空闲关机和 Drive 设置](docs/images/preview-settings-queue.png)

</details>

Colab Tools（`colab.tools`，开源仓库 `LJMStark/Colab-Tools`）由 LJMStark 独立维护，与 Google 无隶属关系。Google 运营 Google Colab 笔记本服务并维护官方命令行工具。CoLab Software（`colabsoftware.com`）提供 CAD 工程设计评审软件，Colab tools（`colabtools.com`）提供建筑管理软件。

## Google Colab 关机与显卡管理方式对比

| 任务 | 手动操作 Google Colab 笔记本 | 在笔记本中调用 `runtime.unassign()` | Colab Tools 桌面应用 |
| --- | --- | --- | --- |
| 选择显卡 | 在网页中选择算力实例类型 | 在网页选择，或自行编写自动化逻辑 | 按顺位排队申请账号可用的目标显卡，缺货时尝试下一档 |
| 在 ComfyUI 部署 MiniMax H3 | 运行安装单元格并自行配置访问方式 | 使用笔记本中的安装单元格 | 从应用启动内置 H3 Flash 或 H3 原版部署方案 |
| 保存成片 | 配置 Google Drive 存储或手动下载 | 调用 `unassign()` 前先保存并核对文件 | Drive 挂载成功后可自动存片，也可从算力实例下载到本机 |
| 跑完后关机 | 选「代码执行程序 → 断开连接并删除运行时」 | 代码执行到该调用时请求释放当前算力实例 | 确认空闲后关停受管算力实例，并通过官方工具复查 |

想了解官方命令行工具、VS Code 扩展和其他开源项目，参见 [Google Colab 显卡管理方案对比（英文）](docs/comparisons.md)。

---

## 连接本地编程工具

在主页选择 **大模型代理**，然后选择模型。
- **Qwen4 一键部署**。选择「Qwen4 35B 无审查」，点击「开机并部署」。内置脚本按显存选择 [AtomicChat v6](https://huggingface.co/AtomicChat/Qwen4-35B-A3B-Uncensored-GGUF) 的两个分片，加载 Repair LoRA 并自动调整上下文。首次下载约 24–60 GB。收到测试回复后，应用自动将地址、密钥、模型和上下文同步到 [CC Switch](https://github.com/farion1231/cc-switch)。
- **切换 Claude Code**。首次同步会保留当前渠道。点「启用 CC Switch」后，新开的 Claude Code 会使用这个模型。若已开启 CC Switch 代理，请在其中选择同步好的渠道。应用写入前会备份配置，CC Switch 渠道和启用后的 Claude Code 设置中会保存明文密钥。
- 其他预设包括 **Qwen2.5-Coder 14B / 32B**、**Qwen3 32B** 和自定义 GGUF 仓库。这些方案仍优先使用 Google Drive 上的自定义启动脚本。**OpenCode** 和 **Codex CLI** 通过环境变量引用密钥。
- 一键拉起 **Claude Code**，还自带 **OpenAI (`/v1`) + Anthropic** 双协议安全复制模板，Cherry Studio、Cline、Roo Code、Cursor 都能直接贴。

---

## 下载与使用

### 准备条件
- **Windows 11 x64**（Intel 或 AMD 处理器），通过 **WSL 2 和 Ubuntu 24.04** 运行 Google 官方工具。
- **macOS 14 或更高版本**，支持 Apple 芯片和 Intel 处理器的 Mac。
- 首次打开会检查**官方 Google Colab 工具**，缺少时可以一键安装。Intel 版会给应用单独安装所需的 Python 环境。

### 方式一：直接下载安装包（推荐）

Windows 用户打开「设置 → 系统 → 系统信息」查看系统类型。Mac 用户打开苹果菜单中的「关于本机」查看芯片。

| 电脑类型 | v0.3.37 安装包 |
| --- | --- |
| Windows 11，基于 x64 的处理器 | [下载 Windows x64 版 ZIP](https://github.com/LJMStark/Colab-Tools/releases/download/v0.3.37/Colab-Tools-v0.3.37-Windows-x86_64.zip) |
| 「芯片」显示 Apple M1、M2 等 M 系列型号 | [下载 Apple 芯片版 ZIP（arm64）](https://github.com/LJMStark/Colab-Tools/releases/download/v0.3.37/Colab-Tools-v0.3.37-macOS-arm64.zip) |
| 「处理器」显示 Intel | [下载 Intel 版 ZIP（x86_64）](https://github.com/LJMStark/Colab-Tools/releases/download/v0.3.37/Colab-Tools-v0.3.37-macOS-x86_64.zip) |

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
2. 完成安装并绑定 Google 账号。新版主页点 **启动 ComfyUI**，旧版用左上角的电源按钮。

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

## 常见问题

### 空闲自动关机会中断正在运行的 ComfyUI 任务吗？

正在运行和等待中的 ComfyUI 任务会让应用判定算力实例仍有工作。应用还会参考部署状态和可用的负载信号。默认空闲倒计时为 10 分钟，无法确认活动状态时会暂停。自动关机需要应用持续监控。

### Colab Tools 支持 Windows 和 Intel Mac 吗？

支持。Windows 版需要 Windows 11 x64、WSL 2 和 Ubuntu 24.04。Mac 版支持 macOS 14 或更新版本，分别提供 Apple 芯片和 Intel 安装包。开箱向导可检查或安装 Google 官方 Colab 工具。

### 如何在 Google Colab 的 ComfyUI 中运行 MiniMax H3 或 H3 Flash？

在 Colab Tools 里绑定 Google 账号，在主页选 H3 Flash 或 H3 原版并开机。需要云端备份时授权 Google Drive。部署完成后，从应用打开 ComfyUI，用起步工作流提交第一段视频。参见 [生成第一段 H3 视频的操作指南](https://colab.tools/guide/)。

### Google Colab 的 Compute Units 由谁计费？

Google 通过你的 Google 账号计量 Compute Units。Colab Tools 本身免费，使用 MIT 协议。已分配的付费显卡即使空闲也可能继续扣点，实际用量随显卡型号、工作流和运行时长变化。参见 [17 CU 与 54 CU 的实测记录](docs/compute-units-benchmark.md)。

### 成片保存在哪里？

启用并成功挂载 Google Drive 时，成片默认保存到 Drive 的 `ColabTools/outputs`。如果关闭 Drive 或挂载失败，请关机前把成片下载到本机的「下载」目录下 `ColabTools` 文件夹。关机会清除算力实例上的临时文件。

更多显卡分配、账号权限和大模型代理问题，参见 [Google Colab 桌面应用常见问题（英文）](docs/faq.md)。

## 专题指南

- [设置 Google Colab 空闲自动关机](https://colab.tools/google-colab-auto-shutdown/)
- [在 Google Colab 的 ComfyUI 中运行 MiniMax H3 和 H3 Flash](https://colab.tools/minimax-h3-comfyui-colab/)
- [在 Windows 或 macOS 上安装 Google Colab 桌面应用](https://colab.tools/google-colab-desktop-app/)
- [配置 Google Colab 显卡排队和回退顺位](https://colab.tools/google-colab-gpu-queue/)
- [用 Colab 大模型代理连接本地编程工具](https://colab.tools/colab-llm-proxy/)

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
