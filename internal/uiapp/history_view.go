package uiapp

import (
	"fmt"
	"math"
	"path/filepath"

	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/egoist/mygo/ui"
)

func formatHistoryShortDur(seconds int) string {
	if seconds <= 0 {
		return "0m"
	}
	if seconds < 60 {
		return fmt.Sprintf("%ds", seconds)
	}
	return core.FormatDuration(seconds)
}

func historyKPICard(c *ui.Context, pal Palette, dot ui.Color, title string, valueFn func(), foot string) {
	BentoCard(c, pal, 128, func() {
		TileHeader(c, pal, dot, title, "", nil)
		valueFn()
		ui.Spacer(c)
		ui.Text(c, foot).FontSize(12).FontFeatures("tnum").TextColor(pal.TextMuted).MaxLines(1).Ellipsis("…")
	})
}

func historyStatusBadge(pal Palette, rec core.HistoryRecord) (string, *ui.Color) {
	if rec.Kind == core.HistoryKindSession {
		if rec.VideoResult != nil && !rec.VideoResult.StopVerified {
			return "停机未核实", &pal.Amber
		}
		label := rec.ShutdownReason.DisplayName()
		if label == "" {
			label = "已结束"
		}
		switch rec.ShutdownReason {
		case core.ShutdownAutoIdle, core.ShutdownBatchStop:
			return label, &pal.Emerald
		case core.ShutdownCapReached:
			return label, &pal.Amber
		case core.ShutdownExternalOrLost:
			return label, &pal.Coral
		default:
			return label, nil
		}
	}
	label := rec.AllocOutcome.DisplayName()
	if label == "" {
		label = "已记录"
	}
	switch rec.AllocOutcome {
	case core.AllocTagSuccess:
		return label, &pal.Emerald
	case core.AllocTagShortage:
		return label, &pal.Amber
	case core.AllocTagRateLimited, core.AllocTagError:
		return label, &pal.Coral
	default:
		return label, nil
	}
}

