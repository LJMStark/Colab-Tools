package uiapp

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/core"
)

type homeAction string

const (
	homeStartVideo   homeAction = "启动 ComfyUI"
	homeStartModel   homeAction = "开机并部署"
	homeStartCompute homeAction = "启动算力实例"
	homeCancel       homeAction = "取消等待"
	homePersist      homeAction = "持续守候"
	homeRetry        homeAction = "重试开机"
	homeDeploy       homeAction = "立即部署"
	homeRedeploy     homeAction = "重新部署"
	homeLog          homeAction = "查看日志"
	homeRefresh      homeAction = "刷新状态"
	homeReconcile    homeAction = "确认状态"
	homeReauth       homeAction = "重新授权"
	homeCooldown     homeAction = "解除等待"
	homeColab        homeAction = "打开 Colab 网页"
	homeProxy        homeAction = "检查代理"
	homeCanvas       homeAction = "打开画布"
	homeStarter      homeAction = "打开起步模板"
	homeResume       homeAction = "继续上次工作流"
	homeReturn       homeAction = "回到画布"
	homePreview      homeAction = "预览最新成片"
	homeDownload     homeAction = "下载最新成片"
	homeDownloadAll  homeAction = "全部下载"
	homeActivate     homeAction = "启用 CC Switch"
	homeClaude       homeAction = "打开 Claude Code"
	homeSync         homeAction = "同步编程工具"
	homeIntegrations homeAction = "配置编程工具"
	homeWebUI        homeAction = "打开工作界面"
	homeInstall      homeAction = "打开安装向导"
	homeDismissStop  homeAction = "关闭提醒"
	homeLight        homeAction = "改用轻量版"
)

type homeStep struct {
	title, detail string
	primary       homeAction
	more          []homeAction
	progress      *float64
	tempNotice    string
}

func (s homeStep) canChoosePlan() bool {
	return s.primary == homeStartVideo || s.primary == homeStartModel || s.primary == homeStartCompute || s.primary == homeRetry
}

func nextHomeStep(acc core.AccountProfile, rt core.AccountRuntimeState, now time.Time) homeStep {
	switch rt.Phase.Kind {
	case core.PhaseQueuing:
		return queueStep(acc, rt, now)
	case core.PhaseStarting:
		return homeStep{title: "正在申请算力", detail: "分配成功后开始计费，稍后会自动更新。"}
	case core.PhaseStopping:
		return homeStep{title: "正在核对关机结果", detail: "确认停止前，算力实例仍可能扣点。"}
	}
	if !rt.Phase.IsRunning() && !rt.PendingProvisionCheck && rt.LastUnexpectedStopMsg != "" && rt.LastErrorAction == "" {
		return homeStep{title: "上次连接意外中断", detail: "请在 Colab 检查是否仍在计费。", primary: homeColab, more: []homeAction{homeRefresh, homeDismissStop}}
	}
	if needsStatusCheck(rt) {
		step := homeStep{title: rt.LastErrorTitle, detail: rt.LastError, primary: homeRefresh}
		if step.title == "" {
			step.title = "云端状态待确认"
		}
		if step.detail == "" {
			step.detail = "算力实例可能仍在扣点。请先核对运行状态。"
		}
		switch {
		case rt.LastErrorAction == "open_colab_web":
			step.primary, step.more = homeColab, []homeAction{homeRefresh}
		case rt.LastErrorAction == "reauth":
			step.primary = homeReauth
		case rt.PendingProvisionCheck || rt.LastErrorAction == "reconcile":
			step.primary, step.more = homeReconcile, []homeAction{homeColab}
		}
		return step
	}
	if rt.Phase.IsRunning() {
		return runningStep(acc, rt, now)
	}
	if until := rt.QueueCircuitBreakTill; until != nil && until.After(now) {
		step := homeStep{title: "已暂停申请显卡", detail: fmt.Sprintf("请求较频繁，约 %d 分钟后可再试。", int(math.Ceil(until.Sub(now).Minutes())))}
		if rt.LastRateLimitCode != "429" && rt.LastRateLimitCode != "ABUSE_BLOCK" {
			step.primary = homeCooldown
		}
		return step
	}
	if rt.LastError != "" && rt.LastErrorAction != "rate_limited" {
		step := homeStep{title: rt.LastErrorTitle, detail: rt.LastError, primary: homeRefresh}
		if step.title == "" {
			step.title = "操作未完成"
		}
		switch rt.LastErrorAction {
		case "retry":
			step.primary = homeRetry
		case "open_settings":
			step.primary = homeProxy
		case "stop_existing":
			step.primary = homeColab
		}
		return step
	}
	step := homeStep{title: homeTaskName(acc, rt), primary: homeStartVideo, detail: "启动后，在画布里更换首帧、填写提示词并运行。"}
	switch {
	case acc.EnableLLMModule || acc.DeployRecipe == core.RecipeLLMProxy:
		step.primary, step.detail = homeStartModel, "模型就绪后，可连接 Claude Code 或其他编程工具。"
	case acc.DeployRecipe == core.RecipeComfyUIGeneral:
		step.detail = "打开 ComfyUI 后，导入自己的工作流。"
	case acc.DeployRecipe == core.RecipeNone:
		step.primary, step.detail = homeStartCompute, "只申请算力，不安装模型。"
		if acc.DriveScriptPath != "" {
			step.title, step.detail = "自定义脚本", "开机后运行你在 Google Drive 中的脚本。"
		}
	}
	if acc.EnableGPUOverrides && len(acc.GPUOverrides) > 0 {
		step.detail = "已启用显卡指定规则，实际部署方案取决于分配的显卡。"
	}
	return step
}

