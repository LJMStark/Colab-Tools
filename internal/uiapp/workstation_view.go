package uiapp

import (
	"fmt"
	"strings"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/app"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/egoist/mygo/ui"
)

func (m *MainUI) renderWorkstation(c *ui.Context, pal Palette, acc core.AccountProfile, rt core.AccountRuntimeState, installed bool) {
	step := nextHomeStep(acc, rt, time.Now())
	if !installed {
		step = homeStep{title: "需要安装 Colab 工具", detail: "请先完成安装，再连接 Google 账号。", primary: homeInstall}
	}
	ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(720).Gap(14).Children(func() {
			PrecisionCard(c, pal, 24, 30, func() {
				m.workstationHeader(c, pal, acc, rt, step)
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(24).Children(func() {
					ui.Column(c).Grow(1).Gap(9).Children(func() {
						ui.Text(c, step.title).FontSize(29).FontWeight(600).TextColor(pal.TextPrimary).MaxLines(2).Ellipsis("…")
						ui.Text(c, step.detail).FontSize(14).TextColor(pal.TextMuted).MaxLines(3).Ellipsis("…")
						if step.progress != nil {
							DrawSlimPillBar(c, pal, *step.progress, pal.Amber, 0, 6)
						}
						if len(step.more) > 0 {
							ui.Row(c).Gap(8).Children(func() {
								for _, a := range step.more {
									m.homeButton(c, pal, acc, rt, a, false)
								}
							})
						}
					})
					if step.primary != "" {
						m.homeButton(c, pal, acc, rt, step.primary, true)
					}
				})
				if step.tempNotice != "" {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
						ui.Text(c, step.tempNotice).FontSize(13.5).TextColor(pal.Coral).Grow(1)
						m.homeButton(c, pal, acc, rt, homeDownloadAll, false)
					})
				}
				ui.Box(c).FillWidth().Height(1).Background(pal.Divider)
				m.workstationFacts(c, pal, acc, rt)
			}).Gap(26)
			if step.primary == homeStartVideo {
				m.lastVideoRow(c, pal, acc.ID)
			}
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Padding(0, 6).Children(func() {
				if m.Svc.TotalOrphanSessionCount() > 0 {
					ui.Text(c, "有网页开启的实例，请在运行详情中检查。").FontSize(13).TextColor(pal.TextPrimary)
				} else if n := m.Svc.RunningAccountCount(); n > 1 || (n > 0 && !rt.Phase.IsRunning()) {
					ui.Textf(c, "有 %d 个账号正在运行", n).FontSize(13).TextColor(pal.TextPrimary)
				} else if acc.AutoShutdownEnabled && !needsStatusCheck(rt) && rt.Phase.Kind != core.PhaseStopping {
					ui.Text(c, "自动关机需要应用保持运行，电脑保持唤醒。").FontSize(13).TextColor(pal.TextMuted)
				}
				ui.Spacer(c)
				if step.canChoosePlan() {
					workstationButton(c, pal, "调整设置", false, func() { m.ShowHomeOptions = true })
				}
				workstationButton(c, pal, "运行详情", false, func() { m.ShowTaskPicker = false; m.showHomeDetails = true })
			})
		})
	})
}

