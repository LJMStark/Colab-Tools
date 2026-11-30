package uiapp

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/app"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"
)

const homeBentoCardHeight float32 = 166

func (m *MainUI) selectH3Preset(acc core.AccountProfile, variant core.H3Variant) {
	m.DraftAccountID = ""
	m.Svc.RequestSelectTaskPreset(acc.ID, core.RecipeH3Video, variant)
}

// Card 1 (Top-Row 1): 云端电源 — 发光玻璃电源球（全屏唯一视觉焦点）+ 运行计时 + 可用时长
func (m *MainUI) bentoPowerHero(c *ui.Context, pal Palette, acc core.AccountProfile, rt core.AccountRuntimeState) {
	isRunning := rt.Phase.IsRunning()
	isQueuing := rt.Phase.IsQueuing()
	isStarting := rt.Phase.Kind == core.PhaseStarting
	isStopping := rt.Phase.Kind == core.PhaseStopping
	isCooling := rt.QueueCircuitBreakTill != nil && rt.QueueCircuitBreakTill.After(time.Now())
	cliReady := m.Svc.ViewState().CLIInstalled

	badge := fmt.Sprintf("上限 %dh", acc.MaxSessionHours())
	iconCol := pal.TextMuted
	orbState := PowerOrbIdle
	stateText := "已关机"
	stateCol := pal.TextMuted
	watchText := "00:00:00"
	watchCol := pal.TextFaint
	subLine := fmt.Sprintf("上限 %dh", acc.MaxSessionHours())
	actionLabel := "点击开机"
	actionTint := &pal.Amber
	footRight := "成片存 Drive"
	if acc.DeployRecipe.IsVideoComfy() && !acc.UseGoogleDrive {
		footRight = "仅存临时盘"
	} else if acc.DeployRecipe == core.RecipeLLMProxy {
		footRight = "大模型代理"
	} else if acc.DeployRecipe == core.RecipeNone {
		footRight = "纯净算力"
	}

	var onPowerClick func()
	if isRunning {
		shape := "Std"
		if core.EffectiveUseHighMem(acc) && !rt.SessionUsedStandardRAM {
			shape = "High-RAM"
		}
		badge = fmt.Sprintf("%s %s", rt.ShortGPUName(), shape)
		iconCol = pal.Emerald
		orbState = PowerOrbRunning
		stateText = "已开机"
		stateCol = pal.Emerald
		watchText = core.FormatStopwatch(rt.SessionUptimeSec)
		watchCol = pal.TextPrimary
		remCapSec := rt.RemainingCapSecondsForAccount(acc)
		subLine = fmt.Sprintf("剩 %s", core.FormatDuration(remCapSec))
		actionLabel = "点此关机"
		actionTint = &pal.Coral
		footRight = fmt.Sprintf("上限 %dh", acc.MaxSessionHours())
		onPowerClick = func() { m.Svc.RequestConfirmStop(acc.ID) }
	} else if isQueuing || isStarting {
		iconCol = pal.Amber
		orbState = PowerOrbQueuing
		stateCol = pal.Amber
		watchCol = pal.TextPrimary
		waitSec := 0
		if !rt.QueueStartedAt.IsZero() {
			waitSec = max(0, int(time.Since(rt.QueueStartedAt).Seconds()))
		}
		watchText = core.FormatStopwatch(waitSec)
		if rt.Phase.QueuePersistent {
			badge = fmt.Sprintf("守候 第%d轮", max(1, rt.Phase.QueueAttempt))
			stateText = "守候中"
		} else if isQueuing {
			badge = fmt.Sprintf("第 %d/%d 轮", max(1, rt.Phase.QueueAttempt), max(1, rt.Phase.QueueMax))
			stateText = "抢卡中"
		} else {
			badge = "申请中"
			stateText = "开机中"
		}
		tgt := rt.Phase.TargetsSummary
		if tgt == "" {
			tgt = core.QueueTargetsSummary(core.EffectiveQueueTargets(acc))
		}
		subLine = tgt
		if isQueuing {
			actionLabel = "点此取消"
			actionTint = &pal.Coral
			onPowerClick = func() { m.Svc.CancelQueue(acc.ID) }
		} else {
			actionLabel = "正在分配…"
			actionTint = nil
		}
		footRight = ""
	} else if isStopping {
		badge = "释放中"
		iconCol = pal.Coral
		orbState = PowerOrbStopping
		stateText = "关机中"
		stateCol = pal.Coral
		watchText = core.FormatStopwatch(rt.SessionUptimeSec)
		watchCol = pal.TextMuted
		subLine = "正在确认停止计费"
		actionLabel = "停止中…"
		actionTint = nil
		footRight = ""
	} else {
		rateEst := core.PrelaunchRateEstimate(acc)
		if hrs, _, hasEst := rt.EstimatedHoursRemaining(acc); hasEst {
			if acc.IsFreeOnly() {
				subLine = fmt.Sprintf("%s · 约 %.0fh", rateEst, hrs)
			} else {
				subLine = fmt.Sprintf("%s · 预计 %.0fh", rateEst, hrs)
			}
		} else if acc.IsFreeOnly() {
			subLine = "免费池 · 12h"
		} else {
			subLine = rateEst
		}
		if isCooling || !cliReady {
			orbState = PowerOrbDisabled
			actionLabel = "暂不可用"
			actionTint = nil
		} else {
			iconCol = pal.Amber
			onPowerClick = func() { m.Svc.DeployNow(acc.ID) }
		}
	}

	BentoCard(c, pal, homeBentoCardHeight, func() {
		TileIconHeader(c, pal, "power", iconCol, "云端电源", badge, nil)

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Grow(1).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, stateText).FontSize(12).FontWeight(500).TextColor(stateCol).MaxLines(1)
				ui.Text(c, watchText).FontSize(21).FontWeight(500).FontFeatures("tnum").TextColor(watchCol).MaxLines(1)
				ui.Text(c, subLine).FontSize(11).FontFeatures("tnum").TextColor(pal.TextMuted).MaxLines(1).Ellipsis("…")
			})
			DrawPowerOrb(c, pal, orbState, 60, actionLabel, onPowerClick)
		})

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			if onPowerClick != nil {
				SilentLinkBtn(c, pal, actionLabel, actionTint, false, onPowerClick)
			} else {
				ui.Text(c, actionLabel).FontSize(11).TextColor(pal.TextFaint).MaxLines(1)
			}
			if footRight != "" {
				ui.Text(c, "·").FontSize(11).TextColor(pal.TextFaint)
				ui.Text(c, footRight).FontSize(11).TextColor(pal.TextFaint).Grow(1).MaxLines(1).Ellipsis("…")
			}
		})
	})
}

// Card 2 (Top-Row 2): GPU 负载 — 蓝绿渐变阶梯柱图
func (m *MainUI) bentoGPULoad(c *ui.Context, pal Palette, acc core.AccountProfile, rt core.AccountRuntimeState) {
	isRunning := rt.Phase.IsRunning()
	highLoad := isRunning && rt.GPUUtilPercent >= 80
	badge := "待机"
	if isRunning {
		if highLoad {
			badge = "高负载"
		} else {
			badge = "正常"
		}
	}

	BentoCard(c, pal, homeBentoCardHeight, func() {
		TileIconHeader(c, pal, "gpu", pal.Emerald, "GPU", badge, nil)

		ui.Row(c).AlignItems(ui.End).Gap(3).Children(func() {
			if isRunning {
				ui.Textf(c, "%d", rt.GPUUtilPercent).FontSize(26).FontWeight(500).FontFeatures("tnum").TextColor(pal.TextPrimary).MaxLines(1)
				ui.Text(c, "%").FontSize(13).FontWeight(400).TextColor(pal.TextMuted).Padding(0, 0, 3, 0)
			} else {
				ui.Text(c, "0").FontSize(26).FontWeight(500).FontFeatures("tnum").TextColor(pal.TextMuted).MaxLines(1)
				ui.Text(c, "%").FontSize(13).FontWeight(400).TextColor(pal.TextFaint).Padding(0, 0, 3, 0)
			}
		})

		ui.Spacer(c)
		DrawGPUStepBars(c, pal, rt.GPUUtilPercent, rt.GPUUtilHistory, isRunning, 36)

		foot := "开机后实时显示 GPU 负载"
		if isRunning {
			if highLoad {
				foot = fmt.Sprintf("%s · 高负载运行中", rt.ShortGPUName())
			} else {
				foot = fmt.Sprintf("%s · 负载平稳", rt.ShortGPUName())
			}
		}
		ui.Text(c, foot).FontSize(11).TextColor(pal.TextMuted).MaxLines(1).Ellipsis("…")
	})
}

// Card 3 (Top-Row 3): 显存占用 — 真实 VRAMHistory 暖金折线面积图
func (m *MainUI) bentoVRAMUsage(c *ui.Context, pal Palette, acc core.AccountProfile, rt core.AccountRuntimeState) {
	isRunning := rt.Phase.IsRunning()
	vramPct := int(math.Round(rt.VRAMRatio() * 100))
	badge := "未分配"
	if isRunning {
		if rt.VRAMTotalMB > 0 {
			badge = fmt.Sprintf("%.0f GB", float64(rt.VRAMTotalMB)/1024.0)
		} else {
			badge = "同步中"
		}
	}

	var curvePts []float64
	if isRunning && rt.VRAMTotalMB > 0 {
		if len(rt.VRAMHistory) >= 2 {
			curvePts = rt.VRAMHistory
		} else {
			v := math.Min(100, math.Max(0, float64(vramPct)))
			curvePts = []float64{v, v}
		}
	}

	BentoCard(c, pal, homeBentoCardHeight, func() {
		TileIconHeader(c, pal, "vram", pal.Amber, "显存", badge, nil)

		ui.Row(c).AlignItems(ui.End).Gap(3).Children(func() {
			if isRunning && rt.VRAMTotalMB > 0 {
				ui.Textf(c, "%d", vramPct).FontSize(26).FontWeight(500).FontFeatures("tnum").TextColor(pal.TextPrimary).MaxLines(1)
				ui.Text(c, "%").FontSize(13).FontWeight(400).TextColor(pal.TextMuted).Padding(0, 0, 3, 0)
			} else if isRunning {
				ui.Text(c, "读取中").FontSize(21).FontWeight(500).TextColor(pal.TextMuted).MaxLines(1)
			} else {
				ui.Text(c, "—").FontSize(26).FontWeight(500).TextColor(pal.TextMuted).MaxLines(1)
			}
		})

		ui.Spacer(c)
		DrawAmberAreaCurve(c, pal, curvePts, pal.Amber, isRunning && rt.VRAMTotalMB > 0, 36)

		foot := "按所选任务自动匹配显存"
		if isRunning {
			if rt.VRAMTotalMB > 0 && rt.RAMTotalMB > 0 {
				foot = fmt.Sprintf("已用 %.1f GB · 内存 %.0f/%.0fG", float64(rt.VRAMUsedMB)/1024.0, float64(rt.RAMUsedMB)/1024.0, float64(rt.RAMTotalMB)/1024.0)
			} else if rt.VRAMTotalMB > 0 {
				foot = fmt.Sprintf("已用 %.1f / %.0f GB", float64(rt.VRAMUsedMB)/1024.0, float64(rt.VRAMTotalMB)/1024.0)
			} else if rt.RAMTotalMB > 0 {
				foot = fmt.Sprintf("内存 %.1f / %.0f GB", float64(rt.RAMUsedMB)/1024.0, float64(rt.RAMTotalMB)/1024.0)
			} else {
				foot = "正在同步显存与内存指标"
			}
		}
		ui.Text(c, foot).FontSize(11).FontFeatures("tnum").TextColor(pal.TextMuted).MaxLines(1).Ellipsis("…")
	})
}