func homeTaskName(acc core.AccountProfile, rt core.AccountRuntimeState) string {
	eff := core.SessionEffectiveProfile(acc, rt)
	if eff.EnableLLMModule || eff.DeployRecipe == core.RecipeLLMProxy {
		id := effectiveLLMPresetID(eff.LLMPreset, eff.LLMHFRepo, core.LLMPresetDefault14B)
		if spec, ok := core.LookupLLMPreset(id); ok {
			return spec.Label
		}
	}
	return rt.EffectiveSessionTaskLabel(acc)
}

func queueStep(acc core.AccountProfile, rt core.AccountRuntimeState, now time.Time) homeStep {
	p := rt.Phase
	step := homeStep{title: "正在尝试目标显卡", primary: homeCancel}
	round := fmt.Sprintf("第 %d/%d 轮", max(1, p.QueueAttempt), max(1, p.QueueMax))
	if p.QueuePersistent {
		hours := p.QueueMaxHours
		if hours <= 0 {
			hours = persistentMaxHours(acc.QueuePersistentMaxHours)
		}
		round = fmt.Sprintf("持续守候第 %d 轮 · 最长 %d 小时", max(1, p.QueueAttempt), hours)
	} else if !acc.QueuePersistentMode {
		step.more = []homeAction{homePersist}
	}
	if !rt.QueueStartedAt.IsZero() {
		round += " · 已等 " + core.FormatStopwatch(int(now.Sub(rt.QueueStartedAt).Seconds()))
	}
	step.detail = round + " · 分配成功后开始扣点"
	if p.NextRetryAt != nil && p.NextRetryAt.After(now) {
		step.title = countdown(int(math.Ceil(p.NextRetryAt.Sub(now).Seconds()))) + " 后再次尝试"
	} else if p.Detail != "" {
		step.detail = round + " · " + p.Detail
	}
	return step
}

func countdown(sec int) string {
	return fmt.Sprintf("%02d:%02d", sec/60, sec%60)
}

func homeGPUPlan(acc core.AccountProfile) (targets, rate string) {
	primary := core.EffectiveQueueTargets(acc)
	on, rounds, fallback := core.EffectiveFallback(acc)
	all := core.QueueTargetsForRoundWithAllowed(core.QueueMaxAttempts, primary, on, rounds, fallback, acc.EffectiveQueueableAccelerators())
	targets = core.QueueTargetsSummary(primary)
	if acc.GPUStrategy == core.GPUStrategyAutoSmart {
		targets = "智能选卡 · " + strings.Replace(targets, "A100 高配 → A100 标准", "A100", 1)
	}
	if len(all) > len(primary) {
		targets += fmt.Sprintf(" · %d 轮后再试 %s", rounds, fallback.ShortChipLabel())
	} else {
		targets += " · 不再加卡"
	}
	if acc.QueuePersistentMode {
		targets += fmt.Sprintf(" · 守候 %d 小时", core.EffectivePersistentHours(acc))
	}
	if acc.IsFreeOnly() && acc.Tier == core.TierFree && len(acc.EligibleAccelerators) == 0 {
		return targets, "免费池 · 费率待确认"
	}
	return targets, estimatedRateRange(all)
}

