package uiapp

import (
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/LJMStark/Colab-Tools/internal/app"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/integrations"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// MARK: - Reusable Power-User Subpanel: Smart Strategy Protection & Custom GPU Priority
// Embedded inside the Home options drawer.

func (m *MainUI) renderSmartStrategyDetails(c *ui.Context, pal Palette, acc core.AccountProfile) {
	isH3Orig := !acc.EnableLLMModule && acc.DeployRecipe == core.RecipeH3Video && acc.H3Variant == core.H3VariantOriginal
	fbOn, fbRounds, fbTarget := core.EffectiveFallback(acc)

	var note string
	var noteCol ui.Color = pal.TextMuted
	switch {
	case acc.EnableGPUOverrides && len(acc.GPUOverrides) > 0:
		note = fmt.Sprintf("已开启按显卡切换配置（%d 条规则），开机后将按实测显卡规格自动加载对应方案，未指定显卡沿用默认配置。", len(acc.GPUOverrides))
		noteCol = pal.Amber
	case isH3Orig && !fbOn:
		note = "显存保护已开启：H3 原版 (31B) 仅抢高显存大卡，不会自动降级到 L4；如需 L4 保底自动切轻量版，可在下方「按抢到的显卡切换配置」添加规则。"
	case isH3Orig && fbOn:
		note = fmt.Sprintf("已允许跨模型保底：前 %d 轮主攻大卡，第 %d 轮起自动加入 %s 保底并按对应显卡规则部署。", fbRounds, fbRounds+1, fbTarget.ShortChipLabel())
		noteCol = pal.Amber
	case fbOn:
		note = fmt.Sprintf("已启用安全保底：前 %d 轮主攻大卡，第 %d 轮起自动加入 %s 保底。", fbRounds, fbRounds+1, fbTarget.ShortChipLabel())
	default:
		note = "当前方案已按显存需求自动匹配稳妥顺位，不会误开不兼容显卡。"
	}

	ui.Row(c).FillWidth().Padding(8, 12).Radius(9).Background(pal.SubtleBg).AlignItems(ui.Center).Gap(8).Children(func() {
		DrawPrecisionLED(c, pal.Amber, 10)
		ui.Text(c, note).FontSize(12).TextColor(noteCol).Grow(1)
	})
}

func (m *MainUI) renderCustomGPUStrategyDetails(c *ui.Context, pal Palette, acc core.AccountProfile) {
	queueables := acc.EffectiveQueueableAccelerators()
	targets := core.SanitizedQueueTargetsWithAllowed(acc.QueueTargets, queueables)
	ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
		ui.Text(c, "点击卡片勾选目标显卡，用 ↑ ↓ 调整尝试顺位").FontSize(12).TextColor(pal.TextMuted)
		ui.Spacer(c)
		Badge(c, pal, "顺位 "+core.QueueTargetsSummary(targets), &pal.Amber)
	})

	ui.Grid(c).FillWidth().ColumnTracks(ui.Fr(1), ui.Fr(1)).Gap(10).Children(func() {
		for _, hw := range queueables {
			pos := slices.Index(targets, hw)
			selected := pos >= 0
			bg, border := pal.SubtleBg, pal.SubtleBorder
			if selected {
				bg, border = WithAlpha(pal.Amber, 0.13), WithAlpha(pal.Amber, 0.55)
			}
			ui.Row(c).FillWidth().Padding(10, 12).Radius(11).Background(bg).Border(1, border).AlignItems(ui.Center).Gap(10).OnClick(func() {
				m.updateAccount(acc, func(cp *core.AccountProfile) {
					cur := core.SanitizedQueueTargetsWithAllowed(cp.QueueTargets, cp.EffectiveQueueableAccelerators())
					if idx := slices.Index(cur, hw); idx >= 0 {
						if len(cur) > 1 {
							cur = append(cur[:idx], cur[idx+1:]...)
						}
					} else {
						cur = append(cur, hw)
					}
					cp.QueueTargets = cur
				})
			}).Children(func() {
				badgeBg := pal.SubtleBg
				if selected {
					badgeBg = pal.Amber
				}
				ui.Row(c).Width(26).Height(24).Radius(7).Background(badgeBg).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
					if selected {
						ui.Textf(c, "#%d", pos+1).FontSize(11.5).Bold().FontFeatures("tnum").TextColor(pal.PrimaryBtnFg)
					} else {
						ui.Text(c, "+").FontSize(13.5).FontWeight(600).TextColor(pal.TextMuted)
					}
				})

				ui.Column(c).Grow(1).Gap(2).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, hw.ShortChipLabel()).FontSize(13).FontWeight(600).TextColor(pal.TextPrimary)
						if role := hw.RoleTag(); role != "" {
							Badge(c, pal, role, nil)
						}
					})
					ui.Text(c, hw.SpecSubtitle()).FontSize(11).TextColor(pal.TextMuted)
				})

				if selected && len(targets) > 1 {
					swapBtn := func(label string, other int) {
						SmallActionButton(c, pal, label, nil, false, func() {
							m.updateAccount(acc, func(cp *core.AccountProfile) {
								cur := slices.Clone(targets)
								cur[other], cur[pos] = cur[pos], cur[other]
								cp.QueueTargets = cur
							})
						})
					}
					ui.Row(c).Gap(4).Shrink(0).Children(func() {
						if pos > 0 {
							swapBtn("↑", pos-1)
						}
						if pos < len(targets)-1 {
							swapBtn("↓", pos+1)
						}
					})
				}
			})
		}
	})

	if acc.SupportsHighMem() {
		hm := acc.HighMem
		if ui.Checkbox(c, &hm, "申请时同时请求高内存形态 (High-RAM · 作用于 G4 / H100 / T4)").Clicked() || hm != acc.HighMem {
			m.updateAccount(acc, func(cp *core.AccountProfile) { cp.HighMem = hm })
		}
	}

	ui.Box(c).FillWidth().Height(1).Background(pal.Divider)

	// Two-Stage Auto-Fallback
	settingSwitchRow(c, pal,
		"两阶段保底（前几轮只抢主力卡，拿不到再加保底卡）",
		"既不错过稀缺大卡，也避免一直空等",
		13, 600, 11.5, 0, false, acc.QueueFallbackEnabled,
		func(v bool) { m.updateAccount(acc, func(cp *core.AccountProfile) { cp.QueueFallbackEnabled = v }) },
	)

	if acc.QueueFallbackEnabled {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "前").FontSize(12.5).TextColor(pal.TextMuted)
				for _, r := range []int{1, 2, 3, 4} {
					var tint *ui.Color
					if acc.QueueFallbackAfterRounds == r {
						tint = &pal.Amber
					}
					SmallActionButton(c, pal, fmt.Sprintf("%d轮", r), tint, false, func() {
						m.updateAccount(acc, func(cp *core.AccountProfile) { cp.QueueFallbackAfterRounds = r })
					})
				}
				ui.Text(c, "未抢到后加入保底显卡：").FontSize(12.5).TextColor(pal.TextMuted)
			})
			ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				for _, cand := range core.EligibleFallbackTargetsWithAllowed(acc.QueueTargets, queueables) {
					var tint *ui.Color
					if acc.QueueFallbackTarget == cand {
						tint = &pal.Emerald
					}
					SmallActionButton(c, pal, cand.ShortChipLabel(), tint, false, func() {
						m.updateAccount(acc, func(cp *core.AccountProfile) { cp.QueueFallbackTarget = cand })
					})
				}
			})
		})
	}
}

