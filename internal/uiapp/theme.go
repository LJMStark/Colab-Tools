package uiapp

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"

	"github.com/LJMStark/Colab-Tools/assets"
	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/doctor"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

var (
	appIconBitmap     *ui.Bitmap
	svgToolbarRefresh *ui.SVG
	svgToolbarPlay    *ui.SVG
	svgPowerSymbol    *ui.SVG
	cardIcons         map[string]*ui.SVG
)

func init() {
	if img, err := png.Decode(bytes.NewReader(assets.AppIconPNG)); err == nil {
		appIconBitmap = ui.NewBitmap(img)
	}
	svgToolbarRefresh = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round">
  <path d="M20 11A8.1 8.1 0 0 0 6.5 5.3L4 7.8"/>
  <path d="M4 3.5V7.8H8.3"/>
  <path d="M4 13A8.1 8.1 0 0 0 17.5 18.7L20 16.2"/>
  <path d="M20 20.5V16.2H15.7"/>
</svg>`))
	svgToolbarPlay = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor" stroke="none">
  <path d="M7.5 5.4C7.5 4.55 8.43 4.03 9.15 4.48L19.45 10.98C20.12 11.4 20.12 12.38 19.45 12.8L9.15 19.3C8.43 19.75 7.5 19.23 7.5 18.38V5.4Z"/>
</svg>`))
	svgPowerSymbol = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.0" stroke-linecap="round" stroke-linejoin="round">
  <path d="M12 3.5V11"/>
  <path d="M7.05 6.45A7.5 7.5 0 1 0 16.95 6.45"/>
</svg>`))
	cardIcons = map[string]*ui.SVG{
		"warning": ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
  <circle cx="12" cy="12" r="9.5"/>
  <path d="M12 7.5v5.5M12 16.5v.1"/>
</svg>`)),
		"power": ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
  <path d="M13 2.5L4.8 13.4H12L11 21.5L19.2 10.6H12L13 2.5Z"/>
</svg>`)),
		"gpu": ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">
  <rect x="6" y="6" width="12" height="12" rx="2.5"/>
  <rect x="9.5" y="9.5" width="5" height="5" rx="1"/>
  <path d="M9 2.5V6M15 2.5V6M9 18V21.5M15 18V21.5M2.5 9H6M2.5 15H6M18 9H21.5M18 15H21.5"/>
</svg>`)),
		"vram": ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">
  <rect x="3" y="6.5" width="18" height="11" rx="2.5"/>
  <path d="M7.5 10.5V13.5M12 10.5V13.5M16.5 10.5V13.5"/>
</svg>`)),
		"cu": ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">
  <ellipse cx="12" cy="7" rx="7" ry="3.2"/>
  <path d="M5 7V12C5 13.77 8.13 15.2 12 15.2C15.87 15.2 19 13.77 19 12V7"/>
  <path d="M5 12V17C5 18.77 8.13 20.2 12 20.2C15.87 20.2 19 18.77 19 17V12"/>
</svg>`)),
		"canvas": ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">
  <rect x="3.5" y="4.5" width="17" height="15" rx="2.8"/>
  <circle cx="9" cy="9.5" r="1.5"/>
  <path d="M4.5 16.8L9.6 12.2L13.4 15.6L16.2 13L19.5 16.2"/>
</svg>`)),
		"task": ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">
  <path d="M12 3.5L20 7.8L12 12.1L4 7.8L12 3.5Z"/>
  <path d="M4 12.2L12 16.5L20 12.2"/>
  <path d="M4 16.5L12 20.8L20 16.5"/>
</svg>`)),
		"strategy": ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">
  <path d="M4 7H14M18 7H20"/>
  <circle cx="16" cy="7" r="2"/>
  <path d="M4 12H8M12 12H20"/>
  <circle cx="10" cy="12" r="2"/>
  <path d="M4 17H13M17 17H20"/>
  <circle cx="15" cy="17" r="2"/>
</svg>`)),
		"idle": ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">
  <circle cx="12" cy="12" r="8.5"/>
  <path d="M12 7.5V12.2L15 14"/>
</svg>`)),
	}
}

