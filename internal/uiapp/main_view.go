package uiapp

import (
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/app"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/integrations"
	"github.com/egoist/mygo/ui"
)

type gpuRuleDraft struct {
	H3Repo      string
	H3Files     string
	LLMRepo     string
	LLMAlias    string
	LLMFile     string
	LLMCtx      string
	DriveScript string
	RemotePort  string
}

// MainUI holds transient form/editor state for the desktop console window.
type MainUI struct {
	Svc         *app.Service
	PreviewMode bool
	ForceTheme  string // "", "dark", "light" (used for deterministic screenshot exports)
	feedback    feedbackView

	SelectedCopyProto                   integrations.CopyProtocolKind
	AgreedRemoteScript                  bool
	ShowInstallDetails                  bool
	videoRecord                         *core.HistoryRecord
	showHomeDetails                     bool
	lastVideoRecipe                     map[string]core.DeployRecipe
	ShowTaskPicker                      bool
	ShowTaskConfig                      bool // Focused overlay for the selected task's own parameters (Custom H3 / GGUF / LLM)
	ShowHomeOptions                     bool
	advancedHomeOptions                 *bool
	ShowDeployLog                       bool // Centered overlay showing remote deploy & ComfyUI logs
	ShowErrorRaw                        bool // Toggle raw CLI snippet in error banner
	errorDetailAccount, errorDetailText string
	ShowAdvancedSettings                bool // Collapsible advanced parameters in Settings (collapsed by default)
	EditingTierAccountID                string

	// OAuth2 Add-Account form state
	formMu          sync.Mutex
	NewAccName      string
	NewAccAuthURL   string
	NewAccAuthCode  string
	NewAccError     string
	NewAccWorking   bool
	ShowAddAccPanel bool

	// Drafts for editable text fields
	CCSwitchNameDraft         string
	DriveScriptDraft          string
	RemotePortDraft           string
	LocalPortDraft            string
	H3CustomRepoDraft         string
	H3CustomFilesDraft        string
	LLMRepoDraft              string
	LLMAliasDraft             string
	LLMFileDraft              string
	LLMCtxDraft               string
	DriveModelsDraft          string
	DriveOutputDraft          string
	ProvisionProxyDraft       string
	ProvisionProxyDraftSynced bool
	ProvisionProxyErr         string
	DraftAccountID            string
	PortValidationErr         string
	RuleDrafts                map[string]*gpuRuleDraft

	// History tab filter & pagination state
	HistoryKindFilter core.HistoryEntryKind
	HistoryDaysFilter int
	HistoryAccountID  string
	HistoryPageLimit  int
}

func NewMainUI(svc *app.Service) *MainUI {
	return &MainUI{
		Svc:               svc,
		lastVideoRecipe:   make(map[string]core.DeployRecipe),
		SelectedCopyProto: integrations.ProtocolOpenAI,
		HistoryDaysFilter: 7,
		HistoryPageLimit:  60,
	}
}

func (m *MainUI) updateAccount(acc core.AccountProfile, fn func(*core.AccountProfile)) {
	fn(&acc)
	m.Svc.UpdateAccount(acc)
}

func (m *MainUI) setPersistentQueueMode(acc core.AccountProfile, next bool) int {
	maxH := persistentMaxHours(acc.QueuePersistentMaxHours)
	m.updateAccount(acc, func(cp *core.AccountProfile) {
		cp.QueuePersistentMode = next
		cp.QueuePersistentMaxHours = maxH
		if next && !cp.AutoShutdownEnabled {
			cp.AutoShutdownEnabled = true
		}
	})
	return maxH
}

func (m *MainUI) importDefaultAccountButton(c *ui.Context, pal Palette, label string, disabled bool, missingToast string, onImported, onMissing func()) {
	SmallActionButton(c, pal, label, nil, disabled, func() {
		go func() {
			if m.Svc.TryImportSystemDefaultAccount() {
				if onImported != nil {
					onImported()
				}
				return
			}
			m.Svc.ShowProblem("未能导入账号", missingToast)
			if onMissing != nil {
				onMissing()
			}
		}()
	})
}

func (m *MainUI) syncDraftsIfNeeded(acc core.AccountProfile) {
	if m.DraftAccountID != acc.ID {
		m.DraftAccountID = acc.ID
		m.CCSwitchNameDraft = acc.CCSwitchName
		m.DriveScriptDraft = acc.DriveScriptPath
		m.RemotePortDraft = fmt.Sprintf("%d", acc.RemoteServicePort)
		m.LocalPortDraft = fmt.Sprintf("%d", acc.LocalSSHTunnelPort)
		m.H3CustomRepoDraft = acc.H3CustomHFRepo
		m.H3CustomFilesDraft = acc.H3CustomHFFiles
		m.LLMRepoDraft = acc.LLMHFRepo
		m.LLMAliasDraft = acc.LLMModelAlias
		m.LLMFileDraft = acc.LLMModelFile
		if acc.LLMContextSize > 0 {
			m.LLMCtxDraft = fmt.Sprintf("%d", acc.LLMContextSize)
		} else {
			m.LLMCtxDraft = ""
		}
		m.DriveModelsDraft = acc.DriveModelsDir
		m.DriveOutputDraft = acc.DriveOutputDir
		m.PortValidationErr = ""
		m.RuleDrafts = map[string]*gpuRuleDraft{}
	}
}