// Card 4 (Top-Row 4): CU 余额与速率 — 诚实余量进度条 + 账单入口
func (m *MainUI) bentoBillingCU(c *ui.Context, pal Palette, acc core.AccountProfile, rt core.AccountRuntimeState) {
	webBilling := !rt.Phase.IsRunning() && rt.CURatePerHour > 0
	pendingBalance := !rt.Phase.IsRunning() && rt.LastUsageFetchAt == nil && rt.CURatePerHour == 0
	balanceFetchFailed := pendingBalance && rt.LastError != ""

	hrs, _, hasEst := rt.EstimatedHoursRemaining(acc)
	footLeft := "0.00 CU/h · 未扣点"
	footCol := pal.TextMuted
	if rt.Phase.IsRunning() {
		if rt.LastUsageFetchAt != nil || rt.CURatePerHour > 0 {
			if hasEst {
				footLeft = fmt.Sprintf("%.2f CU/h · 约 %.0fh", rt.CURatePerHour, hrs)
			} else {
				footLeft = fmt.Sprintf("%.2f CU/h", rt.CURatePerHour)
			}
		} else if acc.IsFreeOnly() {
			footLeft = "免费池 · 0.00 CU/h"
		} else {
			footLeft = "速率同步中…"
		}
	} else if webBilling {
		footLeft = fmt.Sprintf("网页端扣点 %.2f CU/h", rt.CURatePerHour)
		footCol = pal.Amber
	} else if balanceFetchFailed {
		footLeft = "点数读取失败"
		footCol = pal.Amber
	} else if pendingBalance {
		footLeft = "正在读取点数…"
	} else if hasEst {
		footLeft = fmt.Sprintf("未扣点 · 约可跑 %.0fh", hrs)
	}

	// Honest balance ratio relative to account tier baseline (no fabricated synthetic trend slope)
	balRatio := 0.0
	if !pendingBalance && !balanceFetchFailed && rt.CUBalance > 0 {
		refCU := 100.0
		if rt.CUBalance > 500 {
			refCU = 2500.0
		} else if rt.CUBalance > 100 {
			refCU = 500.0
		}
		balRatio = math.Min(1.0, math.Max(0.06, rt.CUBalance/refCU))
	}

	BentoCard(c, pal, homeBentoCardHeight, func() {
		TileIconHeader(c, pal, "cu", pal.Amber, "CU 余额", acc.DisplayTierBadge(), nil)

		ui.Row(c).AlignItems(ui.End).Gap(4).Children(func() {
			if balanceFetchFailed {
				ui.Text(c, "—").FontSize(26).FontWeight(500).TextColor(pal.TextMuted).MaxLines(1)
			} else if pendingBalance {
				ui.Text(c, "读取中…").FontSize(21).FontWeight(500).TextColor(pal.TextMuted).MaxLines(1)
			} else {
				ui.Text(c, core.FormatCU(rt.CUBalance)).FontSize(26).FontWeight(500).FontFeatures("tnum").TextColor(pal.TextPrimary).MaxLines(1)
				ui.Text(c, "CU").FontSize(12).FontWeight(400).TextColor(pal.TextMuted).Padding(0, 0, 3, 0)
			}
		})

		ui.Spacer(c)
		barCol := pal.Amber
		if rt.Phase.IsRunning() && rt.CURatePerHour > 0 && rt.CURatePerHour < 12 {
			barCol = pal.Emerald
		}
		DrawSlimPillBar(c, pal, balRatio, barCol, 0, 6)

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(4).Children(func() {
			ui.Text(c, footLeft).FontSize(11).FontFeatures("tnum").TextColor(footCol).Grow(1).MaxLines(1).Ellipsis("…")
			if balanceFetchFailed {
				SilentLinkBtn(c, pal, "刷新", &pal.Amber, false, func() {
					go m.Svc.RefreshAccount(acc.ID, true, false)
				})
			}
			SilentLinkBtn(c, pal, "账单 ›", nil, false, func() {
				m.Svc.SetSection(app.SectionHistory)
			})
		})
	})
}

// Card 6 (Bottom-Row 2): 当前任务（极简摘要卡 + 分组浮层选择器）
func (m *MainUI) bentoCurrentTask(c *ui.Context, pal Palette, acc core.AccountProfile, rt core.AccountRuntimeState) {
	pendingSwitch := rt.HasPendingModeSwitch(acc)
	matchedRuleRunning := rt.Phase.IsRunning() && rt.SessionMatchedRuleID != "" && !pendingSwitch
	displayAcc := acc
	if matchedRuleRunning {
		displayAcc = core.SessionEffectiveProfile(acc, rt)
	}

	taskTitle := "H3 Flash 极速版"
	categoryBadge := "视频创作"
	taskFoot := "6 步快出片 · 自动装 ComfyUI"
	iconCol := pal.Amber
	var badgeAlert *ui.Color
	showDetailBtn := false
	switch displayAcc.DeployRecipe {
	case core.RecipeH3Video:
		switch displayAcc.H3Variant {
		case core.H3VariantOriginal:
			taskTitle = "H3 原版 (31B)"
			taskFoot = "31B 满血双权重 · 画质最高"
		case core.H3VariantFlashGGUF:
			taskTitle = "轻量 GGUF"
			taskFoot = fmt.Sprintf("24G L4 友好 · %s 精度", displayAcc.H3GGUFQuant)
		case core.H3VariantCustom:
			taskTitle = "自定义 H3"
			taskFoot = "自定义 HF 仓库 / 仅用 Drive"
		}
	case core.RecipeComfyUIGeneral:
		taskTitle = "通用 ComfyUI"
		categoryBadge = "视频创作"
		taskFoot = "纯净 ComfyUI · 自由装节点"
		iconCol = pal.Violet
	case core.RecipeLLMProxy:
		categoryBadge = "大模型"
		iconCol = pal.Sky
		if spec, ok := core.LookupLLMPreset(displayAcc.LLMPreset); ok {
			taskTitle = spec.Label
			taskFoot = spec.Subtitle
		} else if _, alias, _, _ := core.EffectiveLLMConfig(displayAcc.LLMPreset, displayAcc.LLMHFRepo, displayAcc.LLMModelAlias, displayAcc.LLMModelFile, displayAcc.LLMContextSize); alias != "" {
			taskTitle = alias
			taskFoot = "自定义 GGUF 模型 · 自动同步工具"
		} else {
			taskTitle = "大模型代理"
			taskFoot = "OpenAI / Anthropic 兼容"
		}
	case core.RecipeNone:
		categoryBadge = "裸机"
		iconCol = pal.TextMuted
		if strings.TrimSpace(displayAcc.DriveScriptPath) != "" {
			taskTitle = "自定义脚本"
			taskFoot = "开机挂载 Drive 并运行脚本"
		} else {
			taskTitle = "纯开机"
			taskFoot = "纯净环境 · 仅抢卡与守护"
		}
	}
	if (acc.DeployRecipe == core.RecipeH3Video && (acc.H3Variant == core.H3VariantFlashGGUF || acc.H3Variant == core.H3VariantCustom)) ||
		acc.DeployRecipe == core.RecipeLLMProxy {
		showDetailBtn = true
	}

	footCol := pal.TextMuted
	if pendingSwitch {
		categoryBadge = "下次开机"
		a := pal.Amber
		badgeAlert = &a
		taskFoot = fmt.Sprintf("运行：%s · 下次生效", rt.EffectiveSessionTaskLabel(acc))
		footCol = pal.Amber
	}

	activeRuleCount := 0
	if acc.EnableGPUOverrides {
		for _, r := range acc.GPUOverrides {
			if len(r.Accelerators) > 0 {
				activeRuleCount++
			}
		}
	}

	var pickerTrigger ui.Element
	BentoCard(c, pal, homeBentoCardHeight, func() {
		TileIconHeader(c, pal, "task", iconCol, "当前任务", categoryBadge, badgeAlert)

		ui.Text(c, taskTitle).FontSize(19.5).FontWeight(500).TextColor(pal.TextPrimary).MaxLines(1).Ellipsis("…")

		if matchedRuleRunning {
			ui.Text(c, "按卡规则生效 · "+taskFoot).FontSize(11).TextColor(pal.Emerald).MaxLines(1).Ellipsis("…")
		} else if activeRuleCount > 0 && !pendingSwitch {
			ui.Textf(c, "按卡规则 ×%d · %s", activeRuleCount, taskFoot).FontSize(11).TextColor(pal.Amber).MaxLines(1).Ellipsis("…")
		} else {
			ui.Text(c, taskFoot).FontSize(11).TextColor(footCol).MaxLines(1).Ellipsis("…")
		}

		ui.Spacer(c)

		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			trigBg := pal.SubtleBg
			caret := "▾"
			if m.ShowTaskPicker {
				trigBg = WithAlpha(pal.Amber, 0.16)
				caret = "▴"
			}
			pickerTrigger = ui.Row(c).Grow(1).Padding(6, 9).Radius(8).
				Background(trigBg).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().
				OnClick(func() {
					m.ShowTaskPicker = !m.ShowTaskPicker
				}).Children(func() {
				ui.Text(c, "切换任务方案").FontSize(11.5).FontWeight(500).TextColor(pal.TextPrimary).MaxLines(1).Ellipsis("…")
				ui.Spacer(c)
				ui.Text(c, caret).FontSize(12).TextColor(pal.TextMuted)
			})
			if showDetailBtn {
				detailEl := ui.Row(c).Padding(6, 9).Radius(8).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable().Shrink(0)
				dBg := pal.SubtleBg
				if detailEl.Hovered() {
					dBg = pal.SubtleHoverBg
				}
				detailEl.Background(dBg).
					OnClick(func() {
						m.ShowTaskPicker = false
						m.ShowHomeOptions = false
						m.ShowTaskConfig = true
					}).Children(func() {
					ui.Text(c, "参数 ›").FontSize(11.5).FontWeight(500).TextColor(pal.TextMuted).MaxLines(1)
				})
			}
		})
	})

	if pickerTrigger.Valid() {
		m.renderTaskPickerPopover(c, pal, pickerTrigger, acc)
	}
}

func (m *MainUI) renderTaskPickerPopover(c *ui.Context, pal Palette, anchor ui.Element, acc core.AccountProfile) {
	ui.PopoverBase(c, anchor, &m.ShowTaskPicker, func(panel ui.Element) {
		type taskPickerItem struct {
			title    string
			subtitle string
			tint     ui.Color
			recipe   core.DeployRecipe
			variant  core.H3Variant
			selected bool
		}
		type taskPickerGroup struct {
			heading string
			items   []taskPickerItem
		}

		noneTitle := "纯开机"
		noneSub := "纯净云端环境 · 仅抢卡、SSH 与空闲守护"
		if strings.TrimSpace(acc.DriveScriptPath) != "" {
			noneTitle = "纯开机 / 自定义脚本"
			noneSub = "仅抢卡与守护（已配置 Drive 脚本，开机将执行）"
		}

		groups := []taskPickerGroup{
			{
				heading: "视频创作（ComfyUI）",
				items: []taskPickerItem{
					{
						title:    "H3 Flash 极速版",
						subtitle: "6 步快出片 · 24G+ 显卡推荐",
						tint:     pal.Amber,
						recipe:   core.RecipeH3Video,
						variant:  core.H3VariantFlash,
						selected: acc.DeployRecipe == core.RecipeH3Video && acc.H3Variant == core.H3VariantFlash,
					},
					{
						title:    "H3 原版 (31B)",
						subtitle: "满血双权重 · 需 A100 高配 / G4 / H100",
						tint:     pal.Amber,
						recipe:   core.RecipeH3Video,
						variant:  core.H3VariantOriginal,
						selected: acc.DeployRecipe == core.RecipeH3Video && acc.H3Variant == core.H3VariantOriginal,
					},
					{
						title:    "轻量 GGUF",
						subtitle: "8–15GB 显存 · 适配 L4 / T4 省点",
						tint:     pal.Amber,
						recipe:   core.RecipeH3Video,
						variant:  core.H3VariantFlashGGUF,
						selected: acc.DeployRecipe == core.RecipeH3Video && acc.H3Variant == core.H3VariantFlashGGUF,
					},
					{
						title:    "自定义 H3",
						subtitle: "指定 HF 仓库权重或仅用 Drive 现成模型",
						tint:     pal.Amber,
						recipe:   core.RecipeH3Video,
						variant:  core.H3VariantCustom,
						selected: acc.DeployRecipe == core.RecipeH3Video && acc.H3Variant == core.H3VariantCustom,
					},
					{
						title:    "通用 ComfyUI",
						subtitle: "纯净画布 · 自由安装节点与工作流",
						tint:     pal.Violet,
						recipe:   core.RecipeComfyUIGeneral,
						selected: acc.DeployRecipe == core.RecipeComfyUIGeneral,
					},
				},
			},
			{
				heading: "大模型与编程代理",
				items: []taskPickerItem{
					{
						title:    "大模型代理",
						subtitle: "兼容 Claude / OpenCode / Codex · 自动同步",
						tint:     pal.Sky,
						recipe:   core.RecipeLLMProxy,
						selected: acc.DeployRecipe == core.RecipeLLMProxy,
					},
				},
			},
			{
				heading: "其他",
				items: []taskPickerItem{
					{
						title:    noneTitle,
						subtitle: noneSub,
						tint:     pal.TextMuted,
						recipe:   core.RecipeNone,
						selected: acc.DeployRecipe == core.RecipeNone,
					},
				},
			},
		}

		panel.AttachTo(anchor, ui.AnchorBottomRight, ui.AnchorTopRight).
			Margin(6, 0, 0, 0).
			Width(328).
			Padding(8).
			Radius(14).
			Background(pal.ModalBg).
			Border(1, pal.CardBorderTop).
			Shadow(0, 18, 42, -6, ui.RGBA(0, 0, 0, 0.50))

		ui.Scroll(c).FillWidth().Shrink(1).MaxHeight(360).Children(func() {
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				for gIdx, grp := range groups {
					if gIdx > 0 {
						ui.Box(c).FillWidth().Height(1).Background(pal.Divider)
					}
					ui.Column(c).FillWidth().Gap(2).Children(func() {
						ui.Text(c, grp.heading).FontSize(10.5).FontWeight(600).TextColor(pal.TextFaint).Padding(1, 8, 1, 8)
						for _, it := range grp.items {
							item := it
							row := ui.Row(c).FillWidth().Padding(5, 9).Radius(8).Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer).Focusable()
							if item.selected {
								row.Background(WithAlpha(item.tint, 0.13)).Border(1, WithAlpha(item.tint, 0.36))
							} else {
								row.Border(1, ui.Color{})
							}
							row.OnClick(func() {
								m.ShowTaskPicker = false
								if item.recipe == core.RecipeH3Video {
									m.selectH3Preset(acc, item.variant)
								} else {
									m.DraftAccountID = ""
									m.Svc.RequestSelectTaskPreset(acc.ID, item.recipe, "")
								}
							}).Children(func() {
								dotCol := WithAlpha(item.tint, 0.45)
								if item.selected {
									dotCol = item.tint
								}
								ui.Box(c).Width(7).Height(7).Radius(4).Background(dotCol).Shrink(0)
								ui.Column(c).Grow(1).Gap(1).Children(func() {
									ui.Text(c, item.title).FontSize(12).FontWeight(600).TextColor(pal.TextPrimary).MaxLines(1)
									ui.Text(c, item.subtitle).FontSize(10.5).TextColor(pal.TextMuted).MaxLines(1).Ellipsis("…")
								})
								if item.selected {
									ui.Text(c, "✓").FontSize(12.5).Bold().TextColor(item.tint).Shrink(0)
								}
							})
						}
					})
				}
			})
		})
	})
}