// TrayIconPNG generates a crisp 36x36 monochrome template PNG for the macOS menu bar.
func TrayIconPNG(running bool) []byte {
	const sz = 36
	img := image.NewRGBA(image.Rect(0, 0, sz, sz))
	draw.Draw(img, img.Bounds(), image.Transparent, image.Point{}, draw.Src)
	drawRing := func(cx, cy, rOuter, rInner float64, alpha uint8) {
		for y := 0; y < sz; y++ {
			for x := 0; x < sz; x++ {
				dx := float64(x) + 0.5 - cx
				dy := float64(y) + 0.5 - cy
				d := math.Hypot(dx, dy)
				if d <= rOuter && d >= rInner {
					cur := img.RGBAAt(x, y)
					if alpha > cur.A {
						cur.R, cur.G, cur.B, cur.A = 0, 0, 0, alpha
						img.SetRGBA(x, y, cur)
					}
				}
			}
		}
	}
	drawRing(12.5, 18, 8.5, 4.5, 245)
	drawRing(23.5, 18, 8.5, 4.5, 245)
	if running {
		drawRing(18, 18, 3.2, 0, 255)
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

type Palette struct {
	Dark                bool
	BgTop               ui.Color
	BgBottom            ui.Color
	VibrancyScrimTop    ui.Color
	VibrancyScrimBottom ui.Color
	CardBg              ui.Color
	CardTop             ui.Color
	CardBottom          ui.Color
	ModalBg             ui.Color
	CardBorderTop       ui.Color
	CardBorderBottom    ui.Color
	CardInnerTopLight   ui.Color
	RecessedBg          ui.Color
	RecessedBorder      ui.Color
	RecessedInnerShadow ui.Color
	SubtleBg            ui.Color
	SubtleHoverBg       ui.Color
	SubtleBorder        ui.Color
	DisabledBg          ui.Color
	RowSelectedBg       ui.Color
	RowDivider          ui.Color
	Divider             ui.Color
	TextPrimary         ui.Color
	TextMuted           ui.Color
	TextFaint           ui.Color
	NavBg               ui.Color
	NavPillBg           ui.Color
	NavPillText         ui.Color
	Emerald             ui.Color
	Amber               ui.Color
	Sky                 ui.Color
	Coral               ui.Color
	Cyan                ui.Color
	Violet              ui.Color
	PrimaryBtnFg        ui.Color
	PrimaryBtnTop       ui.Color
	PrimaryBtnBottom    ui.Color
}

func PaletteFor(dark bool) Palette {
	if dark {
		return Palette{
			Dark:                true,
			BgTop:               ui.RGB(62, 48, 29),
			BgBottom:            ui.RGB(29, 23, 17),
			VibrancyScrimTop:    ui.RGBA(34, 26, 17, 0.44),
			VibrancyScrimBottom: ui.RGBA(20, 16, 12, 0.56),
			CardBg:              ui.RGBA(22, 18, 13, 0.44),
			CardTop:             ui.RGBA(28, 22, 16, 0.46),
			CardBottom:          ui.RGBA(20, 16, 12, 0.38),
			ModalBg:             ui.RGBA(36, 30, 23, 0.96),
			CardBorderTop:       ui.RGBA(255, 246, 230, 0.085),
			CardBorderBottom:    ui.RGBA(255, 246, 230, 0.025),
			CardInnerTopLight:   ui.RGBA(255, 246, 230, 0.045),
			RecessedBg:          ui.RGBA(14, 11, 8, 0.34),
			RecessedBorder:      ui.RGBA(255, 246, 230, 0.04),
			RecessedInnerShadow: ui.RGBA(0, 0, 0, 0.18),
			SubtleBg:            ui.RGBA(255, 248, 235, 0.065),
			SubtleHoverBg:       ui.RGBA(255, 248, 235, 0.12),
			SubtleBorder:        ui.RGBA(255, 246, 230, 0.07),
			DisabledBg:          ui.RGBA(255, 248, 235, 0.03),
			RowSelectedBg:       ui.RGBA(255, 248, 235, 0.055),
			RowDivider:          ui.RGBA(255, 246, 230, 0.045),
			Divider:             ui.RGBA(255, 246, 230, 0.075),
			TextPrimary:         ui.RGBA(253, 249, 242, 0.93),
			TextMuted:           ui.RGBA(250, 243, 230, 0.58),
			TextFaint:           ui.RGBA(248, 240, 224, 0.38),
			NavBg:               ui.RGBA(18, 14, 10, 0.36),
			NavPillBg:           ui.RGBA(253, 250, 244, 0.95),
			NavPillText:         ui.RGB(28, 23, 18),
			Emerald:             ui.RGB(68, 206, 138),
			Amber:               ui.RGB(238, 178, 84),
			Sky:                 ui.RGB(94, 168, 245),
			Coral:               ui.RGB(236, 106, 96),
			Cyan:                ui.RGB(84, 198, 214),
			Violet:              ui.RGB(160, 128, 246),
			PrimaryBtnFg:        ui.RGB(26, 21, 16),
			PrimaryBtnTop:       ui.RGB(246, 188, 88),
			PrimaryBtnBottom:    ui.RGB(224, 152, 46),
		}
	}
	return Palette{
		Dark:                false,
		BgTop:               ui.RGB(244, 240, 232),
		BgBottom:            ui.RGB(231, 225, 214),
		VibrancyScrimTop:    ui.RGBA(248, 244, 236, 0.56),
		VibrancyScrimBottom: ui.RGBA(238, 233, 222, 0.64),
		CardBg:              ui.RGBA(255, 253, 249, 0.72),
		CardTop:             ui.RGBA(255, 254, 250, 0.78),
		CardBottom:          ui.RGBA(250, 247, 240, 0.68),
		ModalBg:             ui.RGBA(252, 250, 245, 0.97),
		CardBorderTop:       ui.RGBA(255, 255, 255, 0.75),
		CardBorderBottom:    ui.RGBA(38, 30, 20, 0.08),
		CardInnerTopLight:   ui.RGBA(255, 255, 255, 0.65),
		RecessedBg:          ui.RGBA(38, 30, 20, 0.05),
		RecessedBorder:      ui.RGBA(38, 30, 20, 0.06),
		RecessedInnerShadow: ui.RGBA(38, 30, 20, 0.05),
		SubtleBg:            ui.RGBA(38, 30, 20, 0.055),
		SubtleHoverBg:       ui.RGBA(38, 30, 20, 0.10),
		SubtleBorder:        ui.RGBA(38, 30, 20, 0.08),
		DisabledBg:          ui.RGBA(38, 30, 20, 0.03),
		RowSelectedBg:       ui.RGBA(218, 138, 30, 0.08),
		RowDivider:          ui.RGBA(38, 30, 20, 0.055),
		Divider:             ui.RGBA(38, 30, 20, 0.085),
		TextPrimary:         ui.RGB(28, 25, 21),
		TextMuted:           ui.RGBA(28, 25, 21, 0.58),
		TextFaint:           ui.RGBA(28, 25, 21, 0.38),
		NavBg:               ui.RGBA(38, 30, 20, 0.075),
		NavPillBg:           ui.RGB(34, 30, 26),
		NavPillText:         ui.RGB(252, 250, 245),
		Emerald:             ui.RGB(20, 158, 96),
		Amber:               ui.RGB(212, 128, 18),
		Sky:                 ui.RGB(36, 118, 224),
		Coral:               ui.RGB(212, 68, 58),
		Cyan:                ui.RGB(20, 146, 170),
		Violet:              ui.RGB(122, 82, 226),
		PrimaryBtnFg:        ui.RGB(24, 20, 16),
		PrimaryBtnTop:       ui.RGB(244, 170, 52),
		PrimaryBtnBottom:    ui.RGB(220, 136, 18),
	}
}

func resolveThemePalette(c *ui.Context, forceTheme, pref string) Palette {
	dark := true
	switch {
	case forceTheme == "dark":
		dark = true
	case forceTheme == "light":
		dark = false
	case pref == "dark":
		dark = true
	case pref == "light":
		dark = false
	case mygo.App.IsReady():
		dark = mygo.Theme.IsDark()
	}
	if dark {
		c.SetTheme(ui.DarkTheme())
	} else {
		c.SetTheme(ui.LightTheme())
	}
	return PaletteFor(dark)
}

func WithAlpha(c ui.Color, a float32) ui.Color {
	return ui.RGBA(c.R, c.G, c.B, a)
}

// ApplyWindowBackdrop configures a root container to blend seamlessly with macOS native Vibrancy
// when available (explicitly clearing MyGo's opaque theme root fill), or paints a warm bronze/amber
// ambient frosted-glass fallback when offscreen.
func ApplyWindowBackdrop(c *ui.Context, el ui.Element, pal Palette) ui.Element {
	vibrant := c.Vibrancy()
	from, to := pal.BgTop, pal.BgBottom
	if vibrant {
		c.Root().Background(ui.Transparent)
		from, to = pal.VibrancyScrimTop, pal.VibrancyScrimBottom
	}
	return el.LinearGradient(ui.LinearGradient{
		From:  from,
		To:    to,
		Angle: 180,
	}).Draw(func(p *ui.Painter, r ui.Rect) {
		drawAmbientWarmth(p, r, pal, vibrant)
	})
}

func drawAmbientWarmth(p *ui.Painter, r ui.Rect, pal Palette, vibrant bool) {
	if r.W <= 0 || r.H <= 0 {
		return
	}
	topAlpha := float32(0.14)
	sideAlpha := float32(0.08)
	if !pal.Dark {
		topAlpha = 0.08
		sideAlpha = 0.045
	}
	if vibrant {
		topAlpha *= 0.48
		sideAlpha *= 0.45
	}
	p.FillRadialGradient(r, ui.RadialGradient{
		Center: ui.Point{X: 0.24, Y: 0.14},
		Radius: max(r.W, r.H) * 0.68,
		Stops: []ui.GradientStop{
			{Color: WithAlpha(pal.Amber, topAlpha), At: 0.0},
			{Color: WithAlpha(pal.Amber, topAlpha*0.35), At: 0.48},
			{Color: WithAlpha(pal.Amber, 0.0), At: 1.0},
		},
	}, 0)
	p.FillRadialGradient(r, ui.RadialGradient{
		Center: ui.Point{X: 0.84, Y: 0.78},
		Radius: max(r.W, r.H) * 0.56,
		Stops: []ui.GradientStop{
			{Color: WithAlpha(pal.Amber, sideAlpha), At: 0.0},
			{Color: WithAlpha(pal.Amber, 0.0), At: 1.0},
		},
	}, 0)
}

func AccountTagColor(pal Palette, tag core.AccountColorTag) ui.Color {
	switch tag {
	case core.ColorEmerald:
		return pal.Emerald
	case core.ColorSky:
		return pal.Sky
	case core.ColorViolet:
		return pal.Violet
	case core.ColorCoral:
		return pal.Coral
	case core.ColorCyan:
		return pal.Cyan
	default:
		return pal.Amber
	}
}

func WorkloadColor(pal Palette, w core.WorkloadKind) ui.Color {
	switch w {
	case core.WorkloadLLM:
		return pal.Sky
	case core.WorkloadVideo:
		return pal.Violet
	default:
		return pal.TextMuted
	}
}

// AccountDisplayStatus returns the shared human-readable status label and semantic color
// for an account across MainUI and PopoverUI.
func needsStatusCheck(rt core.AccountRuntimeState) bool {
	return rt.PendingProvisionCheck || rt.LastErrorAction == "reconcile" || rt.LastErrorAction == "open_colab_web" || rt.LastErrorAction == "refresh" || rt.LastErrorAction == "reauth" ||
		(!rt.Phase.IsRunning() && rt.LastUnexpectedStopMsg != "")
}

func AccountDisplayStatus(acc core.AccountProfile, rt core.AccountRuntimeState, pal Palette) (string, ui.Color) {
	if needsStatusCheck(rt) && !rt.Phase.IsQueuing() {
		return "状态待确认", pal.Amber
	}
	if rt.Phase.IsRunning() {
		if rt.DeployRunning {
			return "部署中", pal.Amber
		}
		if rt.DeployFailed {
			return "部署中断", pal.Coral
		}
		sessRecipe, _, _, sessLLM := rt.EffectiveSessionState(acc)
		if sessLLM && (!rt.ServerHealthy || rt.PublicURL == "") {
			return "模型未就绪", pal.Amber
		}
		if !sessLLM && sessRecipe.IsVideoComfy() && !rt.ServerHealthy {
			return "未部署", pal.Amber
		}
		return "运行良好", pal.Emerald
	}
	if rt.Phase.IsQueuing() {
		if rt.Phase.QueuePersistent {
			return fmt.Sprintf("守候 第%d轮", max(1, rt.Phase.QueueAttempt)), pal.Amber
		}
		return fmt.Sprintf("排队 %d/%d", max(1, rt.Phase.QueueAttempt), max(1, rt.Phase.QueueMax)), pal.Amber
	}
	if rt.Phase.Kind == core.PhaseStarting {
		return "正在开机", pal.Amber
	}
	if rt.Phase.Kind == core.PhaseStopping {
		return "正在关机", pal.Coral
	}
	return "待机中", pal.TextMuted
}

// Core UI Primitives (borderless warm frosted-glass design language)

// PrimaryBtn renders a refined warm-amber or soft-coral primary action button.
func PrimaryBtn(c *ui.Context, pal Palette, label, iconName string, danger, disabled bool, onClick func()) {
	el := ui.Row(c).
		Height(34).
		Padding(0, 16).
		Radius(9).
		Gap(6).
		Shrink(0).
		AlignItems(ui.Center).
		Justify(ui.Center)

	fg := pal.PrimaryBtnFg
	if disabled {
		fg = pal.TextFaint
		el.Background(pal.DisabledBg)
	} else {
		topCol, botCol := pal.PrimaryBtnTop, pal.PrimaryBtnBottom
		hoverTop, hoverBot := float32(0.07), float32(0.05)
		insetAlpha := float32(0.36)
		shadowY, shadowBlur, shadowCol := float32(5), float32(16), ui.RGBA(235, 158, 36, 0.34)
		if danger {
			topCol = pal.Coral
			botCol = pal.Coral.Mix(ui.RGB(0, 0, 0), 0.14)
			hoverTop, hoverBot = 0.08, 0.06
			insetAlpha = 0.22
			shadowY, shadowBlur, shadowCol = 4, 14, WithAlpha(pal.Coral, 0.32)
			fg = ui.RGB(255, 255, 255)
		}
		if el.Hovered() {
			topCol = topCol.Mix(ui.RGB(255, 255, 255), hoverTop)
			botCol = botCol.Mix(ui.RGB(255, 255, 255), hoverBot)
		}
		el.LinearGradient(ui.LinearGradient{From: topCol, To: botCol, Angle: 180}).
			InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, insetAlpha)).
			Shadow(0, shadowY, shadowBlur, -4, shadowCol).
			Cursor(ui.CursorPointer)
		if onClick != nil {
			el.OnClick(onClick)
		}
	}

	el.Children(func() {
		if iconName != "" {
			ToolbarIcon(c, iconName, 11, fg)
		}
		ui.Text(c, label).FontSize(13).FontWeight(600).TextColor(fg).MaxLines(1)
	})
}