func (m *MainUI) draftForRule(rule core.GPUOverrideRule) *gpuRuleDraft {
	if m.RuleDrafts == nil {
		m.RuleDrafts = map[string]*gpuRuleDraft{}
	}
	if d, ok := m.RuleDrafts[rule.ID]; ok {
		return d
	}
	d := &gpuRuleDraft{
		H3Repo:      rule.H3CustomHFRepo,
		H3Files:     rule.H3CustomHFFiles,
		LLMRepo:     rule.LLMHFRepo,
		LLMAlias:    rule.LLMModelAlias,
		LLMFile:     rule.LLMModelFile,
		DriveScript: rule.DriveScriptPath,
	}
	if rule.LLMContextSize > 0 {
		d.LLMCtx = fmt.Sprintf("%d", rule.LLMContextSize)
	}
	if rule.RemoteServicePort > 0 {
		d.RemotePort = fmt.Sprintf("%d", rule.RemoteServicePort)
	}
	m.RuleDrafts[rule.ID] = d
	return d
}

// View builds the full Mole-inspired desktop console UI on every frame.
func (m *MainUI) View(c *ui.Context) {
	vs := m.Svc.ViewState()
	pal := resolveThemePalette(c, m.ForceTheme, vs.ThemePreference)

	if acc, ok := m.Svc.SelectedAccount(); ok {
		m.syncDraftsIfNeeded(acc)
	}

	ApplyWindowBackdrop(c, ui.Column(c).Fill(), pal).Children(func() {
		if vs.ShowingOnboarding {
			m.renderOnboarding(c, pal)
		} else {
			m.renderTopCapsuleBar(c, pal)

			body := func() {
				ui.Column(c).FillWidth().Padding(6, 22, 20, 22).Gap(14).Children(func() {
					switch vs.SelectedSection {
					case app.SectionHome:
						m.renderStatusPage(c, pal)
					case app.SectionHistory:
						m.renderHistoryPage(c, pal)
					case app.SectionAccounts:
						m.centeredWorkbench(c, func() { m.renderAccountsPage(c, pal) })
					case app.SectionSettings:
						m.centeredWorkbench(c, func() { m.renderSettingsPage(c, pal) })
					}
				})
			}

			if vs.SelectedSection == app.SectionHome && !m.showHomeDetails {
				ui.Column(c).FillWidth().Grow(1).Justify(ui.Center).Children(body)
			} else {
				scrollUnlessPreview(c, m.PreviewMode, body)
			}
		}
	})

	// Centered Inspector Modal Overlays (scoped strictly to Home outside Onboarding)
	if vs.SelectedSection != app.SectionHome || vs.ShowingOnboarding {
		m.showHomeDetails = false
		m.ShowTaskPicker = false
		m.ShowTaskConfig = false
		m.ShowHomeOptions = false
		m.ShowDeployLog = false
	}
	prompt := m.Svc.CurrentActionPrompt()
	if m.ShowTaskConfig || m.ShowHomeOptions || m.ShowDeployLog {
		m.ShowTaskPicker = false
	}
	if m.ShowTaskConfig {
		m.renderTaskConfigOverlay(c, pal)
	}
	if m.ShowHomeOptions {
		m.renderHomeOptionsOverlay(c, pal)
	} else {
		m.advancedHomeOptions = nil
	}
	if m.ShowDeployLog {
		m.renderDeployLogOverlay(c, pal)
	}
	if vs.ShowingOnboarding || (vs.SelectedSection != app.SectionHome && vs.SelectedSection != app.SectionHistory) {
		m.videoRecord = nil
	}
	if prompt != nil {
		m.renderActionPromptOverlay(c, pal, prompt)
		return
	}
	if m.videoRecord != nil {
		m.renderVideoRecord(c, pal, *m.videoRecord)
	}
	m.feedback.render(c, pal, m.Svc, vs, false, m.ResolveProblem)
}

func modalBackdrop(c *ui.Context, scrimAlpha float32, onDismiss, content func()) {
	ui.Overlay(c, func() {
		scrim := ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).
			Background(ui.RGBA(0, 0, 0, scrimAlpha))
		if onDismiss != nil {
			scrim.OnClick(onDismiss)
		}
		ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).
			PassThrough().
			Padding(16, 24).
			AlignItems(ui.Center).
			Justify(ui.Center).
			Children(content)
	})
}

func inspectorOverlay(c *ui.Context, pal Palette, led ui.Color, title string, width, cardMaxH, scrollMaxH float32, onClose, body func()) {
	modalBackdrop(c, 0.45, onClose, func() {
		ModalCard(c, pal, 20, 18, func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
				DrawPrecisionLED(c, led, 12)
				ui.Text(c, title).FontSize(16).FontWeight(600).TextColor(pal.TextPrimary)
				ui.Spacer(c)
				SmallActionButton(c, pal, "完成", nil, false, onClose)
			})
			ui.Box(c).FillWidth().Height(1).Background(pal.Divider)
			ui.Scroll(c).FillWidth().Grow(1).MaxHeight(scrollMaxH).Children(func() {
				ui.Column(c).FillWidth().Gap(12).Padding(2, 4, 4, 0).Children(body)
			})
		}).Width(width).MaxHeight(cardMaxH).Gap(12).Modal()
	})
}

func (m *MainUI) renderTaskConfigOverlay(c *ui.Context, pal Palette) {
	acc, hasAcc := m.Svc.SelectedAccount()
	if !hasAcc {
		return
	}
	rt := m.Svc.StateFor(acc.ID)

	title := "任务参数配置"
	led := pal.Amber
	switch {
	case acc.DeployRecipe == core.RecipeH3Video && acc.H3Variant == core.H3VariantFlashGGUF:
		title = "轻量 GGUF 参数"
	case acc.DeployRecipe == core.RecipeH3Video && acc.H3Variant == core.H3VariantCustom:
		title = "自定义 H3 参数"
	case acc.DeployRecipe == core.RecipeLLMProxy:
		title = "大模型代理配置"
		led = pal.Sky
	}

	inspectorOverlay(c, pal, led, title, 640, 560, 480, func() {
		m.ShowTaskConfig = false
	}, func() {
		m.renderTaskConfigContent(c, pal, acc, rt)
	})
}