// Card 5 (Bottom-Row 1): 画布与产出 / 大模型代理 / 运行与产出（带右侧柔和微光进度环）
func (m *MainUI) bentoWorkloadOutput(c *ui.Context, pal Palette, acc core.AccountProfile, rt core.AccountRuntimeState) {
	sessionRecipe, _, kind, sessionEnableLLM := rt.EffectiveSessionState(acc)
	if kind == core.WorkloadGeneral && rt.DetectedWorkloadKind != nil {
		kind = *rt.DetectedWorkloadKind
	}
	tint := WorkloadColor(pal, kind)
	isLLM := sessionEnableLLM || sessionRecipe == core.RecipeLLMProxy || kind == core.WorkloadLLM
	isVideo := !sessionEnableLLM && (sessionRecipe.IsVideoComfy() || kind == core.WorkloadVideo || (rt.Phase.IsRunning() && rt.SessionIsVideoComfy))

	BentoCard(c, pal, homeBentoCardHeight, func() {
		if isLLM {
			ctxBadge := fmt.Sprintf("%dK", rt.ContextLimit/1024)
			prog := 0.0
			if rt.Phase.IsRunning() && rt.ServerHealthy {
				prog = rt.ContextRatio()
			}
			if rt.Phase.IsRunning() {
				TileIconHeader(c, pal, "canvas", pal.Sky, "大模型代理", ctxBadge, nil)
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Row(c).Grow(1).AlignItems(ui.End).Gap(4).Children(func() {
						if rt.ServerHealthy {
							ui.Text(c, core.FormatTokens(rt.PromptTokens)).FontSize(22).FontWeight(500).FontFeatures("tnum").TextColor(pal.TextPrimary).MaxLines(1)
							ui.Text(c, "tok").FontSize(12).TextColor(pal.TextMuted).Padding(0, 0, 3, 0)
						} else {
							ui.Text(c, "启动中").FontSize(20).FontWeight(500).TextColor(pal.TextPrimary).MaxLines(1)
							ui.Textf(c, ":%d", acc.RemoteServicePort).FontSize(11.5).FontFeatures("tnum").TextColor(pal.TextMuted).Padding(0, 0, 2, 0)
						}
					})
					DrawProgressRing(c, pal, prog, pal.Sky, 32)
				})
			} else {
				TileIconHeader(c, pal, "canvas", pal.Sky, "大模型代理", fmt.Sprintf(":%d", acc.RemoteServicePort), nil)
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Column(c).Grow(1).Gap(2).Children(func() {
						ui.Text(c, "待开机").FontSize(20).FontWeight(500).TextColor(pal.TextMuted).MaxLines(1)
						ui.Text(c, "上下文 "+ctxBadge).FontSize(11).TextColor(pal.TextFaint).MaxLines(1)
					})
					DrawProgressRing(c, pal, 0.0, pal.Sky, 32)
				})
			}

			ui.Spacer(c)

			hasTargets := acc.AutoSyncCCSwitch || acc.AutoSyncOpenCode || acc.AutoSyncCodex
			allSynced := hasTargets && (!acc.AutoSyncCCSwitch || rt.CCSwitchSynced) && (!acc.AutoSyncOpenCode || rt.OpenCodeSynced) && (!acc.AutoSyncCodex || rt.CodexSynced)
			syncLabel := "同步工具"
			var syncTint *ui.Color
			if allSynced {
				syncLabel = "✓ 已同步"
				a := pal.Amber
				syncTint = &a
			}
			syncDisabled := !rt.Phase.IsRunning() || rt.PublicURL == ""
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				ActionBtn(c, pal, syncLabel, syncTint, "", true, syncDisabled, func() {
					go m.Svc.SyncAllEnabledClients(acc.ID, false)
				})
				ActionBtn(c, pal, "Claude", nil, "", true, !rt.Phase.IsRunning() || rt.PublicURL == "", func() {
					m.Svc.LaunchClaudeTerminal(acc.ID)
				})
			})
			return
		}

		if isVideo {
			title := "画布与产出"
			badge := "仅存临时盘"
			var alertTint *ui.Color
			outputOnTemp := rt.IsTempOutputActive(acc)
			driveFallbackTemp := rt.Phase.IsRunning() && acc.UseGoogleDrive && rt.DriveMountedKnown && !rt.DriveActuallyMounted
			newCount := rt.SessionNewVideoCount
			if newCount == 0 && len(rt.SessionOutputs) > 0 {
				newCount = len(rt.SessionOutputs)
			}
			hasOutputs := len(rt.SessionOutputs) > 0

			if acc.UseGoogleDrive {
				badge = "Drive 存片"
			}
			if rt.Phase.IsRunning() {
				if rt.DeployRunning {
					title = "部署进度"
					badge = "安装中"
				} else if rt.DeployFailed {
					title = "部署中断"
					badge = "失败"
					rCol := pal.Coral
					alertTint = &rCol
				} else if outputOnTemp {
					rCol := pal.Coral
					alertTint = &rCol
					tempDisp := newCount
					if tempDisp <= 0 && rt.TempOutputVideos > 0 {
						tempDisp = rt.TempOutputVideos
					}
					if tempDisp > 0 {
						badge = fmt.Sprintf("临时盘·%d条(关机清)", tempDisp)
					} else {
						badge = "仅存临时盘(关机清)"
					}
				} else if newCount > 0 {
					badge = fmt.Sprintf("已出 %d 条", newCount)
				} else if rt.ServerHealthy {
					badge = "Drive 存片"
				} else {
					badge = "未部署"
				}
			}
			TileIconHeader(c, pal, "canvas", pal.Violet, title, badge, alertTint)

			prog := 0.0
			ringCol := pal.Emerald
			if rt.Phase.IsRunning() {
				if rt.DeployRunning {
					ringCol = pal.Amber
					if rt.WorkloadMetricRatio != nil {
						prog = *rt.WorkloadMetricRatio
					} else {
						prog = 0.25
					}
				} else if rt.DeployFailed {
					ringCol = pal.Coral
					prog = 0.0
				} else if rt.WorkloadMetricRatio != nil && rt.ServerHealthy {
					prog = *rt.WorkloadMetricRatio
				} else if rt.QueueRunning > 0 {
					prog = 0.72
				} else if rt.ServerHealthy {
					prog = 1.0
				}
			}

			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Column(c).Grow(1).Gap(2).Children(func() {
					if rt.Phase.IsRunning() {
						if rt.DeployRunning {
							val := rt.WorkloadMetricValue
							if val == "" {
								val = "准备中"
							}
							ui.Text(c, val).FontSize(20).FontWeight(500).FontFeatures("tnum").TextColor(pal.TextPrimary).MaxLines(1)
							if rt.WorkloadMetricUnit != "" {
								ui.Text(c, rt.WorkloadMetricUnit).FontSize(11).TextColor(pal.TextMuted).MaxLines(1).Ellipsis("…")
							}
						} else if rt.DeployFailed {
							ui.Text(c, "部署失败").FontSize(20).FontWeight(500).TextColor(pal.Coral).MaxLines(1)
						} else if rt.QueueRunning > 0 || rt.QueuePending > 0 {
							ui.Row(c).AlignItems(ui.End).Gap(5).Children(func() {
								ui.Textf(c, "渲染 %d", rt.QueueRunning).FontSize(20).FontWeight(500).FontFeatures("tnum").TextColor(pal.TextPrimary).MaxLines(1)
								ui.Textf(c, "排队 %d", rt.QueuePending).FontSize(11.5).TextColor(pal.TextMuted).Padding(0, 0, 2, 0).MaxLines(1)
							})
						} else if hasOutputs {
							ui.Textf(c, "新出 %d 条", max(1, newCount)).FontSize(20).FontWeight(500).FontFeatures("tnum").TextColor(pal.TextPrimary).MaxLines(1)
							subLoc := "最新：" + rt.SessionOutputs[0].Filename
							subCol := pal.TextMuted
							if !rt.SessionOutputs[0].SavedToDrive || outputOnTemp {
								subLoc = "临时盘 · " + rt.SessionOutputs[0].Filename
								subCol = pal.Coral
							}
							ui.Text(c, subLoc).FontSize(11).TextColor(subCol).MaxLines(1).Ellipsis("…")
						} else if rt.ServerHealthy {
							ui.Text(c, "已就绪").FontSize(20).FontWeight(500).TextColor(pal.Emerald).MaxLines(1)
							ui.Text(c, "ComfyUI :8188").FontSize(11).FontFeatures("tnum").TextColor(pal.TextMuted).MaxLines(1)
						} else {
							ui.Text(c, "未部署").FontSize(20).FontWeight(500).TextColor(pal.Amber).MaxLines(1)
							ui.Text(c, "点下方立即部署").FontSize(11).TextColor(pal.TextMuted).MaxLines(1)
						}
					} else {
						ui.Text(c, "待开机").FontSize(20).FontWeight(500).TextColor(pal.TextMuted).MaxLines(1)
						subNote := "仅存临时盘（关机清）"
						if acc.UseGoogleDrive {
							subNote = "成片直存 Drive"
						}
						ui.Text(c, subNote).FontSize(11).TextColor(pal.TextFaint).MaxLines(1).Ellipsis("…")
					}
				})
				DrawProgressRing(c, pal, prog, ringCol, 34)
			})

			ui.Spacer(c)

			amber := pal.Amber
			ui.Row(c).FillWidth().Gap(5).Children(func() {
				if rt.Phase.IsRunning() && rt.ServerHealthy {
					comfyLabel := "开 ComfyUI"
					var comfyTint *ui.Color
					if rt.ComfyOpening {
						comfyLabel = "连接中…"
					} else {
						comfyTint = &amber
					}
					if hasOutputs {
						ActionBtn(c, pal, "画布", comfyTint, "", false, rt.ComfyOpening, func() {
							go m.Svc.OpenComfyUI(acc.ID)
						})
						ActionBtn(c, pal, "预览", nil, "", true, false, func() {
							go m.Svc.PreviewLatestSessionVideo(acc.ID)
						})
						dlLbl := "下载"
						if rt.DownloadingOutput {
							dlLbl = "下载中…"
						}
						ActionBtn(c, pal, dlLbl, &amber, "", true, rt.DownloadingOutput, func() {
							go m.Svc.DownloadLatestSessionVideo(acc.ID)
						})
						if driveFallbackTemp {
							ActionBtn(c, pal, "重挂", &amber, "", false, false, func() {
								go m.Svc.RemountDriveNow(acc.ID)
							})
						} else if rt.SessionOutputs[0].SavedToDrive {
							ActionBtn(c, pal, "网盘", nil, "", false, false, func() {
								m.Svc.OpenDriveOutputs(acc.ID)
							})
						}
					} else {
						ActionBtn(c, pal, comfyLabel, comfyTint, "", true, rt.ComfyOpening, func() {
							go m.Svc.OpenComfyUI(acc.ID)
						})
						if driveFallbackTemp {
							ActionBtn(c, pal, "重挂", &amber, "", false, false, func() {
								go m.Svc.RemountDriveNow(acc.ID)
							})
						} else {
							ActionBtn(c, pal, "Drive", nil, "", false, false, func() {
								m.Svc.OpenDriveOutputs(acc.ID)
							})
						}
						var logTint *ui.Color
						if m.ShowDeployLog {
							logTint = &amber
						}
						ActionBtn(c, pal, "后台", logTint, "", false, false, func() {
							m.openDeployLogOverlay(acc.ID)
						})
					}
				} else if rt.Phase.IsRunning() && rt.DeployRunning {
					ActionBtn(c, pal, "查看日志", &amber, "", true, false, func() {
						m.openDeployLogOverlay(acc.ID)
					})
					ActionBtn(c, pal, "刷新", nil, "", false, false, func() {
						m.Svc.RefreshAccountTelemetryNow(acc.ID)
					})
				} else if rt.Phase.IsRunning() && rt.DeployFailed {
					ActionBtn(c, pal, "重新部署", &amber, "", true, false, func() {
						m.Svc.DeployNow(acc.ID)
					})
					ActionBtn(c, pal, "查看日志", nil, "", false, false, func() {
						m.openDeployLogOverlay(acc.ID)
					})
				} else if rt.Phase.IsRunning() {
					ActionBtn(c, pal, "立即部署", &amber, "", true, false, func() {
						m.Svc.DeployNow(acc.ID)
					})
					ActionBtn(c, pal, "查看日志", nil, "", false, false, func() {
						m.openDeployLogOverlay(acc.ID)
					})
				} else {
					ActionBtn(c, pal, "开 ComfyUI", nil, "", true, true, nil)
					ActionBtn(c, pal, "Drive", nil, "", false, false, func() {
						m.Svc.OpenDriveOutputs(acc.ID)
					})
				}
			})
			return
		}

		// 纯开机 / 通用 WebUI
		port := acc.RemoteServicePort
		if rt.DetectedServicePort != nil {
			port = *rt.DetectedServicePort
		}
		prog := 0.0
		if rt.Phase.IsRunning() {
			if rt.WorkloadMetricRatio != nil {
				prog = *rt.WorkloadMetricRatio
			} else {
				prog = float64(rt.CPUUtilPercent) / 100.0
			}
		}
		TileIconHeader(c, pal, "canvas", tint, "运行与产出", fmt.Sprintf(":%d", port), nil)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Row(c).Grow(1).AlignItems(ui.End).Gap(4).Children(func() {
				if rt.Phase.IsRunning() {
					v := rt.WorkloadMetricValue
					u := rt.WorkloadMetricUnit
					if v == "" {
						v = fmt.Sprintf("%d", rt.CPUUtilPercent)
						u = "% CPU"
					}
					ui.Text(c, v).FontSize(22).FontWeight(500).FontFeatures("tnum").TextColor(pal.TextPrimary).MaxLines(1)
					ui.Text(c, u).FontSize(11.5).TextColor(pal.TextMuted).Padding(0, 0, 2, 0).MaxLines(1)
				} else {
					ui.Text(c, "待开机").FontSize(20).FontWeight(500).TextColor(pal.TextMuted).MaxLines(1)
					ui.Text(c, "纯算力").FontSize(11.5).TextColor(pal.TextFaint).Padding(0, 0, 2, 0).MaxLines(1)
				}
			})
			DrawProgressRing(c, pal, prog, tint, 32)
		})

		ui.Spacer(c)

		amber := pal.Amber
		var openTint, logTint *ui.Color
		if rt.Phase.IsRunning() {
			openTint = &amber
		}
		if m.ShowDeployLog {
			logTint = &amber
		}
		ui.Row(c).FillWidth().Gap(6).Children(func() {
			ActionBtn(c, pal, acc.WorkloadKind.WebUIButtonTitle(), openTint, "", true, !rt.Phase.IsRunning(), func() {
				go m.Svc.OpenWorkloadWebUI(acc.ID)
			})
			ActionBtn(c, pal, "日志", logTint, "", false, false, func() {
				m.openDeployLogOverlay(acc.ID)
			})
		})
	})
}