func (m *MainUI) renderHistoryPage(c *ui.Context, pal Palette) {
	days := m.HistoryDaysFilter
	if days != 0 && days != 7 && days != 30 {
		days = 7
	}
	limit := m.HistoryPageLimit
	if limit <= 0 {
		limit = 60
	}

	// 顶部 1×4 Bento KPI 汇总卡随时间/账号筛选实时联动，切类型分段时仍保留完整四维总览。
	kpiFilter := core.HistoryFilter{
		AccountID: m.HistoryAccountID,
		Days:      days,
	}
	_, sum := m.Svc.HistorySnapshot(kpiFilter)

	listFilter := core.HistoryFilter{
		Kind:      m.HistoryKindFilter,
		AccountID: m.HistoryAccountID,
		Days:      days,
	}
	records, _ := m.Svc.HistorySnapshot(listFilter)

	// 1. 顶部 1×4 Bento KPI 汇总卡
	cuFoot := "尚无计费记录"
	if sum.MeasuredSessions > 0 || sum.EstimatedSessions > 0 {
		cuFoot = fmt.Sprintf("实测 %d 次 · 估算 %d 次", sum.MeasuredSessions, sum.EstimatedSessions)
	}
	durFoot := "尚无开机记录"
	if sum.SessionCount > 0 {
		durFoot = fmt.Sprintf("%d 次会话", sum.SessionCount)
		if sum.TopHardware != "" {
			durFoot += " · 主力 " + sum.TopHardware
		}
	}
	rateText, rateFoot := "—", "尚无抢卡记录"
	if sum.AllocAttempts > 0 {
		pct := int(math.Round(float64(sum.AllocSuccesses) * 100.0 / float64(sum.AllocAttempts)))
		rateText = fmt.Sprintf("%d%%", pct)
		rateFoot = fmt.Sprintf("%d/%d 次 · 均耗时 %s", sum.AllocSuccesses, sum.AllocAttempts, formatHistoryShortDur(sum.AvgAllocDurationSec))
	}
	wdFoot := "闲置自动关机守护"
	if sum.LastWatchdogDetail != "" {
		wdFoot = sum.LastWatchdogDetail
	}
	kpiBigText := func(txt string, col ui.Color) func() {
		return func() {
			ui.Text(c, txt).FontSize(26).Bold().FontFeatures("tnum").TextColor(col).MaxLines(1)
		}
	}
	ui.Grid(c).FillWidth().ColumnTracks(ui.Fr(1), ui.Fr(1), ui.Fr(1), ui.Fr(1)).Gap(14).Children(func() {
		historyKPICard(c, pal, pal.Amber, "累计消耗 CU", func() {
			ui.Row(c).AlignItems(ui.End).Gap(5).Children(func() {
				ui.Text(c, core.FormatCU(sum.TotalConsumedCU)).FontSize(26).Bold().FontFeatures("tnum").TextColor(pal.TextPrimary).MaxLines(1)
				ui.Text(c, "CU").FontSize(13).FontWeight(500).TextColor(pal.TextMuted).Padding(0, 0, 3, 0)
			})
		}, cuFoot)
		historyKPICard(c, pal, pal.Sky, "累计开机时长", kpiBigText(core.FormatDuration(sum.TotalDurationSec), pal.TextPrimary), durFoot)
		historyKPICard(c, pal, pal.Violet, "抢卡成功率", kpiBigText(rateText, pal.TextPrimary), rateFoot)
		// 卡 4：看门狗止损（纯事实口径，严禁猜测精确省点）
		historyKPICard(c, pal, pal.Emerald, "看门狗止损", kpiBigText(fmt.Sprintf("拦截 %d 次", sum.WatchdogStops), pal.Emerald), wdFoot)
	})

	// 2. 筛选工具条 + 统一时间线明细表（严禁嵌套 ui.Table / ui.Scroll）
	accounts := m.Svc.AccountsSnapshot()
	const (
		colDur    float32 = 108
		colMetric float32 = 126
		colStatus float32 = 122
	)

	PrecisionCard(c, pal, 16, 18, func() {
		// 筛选与导出工具条
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			// 左：类型三态分段
			segmentedBar(c, pal, true, func() {
				for _, opt := range []struct {
					kind  core.HistoryEntryKind
					label string
				}{
					{"", "全部"},
					{core.HistoryKindSession, "算力账单"},
					{core.HistoryKindAllocation, "抢卡记录"},
				} {
					ChipToggle(c, pal, opt.label, m.HistoryKindFilter == opt.kind, false, func() {
						m.HistoryKindFilter = opt.kind
						m.HistoryPageLimit = 60
					})
				}
			})

			// 中：时间三态分段
			segmentedBar(c, pal, true, func() {
				for _, opt := range []struct {
					days  int
					label string
				}{
					{7, "近 7 天"},
					{30, "近 30 天"},
					{0, "全部"},
				} {
					ChipToggle(c, pal, opt.label, days == opt.days, false, func() {
						m.HistoryDaysFilter = opt.days
						m.HistoryPageLimit = 60
					})
				}
			})

			// 多账号（>=2）时增加轻量账号切换按钮
			if len(accounts) >= 2 {
				accLabel := "全部账号"
				var accTint *ui.Color
				if m.HistoryAccountID != "" {
					found := false
					for _, a := range accounts {
						if a.ID == m.HistoryAccountID {
							accLabel = a.DisplayName
							t := AccountTagColor(pal, a.ColorTag)
							accTint = &t
							found = true
							break
						}
					}
					if !found {
						m.HistoryAccountID = ""
					}
				}
				SmallActionButton(c, pal, accLabel, accTint, false, func() {
					if m.HistoryAccountID == "" {
						m.HistoryAccountID = accounts[0].ID
					} else {
						nextID := ""
						for i, a := range accounts {
							if a.ID == m.HistoryAccountID && i+1 < len(accounts) {
								nextID = accounts[i+1].ID
								break
							}
						}
						m.HistoryAccountID = nextID
					}
					m.HistoryPageLimit = 60
				})
			}

			ui.Spacer(c)

			// 右：导出 CSV
			SmallActionButton(c, pal, "导出 CSV", nil, false, func() {
				f := listFilter
				go func() {
					outPath, err := m.Svc.ExportHistoryCSV(f)
					if err != nil {
						m.Svc.ShowProblemWithDetail("记录未能导出", "原有记录仍在。请检查下载目录的可用空间和写入权限，再点「导出 CSV」。", err.Error())
						return
					}
					if outPath != "" {
						m.Svc.ShowToast("已导出 CSV：" + filepath.Base(outPath))
					} else {
						m.Svc.ShowToast("已导出历史记录 CSV")
					}
				}()
			})
		})

		ui.Box(c).FillWidth().Height(1).Background(pal.Divider)

		if len(records) == 0 {
			ui.Column(c).FillWidth().Padding(42, 16).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, "暂无记录").FontSize(15).FontWeight(600).TextColor(pal.TextPrimary)
				ui.Text(c, "完成一次抢卡或关机后会自动在这里记账").FontSize(12.5).TextColor(pal.TextMuted)
			})
			return
		}

		// 表头行
		ui.Row(c).FillWidth().Gap(10).Padding(0, 6).AlignItems(ui.Center).Children(func() {
			ui.Textf(c, "时间线明细 (%d)", len(records)).FontSize(12).FontWeight(500).TextColor(pal.TextMuted).Grow(1).MinWidth(240).MaxLines(1)
			ui.Text(c, "时长 / 轮次").FontSize(12).FontWeight(500).TextColor(pal.TextMuted).Width(colDur).MaxLines(1)
			ui.Text(c, "消耗 / 硬件").FontSize(12).FontWeight(500).TextColor(pal.TextMuted).Width(colMetric).TextAlign(ui.End).MaxLines(1)
			ui.Text(c, "结果与原因").FontSize(12).FontWeight(500).TextColor(pal.TextMuted).Width(colStatus).TextAlign(ui.End).MaxLines(1)
		})

		ui.Box(c).FillWidth().Height(1).Background(pal.RowDivider)

		shown := records
		if len(shown) > limit {
			shown = shown[:limit]
		}

		for idx, rec := range shown {
			if idx > 0 {
				ui.Box(c).FillWidth().Height(1).Background(pal.RowDivider)
			}
			m.renderHistoryRow(c, pal, rec, colDur, colMetric, colStatus)
		}

		if len(records) > limit {
			rem := len(records) - limit
			ui.Row(c).FillWidth().Padding(8, 0, 2, 0).Justify(ui.Center).Children(func() {
				SmallActionButton(c, pal, fmt.Sprintf("显示更多（还有 %d 条）", rem), nil, false, func() {
					m.HistoryPageLimit = limit + 60
				})
			})
		}
	}).Gap(10)
}