func (m *MainUI) workstationHeader(c *ui.Context, pal Palette, acc core.AccountProfile, rt core.AccountRuntimeState, step homeStep) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
		if step.canChoosePlan() {
			segmentedBar(c, pal, true, func() {
				for _, mode := range []struct {
					label  string
					recipe core.DeployRecipe
					active bool
				}{
					{"视频创作", core.RecipeH3Video, acc.DeployRecipe.IsVideoComfy()},
					{"大模型代理", core.RecipeLLMProxy, acc.DeployRecipe == core.RecipeLLMProxy},
				} {
					btn := ui.Row(c).Padding(7, 16).Radius(7).Role(ui.RoleButton).Label(mode.label).AccessSelected(mode.active)
					if mode.active {
						btn.Background(pal.ModalBg).Shadow(0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.14))
						if pal.Dark {
							btn.Background(WithAlpha(pal.Amber, 0.19))
						}
					} else {
						btn.Cursor(ui.CursorPointer).Focusable().OnClick(func() {
							recipe := mode.recipe
							if acc.DeployRecipe.IsVideoComfy() {
								m.lastVideoRecipe[acc.ID] = acc.DeployRecipe
							}
							if recipe == core.RecipeH3Video && m.lastVideoRecipe[acc.ID] == core.RecipeComfyUIGeneral {
								recipe = core.RecipeComfyUIGeneral
							}
							m.DraftAccountID = ""
							m.Svc.RequestSelectTaskPreset(acc.ID, recipe, acc.H3Variant)
						})
					}
					btn.Children(func() {
						col := pal.TextMuted
						if mode.active {
							col = pal.TextPrimary
						}
						ui.Text(c, mode.label).FontSize(14).FontWeight(600).TextColor(col)
					})
				}
			})
			ui.Spacer(c)
			if acc.DeployRecipe == core.RecipeLLMProxy || acc.DeployRecipe == core.RecipeH3Video && (acc.H3Variant == core.H3VariantCustom || acc.H3Variant == core.H3VariantFlashGGUF) {
				workstationButton(c, pal, "模型参数", false, func() { m.ShowTaskConfig = true })
			}
			anchor := workstationButton(c, pal, "更换方案 ▾", false, func() { m.ShowTaskPicker = !m.ShowTaskPicker })
			m.renderTaskPickerPopover(c, pal, anchor, acc, rt)
			return
		}
		tint := pal.Amber
		if rt.Phase.IsRunning() && rt.ServerHealthy {
			tint = pal.Emerald
		}
		if rt.DeployFailed || step.primary == homeDownloadAll || needsStatusCheck(rt) {
			tint = pal.Coral
		}
		DrawPrecisionLED(c, tint, 12)
		ui.Text(c, homeTaskName(acc, rt)).FontSize(15).FontWeight(600).TextColor(pal.TextPrimary).MaxWidth(310).MaxLines(1).Ellipsis("…")
		ui.Spacer(c)
		if rt.Phase.IsRunning() {
			for _, session := range rt.Sessions {
				if session.IsOrphan && rt.ActiveEndpoint != "" && session.Endpoint == rt.ActiveEndpoint {
					workstationButton(c, pal, "网页关机", false, func() {
						m.Svc.RequestWebStopGuide(acc.ID, session, formatSessionRateEstimate(acc, rt, session, len(rt.Sessions)))
					})
					return
				}
			}
			if !needsStatusCheck(rt) {
				ui.Text(c, "已运行 "+core.FormatStopwatch(rt.SessionUptimeSec)).FontSize(13).FontFeatures("tnum").TextColor(pal.TextMuted)
			}
			workstationButton(c, pal, "关机", false, func() { m.Svc.RequestConfirmStop(acc.ID) })
		}
	})
}