func (m *MainUI) renderHomeOptionsOverlay(c *ui.Context, pal Palette) {
	acc, hasAcc := m.Svc.SelectedAccount()
	if !hasAcc {
		return
	}
	rt := m.Svc.StateFor(acc.ID)
	scrollMaxH, cardMaxH := float32(508), float32(596)
	if m.PreviewMode {
		scrollMaxH, cardMaxH = 820, 910
	}
	inspectorOverlay(c, pal, pal.Amber, "调整设置", 780, cardMaxH, scrollMaxH, func() {
		m.ShowHomeOptions = false
	}, func() {
		m.renderHomeOptionsDrawer(c, pal, acc, rt)
	})
}

func (m *MainUI) openDeployLogOverlay(accountID string) {
	m.ShowTaskPicker = false
	m.ShowTaskConfig = false
	m.ShowHomeOptions = false
	m.ShowDeployLog = true
	m.Svc.RefreshDeployLog(accountID)
}

func (m *MainUI) renderDeployLogOverlay(c *ui.Context, pal Palette) {
	acc, hasAcc := m.Svc.SelectedAccount()
	if !hasAcc {
		return
	}
	rt := m.Svc.StateFor(acc.ID)

	modalBackdrop(c, 0.48, func() { m.ShowDeployLog = false }, func() {
		ModalCard(c, pal, 20, 18, func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				led := pal.Sky
				if rt.DeployRunning {
					led = pal.Amber
				} else if rt.DeployFailed {
					led = pal.Coral
				} else if rt.ServerHealthy {
					led = pal.Emerald
				}
				DrawPrecisionLED(c, led, 12)
				ui.Column(c).Grow(1).Gap(2).Children(func() {
					ui.Text(c, "云端后台与日志").FontSize(16).FontWeight(600).TextColor(pal.TextPrimary)
					sub := fmt.Sprintf("会话 %s · %s", acc.SessionName, rt.ShortGPUName())
					if rt.DeployRunning && rt.WorkloadMetricValue != "" {
						sub += fmt.Sprintf(" · %s %s", rt.WorkloadMetricValue, rt.WorkloadMetricUnit)
					} else if rt.DeployFailed {
						sub += " · 上次部署中断"
					} else if rt.ServerHealthy && rt.EffectiveSessionEnableLLM(acc) {
						sub += " · 模型已就绪"
					} else if rt.ServerHealthy {
						sub += " · ComfyUI 已就绪"
					} else if rt.Phase.IsRunning() {
						sub += " · 裸机未部署"
					}
					ui.Text(c, sub).FontSize(12).TextColor(pal.TextMuted).MaxLines(1)
				})
				refreshLbl := "刷新日志"
				if rt.DeployLogLoading {
					refreshLbl = "读取中…"
				}
				SmallActionButton(c, pal, refreshLbl, nil, rt.DeployLogLoading, func() {
					m.Svc.RefreshDeployLog(acc.ID)
				})
				if rt.Phase.IsRunning() && acc.DeployRecipe.IsVideoComfy() && !rt.DeployRunning {
					depLbl := "立即部署"
					if rt.DeployFailed || rt.ServerHealthy {
						depLbl = "重新部署"
					}
					SmallActionButton(c, pal, depLbl, &pal.Amber, false, func() {
						m.Svc.DeployNow(acc.ID)
					})
				}
				SmallActionButton(c, pal, "完成", nil, false, func() {
					m.ShowDeployLog = false
				})
			})

			ui.Box(c).FillWidth().Height(1).Background(pal.Divider)

			// 云端后台直达操作栏 + Drive 目录与画布补模速查
			subtlePanel(c, pal, 10, 12, 10, func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, "云端后台直达").FontSize(12.5).FontWeight(600).TextColor(pal.TextPrimary)
					ui.Spacer(c)
					SmallActionButton(c, pal, "Colab 网页", &pal.Sky, !rt.Phase.IsRunning(), func() {
						m.Svc.OpenColabInBrowser(acc.ID)
					})
					termDisabled := !rt.Phase.IsRunning() || rt.IsFreeRuntimeRestricted(acc)
					SmallActionButton(c, pal, ">_ 云端终端", &pal.Amber, termDisabled, func() {
						go m.Svc.OpenCloudTerminal(acc.ID)
					})
					SmallActionButton(c, pal, "Drive 目录", nil, false, func() {
						m.Svc.OpenDriveOutputs(acc.ID)
					})
					if rt.Phase.IsRunning() && acc.UseGoogleDrive && rt.DriveMountedKnown && !rt.DriveActuallyMounted {
						SmallActionButton(c, pal, "重挂 Drive", &pal.Coral, false, func() {
							go m.Svc.RemountDriveNow(acc.ID)
						})
					}
				})
				ui.Text(c, "Drive 标准目录：workflows/（工作流增量自动备份）· models/<checkpoints|loras|vae|diffusion_models>/（零拷贝直挂）· outputs/（成片直出）").
					FontSize(11.5).TextColor(pal.TextMuted)
				ui.Text(c, "换工作流缺节点/缺模型：在 ComfyUI 顶栏点「Manager」补节点，点「Missing Models」直接在云端高速补齐所需模型。").
					FontSize(11.5).TextColor(pal.TextMuted)
			}).Gap(8)

			logText := rt.DeployLogTail
			if rt.DeployLogLoading && logText == "" {
				logText = "正在连接云端机器读取 /tmp/colab-tools-deploy.log 与 /tmp/comfyui.log…"
			} else if logText == "" {
				logText = "点击右上角「刷新日志」拉取云端实时安装记录与端口状态。"
			}
			ui.Scroll(c).FillWidth().Grow(1).MaxHeight(356).Children(func() {
				subtlePanel(c, pal, 12, 14, 10, func() {
					ui.Text(c, logText).FontSize(11.5).Font("monospace").TextColor(pal.TextPrimary)
				})
			})
		}).Width(820).MaxHeight(596).Gap(12).Modal().
			Shadow(0, 20, 50, -8, ui.RGBA(0, 0, 0, 0.45))
	})
}

