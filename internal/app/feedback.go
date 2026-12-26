package app

import (
	"strings"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/colab"
	"github.com/LJMStark/Colab-Tools/internal/core"
)

type ProblemAction string

const (
	ChangePlan ProblemAction = "更换方案"
	AdjustGPU  ProblemAction = "调整设置"
	EditModel  ProblemAction = "修改模型参数"
)

// Problem stays readable until acknowledged. It never participates in the
// confirmation channel used for Drive authorization and shutdown decisions.
type Problem struct {
	ID        uint64
	Title     string
	Message   string
	RawDetail string
	AccountID string
	Action    ProblemAction
}

func hardwareProblem(accountID string, conflict *core.HardwareConflict) Problem {
	p := Problem{Title: conflict.Title, Message: conflict.Message, AccountID: accountID}
	switch conflict.Resolution {
	case core.ChooseCompatiblePlan:
		p.Action = ChangePlan
	case core.ChooseTargetGPU:
		p.Action = AdjustGPU
	}
	return p
}

func (s *Service) clearToastLocked() {
	if s.toastTimer != nil {
		s.toastTimer.Stop()
		s.toastTimer = nil
	}
	s.ToastMessage = ""
}

// ShowToast is only for short confirmations and progress updates.
func (s *Service) ShowToast(msg string) {
	s.mu.Lock()
	if s.serviceClosed || len(s.problems) > 0 {
		s.mu.Unlock()
		return
	}
	s.clearToastLocked()
	s.ToastMessage = msg
	var timer *time.Timer
	timer = time.AfterFunc(3500*time.Millisecond, func() {
		s.mu.Lock()
		if s.toastTimer != timer {
			s.mu.Unlock()
			return
		}
		s.ToastMessage = ""
		s.toastTimer = nil
		s.mu.Unlock()
		s.notifyUI()
	})
	s.toastTimer = timer
	s.mu.Unlock()
	s.notifyUI()
}

func (s *Service) ShowProblem(title, message string) {
	s.showProblem(Problem{Title: title, Message: message})
}

func (s *Service) ShowProblemWithDetail(title, message, detail string) {
	s.showProblem(Problem{Title: title, Message: message, RawDetail: detail})
}

func (s *Service) showProblem(p Problem) {
	p.Message = strings.TrimSpace(p.Message)
	if p.RawDetail != "" {
		p.RawDetail = colab.SanitizeCLIErrorOutput(p.RawDetail)
	}
	s.mu.Lock()
	if s.serviceClosed {
		s.mu.Unlock()
		return
	}
	for _, other := range s.problems {
		other.ID = 0
		if other == p {
			s.mu.Unlock()
			return
		}
	}
	s.clearToastLocked()
	s.problemSeq++
	p.ID = s.problemSeq
	s.problems = append(s.problems, p)
	s.mu.Unlock()
	s.notifyUI()
}

// The main window and tray may have rendered the same message.
func (s *Service) DismissProblem(id uint64) bool {
	s.mu.Lock()
	if len(s.problems) == 0 || s.problems[0].ID != id {
		s.mu.Unlock()
		return false
	}
	s.problems[0] = Problem{}
	s.problems = s.problems[1:]
	s.mu.Unlock()
	s.notifyUI()
	return true
}