func (m *MainUI) workstationFacts(c *ui.Context, pal Palette, acc core.AccountProfile, rt core.AccountRuntimeState) {
	row := func(icon, label, value string, right func()) {
		ui.Row(c).FillWidth().Height(34).AlignItems(ui.Center).Gap(11).Children(func() {
			CardIcon(c, icon, 17, pal.TextMuted)
			ui.Text(c, label).FontSize(14).TextColor(pal.TextMuted).Width(78)
			ui.Text(c, value).FontSize(14).FontWeight(500).FontFeatures("tnum").TextColor(pal.TextPrimary).Grow(1).MaxLines(1).Ellipsis("…")
			if right != nil {
				right()
			}
		})
	}
	ui.Column(c).FillWidth().Gap(7).Children(func() {
		targets, rate := homeGPUPlan(acc)
		if rt.Phase.IsRunning() || rt.Phase.Kind == core.PhaseStopping {
			hw := rt.ShortGPUName()
			if hw == "Runtime" {
				hw = "正在读取"
			}
			if rt.VRAMTotalMB > 0 {
				hw += fmt.Sprintf(" · %.1f GB 显存", float64(rt.VRAMTotalMB)/1024)
			}
			row("gpu", "已分配显卡", hw, nil)
		} else if !needsStatusCheck(rt) {
			if rt.Phase.IsQueuing() && rt.Phase.TargetsSummary != "" {
				targets = rt.Phase.TargetsSummary
			}
			row("gpu", "目标显卡", targets, nil)
		}
		balance := "余额读取中…"
		if rt.LastUsageFetchAt != nil {
			balance = "余额 " + core.FormatCU(rt.CUBalance) + " CU"
		} else if rt.LastError != "" {
			balance = "余额待确认"
		}
		if needsStatusCheck(rt) || rt.Phase.Kind == core.PhaseStopping {
			rate = "扣点速率待确认"
			if rt.CURatePerHour > 0 {
				rate = fmt.Sprintf("上次记录 %.2f CU/h", rt.CURatePerHour)
			}
		} else if rt.Phase.IsRunning() {
			rate = "扣点速率待确认"
			if rt.CURatePerHour > 0 || rt.LastUsageFetchAt != nil && !rt.LastUsageFetchAt.Before(rt.SessionStartedAt) {
				rate = fmt.Sprintf("账号用量 %.2f CU/h", rt.CURatePerHour)
			} else if gpu := rt.ShortGPUName(); core.IsValidAccelerator(gpu) {
				rate = estimatedRateRange([]core.AcceleratorOption{core.AcceleratorOption(gpu)})
			}
		} else if rt.CURatePerHour > 0 {
			rate += fmt.Sprintf(" · 当前 %.2f CU/h", rt.CURatePerHour)
		}
		row("cu", "计算点数", rate+" · "+balance, func() {
			ui.Text(c, acc.DisplayName).FontSize(13).TextColor(pal.TextMuted).MaxWidth(124).MaxLines(1).Ellipsis("…")
		})
		if needsStatusCheck(rt) || rt.Phase.Kind == core.PhaseStopping {
			return
		}
		eff := core.SessionEffectiveProfile(acc, rt)
		if eff.EnableLLMModule || eff.DeployRecipe == core.RecipeLLMProxy {
			tools := "手动接入"
			if acc.AutoSyncCCSwitch {
				tools = "自动同步到 CC Switch"
			}
			if acc.AutoSyncOpenCode || acc.AutoSyncCodex {
				tools = "自动同步到所选工具"
			}
			if rt.CCSwitchSynced {
				tools = "已同步到 CC Switch"
			}
			row("task", "编程工具", tools, nil)
		} else if eff.DeployRecipe.IsVideoComfy() || rt.SessionIsVideoComfy {
			output := "计划保存到 Google Drive"
			remount := rt.Phase.IsRunning() && acc.UseGoogleDrive && rt.DriveMountedKnown && !rt.DriveActuallyMounted
			label := "成片位置"
			switch {
			case rt.Phase.IsRunning() && len(rt.SessionOutputs) > 0:
				label = "最新成片"
				latest := rt.SessionOutputs[0]
				location := "位置待确认"
				if latest.SavedToDrive {
					location = "Drive"
				} else if latestVideoOnTemp(rt) {
					location = "临时盘"
				}
				output = location + " · " + latest.Filename
			case rt.IsTempOutputActive(acc) || !acc.UseGoogleDrive:
				output = "临时盘 · 关机后清空"
			case rt.Phase.IsRunning() && rt.DriveActuallyMounted && strings.HasPrefix(rt.EffectiveOutputDir, "/content/drive/"):
				output = "Google Drive · " + strings.TrimPrefix(rt.EffectiveOutputDir, "/content/drive/MyDrive/")
			case rt.Phase.IsRunning():
				output = "Google Drive · 保存位置待确认"
			}
			row("canvas", label, output, func() {
				if remount {
					workstationButton(c, pal, "重连 Drive", false, func() { go m.Svc.RemountDriveNow(acc.ID) })
				} else if acc.UseGoogleDrive {
					workstationButton(c, pal, "打开 Drive", false, func() { m.Svc.OpenDriveOutputs(acc.ID) })
				}
			})
		}
		auto := "未开启，请手动关机"
		if acc.AutoShutdownEnabled {
			timeout := rt.EffectiveSessionIdleTimeout(acc)
			auto = fmt.Sprintf("空闲 %d 分钟后关机", timeout)
			if rt.Phase.IsRunning() {
				if rt.WatchdogDeferredForTempOutputs {
					auto = "已延后关机，仍在计费"
				} else if m.Svc.WatchdogStatusFor(acc).Kind == core.WatchdogPausedNoSignal {
					auto = "暂时无法判断是否空闲，计时已暂停"
				} else if rt.ActivitySignal.Kind == core.SignalIdle {
					auto += " · 剩余 " + countdown(rt.RemainingIdleSeconds(timeout))
				}
			}
		}
		row("idle", "自动关机", auto, func() {
			if rt.Phase.IsRunning() && acc.AutoShutdownEnabled && (rt.ActivitySignal.Kind == core.SignalIdle && rt.IdleSeconds > 0 || rt.WatchdogDeferredForTempOutputs) {
				workstationButton(c, pal, "重新计时", false, func() { m.Svc.ResetIdleTimer(acc.ID) })
			}
		})
	})
}