// ActionBtn renders a clean borderless translucent button for cards, toolbars, and drawers.
func ActionBtn(c *ui.Context, pal Palette, label string, tint *ui.Color, iconName string, grow, disabled bool, onClick func()) {
	el := ui.Row(c).Padding(6, 10).Radius(8).Gap(5).
		AlignItems(ui.Center).Justify(ui.Center)
	if grow {
		el.Grow(1)
	} else {
		el.Shrink(0)
	}

	bg := pal.SubtleBg
	fg := pal.TextPrimary
	icCol := pal.TextMuted
	if disabled {
		bg = pal.DisabledBg
		fg = pal.TextFaint
		icCol = pal.TextFaint
	} else if tint != nil {
		alpha := float32(0.15)
		if el.Hovered() {
			alpha = 0.22
		}
		bg = WithAlpha(*tint, alpha)
		fg = *tint
		icCol = *tint
	} else if el.Hovered() {
		bg = pal.SubtleHoverBg
	}

	el.Background(bg)
	if !disabled && onClick != nil {
		el.Cursor(ui.CursorPointer).OnClick(onClick)
	}
	el.Children(func() {
		if iconName != "" {
			ToolbarIcon(c, iconName, 12.5, icCol)
		}
		ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(fg).MaxLines(1).Ellipsis("…")
	})
}