func (m *MainUI) renderActionPromptOverlay(c *ui.Context, pal Palette, prompt *core.UserActionPrompt) {
	if prompt == nil {
		return
	}
	modalBackdrop(c, 0.50, nil, func() {
		ModalCard(c, pal, 20, 22, func() {
			led := pal.Amber
			dangerPrimary := false
			switch prompt.Kind {
			case core.PromptComfyHelp, core.PromptUpdateManualGuide:
				led = pal.Sky
			case core.PromptConfirmStop, core.PromptConfirmStopAll, core.PromptConfirmRemoveAccount, core.PromptConfirmQuit:
				led = pal.Coral
				dangerPrimary = true
			case core.PromptConfirmUpgrade:
				led = pal.Amber
				dangerPrimary = true
			case core.PromptTempOutputGuard, core.PromptWebStopGuide, core.PromptSwitchModeWhileRunning:
				led = pal.Amber
			}
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				DrawPrecisionLED(c, led, 13)
				ui.Text(c, prompt.Title).FontSize(16.5).Bold().TextColor(pal.TextPrimary).Grow(1)
				if prompt.Kind == core.PromptTempOutputGuard {
					rt := m.Svc.StateFor(prompt.AccountID)
					if sec := rt.RemainingTempGuardGraceSeconds(time.Now()); sec > 0 && rt.ActiveEndpoint == prompt.ExpectedEndpoint {
						ui.Text(c, "剩余 "+countdown(sec)).FontSize(14).FontFeatures("tnum").TextColor(pal.Amber)
					}
				}
			})

			ui.Box(c).FillWidth().Height(1).Background(pal.Divider)

			ui.Column(c).FillWidth().Gap(10).Children(func() {
				renderActionPromptMessage(c, pal, prompt.Message)
				if prompt.URL != "" && (prompt.Kind == core.PromptDriveAuth || (prompt.Kind == core.PromptComfyHelp && prompt.PrimaryAction != "open_colab")) {
					urlBtnLabel := "浏览器没弹出？点此重新打开授权页"
					if prompt.Kind == core.PromptComfyHelp {
						urlBtnLabel = "直接打开 Colab 官方网页"
					}
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						SmallActionButton(c, pal, urlBtnLabel, &pal.Sky, false, func() {
							m.Svc.ResolveActionPromptByID(prompt.ID, "open_url")
						})
					})
				}
			})

			ui.Box(c).FillWidth().Height(1).Background(pal.Divider)

			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				if prompt.CancelLabel != "" {
					SmallActionButton(c, pal, prompt.CancelLabel, nil, false, func() {
						m.Svc.ResolveActionPromptByID(prompt.ID, "cancel")
					})
				}
				ui.Spacer(c)
				if prompt.SecondaryLabel != "" {
					PillButton(c, pal, prompt.SecondaryLabel, false, false, func() {
						m.Svc.ResolveActionPromptByID(prompt.ID, "secondary")
					})
				}
				if prompt.PrimaryLabel != "" {
					PrimaryBtn(c, pal, prompt.PrimaryLabel, "", dangerPrimary, false, func() {
						m.Svc.ResolveActionPromptByID(prompt.ID, "primary")
					})
				}
			})
		}).Width(540).Gap(14).Modal().
			Shadow(0, 20, 50, -8, ui.RGBA(0, 0, 0, 0.45))
	})
}

func renderActionPromptMessage(c *ui.Context, pal Palette, message string) {
	if !strings.Contains(message, "第 1 步") {
		ui.Text(c, message).FontSize(13.5).TextColor(pal.TextPrimary)
		return
	}
	isStepLine := func(s string) bool {
		return strings.HasPrefix(s, "第 ") && strings.Contains(s, "步")
	}
	lines := strings.Split(message, "\n")
	for i := 0; i < len(lines); {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			i++
			continue
		}
		wantStep := isStepLine(line)
		var group []string
		for i < len(lines) {
			s := strings.TrimSpace(lines[i])
			if s == "" {
				i++
				continue
			}
			if isStepLine(s) != wantStep {
				break
			}
			group = append(group, s)
			i++
		}
		if wantStep {
			ui.Column(c).FillWidth().Padding(12, 14).Radius(10).
				Background(pal.RecessedBg).
				Border(1, pal.RecessedBorder).
				Gap(7).Children(func() {
				for _, step := range group {
					ui.Text(c, step).FontSize(13).FontWeight(500).TextColor(pal.TextPrimary)
				}
			})
		} else if len(group) > 0 {
			ui.Text(c, strings.Join(group, "\n")).FontSize(13).TextColor(pal.TextMuted)
		}
	}
}

func (m *MainUI) centeredWorkbench(c *ui.Context, fn func()) {
	ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(920).Gap(16).Children(fn)
	})
}

// MARK: - Top Mole-Style Floating Capsule Bar

func hoverCapsuleRow(c *ui.Context, pal Palette, gap float32, highlight *ui.Color, onClick, children func()) {
	el := ui.Row(c).Gap(gap).Padding(6, 12).Radius(999).AlignItems(ui.Center).Cursor(ui.CursorPointer)
	if highlight != nil {
		alpha := float32(0.14)
		if el.Hovered() {
			alpha = 0.22
		}
		el.Background(WithAlpha(*highlight, alpha))
	} else {
		bg := pal.SubtleBg
		if el.Hovered() {
			bg = pal.SubtleHoverBg
		}
		el.Background(bg)
	}
	el.OnClick(onClick).Children(children)
}