func workstationButton(c *ui.Context, pal Palette, label string, primary bool, onClick func()) ui.Element {
	el := ui.Row(c).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Role(ui.RoleButton).Label(label)
	if onClick != nil {
		el.Cursor(ui.CursorPointer).Focusable().OnClick(onClick)
	}
	size := float32(13)
	col, bg := pal.TextPrimary, pal.SubtleBg
	if primary {
		size = 16
		col, bg = pal.PrimaryBtnFg, pal.PrimaryBtnTop
		el.Width(184).Height(50).Radius(13).Shadow(0, 5, 15, -5, WithAlpha(pal.Amber, 0.40))
	} else {
		el.Height(32).Radius(9).Padding(0, 12)
	}
	if onClick == nil {
		col, bg = pal.TextMuted, pal.DisabledBg
	} else if el.Hovered() {
		bg = bg.Mix(pal.TextPrimary, 0.09)
	}
	return el.Background(bg).Children(func() {
		ui.Text(c, label).FontSize(size).FontWeight(600).TextColor(col).MaxLines(1)
	})
}

func (m *MainUI) homeButton(c *ui.Context, pal Palette, acc core.AccountProfile, rt core.AccountRuntimeState, a homeAction, primary bool) {
	label := string(a)
	click := func() { m.runHomeAction(acc, rt, a) }
	if (a == homeCanvas || a == homeReturn || a == homeStarter || a == homeResume) && rt.ComfyOpening {
		label, click = "连接中…", nil
	}
	if (a == homeDownload || a == homeDownloadAll) && rt.DownloadingOutput {
		label, click = "下载中…", nil
	}
	workstationButton(c, pal, label, primary, click)
}

func (m *MainUI) runHomeAction(acc core.AccountProfile, rt core.AccountRuntimeState, a homeAction) {
	switch a {
	case homeStartVideo, homeStartModel, homeStartCompute, homeDeploy, homeRedeploy, homeRetry:
		m.Svc.DeployNow(acc.ID)
	case homeCancel:
		m.Svc.CancelQueue(acc.ID)
	case homePersist:
		hours := m.setPersistentQueueMode(acc, true)
		m.Svc.ShowToast(fmt.Sprintf("已开启持续守候，最长 %d 小时", hours))
	case homeLog:
		m.openDeployLogOverlay(acc.ID)
	case homeRefresh:
		go m.Svc.RefreshAccount(acc.ID, true, false)
	case homeReconcile:
		go m.Svc.ReconcilePendingProvision(acc.ID)
	case homeReauth:
		m.ShowAddAccPanel = true
		m.Svc.SetSection(app.SectionAccounts)
	case homeCooldown:
		m.Svc.ClearCooldown(acc.ID)
	case homeColab:
		m.Svc.OpenColabWebForAccount(acc.ID)
	case homeDismissStop:
		m.Svc.ClearUnexpectedStopNotice(acc.ID)
	case homeLight:
		m.selectH3Preset(acc, core.H3VariantFlashGGUF)
	case homeProxy:
		m.ShowAdvancedSettings = true
		m.Svc.SetSection(app.SectionSettings)
	case homeCanvas, homeReturn:
		go m.Svc.OpenComfyUI(acc.ID)
	case homeResume, homeStarter:
		go m.Svc.OpenH3Workflow(acc.ID, rt.ActiveEndpoint, rt.H3Workflow.ID)
	case homePreview:
		go m.Svc.PreviewLatestSessionVideo(acc.ID)
	case homeDownload:
		go m.Svc.DownloadLatestSessionVideo(acc.ID)
	case homeDownloadAll:
		go m.Svc.DownloadAllTempVideos(acc.ID)
	case homeActivate:
		go m.Svc.ActivateCCSwitchNow(acc.ID)
	case homeClaude:
		m.Svc.LaunchClaudeTerminal(acc.ID)
	case homeSync:
		go m.Svc.SyncAllEnabledClients(acc.ID, false)
	case homeIntegrations:
		m.ShowTaskConfig = true
	case homeWebUI:
		go m.Svc.OpenWorkloadWebUI(acc.ID)
	case homeInstall:
		m.Svc.ReopenOnboarding()
	}
}