// ChipToggle renders a borderless soft capsule toggle (matching the serene fan-mode pills).
func ChipToggle(c *ui.Context, pal Palette, label string, active, fill bool, onClick func()) {
	el := ui.Row(c).Padding(5, 9).Radius(8).Gap(4).
		AlignItems(ui.Center).Justify(ui.Center)
	if fill {
		el.FillWidth()
	} else {
		el.Shrink(0)
	}

	bg := pal.SubtleBg
	fg := pal.TextMuted
	fw := 500
	if active {
		alpha := float32(0.20)
		if pal.Dark {
			alpha = 0.24
		}
		bg = WithAlpha(pal.Amber, alpha)
		fg = pal.TextPrimary
		fw = 600
	} else if el.Hovered() {
		bg = pal.SubtleHoverBg
		fg = pal.TextPrimary
	}

	el.Background(bg).Role(ui.RoleButton).Label(label).AccessSelected(active)
	if onClick != nil {
		el.Cursor(ui.CursorPointer).Focusable().OnClick(onClick)
	}
	el.Children(func() {
		ui.Text(c, label).FontSize(11.5).FontWeight(fw).TextColor(fg).MaxLines(1).Ellipsis("…")
	})
}

// SilentLinkBtn renders an ultra-clean text-only action button (e.g., "账单 ›", "策略 ›", "关机").
func SilentLinkBtn(c *ui.Context, pal Palette, label string, tint *ui.Color, disabled bool, onClick func()) {
	el := ui.Row(c).Padding(3, 6).Radius(6).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
	fg := pal.TextMuted
	if tint != nil {
		fg = *tint
	}
	if disabled {
		fg = pal.TextFaint
	} else if el.Hovered() {
		el.Background(pal.SubtleBg)
		if tint == nil {
			fg = pal.TextPrimary
		}
	}
	if !disabled && onClick != nil {
		el.Cursor(ui.CursorPointer).OnClick(onClick)
	}
	el.Children(func() {
		ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(fg).MaxLines(1)
	})
}