func (m *MainUI) renderPersistentQueueSection(c *ui.Context, pal Palette, acc core.AccountProfile) {
	persistentOn := acc.QueuePersistentMode
	var extraSub func()
	if acc.UseGoogleDrive {
		extraSub = func() {
			ui.Text(c, "提醒：已勾选挂 Google Drive，抢到卡后需在 90 秒内点浏览器「允许」；若人不在电脑前，超时会自动切纯云端继续跑（记得手动下成片）。").FontSize(11.5).TextColor(pal.Amber)
		}
	}
	settingRow(c, pal,
		"抢不到就持续守候（低频挂机，最长 8 小时）",
		"前 2 轮自动冲刺（30–90 秒），第 4 轮起每 4–6 分钟探一次；遇限流立刻保护停机，抢到自动开启闲置关机",
		13, 600, 11.5, 10,
		func() { m.setPersistentQueueMode(acc, !acc.QueuePersistentMode) },
		extraSub,
		func() {
			if ui.Switch(c, &persistentOn).Clicked() || persistentOn != acc.QueuePersistentMode {
				m.setPersistentQueueMode(acc, persistentOn)
			}
		},
	)
}

func (m *MainUI) renderClientSyncRow(c *ui.Context, pal Palette, acc core.AccountProfile, rt core.AccountRuntimeState, name, subtitle string, singleLineSub, installed, synced, enabled bool, setEnabled func(*core.AccountProfile, bool)) {
	cur := enabled
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
		ui.Column(c).Grow(1).Gap(2).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, name).FontSize(13.5).FontWeight(600).TextColor(pal.TextPrimary)
				if installed {
					Badge(c, pal, "已检测到", &pal.Emerald)
				}
				if synced {
					Badge(c, pal, "已同步", &pal.Sky)
				}
			})
			sub := ui.Text(c, subtitle).FontSize(11.5).TextColor(pal.TextMuted)
			if singleLineSub {
				sub.MaxLines(1).Ellipsis("…")
			}
		})
		SmallActionButton(c, pal, "立即同步", nil, rt.PublicURL == "", func() {
			m.updateAccount(acc, func(cp *core.AccountProfile) { setEnabled(cp, true) })
			go m.Svc.SyncAllEnabledClients(acc.ID, false)
		})
		if ui.Switch(c, &cur).Clicked() || cur != enabled {
			m.updateAccount(acc, func(cp *core.AccountProfile) { setEnabled(cp, cur) })
		}
	})
}

func labeledRow(c *ui.Context, pal Palette, label string, labelW, labelSize, gap float32, content func()) {
	ui.Row(c).FillWidth().Gap(gap).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(labelSize).TextColor(pal.TextMuted).Width(labelW)
		content()
	})
}