func estimatedRateRange(targets []core.AcceleratorOption) string {
	lo, hi := math.Inf(1), 0.0
	for _, gpu := range targets {
		if !core.IsValidAccelerator(string(gpu)) || gpu == core.AccAutoBest || gpu == core.AccAutoPro {
			return "费率待确认"
		}
		rate := core.EstimatedHourlyCU(string(gpu))
		lo, hi = min(lo, rate), max(hi, rate)
	}
	switch {
	case hi == 0:
		return "费率待确认"
	case hi == lo:
		return fmt.Sprintf("预计 %g CU/h", hi)
	default:
		return fmt.Sprintf("预计 %g 至 %g CU/h", lo, hi)
	}
}

func latestVideoOnTemp(rt core.AccountRuntimeState) bool {
	if len(rt.SessionOutputs) == 0 || rt.SessionOutputs[0].SavedToDrive || rt.TempOutputScanKnown && rt.TempOutputVideos == 0 {
		return false
	}
	root := rt.SessionOutputs[0].Type
	if root == "" || root == "output" {
		root = rt.EffectiveOutputDir
	}
	return root == "/content/output" || root == "/content/ComfyUI/output"
}

func observedVideos(rt core.AccountRuntimeState) (int, bool) {
	n := max(rt.SessionNewVideoCount, len(rt.SessionOutputs))
	partial := rt.SessionNewVideoCount > len(rt.SessionOutputs) || len(rt.SessionOutputs) >= 50
	if v := rt.VideoResult; v != nil {
		n = max(n, v.ObservedCount)
		partial = partial || v.Partial || n > len(rt.SessionOutputs)
	}
	return n, partial
}

func runningStep(acc core.AccountProfile, rt core.AccountRuntimeState, now time.Time) homeStep {
	eff := core.SessionEffectiveProfile(acc, rt)
	current := currentTaskStep(acc, eff, rt)
	temporary := rt.TemporaryVideoCount(acc)
	if temporary != 0 || rt.WatchdogDeferredForTempOutputs {
		step := homeStep{title: "临时盘成片数量未确认", detail: "关机会清空临时盘，请先下载到本机。", primary: homeDownloadAll}
		if temporary > 0 {
			step.title = fmt.Sprintf("临时盘有 %d 条成片", temporary)
		}
		if sec := rt.RemainingTempGuardGraceSeconds(now); sec > 0 {
			step.detail = "距自动关机还剩 " + countdown(sec) + "，关机会清空临时盘。"
		} else if rt.QueueRunning+rt.QueuePending > 0 {
			step.detail = fmt.Sprintf("%d 条生成中 · %d 条等待。关机会清空临时盘。", rt.QueueRunning, rt.QueuePending)
		}
		if !eff.DeployRecipe.IsVideoComfy() || eff.EnableLLMModule || !rt.ServerHealthy || rt.DeployFailed || rt.DeployRunning || rt.DeployPreLaunch {
			current.tempNotice = step.title + " · " + step.detail
			return current
		}
		step.more = append(step.more, homeCanvas)
		if len(rt.SessionOutputs) > 0 {
			step.more = append(step.more, homePreview)
		}
		return step
	}
	return current
}