// Card 8 (Bottom-Row 4): 空闲关机 — 完全对标图二「风扇」的 4 枚无框柔和胶囊（彻底去除亮蓝系统开关）
func (m *MainUI) bentoIdleWatchdog(c *ui.Context, pal Palette, acc core.AccountProfile, rt core.AccountRuntimeState) {
	wd := m.Svc.WatchdogStatusFor(acc)
	effectiveMins := rt.EffectiveSessionIdleTimeout(acc)
	remMin := max(0, (rt.RemainingIdleSeconds(effectiveMins)+59)/60)
	remGraceSec := rt.RemainingTempGuardGraceSeconds(time.Now())
	remGraceMin := max(1, (remGraceSec+59)/60)
	inTempGrace := rt.Phase.IsRunning() && rt.WatchdogDeferredForTempOutputs && remGraceSec > 0

	iconCol := pal.TextMuted
	badge := "已关闭"
	var alertTint *ui.Color
	if inTempGrace {
		iconCol = pal.Amber
		badge = "护片宽限"
		a := pal.Amber
		alertTint = &a
	} else if acc.AutoShutdownEnabled {
		iconCol = pal.Cyan
		badge = "自动保护"
	}

	BentoCard(c, pal, homeBentoCardHeight, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			CardIcon(c, "idle", 13.5, iconCol)
			ui.Text(c, "空闲关机").FontSize(12.5).FontWeight(500).TextColor(pal.TextMuted).MaxLines(1)
			ui.Spacer(c)
			if rt.Phase.IsRunning() && acc.AutoShutdownEnabled && wd.Kind != core.WatchdogPausedNoSignal {
				SilentLinkBtn(c, pal, "续命", &pal.Amber, false, func() {
					m.Svc.ResetIdleTimer(acc.ID)
				})
			} else if alertTint != nil {
				Badge(c, pal, badge, alertTint)
			} else {
				NeutralBadge(c, pal, badge)
			}
		})

		ui.Row(c).FillWidth().AlignItems(ui.End).Gap(4).Children(func() {
			if !acc.AutoShutdownEnabled {
				ui.Text(c, "已关闭").FontSize(22).FontWeight(500).TextColor(pal.TextMuted).MaxLines(1)
			} else if !rt.Phase.IsRunning() {
				ui.Textf(c, "%d", acc.IdleTimeoutMinutes).FontSize(25).FontWeight(500).FontFeatures("tnum").TextColor(pal.TextPrimary).MaxLines(1)
				ui.Text(c, "min").FontSize(12.5).TextColor(pal.TextMuted).Padding(0, 0, 3, 0)
			} else if inTempGrace {
				ui.Textf(c, "宽限 %d", remGraceMin).FontSize(21).FontWeight(500).FontFeatures("tnum").TextColor(pal.Amber).MaxLines(1)
				ui.Text(c, "min").FontSize(12).TextColor(pal.Amber).Padding(0, 0, 2, 0)
			} else if wd.Kind == core.WatchdogPausedNoSignal {
				ui.Text(c, "暂停").FontSize(22).FontWeight(500).TextColor(pal.Amber).MaxLines(1)
			} else if rt.ActivitySignal.IsBusy() {
				ui.Text(c, "活跃").FontSize(22).FontWeight(500).TextColor(pal.Emerald).MaxLines(1)
			} else {
				ui.Textf(c, "%d", remMin).FontSize(25).FontWeight(500).FontFeatures("tnum").TextColor(pal.TextPrimary).MaxLines(1)
				ui.Text(c, "min").FontSize(12.5).TextColor(pal.TextMuted).Padding(0, 0, 3, 0)
			}
		})

		ui.Spacer(c)

		// 4 borderless soft pills: 关 / 10m / 15m / 40m
		activeMins := effectiveMins
		ui.Row(c).FillWidth().Gap(4).Children(func() {
			ui.Column(c).Grow(1).Children(func() {
				ChipToggle(c, pal, "关", !acc.AutoShutdownEnabled, true, func() {
					if acc.QueuePersistentMode {
						m.Svc.ShowToast("持续守候开启时需保持自动关机保护，请先在「调整策略」关闭持续守候")
						return
					}
					cp := acc
					cp.AutoShutdownEnabled = false
					m.Svc.UpdateAccount(cp)
				})
			})
			for _, mins := range []int{10, 15, 40} {
				sel := activeMins == mins && acc.AutoShutdownEnabled
				minsVal := mins
				ui.Column(c).Grow(1).Children(func() {
					ChipToggle(c, pal, fmt.Sprintf("%dm", minsVal), sel, true, func() {
						cp := acc
						cp.IdleTimeoutMinutes = minsVal
						cp.AutoShutdownEnabled = true
						m.Svc.UpdateAccount(cp)
					})
				})
			}
		})

		foot := "已关停卡 · Google 仍回收久闲机"
		footCol := pal.TextMuted
		if acc.AutoShutdownEnabled {
			if inTempGrace {
				foot = fmt.Sprintf("护片宽限中 · %.2f CU/h", rt.CURatePerHour)
				footCol = pal.Amber
			} else if rt.Phase.IsRunning() {
				foot = fmt.Sprintf("当前空闲已计时 %s", core.FormatDuration(rt.IdleSeconds))
			} else {
				foot = "闲置到期自动停卡省点"
			}
		}
		ui.Text(c, foot).FontSize(11).TextColor(footCol).MaxLines(1).Ellipsis("…")
	})
}

// Card 7 (Bottom-Row 3): 挑卡与守候（柔和暖金顺位细条 + 极简策略入口）
func (m *MainUI) bentoStrategy(c *ui.Context, pal Palette, acc core.AccountProfile) {
	targets := core.EffectiveQueueTargets(acc)
	headline := core.QueueTargetsSummary(targets)
	badge := acc.GPUStrategy.DisplayName()
	fbOn, fbRounds, fbTarget := core.EffectiveFallback(acc)

	barProg := min(1.0, max(0.32, float64(len(targets))/5.0))
	if acc.QueuePersistentMode {
		barProg = 0.88
	}

	BentoCard(c, pal, homeBentoCardHeight, func() {
		TileIconHeader(c, pal, "strategy", pal.Sky, "挑卡与守候", badge, nil)

		ui.Text(c, headline).FontSize(17.5).FontWeight(500).TextColor(pal.TextPrimary).MaxLines(1).Ellipsis("…")

		ui.Spacer(c)
		DrawSlimPillBar(c, pal, barProg, pal.Amber, 0, 6)

		var parts []string
		if fbOn {
			parts = append(parts, fmt.Sprintf("%d轮保底 %s", fbRounds, fbTarget.ShortChipLabel()))
		}
		if acc.QueuePersistentMode {
			hrs := acc.QueuePersistentMaxHours
			if hrs <= 0 {
				hrs = 8
			}
			parts = append(parts, fmt.Sprintf("守候 %dh", hrs))
		}
		subText := "没货自动顺延下张卡"
		if len(parts) > 0 {
			subText = strings.Join(parts, " · ")
		}

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, subText).FontSize(11).TextColor(pal.TextMuted).Grow(1).MaxLines(1).Ellipsis("…")
			SilentLinkBtn(c, pal, "调整策略 ›", nil, false, func() {
				m.ShowTaskPicker = false
				m.ShowTaskConfig = false
				m.ShowHomeOptions = !m.ShowHomeOptions
			})
		})
	})
}