func (m *MainUI) runOAuthTask(work func() (applyLocked func(), err error), afterUnlock func(err error)) {
	m.formMu.Lock()
	m.NewAccWorking = true
	m.NewAccError = ""
	m.formMu.Unlock()
	go func() {
		applyLocked, err := work()
		m.formMu.Lock()
		m.NewAccWorking = false
		if err != nil {
			m.NewAccError = err.Error()
		} else if applyLocked != nil {
			applyLocked()
		}
		m.formMu.Unlock()
		if afterUnlock != nil {
			afterUnlock(err)
		}
	}()
}

// MARK: - Contextual LLM Integrations Panel (Shown ONLY when user picks "大模型代理")

func (m *MainUI) renderIntegrationsPanel(c *ui.Context, pal Palette, acc core.AccountProfile, rt core.AccountRuntimeState) {
	det := m.Svc.ViewState().ClientDetection
	ids := integrations.IdentifiersForAccount(acc.ID)

	SectionCard(c, pal, "编程工具接入（开机后自动安全同步，不改你原本的官方订阅）", "", func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "勾选你平时用的工具，大模型开机后自动写入待机渠道（写前 0600 备份、不存明文密钥）。").FontSize(12).TextColor(pal.TextMuted).Grow(1)
			ActionBtn(c, pal, "重新检测", nil, "refresh", false, false, func() {
				m.Svc.RefreshClientDetection()
				m.Svc.ShowToast("已完成本机编程工具探测")
			})
		})

		m.renderClientSyncRow(c, pal, acc, rt, "CC Switch",
			"写入独立待机渠道，不影响你当前激活的官方订阅", false,
			det.CCSwitchInstalled, rt.CCSwitchSynced, acc.AutoSyncCCSwitch,
			func(cp *core.AccountProfile, v bool) { cp.AutoSyncCCSwitch = v },
		)

		if acc.AutoSyncCCSwitch {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, "渠道名称").FontSize(12.5).TextColor(pal.TextMuted)
				ui.TextInput(c, &m.CCSwitchNameDraft).Width(260).Placeholder("Colab Qwen3.8-27B")
				SmallActionButton(c, pal, "保存", nil, false, func() {
					if name := strings.TrimSpace(m.CCSwitchNameDraft); name != "" {
						m.updateAccount(acc, func(cp *core.AccountProfile) { cp.CCSwitchName = name })
						m.Svc.ShowToast("已保存渠道名称")
					}
				})
			})
		}

		ui.Box(c).FillWidth().Height(1).Background(pal.Divider)

		m.renderClientSyncRow(c, pal, acc, rt, "OpenCode",
			fmt.Sprintf("合并写入 opencode.json（通过环境变量 %s 引用密钥）", ids.EnvKey), true,
			det.OpenCodeInstalled, rt.OpenCodeSynced, acc.AutoSyncOpenCode,
			func(cp *core.AccountProfile, v bool) { cp.AutoSyncOpenCode = v },
		)

		ui.Box(c).FillWidth().Height(1).Background(pal.Divider)

		m.renderClientSyncRow(c, pal, acc, rt, "Codex CLI",
			"写入独立托管区块到 ~/.codex/config.toml（仅 env_key，不动官方默认）", false,
			det.CodexInstalled, rt.CodexSynced, acc.AutoSyncCodex,
			func(cp *core.AccountProfile, v bool) { cp.AutoSyncCodex = v },
		)

		ui.Box(c).FillWidth().Height(1).Background(pal.Divider)

		// Claude Code + Universal Copy Hub
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "Claude Code / 通用复制（Cherry Studio · Cursor · Cline）").FontSize(13.5).FontWeight(600).TextColor(pal.TextPrimary)
					if det.ClaudeCodeInstalled {
						Badge(c, pal, "Claude 已检测", &pal.Emerald)
					}
				})
				ui.Text(c, "可直接安全拉起 Claude 终端，或复制 OpenAI / Anthropic 配置模板").FontSize(11.5).TextColor(pal.TextMuted)
			})
			SmallActionButton(c, pal, ">_ 拉起 Claude", nil, rt.PublicURL == "", func() {
				m.Svc.LaunchClaudeTerminal(acc.ID)
			})
		})

		online := rt.PublicURL != ""
		displayURL := rt.PublicURL
		if displayURL == "" {
			displayURL = "https://<your-colab-endpoint>.trycloudflare.com"
		}
		safeEnv := integrations.ExportEnvSnippet(m.SelectedCopyProto, displayURL, rt.ModelAlias, "", ids.EnvKey, false)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			for _, proto := range []integrations.CopyProtocolKind{integrations.ProtocolOpenAI, integrations.ProtocolAnthropic} {
				var tint *ui.Color
				if m.SelectedCopyProto == proto {
					tint = &pal.Sky
				}
				SmallActionButton(c, pal, string(proto), tint, false, func() {
					m.SelectedCopyProto = proto
				})
			}
			ui.Spacer(c)
			SmallActionButton(c, pal, "复制安全模板", nil, false, func() {
				m.Svc.CopyToClipboard(safeEnv, "环境变量安全模板")
			})
			SmallActionButton(c, pal, "复制 JSON", nil, false, func() {
				js := integrations.ExportJSONSnippet(m.SelectedCopyProto, displayURL, rt.ModelAlias, "", ids.EnvKey, false)
				m.Svc.CopyToClipboard(js, "JSON 安全模板")
			})
			SmallActionButton(c, pal, "复制含真实密钥", &pal.Amber, !online, func() {
				key, _ := m.Svc.Vault.LoadLLMAPIKey(acc.ID)
				if key == "" {
					m.Svc.ShowToast("当前账号尚未拉取到真实 API Key")
					return
				}
				raw := integrations.ExportEnvSnippet(m.SelectedCopyProto, rt.PublicURL, rt.ModelAlias, key, ids.EnvKey, true)
				m.Svc.CopyToClipboard(raw, "含真实密钥配置（请注意妥善保管）")
			})
		})
	})
}