func (m *MainUI) renderTopCapsuleBar(c *ui.Context, pal Palette) {
	vs := m.Svc.ViewState()
	accounts := m.Svc.AccountsSnapshot()
	selAcc, hasSel := m.Svc.SelectedAccount()
	leftPad := float32(24)
	topPad := float32(16)
	if !m.PreviewMode && runtime.GOOS == "darwin" {
		leftPad = 84 // Clear macOS traffic lights when live
		topPad = 14
	}

	ui.Row(c).FillWidth().Padding(topPad, 22, 10, leftPad).AlignItems(ui.Center).DragWindow().Children(func() {
		// Left multi-account selector pill (whisper-quiet borderless translucent capsule)
		if len(accounts) >= 2 && hasSel {
			hoverCapsuleRow(c, pal, 7, nil, func() {
				for i, a := range accounts {
					if a.ID == selAcc.ID {
						m.Svc.SelectAccount(accounts[(i+1)%len(accounts)].ID)
						break
					}
				}
			}, func() {
				ui.Box(c).Width(7).Height(7).Radius(4).Background(AccountTagColor(pal, selAcc.ColorTag)).Shrink(0)
				ui.Text(c, selAcc.DisplayName).FontSize(12.5).FontWeight(500).TextColor(pal.TextPrimary).MaxWidth(140).MaxLines(1).Ellipsis("…")
				ui.Text(c, "▾").FontSize(10.5).TextColor(pal.TextMuted)
			})
		}

		ui.Spacer(c)

		// Centered Mole floating frosted capsule navigation
		ui.Row(c).Gap(4).Padding(4, 6).Radius(999).
			Background(pal.NavBg).
			Border(1, pal.CardBorderTop).
			AlignItems(ui.Center).Children(func() {
			if appIconBitmap != nil {
				ui.Image(c, appIconBitmap).Width(26).Height(26).Radius(13).Clip()
			} else {
				ui.Box(c).Width(26).Height(26).Radius(13).Background(pal.Amber)
			}
			ui.Box(c).Width(2)

			for idx, title := range app.MainSectionTitles {
				sec := app.MainSection(idx)
				selected := vs.SelectedSection == sec
				el := ui.Row(c).Padding(6, 16).Radius(999).AlignItems(ui.Center).Cursor(ui.CursorPointer)
				if selected {
					el.Background(pal.NavPillBg).
						Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, 0.16))
				} else if el.Hovered() {
					el.Background(pal.SubtleBg)
				}
				el.OnClick(func() {
					m.showHomeDetails = false
					m.Svc.SetSection(sec)
				}).Children(func() {
					fg := pal.TextMuted
					w := 500
					if selected {
						fg = pal.NavPillText
						w = 600
					}
					ui.Text(c, title).FontSize(13).FontWeight(w).TextColor(fg)
				})
			}
		})

		ui.Spacer(c)

		// Right whisper-quiet Version / Seamless Auto-Update pill
		pillColor, pillLabel, pillHighlight, pillClick := m.topRightVersionPill(pal, vs)
		hoverCapsuleRow(c, pal, 6, pillHighlight, pillClick, func() {
			if pillColor != nil {
				ui.Box(c).Width(6).Height(6).Radius(3).Background(*pillColor).Shrink(0)
			}
			txtCol := pal.TextMuted
			txtWeight := 500
			if pillHighlight != nil || !vs.CLIInstalled {
				txtCol = pal.TextPrimary
				txtWeight = 600
			}
			ui.Text(c, pillLabel).FontSize(12).FontWeight(txtWeight).FontFeatures("tnum").TextColor(txtCol).MaxLines(1)
		})
	})
}

func (m *MainUI) topRightVersionPill(pal Palette, vs app.ViewStateSnapshot) (dot *ui.Color, label string, highlight *ui.Color, onClick func()) {
	if !vs.CLIInstalled && vs.SelectedSection != app.SectionHome {
		return &pal.Amber, "继续安装", &pal.Amber, m.Svc.ReopenOnboarding
	}
	if vs.UpdateInstalling {
		return &pal.Emerald, "正在重启更新…", &pal.Emerald, func() {}
	}
	if vs.UpdateReady {
		return &pal.Emerald, "重启以安装更新", &pal.Emerald, func() { m.Svc.RequestInstallUpdate() }
	}
	if vs.UpdateStaging {
		lbl := "准备更新…"
		if vs.UpdateProgress > 0.05 && vs.UpdateProgress < 0.99 {
			lbl = fmt.Sprintf("准备更新 %.0f%%", vs.UpdateProgress*100)
		}
		return &pal.Amber, lbl, nil, func() { m.Svc.RequestInstallUpdate() }
	}
	if vs.UpdateChecking {
		return &pal.TextMuted, "检查更新…", nil, func() {}
	}
	if vs.AvailableUpdate != nil {
		prefix := "升级"
		if vs.UpdateManualRequired {
			prefix = "有新版"
		}
		return &pal.Amber, fmt.Sprintf("%s v%s", prefix, vs.AvailableUpdate.Version), &pal.Amber, func() { m.Svc.RequestInstallUpdate() }
	}
	return nil, "v" + app.AppVersion, nil, func() { go m.Svc.CheckForUpdates(true) }
}

func drawBannerSemanticBar(p *ui.Painter, r ui.Rect, col ui.Color) {
	h := max(float32(16), r.H-16)
	p.Fill(ui.Rect{X: r.X + 4, Y: r.Y + (r.H-h)/2, W: 4, H: h}, col, 2)
}

type statusBannerOpts struct {
	tint           ui.Color
	bgAlpha        float32
	borderAlpha    float32
	padV, padR     float32
	rowGap         float32
	column         bool
	title, detail  string
	titleSize      float32
	titleWeight    int
	titleTnum      bool
	detailSize     float32
	detailMaxLines int
	actions        func()
	footer         func()
}