// StatusPill renders a quiet borderless metadata pill with an optional leading dot.
func StatusPill(c *ui.Context, pal Palette, dotCol *ui.Color, label string) {
	ui.Row(c).
		Padding(3, 8).
		Radius(6).
		Background(pal.SubtleBg).
		Gap(5).
		AlignItems(ui.Center).
		Shrink(0).
		Children(func() {
			if dotCol != nil {
				ui.Box(c).Width(6).Height(6).Radius(3).Background(*dotCol).Shrink(0)
			}
			ui.Text(c, label).FontSize(11).FontWeight(500).FontFeatures("tnum").TextColor(pal.TextMuted).MaxLines(1)
		})
}

func Badge(c *ui.Context, pal Palette, text string, tint *ui.Color) {
	bg := pal.SubtleBg
	fg := pal.TextMuted
	if tint != nil {
		bg = WithAlpha(*tint, 0.14)
		fg = *tint
	}
	ui.Row(c).Padding(3, 8).Radius(6).Background(bg).Shrink(0).AlignItems(ui.Center).Children(func() {
		ui.Text(c, text).FontSize(11).FontWeight(500).TextColor(fg).MaxLines(1)
	})
}

func PillButton(c *ui.Context, pal Palette, label string, primary bool, disabled bool, onClick func()) {
	if primary {
		PrimaryBtn(c, pal, label, "", false, disabled, onClick)
		return
	}
	el := ui.Row(c).Padding(8, 15).Radius(9).AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
	bg := pal.SubtleBg
	fg := pal.TextPrimary
	if disabled {
		bg = pal.DisabledBg
		fg = pal.TextFaint
	} else if el.Hovered() {
		bg = pal.SubtleHoverBg
	}
	el.Background(bg)
	if !disabled && onClick != nil {
		el.Cursor(ui.CursorPointer).OnClick(onClick)
	}
	el.Children(func() {
		ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(fg).MaxLines(1)
	})
}

func SmallActionButton(c *ui.Context, pal Palette, label string, tint *ui.Color, disabled bool, onClick func()) {
	ActionBtn(c, pal, label, tint, "", false, disabled, onClick)
}

// Frosted Glass Surfaces, Line Icons & Micro-Charts

// PrecisionCard renders a serene frosted-glass container with barely-visible hairline edge.
func PrecisionCard(c *ui.Context, pal Palette, radius, pad float32, fn func()) ui.Element {
	el := ui.Column(c).FillWidth().Padding(pad).Gap(10).Radius(radius).
		LinearGradient(ui.LinearGradient{
			From: pal.CardTop, To: pal.CardBottom, Angle: 180,
		}).
		Border(1, ui.Color{}).
		BorderLinearGradient(ui.LinearGradient{
			From: pal.CardBorderTop, To: pal.CardBorderBottom, Angle: 180,
		}).
		InsetShadow(0, 1, 0, 0, pal.CardInnerTopLight)
	if fn != nil {
		el.Children(fn)
	}
	return el
}

// ModalCard renders an elevated higher-opacity frosted sheet for centered overlays so underlying cards never bleed through.
func ModalCard(c *ui.Context, pal Palette, radius, pad float32, fn func()) ui.Element {
	borderCol := ui.RGBA(255, 246, 230, 0.11)
	if !pal.Dark {
		borderCol = ui.RGBA(38, 30, 20, 0.10)
	}
	el := ui.Column(c).FillWidth().Padding(pad).Gap(12).Radius(radius).
		Background(pal.ModalBg).
		Border(1, borderCol).
		InsetShadow(0, 1, 0, 0, pal.CardInnerTopLight).
		Shadow(0, 22, 54, -10, ui.RGBA(0, 0, 0, 0.45))
	if fn != nil {
		el.Children(fn)
	}
	return el
}

// CardIcon renders a refined 13.5px monochrome line icon for card headers.
func CardIcon(c *ui.Context, name string, size float32, tint ui.Color) {
	svg, ok := cardIcons[name]
	if !ok {
		return
	}
	if size <= 0 {
		size = 13.5
	}
	ui.Icon(c, svg).Width(size).Height(size).TextColor(tint).Shrink(0)
}

// ToolbarIcon renders a precompiled vector toolbar/popover icon ("refresh" or "play").
func ToolbarIcon(c *ui.Context, name string, size float32, tint ui.Color) {
	svg := svgToolbarRefresh
	if name == "play" {
		svg = svgToolbarPlay
	}
	if size <= 0 {
		size = 15
	}
	ui.Icon(c, svg).Width(size).Height(size).TextColor(tint)
}

// DrawPrecisionLED renders a subtle status indicator dot (toned down for visual calm).
func DrawPrecisionLED(c *ui.Context, col ui.Color, size float32) {
	if size <= 0 {
		size = 10
	}
	ui.Box(c).Width(size).Height(size).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		p.FillRadialGradient(r, ui.RadialGradient{
			Center: ui.Point{X: 0.5, Y: 0.5},
			Radius: r.W * 0.5,
			Stops: []ui.GradientStop{
				{Color: WithAlpha(col, 0.24), At: 0.0},
				{Color: WithAlpha(col, 0.0), At: 1.0},
			},
		}, r.W/2)

		core := max(float32(4.0), size*0.48)
		p.Fill(ui.Rect{
			X: cx - core/2,
			Y: cy - core/2,
			W: core,
			H: core,
		}, col, core/2)
	})
}

func BentoCard(c *ui.Context, pal Palette, height float32, fn func()) {
	el := PrecisionCard(c, pal, 16, 15, nil).Gap(6)
	if height > 0 {
		el.Height(height)
	}
	if fn != nil {
		el.Children(fn)
	}
}

func SectionCard(c *ui.Context, pal Palette, title, rightNote string, fn func()) {
	PrecisionCard(c, pal, 16, 18, func() {
		if title != "" {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(13.5).FontWeight(600).TextColor(pal.TextPrimary)
				ui.Spacer(c)
				if rightNote != "" {
					ui.Text(c, rightNote).FontSize(11.5).TextColor(pal.TextMuted)
				}
			})
		}
		if fn != nil {
			fn()
		}
	}).Gap(12)
}

