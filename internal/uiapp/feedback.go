package uiapp

import (
	"fmt"
	"strings"

	"github.com/LJMStark/Colab-Tools/internal/app"
	"github.com/egoist/mygo/ui"
)

func (m *MainUI) ResolveProblem(p app.Problem) {
	if !m.Svc.DismissProblem(p.ID) {
		return
	}
	for _, acc := range m.Svc.AccountsSnapshot() {
		if acc.ID != p.AccountID {
			continue
		}
		if selected, ok := m.Svc.SelectedAccount(); !ok || selected.ID != acc.ID {
			m.Svc.SelectAccount(acc.ID)
		}
		m.Svc.SetSection(app.SectionHome)
		m.videoRecord = nil
		m.showHomeDetails, m.ShowDeployLog = false, false
		m.ShowTaskConfig = p.Action == app.EditModel
		m.ShowHomeOptions = p.Action == app.AdjustGPU
		m.ShowTaskPicker = p.Action == app.ChangePlan
		return
	}
}

type feedbackView struct {
	detailID uint64
}

func (f *feedbackView) render(c *ui.Context, pal Palette, svc *app.Service, vs app.ViewStateSnapshot, compact bool, resolve func(app.Problem)) {
	if vs.ProblemCount == 0 {
		if vs.ToastMessage != "" {
			ui.Overlay(c, func() {
				ui.Column(c).Absolute().Left(20).Right(20).Bottom(20).PassThrough().AlignItems(ui.Center).Children(func() {
					ui.Row(c).MaxWidth(640).Padding(11, 18).Radius(14).PassThrough().
						Background(pal.ModalBg).Border(1, pal.SubtleBorder).
						Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.20)).Children(func() {
						ui.Text(c, vs.ToastMessage).FontSize(14).FontWeight(500).TextColor(pal.TextPrimary)
					})
				})
			})
		}
		return
	}
	p := vs.Problem
	width, pad := float32(520), float32(26)
	if compact {
		width, pad = 368, 20
	}
	modalBackdrop(c, 0.44, nil, func() {
		ModalCard(c, pal, 20, pad, func() {
			ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
				CardIcon(c, "warning", 26, pal.Coral)
				ui.Text(c, p.Title).Grow(1).FontSize(20).FontWeight(600).TextColor(pal.TextPrimary)
			})
			ui.Scroll(c.Key(fmt.Sprint(p.ID))).FillWidth().MaxHeight(308).Shrink(1).Children(func() {
				ui.Column(c).FillWidth().Gap(8).Padding(0, 6, 0, 0).Children(func() {
					for _, line := range strings.Split(p.Message, "\n") {
						if line != "" {
							ui.Text(c, line).FillWidth().FontSize(16).TextColor(pal.TextPrimary)
						}
					}
					if p.RawDetail != "" {
						label := "查看诊断详情"
						if f.detailID == p.ID {
							label = "收起诊断详情"
						}
						ui.Row(c).FillWidth().Padding(4, 0).Children(func() {
							workstationButton(c, pal, label, false, func() {
								if f.detailID == p.ID {
									f.detailID = 0
								} else {
									f.detailID = p.ID
								}
							})
						})
						if f.detailID == p.ID {
							ui.Text(c, p.RawDetail).FillWidth().FontSize(14).TextColor(pal.TextPrimary)
						}
					}
				})
			})
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Padding(6, 0, 0, 0).Children(func() {
				if vs.ProblemCount > 1 {
					ui.Textf(c, "还有 %d 条", vs.ProblemCount-1).FontSize(13).TextColor(pal.TextMuted)
				}
				ui.Spacer(c)
				dismiss := func() { svc.DismissProblem(p.ID) }
				if p.Action == "" {
					feedbackButton(c, pal, "知道了", true, dismiss)
				} else {
					feedbackButton(c, pal, "关闭", false, dismiss)
					feedbackButton(c, pal, string(p.Action), true, func() { resolve(p) })
				}
			})
		}).Width(width).Gap(18).Background(WithAlpha(pal.ModalBg, 1)).Modal()
	})
}

func feedbackButton(c *ui.Context, pal Palette, label string, primary bool, click func()) {
	bg, fg := pal.SubtleBg, pal.TextPrimary
	if primary {
		bg, fg = pal.PrimaryBtnTop, pal.PrimaryBtnFg
	}
	button := ui.Row(c).Role(ui.RoleButton).Label(label).Cursor(ui.CursorPointer).
		Focusable().OnClick(click).AlignItems(ui.Center).Height(40).Padding(0, 20).Radius(10)
	if button.Hovered() {
		bg = bg.Mix(pal.TextPrimary, 0.09)
	}
	button.Background(bg).Children(func() {
		ui.Text(c, label).FontSize(15).FontWeight(600).TextColor(fg)
	})
}