func statusBannerBox(c *ui.Context, pal Palette, o statusBannerOpts) {
	if o.borderAlpha == 0 {
		o.borderAlpha = 0.30
	}
	if o.padV == 0 {
		o.padV = 11
	}
	if o.padR == 0 {
		o.padR = 14
	}
	if o.rowGap == 0 {
		o.rowGap = 10
	}
	if o.titleSize == 0 {
		o.titleSize = 13.5
	}
	if o.titleWeight == 0 {
		o.titleWeight = 600
	}
	if o.detailSize == 0 {
		o.detailSize = 12
	}
	style := func(el ui.Element) ui.Element {
		return el.FillWidth().Padding(o.padV, o.padR, o.padV, 18).Radius(14).
			Background(WithAlpha(o.tint, o.bgAlpha)).
			Border(1, WithAlpha(o.tint, o.borderAlpha)).
			InsetShadow(0, 1, 0, 0, pal.CardInnerTopLight).
			DrawOver(func(p *ui.Painter, r ui.Rect) {
				drawBannerSemanticBar(p, r, o.tint)
			})
	}
	renderMain := func() {
		DrawPrecisionLED(c, o.tint, 12)
		ui.Column(c).Grow(1).Gap(2).Children(func() {
			t := ui.Text(c, o.title).FontSize(o.titleSize).FontWeight(o.titleWeight).TextColor(pal.TextPrimary)
			if o.titleTnum {
				t.FontFeatures("tnum")
			}
			d := ui.Text(c, o.detail).FontSize(o.detailSize).TextColor(pal.TextMuted)
			if o.detailMaxLines > 0 {
				d.MaxLines(o.detailMaxLines).Ellipsis("…")
			}
		})
		if o.actions != nil {
			o.actions()
		}
	}
	if o.column {
		style(ui.Column(c)).Gap(8).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(o.rowGap).Children(renderMain)
			if o.footer != nil {
				o.footer()
			}
		})
		return
	}
	style(ui.Row(c)).AlignItems(ui.Center).Gap(o.rowGap).Children(renderMain)
}

func (m *MainUI) rawErrorToggle(c *ui.Context, pal Palette, raw, showLbl, hideLbl string) {
	if raw == "" {
		return
	}
	lbl := showLbl
	if m.ShowErrorRaw {
		lbl = hideLbl
	}
	SmallActionButton(c, pal, lbl, nil, false, func() {
		m.ShowErrorRaw = !m.ShowErrorRaw
	})
}

func (m *MainUI) rawErrorFooter(c *ui.Context, pal Palette, raw string) func() {
	if !m.ShowErrorRaw || raw == "" {
		return nil
	}
	return func() {
		ui.Text(c, "原始反馈："+raw).FontSize(11.5).Font("monospace").TextColor(pal.TextMuted)
	}
}