func tileIconHeaderWithRight(c *ui.Context, pal Palette, iconName string, iconCol ui.Color, title string, rightFn func()) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
		CardIcon(c, iconName, 13.5, iconCol)
		ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(pal.TextMuted).MaxLines(1)
		ui.Spacer(c)
		if rightFn != nil {
			rightFn()
		}
	})
}

// TileIconHeader renders the serene Concept-C card header: tiny line icon + muted label + uniform neutral badge.
func TileIconHeader(c *ui.Context, pal Palette, iconName string, iconCol ui.Color, title, badge string, alertTint *ui.Color) {
	tileIconHeaderWithRight(c, pal, iconName, iconCol, title, func() {
		if badge != "" {
			if alertTint != nil {
				Badge(c, pal, badge, alertTint)
			} else {
				StatusPill(c, pal, nil, badge)
			}
		}
	})
}

func segmentedBar(c *ui.Context, pal Palette, bordered bool, fn func()) {
	el := ui.Row(c).Padding(3).Radius(9).Background(pal.RecessedBg).Gap(2).Shrink(0)
	if bordered {
		el.Border(1, pal.RecessedBorder).InsetShadow(0, 1, 1, 0, pal.RecessedInnerShadow)
	}
	el.Children(fn)
}

func subtlePanel(c *ui.Context, pal Palette, padV, padH, radius float32, fn func()) ui.Element {
	el := ui.Column(c).FillWidth().Padding(padV, padH).Radius(radius).Background(pal.SubtleBg).Border(1, pal.SubtleBorder)
	if fn != nil {
		el.Children(fn)
	}
	return el
}

func scrollUnlessPreview(c *ui.Context, preview bool, fn func()) {
	if preview {
		fn()
		return
	}
	ui.Scroll(c).FillWidth().Grow(1).Children(fn)
}

func settingRow(c *ui.Context, pal Palette, title, subtitle string, titleSize float32, titleWeight int, subSize, gap float32, onTextClick, extraSub, right func()) {
	row := ui.Row(c).FillWidth().AlignItems(ui.Center)
	if gap > 0 {
		row.Gap(gap)
	}
	row.Children(func() {
		col := ui.Column(c).Grow(1).Gap(2)
		if onTextClick != nil {
			col.Cursor(ui.CursorPointer).OnClick(onTextClick)
		}
		col.Children(func() {
			ui.Text(c, title).FontSize(titleSize).FontWeight(titleWeight).TextColor(pal.TextPrimary)
			ui.Text(c, subtitle).FontSize(subSize).TextColor(pal.TextMuted)
			if extraSub != nil {
				extraSub()
			}
		})
		if right != nil {
			right()
		}
	})
}

func settingSwitchRow(c *ui.Context, pal Palette, title, subtitle string, titleSize float32, titleWeight int, subSize, gap float32, clickableText, value bool, onChange func(bool)) {
	var onTextClick func()
	if clickableText {
		onTextClick = func() { onChange(!value) }
	}
	cur := value
	settingRow(c, pal, title, subtitle, titleSize, titleWeight, subSize, gap, onTextClick, nil, func() {
		if ui.Switch(c, &cur).Clicked() || cur != value {
			onChange(cur)
		}
	})
}

func persistentMaxHours(hours int) int {
	if hours <= 0 {
		return 8
	}
	return hours
}

func accountEmailOrFallback(acc core.AccountProfile) string {
	if acc.Email != "" {
		return acc.Email
	}
	return "本机已登录的 Google 账号"
}

func formatCLIStatusDetail(installed bool, env doctor.Report, readyPrefix, missingMsg string) string {
	if installed {
		ver := ""
		if env.ColabVersion != "" {
			ver = " v" + env.ColabVersion
		}
		return fmt.Sprintf("%s%s · %s", readyPrefix, ver, env.ColabPath)
	}
	if env.ColabBrokenReason != "" {
		return env.ColabBrokenReason
	}
	return missingMsg
}

func llmClientSyncStatus(acc core.AccountProfile, rt core.AccountRuntimeState) (hasTargets, allSynced bool) {
	hasTargets = acc.AutoSyncCCSwitch || acc.AutoSyncOpenCode || acc.AutoSyncCodex
	allSynced = hasTargets &&
		(!acc.AutoSyncCCSwitch || rt.CCSwitchSynced) &&
		(!acc.AutoSyncOpenCode || rt.OpenCodeSynced) &&
		(!acc.AutoSyncCodex || rt.CodexSynced)
	return hasTargets, allSynced
}

func TileHeader(c *ui.Context, pal Palette, dot ui.Color, title, badge string, badgeTint *ui.Color) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
		DrawPrecisionLED(c, dot, 10)
		ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(pal.TextMuted).MaxLines(1)
		ui.Spacer(c)
		if badge != "" {
			Badge(c, pal, badge, badgeTint)
		}
	})
}

// Vector Micro-Charts & Luminous Hero Orb

// PowerOrbState controls the luminous hero power sphere appearance in Card 1.
type PowerOrbState int

const (
	PowerOrbIdle PowerOrbState = iota
	PowerOrbRunning
	PowerOrbQueuing
	PowerOrbStopping
	PowerOrbDisabled
)