func currentTaskStep(acc, eff core.AccountProfile, rt core.AccountRuntimeState) homeStep {
	if rt.DeployRunning || rt.DeployPreLaunch {
		step := homeStep{title: "正在准备运行环境", detail: "已分配显卡。准备好后会自动打开画布。", more: []homeAction{homeLog}}
		if !eff.DeployRecipe.IsVideoComfy() || eff.EnableLLMModule {
			step.detail = "已分配显卡。模型就绪后会通知你。"
		}
		if !rt.DeployPreLaunch && rt.WorkloadMetricLabel != "" && strings.HasSuffix(rt.WorkloadMetricValue, "%") {
			step.detail = strings.TrimSpace(rt.WorkloadMetricLabel + " " + rt.WorkloadMetricValue)
			step.progress = rt.WorkloadMetricRatio
		}
		return step
	}
	if !rt.ServerHealthy && !rt.HasPendingModeSwitch(acc) {
		if warn, detail := rt.HasVRAMWarningForRecipe(eff); warn {
			return homeStep{title: "显存不足，暂未部署", detail: detail, primary: homeLight, more: []homeAction{homeLog}}
		}
	}
	if rt.DeployFailed {
		return homeStep{title: "部署未完成", detail: "算力实例仍在运行。可查看日志后重新部署，或关机停止扣点。", primary: homeRedeploy, more: []homeAction{homeLog}}
	}
	if eff.EnableLLMModule || eff.DeployRecipe == core.RecipeLLMProxy {
		return modelStep(eff, rt)
	}
	if !eff.DeployRecipe.IsVideoComfy() {
		return homeStep{title: "算力实例正在运行", detail: "打开工作界面，或前往 Colab 查看实例。", primary: homeWebUI, more: []homeAction{homeColab}}
	}
	if !rt.ServerHealthy {
		return homeStep{title: "画布尚未就绪", detail: "算力实例仍在运行，部署后即可打开 ComfyUI。", primary: homeDeploy, more: []homeAction{homeLog}}
	}
	done, partial := observedVideos(rt)
	if rt.QueueRunning+rt.QueuePending > 0 {
		completed := fmt.Sprintf("%d 条已完成", done)
		if partial {
			completed = fmt.Sprintf("已发现至少 %d 条成片", done)
		}
		step := homeStep{title: "正在生成视频", detail: fmt.Sprintf("%d 条生成中 · %d 条等待 · %s", rt.QueueRunning, rt.QueuePending, completed), primary: homeReturn}
		if len(rt.SessionOutputs) > 0 {
			step.more = []homeAction{homePreview, homeDownload}
		}
		return step
	}
	if len(rt.SessionOutputs) > 0 {
		found := 0
		for _, out := range rt.SessionOutputs {
			if out.SavedToDrive {
				found++
			}
		}
		detail := fmt.Sprintf("在 Drive 目录找到 %d 条成片", found)
		title := fmt.Sprintf("已生成 %d 条视频", done)
		if partial {
			title = fmt.Sprintf("已发现至少 %d 条视频", done)
			detail += "，清单不完整"
		} else if found < done {
			detail += fmt.Sprintf("，还有 %d 条保存位置未确认", done-found)
		}
		return homeStep{title: title, detail: detail, primary: homePreview, more: []homeAction{homeDownload, homeReturn}}
	}
	step := homeStep{title: "ComfyUI 已就绪", detail: "在画布中打开工作流，填写提示词后点「运行」。", primary: homeCanvas}
	if wf := rt.H3Workflow; eff.DeployRecipe == core.RecipeH3Video && rt.ActiveEndpoint != "" && wf.Valid() {
		step.more = []homeAction{homeCanvas}
		if wf.Kind == core.H3WorkflowSaved {
			step.primary, step.detail = homeResume, "最近保存的工作流 · "+strings.TrimSuffix(wf.Name, ".json")
		} else {
			step.primary, step.detail = homeStarter, "在模板中替换首帧、填写提示词，再点「运行」。"
		}
	}
	return step
}

func modelStep(eff core.AccountProfile, rt core.AccountRuntimeState) homeStep {
	if !rt.ServerHealthy {
		return homeStep{title: "模型尚未就绪", detail: "算力实例仍在运行。可在日志中检查进度，或重新部署模型。", primary: homeLog, more: []homeAction{homeRedeploy}}
	}
	if rt.PublicURL == "" || rt.ActiveEndpoint == "" || rt.LLMURLBoundEndpoint != rt.ActiveEndpoint {
		return homeStep{title: "模型尚未连接", detail: "算力实例仍在运行。请在日志中检查模型启动情况。", primary: homeLog, more: []homeAction{homeRefresh}}
	}
	step := homeStep{title: "大模型已就绪", detail: "选择要连接的编程工具。", primary: homeIntegrations}
	if eff.AutoSyncCCSwitch {
		step.primary, step.detail = homeActivate, "启用后，Claude Code 会切换到这个模型。"
	} else if eff.AutoSyncCodex || eff.AutoSyncOpenCode {
		step.primary, step.detail = homeSync, "将本次模型连接同步到已选的编程工具。"
	}
	if rt.LLMKeyURL == rt.PublicURL {
		if !eff.AutoSyncCCSwitch {
			step.more, step.primary = []homeAction{step.primary}, homeClaude
		} else {
			step.more = []homeAction{homeClaude}
		}
	}
	return step
}
