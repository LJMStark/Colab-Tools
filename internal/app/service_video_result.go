package app

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/core"
)

func sameSession(a, b core.AccountRuntimeState) bool {
	return a.ActiveEndpoint == b.ActiveEndpoint && a.SessionStartedAt.Equal(b.SessionStartedAt)
}

func videoResultSnapshot(acc core.AccountProfile, rt core.AccountRuntimeState) *core.VideoResult {
	v := rt.VideoResult.Clone()
	if v == nil {
		recipe, llm := acc.DeployRecipe, acc.EnableLLMModule
		if rt.SessionLocked {
			recipe, llm = rt.SessionRecipe, rt.SessionEnableLLM
		}
		if !rt.SessionIsVideoComfy && (llm || !recipe.IsVideoComfy()) &&
			len(rt.SessionOutputs) == 0 && rt.SessionNewVideoCount == 0 && rt.TempOutputVideos <= 0 {
			return nil
		}
		v = &core.VideoResult{TempCount: -1}
	}
	v.StopVerified = false
	if rt.TempOutputScanKnown && rt.VideoResult == nil {
		v.TempCount = rt.TempOutputVideos
	}
	if len(rt.SessionOutputs) > 0 {
		v.Outputs = mergeVideoOutputs(rt.SessionOutputs, v.Outputs, rt.EffectiveOutputDir)
	}
	v.ObservedCount = max(v.ObservedCount, rt.SessionNewVideoCount, len(v.Outputs))
	v.Partial = v.Partial || rt.SessionNewVideoCount > len(rt.SessionOutputs) || len(rt.SessionOutputs) >= 50
	return v
}

func mergeVideoOutputs(recent, other []core.SessionVideoOutput, activeDir string) []core.SessionVideoOutput {
	type outputKey struct{ root, folder, name string }
	seen := make(map[outputKey]bool)
	var outputs []core.SessionVideoOutput
	for source, batch := range [][]core.SessionVideoOutput{recent, other} {
		for _, item := range batch {
			root := item.Type
			if root == "" || root == "output" {
				root = ""
				if source == 0 && !item.SavedToDrive && (activeDir == "/content/output" || activeDir == "/content/ComfyUI/output") {
					root = activeDir
					item.Type = root
				}
			}
			key := outputKey{root, item.Subfolder, item.Filename}
			if !seen[key] {
				outputs = append(outputs, item)
				seen[key] = true
			}
		}
	}
	return outputs
}

func (s *Service) LatestVideoResult(accountID string) (core.HistoryRecord, bool) {
	s.mu.RLock()
	rt := s.ensureRuntimeLocked(accountID)
	idle := s.findAccountIndexLocked(accountID) >= 0 && rt.Phase.Kind == core.PhaseOffline &&
		rt.ActiveEndpoint == "" && !rt.PendingProvisionCheck && rt.LastErrorAction != "open_colab_web"
	s.mu.RUnlock()
	if !idle || s.History == nil {
		return core.HistoryRecord{}, false
	}
	return s.History.LatestVideoResult(accountID)
}

func (s *Service) OpenVideoResultDrive(rec core.HistoryRecord) {
	acc, ok := s.accountByID(rec.AccountID)
	if !ok || strings.TrimSpace(acc.Email) == "" {
		s.ShowProblem("无法确认保存成片的账号", "请登录生成时使用的 Google Drive，按文件名查找成片。")
		return
	}
	if rec.VideoResult != nil {
		for _, item := range rec.VideoResult.Outputs {
			if item.SavedToDrive && strings.TrimSpace(item.Filename) != "" {
				s.openDriveSearch(item.Filename, strings.TrimSpace(acc.Email))
				return
			}
		}
	}
	s.ShowProblem("未能在 Drive 确认成片", "请查看这次生成的本机下载记录。")
}

func (s *Service) updateVideoResult(acc core.AccountProfile, expected core.AccountRuntimeState, update func(*core.VideoResult)) bool {
	s.mu.Lock()
	rt, exists := s.Runtime[acc.ID]
	if !exists || !sameSession(rt, expected) {
		s.mu.Unlock()
		return false
	}
	v := videoResultSnapshot(acc, rt)
	if v == nil {
		v = &core.VideoResult{TempCount: -1}
	}
	update(v)
	rt.VideoResult = v
	s.Runtime[acc.ID] = rt
	rec := buildInFlightRecordLocked(acc, rt, time.Now())
	s.mu.Unlock()
	if rec != nil {
		s.upsertInFlight(*rec)
	}
	return true
}

func (s *Service) RevealVideoDownload(rec core.HistoryRecord) {
	dir, err := s.localDownloadDir()
	if err == nil && rec.VideoResult != nil && s.revealFileFn != nil {
		for _, name := range rec.VideoResult.Downloads {
			if !filepath.IsLocal(name) || sanitizeLocalOutputFilename(name) != name {
				continue
			}
			switch strings.ToLower(filepath.Ext(name)) {
			case ".mp4", ".webm", ".mov", ".mkv", ".gif":
				file := filepath.Join(dir, name)
				if info, err := os.Lstat(file); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
					s.revealFileFn(file)
					return
				}
			}
		}
	}
	s.ShowProblem("原下载目录中找不到成片", "文件可能已移动，请按文件名在本机查找。")
}