// renderTaskConfigContent renders ONLY the parameters belonging to the currently selected task
// (opened from Card 3's "参数 ›" button), completely decoupled from GPU queue strategy.
func (m *MainUI) renderTaskConfigContent(c *ui.Context, pal Palette, acc core.AccountProfile, rt core.AccountRuntimeState) {
	if acc.DeployRecipe == core.RecipeH3Video && acc.H3Variant == core.H3VariantFlashGGUF {
		SectionCard(c, pal, "轻量 GGUF 精度", acc.H3GGUFQuant, func() {
			ui.Row(c).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				for _, q := range []struct{ val, lbl string }{
					{"Q4_K_M", "Q4_K_M（约 8GB · 推荐）"},
					{"Q6_K", "Q6_K（约 11GB · 更细）"},
					{"Q8_0", "Q8_0（约 15GB · 接近原版）"},
				} {
					qv := q.val
					ChipToggle(c, pal, q.lbl, acc.H3GGUFQuant == qv, false, func() {
						cp := acc
						cp.H3GGUFQuant = qv
						m.Svc.UpdateAccount(cp)
					})
				}
			})
		})
	} else if acc.DeployRecipe == core.RecipeH3Video && acc.H3Variant == core.H3VariantCustom {
		SectionCard(c, pal, "自定义 H3 模型来源", "Drive 模式可留空；在线下载需填仓库与文件名", func() {
			driveOnly := acc.H3DriveOnly
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).Gap(2).Children(func() {
					ui.Text(c, "只用我 Google Drive 里的现成模型（不外网下载）").FontSize(12.5).FontWeight(500).TextColor(pal.TextPrimary)
					ui.Text(c, "直接把你 Drive 里的 diffusion_models 拷到高速盘开跑。").FontSize(11.5).TextColor(pal.TextMuted)
				})
				if ui.Switch(c, &driveOnly).Clicked() || driveOnly != acc.H3DriveOnly {
					cp := acc
					cp.H3DriveOnly = driveOnly
					m.Svc.UpdateAccount(cp)
				}
			})
			if !acc.H3DriveOnly {
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &m.H3CustomRepoDraft).Placeholder("HuggingFace 仓库，如 owner/repo").Grow(1)
					})
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &m.H3CustomFilesDraft).Placeholder("模型文件名（多个用英文逗号隔开）").Grow(1)
						SmallActionButton(c, pal, "保存来源", &pal.Amber, false, func() {
							repo := strings.TrimSpace(m.H3CustomRepoDraft)
							files := core.SanitizeCustomHFFiles(m.H3CustomFilesDraft)
							if !core.IsValidHFRepo(repo) || files == "" {
								m.Svc.ShowToast("仓库格式应为 owner/repo，且文件名不能包含空格或特殊字符")
								return
							}
							cp := acc
							cp.H3CustomHFRepo = repo
							cp.H3CustomHFFiles = files
							m.Svc.UpdateAccount(cp)
							m.Svc.ShowToast("已保存自定义 H3 模型来源")
						})
					})
				})
			}
		})
	} else if acc.DeployRecipe == core.RecipeLLMProxy {
		curPreset := acc.LLMPreset
		if curPreset == "" {
			if strings.TrimSpace(acc.LLMHFRepo) != "" {
				curPreset = core.LLMPresetCustom
			} else {
				curPreset = core.LLMPresetDefault14B
			}
		}
		_, effAlias, _, _ := core.EffectiveLLMConfig(acc.LLMPreset, acc.LLMHFRepo, acc.LLMModelAlias, acc.LLMModelFile, acc.LLMContextSize)
		if effAlias == "" {
			effAlias = "qwen2.5-14b"
		}
		SectionCard(c, pal, "大模型代理模型配置", effAlias, func() {
			ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				for _, spec := range core.AllLLMPresets {
					sp := spec
					ChipToggle(c, pal, sp.Label, curPreset == sp.ID, false, func() {
						cp := acc
						cp.LLMPreset = sp.ID
						cp.LLMHFRepo = ""
						cp.LLMModelAlias = ""
						m.LLMRepoDraft = ""
						m.LLMAliasDraft = ""
						m.Svc.UpdateAccount(cp)
					})
				}
				ChipToggle(c, pal, "自定义 HF 仓库", curPreset == core.LLMPresetCustom, false, func() {
					cp := acc
					cp.LLMPreset = core.LLMPresetCustom
					m.Svc.UpdateAccount(cp)
				})
			})
			if sp, ok := core.LookupLLMPreset(curPreset); ok {
				ui.Text(c, fmt.Sprintf("%s · 仓库 %s（按显存自动匹配量化与上下文，下方可覆盖文件/上下文）", sp.Subtitle, sp.HFRepo)).FontSize(11.5).TextColor(pal.TextMuted)
			}
			if curPreset == core.LLMPresetCustom {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.TextInput(c, &m.LLMRepoDraft).Placeholder("HuggingFace GGUF 仓库，如 owner/repo").Grow(1)
					ui.TextInput(c, &m.LLMAliasDraft).Placeholder("模型别名，如 qwen3-32b").Width(180)
				})
			}
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.TextInput(c, &m.LLMFileDraft).Placeholder("可选指定 .gguf 文件名（留空自动挑量化）").Grow(1)
				ui.TextInput(c, &m.LLMCtxDraft).Placeholder("可选上下文如 65536").Width(140)
				SmallActionButton(c, pal, "保存模型配置", &pal.Amber, false, func() {
					cp := acc
					if curPreset == core.LLMPresetCustom {
						repo := strings.TrimSpace(m.LLMRepoDraft)
						alias := strings.TrimSpace(m.LLMAliasDraft)
						if !core.IsValidHFRepo(repo) {
							m.Svc.ShowToast("请输入合法的 HuggingFace 仓库（格式 owner/repo）")
							return
						}
						if alias != "" && !core.IsValidModelAlias(alias) {
							m.Svc.ShowToast("模型别名包含非法字符")
							return
						}
						cp.LLMPreset = core.LLMPresetCustom
						cp.LLMHFRepo = repo
						cp.LLMModelAlias = alias
					}
					file := strings.TrimSpace(m.LLMFileDraft)
					if file != "" && !core.IsValidGGUFFileName(file) {
						m.Svc.ShowToast("指定文件名须为合法单文件 .gguf 名称（不可含路径分隔符）")
						return
					}
					cp.LLMModelFile = file
					ctxRaw := strings.TrimSpace(m.LLMCtxDraft)
					if ctxRaw == "" {
						cp.LLMContextSize = 0
					} else {
						ctxVal, err := strconv.Atoi(ctxRaw)
						if err != nil || core.SanitizeLLMContextSize(ctxVal) == 0 {
							m.Svc.ShowToast("上下文上限须在 4096 至 524288 之间，或留空自动适配")
							return
						}
						cp.LLMContextSize = ctxVal
					}
					m.Svc.UpdateAccount(cp)
					m.Svc.ShowToast("已保存大模型代理配置")
				})
			})
		})
		m.renderIntegrationsPanel(c, pal, acc, rt)
	}

	if rt.Phase.IsRunning() && (acc.DeployRecipe.IsVideoComfy() || acc.DeployRecipe == core.RecipeLLMProxy) {
		cliReady := m.Svc.ViewState().CLIInstalled
		ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
			SmallActionButton(c, pal, "按新参数立即重新部署", &pal.Amber, !cliReady, func() {
				m.ShowTaskConfig = false
				m.Svc.RedeployWithUpdatedParams(acc.ID)
			})
		})
	}
}

// renderHomeOptionsDrawer renders the dedicated GPU Strategy, Drive storage & Per-GPU Override rules inspector.
func (m *MainUI) renderHomeOptionsDrawer(c *ui.Context, pal Palette, acc core.AccountProfile, rt core.AccountRuntimeState) {
	isVideo := !acc.EnableLLMModule && (acc.DeployRecipe.IsVideoComfy() || acc.WorkloadKind == core.WorkloadVideo)

	// GPU Strategy & Persistent Queue
	SectionCard(c, pal, "显卡怎么挑", core.EffectiveGPUPlanSummary(acc), func() {
		modes := []struct {
			mode core.GPUStrategyMode
			name string
			desc string
			tag  string
		}{
			{core.GPUStrategyAutoSmart, "智能挑卡", "按所选任务自动配最稳顺位，没货自动顺延", "推荐"},
			{core.GPUStrategyEcoSaver, "省点模式", "优先 L4 (24G) / T4，每小时约 2.3 CU 最省钱", "省钱"},
			{core.GPUStrategyCustom, "高级自定义", "自己排多卡顺位与两阶段保底", "老手"},
		}
		ui.Grid(c).FillWidth().ColumnTracks(ui.Fr(1), ui.Fr(1), ui.Fr(1)).Gap(10).Children(func() {
			for _, item := range modes {
				it := item
				sel := acc.GPUStrategy == it.mode
				bg := pal.SubtleBg
				border := pal.SubtleBorder
				borderW := float32(1)
				if sel {
					bg = WithAlpha(pal.Amber, 0.08)
					border = WithAlpha(pal.Amber, 0.72)
					borderW = 1.5
				}
				ui.Column(c).FillWidth().Padding(11, 12).Gap(4).Radius(11).Background(bg).Border(borderW, border).Cursor(ui.CursorPointer).OnClick(func() {
					cp := acc
					cp.GPUStrategy = it.mode
					m.Svc.UpdateAccount(cp)
				}).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						ui.Text(c, it.name).FontSize(13.5).FontWeight(600).TextColor(pal.TextPrimary)
						ui.Spacer(c)
						var bt *ui.Color
						if sel {
							t := pal.Amber
							bt = &t
						}
						Badge(c, pal, it.tag, bt)
					})
					ui.Text(c, it.desc).FontSize(11.5).TextColor(pal.TextMuted).MaxLines(2)
				})
			}
		})

		if acc.GPUStrategy == core.GPUStrategyAutoSmart {
			ui.Box(c).FillWidth().Height(1).Background(pal.Divider)
			m.renderSmartStrategyDetails(c, pal, acc)
		} else if acc.GPUStrategy == core.GPUStrategyCustom {
			ui.Box(c).FillWidth().Height(1).Background(pal.Divider)
			m.renderCustomGPUStrategyDetails(c, pal, acc)
		}

		ui.Box(c).FillWidth().Height(1).Background(pal.Divider)
		m.renderPersistentQueueSection(c, pal, acc)
	})

	m.renderGPUOverridesCard(c, pal, acc)

	if isVideo {
		SectionCard(c, pal, "视频存储", "已自动启用本机加密直连与加速", func() {
			useDrive := acc.UseGoogleDrive
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).Gap(2).Children(func() {
					ui.Text(c, "成片自动存进 Google Drive").FontSize(13.5).FontWeight(600).TextColor(pal.TextPrimary)
					ui.Text(c, "开启后自动缓存底座模型并实时保存成片，自定义目录可在「设置 → 高级选项」调整。").FontSize(12).TextColor(pal.TextMuted)
				})
				if ui.Switch(c, &useDrive).Clicked() || useDrive != acc.UseGoogleDrive {
					cp := acc
					cp.UseGoogleDrive = useDrive
					m.Svc.UpdateAccount(cp)
				}
			})
		})
	}

	if rt.Phase.IsRunning() && acc.DeployRecipe.IsVideoComfy() {
		cliReady := m.Svc.ViewState().CLIInstalled
		ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
			SmallActionButton(c, pal, "按新选择立即重新部署", &pal.Amber, !cliReady, func() {
				m.Svc.DeployNow(acc.ID)
			})
		})
	}
}

