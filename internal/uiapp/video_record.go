package uiapp

import (
	"fmt"
	"path"
	"strings"

	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/egoist/mygo/ui"
)

func recessedRow(c *ui.Context, pal Palette, padV, padH, gap float32, fn func()) {
	ui.Row(c).FillWidth().Padding(padV, padH).Radius(12).
		Background(pal.RecessedBg).
		Border(1, pal.RecessedBorder).
		InsetShadow(0, 1, 2, 0, pal.RecessedInnerShadow).
		AlignItems(ui.Center).Gap(gap).Children(fn)
}

func videoSummary(v *core.VideoResult) string {
	drive := 0
	for _, item := range v.Outputs {
		if item.SavedToDrive {
			drive++
		}
	}
	var parts []string
	if drive > 0 {
		parts = append(parts, fmt.Sprintf("Drive 中找到 %d 条", drive))
	}
	if len(v.Downloads) > 0 {
		parts = append(parts, fmt.Sprintf("已下载 %d 份", len(v.Downloads)))
	}
	if v.TempCount > 0 {
		parts = append(parts, fmt.Sprintf("临时盘曾有 %d 条", v.TempCount))
	}
	if v.Partial {
		parts = append(parts, "清单不完整")
	} else if v.ObservedCount > drive && v.TempCount <= 0 {
		parts = append(parts, fmt.Sprintf("%d 条未在 Drive 核实", v.ObservedCount-drive))
	}
	if len(parts) == 0 {
		return "未记录到成片"
	}
	return strings.Join(parts, " · ")
}

func videoStopLabel(v *core.VideoResult, pal Palette) (string, ui.Color) {
	if v.StopVerified {
		return "已确认关机", pal.Emerald
	}
	return "停机未核实", pal.Amber
}

func (m *MainUI) lastVideoRow(c *ui.Context, pal Palette, accountID string) {
	rec, ok := m.Svc.LatestVideoResult(accountID)
	if !ok {
		return
	}
	label, color := videoStopLabel(rec.VideoResult, pal)
	recessedRow(c, pal, 10, 14, 12, func() {
		ui.Text(c, "上次创作").FontSize(13).TextColor(pal.TextMuted)
		ui.Text(c, label).FontSize(13).FontWeight(600).TextColor(color)
		ui.Text(c, videoSummary(rec.VideoResult)).FontSize(13).TextColor(pal.TextPrimary).Grow(1).MaxLines(1).Ellipsis("…")
		SmallActionButton(c, pal, "查看成片", nil, false, func() { m.videoRecord = &rec })
	})
}

func (m *MainUI) renderVideoRecord(c *ui.Context, pal Palette, rec core.HistoryRecord) {
	v := rec.VideoResult
	label, color := videoStopLabel(v, pal)
	inspectorOverlay(c, pal, color, "成片记录", 620, 536, 445, func() { m.videoRecord = nil }, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Text(c, rec.AccountName+" · "+rec.StartedAt.Local().Format("2006-01-02 15:04")).FontSize(14).TextColor(pal.TextPrimary).Grow(1).MaxLines(1).Ellipsis("…")
			ui.Text(c, label).FontSize(13).FontWeight(600).TextColor(color)
			if !v.StopVerified {
				SmallActionButton(c, pal, "去 Colab 检查", &pal.Amber, false, func() { go m.Svc.OpenColabWebHome(rec.AccountID) })
			}
		})
		if rec.DurationSec > 0 {
			usage := "运行 " + core.FormatDuration(rec.DurationSec)
			if rec.BillingBasis == core.BillingMeasured || rec.BillingBasis == core.BillingEstimated {
				usage += " · " + rec.BillingBasis.DisplayName() + " " + core.FormatCU(rec.ConsumedCU) + " CU"
			}
			ui.Text(c, usage).FontSize(13).TextColor(pal.TextMuted)
		}
		ui.Text(c, videoSummary(v)).FontSize(14).TextColor(pal.TextPrimary)
		if v.TempCount > 0 {
			ui.Text(c, "临时盘会在关机时清空。请核对本机下载和 Drive 中的文件。").FontSize(13).TextColor(pal.Amber)
		}
		if len(v.Downloads) > 0 {
			ui.Text(c, "本机下载").FontSize(13).FontWeight(600).TextColor(pal.TextMuted)
		}
		for _, name := range v.Downloads {
			recessedRow(c, pal, 8, 10, 8, func() {
				ui.Text(c, name).FontSize(13).TextColor(pal.TextPrimary).Grow(1).MaxLines(1).Ellipsis("…")
				SmallActionButton(c, pal, "在本机显示", nil, false, func() {
					single := rec
					single.VideoResult = &core.VideoResult{Downloads: []string{name}}
					go m.Svc.RevealVideoDownload(single)
				})
			})
		}
		if len(v.Outputs) > 0 {
			ui.Text(c, "生成记录").FontSize(13).FontWeight(600).TextColor(pal.TextMuted)
		}
		for _, file := range v.Outputs {
			recessedRow(c, pal, 8, 10, 8, func() {
				ui.Text(c, path.Join(file.Subfolder, file.Filename)).FontSize(13).TextColor(pal.TextPrimary).Grow(1).MaxLines(1).Ellipsis("…")
				if file.SavedToDrive {
					SmallActionButton(c, pal, "在 Drive 查找", nil, false, func() {
						single := rec
						single.VideoResult = &core.VideoResult{Outputs: []core.SessionVideoOutput{file}}
						m.Svc.OpenVideoResultDrive(single)
					})
				} else if file.Type == "/content/output" || file.Type == "/content/ComfyUI/output" {
					where := "临时盘"
					if file.Type == "/content/ComfyUI/output" {
						where = "ComfyUI 临时盘"
					}
					ui.Text(c, where).FontSize(12).TextColor(pal.Amber)
				} else {
					ui.Text(c, "未在 Drive 核实").FontSize(12).TextColor(pal.Amber)
				}
			})
		}
	})
}
