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
	"github.com/egoist/mygo"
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

	SelectedCopyProto    integrations.CopyProtocolKind
	AgreedRemoteScript   bool
	ShowTaskPicker       bool // Grouped task preset popover anchored to Card 3
	ShowTaskConfig       bool // Focused overlay for the selected task's own parameters (Custom H3 / GGUF / LLM)
	ShowHomeOptions      bool // Centered overlay inspector for GPU strategy, Drive & per-GPU override rules
	ShowDeployLog        bool // Centered overlay showing remote deploy & ComfyUI logs
	ShowErrorRaw         bool // Toggle raw CLI snippet in error banner
	ShowAdvancedSettings bool // Collapsible advanced parameters in Settings (collapsed by default)
	EditingTierAccountID string

	// OAuth2 Add-Account form state
	formMu          sync.Mutex
	NewAccName      string
	NewAccTierIdx   int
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
		SelectedCopyProto: integrations.ProtocolOpenAI,
		NewAccTierIdx:     3, // Colab Pro default
		HistoryDaysFilter: 7,
		HistoryPageLimit:  60,
	}
}

func (m *MainUI) isDark() bool {
	if m.ForceTheme == "dark" {
		return true
	}
	if m.ForceTheme == "light" {
		return false
	}
	switch m.Svc.ViewState().ThemePreference {
	case "dark":
		return true
	case "light":
		return false
	default:
		if mygo.App.IsReady() {
			return mygo.Theme.IsDark()
		}
		return true
	}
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
	dark := m.isDark()
	if dark {
		c.SetTheme(ui.DarkTheme())
	} else {
		c.SetTheme(ui.LightTheme())
	}
	pal := PaletteFor(dark)

	if acc, ok := m.Svc.SelectedAccount(); ok {
		m.syncDraftsIfNeeded(acc)
	}

	vs := m.Svc.ViewState()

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

			if m.PreviewMode {
				body()
			} else {
				ui.Scroll(c).FillWidth().Grow(1).Children(body)
			}
		}
	})

	// Centered Inspector Modal Overlays (scoped strictly to Home outside Onboarding)
	if vs.SelectedSection != app.SectionHome || vs.ShowingOnboarding {
		m.ShowTaskPicker = false
		m.ShowTaskConfig = false
		m.ShowHomeOptions = false
		m.ShowDeployLog = false
	}
	if m.ShowTaskConfig || m.ShowHomeOptions || m.ShowDeployLog || m.Svc.CurrentActionPrompt() != nil {
		m.ShowTaskPicker = false
	}
	if m.ShowTaskConfig {
		m.renderTaskConfigOverlay(c, pal)
	}
	if m.ShowHomeOptions {
		m.renderHomeOptionsOverlay(c, pal)
	}
	if m.ShowDeployLog {
		m.renderDeployLogOverlay(c, pal)
	}
	if prompt := m.Svc.CurrentActionPrompt(); prompt != nil {
		m.renderActionPromptOverlay(c, pal, prompt)
	}

	// Floating bottom-right toast banner (non-blocking PassThrough so clicks underneath always work)
	if toast := vs.ToastMessage; toast != "" {
		ui.Overlay(c, func() {
			ui.Row(c).Absolute().Right(20).Bottom(20).PassThrough().
				Gap(8).Padding(10, 16).Radius(999).
				Background(pal.CardBg).Border(1, pal.SubtleBorder).
				Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.25)).
				AlignItems(ui.Center).Children(func() {
				ui.Box(c).Width(8).Height(8).Radius(4).Background(pal.Emerald)
				ui.Text(c, toast).FontSize(13).FontWeight(500).TextColor(pal.TextPrimary).MaxLines(1)
			})
		})
	}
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

	ui.Overlay(c, func() {
		ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).
			Background(ui.RGBA(0, 0, 0, 0.45)).
			OnClick(func() {
				m.ShowTaskConfig = false
			})

		ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).
			PassThrough().
			Padding(16, 24).
			AlignItems(ui.Center).
			Justify(ui.Center).
			Children(func() {
				card := ModalCard(c, pal, 20, 18, func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
						DrawPrecisionLED(c, led, 12)
						ui.Text(c, title).FontSize(16).FontWeight(600).TextColor(pal.TextPrimary)
						ui.Spacer(c)
						SmallActionButton(c, pal, "完成", nil, false, func() {
							m.ShowTaskConfig = false
						})
					})

					ui.Box(c).FillWidth().Height(1).Background(pal.Divider)

					ui.Scroll(c).FillWidth().Grow(1).MaxHeight(480).Children(func() {
						ui.Column(c).FillWidth().Gap(12).Padding(2, 4, 4, 0).Children(func() {
							m.renderTaskConfigContent(c, pal, acc, rt)
						})
					})
				}).Width(640).MaxHeight(560).Gap(12).Modal()
				_ = card
			})
	})
}