func (m *MainUI) renderGPUOverridesCard(c *ui.Context, pal Palette, acc core.AccountProfile) {
	sub := "未开启（全部显卡按主页默认配置加载）"
	if acc.EnableGPUOverrides {
		sub = fmt.Sprintf("已开启 · %d 条显卡规则（未指定显卡走默认配置）", len(acc.GPUOverrides))
	}
	SectionCard(c, pal, "按抢到的显卡切换配置", sub, func() {
		enabled := acc.EnableGPUOverrides
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Cursor(ui.CursorPointer).OnClick(func() {
				cp := acc
				cp.EnableGPUOverrides = !acc.EnableGPUOverrides
				m.Svc.UpdateAccount(cp)
			}).Children(func() {
				ui.Text(c, "按抢到的显卡自动切换部署方案").FontSize(13).FontWeight(600).TextColor(pal.TextPrimary)
				ui.Text(c, "为指定显卡（如 A100 高配 / A100 标准 / L4）绑定专属视频、大模型或脚本配置；A100 开机前按实测显存区分 80G 与 40G。").FontSize(11.5).TextColor(pal.TextMuted)
			})
			if ui.Switch(c, &enabled).Clicked() || enabled != acc.EnableGPUOverrides {
				cp := acc
				cp.EnableGPUOverrides = enabled
				m.Svc.UpdateAccount(cp)
			}
		})

		if !acc.EnableGPUOverrides {
			return
		}

		queueables := acc.EffectiveQueueableAccelerators()
		claimedBy := map[core.AcceleratorOption]string{}
		for _, r := range acc.GPUOverrides {
			for _, opt := range r.Accelerators {
				claimedBy[opt] = r.ID
			}
		}

		for idx, rule := range acc.GPUOverrides {
			rIdx := idx
			rCopy := rule
			draft := m.draftForRule(rCopy)
			ui.Column(c.Key(rCopy.ID)).FillWidth().Padding(10, 12).Radius(10).Background(pal.SubtleBg).Border(1, pal.SubtleBorder).Gap(8).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					aTint := pal.Amber
					Badge(c, pal, fmt.Sprintf("规则 #%d", rIdx+1), &aTint)
					ui.Text(c, rCopy.DisplaySummary()).FontSize(12.5).FontWeight(600).TextColor(pal.TextPrimary).Grow(1).MaxLines(1).Ellipsis("…")
					SmallActionButton(c, pal, fmt.Sprintf("删除 #%d", rIdx+1), nil, false, func() {
						cp := acc
						rules := core.CloneGPUOverrideRules(cp.GPUOverrides)
						if rIdx >= 0 && rIdx < len(rules) {
							rules = append(rules[:rIdx], rules[rIdx+1:]...)
						}
						cp.GPUOverrides = rules
						delete(m.RuleDrafts, rCopy.ID)
						m.Svc.UpdateAccount(cp)
					})
				})

				ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
					ui.Text(c, "命中显卡：").FontSize(11.5).TextColor(pal.TextMuted)
					for _, hw := range queueables {
						hwOpt := hw
						inThis := slices.Contains(rCopy.Accelerators, hwOpt)
						owner, taken := claimedBy[hwOpt]
						takenByOther := taken && owner != rCopy.ID
						lbl := hwOpt.ShortChipLabel()
						if takenByOther {
							lbl += "（已占）"
						}
						ChipToggle(c, pal, lbl, inThis, false, func() {
							if takenByOther {
								m.Svc.ShowToast(fmt.Sprintf("%s 已被其他规则占用，请先在对应规则取消勾选", hwOpt.ShortChipLabel()))
								return
							}
							cp := acc
							rules := core.CloneGPUOverrideRules(cp.GPUOverrides)
							if rIdx < 0 || rIdx >= len(rules) {
								return
							}
							if pos := slices.Index(rules[rIdx].Accelerators, hwOpt); pos >= 0 {
								rules[rIdx].Accelerators = append(rules[rIdx].Accelerators[:pos], rules[rIdx].Accelerators[pos+1:]...)
							} else {
								rules[rIdx].Accelerators = append(rules[rIdx].Accelerators, hwOpt)
							}
							cp.GPUOverrides = rules
							m.Svc.UpdateAccount(cp)
						})
					}
				})

				isScriptMode := rCopy.DeployRecipe == core.RecipeNone && (strings.TrimSpace(rCopy.DriveScriptPath) != "" || strings.TrimSpace(draft.DriveScript) != "")
				type modeOpt struct {
					label   string
					active  bool
					recipe  core.DeployRecipe
					variant core.H3Variant
					script  bool
				}
				modeOpts := []modeOpt{
					{"H3 Flash", rCopy.DeployRecipe == core.RecipeH3Video && rCopy.H3Variant == core.H3VariantFlash, core.RecipeH3Video, core.H3VariantFlash, false},
					{"H3 原版 31B", rCopy.DeployRecipe == core.RecipeH3Video && rCopy.H3Variant == core.H3VariantOriginal, core.RecipeH3Video, core.H3VariantOriginal, false},
					{"轻量 GGUF", rCopy.DeployRecipe == core.RecipeH3Video && rCopy.H3Variant == core.H3VariantFlashGGUF, core.RecipeH3Video, core.H3VariantFlashGGUF, false},
					{"自定义 H3", rCopy.DeployRecipe == core.RecipeH3Video && rCopy.H3Variant == core.H3VariantCustom, core.RecipeH3Video, core.H3VariantCustom, false},
					{"通用 ComfyUI", rCopy.DeployRecipe == core.RecipeComfyUIGeneral, core.RecipeComfyUIGeneral, "", false},
					{"大模型代理", rCopy.DeployRecipe == core.RecipeLLMProxy, core.RecipeLLMProxy, "", false},
					{"自定义脚本", isScriptMode, core.RecipeNone, "", true},
					{"纯开机", rCopy.DeployRecipe == core.RecipeNone && !isScriptMode, core.RecipeNone, "", false},
				}
				ui.Row(c).FillWidth().Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
					ui.Text(c, "加载方案：").FontSize(11.5).TextColor(pal.TextMuted)
					for _, mo := range modeOpts {
						opt := mo
						ChipToggle(c, pal, opt.label, opt.active, false, func() {
							cp := acc
							rules := core.CloneGPUOverrideRules(cp.GPUOverrides)
							if rIdx < 0 || rIdx >= len(rules) {
								return
							}
							rules[rIdx].DeployRecipe = opt.recipe
							if opt.recipe == core.RecipeH3Video {
								rules[rIdx].H3Variant = opt.variant
							}
							if opt.recipe == core.RecipeLLMProxy && strings.TrimSpace(rules[rIdx].LLMPreset) == "" && strings.TrimSpace(rules[rIdx].LLMHFRepo) == "" {
								rules[rIdx].LLMPreset = core.LLMPresetCoder14B
							}
							if opt.script {
								if strings.TrimSpace(rules[rIdx].DriveScriptPath) == "" {
									rules[rIdx].DriveScriptPath = "/content/drive/MyDrive/colab-llm/scripts/start_server.sh"
								}
								draft.DriveScript = rules[rIdx].DriveScriptPath
							} else {
								rules[rIdx].DriveScriptPath = ""
								draft.DriveScript = ""
							}
							cp.GPUOverrides = rules
							m.Svc.UpdateAccount(cp)
						})
					}
				})

				// Contextual rule sub-parameters
				switch {
				case rCopy.DeployRecipe == core.RecipeH3Video && rCopy.H3Variant == core.H3VariantFlashGGUF:
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "GGUF 精度：").FontSize(11.5).TextColor(pal.TextMuted)
						for _, q := range []string{"Q4_K_M", "Q6_K", "Q8_0"} {
							qv := q
							ChipToggle(c, pal, qv, rCopy.H3GGUFQuant == qv, false, func() {
								cp := acc
								rules := core.CloneGPUOverrideRules(cp.GPUOverrides)
								if rIdx < len(rules) {
									rules[rIdx].H3GGUFQuant = qv
									cp.GPUOverrides = rules
									m.Svc.UpdateAccount(cp)
								}
							})
						}
					})
				case rCopy.DeployRecipe == core.RecipeH3Video && rCopy.H3Variant == core.H3VariantCustom:
					driveOnly := rCopy.H3DriveOnly
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						if ui.Checkbox(c, &driveOnly, "仅用 Drive 现成模型").Clicked() || driveOnly != rCopy.H3DriveOnly {
							cp := acc
							rules := core.CloneGPUOverrideRules(cp.GPUOverrides)
							if rIdx < len(rules) {
								rules[rIdx].H3DriveOnly = driveOnly
								cp.GPUOverrides = rules
								m.Svc.UpdateAccount(cp)
							}
						}
					})
					if !rCopy.H3DriveOnly {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.TextInput(c, &draft.H3Repo).Placeholder("HF 仓库 owner/repo").Width(190)
							ui.TextInput(c, &draft.H3Files).Placeholder("模型文件名（逗号分隔）").Grow(1)
							SmallActionButton(c, pal, fmt.Sprintf("保存 #%d", rIdx+1), &pal.Amber, false, func() {
								repo := strings.TrimSpace(draft.H3Repo)
								files := core.SanitizeCustomHFFiles(draft.H3Files)
								if !core.IsValidHFRepo(repo) || files == "" {
									m.Svc.ShowToast("请填合法 HF 仓库与模型文件名")
									return
								}
								cp := acc
								rules := core.CloneGPUOverrideRules(cp.GPUOverrides)
								if rIdx < len(rules) {
									rules[rIdx].H3CustomHFRepo = repo
									rules[rIdx].H3CustomHFFiles = files
									cp.GPUOverrides = rules
									m.Svc.UpdateAccount(cp)
									m.Svc.ShowToast("已保存该规则的自定义 H3 来源")
								}
							})
						})
					}
				case rCopy.DeployRecipe == core.RecipeLLMProxy:
					curP := rCopy.LLMPreset
					if curP == "" {
						if strings.TrimSpace(rCopy.LLMHFRepo) != "" {
							curP = core.LLMPresetCustom
						} else {
							curP = core.LLMPresetCoder14B
						}
					}
					ui.Row(c).FillWidth().Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
						for _, sp := range core.AllLLMPresets {
							spec := sp
							ChipToggle(c, pal, spec.Label, curP == spec.ID, false, func() {
								cp := acc
								rules := core.CloneGPUOverrideRules(cp.GPUOverrides)
								if rIdx < len(rules) {
									rules[rIdx].LLMPreset = spec.ID
									rules[rIdx].LLMHFRepo = ""
									rules[rIdx].LLMModelAlias = ""
									draft.LLMRepo = ""
									draft.LLMAlias = ""
									cp.GPUOverrides = rules
									m.Svc.UpdateAccount(cp)
								}
							})
						}
						ChipToggle(c, pal, "自定义仓库", curP == core.LLMPresetCustom, false, func() {
							cp := acc
							rules := core.CloneGPUOverrideRules(cp.GPUOverrides)
							if rIdx < len(rules) {
								rules[rIdx].LLMPreset = core.LLMPresetCustom
								cp.GPUOverrides = rules
								m.Svc.UpdateAccount(cp)
							}
						})
					})
					if curP == core.LLMPresetCustom {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.TextInput(c, &draft.LLMRepo).Placeholder("HF GGUF 仓库 owner/repo").Grow(1)
							ui.TextInput(c, &draft.LLMAlias).Placeholder("模型别名").Width(140)
						})
					}
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &draft.LLMFile).Placeholder("可选 .gguf 文件名").Grow(1)
						ui.TextInput(c, &draft.LLMCtx).Placeholder("可选上下文").Width(110)
						SmallActionButton(c, pal, fmt.Sprintf("保存 #%d", rIdx+1), &pal.Amber, false, func() {
							cp := acc
							rules := core.CloneGPUOverrideRules(cp.GPUOverrides)
							if rIdx >= len(rules) {
								return
							}
							if curP == core.LLMPresetCustom {
								repo := strings.TrimSpace(draft.LLMRepo)
								alias := strings.TrimSpace(draft.LLMAlias)
								if !core.IsValidHFRepo(repo) {
									m.Svc.ShowToast("请填写合法的 HF 仓库 owner/repo")
									return
								}
								if alias != "" && !core.IsValidModelAlias(alias) {
									m.Svc.ShowToast("模型别名格式不合法")
									return
								}
								rules[rIdx].LLMPreset = core.LLMPresetCustom
								rules[rIdx].LLMHFRepo = repo
								rules[rIdx].LLMModelAlias = alias
							} else if rules[rIdx].LLMPreset == "" {
								rules[rIdx].LLMPreset = curP
							}
							f := strings.TrimSpace(draft.LLMFile)
							if f != "" && !core.IsValidGGUFFileName(f) {
								m.Svc.ShowToast("指定文件名须为合法 .gguf 单文件名")
								return
							}
							rules[rIdx].LLMModelFile = f
							ctxS := strings.TrimSpace(draft.LLMCtx)
							if ctxS == "" {
								rules[rIdx].LLMContextSize = 0
							} else {
								v, err := strconv.Atoi(ctxS)
								if err != nil || core.SanitizeLLMContextSize(v) == 0 {
									m.Svc.ShowToast("上下文上限须在 4096 至 524288 之间")
									return
								}
								rules[rIdx].LLMContextSize = v
							}
							cp.GPUOverrides = rules
							m.Svc.UpdateAccount(cp)
							m.Svc.ShowToast("已保存该显卡规则的模型配置")
						})
					})
				case isScriptMode:
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &draft.DriveScript).Placeholder("/content/drive/MyDrive/.../start.sh").Grow(1)
						ui.TextInput(c, &draft.RemotePort).Placeholder("端口").Width(72)
						SmallActionButton(c, pal, fmt.Sprintf("保存 #%d", rIdx+1), &pal.Amber, false, func() {
							cp := acc
							rules := core.CloneGPUOverrideRules(cp.GPUOverrides)
							if rIdx >= len(rules) {
								return
							}
							rules[rIdx].DriveScriptPath = strings.TrimSpace(draft.DriveScript)
							if ps := strings.TrimSpace(draft.RemotePort); ps != "" {
								p, err := strconv.Atoi(ps)
								if err != nil || p < 1024 || p > 65535 {
									m.Svc.ShowToast("端口须在 1024–65535 之间")
									return
								}
								rules[rIdx].RemoteServicePort = p
							} else {
								rules[rIdx].RemoteServicePort = 0
							}
							cp.GPUOverrides = rules
							m.Svc.UpdateAccount(cp)
							m.Svc.ShowToast("已保存该显卡规则的启动脚本")
						})
					})
				}
			})
		}

		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			SmallActionButton(c, pal, "+ 添加显卡指定规则", &pal.Amber, false, func() {
				cp := acc
				rules := core.CloneGPUOverrideRules(cp.GPUOverrides)
				var pick []core.AcceleratorOption
				for _, hw := range queueables {
					if _, taken := claimedBy[hw]; !taken {
						pick = []core.AcceleratorOption{hw}
						break
					}
				}
				rules = append(rules, core.GPUOverrideRule{
					ID:           "gpu-rule-" + uuid.New().String()[:8],
					Accelerators: pick,
					DeployRecipe: core.RecipeH3Video,
					H3Variant:    core.H3VariantFlashGGUF,
					H3GGUFQuant:  "Q4_K_M",
				})
				cp.GPUOverrides = rules
				m.Svc.UpdateAccount(cp)
			})
			ui.Spacer(c)
			ui.Text(c, "每张显卡最多归属一条规则，其余走主页默认配置").FontSize(11.5).TextColor(pal.TextMuted)
		})
	})
}