// MARK: - Tab 2: Clean Multi-Account Manager & Official OAuth2 Binding

func (m *MainUI) renderAccountsPage(c *ui.Context, pal Palette) {
	vs := m.Svc.ViewState()
	ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).Gap(4).Children(func() {
			ui.Text(c, "账号").FontSize(22).Bold().TextColor(pal.TextPrimary)
			ui.Text(c, "账号凭证加密保存在本机系统凭据库中，每个账号独立计费。").FontSize(13).TextColor(pal.TextMuted)
		})
		PillButton(c, pal, "+ 绑定新账号", true, !vs.CLIInstalled, func() {
			m.ShowAddAccPanel = !m.ShowAddAccPanel
		})
	})

	if m.ShowAddAccPanel {
		SectionCard(c, pal, "通过 Google 官方 OAuth2 绑定新账号", "", func() {
			ui.Row(c).FillWidth().Padding(8, 12).Radius(9).Background(pal.SubtleBg).AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Text(c, "本机终端若已登录过 google-colab-cli，可直接一键导入：").FontSize(12).TextColor(pal.TextMuted).Grow(1)
				m.importDefaultAccountButton(c, pal, "导入终端已登账号", !vs.CLIInstalled || vs.IsImportingDefault,
					"未检测到终端默认 colab 登录，请按下方步骤完成 Google 官方授权", nil, nil)
			})
			m.renderEmbeddedOAuthBinder(c, pal, func() {
				m.formMu.Lock()
				m.ShowAddAccPanel = false
				m.formMu.Unlock()
			})
		})
	}

	accounts := m.Svc.AccountsSnapshot()
	selAcc, _ := m.Svc.SelectedAccount()
	SectionCard(c, pal, fmt.Sprintf("已绑定账号 (%d)", len(accounts)), "", func() {
		if len(accounts) == 0 {
			ui.Text(c, "还没有绑定账号，点上方「+ 绑定新账号」即可开始（展开后也支持导入终端已登账号）。").FontSize(13).TextColor(pal.TextMuted)
			return
		}
		for idx, acc := range accounts {
			if idx > 0 {
				ui.Box(c).FillWidth().Height(1).Background(pal.Divider)
			}
			rt := m.Svc.StateFor(acc.ID)
			isSel := acc.ID == selAcc.ID
			editingTier := m.EditingTierAccountID == acc.ID

			ui.Column(c).FillWidth().Gap(8).Padding(6, 0).Children(func() {
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					DrawPrecisionLED(c, AccountTagColor(pal, acc.ColorTag), 13)
					ui.Column(c).Grow(1).Gap(2).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, acc.DisplayName).FontSize(14).FontWeight(600).TextColor(pal.TextPrimary)
							StatusPill(c, pal, nil, acc.DisplayTierBadge())
							if isSel {
								StatusPill(c, pal, &pal.Emerald, "当前使用")
							}
						})
						balPart := "点数读取中…"
						if rt.LastUsageFetchAt != nil {
							balPart = fmt.Sprintf("余额 %s CU", core.FormatCU(rt.CUBalance))
						} else if rt.LastError != "" {
							balPart = "点数待刷新"
						}
						ui.Textf(c, "%s · %s · 可用显卡：%s", accountEmailOrFallback(acc), balPart, acc.EligibleCardsSummary()).FontSize(12).TextColor(pal.TextMuted)
					})
					if !isSel {
						SmallActionButton(c, pal, "切换使用", nil, false, func() {
							m.Svc.SelectAccount(acc.ID)
						})
					}
					tierBtn := "会员备注"
					if editingTier {
						tierBtn = "收起"
					}
					SmallActionButton(c, pal, tierBtn, nil, false, func() {
						if editingTier {
							m.EditingTierAccountID = ""
						} else {
							m.EditingTierAccountID = acc.ID
						}
					})
					SmallActionButton(c, pal, "移除", &pal.Coral, false, func() {
						m.Svc.RequestConfirmRemoveAccount(acc.ID)
					})
				})

				// Optional subscription note picker (hardware pool follows Google server-reported eligible cards)
				if editingTier {
					ui.Column(c).FillWidth().Padding(8, 10).Radius(9).Background(pal.SubtleBg).Gap(6).Children(func() {
						ui.Text(c, "会员备注（仅用于展示区分，实际可抢显卡以 Google 返回清单为准）：").FontSize(11.5).TextColor(pal.TextMuted)
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							for _, tierVal := range core.AllSubscriptionTiers {
								var tint *ui.Color
								if acc.TierUserConfirmed && acc.Tier == tierVal {
									tint = &pal.Amber
								}
								SmallActionButton(c, pal, tierVal.ShortBadge(), tint, false, func() {
									m.updateAccount(acc, func(cp *core.AccountProfile) {
										cp.Tier = tierVal
										cp.TierUserConfirmed = true
										if len(cp.EligibleAccelerators) == 0 {
											cp.PreferredAccelerator = tierVal.DefaultAccelerator()
										}
										cp.Sanitize()
									})
									m.EditingTierAccountID = ""
									m.Svc.ShowToast("已更新会员备注为：" + tierVal.DisplayName())
								})
							}
						})
					})
				}
			})
		}
	})
}