func (m *MainUI) renderStatusPage(c *ui.Context, pal Palette) {
	vs := m.Svc.ViewState()
	acc, hasAcc := m.Svc.SelectedAccount()
	if !vs.CLIInstalled && m.showHomeDetails && hasAcc {
		statusBannerBox(c, pal, statusBannerOpts{
			tint:    pal.Amber,
			bgAlpha: 0.10,
			padV:    14,
			padR:    16,
			rowGap:  12,
			title:   "需要安装 Google Colab 工具",
			detail:  "打开安装向导检查这台电脑，再继续安装。",
			actions: func() {
				PillButton(c, pal, "打开安装向导", true, false, m.Svc.ReopenOnboarding)
			},
		})
	}

	if !hasAcc {
		SectionCard(c, pal, "", "", func() {
			ui.Column(c).FillWidth().Padding(32, 16).AlignItems(ui.Center).Gap(12).Children(func() {
				if appIconBitmap != nil {
					ui.Image(c, appIconBitmap).Width(60).Height(60).Radius(15).Clip()
				}
				ui.Text(c, "用 Colab 生成视频或运行大模型").FontSize(20).Bold().TextColor(pal.TextPrimary)
				hint, action := "先安装 Google 官方工具，再绑定账号。安装和授权都不会消耗点数。", "继续安装"
				if vs.CLIInstalled {
					hint, action = "绑定后就能查看点数并选择任务。绑定账号不会启动算力实例。", "绑定 Google 账号"
				}
				ui.Text(c, hint).FontSize(13.5).TextColor(pal.TextMuted)
				PillButton(c, pal, action, true, false, m.Svc.ReopenOnboarding)
			})
		})
		return
	}

	rt := m.Svc.StateFor(acc.ID)
	if !m.showHomeDetails {
		m.renderWorkstation(c, pal, acc, rt, vs.CLIInstalled)
		return
	}
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
		SmallActionButton(c, pal, "‹ 返回工作台", nil, false, func() {
			m.showHomeDetails = false
			m.ShowTaskPicker = false
		})
		ui.Text(c, "运行详情").FontSize(16).FontWeight(600).TextColor(pal.TextPrimary)
	})

	// Active queue, rate-limit cooldown, or actionable error banner (concise plain Chinese)
	if m.errorDetailAccount != acc.ID || m.errorDetailText != rt.LastErrorRaw {
		m.ShowErrorRaw = false
		m.errorDetailAccount, m.errorDetailText = acc.ID, rt.LastErrorRaw
	}
	if rt.Phase.IsQueuing() {
		countdown := "正在按顺位尝试拿卡…"
		if rt.Phase.Detail != "" {
			countdown = rt.Phase.Detail
		}
		if rt.Phase.NextRetryAt != nil {
			rem := max(0, int(math.Ceil(time.Until(*rt.Phase.NextRetryAt).Seconds())))
			countdown = fmt.Sprintf("暂未有货，%02d:%02d 后再试下一轮", rem/60, rem%60)
		}
		headline := fmt.Sprintf("正在排队抢卡 · 第 %d/%d 轮（%s）", rt.Phase.QueueAttempt, rt.Phase.QueueMax, rt.Phase.TargetsSummary)
		subline := fmt.Sprintf("%s。未抢到前不扣费，可关掉窗口忙别的，就绪会通知你。", countdown)
		if rt.Phase.QueuePersistent {
			maxH := rt.Phase.QueueMaxHours
			if maxH <= 0 {
				maxH = persistentMaxHours(acc.QueuePersistentMaxHours)
			}
			headline = fmt.Sprintf("正在持续守候 · 第 %d 轮（上限 %dh · %s）", rt.Phase.QueueAttempt, maxH, rt.Phase.TargetsSummary)
			subline = fmt.Sprintf("%s。后台自动低频尝试（未抢到不扣费），抢到自动部署并开启闲置关机。", countdown)
		}
		statusBannerBox(c, pal, statusBannerOpts{
			tint:        pal.Amber,
			bgAlpha:     0.11,
			title:       headline,
			detail:      subline,
			titleSize:   13,
			titleWeight: 500,
			titleTnum:   true,
			detailSize:  11.5,
			actions: func() {
				if !rt.QueueInFlight {
					SmallActionButton(c, pal, "去网页试试", nil, false, func() {
						m.Svc.OpenColabWebForAccount(acc.ID)
					})
				}
				if !rt.Phase.QueuePersistent && !acc.QueuePersistentMode {
					SmallActionButton(c, pal, "切持续守候", &pal.Amber, false, func() {
						maxH := m.setPersistentQueueMode(acc, true)
						m.Svc.ShowToast(fmt.Sprintf("已切为持续守候（最长 %d 小时）", maxH))
					})
				}
			},
		})
	} else if rt.QueueCircuitBreakTill != nil && rt.QueueCircuitBreakTill.After(time.Now()) {
		remMin := max(1, int(math.Ceil(time.Until(*rt.QueueCircuitBreakTill).Minutes())))
		isRealRateLimit := rt.LastRateLimitCode == "429" || rt.LastRateLimitCode == "ABUSE_BLOCK"
		title := rt.LastErrorTitle
		if title == "" {
			title = "请求较频繁，暂停申请保护账号"
		}
		detail := fmt.Sprintf("已停止自动重试。约 %d 分钟后可再次开机。", remMin)
		statusBannerBox(c, pal, statusBannerOpts{
			tint:    pal.Coral,
			bgAlpha: 0.10,
			padV:    12,
			column:  true,
			title:   title,
			detail:  detail,
			actions: func() {
				m.rawErrorToggle(c, pal, rt.LastErrorRaw, "详情", "收起")
				if !isRealRateLimit {
					SmallActionButton(c, pal, "解除等待", &pal.Amber, false, func() {
						m.Svc.ClearCooldown(acc.ID)
					})
				}
			},
			footer: m.rawErrorFooter(c, pal, rt.LastErrorRaw),
		})
	} else if rt.LastError != "" && (!rt.Phase.IsRunning() || rt.LastErrorAction == "open_colab_web" ||
		rt.LastErrorAction == "reauth" || (rt.LastErrorAction == "refresh" && !rt.DeployFailed)) {
		title := rt.LastErrorTitle
		if title == "" {
			title = "操作未完成"
		}
		statusBannerBox(c, pal, statusBannerOpts{
			tint:    pal.Amber,
			bgAlpha: 0.10,
			padV:    12,
			column:  true,
			title:   title,
			detail:  rt.LastError,
			actions: func() {
				m.rawErrorToggle(c, pal, rt.LastErrorRaw, "详情", "收起")
				switch rt.LastErrorAction {
				case "refresh":
					SmallActionButton(c, pal, "刷新状态", &pal.Amber, !vs.CLIInstalled, func() {
						go m.Svc.RefreshAccount(acc.ID, true, false)
					})
				case "stop_existing":
					SmallActionButton(c, pal, "关闭旧实例", &pal.Coral, false, func() {
						go m.Svc.StopAccountManagedSessions(acc.ID)
					})
				case "reauth":
					SmallActionButton(c, pal, "重新授权", &pal.Amber, false, func() {
						m.ShowAddAccPanel = true
						m.Svc.SetSection(app.SectionAccounts)
					})
				case "reconcile":
					SmallActionButton(c, pal, "确认状态", &pal.Amber, !vs.CLIInstalled, func() {
						go m.Svc.ReconcilePendingProvision(acc.ID)
					})
					SmallActionButton(c, pal, "打开 Colab 网页", nil, false, func() {
						m.Svc.OpenColabWebForAccount(acc.ID)
					})
				case "open_colab_web":
					SmallActionButton(c, pal, "打开 Colab 网页", &pal.Amber, false, func() {
						m.Svc.OpenColabWebForAccount(acc.ID)
					})
					SmallActionButton(c, pal, "刷新状态", nil, !vs.CLIInstalled, func() {
						go m.Svc.RefreshAccount(acc.ID, true, false)
					})
				case "open_settings":
					SmallActionButton(c, pal, "检查代理", &pal.Amber, false, func() {
						m.ShowAdvancedSettings = true
						m.Svc.SetSection(app.SectionSettings)
					})
				case "retry":
					isH3Orig := acc.DeployRecipe == core.RecipeH3Video && acc.H3Variant == core.H3VariantOriginal
					isShortage := rt.LastAllocHadShortage || strings.Contains(rt.LastError, "无货") || strings.Contains(rt.LastError, "没货") || strings.Contains(rt.LastError, "503")
					if isH3Orig {
						SmallActionButton(c, pal, "改用 L4 轻量版", &pal.Emerald, !vs.CLIInstalled, func() {
							m.Svc.SwitchToLightGGUFAndStart(acc.ID)
						})
					}
					if isShortage {
						SmallActionButton(c, pal, "去网页试试", nil, false, func() {
							m.Svc.OpenColabWebForAccount(acc.ID)
						})
					}
					if (isShortage || isH3Orig) && !acc.QueuePersistentMode {
						SmallActionButton(c, pal, "开启 8h 持续守候", &pal.Sky, !vs.CLIInstalled, func() {
							m.updateAccount(acc, func(cp *core.AccountProfile) { cp.QueuePersistentMode = true })
							m.Svc.DeployNow(acc.ID)
						})
					}
					SmallActionButton(c, pal, "重试开机", &pal.Amber, !vs.CLIInstalled, func() {
						m.Svc.DeployNow(acc.ID)
					})
				}
				if !needsStatusCheck(rt) {
					SmallActionButton(c, pal, "✕", nil, false, func() {
						m.Svc.ClearAccountError(acc.ID)
					})
				}
			},
			footer: m.rawErrorFooter(c, pal, rt.LastErrorRaw),
		})
	} else if rt.Phase.IsRunning() && rt.DeployFailed {
		errDetail := rt.DeployError
		if errDetail == "" {
			errDetail = "实例仍在计费。请点「查看日志」排查原因或点「重新部署」。"
		}
		isVRAMBlocked := strings.Contains(errDetail, "爆显存") || strings.Contains(errDetail, "不足以运行") || strings.Contains(errDetail, "不够跑")
		bannerTitle := "自动部署未完成"
		if isVRAMBlocked {
			if strings.Contains(errDetail, "未能确认") {
				bannerTitle = "未确认 A100 为 80G 显存，已暂停部署 31B 原版"
			} else {
				bannerTitle = "当前显存不够跑 31B 原版，已暂停部署"
			}
		}
		statusBannerBox(c, pal, statusBannerOpts{
			tint:           pal.Coral,
			bgAlpha:        0.11,
			borderAlpha:    0.32,
			title:          bannerTitle,
			detail:         errDetail,
			detailMaxLines: 2,
			column:         true,
			actions: func() {
				m.rawErrorToggle(c, pal, rt.LastErrorRaw, "详情", "收起")
				if isVRAMBlocked {
					SmallActionButton(c, pal, "改用轻量 GGUF", &pal.Emerald, false, func() {
						m.Svc.SwitchToLightGGUFAndStart(acc.ID)
					})
					SmallActionButton(c, pal, "立即关机", &pal.Coral, false, func() {
						m.Svc.RequestConfirmStopSession(acc.ID, acc.SessionName)
					})
				} else {
					SmallActionButton(c, pal, "查看日志", nil, false, func() {
						m.openDeployLogOverlay(acc.ID)
					})
					SmallActionButton(c, pal, "重新部署", &pal.Amber, false, func() {
						m.Svc.DeployNow(acc.ID)
					})
				}
			},
			footer: m.rawErrorFooter(c, pal, rt.LastErrorRaw),
		})
	} else if rt.Phase.IsRunning() && !rt.ServerHealthy && !rt.DeployRunning {
		if hasWarn, warnMsg := rt.HasVRAMWarningForRecipe(acc); hasWarn {
			statusBannerBox(c, pal, statusBannerOpts{
				tint:    pal.Amber,
				bgAlpha: 0.11,
				title:   "当前显存不够跑所选模型",
				detail:  warnMsg,
				actions: func() {
					SmallActionButton(c, pal, "改用轻量 GGUF", &pal.Amber, false, func() {
						m.updateAccount(acc, func(cp *core.AccountProfile) { cp.H3Variant = core.H3VariantFlashGGUF })
						m.Svc.ShowToast("已切为轻量 GGUF，点「立即部署」即可安装")
					})
					SmallActionButton(c, pal, "调整方案", nil, false, func() {
						m.ShowHomeOptions = true
					})
				},
			})
		}
	} else if !rt.Phase.IsRunning() && !rt.Phase.IsQueuing() && rt.LastUnexpectedStopMsg != "" {
		statusBannerBox(c, pal, statusBannerOpts{
			tint:           pal.Amber,
			bgAlpha:        0.11,
			borderAlpha:    0.32,
			title:          "上次连接意外中断，请在 Colab 检查是否仍在计费",
			detail:         rt.LastUnexpectedStopMsg,
			detailMaxLines: 2,
			actions: func() {
				SmallActionButton(c, pal, "打开 Colab 网页", &pal.Amber, false, func() { m.Svc.OpenColabWebForAccount(acc.ID) })
				SmallActionButton(c, pal, "查看记录", nil, false, func() {
					m.Svc.SetSection(app.SectionHistory)
				})
				SmallActionButton(c, pal, "✕", nil, false, func() {
					m.Svc.ClearUnexpectedStopNotice(acc.ID)
				})
			},
		})
	}

	ui.Grid(c).FillWidth().ColumnTracks(ui.Fr(1), ui.Fr(1), ui.Fr(1), ui.Fr(1)).Gap(12).Children(func() {
		m.bentoPowerHero(c, pal, acc, rt)
		m.bentoGPULoad(c, pal, rt)
		m.bentoVRAMUsage(c, pal, rt)
		m.bentoBillingCU(c, pal, acc, rt)
		m.bentoWorkloadOutput(c, pal, acc, rt)
		m.bentoCurrentTask(c, pal, acc, rt)
		m.bentoStrategy(c, pal, acc)
		m.bentoIdleWatchdog(c, pal, acc, rt)
	})

	// Unified Borderless Minimal Accounts & Running Cloud Machines List (hidden when single-account & 0 running)
	m.renderAccountsAndMachinesTable(c, pal, acc)
}