func (m *MainUI) renderHomeOptionsOverlay(c *ui.Context, pal Palette) {
	acc, hasAcc := m.Svc.SelectedAccount()
	if !hasAcc {
		return
	}
	rt := m.Svc.StateFor(acc.ID)

	ui.Overlay(c, func() {
		// Full-screen translucent scrim (click outside card to close)
		ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).
			Background(ui.RGBA(0, 0, 0, 0.45)).
			OnClick(func() {
				m.ShowHomeOptions = false
			})

		// PassThrough wrapper centers the PrecisionCard without swallowing outside clicks
		ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).
			PassThrough().
			Padding(16, 24).
			AlignItems(ui.Center).
			Justify(ui.Center).
			Children(func() {
				scrollMaxH := float32(508)
				cardMaxH := float32(596)
				if m.PreviewMode {
					scrollMaxH = 820
					cardMaxH = 910
				}
				card := ModalCard(c, pal, 20, 18, func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
						DrawPrecisionLED(c, pal.Amber, 12)
						ui.Text(c, "显卡策略与守候").FontSize(16).FontWeight(600).TextColor(pal.TextPrimary)
						ui.Spacer(c)
						SmallActionButton(c, pal, "完成", nil, false, func() {
							m.ShowHomeOptions = false
						})
					})

					ui.Box(c).FillWidth().Height(1).Background(pal.Divider)

					ui.Scroll(c).FillWidth().Grow(1).MaxHeight(scrollMaxH).Children(func() {
						ui.Column(c).FillWidth().Gap(12).Padding(2, 4, 4, 0).Children(func() {
							m.renderHomeOptionsDrawer(c, pal, acc, rt)
						})
					})
				}).Width(780).MaxHeight(cardMaxH).Gap(12).Modal()
				_ = card
			})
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

	ui.Overlay(c, func() {
		ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).
			Background(ui.RGBA(0, 0, 0, 0.48)).
			OnClick(func() {
				m.ShowDeployLog = false
			})

		ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).
			PassThrough().
			Padding(16, 24).
			AlignItems(ui.Center).
			Justify(ui.Center).
			Children(func() {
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
					ui.Column(c).FillWidth().Gap(8).Padding(10, 12).Radius(10).Background(pal.SubtleBg).Border(1, pal.SubtleBorder).Children(func() {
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
					})

					logText := rt.DeployLogTail
					if rt.DeployLogLoading && logText == "" {
						logText = "正在连接云端机器读取 /tmp/colab-tools-deploy.log 与 /tmp/comfyui.log…"
					} else if logText == "" {
						logText = "点击右上角「刷新日志」拉取云端实时安装记录与端口状态。"
					}
					ui.Scroll(c).FillWidth().Grow(1).MaxHeight(356).Children(func() {
						ui.Column(c).FillWidth().Padding(12, 14).Radius(10).Background(pal.SubtleBg).Border(1, pal.SubtleBorder).Children(func() {
							ui.Text(c, logText).FontSize(11.5).Font("monospace").TextColor(pal.TextPrimary)
						})
					})
				}).Width(820).MaxHeight(596).Gap(12).Modal().
					Shadow(0, 20, 50, -8, ui.RGBA(0, 0, 0, 0.45))
			})
	})
}

func (m *MainUI) renderActionPromptOverlay(c *ui.Context, pal Palette, prompt *core.UserActionPrompt) {
	if prompt == nil {
		return
	}
	ui.Overlay(c, func() {
		ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).
			Background(ui.RGBA(0, 0, 0, 0.50))

		ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).
			PassThrough().
			Padding(16, 24).
			AlignItems(ui.Center).
			Justify(ui.Center).
			Children(func() {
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
	})
}

