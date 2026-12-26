package uiapp

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/LJMStark/Colab-Tools/internal/app"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/doctor"
	"github.com/egoist/mygo/ui"
)

func (m *MainUI) renderOnboarding(c *ui.Context, pal Palette) {
	vs := m.Svc.ViewState()
	accounts := m.Svc.AccountsSnapshot()
	method := vs.EnvReport.RecommendedMethod
	ready := vs.CLIInstalled && !vs.IsCheckingEnv && !vs.IsInstallingCLI
	manual := method.ManualOnly() || method == doctor.MethodWSLRetry
	width, top := float32(520), float32(144)
	if ready || manual || m.ShowInstallDetails {
		width, top = 760, 48
	}
	scrollUnlessPreview(c, m.PreviewMode, func() {
		ui.Column(c).FillWidth().AlignItems(ui.Center).Padding(top, 28, 32, 28).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(width).Gap(18).AlignItems(ui.Center).Children(func() {
				if appIconBitmap != nil {
					ui.Image(c, appIconBitmap).Width(64).Height(64).Radius(15).Clip()
				}
				ui.Text(c, "欢迎使用 Colab Tools").FontSize(24).Bold().TextColor(pal.TextPrimary)
				if ready {
					m.onboardingAccounts(c, pal, accounts, vs.IsImportingDefault)
				} else {
					m.onboardingInstall(c, pal, vs, len(accounts) > 0)
				}
				if !vs.IsInstallingCLI && (!ready || len(accounts) == 0) {
					SilentLinkBtn(c, pal, "稍后设置，先看主页", nil, false, m.Svc.CompleteOnboarding)
				}
			})
		})
	})
}

func (m *MainUI) onboardingInstall(c *ui.Context, pal Palette, vs app.ViewStateSnapshot, hasAccount bool) {
	env := vs.EnvReport
	method := env.RecommendedMethod
	recheck := func() { go m.Svc.RefreshEnvironmentCheck() }
	PrecisionCard(c, pal, 18, 24, func() {
		switch {
		case vs.IsInstallingCLI:
			if vs.IsCancellingCLIInstall {
				ui.Text(c, "正在取消安装…").FontSize(14).TextColor(pal.TextPrimary)
			} else {
				ui.Text(c, "正在安装 Google Colab 工具…").FontSize(14).TextColor(pal.TextPrimary)
				SmallActionButton(c, pal, "取消安装", &pal.Coral, false, m.Svc.CancelCLIInstall)
			}
		case vs.IsCheckingEnv:
			ui.Text(c, "正在检查这台电脑上的 Google Colab 工具…").FontSize(14).TextColor(pal.TextPrimary)
			return
		case method.ManualOnly() || method == doctor.MethodWSLRetry:
			if env.WSLFailureReason != "" {
				ui.Text(c, env.WSLFailureReason).FontSize(15).FontWeight(600).TextColor(pal.TextPrimary)
			}
			if method.ManualOnly() {
				ui.Text(c, method.DisplayTitle()).FontSize(13).TextColor(pal.TextPrimary)
				ui.Text(c, method.ManualShellCommand()).FontSize(12.5).Font("monospace").TextColor(pal.TextMuted)
				ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
					PillButton(c, pal, method.ShortButtonTitle(), true, false, func() {
						m.Svc.CopyToClipboard(method.ManualShellCommand(), "WSL 安装命令")
					})
					SmallActionButton(c, pal, "重新体检", nil, false, recheck)
				})
			} else {
				PillButton(c, pal, "重新体检", true, false, recheck)
			}
			if env.DiagnosticDetail != "" {
				ui.Text(c, "诊断详情").FontSize(12.5).FontWeight(600).TextColor(pal.TextMuted)
				ui.Text(c, env.DiagnosticDetail).FontSize(12).TextColor(pal.TextMuted)
			}
			return
		case env.CheckedAt.IsZero() || method == "":
			ui.Text(c, "未能确认本机是否已安装 Google Colab 工具。").FontSize(14).TextColor(pal.TextPrimary)
			PillButton(c, pal, "重新体检", true, false, recheck)
			if env.DiagnosticDetail == "" && env.ColabBrokenReason == "" && vs.CLIInstallError == "" {
				return
			}
		default:
			title := "先安装 Google 官方工具，再绑定 Google 账号。"
			if hasAccount {
				title = "安装 Google 官方工具后，继续使用已绑定的账号。"
			}
			ui.Text(c, title).FontSize(15).FontWeight(600).TextColor(pal.TextPrimary)
			ui.Text(c, "安装和授权都不会消耗 Colab 点数。").FontSize(13).TextColor(pal.TextMuted)
			label := "安装 Google Colab 工具"
			switch {
			case strings.HasPrefix(vs.CLIInstallError, "已取消"):
				ui.Text(c, "安装已取消。").FontSize(13).TextColor(pal.TextMuted)
			case vs.CLIInstallError != "":
				ui.Text(c, "安装未完成。请重试，或展开安装详情查看原因。").FontSize(13).TextColor(pal.Coral)
				label = "重新安装"
			case env.ColabBrokenReason != "":
				ui.Text(c, "原来的工具无法运行，请重新安装。").FontSize(13).TextColor(pal.Coral)
				label = "重新安装"
			}
			consent := method.RequiresRemoteScriptConsent()
			if consent {
				ui.Checkbox(c, &m.AgreedRemoteScript, "我同意运行 Astral 官方脚本（astral.sh/uv/install.sh）安装 uv")
			}
			PillButton(c, pal, label, true, consent && !m.AgreedRemoteScript, m.Svc.InstallColabCLIAutomatically)
		}

		toggle := "安装详情 ▾"
		if m.ShowInstallDetails {
			toggle = "收起详情 ▴"
		}
		SilentLinkBtn(c, pal, toggle, nil, false, func() { m.ShowInstallDetails = !m.ShowInstallDetails })
		if m.ShowInstallDetails {
			ui.Column(c).FillWidth().Gap(10).Children(func() {
				ui.Box(c).FillWidth().Height(1).Background(pal.Divider)
				if method != "" && !env.CheckedAt.IsZero() {
					ui.Text(c, method.DisplayTitle()).FontSize(13.5).FontWeight(600).TextColor(pal.TextPrimary)
					ui.Text(c, env.PackageManagerSummary()).FontSize(12.5).TextColor(pal.TextMuted)
					subtlePanel(c, pal, 12, 12, 9, func() {
						ui.Text(c, method.ManualShellCommand()).FontSize(12.5).Font("monospace").TextColor(pal.TextPrimary)
					})
					if !vs.IsInstallingCLI {
						if runtime.GOOS == "windows" {
							ui.Text(c, "手动安装时，请在 Ubuntu 24.04 终端中执行上面的命令。").FontSize(12).TextColor(pal.TextMuted)
						}
						ui.Row(c).Gap(10).Children(func() {
							SmallActionButton(c, pal, "复制命令", nil, false, func() {
								m.Svc.CopyToClipboard(method.ManualShellCommand(), "安装命令")
							})
							ActionBtn(c, pal, "重新体检", nil, "refresh", false, false, recheck)
						})
					}
				}
				for _, detail := range []string{env.ColabBrokenReason, env.DiagnosticDetail, vs.CLIInstallError} {
					if detail != "" {
						ui.Text(c, detail).FontSize(12).TextColor(pal.TextMuted)
					}
				}
				if tail := vs.CLIInstallLogs; len(tail) > 0 {
					tail = tail[max(0, len(tail)-8):]
					ui.Text(c, strings.Join(tail, "\n")).FontSize(11.5).Font("monospace").TextColor(pal.TextMuted)
				}
			})
		}
	}).AlignItems(ui.Center).Gap(16)
}