func (m *MainUI) renderEmbeddedOAuthBinder(c *ui.Context, pal Palette, onSuccess func()) {
	cliReady := m.Svc.ViewState().CLIInstalled
	m.formMu.Lock()
	working := m.NewAccWorking
	authURL := m.NewAccAuthURL
	errText := m.NewAccError
	m.formMu.Unlock()

	ui.Column(c).FillWidth().Gap(12).Children(func() {
		ui.Column(c).FillWidth().Padding(10, 12).Radius(10).
			Background(pal.RecessedBg).
			Border(1, pal.RecessedBorder).
			Gap(5).Children(func() {
			ui.Text(c, "Google 官方账号授权（3 步完成，绑定后自动识别点数与可用显卡）").FontSize(12.5).FontWeight(600).TextColor(pal.TextPrimary)
			ui.Text(c, "第 1 步：点击下方「打开浏览器完成 Google 官方授权」，将自动拉起浏览器登录页。").FontSize(12).TextColor(pal.TextMuted)
			ui.Text(c, "第 2 步：选择要绑定的 Google Colab 账号并点击「允许」，复制网页最终给出的授权码。").FontSize(12).TextColor(pal.TextMuted)
			ui.Text(c, "第 3 步：把授权码粘贴到下方输入框，点击「完成绑定」即可，无需手选订阅档位。").FontSize(12).TextColor(pal.TextMuted)
		})

		labeledRow(c, pal, "账号备注名", 90, 13, 12, func() {
			ui.TextInput(c, &m.NewAccName).Placeholder("例如：主号 / AI Pro（可留空自动用邮箱前缀）").Grow(1)
		})

		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			PillButton(c, pal, "打开浏览器完成 Google 官方授权", true, working || !cliReady, func() {
				m.runOAuthTask(func() (func(), error) {
					u, err := m.Svc.BeginOAuthFlow()
					return func() { m.NewAccAuthURL = u }, err
				}, func(err error) {
					if err == nil {
						m.Svc.ShowToast("已打开浏览器，授权后请复制授权码粘贴到下方")
					} else if m.Svc.OnUIInvalidate != nil {
						m.Svc.OnUIInvalidate()
					}
				})
			})
			if authURL != "" {
				SmallActionButton(c, pal, "复制授权链接", nil, false, func() {
					m.Svc.CopyToClipboard(authURL, "Google OAuth2 链接")
				})
			}
		})

		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.TextInput(c, &m.NewAccAuthCode).Placeholder("粘贴第 2 步复制的 Google 授权码").Grow(1)
			PillButton(c, pal, "完成绑定", true, working || strings.TrimSpace(m.NewAccAuthCode) == "", func() {
				name, code := m.NewAccName, m.NewAccAuthCode
				m.runOAuthTask(func() (func(), error) {
					err := m.Svc.CompleteOAuthFlow(name, "", code)
					return func() {
						m.NewAccName = ""
						m.NewAccAuthCode = ""
						m.NewAccAuthURL = ""
					}, err
				}, func(err error) {
					if err == nil && onSuccess != nil {
						onSuccess()
					}
					if m.Svc.OnUIInvalidate != nil {
						m.Svc.OnUIInvalidate()
					}
				})
			})
		})

		if errText != "" {
			ui.Text(c, "⚠ "+errText).FontSize(12).TextColor(pal.Coral)
		}
	})
}

// MARK: - Tab 3: Single-Page Clean Settings (Zero Nested Sub-Tabs)