func renderActionPromptMessage(c *ui.Context, pal Palette, message string) {
	if !strings.Contains(message, "第 1 步") {
		ui.Text(c, message).FontSize(13.5).TextColor(pal.TextPrimary)
		return
	}
	lines := strings.Split(message, "\n")
	i := 0
	for i < len(lines) {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			i++
			continue
		}
		if strings.HasPrefix(line, "第 ") && strings.Contains(line, "步") {
			var steps []string
			for i < len(lines) {
				s := strings.TrimSpace(lines[i])
				if s == "" {
					i++
					continue
				}
				if strings.HasPrefix(s, "第 ") && strings.Contains(s, "步") {
					steps = append(steps, s)
					i++
				} else {
					break
				}
			}
			ui.Column(c).FillWidth().Padding(12, 14).Radius(10).
				Background(pal.RecessedBg).
				Border(1, pal.RecessedBorder).
				Gap(7).Children(func() {
				for _, step := range steps {
					ui.Text(c, step).FontSize(13).FontWeight(500).TextColor(pal.TextPrimary)
				}
			})
			continue
		}
		var block []string
		for i < len(lines) {
			s := strings.TrimSpace(lines[i])
			if s == "" {
				i++
				continue
			}
			if strings.HasPrefix(s, "第 ") && strings.Contains(s, "步") {
				break
			}
			block = append(block, s)
			i++
		}
		if len(block) > 0 {
			ui.Text(c, strings.Join(block, "\n")).FontSize(13).TextColor(pal.TextMuted)
		}
	}
}

func (m *MainUI) centeredWorkbench(c *ui.Context, fn func()) {
	ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(920).Gap(16).Children(fn)
	})
}

