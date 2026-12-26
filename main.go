package main

import (
	"fmt"
	"log"
	"runtime"
	"sync/atomic"

	"github.com/LJMStark/Colab-Tools/assets"
	"github.com/LJMStark/Colab-Tools/internal/app"
	"github.com/LJMStark/Colab-Tools/internal/uiapp"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func main() {
	mygo.App.SetName("Colab Tools")
	mygo.App.SetVersion(app.AppVersion)

	svc := app.NewService(false)
	mainUI := uiapp.NewMainUI(svc)
	popUI := uiapp.NewPopoverUI(svc)

	var mainWin *mygo.Window
	var flyout *mygo.Window
	var tray *mygo.Tray
	var quitting atomic.Bool

	openMainWindow := func(sec app.MainSection, onboarding bool) {
		if onboarding {
			svc.SetShowingOnboarding(true)
		} else {
			svc.SetSection(sec)
		}
		if runtime.GOOS == "darwin" {
			mygo.App.SetActivationPolicy(mygo.ActivationPolicyRegular)
		}
		if mainWin == nil || mainWin.IsDestroyed() {
			titleStyle := mygo.TitleBarHidden
			vibrancy := mygo.VibrancyUnderWindow
			if runtime.GOOS == "windows" {
				titleStyle = mygo.TitleBarDefault
				vibrancy = mygo.VibrancyNone
			}
			mainWin = mygo.NewWindow(mygo.WindowOptions{
				Title:         "Colab Tools",
				Width:         1160,
				Height:        760,
				MinWidth:      980,
				MinHeight:     660,
				StateKey:      "colab-tools-main-console",
				TitleBarStyle: titleStyle,
				Vibrancy:      vibrancy,
				Content:       ui.View(mainUI.View),
			})
			mainWin.OnClose(func(e *mygo.CloseEvent) {
				if quitting.Load() {
					return
				}
				// Hide to quiet menu bar / system tray instead of quitting the background monitor
				e.PreventDefault()
				mainWin.Hide()
				if runtime.GOOS == "darwin" {
					mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
				}
			})
		}
		mainWin.Show()
		mainWin.Focus()
		mygo.App.Focus()
		mainWin.Invalidate()
	}

	updateTray := func() {
		if tray == nil {
			return
		}
		st := svc.TrayLiveStatus()
		if runtime.GOOS == "darwin" {
			_ = tray.SetIcon(uiapp.TrayIconPNG(st.RunningCount > 0), true)
		}

		var title string
		desc := fmt.Sprintf("%d 运行中 · %.1f CU", st.RunningCount, st.TotalBalance)
		switch {
		case st.Queuing:
			if st.QueuePersistent {
				maxH := st.QueueMaxHours
				if maxH <= 0 {
					maxH = 8
				}
				title = fmt.Sprintf(" 守候 第%d轮", st.QueueAttempt)
				desc = fmt.Sprintf("持续守候第 %d 轮（上限 %dh）", st.QueueAttempt, maxH)
				if st.TargetsSummary != "" {
					desc = fmt.Sprintf("持续守候第 %d 轮（上限 %dh · %s）", st.QueueAttempt, maxH, st.TargetsSummary)
				}
			} else {
				title = fmt.Sprintf(" 抢卡 %d/%d", st.QueueAttempt, st.QueueMax)
				desc = fmt.Sprintf("正在抢卡第 %d/%d 轮", st.QueueAttempt, st.QueueMax)
				if st.TargetsSummary != "" {
					desc += "（" + st.TargetsSummary + "）"
				}
			}
		case st.Deploying || st.Starting:
			if st.HardwareLabel != "" {
				title = " 部署 " + st.HardwareLabel
				action := "开机 "
				if st.Deploying {
					action = "自动部署 "
				}
				desc = "正在" + action + st.HardwareLabel
			} else if st.Deploying {
				title, desc = " 部署中", "正在自动部署环境"
			} else {
				title, desc = " 开机中", "正在申请开机"
			}
		case st.RunningCount > 0:
			title = fmt.Sprintf(" %d GPU", st.RunningCount)
			if st.StatusBarMode == "detailed" {
				title += fmt.Sprintf(" · %.0f CU", st.TotalBalance)
			}
		case st.FocusHasError:
			title, desc = " 未抢到", "上次抢卡未成功"
			if st.FocusErrorText != "" {
				desc = "未抢到（" + st.FocusErrorText + "）"
			}
		default:
			if st.StatusBarMode == "detailed" {
				title = fmt.Sprintf(" %.0f CU", st.TotalBalance)
			}
		}

		if runtime.GOOS == "darwin" {
			if st.StatusBarMode == "icon_only" {
				title = ""
			}
			tray.SetTitle(title)
		}
		tray.SetToolTip(fmt.Sprintf("Colab Tools v%s — %s", app.AppVersion, desc))
	}

	hideFlyout := func() {
		if flyout != nil && !flyout.IsDestroyed() {
			flyout.Hide()
		}
	}
	openOnboarding := func() {
		svc.ReopenOnboarding()
		openMainWindow(app.SectionHome, true)
	}
	requestStopAll := func() {
		openMainWindow(app.SectionHome, false)
		svc.RequestConfirmStopAll()
	}
	doFinalQuit := func() {
		if quitting.Swap(true) {
			return
		}
		svc.Shutdown()
		mygo.App.Quit()
	}
	requestAppQuit := func() {
		hideFlyout()
		if svc.TotalManagedRunningSessionCount() > 0 {
			openMainWindow(app.SectionHome, false)
			svc.RequestConfirmQuit(doFinalQuit)
			return
		}
		doFinalQuit()
	}

	svc.OnOpenMainWin = openMainWindow
	svc.OnRequestUpgradeQuit = doFinalQuit
	svc.OnUIInvalidate = func() {
		for _, w := range []*mygo.Window{mainWin, flyout} {
			if w != nil && !w.IsDestroyed() {
				w.Invalidate()
			}
		}
	}
	svc.OnTrayUpdate = updateTray
	popUI.OnOpenMain = func(sec app.MainSection) { hideFlyout(); openMainWindow(sec, false) }
	popUI.OnProblemAction = mainUI.ResolveProblem
	popUI.OnOpenOnboarding = func() { hideFlyout(); openOnboarding() }
	popUI.OnRequestStop = func(accountID string) {
		hideFlyout()
		openMainWindow(app.SectionHome, false)
		svc.RequestConfirmStop(accountID)
	}
	popUI.OnRequestStopAll = func() { hideFlyout(); requestStopAll() }
	popUI.OnQuit = requestAppQuit

	mygo.App.WhenReady(func() {
		if !mygo.App.RequestSingleInstanceLock() {
			mygo.App.Quit()
			return
		}
		mygo.App.OnSecondInstance(func(_ []string, _ string) {
			openMainWindow(app.SectionHome, false)
		})
		mygo.App.OnActivate(func(hasVisibleWindows bool) {
			if !hasVisibleWindows {
				openMainWindow(svc.ViewState().SelectedSection, false)
			}
		})
		mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
			if quitting.Load() {
				return
			}
			if !e.SessionEnding && svc.TotalManagedRunningSessionCount() > 0 {
				e.PreventDefault()
				requestAppQuit()
				return
			}
			quitting.Store(true)
			svc.Shutdown()
		})

		// Start quiet in tray unless onboarding/user opens main console
		if runtime.GOOS == "darwin" {
			mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
		}

		var err error
		icon := uiapp.TrayIconPNG(false)
		if runtime.GOOS == "windows" {
			icon = assets.AppIconPNG
		}
		tray, err = mygo.NewTray(mygo.TrayOptions{
			ID:             "colab-tools-status-tray",
			Icon:           icon,
			IconIsTemplate: runtime.GOOS == "darwin",
			ToolTip:        "Colab Tools v" + app.AppVersion,
		})
		if err == nil {
			flyout = mygo.NewFlyout(mygo.FlyoutOptions{
				Tray:         tray,
				Width:        420,
				Height:       620,
				Popover:      true,
				CornerRadius: 14,
				Content:      ui.View(popUI.View),
			})
			menuItem := func(id, label string, fn func()) *mygo.MenuItem {
				return &mygo.MenuItem{ID: id, Label: label, Click: func(_ *mygo.MenuItem, _ *mygo.Window) { fn() }}
			}
			trayMenu := mygo.NewMenu([]*mygo.MenuItem{
				menuItem("open-main", "打开主控制台…", func() { openMainWindow(app.SectionHome, false) }),
				menuItem("refresh-all", "立即刷新全部账号", func() { go svc.RefreshAllAccounts(true, false) }),
				menuItem("check-update", "检查更新…", func() { openMainWindow(app.SectionSettings, false); go svc.CheckForUpdates(true) }),
				menuItem("doctor", "环境体检与开箱向导…", openOnboarding),
				mygo.Separator(),
				menuItem("stop-all", "全部关机止损…", requestStopAll),
				mygo.Separator(),
				menuItem("quit", "退出 Colab Tools", requestAppQuit),
			})

			tray.OnClick(func() {
				if flyout != nil && !flyout.IsDestroyed() {
					if flyout.IsVisible() {
						flyout.Hide()
					} else {
						flyout.Show()
						flyout.Focus()
					}
				} else {
					openMainWindow(app.SectionHome, false)
				}
			})
			tray.OnRightClick(func() {
				tray.SetMenu(trayMenu)
				tray.PopUpMenu()
				tray.SetMenu(nil)
			})
		}

		updateTray()
		svc.StartBackgroundServices()
		// Open main console on initial launch for immediate visibility
		openMainWindow(app.SectionHome, svc.ViewState().ShowingOnboarding)
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