// DrawPowerOrb renders the luminous warm-amber/emerald glass power orb (sole focal visual anchor of the console).
func DrawPowerOrb(c *ui.Context, pal Palette, state PowerOrbState, size float32, a11yLabel string, onClick func()) {
	if size <= 0 {
		size = 62
	}
	clickable := state != PowerOrbStopping && state != PowerOrbDisabled && onClick != nil
	box := ui.Box(c).Width(size).Height(size).Shrink(0).Role(ui.RoleButton)
	if a11yLabel != "" {
		box.Label(a11yLabel)
	}
	hovered := clickable && box.Hovered()
	if clickable {
		box.Cursor(ui.CursorPointer).Focusable().OnClick(onClick)
	} else {
		box.AccessDisabled(true)
	}

	box.Draw(func(p *ui.Painter, r ui.Rect) {
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		orbR := min(r.W, r.H) * 0.44

		var haloCol, coreTop, coreMid, coreEdge, iconCol ui.Color
		switch state {
		case PowerOrbRunning:
			if hovered {
				haloCol = pal.Coral
				coreTop = ui.RGB(255, 168, 152)
				coreMid = pal.Coral
				coreEdge = ui.RGB(154, 46, 40)
				iconCol = ui.RGB(255, 248, 244)
			} else {
				haloCol = pal.Amber
				coreTop = ui.RGB(255, 232, 164)
				coreMid = ui.RGB(234, 174, 72)
				coreEdge = ui.RGB(152, 98, 26)
				iconCol = ui.RGBA(68, 42, 10, 0.88)
			}
		case PowerOrbQueuing:
			haloCol = pal.Amber
			coreTop = ui.RGB(255, 224, 148)
			coreMid = ui.RGB(228, 162, 58)
			coreEdge = ui.RGB(136, 86, 20)
			iconCol = ui.RGBA(62, 38, 10, 0.86)
		case PowerOrbStopping:
			haloCol = pal.Coral
			coreTop = WithAlpha(pal.Coral, 0.52)
			coreMid = WithAlpha(pal.Coral, 0.34)
			coreEdge = WithAlpha(pal.Coral, 0.18)
			iconCol = ui.RGBA(255, 240, 236, 0.72)
		case PowerOrbDisabled:
			haloCol = pal.TextFaint
			coreTop = pal.SubtleBg
			coreMid = pal.DisabledBg
			coreEdge = pal.DisabledBg
			iconCol = pal.TextFaint
		default: // Idle — inviting warm amber glass orb
			haloCol = pal.Amber
			if hovered {
				coreTop = ui.RGB(255, 226, 154)
				coreMid = ui.RGB(232, 168, 66)
				coreEdge = ui.RGB(142, 90, 24)
				iconCol = ui.RGBA(54, 34, 8, 0.90)
			} else {
				coreTop = ui.RGBA(244, 198, 118, 0.36)
				coreMid = ui.RGBA(224, 164, 74, 0.22)
				coreEdge = ui.RGBA(146, 98, 36, 0.16)
				iconCol = pal.Amber
			}
		}

		// Soft outer ambient halo
		haloAlpha := float32(0.32)
		if state == PowerOrbIdle && !hovered {
			haloAlpha = 0.16
		} else if state == PowerOrbDisabled {
			haloAlpha = 0.0
		}
		if haloAlpha > 0 {
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: 0.5, Y: 0.5},
				Radius: min(r.W, r.H) * 0.52,
				Stops: []ui.GradientStop{
					{Color: WithAlpha(haloCol, haloAlpha), At: 0.38},
					{Color: WithAlpha(haloCol, haloAlpha*0.35), At: 0.72},
					{Color: WithAlpha(haloCol, 0.0), At: 1.0},
				},
			}, min(r.W, r.H)/2)
		}

		// Main glass sphere body
		orbRect := ui.Rect{X: cx - orbR, Y: cy - orbR, W: orbR * 2, H: orbR * 2}
		p.FillRadialGradient(orbRect, ui.RadialGradient{
			Center: ui.Point{X: 0.38, Y: 0.30},
			Radius: orbR * 1.25,
			Stops: []ui.GradientStop{
				{Color: coreTop, At: 0.0},
				{Color: coreMid, At: 0.58},
				{Color: coreEdge, At: 1.0},
			},
		}, orbR)

		// Subtle specular rim
		rimAlpha := float32(0.28)
		if state == PowerOrbIdle && !hovered {
			rimAlpha = 0.22
		} else if state == PowerOrbDisabled {
			rimAlpha = 0.08
		}
		p.Stroke(orbRect, WithAlpha(ui.RGB(255, 246, 224), rimAlpha), orbR, 1.0)

		// Centered crisp vector power icon
		icSz := orbR * 0.92
		p.Icon(svgPowerSymbol, ui.Rect{X: cx - icSz/2, Y: cy - icSz/2, W: icSz, H: icSz}, iconCol)
	})
}

// DrawGPUStepBars renders the serene sky-to-emerald vertical bar cluster (Concept C Card 2).
// Uses real sampled history when available, or truthful proportional active segments when history < 2.
func DrawGPUStepBars(c *ui.Context, pal Palette, utilPct int, history []float64, active bool, height float32) {
	ui.Box(c).FillWidth().Height(height).Draw(func(p *ui.Painter, r ui.Rect) {
		const bars = 10
		gap := float32(4.0)
		barW := (r.W - gap*float32(bars-1)) / float32(bars)
		if barW <= 1 {
			return
		}
		useHistory := active && len(history) >= 2
		litCount := 0
		if active && !useHistory {
			litCount = int(math.Round(math.Min(100, math.Max(0, float64(utilPct))) / 100.0 * bars))
		}
		drawMuted := func(x float32) {
			p.Fill(ui.Rect{X: x, Y: r.Y + r.H - 4, W: barW, H: 4}, pal.SubtleBg, 2)
		}
		drawLit := func(x, h, t, botAlpha float32) {
			topCol := pal.Sky.Mix(pal.Emerald, t)
			p.FillGradient(ui.Rect{X: x, Y: r.Y + r.H - h, W: barW, H: h}, ui.LinearGradient{
				From:  topCol,
				To:    WithAlpha(topCol, botAlpha),
				Angle: 180,
			}, 2.5)
		}
		for i := 0; i < bars; i++ {
			t := float32(i) / float32(bars-1)
			x := r.X + float32(i)*(barW+gap)
			if !active {
				drawMuted(x)
				continue
			}
			if useHistory {
				srcIdx := min(len(history)-1, max(0, int(math.Round(float64(t)*float64(len(history)-1)))))
				val := math.Min(100, math.Max(0, history[srcIdx]))
				if val <= 0.5 {
					drawMuted(x)
					continue
				}
				drawLit(x, max(float32(5), r.H*float32(val/100.0)), t, 0.34)
				continue
			}
			// Truthful proportional meter when <2 history points exist
			hFrac := float32(0.38 + 0.62*float64(t))
			if i < litCount {
				drawLit(x, max(float32(4), r.H*hFrac), t, 0.38)
			} else {
				drawMuted(x)
			}
		}
	})
}