func (m *MainUI) onboardingAccounts(c *ui.Context, pal Palette, accounts []core.AccountProfile, importing bool) {
	SectionCard(c, pal, "", "", func() {
		if len(accounts) == 0 && importing {
			ui.Text(c, "正在检查本机已登录的 Google 账号…").FontSize(14).TextColor(pal.TextPrimary)
			return
		}
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			title := "绑定 Google 账号"
			if len(accounts) > 0 {
				title = "已绑定的 Google 账号"
			}
			ui.Text(c, title).FontSize(16).FontWeight(600).TextColor(pal.TextPrimary)
			ui.Spacer(c)
			m.importDefaultAccountButton(c, pal, "导入本机账号", importing,
				"没有找到已登录的 Colab 账号，请在浏览器中授权。", nil, nil)
		})
		if len(accounts) == 0 {
			m.renderEmbeddedOAuthBinder(c, pal, m.Svc.CompleteOnboarding)
			return
		}
		for _, acc := range accounts {
			rt := m.Svc.StateFor(acc.ID)
			ui.Row(c).FillWidth().Padding(12).Radius(12).Background(pal.RecessedBg).Border(1, pal.RecessedBorder).
				AlignItems(ui.Center).Gap(10).Children(func() {
				DrawPrecisionLED(c, AccountTagColor(pal, acc.ColorTag), 13)
				ui.Column(c).Grow(1).Gap(2).Children(func() {
					ui.Textf(c, "%s · %s", acc.DisplayName, acc.DisplayTierBadge()).FontSize(13.5).FontWeight(600).TextColor(pal.TextPrimary)
					ui.Textf(c, "%s · 可用显卡：%s", accountEmailOrFallback(acc), acc.EligibleCardsSummary()).FontSize(12).TextColor(pal.TextMuted)
				})
				balTxt := "读取中…"
				if rt.LastUsageFetchAt != nil {
					balTxt = fmt.Sprintf("%s CU", core.FormatCU(rt.CUBalance))
				}
				ui.Text(c, balTxt).FontSize(14).FontWeight(600).FontFeatures("tnum").TextColor(pal.TextPrimary)
			})
		}
		ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
			PillButton(c, pal, "进入主页", true, false, m.Svc.CompleteOnboarding)
		})
	})
}