// MARK: - Top Mole-Style Floating Capsule Bar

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
			accPill := ui.Row(c).Gap(7).Padding(6, 12).Radius(999).
				AlignItems(ui.Center).
				Cursor(ui.CursorPointer)
			accBg := pal.SubtleBg
			if accPill.Hovered() {
				accBg = pal.SubtleHoverBg
			}
			accPill.Background(accBg).
				OnClick(func() {
					for i, a := range accounts {
						if a.ID == selAcc.ID {
							next := accounts[(i+1)%len(accounts)]
							m.Svc.SelectAccount(next.ID)
							break
						}
					}
				}).Children(func() {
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
		pill := ui.Row(c).Gap(6).Padding(6, 12).Radius(999).
			AlignItems(ui.Center).
			Cursor(ui.CursorPointer)
		if pillHighlight != nil {
			alpha := float32(0.14)
			if pill.Hovered() {
				alpha = 0.22
			}
			pill.Background(WithAlpha(*pillHighlight, alpha))
		} else {
			bg := pal.SubtleBg
			if pill.Hovered() {
				bg = pal.SubtleHoverBg
			}
			pill.Background(bg)
		}
		pill.OnClick(pillClick).Children(func() {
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
	if !vs.CLIInstalled {
		c := pal.Coral
		return &c, "需安装 Colab CLI", &c, func() { m.Svc.ReopenOnboarding() }
	}
	if vs.UpdateInstalling {
		e := pal.Emerald
		return &e, "正在重启更新…", &e, func() {}
	}
	if vs.UpdateReady {
		e := pal.Emerald
		return &e, "重启以安装更新", &e, func() { m.Svc.RequestInstallUpdate() }
	}
	if vs.UpdateStaging {
		a := pal.Amber
		lbl := "准备更新…"
		if vs.UpdateProgress > 0.05 && vs.UpdateProgress < 0.99 {
			lbl = fmt.Sprintf("准备更新 %.0f%%", vs.UpdateProgress*100)
		}
		return &a, lbl, nil, func() { m.Svc.RequestInstallUpdate() }
	}
	if vs.UpdateChecking {
		mCol := pal.TextMuted
		return &mCol, "检查更新…", nil, func() {}
	}
	if vs.AvailableUpdate != nil {
		a := pal.Amber
		if vs.UpdateManualRequired {
			return &a, fmt.Sprintf("有新版 v%s", vs.AvailableUpdate.Version), &a, func() { m.Svc.RequestInstallUpdate() }
		}
		return &a, fmt.Sprintf("升级 v%s", vs.AvailableUpdate.Version), &a, func() { m.Svc.RequestInstallUpdate() }
	}
	return nil, "v" + app.AppVersion, nil, func() { go m.Svc.CheckForUpdates(true) }
}

func drawBannerSemanticBar(p *ui.Painter, r ui.Rect, col ui.Color) {
	h := max(float32(16), r.H-16)
	p.Fill(ui.Rect{X: r.X + 4, Y: r.Y + (r.H-h)/2, W: 4, H: h}, col, 2)
}

// MARK: - Tab 1: Mole-Style 3x2 Zero-Duplication Bento Status Dashboard + Conditional Live Session Table

func (m *MainUI) renderStatusPage(c *ui.Context, pal Palette) {
	vs := m.Svc.ViewState()
	if !vs.CLIInstalled {
		ui.Row(c).FillWidth().Padding(14, 16, 14, 18).Radius(14).
			Background(WithAlpha(pal.Amber, 0.10)).
			Border(1, WithAlpha(pal.Amber, 0.30)).
			InsetShadow(0, 1, 0, 0, pal.CardInnerTopLight).
			DrawOver(func(p *ui.Painter, r ui.Rect) {
				drawBannerSemanticBar(p, r, pal.Amber)
			}).
			AlignItems(ui.Center).Gap(12).Children(func() {
			DrawPrecisionLED(c, pal.Amber, 12)
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "未检测到可用的官方 google-colab-cli").FontSize(13.5).FontWeight(600).TextColor(pal.TextPrimary)
				detail := "打开开箱体检向导即可一键安装并绑定你的 Google Colab 账号。"
				if vs.EnvReport.ColabBrokenReason != "" {
					detail = vs.EnvReport.ColabBrokenReason
				}
				ui.Text(c, detail).FontSize(12).TextColor(pal.TextMuted)
			})
			PillButton(c, pal, "打开一键安装向导", true, false, func() {
				m.Svc.ReopenOnboarding()
			})
		})
	}

	acc, hasAcc := m.Svc.SelectedAccount()
	if !hasAcc {
		SectionCard(c, pal, "", "", func() {
			ui.Column(c).FillWidth().Padding(32, 16).AlignItems(ui.Center).Gap(12).Children(func() {
				if appIconBitmap != nil {
					ui.Image(c, appIconBitmap).Width(60).Height(60).Radius(15).Clip()
				}
				ui.Text(c, "尚未绑定 Google Colab 账号").FontSize(20).Bold().TextColor(pal.TextPrimary)
				ui.Text(c, "完成一键环境体检与官方 OAuth2 授权，即可在这里实时监控点数与云端 GPU。").FontSize(13.5).TextColor(pal.TextMuted)
				ui.Row(c).Gap(10).Padding(6, 0, 0, 0).Children(func() {
					PillButton(c, pal, "打开开箱引导向导", true, false, func() {
						m.Svc.ReopenOnboarding()
					})
					PillButton(c, pal, "前往账号页手动添加", false, false, func() {
						m.Svc.SetSection(app.SectionAccounts)
					})
				})
			})
		})
		return
	}

	rt := m.Svc.StateFor(acc.ID)

	// Active queue, rate-limit cooldown, or actionable error banner (always plain Chinese with clear recovery)
	if rt.Phase.IsQueuing() {
		countdown := "正在按顺位尝试拿卡…"
		if rt.Phase.Detail != "" {
			countdown = rt.Phase.Detail
		}
		if rt.Phase.NextRetryAt != nil {
			rem := max(0, int(math.Ceil(time.Until(*rt.Phase.NextRetryAt).Seconds())))
			countdown = fmt.Sprintf("暂未有货，%02d:%02d 后自动再试下一轮", rem/60, rem%60)
		}
		headline := fmt.Sprintf("自动排队抢卡中 · 第 %d/%d 轮（%s）· %s", rt.Phase.QueueAttempt, rt.Phase.QueueMax, rt.Phase.TargetsSummary, countdown)
		subline := "可以关掉或切走窗口去忙别的，菜单栏或系统托盘会实时显示进度，抢到/装好或未抢到都会弹窗响铃通知你。"
		if rt.Phase.QueuePersistent {
			maxH := rt.Phase.QueueMaxHours
			if maxH <= 0 {
				maxH = acc.QueuePersistentMaxHours
				if maxH <= 0 {
					maxH = 8
				}
			}
			headline = fmt.Sprintf("持续守候抢卡中 · 守候 第 %d 轮（上限 %dh）· %s · %s", rt.Phase.QueueAttempt, maxH, rt.Phase.TargetsSummary, countdown)
			subline = "前 2 轮自动冲刺（30–90 秒），第 3 轮后 90–180 秒，第 4 轮起每 4–6 分钟低频守候；遇限流立刻保护停机，抢到后自动开启闲置关机并响铃通知你。"
		}
		ui.Row(c).FillWidth().Padding(11, 14, 11, 18).Radius(14).
			Background(WithAlpha(pal.Amber, 0.11)).
			Border(1, WithAlpha(pal.Amber, 0.30)).
			InsetShadow(0, 1, 0, 0, pal.CardInnerTopLight).
			DrawOver(func(p *ui.Painter, r ui.Rect) {
				drawBannerSemanticBar(p, r, pal.Amber)
			}).
			AlignItems(ui.Center).Gap(10).Children(func() {
			DrawPrecisionLED(c, pal.Amber, 12)
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, headline).
					FontSize(13).FontWeight(500).FontFeatures("tnum").TextColor(pal.TextPrimary)
				ui.Text(c, subline).
					FontSize(11.5).TextColor(pal.TextMuted)
			})
			if !rt.QueueInFlight {
				SmallActionButton(c, pal, "去网页试试", nil, false, func() {
					m.Svc.OpenColabWebForAccount(acc.ID)
				})
			}
			if !rt.Phase.QueuePersistent && !acc.QueuePersistentMode {
				SmallActionButton(c, pal, "切持续守候", &pal.Amber, false, func() {
					cp := acc
					cp.QueuePersistentMode = true
					if cp.QueuePersistentMaxHours <= 0 {
						cp.QueuePersistentMaxHours = 8
					}
					if !cp.AutoShutdownEnabled {
						cp.AutoShutdownEnabled = true
					}
					m.Svc.UpdateAccount(cp)
					m.Svc.ShowToast(fmt.Sprintf("已切为持续守候，下轮起将延续至 %d 小时（无需取消重来）", cp.QueuePersistentMaxHours))
				})
			}
		})
	} else if rt.QueueCircuitBreakTill != nil && rt.QueueCircuitBreakTill.After(time.Now()) {
		remMin := max(1, int(math.Ceil(time.Until(*rt.QueueCircuitBreakTill).Minutes())))
		isRealRateLimit := rt.LastRateLimitCode == "429" || rt.LastRateLimitCode == "ABUSE_BLOCK"
		title := rt.LastErrorTitle
		if title == "" {
			title = "Google 提示请求偏频繁，先歇一会儿保护账号"
		}
		detail := rt.LastError
		if detail == "" {
			detail = fmt.Sprintf("为保护账号安全，将在约 %d 分钟后自动恢复可申请状态。", remMin)
		} else {
			detail = fmt.Sprintf("%s（还剩约 %d 分钟）", detail, remMin)
		}
		ui.Column(c).FillWidth().Padding(12, 14, 12, 18).Gap(8).Radius(14).
			Background(WithAlpha(pal.Coral, 0.10)).
			Border(1, WithAlpha(pal.Coral, 0.30)).
			InsetShadow(0, 1, 0, 0, pal.CardInnerTopLight).
			DrawOver(func(p *ui.Painter, r ui.Rect) {
				drawBannerSemanticBar(p, r, pal.Coral)
			}).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				DrawPrecisionLED(c, pal.Coral, 12)
				ui.Column(c).Grow(1).Gap(2).Children(func() {
					ui.Text(c, title).FontSize(13.5).FontWeight(600).TextColor(pal.TextPrimary)
					ui.Text(c, detail).FontSize(12).TextColor(pal.TextMuted)
				})
				if rt.LastErrorRaw != "" {
					lbl := "查看详情"
					if m.ShowErrorRaw {
						lbl = "收起详情"
					}
					SmallActionButton(c, pal, lbl, nil, false, func() {
						m.ShowErrorRaw = !m.ShowErrorRaw
					})
				}
				if !isRealRateLimit {
					SmallActionButton(c, pal, "解除等待", &pal.Amber, false, func() {
						m.Svc.ClearCooldown(acc.ID)
					})
				}
			})
			if m.ShowErrorRaw && rt.LastErrorRaw != "" {
				ui.Text(c, "原始反馈："+rt.LastErrorRaw).FontSize(11.5).Font("monospace").TextColor(pal.TextMuted)
			}
		})
	} else if rt.LastError != "" && !rt.Phase.IsRunning() {
		title := rt.LastErrorTitle
		if title == "" {
			title = "刚才这次申请没成功"
		}
		ui.Column(c).FillWidth().Padding(12, 14, 12, 18).Gap(8).Radius(14).
			Background(WithAlpha(pal.Amber, 0.10)).
			Border(1, WithAlpha(pal.Amber, 0.30)).
			InsetShadow(0, 1, 0, 0, pal.CardInnerTopLight).
			DrawOver(func(p *ui.Painter, r ui.Rect) {
				drawBannerSemanticBar(p, r, pal.Amber)
			}).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				DrawPrecisionLED(c, pal.Amber, 12)
				ui.Column(c).Grow(1).Gap(2).Children(func() {
					ui.Text(c, title).FontSize(13.5).FontWeight(600).TextColor(pal.TextPrimary)
					ui.Text(c, rt.LastError).FontSize(12).TextColor(pal.TextMuted)
				})
				if rt.LastErrorRaw != "" {
					lbl := "详情"
					if m.ShowErrorRaw {
						lbl = "收起"
					}
					SmallActionButton(c, pal, lbl, nil, false, func() {
						m.ShowErrorRaw = !m.ShowErrorRaw
					})
				}
				switch rt.LastErrorAction {
				case "stop_existing":
					SmallActionButton(c, pal, "停掉本号旧机器", &pal.Coral, false, func() {
						go m.Svc.StopAccountManagedSessions(acc.ID)
					})
				case "reauth":
					SmallActionButton(c, pal, "去重新授权", &pal.Amber, false, func() {
						m.Svc.SetSection(app.SectionAccounts)
					})
				case "reconcile":
					SmallActionButton(c, pal, "立即核对状态", &pal.Amber, !vs.CLIInstalled, func() {
						go m.Svc.ReconcilePendingProvision(acc.ID)
					})
					SmallActionButton(c, pal, "打开 Colab 网页", nil, false, func() {
						m.Svc.OpenColabWebForAccount(acc.ID)
					})
				case "open_colab_web":
					SmallActionButton(c, pal, "打开 Colab 网页", &pal.Amber, false, func() {
						m.Svc.OpenColabWebForAccount(acc.ID)
					})
					SmallActionButton(c, pal, "立即刷新", nil, !vs.CLIInstalled, func() {
						m.Svc.RefreshAccount(acc.ID, true, true)
					})
				case "open_settings":
					SmallActionButton(c, pal, "去设置检查代理", &pal.Amber, false, func() {
						m.ShowAdvancedSettings = true
						m.Svc.SetSection(app.SectionSettings)
					})
				default:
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
							cp := acc
							cp.QueuePersistentMode = true
							m.Svc.UpdateAccount(cp)
							m.Svc.DeployNow(acc.ID)
						})
					}
					SmallActionButton(c, pal, "直接重试", &pal.Amber, !vs.CLIInstalled, func() {
						m.Svc.DeployNow(acc.ID)
					})
				}
				if !rt.PendingProvisionCheck {
					SmallActionButton(c, pal, "✕", nil, false, func() {
						m.Svc.ClearAccountError(acc.ID)
					})
				}
			})
			if m.ShowErrorRaw && rt.LastErrorRaw != "" {
				ui.Text(c, "原始反馈："+rt.LastErrorRaw).FontSize(11.5).Font("monospace").TextColor(pal.TextMuted)
			}
		})
	} else if rt.Phase.IsRunning() && rt.DeployFailed {
		errDetail := rt.DeployError
		if errDetail == "" {
			errDetail = "请查看云端日志定位具体失败原因后重试。"
		}
		isVRAMBlocked := strings.Contains(errDetail, "爆显存") || strings.Contains(errDetail, "不足以运行")
		isVRAMUnknown := strings.Contains(errDetail, "未能确认")
		ui.Row(c).FillWidth().Padding(11, 14, 11, 18).Radius(14).
			Background(WithAlpha(pal.Coral, 0.11)).
			Border(1, WithAlpha(pal.Coral, 0.32)).
			InsetShadow(0, 1, 0, 0, pal.CardInnerTopLight).
			DrawOver(func(p *ui.Painter, r ui.Rect) {
				drawBannerSemanticBar(p, r, pal.Coral)
			}).
			AlignItems(ui.Center).Gap(10).Children(func() {
			DrawPrecisionLED(c, pal.Coral, 12)
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				bannerTitle := "云端自动部署中断"
				if isVRAMBlocked {
					if isVRAMUnknown {
						bannerTitle = "未能确认 A100 显存大小，已暂停部署 31B 原版"
					} else {
						bannerTitle = "当前 A100 显存不足以运行 31B 原版，已暂停部署"
					}
				}
				ui.Text(c, bannerTitle).FontSize(13.5).FontWeight(600).TextColor(pal.TextPrimary)
				ui.Text(c, errDetail).FontSize(12).TextColor(pal.TextMuted).MaxLines(2).Ellipsis("…")
			})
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
		})
	} else if rt.Phase.IsRunning() && !rt.ServerHealthy && !rt.DeployRunning {
		if hasWarn, warnMsg := rt.HasVRAMWarningForRecipe(acc); hasWarn {
			ui.Row(c).FillWidth().Padding(11, 14, 11, 18).Radius(14).
				Background(WithAlpha(pal.Amber, 0.11)).
				Border(1, WithAlpha(pal.Amber, 0.30)).
				InsetShadow(0, 1, 0, 0, pal.CardInnerTopLight).
				DrawOver(func(p *ui.Painter, r ui.Rect) {
					drawBannerSemanticBar(p, r, pal.Amber)
				}).
				AlignItems(ui.Center).Gap(10).Children(func() {
				DrawPrecisionLED(c, pal.Amber, 12)
				ui.Column(c).Grow(1).Gap(2).Children(func() {
					ui.Text(c, "当前显卡显存与所选视频模型不匹配").FontSize(13.5).FontWeight(600).TextColor(pal.TextPrimary)
					ui.Text(c, warnMsg).FontSize(12).TextColor(pal.TextMuted)
				})
				SmallActionButton(c, pal, "改用轻量 GGUF", &pal.Amber, false, func() {
					cp := acc
					cp.H3Variant = core.H3VariantFlashGGUF
					m.Svc.UpdateAccount(cp)
					m.Svc.ShowToast("已切为 H3 Flash 轻量 (GGUF)，点「立即部署」即可开始安装")
				})
				SmallActionButton(c, pal, "调整方案", nil, false, func() {
					m.ShowHomeOptions = true
				})
			})
		}
	} else if !rt.Phase.IsRunning() && !rt.Phase.IsQueuing() && rt.LastUnexpectedStopMsg != "" {
		ui.Row(c).FillWidth().Padding(11, 14, 11, 18).Radius(14).
			Background(WithAlpha(pal.Amber, 0.11)).
			Border(1, WithAlpha(pal.Amber, 0.32)).
			InsetShadow(0, 1, 0, 0, pal.CardInnerTopLight).
			DrawOver(func(p *ui.Painter, r ui.Rect) {
				drawBannerSemanticBar(p, r, pal.Amber)
			}).
			AlignItems(ui.Center).Gap(10).Children(func() {
			DrawPrecisionLED(c, pal.Amber, 12)
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, "上次云端机器已被 Google 自动回收停机").FontSize(13.5).FontWeight(600).TextColor(pal.TextPrimary)
				ui.Text(c, rt.LastUnexpectedStopMsg).FontSize(12).TextColor(pal.TextMuted).MaxLines(2).Ellipsis("…")
			})
			SmallActionButton(c, pal, "查看记录", nil, false, func() {
				m.Svc.SetSection(app.SectionHistory)
			})
			SmallActionButton(c, pal, "✕", nil, false, func() {
				m.Svc.ClearUnexpectedStopNotice(acc.ID)
			})
		})
	}

	// Concept C: Unified 4x2 Frosted Bento Matrix (Top Row: Monitoring + Hero Power Orb; Bottom Row: Controls)
	ui.Grid(c).FillWidth().ColumnTracks(ui.Fr(1), ui.Fr(1), ui.Fr(1), ui.Fr(1)).Gap(12).Children(func() {
		m.bentoPowerHero(c, pal, acc, rt)
		m.bentoGPULoad(c, pal, acc, rt)
		m.bentoVRAMUsage(c, pal, acc, rt)
		m.bentoBillingCU(c, pal, acc, rt)
		m.bentoWorkloadOutput(c, pal, acc, rt)
		m.bentoCurrentTask(c, pal, acc, rt)
		m.bentoStrategy(c, pal, acc)
		m.bentoIdleWatchdog(c, pal, acc, rt)
	})

	// Unified Borderless Minimal Accounts & Running Cloud Machines List (hidden when single-account & 0 running)
	m.renderAccountsAndMachinesTable(c, pal, acc)
}