// DrawAmberAreaCurve renders a smooth warm-amber glowing sparkline with soft downward fade.
func DrawAmberAreaCurve(c *ui.Context, pal Palette, points []float64, tint ui.Color, active bool, height float32) {
	ui.Box(c).FillWidth().Height(height).Draw(func(p *ui.Painter, r ui.Rect) {
		pts := points
		if !active || len(pts) < 2 {
			// Subtle calm flat baseline when idle
			y := r.Y + r.H - 4
			p.Line(r.X, y, r.X+r.W, y, 1.4, WithAlpha(tint, 0.22))
			return
		}
		poly := make([][2]float32, len(pts))
		area := &ui.Path{}
		stepX := r.W / float32(len(pts)-1)
		for i, v := range pts {
			clamped := math.Min(100, math.Max(4, v))
			x := r.X + float32(i)*stepX
			y := r.Y + r.H - float32(clamped/100.0)*(r.H-6) - 3
			poly[i] = [2]float32{x, y}
			if i == 0 {
				area.MoveTo(x, r.Y+r.H)
				area.LineTo(x, y)
			} else {
				area.LineTo(x, y)
			}
		}
		area.LineTo(r.X+r.W, r.Y+r.H)
		area.Close()
		p.FillPathGradient(area, ui.LinearGradient{
			From:  WithAlpha(tint, 0.24),
			To:    WithAlpha(tint, 0.0),
			Angle: 180,
		})
		p.StrokePolyline(poly, 1.8, tint)
	})
}

// DrawProgressRing renders a minimal 34-40px ring indicator (Concept C Card 5).
func DrawProgressRing(c *ui.Context, pal Palette, progress float64, tint ui.Color, size float32) {
	if size <= 0 {
		size = 34
	}
	ratio := math.Min(1, math.Max(0, progress))
	ui.Box(c).Width(size).Height(size).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		rad := min(r.W, r.H)/2 - 3
		strokeW := float32(3.0)
		// Base track circle
		p.Stroke(ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}, pal.SubtleBg, rad, strokeW)
		if ratio <= 0.01 {
			return
		}
		// Smooth arc using polyline segments
		segs := max(8, int(math.Ceil(ratio*36)))
		arc := &ui.Path{}
		startAng := -math.Pi / 2
		sweep := ratio * 2 * math.Pi
		for i := 0; i <= segs; i++ {
			a := startAng + sweep*(float64(i)/float64(segs))
			x := cx + rad*float32(math.Cos(a))
			y := cy + rad*float32(math.Sin(a))
			if i == 0 {
				arc.MoveTo(x, y)
			} else {
				arc.LineTo(x, y)
			}
		}
		p.StrokePath(arc, strokeW, tint)
	})
}

// DrawSlimPillBar renders a borderless soft-rounded horizontal capsule bar (Concept C Card 7 & machine table).
func DrawSlimPillBar(c *ui.Context, pal Palette, progress float64, tint ui.Color, width, height float32) {
	ratio := float32(math.Min(1, math.Max(0, progress)))
	box := ui.Box(c).Height(height)
	if width > 0 {
		box.Width(width).Shrink(0)
	} else {
		box.FillWidth()
	}
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		rad := r.H / 2
		p.Fill(r, pal.SubtleBg, rad)
		if ratio > 0.005 {
			w := max(r.H, r.W*ratio)
			p.FillGradient(ui.Rect{X: r.X, Y: r.Y, W: w, H: r.H}, ui.LinearGradient{
				From:  WithAlpha(tint, 0.72),
				To:    tint,
				Angle: 90,
			}, rad)
		}
	})
}

func DrawVRAMSegments(c *ui.Context, pal Palette, ratio float64, tint ui.Color, height float32) {
	ui.Box(c).FillWidth().Height(height).Draw(func(p *ui.Painter, r ui.Rect) {
		const segs = 10
		gap := float32(4.0)
		segW := (r.W - gap*float32(segs-1)) / float32(segs)
		if segW <= 1 {
			return
		}
		clamped := math.Min(1, math.Max(0, ratio))
		active := int(math.Round(clamped * segs))
		for i := 0; i < segs; i++ {
			hFrac := float32(0.44 + 0.56*(float64(i)/float64(segs-1)))
			h := max(float32(4), r.H*hFrac)
			if clamped <= 0 {
				h = 5
			}
			x := r.X + float32(i)*(segW+gap)
			y := r.Y + r.H - h
			rect := ui.Rect{X: x, Y: y, W: segW, H: h}
			if i < active {
				p.FillGradient(rect, ui.LinearGradient{
					From:  tint,
					To:    WithAlpha(tint, 0.45),
					Angle: 180,
				}, 2.5)
			} else {
				p.Fill(rect, pal.SubtleBg, 2.5)
			}
		}
	})
}