func (m *MainUI) renderHistoryRow(c *ui.Context, pal Palette, rec core.HistoryRecord, colDur, colMetric, colStatus float32) {
	dotCol := AccountTagColor(pal, rec.AccountColor)
	accName := rec.AccountName
	if accName == "" {
		accName = "默认账号"
	}

	ui.Row(c).FillWidth().Gap(10).Padding(8, 6).AlignItems(ui.Center).Children(func() {
		// 左侧主信息列
		kindLabel, kindTint := "抢卡", &pal.Violet
		headline := rec.TargetsSummary
		timePart := rec.StartedAt.Local().Format("01-02 15:04")
		showLite := false
		if rec.Kind == core.HistoryKindSession {
			kindLabel, kindTint = "账单", &pal.Sky
			hw := core.NormalizeHardwareKey(rec.Hardware)
			if hw == "" {
				hw = "云端 GPU"
			}
			task := rec.RecipeLabel
			if task == "" {
				task = rec.SessionName
			}
			headline = hw
			if task != "" {
				headline = fmt.Sprintf("%s · %s", hw, task)
			}
			showLite = rec.ModelDowngraded
			if rec.EndedAt != nil && !rec.EndedAt.IsZero() {
				timePart = fmt.Sprintf("%s → %s", timePart, rec.EndedAt.Local().Format("15:04"))
			}
		} else {
			if headline == "" {
				headline = core.NormalizeHardwareKey(rec.Hardware)
			}
			if headline == "" {
				headline = "自动抢卡队列"
			}
		}
		sub := timePart
		if rec.Detail != "" {
			sub = fmt.Sprintf("%s · %s", timePart, rec.Detail)
		}
		ui.Row(c).Grow(1).MinWidth(240).Gap(10).AlignItems(ui.Center).Children(func() {
			DrawPrecisionLED(c, dotCol, 11)
			ui.Column(c).Grow(1).Gap(3).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					Badge(c, pal, kindLabel, kindTint)
					ui.Text(c, accName).FontSize(13).FontWeight(600).TextColor(pal.TextPrimary).MaxLines(1)
					ui.Text(c, headline).FontSize(13).FontWeight(500).TextColor(pal.TextPrimary).MaxLines(1).Ellipsis("…")
					if rec.FallbackUsed {
						Badge(c, pal, "保底", &pal.Amber)
					}
					if showLite {
						Badge(c, pal, "已切轻量", &pal.Sky)
					}
				})
				ui.Text(c, sub).FontSize(11.5).FontFeatures("tnum").TextColor(pal.TextMuted).MaxLines(1).Ellipsis("…")
			})
		})

		if rec.VideoResult != nil && !rec.InFlight {
			SmallActionButton(c, pal, "查看成片", nil, false, func() { m.videoRecord = &rec })
		}

		// 中列：运行时长 或 抢卡轮次耗时
		if rec.Kind == core.HistoryKindSession {
			ui.Text(c, core.FormatDuration(rec.DurationSec)).FontSize(12.5).FontWeight(500).FontFeatures("tnum").TextColor(pal.TextPrimary).Width(colDur).MaxLines(1)
		} else {
			rounds := max(1, rec.Rounds)
			ui.Textf(c, "第 %d 轮 · %s", rounds, formatHistoryShortDur(rec.DurationSec)).FontSize(12.5).FontWeight(500).FontFeatures("tnum").TextColor(pal.TextPrimary).Width(colDur).MaxLines(1)
		}

		// 右列：消耗 CU + 口径小标签，或 抢到的硬件
		ui.Row(c).Width(colMetric).Justify(ui.End).AlignItems(ui.Center).Gap(5).Children(func() {
			if rec.Kind == core.HistoryKindSession {
				ui.Textf(c, "%s CU", core.FormatCU(rec.ConsumedCU)).FontSize(12.5).FontWeight(600).FontFeatures("tnum").TextColor(pal.TextPrimary).MaxLines(1)
				if basisLbl := rec.BillingBasis.DisplayName(); basisLbl != "" {
					var bTint *ui.Color
					if rec.BillingBasis == core.BillingMeasured {
						bTint = &pal.Emerald
					}
					Badge(c, pal, basisLbl, bTint)
				}
			} else {
				hw := core.NormalizeHardwareKey(rec.Hardware)
				if hw == "" {
					ui.Text(c, "—").FontSize(12.5).TextColor(pal.TextFaint).MaxLines(1)
				} else {
					ui.Text(c, hw).FontSize(12.5).FontWeight(600).TextColor(pal.TextPrimary).MaxLines(1)
				}
			}
		})

		// 最右：语义徽章
		ui.Row(c).Width(colStatus).Justify(ui.End).AlignItems(ui.Center).Children(func() {
			label, tint := historyStatusBadge(pal, rec)
			Badge(c, pal, label, tint)
		})
	})
}