func (m *MainUI) renderSettingsPage(c *ui.Context, pal Palette) {
	vs := m.Svc.ViewState()
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, "设置").FontSize(22).Bold().TextColor(pal.TextPrimary)
		ui.Text(c, "只保留常用系统偏好，模型与显卡在「主页」一步就能选好，修改即时生效。").FontSize(13).TextColor(pal.TextMuted)
	})

	// 1. Common Preferences
	SectionCard(c, pal, "常用偏好", "", func() {
		openAtLogin := false
		if mygo.App.IsReady() {
			openAtLogin = mygo.App.OpenAtLogin()
		}
		settingRow(c, pal, "开机自动启动", "登录电脑后静默常驻菜单栏 / 托盘，方便随时看进度", 13.5, 600, 12, 0, nil, nil, func() {
			if ui.Switch(c, &openAtLogin).Clicked() {
				if mygo.App.IsReady() {
					if err := mygo.App.SetOpenAtLogin(openAtLogin); err != nil {
						m.Svc.ShowToast("设置开机自启失败：" + err.Error())
					} else {
						m.Svc.ShowToast("已更新开机自启设置")
					}
				}
			}
		})

		ui.Box(c).FillWidth().Height(1).Background(pal.Divider)

		settingRow(c, pal, "界面外观", "默认跟随系统深浅色自动切换", 13.5, 600, 12, 0, nil, nil, func() {
			segmentedBar(c, pal, false, func() {
				for _, o := range [][2]string{{"system", "跟随系统"}, {"dark", "深色"}, {"light", "浅色"}} {
					ChipToggle(c, pal, o[1], vs.ThemePreference == o[0], false, func() {
						m.Svc.UpdateSettings(func(s *core.AppSettings) { s.ThemePreference = o[0] })
					})
				}
			})
		})

		ui.Box(c).FillWidth().Height(1).Background(pal.Divider)

		if runtime.GOOS == "darwin" {
			settingRow(c, pal, "顶部菜单栏状态显示", "控制顶部菜单栏图标旁是否显示运行卡数与点数（macOS）", 13.5, 600, 12, 0, nil, nil, func() {
				segmentedBar(c, pal, false, func() {
					cur := vs.StatusBarMode
					if cur == "" {
						cur = core.StatusBarCompact
					}
					for _, o := range []struct {
						mode core.StatusBarDisplayMode
						lbl  string
					}{
						{core.StatusBarIconOnly, "仅图标"},
						{core.StatusBarCompact, "简洁"},
						{core.StatusBarDetailed, "详细"},
					} {
						ChipToggle(c, pal, o.lbl, cur == o.mode, false, func() {
							m.Svc.UpdateSettings(func(s *core.AppSettings) { s.StatusBarMode = o.mode })
						})
					}
				})
			})
		}

		ui.Box(c).FillWidth().Height(1).Background(pal.Divider)

		notif := vs.EnableNotifications
		settingRow(c, pal, "桌面通知提醒", "抢到卡、装好 ComfyUI、未抢到卡或即将自动关机时弹窗响铃提醒", 13.5, 600, 12, 10, nil, nil, func() {
			SmallActionButton(c, pal, "测试通知", nil, false, func() {
				go m.Svc.SendTestNotification()
			})
			if ui.Switch(c, &notif).Clicked() || notif != vs.EnableNotifications {
				m.Svc.UpdateSettings(func(s *core.AppSettings) { s.EnableNotifications = notif })
			}
		})
	})

	// 2. Official CLI Environment (single compact card, no separate sub-tab)
	env := vs.EnvReport
	SectionCard(c, pal, "运行环境（官方 google-colab-cli）", strings.ToUpper(runtime.GOOS), func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				detail := formatCLIStatusDetail(vs.CLIInstalled, env, "已就绪", "未检测到可执行文件，可点右侧重新打开开箱向导一键安装")
				ui.Text(c, detail).FontSize(12.5).TextColor(pal.TextPrimary)
				ui.Text(c, "包管理环境："+env.PackageManagerSummary()).FontSize(11.5).TextColor(pal.TextMuted)
			})
			if vs.CLIInstalled {
				StatusPill(c, pal, &pal.Emerald, "正常")
			} else {
				StatusPill(c, pal, &pal.Amber, "需安装")
			}
			ActionBtn(c, pal, "重新体检", nil, "refresh", false, vs.IsCheckingEnv, func() {
				go m.Svc.RefreshEnvironmentCheck()
			})
			SmallActionButton(c, pal, "开箱向导", nil, false, func() {
				m.Svc.ReopenOnboarding()
			})
		})
	})

	// 3. Collapsible Advanced & Troubleshooting (hidden by default so beginners are never overwhelmed)
	if acc, ok := m.Svc.SelectedAccount(); ok {
		SectionCard(c, pal, "高级选项与一键重置", "平时不用动，折腾自定义脚本或目录时再展开", func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ActionBtn(c, pal, "恢复小白推荐默认", &pal.Emerald, "", false, false, func() {
					m.Svc.ResetAccountToRecommendedDefaults(acc.ID)
					m.DraftAccountID = ""
				})
				ui.Spacer(c)
				advLbl := "展开高级参数 ▾"
				if m.ShowAdvancedSettings {
					advLbl = "收起高级参数 ▴"
				}
				SmallActionButton(c, pal, advLbl, nil, false, func() {
					m.ShowAdvancedSettings = !m.ShowAdvancedSettings
				})
			})

			if m.ShowAdvancedSettings {
				ui.Box(c).FillWidth().Height(1).Background(pal.Divider)

				labeledRow(c, pal, "Drive 成片目录", 96, 12.5, 10, func() {
					ui.TextInput(c, &m.DriveOutputDraft).Placeholder("/content/drive/MyDrive/ColabTools/outputs").Grow(1)
					SmallActionButton(c, pal, "保存目录", nil, false, func() {
						m.updateAccount(acc, func(cp *core.AccountProfile) {
							cp.DriveModelsDir = core.SanitizeDriveSubpath(m.DriveModelsDraft, "")
							cp.DriveOutputDir = core.SanitizeDriveSubpath(m.DriveOutputDraft, "/content/drive/MyDrive/ColabTools/outputs")
						})
						m.Svc.ShowToast("已保存 Google Drive 目录设置")
					})
				})

				labeledRow(c, pal, "Drive 模型目录", 96, 12.5, 10, func() {
					ui.TextInput(c, &m.DriveModelsDraft).Placeholder("/content/drive/MyDrive/ColabTools/models（留空使用默认）").Grow(1)
				})

				settingSwitchRow(c, pal,
					"换机自动恢复自定义节点快照",
					"默认关闭以保持最快开机；开启后将在关机前记录你在 Manager 装过的节点，下次开机自动恢复。",
					12.5, 500, 11.5, 10, true, acc.RestoreCustomNodesSnapshot,
					func(v bool) {
						m.updateAccount(acc, func(cp *core.AccountProfile) { cp.RestoreCustomNodesSnapshot = v })
					},
				)

				labeledRow(c, pal, "自定义启动脚本", 96, 12.5, 10, func() {
					ui.TextInput(c, &m.DriveScriptDraft).Grow(1)
					SmallActionButton(c, pal, "保存", nil, false, func() {
						m.updateAccount(acc, func(cp *core.AccountProfile) {
							cp.DriveScriptPath = strings.TrimSpace(m.DriveScriptDraft)
							if cp.DeployRecipe.IsVideoComfy() && cp.DriveScriptPath != "" {
								cp.DeployRecipe = core.RecipeNone
							}
						})
						m.Svc.ShowToast("已保存自定义远端脚本路径")
					})
				})

				if strings.TrimSpace(acc.DriveScriptPath) != "" {
					labeledRow(c, pal, "远端端口", 96, 12.5, 10, func() {
						ui.TextInput(c, &m.RemotePortDraft).Width(90)
						ui.Text(c, "本地通道端口").FontSize(12.5).TextColor(pal.TextMuted)
						ui.TextInput(c, &m.LocalPortDraft).Width(90)
						SmallActionButton(c, pal, "校验并保存", nil, false, func() {
							rp, err1 := strconv.Atoi(strings.TrimSpace(m.RemotePortDraft))
							lp, err2 := strconv.Atoi(strings.TrimSpace(m.LocalPortDraft))
							if err1 != nil || err2 != nil || rp < 1024 || rp > 65535 || lp < 1024 || lp > 65535 {
								m.PortValidationErr = "端口必须是 1024–65535 之间的整数"
								return
							}
							m.PortValidationErr = ""
							m.updateAccount(acc, func(cp *core.AccountProfile) {
								cp.RemoteServicePort = rp
								cp.LocalSSHTunnelPort = lp
							})
							m.Svc.ShowToast(fmt.Sprintf("端口已保存（远端 :%d / 本地 :%d）", rp, lp))
						})
					})
					if m.PortValidationErr != "" {
						ui.Text(c, "⚠ "+m.PortValidationErr).FontSize(12).TextColor(pal.Coral)
					}
				}

				ui.Box(c).FillWidth().Height(1).Background(pal.Divider)

				if !m.ProvisionProxyDraftSynced {
					m.ProvisionProxyDraft = vs.ProvisionProxyURL
					m.ProvisionProxyDraftSynced = true
				}
				applyProxy := func(raw string) {
					if raw != "" && vs.ProvisionProxyHasAuth && raw == vs.ProvisionProxyURL {
						m.ProvisionProxyErr = ""
						m.Svc.ShowToast("当前带认证的开机代理已安全保存在钥匙串")
						return
					}
					if err := m.Svc.SetProvisionProxyURL(raw); err != nil {
						m.ProvisionProxyErr = err.Error()
						return
					}
					m.ProvisionProxyErr = ""
					if raw == "" {
						m.ProvisionProxyDraft = ""
						m.Svc.ShowToast("已清空开机请求代理，恢复沿用系统默认网络")
					} else {
						m.ProvisionProxyDraft = m.Svc.ViewState().ProvisionProxyURL
						m.Svc.ShowToast("已保存开机请求代理（仅作用于申请开机）")
					}
				}
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					labeledRow(c, pal, "开机请求代理", 96, 12.5, 10, func() {
						ui.TextInput(c, &m.ProvisionProxyDraft).Placeholder("留空沿用系统默认网络；如 http://127.0.0.1:7890").Grow(1)
						if vs.ProvisionProxyHasAuth {
							Badge(c, pal, "钥匙串加密", nil)
						}
						SmallActionButton(c, pal, "保存代理", nil, false, func() {
							applyProxy(strings.TrimSpace(m.ProvisionProxyDraft))
						})
						if vs.ProvisionProxyURL != "" || m.ProvisionProxyDraft != "" {
							SmallActionButton(c, pal, "清空", nil, false, func() {
								applyProxy("")
							})
						}
					})
					hint := "仅作用于向 Google 申请开机（留空沿用系统默认网络，不影响 SSH / ComfyUI / 大模型通道）；亚太连续没货时可指向本机欧美代理端口"
					if runtime.GOOS == "windows" {
						hint = "仅用于申请开机，代理地址需要能从 Ubuntu 访问。留空使用默认网络。"
					}
					ui.Text(c, hint).FontSize(11).TextColor(pal.TextMuted)
					if m.ProvisionProxyErr != "" {
						ui.Text(c, "⚠ "+m.ProvisionProxyErr).FontSize(11.5).TextColor(pal.Coral)
					}
				})
			}
		})
	}

	// 4. Application Auto-Update Card
	SectionCard(c, pal, "应用更新", "当前版本 v"+app.AppVersion, func() {
		label := "自动检查并在后台准备更新"
		note := "启动与每 12 小时自动检查 GitHub Releases，发现新版时后台下载验签。就绪后可点击「重启以安装更新」。"
		if runtime.GOOS == "windows" {
			label = "自动检查更新"
			note = "启动时和每 12 小时检查 GitHub Releases，发现新版可打开下载页更新 Windows 程序。"
		}
		settingSwitchRow(c, pal, label, note, 13.5, 600, 12, 10, false, vs.AutoCheckUpdates, func(v bool) {
			m.Svc.UpdateSettings(func(s *core.AppSettings) { s.AutoCheckUpdates = v })
		})

		ui.Box(c).FillWidth().Height(1).Background(pal.Divider)

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				statusLine := "点击右上角版本号或右侧按钮可随时检查 GitHub Releases 新版本"
				statusColor := pal.TextMuted
				switch {
				case vs.UpdateInstalling:
					statusLine = vs.UpdateStatusText
					if statusLine == "" {
						statusLine = "正在保存运行状态并重启安装更新…"
					}
					statusColor = pal.Emerald
				case vs.UpdateReady && vs.AvailableUpdate != nil:
					statusLine = fmt.Sprintf("v%s 已下载并验签就绪：%s", vs.AvailableUpdate.Version, vs.AvailableUpdate.SummaryLine())
					statusColor = pal.Emerald
				case vs.UpdateStaging:
					statusLine = vs.UpdateStatusText
					if statusLine == "" {
						statusLine = "正在后台静默下载并校验更新…"
					}
					statusColor = pal.Amber
				case vs.UpdateChecking:
					statusLine = "正在检查新版本…"
					statusColor = pal.TextPrimary
				case vs.AvailableUpdate != nil && vs.UpdateError != "":
					statusLine = fmt.Sprintf("v%s 后台准备未完成：%s", vs.AvailableUpdate.Version, vs.UpdateError)
					statusColor = pal.Coral
				case vs.AvailableUpdate != nil:
					statusLine = fmt.Sprintf("发现新版本 v%s：%s", vs.AvailableUpdate.Version, vs.AvailableUpdate.SummaryLine())
					statusColor = pal.Amber
				case vs.UpdateError != "":
					statusLine = "上次更新状态：" + vs.UpdateError
					statusColor = pal.Coral
				case vs.LastUpdateCheckAt != nil:
					statusLine = fmt.Sprintf("已是最新版本 v%s（上次检查 %s）", app.AppVersion, vs.LastUpdateCheckAt.Format("15:04"))
					statusColor = pal.TextPrimary
				}
				ui.Text(c, statusLine).FontSize(12.5).TextColor(statusColor)
				if vs.SkippedUpdateVersion != "" && vs.AvailableUpdate == nil {
					ui.Text(c, fmt.Sprintf("已忽略 v%s 的自动提示，点击「立即检查更新」可重新显示", vs.SkippedUpdateVersion)).FontSize(11.5).TextColor(pal.TextFaint)
				}
			})
			ActionBtn(c, pal, "立即检查更新", nil, "refresh", false, vs.UpdateChecking || vs.UpdateStaging || vs.UpdateInstalling, func() {
				go m.Svc.CheckForUpdates(true)
			})
			if vs.AvailableUpdate != nil && !vs.UpdateInstalling {
				SmallActionButton(c, pal, "跳过此版本", nil, false, func() {
					m.Svc.SkipAvailableUpdate()
				})
				btnLabel := "准备并重启更新"
				btnTint := pal.Amber
				if vs.UpdateReady {
					btnLabel = "重启以安装更新"
					btnTint = pal.Emerald
				} else if vs.UpdateManualRequired {
					btnLabel = "打开下载页"
				}
				ActionBtn(c, pal, btnLabel, &btnTint, "", false, vs.UpdateStaging, func() {
					m.Svc.RequestInstallUpdate()
				})
			}
		})
	})

	// 5. Compact About Strip
	SectionCard(c, pal, "", "", func() {
		ui.Row(c).FillWidth().Gap(14).AlignItems(ui.Center).Children(func() {
			if appIconBitmap != nil {
				ui.Image(c, appIconBitmap).Width(48).Height(48).Radius(12).Clip().Border(1, pal.SubtleBorder)
			}
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "Colab Tools").FontSize(16).Bold().TextColor(pal.TextPrimary)
					StatusPill(c, pal, &pal.Amber, "v"+app.AppVersion)
					platform := "macOS"
					if runtime.GOOS == "windows" {
						platform = "Windows"
					}
					StatusPill(c, pal, &pal.Sky, platform)
				})
				ui.Text(c, "通过 Google 官方 google-colab-cli 管理云端机器").FontSize(12).TextColor(pal.TextMuted)
			})
			for _, link := range [][2]string{
				{"GitHub", "https://github.com/LJMStark/Colab-Tools"},
				{"X (@starkljm)", "https://x.com/starkljm"},
			} {
				SmallActionButton(c, pal, link[0], nil, false, func() {
					if m.Svc.URLOpener != nil {
						m.Svc.URLOpener(link[1])
					}
				})
			}
			SmallActionButton(c, pal, "Colab 续费", nil, false, func() {
				m.Svc.OpenColabPayPage()
			})
		})
	})
}