// MARK: - Unified Bottom Table: Accounts & Running Cloud Machines

type runningMachineRow struct {
	account      core.AccountProfile
	session      core.ColabSessionItem
	isPrimary    bool
	isWebManual  bool
	isStopping   bool
	hardwareSpec string
	statusText   string
	vramRatio    float32
	hasVRAM      bool
	rateText     string
	rateAmber    bool
}

func primaryRowStatusAndVRAM(rt core.AccountRuntimeState) (string, float32, bool) {
	if rt.Phase.Kind == core.PhaseStopping {
		return "正在关机…", 0, false
	}
	if rt.VRAMTotalMB > 0 {
		return fmt.Sprintf("显存 %.1f/%.0fG", float64(rt.VRAMUsedMB)/1024.0, float64(rt.VRAMTotalMB)/1024.0), float32(rt.VRAMRatio()), true
	}
	return "运行中", 0, false
}

func formatSessionRateEstimate(acc core.AccountProfile, rt core.AccountRuntimeState, sess core.ColabSessionItem, accRowCount int) string {
	singleConfirmed := accRowCount == 1 && rt.CURatePerHour > 0 && (rt.ActiveAssignments == 0 || rt.ActiveAssignments == 1)
	if singleConfirmed {
		return fmt.Sprintf("%.2f CU/h", rt.CURatePerHour)
	}
	if acc.IsFreeOnly() && rt.CURatePerHour == 0 {
		return "免费池"
	}
	if core.NormalizeHardwareKey(sess.Hardware) != "" {
		return fmt.Sprintf("约 %.2f CU/h", core.EstimatedHourlyCU(sess.Hardware))
	}
	return "费率未知"
}

func (m *MainUI) collectRunningMachineRows(accounts []core.AccountProfile) ([]runningMachineRow, float64, bool) {
	var rows []runningMachineRow
	totalRate := 0.0
	hasRateSample := false
	seenEndpoints := map[string]bool{}
	seenBillingIdent := map[string]bool{}

	for _, acc := range accounts {
		rt := m.Svc.StateFor(acc.ID)
		var accRows []runningMachineRow
		hasPrimaryInSessions := false
		isStoppingPrimary := rt.Phase.Kind == core.PhaseStopping

		for _, sess := range rt.Sessions {
			ep := strings.TrimSpace(sess.Endpoint)
			if ep != "" && seenEndpoints[ep] {
				continue
			}
			isPrimary := !sess.IsOrphan && sess.Name == acc.SessionName
			if isPrimary {
				hasPrimaryInSessions = true
			}
			hw := strings.TrimSpace(sess.Hardware)
			if hw == "" && isPrimary {
				hw = rt.ShortGPUName()
			}
			if hw == "" {
				hw = "GPU"
			}
			shape := strings.TrimSpace(sess.Shape)
			spec := hw
			if shape != "" {
				spec = fmt.Sprintf("%s · %s", hw, shape)
			}

			statusText := "运行中"
			var vramRatio float32
			hasVRAM := false
			stoppingRow := false
			if isPrimary {
				statusText, vramRatio, hasVRAM = primaryRowStatusAndVRAM(rt)
				stoppingRow = isStoppingPrimary
			} else if sess.IsOrphan {
				statusText = "运行中 · 读不到显存"
			}
			if ep != "" {
				seenEndpoints[ep] = true
			}

			accRows = append(accRows, runningMachineRow{
				account:      acc,
				session:      sess,
				isPrimary:    isPrimary,
				isWebManual:  sess.IsOrphan,
				isStopping:   stoppingRow,
				hardwareSpec: spec,
				statusText:   statusText,
				vramRatio:    vramRatio,
				hasVRAM:      hasVRAM,
			})
		}

		if (rt.Phase.IsRunning() || isStoppingPrimary) && !hasPrimaryInSessions {
			ep := strings.TrimSpace(rt.ActiveEndpoint)
			if ep == "" || !seenEndpoints[ep] {
				if ep != "" {
					seenEndpoints[ep] = true
				}
				hw := rt.ShortGPUName()
				if hw == "" {
					hw = "GPU"
				}
				statusText, vramRatio, hasVRAM := primaryRowStatusAndVRAM(rt)
				accRows = append(accRows, runningMachineRow{
					account: acc,
					session: core.ColabSessionItem{
						Name:     acc.SessionName,
						Endpoint: ep,
						Hardware: hw,
					},
					isPrimary:    true,
					isStopping:   isStoppingPrimary,
					hardwareSpec: hw,
					statusText:   statusText,
					vramRatio:    vramRatio,
					hasVRAM:      hasVRAM,
				})
			}
		}

		billingKey := strings.ToLower(strings.TrimSpace(acc.Email))
		if billingKey == "" {
			billingKey = "id:" + acc.ID
		}
		if !seenBillingIdent[billingKey] {
			if rt.LastUsageFetchAt != nil || rt.CURatePerHour > 0 {
				hasRateSample = true
			}
			if rt.CURatePerHour > 0 && (len(accRows) > 0 || rt.ActiveAssignments > 0) {
				totalRate += rt.CURatePerHour
			}
			seenBillingIdent[billingKey] = true
		}

		for i := range accRows {
			r := &accRows[i]
			if r.isStopping {
				r.rateText = "停机中"
			} else {
				r.rateText = formatSessionRateEstimate(acc, rt, r.session, len(accRows))
			}
			r.rateAmber = r.isWebManual
		}
		rows = append(rows, accRows...)
	}
	return rows, totalRate, hasRateSample
}

func renderTotalRateSummary(c *ui.Context, pal Palette, totalRate float64, hasRateSample, hasWebManual bool) {
	rateSummary := "扣点同步中"
	rateCol := pal.TextFaint
	if totalRate > 0 {
		rateSummary = fmt.Sprintf("总扣点 %.2f CU/h", totalRate)
		if hasWebManual {
			rateCol = pal.Amber
		} else {
			rateCol = pal.TextMuted
		}
	} else if hasRateSample {
		rateSummary = "总扣点 0.00 CU/h"
	}
	ui.Text(c, rateSummary).FontSize(11.5).FontFeatures("tnum").TextColor(rateCol).MaxLines(1)
}

// renderAccountsAndMachinesTable renders a single unified bottom table on the Home page:
//   - Hidden when single-account and 0 running machines.
//   - Single-account with running machines: shows running machines (including web-manual ones).
//   - Multi-account (2+): shows every bound account in one row with its primary GPU/VRAM/CU/rate,
//     plus any extra/web-manual machines nested right underneath as distinct sub-rows.
func (m *MainUI) renderAccountsAndMachinesTable(c *ui.Context, pal Palette, selected core.AccountProfile) {
	accounts := m.Svc.AccountsSnapshot()
	runningRows, totalRate, hasRateSample := m.collectRunningMachineRows(accounts)
	if len(accounts) < 2 && len(runningRows) == 0 {
		return
	}

	hasWebManual := false
	extraByAcc := map[string][]runningMachineRow{}
	for _, r := range runningRows {
		if r.isWebManual {
			hasWebManual = true
		}
		if !r.isPrimary {
			extraByAcc[r.account.ID] = append(extraByAcc[r.account.ID], r)
		}
	}
	managedCount := m.Svc.TotalManagedRunningSessionCount()

	if len(accounts) < 2 {
		m.renderSingleAccountMachinesTable(c, pal, runningRows, totalRate, hasRateSample, managedCount, hasWebManual)
		return
	}

	cliReady := m.Svc.ViewState().CLIInstalled
	const (
		colHW   float32 = 128
		colVRAM float32 = 148
		colCU   float32 = 82
		colRate float32 = 88
		colAct  float32 = 96
	)

	title := fmt.Sprintf("账号与运行机器 (%d)", len(accounts))
	if len(runningRows) > 0 {
		title = fmt.Sprintf("账号与运行机器 (%d 账号 · %d 台运行中)", len(accounts), len(runningRows))
	}

	// Borderless minimal running machines & accounts list (mirroring Mole's bottom process table)
	ui.Column(c).FillWidth().Padding(4, 4, 0, 4).Gap(4).Children(func() {
		ui.Row(c).FillWidth().Gap(10).Padding(0, 8, 2, 8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(pal.TextPrimary).MaxLines(1)
			if managedCount >= 2 {
				stopAllLabel := "全部关机止损"
				if hasWebManual {
					stopAllLabel = fmt.Sprintf("关闭本软件 %d 台", managedCount)
				}
				SilentLinkBtn(c, pal, stopAllLabel, &pal.Coral, false, func() {
					m.Svc.RequestConfirmStopAll()
				})
			}
			ui.Spacer(c)
			if len(runningRows) > 0 {
				renderTotalRateSummary(c, pal, totalRate, hasRateSample, hasWebManual)
			}
		})

		ui.Row(c).FillWidth().Gap(10).Padding(0, 8, 2, 8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "账号与任务").FontSize(11).FontWeight(500).TextColor(pal.TextFaint).Grow(1).MinWidth(210).MaxLines(1)
			ui.Text(c, "显卡规格").FontSize(11).FontWeight(500).TextColor(pal.TextFaint).Width(colHW).MaxLines(1)
			ui.Text(c, "显存 / 状态").FontSize(11).FontWeight(500).TextColor(pal.TextFaint).Width(colVRAM).MaxLines(1)
			ui.Text(c, "CU 余额").FontSize(11).FontWeight(500).TextColor(pal.TextFaint).Width(colCU).TextAlign(ui.End).MaxLines(1)
			ui.Text(c, "扣点速率").FontSize(11).FontWeight(500).TextColor(pal.TextFaint).Width(colRate).TextAlign(ui.End).MaxLines(1)
			ui.Text(c, "操作").FontSize(11).FontWeight(500).TextColor(pal.TextFaint).Width(colAct).TextAlign(ui.End).MaxLines(1)
		})

		ui.Box(c).FillWidth().Height(1).Background(pal.Divider)

		for idx, acc := range accounts {
			if idx > 0 {
				ui.Box(c).FillWidth().Height(1).Background(pal.RowDivider)
			}
			rt := m.Svc.StateFor(acc.ID)
			isSel := acc.ID == selected.ID
			accCopy := acc

			rowEl := ui.Row(c).FillWidth().Gap(10).Padding(7, 8).Radius(8).AlignItems(ui.Center)
			if isSel {
				rowEl.Background(pal.RowSelectedBg)
			} else if rowEl.Hovered() {
				rowEl.Background(pal.SubtleBg)
			}
			rowEl.Children(func() {
				dotCol := AccountTagColor(pal, accCopy.ColorTag)
				if rt.Phase.IsRunning() {
					dotCol = pal.Emerald
				} else if rt.Phase.IsQueuing() {
					dotCol = pal.Amber
				}

				ui.Row(c).Grow(1).MinWidth(210).Gap(9).AlignItems(ui.Center).Cursor(ui.CursorPointer).OnClick(func() {
					m.Svc.SelectAccount(accCopy.ID)
				}).Children(func() {
					ui.Box(c).Width(7).Height(7).Radius(4).Background(dotCol).Shrink(0)
					sub := accCopy.Email
					if rt.Phase.IsRunning() {
						sub = rt.EffectiveSessionTaskLabel(accCopy)
					}
					labelLine := accCopy.DisplayName
					if sub != "" {
						labelLine = fmt.Sprintf("%s · %s", accCopy.DisplayName, sub)
					}
					ui.Text(c, labelLine).FontSize(12.5).FontWeight(500).TextColor(pal.TextPrimary).Grow(1).MaxLines(1).Ellipsis("…")
					if isSel {
						NeutralBadge(c, pal, "焦点")
					}
				})

				hwStr := "已关闭"
				hwCol := pal.TextFaint
				switch {
				case rt.Phase.IsRunning():
					shape := "Std"
					if core.EffectiveUseHighMem(accCopy) && !rt.SessionUsedStandardRAM {
						shape = "High-RAM"
					}
					hwStr = fmt.Sprintf("%s · %s", rt.ShortGPUName(), shape)
					hwCol = pal.TextPrimary
				case rt.Phase.Kind == core.PhaseStarting:
					hwStr = "申请中"
					hwCol = pal.Amber
				case rt.Phase.Kind == core.PhaseStopping:
					hwStr = "释放中"
					hwCol = pal.Coral
				case rt.Phase.IsQueuing():
					hwStr = "排队中"
					hwCol = pal.Amber
				}
				ui.Text(c, hwStr).FontSize(12).TextColor(hwCol).Width(colHW).MaxLines(1).Ellipsis("…")

				ui.Row(c).Width(colVRAM).Gap(8).AlignItems(ui.Center).Children(func() {
					if rt.VRAMTotalMB > 0 {
						barTint := pal.Amber
						if rt.VRAMRatio() < 0.70 {
							barTint = pal.Emerald
						}
						DrawSlimPillBar(c, pal, rt.VRAMRatio(), barTint, 52, 6)
						ui.Textf(c, "%.0f%%", rt.VRAMRatio()*100).FontSize(11.5).FontFeatures("tnum").TextColor(pal.TextMuted).MaxLines(1)
					} else {
						st, stCol := AccountDisplayStatus(accCopy, rt, pal)
						ui.Text(c, st).FontSize(11.5).TextColor(stCol).MaxLines(1)
					}
				})

				ui.Text(c, core.FormatCU(rt.CUBalance)).FontSize(12.5).FontWeight(500).FontFeatures("tnum").TextColor(pal.TextPrimary).Width(colCU).TextAlign(ui.End).MaxLines(1)

				rateText := "0.00/h"
				if rt.CURatePerHour > 0 && (rt.Phase.IsRunning() || len(rt.Sessions) > 0) {
					rateText = fmt.Sprintf("%.2f/h", rt.CURatePerHour)
				} else if rt.LastUsageFetchAt == nil {
					rateText = "—"
				}
				webBilling := !rt.Phase.IsRunning() && len(rt.Sessions) > 0 && rt.CURatePerHour > 0
				rateCol := pal.TextMuted
				if webBilling {
					rateCol = pal.Amber
				}
				ui.Text(c, rateText).FontSize(12).FontFeatures("tnum").TextColor(rateCol).Width(colRate).TextAlign(ui.End).MaxLines(1)

				ui.Row(c).Width(colAct).Justify(ui.End).AlignItems(ui.Center).Gap(4).Children(func() {
					switch {
					case rt.Phase.IsRunning():
						SilentLinkBtn(c, pal, "关机", &pal.Coral, false, func() {
							m.Svc.RequestConfirmStop(accCopy.ID)
						})
					case rt.Phase.IsQueuing():
						SilentLinkBtn(c, pal, "取消", &pal.Coral, false, func() {
							m.Svc.CancelQueue(accCopy.ID)
						})
					case rt.Phase.Kind == core.PhaseStarting:
						SilentLinkBtn(c, pal, "开机中…", &pal.Amber, true, nil)
					case rt.Phase.Kind == core.PhaseStopping:
						SilentLinkBtn(c, pal, "关机中…", &pal.Coral, true, nil)
					default:
						SilentLinkBtn(c, pal, "启动", nil, !cliReady, func() {
							m.Svc.DeployNow(accCopy.ID)
						})
					}
				})
			})

			// Nested extra / web-manual machines under this account (borderless subtle rows)
			for _, extra := range extraByAcc[accCopy.ID] {
				ex := extra
				subRow := ui.Row(c).FillWidth().Gap(10).Padding(5, 8, 5, 24).Radius(7).AlignItems(ui.Center)
				if subRow.Hovered() {
					subRow.Background(pal.SubtleBg)
				}
				subRow.Children(func() {
					ui.Row(c).Grow(1).MinWidth(194).Gap(8).AlignItems(ui.Center).Children(func() {
						dotCol := pal.TextFaint
						label := fmt.Sprintf("%s（本机其他任务）", ex.session.Name)
						if ex.isWebManual {
							dotCol = pal.Amber
							label = "网页或其他设备开启（需去网页关）"
						}
						ui.Box(c).Width(6).Height(6).Radius(3).Background(dotCol).Shrink(0)
						ui.Text(c, label).FontSize(11.5).TextColor(pal.TextMuted).Grow(1).MaxLines(1).Ellipsis("…")
					})
					ui.Text(c, ex.hardwareSpec).FontSize(12).TextColor(pal.TextPrimary).Width(colHW).MaxLines(1).Ellipsis("…")
					ui.Text(c, ex.statusText).FontSize(11.5).TextColor(pal.TextFaint).Width(colVRAM).MaxLines(1).Ellipsis("…")
					ui.Text(c, "—").FontSize(11.5).TextColor(pal.TextFaint).Width(colCU).TextAlign(ui.End).MaxLines(1)
					rCol := pal.TextMuted
					if ex.rateAmber {
						rCol = pal.Amber
					}
					ui.Text(c, ex.rateText).FontSize(11.5).FontFeatures("tnum").TextColor(rCol).Width(colRate).TextAlign(ui.End).MaxLines(1)
					ui.Row(c).Width(colAct).Justify(ui.End).AlignItems(ui.Center).Children(func() {
						if ex.isWebManual {
							SilentLinkBtn(c, pal, "关机 ↗", &pal.Amber, false, func() {
								m.Svc.RequestWebStopGuide(ex.account.ID, ex.session, ex.rateText)
							})
						} else {
							SilentLinkBtn(c, pal, "关机", &pal.Coral, false, func() {
								m.Svc.RequestConfirmStopSession(ex.account.ID, ex.session.Name)
							})
						}
					})
				})
			}
		}
	})
}

func (m *MainUI) renderSingleAccountMachinesTable(c *ui.Context, pal Palette, rows []runningMachineRow, totalRate float64, hasRateSample bool, managedCount int, hasWebManual bool) {
	const (
		colHW     float32 = 136
		colStatus float32 = 162
		colRate   float32 = 104
		colAct    float32 = 88
	)

	ui.Column(c).FillWidth().Padding(4, 4, 0, 4).Gap(4).Children(func() {
		ui.Row(c).FillWidth().Gap(10).Padding(2, 8).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).MinWidth(210).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Textf(c, "运行中的云端机器 (%d)", len(rows)).FontSize(12.5).FontWeight(500).TextColor(pal.TextPrimary).MaxLines(1)
				if managedCount >= 2 {
					stopAllLabel := "全部关机止损"
					if hasWebManual {
						stopAllLabel = fmt.Sprintf("关闭本软件 %d 台", managedCount)
					}
					SilentLinkBtn(c, pal, stopAllLabel, &pal.Coral, false, func() {
						m.Svc.RequestConfirmStopAll()
					})
				}
				renderTotalRateSummary(c, pal, totalRate, hasRateSample, hasWebManual)
			})
			ui.Text(c, "显卡规格").FontSize(11).FontWeight(500).TextColor(pal.TextFaint).Width(colHW).MaxLines(1)
			ui.Text(c, "显存 / 状态").FontSize(11).FontWeight(500).TextColor(pal.TextFaint).Width(colStatus).MaxLines(1)
			ui.Text(c, "扣点速率").FontSize(11).FontWeight(500).TextColor(pal.TextFaint).Width(colRate).TextAlign(ui.End).MaxLines(1)
			ui.Text(c, "操作").FontSize(11).FontWeight(500).TextColor(pal.TextFaint).Width(colAct).TextAlign(ui.End).MaxLines(1)
		})

		ui.Box(c).FillWidth().Height(1).Background(pal.Divider)

		for idx, item := range rows {
			if idx > 0 {
				ui.Box(c).FillWidth().Height(1).Background(pal.RowDivider)
			}
			rowCopy := item
			rowEl := ui.Row(c).FillWidth().Gap(10).Padding(7, 8).Radius(8).AlignItems(ui.Center)
			if rowEl.Hovered() {
				rowEl.Background(pal.SubtleBg)
			}
			rowEl.Children(func() {
				ui.Row(c).Grow(1).MinWidth(210).Gap(9).AlignItems(ui.Center).Children(func() {
					dotCol := pal.Emerald
					label := rowCopy.account.DeployRecipe.DisplayName()
					suffix := ""
					if rowCopy.isPrimary {
						rowRT := m.Svc.StateFor(rowCopy.account.ID)
						label = rowRT.EffectiveSessionTaskLabel(rowCopy.account)
					} else if !rowCopy.isWebManual {
						dotCol = pal.TextFaint
						label = rowCopy.session.Name
						suffix = "本机其他任务"
					} else {
						dotCol = pal.Amber
						label = "网页或其他设备开启"
						suffix = "需去网页关"
					}
					if rowCopy.isStopping {
						dotCol = pal.Coral
						suffix = "关机中"
					}
					ui.Box(c).Width(7).Height(7).Radius(4).Background(dotCol).Shrink(0)
					if suffix != "" {
						label = fmt.Sprintf("%s（%s）", label, suffix)
					}
					ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(pal.TextPrimary).Grow(1).MaxLines(1).Ellipsis("…")
				})

				ui.Text(c, rowCopy.hardwareSpec).FontSize(12).TextColor(pal.TextPrimary).Width(colHW).MaxLines(1).Ellipsis("…")

				ui.Row(c).Width(colStatus).Gap(8).AlignItems(ui.Center).Children(func() {
					if rowCopy.hasVRAM {
						barTint := pal.Amber
						if rowCopy.vramRatio < 0.70 {
							barTint = pal.Emerald
						}
						DrawSlimPillBar(c, pal, float64(rowCopy.vramRatio), barTint, 56, 6)
						ui.Text(c, rowCopy.statusText).FontSize(11.5).FontFeatures("tnum").TextColor(pal.TextMuted).MaxLines(1).Ellipsis("…")
					} else {
						stCol := pal.TextMuted
						if rowCopy.isStopping {
							stCol = pal.Coral
						} else if rowCopy.isWebManual {
							stCol = pal.TextFaint
						}
						ui.Text(c, rowCopy.statusText).FontSize(11.5).TextColor(stCol).MaxLines(1).Ellipsis("…")
					}
				})

				rCol := pal.TextPrimary
				if rowCopy.isStopping {
					rCol = pal.TextMuted
				} else if rowCopy.rateAmber {
					rCol = pal.Amber
				}
				ui.Text(c, rowCopy.rateText).FontSize(12).FontFeatures("tnum").TextColor(rCol).Width(colRate).TextAlign(ui.End).MaxLines(1)

				ui.Row(c).Width(colAct).Justify(ui.End).AlignItems(ui.Center).Children(func() {
					switch {
					case rowCopy.isStopping:
						SilentLinkBtn(c, pal, "关机中…", &pal.Coral, true, nil)
					case rowCopy.isWebManual:
						SilentLinkBtn(c, pal, "关机 ↗", &pal.Amber, false, func() {
							m.Svc.RequestWebStopGuide(rowCopy.account.ID, rowCopy.session, rowCopy.rateText)
						})
					case rowCopy.isPrimary:
						SilentLinkBtn(c, pal, "关机", &pal.Coral, false, func() {
							m.Svc.RequestConfirmStop(rowCopy.account.ID)
						})
					default:
						SilentLinkBtn(c, pal, "关机", &pal.Coral, false, func() {
							m.Svc.RequestConfirmStopSession(rowCopy.account.ID, rowCopy.session.Name)
						})
					}
				})
			})
		}
	})
}
