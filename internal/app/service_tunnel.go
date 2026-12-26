package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/LJMStark/Colab-Tools/internal/core"
	"github.com/LJMStark/Colab-Tools/internal/integrations"
	"github.com/LJMStark/Colab-Tools/internal/runner"
	"github.com/LJMStark/Colab-Tools/internal/vault"
	"github.com/google/uuid"
)

// tunnelStderrBuffer 线程安全地记录 SSH 隧道进程最后 4KB 的 stderr 输出，用于诊断 HTTP 429 / 连接故障。
type tunnelStderrBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (b *tunnelStderrBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	const maxBytes = 4096
	if len(p) >= maxBytes {
		b.buf = append(b.buf[:0], p[len(p)-maxBytes:]...)
		return len(p), nil
	}
	if len(b.buf)+len(p) > maxBytes {
		drop := len(b.buf) + len(p) - maxBytes
		b.buf = append([]byte(nil), b.buf[drop:]...)
	}
	b.buf = append(b.buf, p...)
	return len(p), nil
}

func (b *tunnelStderrBuffer) String() string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(runner.StripCR(string(b.buf)))
}

// Integrations, SSH Tunnel, Terminal & Browser Actions

func (s *Service) modelKeyForConnection(acc core.AccountProfile, rt core.AccountRuntimeState) (string, error) {
	s.modelKeyMu.Lock()
	defer s.modelKeyMu.Unlock()
	live := s.StateFor(acc.ID)
	if live.PublicURL != rt.PublicURL || live.ActiveEndpoint != rt.ActiveEndpoint {
		return "", errors.New("模型连接已更换")
	}
	rt = live
	if rt.PublicURL == "" || !rt.Phase.IsRunning() || rt.ActiveEndpoint == "" || rt.LLMURLBoundEndpoint != rt.ActiveEndpoint || rt.DeployRunning || !rt.ServerHealthy {
		return "", errors.New("模型尚未就绪")
	}
	if rt.LLMKeyURL == rt.PublicURL {
		if key, err := s.Vault.LoadLLMAPIKey(acc.ID); err == nil && key != "" {
			return key, nil
		}
	}
	ctx, cancel := s.serviceContext()
	defer cancel()
	key := s.Engine.FetchRemoteAPIKeySafely(ctx, core.SessionEffectiveProfile(acc, rt))
	if key == "" {
		return "", errors.New("未能读取本次连接的密钥")
	}
	if cur := s.StateFor(acc.ID); cur.ActiveEndpoint != rt.ActiveEndpoint || cur.PublicURL != rt.PublicURL {
		return "", errors.New("模型连接已更换")
	}
	if err := s.Vault.SaveLLMAPIKey(acc.ID, key); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.Runtime[acc.ID]
	if cur.ActiveEndpoint != rt.ActiveEndpoint || cur.PublicURL != rt.PublicURL {
		return "", errors.New("模型连接已更换")
	}
	cur.LLMKeyURL = rt.PublicURL
	s.Runtime[acc.ID] = cur
	return key, nil
}

func (s *Service) SyncAllEnabledClients(accountID string, silent bool) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	rt := s.StateFor(accountID)
	if rt.PublicURL == "" {
		if !silent {
			s.ShowProblem("暂时无法同步编程工具", "模型地址还没准备好，请等模型就绪后再同步。")
		}
		return
	}
	apiKey, keyErr := s.modelKeyForConnection(acc, rt)
	if keyErr != nil {
		if !silent {
			s.ShowProblem("暂时无法同步编程工具", "尚未取得当前模型的密钥，请稍后再同步。")
		}
		return
	}
	ids := integrations.IdentifiersForAccount(accountID)
	var synced []string
	var errs []string
	var details []string
	var ccSynced, ocSynced, cxSynced bool

	if acc.AutoSyncCCSwitch {
		if _, err := integrations.SyncCCSwitch(acc.CCSwitchProviderID, acc.CCSwitchName, rt.PublicURL, apiKey, rt.ModelAlias, rt.ContextLimit, rt.ShortGPUName(), acc.DisplayName, "", ""); err != nil {
			errs = append(errs, ccSwitchErrorMessage(err))
		} else {
			ccSynced = true
			synced = append(synced, "CC Switch")
		}
	}
	if acc.AutoSyncOpenCode {
		if _, err := integrations.SyncOpenCode(rt.PublicURL, rt.ModelAlias, ids.OpenCodeProviderKey, ids.EnvKey, fmt.Sprintf("Colab (%s)", acc.DisplayName), "", ""); err != nil {
			errs = append(errs, "请检查 OpenCode 配置文件的格式和写入权限后重试。")
			details = append(details, "OpenCode: "+err.Error())
		} else {
			ocSynced = true
			synced = append(synced, "OpenCode")
		}
	}
	if acc.AutoSyncCodex {
		if _, err := integrations.SyncCodexCLI(rt.PublicURL, rt.ModelAlias, ids.CodexTableKey, ids.EnvKey, fmt.Sprintf("Colab (%s)", acc.DisplayName), "", ""); err != nil {
			errs = append(errs, "请检查 Codex 配置文件的格式和写入权限后重试。")
			details = append(details, "Codex: "+err.Error())
		} else {
			cxSynced = true
			synced = append(synced, "Codex CLI")
		}
	}
	s.mu.Lock()
	if c := s.Runtime[accountID]; c.PublicURL == rt.PublicURL && c.ActiveEndpoint == rt.ActiveEndpoint {
		c.CCSwitchSynced, c.OpenCodeSynced, c.CodexSynced = ccSynced, ocSynced, cxSynced
		s.Runtime[accountID] = c
	}
	s.mu.Unlock()
	s.notifyUI()
	if !silent {
		if len(errs) > 0 {
			s.ShowProblemWithDetail("编程工具未能全部同步", strings.Join(errs, "\n"), strings.Join(details, "\n"))
		} else if len(synced) > 0 {
			s.ShowToast("已安全同步至：" + strings.Join(synced, " / "))
		} else {
			s.ShowProblem("还没有选择同步目标", "请先在模型参数中选择至少一个编程工具。")
		}
	}
}

func ccSwitchErrorMessage(err error) string {
	switch {
	case errors.Is(err, integrations.ErrDatabaseNotFound):
		return "请先打开一次 CC Switch，再点「启用 CC Switch」。"
	case errors.Is(err, integrations.ErrCCSwitchProxy):
		return integrations.ErrCCSwitchProxy.Error()
	case errors.Is(err, integrations.ErrMalformedConfig):
		return "无法读取配置。请检查 CC Switch 和 Claude Code 的设置后重试。"
	default:
		return "CC Switch 同步失败。请检查渠道和文件权限后重试。"
	}
}

// ActivateCCSwitchNow writes all proxy parameters into CC Switch, sets this account's provider as active,
// and updates ~/.claude/settings.json so Claude Code / CC Switch works immediately without extra clicks.
func (s *Service) ActivateCCSwitchNow(accountID string) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	if !acc.AutoSyncCCSwitch {
		acc.AutoSyncCCSwitch = true
		s.UpdateAccount(acc)
	}
	rt := s.StateFor(accountID)
	if rt.PublicURL == "" {
		s.ShowProblem("还不能启用 CC Switch", "请等模型就绪后再试。")
		return
	}
	apiKey, keyErr := s.modelKeyForConnection(acc, rt)
	if keyErr != nil || strings.TrimSpace(apiKey) == "" {
		s.ShowProblem("还不能启用 CC Switch", "暂未读取到云端 API 密钥，请等模型启动完成后再试。")
		return
	}
	msg, err := integrations.ActivateCCSwitch(
		acc.CCSwitchProviderID, acc.CCSwitchName, rt.PublicURL, apiKey,
		rt.ModelAlias, rt.ContextLimit, rt.ShortGPUName(), acc.DisplayName,
		"", "", "",
	)
	if err != nil {
		s.ShowProblem("未能启用 CC Switch", ccSwitchErrorMessage(err))
		return
	}
	s.mu.Lock()
	c := s.Runtime[accountID]
	if c.PublicURL != rt.PublicURL || c.ActiveEndpoint != rt.ActiveEndpoint {
		s.mu.Unlock()
		return
	}
	c.CCSwitchSynced = true
	s.Runtime[accountID] = c
	s.mu.Unlock()
	s.notifyUI()
	s.ShowToast(msg)
}

func (s *Service) LaunchClaudeTerminal(accountID string) {
	if _, ok := s.accountByID(accountID); !ok {
		return
	}
	rt := s.StateFor(accountID)
	if rt.PublicURL == "" || rt.LLMKeyURL != rt.PublicURL {
		s.ShowProblem("模型服务尚未在线", "请等模型就绪后再打开 Claude Code。")
		return
	}
	apiKey, err := s.Vault.LoadLLMAPIKey(accountID)
	if err != nil || strings.TrimSpace(apiKey) == "" {
		s.ShowProblem("未能读取模型密钥", "请先确认模型已部署完成，再打开 Claude Code。")
		return
	}
	ids := integrations.IdentifiersForAccount(accountID)
	go func() {
		if err := openClaudeTerminal(rt.PublicURL, rt.ModelAlias, apiKey, ids.EnvKey); err != nil {
			s.ShowProblem("没能打开 Claude 终端", "这次操作不影响云端计费。请确认已在本机安装 Claude Code，再重试。")
		} else {
			s.ShowToast("已在独立终端安全拉起 Claude Code")
		}
	}()
}

func (s *Service) writeEphemeralADC(acc core.AccountProfile, prefix, loadErrMsg, writeErrMsg string, strictMode bool) (string, error) {
	switch acc.AuthMode {
	case core.AuthIsolatedVaultADC:
		raw, err := s.Vault.LoadADCCredentials(acc.ID)
		if err != nil || strings.TrimSpace(raw) == "" {
			return "", errors.New(loadErrMsg)
		}
		p, err := s.Vault.WriteEphemeralFile(prefix, "json", []byte(raw))
		if err != nil || p == "" {
			return "", errors.New(writeErrMsg)
		}
		return p, nil
	case core.AuthSystemDefaultOAuth2, "":
		return "", nil
	default:
		if strictMode {
			return "", errors.New("无法识别账号认证模式，已拒绝打开终端")
		}
		return "", nil
	}
}

func (s *Service) comfyTunnelTimeoutsLocked() (time.Duration, time.Duration) {
	waitTimeout := s.comfyTunnelWaitTimeout
	if waitTimeout <= 0 {
		waitTimeout = 22 * time.Second
	}
	retryPause := s.comfyRetryPause
	if retryPause <= 0 {
		retryPause = 4 * time.Second
	}
	return waitTimeout, retryPause
}

func (s *Service) comfyTunnelTimeouts() (time.Duration, time.Duration) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.comfyTunnelTimeoutsLocked()
}

func isSSH429Hint(errText string) bool {
	return strings.Contains(strings.ToLower(errText), "already-active ssh session") || strings.Contains(errText, "429")
}

func (s *Service) tryBeginRuntimeOp(
	accountID string,
	check func(core.AccountRuntimeState) (title, message string),
	set func(*core.AccountRuntimeState, bool),
) (core.AccountRuntimeState, func(), bool) {
	s.mu.Lock()
	rt := s.Runtime[accountID]
	if title, msg := check(rt); msg != "" {
		s.mu.Unlock()
		if title != "" {
			s.ShowProblem(title, msg)
		} else {
			s.ShowToast(msg)
		}
		return core.AccountRuntimeState{}, nil, false
	}
	set(&rt, true)
	s.Runtime[accountID] = rt
	s.mu.Unlock()
	s.notifyUI()
	done := func() {
		s.mutateAndNotify(func() {
			if cur, exists := s.Runtime[accountID]; exists {
				set(&cur, false)
				s.Runtime[accountID] = cur
			}
		})
	}
	return rt, done, true
}

func (s *Service) OpenCloudTerminal(accountID string) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	rt := s.StateFor(accountID)
	if !rt.Phase.IsRunning() {
		s.ShowProblem("暂时无法打开终端", "请先回到主页开机，等算力实例运行后再试。")
		return
	}
	if rt.IsFreeRuntimeRestricted(acc) {
		s.ShowProblem("免费版不支持云端终端", "请点「Colab 网页」进入云端后台。")
		return
	}

	sockPath := ""
	reuseSock := false
	if rt.SSHTunnelActive {
		sockPath = sshControlSocketPath(acc.ID, acc.SessionName)
		reuseSock = canReuseSSHControlSocket(sockPath)
	}
	adcPath := ""
	if !reuseSock {
		var err error
		adcPath, err = s.writeEphemeralADC(acc, "term-adc",
			"无法读取该隔离账号的凭据，已取消打开终端以防跨账号连接",
			"无法创建临时凭据文件，已取消打开终端",
			true,
		)
		if err != nil {
			s.ShowProblem("未能打开云端终端", err.Error())
			return
		}
	}
	shellCmd, reused, launchErr := buildCloudTerminalShellCmd(s.OSRunner, acc, sockPath, reuseSock, adcPath)
	if reused && adcPath != "" {
		vault.ShredAndRemove(adcPath)
	}

	s.mu.RLock()
	opener := s.terminalOpener
	s.mu.RUnlock()
	if launchErr == nil {
		if opener == nil {
			launchErr = openCloudTerminalCommand(shellCmd, adcPath)
		} else {
			launchErr = opener(shellCmd)
		}
	}
	if launchErr != nil {
		if !reused && adcPath != "" {
			vault.ShredAndRemove(adcPath)
		}
		s.ShowProblem("打开云端终端失败", "这次操作不影响云端计费。请检查本机终端环境，再点「云端终端」重试。")
		return
	}
	if reused {
		s.ShowToast("已在独立终端打开云端后台（复用加密通道）")
	} else {
		s.ShowToast("已在独立终端连接云端后台")
	}
}

func pickAvailableLocalPort(preferred int, used map[int]bool) int {
	isFree := func(p int) bool {
		if p < 1024 || p > 65535 || used[p] {
			return false
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err != nil {
			return false
		}
		_ = ln.Close()
		return true
	}
	if isFree(preferred) {
		return preferred
	}
	for offset := 1; offset <= 32; offset++ {
		if isFree(preferred + offset) {
			return preferred + offset
		}
	}
	if ln, err := net.Listen("tcp", "127.0.0.1:0"); err == nil {
		addr := ln.Addr().(*net.TCPAddr)
		_ = ln.Close()
		return addr.Port
	}
	return preferred
}

func (s *Service) startSSHTunnelInternalWithPreferredPort(accountID, expectedEndpoint string, preferredPort int) (int, *tunnelStderrBuffer, error) {
	s.mu.Lock()
	if s.sshStarting[accountID] {
		s.mu.Unlock()
		return 0, nil, errSSHTunnelStarting
	}
	if expectedEndpoint != "" {
		curRT := s.Runtime[accountID]
		if !curRT.Phase.IsRunning() || curRT.ActiveEndpoint != expectedEndpoint {
			s.mu.Unlock()
			return 0, nil, context.Canceled
		}
		if curRT.SSHTunnelActive && curRT.ActiveSSHTunnelPort != nil {
			existingPort := *curRT.ActiveSSHTunnelPort
			s.mu.Unlock()
			return existingPort, nil, nil
		}
	}
	s.sshStarting[accountID] = true
	usedPorts := map[int]bool{}
	for id, rt := range s.Runtime {
		if id != accountID && rt.SSHTunnelActive && rt.ActiveSSHTunnelPort != nil {
			usedPorts[*rt.ActiveSSHTunnelPort] = true
		}
	}
	starter := s.sshStarter
	_, hadExisting := s.sshTunnels[accountID]
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.sshStarting, accountID)
		s.mu.Unlock()
	}()
	if hadExisting && expectedEndpoint == "" {
		s.StopSSHTunnel(accountID)
	}
	if starter == nil {
		starter = startSSHTunnelProcess
	}

	acc, ok := s.accountByID(accountID)
	if !ok {
		return 0, nil, fmt.Errorf("未找到账号")
	}
	rt := s.StateFor(accountID)
	if !rt.Phase.IsRunning() || rt.IsFreeRuntimeRestricted(acc) {
		return 0, nil, fmt.Errorf("当前实例未运行或受免费版配额限制")
	}
	if expectedEndpoint != "" && rt.ActiveEndpoint != expectedEndpoint {
		return 0, nil, context.Canceled
	}
	effAcc := core.SessionEffectiveProfile(acc, rt)
	remotePort := effAcc.RemoteServicePort
	if rt.DetectedServicePort != nil {
		remotePort = *rt.DetectedServicePort
	}
	targetLocalPort := effAcc.LocalSSHTunnelPort
	if preferredPort >= 1024 && preferredPort <= 65535 {
		targetLocalPort = preferredPort
	}
	localPort := pickAvailableLocalPort(targetLocalPort, usedPorts)
	adcPath, adcErr := s.writeEphemeralADC(acc, "ssh-adc",
		"无法读取该账号的隔离凭据（请去「账号」页重新授权）",
		"无法创建临时凭据文件，已取消建立通道",
		false,
	)
	if adcErr != nil {
		return 0, nil, adcErr
	}
	proc, errBuf, err := starter(s.OSRunner, acc, localPort, remotePort, adcPath)
	if err != nil {
		if adcPath != "" {
			vault.ShredAndRemove(adcPath)
		}
		return 0, errBuf, err
	}
	s.mutateAndNotify(func() {
		s.sshTunnels[accountID] = proc
		if adcPath != "" {
			s.sshADCPaths[accountID] = adcPath
		}
		cur := s.Runtime[accountID]
		cur.SSHTunnelActive = true
		p := localPort
		cur.ActiveSSHTunnelPort = &p
		s.Runtime[accountID] = cur
	})

	if proc != nil {
		go func() {
			_ = proc.Wait()
			s.stopSSHTunnel(accountID, proc)
		}()
	}
	return localPort, errBuf, nil
}

func (s *Service) StopSSHTunnel(accountID string) {
	s.stopSSHTunnel(accountID, nil)
}

func (s *Service) stopSSHTunnel(accountID string, onlyMatch *exec.Cmd) {
	s.mu.Lock()
	proc := s.sshTunnels[accountID]
	if onlyMatch != nil && proc != onlyMatch {
		s.mu.Unlock()
		return
	}
	var accSessionName string
	if idx := s.findAccountIndexLocked(accountID); idx >= 0 {
		accSessionName = s.Settings.Accounts[idx].SessionName
	}
	adc := s.sshADCPaths[accountID]
	delete(s.sshTunnels, accountID)
	delete(s.sshADCPaths, accountID)
	if cur, ok := s.Runtime[accountID]; ok {
		cur.SSHTunnelActive = false
		cur.ActiveSSHTunnelPort = nil
		s.Runtime[accountID] = cur
	}
	s.mu.Unlock()
	if proc != nil {
		runner.KillProcessGroup(proc)
	}
	if accSessionName != "" {
		removeSSHControlSocket(accountID, accSessionName)
	}
	if adc != "" {
		vault.ShredAndRemove(adc)
	}
	s.notifyUI()
}

func probeLocalComfyHTTP(port int) bool {
	client := &http.Client{Timeout: 3 * time.Second}
	for _, p := range []string{"/queue", "/"} {
		resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d%s", port, p))
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 500 {
				return true
			}
		}
	}
	return false
}

// establishLocalSSHTunnelOpts unifies SSH tunnel launch, readiness probing, cleanup, and retries across ComfyUI and general WebUIs.
func (s *Service) establishLocalSSHTunnelOpts(
	accountID string,
	expectedEndpoint string,
	preferredPort int,
	maxAttempts int,
	waitTimeout time.Duration,
	retryPause time.Duration,
	requireHTTP bool,
	silent bool,
) (int, string, error) {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	var lastErrText string
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if expectedEndpoint != "" {
			cur := s.StateFor(accountID)
			if !cur.Phase.IsRunning() || cur.ActiveEndpoint != expectedEndpoint {
				return 0, "", context.Canceled
			}
		}
		port, errBuf, startErr := s.startSSHTunnelInternalWithPreferredPort(accountID, expectedEndpoint, preferredPort)
		if errors.Is(startErr, errSSHTunnelStarting) || errors.Is(startErr, context.Canceled) {
			return 0, startErr.Error(), startErr
		}
		if startErr != nil {
			lastErrText = startErr.Error()
		} else {
			addr := fmt.Sprintf("127.0.0.1:%d", port)
			deadline := time.Now().Add(waitTimeout)
			for time.Now().Before(deadline) {
				select {
				case <-s.stopLoops:
					return 0, "", context.Canceled
				default:
				}
				s.mu.RLock()
				_, stillAlive := s.sshTunnels[accountID]
				curEP := s.Runtime[accountID].ActiveEndpoint
				s.mu.RUnlock()
				if expectedEndpoint != "" && curEP != expectedEndpoint {
					return 0, "", context.Canceled
				}
				if !stillAlive {
					break
				}
				if conn, dialErr := net.DialTimeout("tcp", addr, 350*time.Millisecond); dialErr == nil {
					_ = conn.Close()
					if !requireHTTP || probeLocalComfyHTTP(port) {
						return port, "", nil
					}
				}
				time.Sleep(250 * time.Millisecond)
			}
			if errBuf != nil {
				if msg := errBuf.String(); msg != "" {
					lastErrText = msg
				}
			}
		}

		// Never tear down a tunnel belonging to a newer endpoint
		if expectedEndpoint == "" || s.StateFor(accountID).ActiveEndpoint == expectedEndpoint {
			s.StopSSHTunnel(accountID)
		} else {
			return 0, "", context.Canceled
		}
		if attempt < maxAttempts {
			if !silent {
				if isSSH429Hint(lastErrText) {
					s.ShowToast("检测到旧 SSH 连接占坑，正在自动清理并在几秒后重连…")
				} else {
					s.ShowToast("本机加密通道暂未连通，正在清理旧连接并自动重试…")
				}
			}
			select {
			case <-time.After(retryPause):
			case <-s.stopLoops:
				return 0, "", context.Canceled
			}
		}
	}
	return 0, lastErrText, errors.New("tunnel unreachable")
}

// ReconnectSSHTunnelSilently restores a local SSH tunnel on preferredPort after an in-app restart upgrade
// for the exact expectedEndpoint, without invoking URLOpener or presenting blocking error dialogs.
func (s *Service) ReconnectSSHTunnelSilently(accountID, expectedEndpoint string, preferredPort int) bool {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return false
	}
	s.mu.Lock()
	rt := s.Runtime[accountID]
	if !rt.Phase.IsRunning() || (expectedEndpoint != "" && rt.ActiveEndpoint != expectedEndpoint) || rt.DeployRunning || !rt.ServerHealthy || rt.IsFreeRuntimeRestricted(acc) {
		s.mu.Unlock()
		return false
	}
	if rt.SSHTunnelActive && rt.ActiveSSHTunnelPort != nil {
		s.mu.Unlock()
		return true
	}
	waitTimeout, retryPause := s.comfyTunnelTimeoutsLocked()
	s.mu.Unlock()

	port, _, err := s.establishLocalSSHTunnelOpts(accountID, expectedEndpoint, preferredPort, 2, waitTimeout, retryPause, true, true)
	if err != nil {
		return false
	}
	s.ShowToast(fmt.Sprintf("重启升级完成，已静默恢复本地通道（127.0.0.1:%d）", port))
	return true
}

// OpenComfyUI 一键通过本机加密 SSH 隧道直达 ComfyUI（严禁暴露无密码公网 cloudflared 链接）。
func (s *Service) OpenComfyUI(accountID string) {
	s.openCanvas(accountID, "", "")
}

func (s *Service) OpenH3Workflow(accountID, endpoint, id string) {
	if endpoint == "" || id == "" {
		s.ShowProblem("工作流尚未就绪", "请先刷新状态，再打开工作流。")
		return
	}
	s.openCanvas(accountID, endpoint, id)
}

func (s *Service) openCanvas(accountID, endpoint, workflowID string) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}

	targetCurrent := func(st core.AccountRuntimeState) bool {
		if endpoint == "" {
			return true
		}
		return st.Phase.IsRunning() && st.ActiveEndpoint == endpoint && st.ServerHealthy &&
			!st.DeployRunning && !st.DeployPreLaunch && !st.DeployFailed &&
			(workflowID == "" || st.H3Workflow.ID == workflowID && st.H3Workflow.Valid())
	}
	const workflowChanged = "工作流或算力实例已变更，请在主页重新选择。"
	rt, finishOpen, started := s.tryBeginRuntimeOp(
		accountID,
		func(st core.AccountRuntimeState) (string, string) {
			if !targetCurrent(st) {
				return "未打开工作流", workflowChanged
			}
			if st.ComfyOpening {
				return "", "正在为你连接 ComfyUI，请稍等几秒…"
			}
			return "", ""
		},
		func(st *core.AccountRuntimeState, v bool) { st.ComfyOpening = v },
	)
	if !started {
		return
	}
	defer finishOpen()
	waitTimeout, retryPause := s.comfyTunnelTimeouts()

	if !rt.Phase.IsRunning() {
		s.DeployNow(accountID)
		return
	}
	if rt.DeployRunning {
		step := strings.TrimSpace(rt.WorkloadMetricValue + " " + rt.WorkloadMetricUnit)
		if step != "" {
			s.ShowToast(fmt.Sprintf("ComfyUI 正在自动部署中（%s），装好后会自动打开", step))
		} else {
			s.ShowToast("ComfyUI 正在自动部署中，可点「查看日志」看进度")
		}
		return
	}
	if rt.DeployFailed {
		s.ShowProblem("上次云端部署中断", "算力实例仍在运行。请点「查看日志」排查或点「重新部署」。")
		return
	}
	if !rt.ServerHealthy {
		s.ShowToast("正在为你自动安装 ComfyUI，装好后会自动弹出浏览器")
		go s.launchVideoDeployFlow(core.SessionEffectiveProfile(acc, rt))
		return
	}
	if rt.IsFreeRuntimeRestricted(acc) {
		svcCtx, cancelSvcCtx := s.serviceContext()
		defer cancelSvcCtx()
		colabURL := s.Engine.ResolveColabURL(svcCtx, acc, acc.SessionName)
		s.PresentActionPrompt(&core.UserActionPrompt{
			ID:            uuid.New().String(),
			Kind:          core.PromptComfyHelp,
			AccountID:     acc.ID,
			Title:         "免费版不支持本机加密通道",
			Message:       "Google 免费版不开放本机 SSH 隧道；为保护创作资产，本软件已禁用视频模式无密码公网链接。请点击下方打开 Colab 官方网页操作，或升级付费版使用一键私连。",
			URL:           colabURL,
			PrimaryLabel:  "打开 Colab 网页",
			PrimaryAction: "open_colab",
			CancelLabel:   "关闭",
		})
		return
	}

	openLocal := func(port int) {
		addr := fmt.Sprintf("http://127.0.0.1:%d", port)
		if current := s.StateFor(accountID); !sameSession(rt, current) || !targetCurrent(current) {
			s.ShowProblem("未打开工作流", workflowChanged)
			return
		}
		if workflowID != "" {
			addr += "#colab-tools=" + workflowID
		}
		s.openURL(addr)
	}
	if rt.SSHTunnelActive && rt.ActiveSSHTunnelPort != nil {
		existingPort := *rt.ActiveSSHTunnelPort
		if probeLocalComfyHTTP(existingPort) {
			openLocal(existingPort)
			return
		}
		s.StopSSHTunnel(accountID)
	}

	port, lastErrText, err := s.establishLocalSSHTunnelOpts(accountID, endpoint, 0, 2, waitTimeout, retryPause, true, false)
	if err == nil {
		openLocal(port)
		return
	}
	if errors.Is(err, errSSHTunnelStarting) {
		s.ShowToast(err.Error())
		return
	}
	if errors.Is(err, context.Canceled) {
		return
	}

	svcCtx, cancelSvcCtx := s.serviceContext()
	defer cancelSvcCtx()
	colabURL := s.Engine.ResolveColabURL(svcCtx, acc, acc.SessionName)
	reasonHint := "本机加密通道两次尝试均未连通。"
	if isSSH429Hint(lastErrText) {
		reasonHint = "Google 检测到云端还有一个没关干净的旧 SSH 连接（通常等十几秒会自动释放）。"
	}
	s.PresentActionPrompt(&core.UserActionPrompt{
		ID:             uuid.New().String(),
		Kind:           core.PromptComfyHelp,
		AccountID:      acc.ID,
		Title:          "本机加密通道暂未连通",
		Message:        reasonHint + "请点击「重新连接本机通道」再试，或点击「重新部署」刷新云端画布，也可打开 Colab 官方网页查看。",
		URL:            colabURL,
		PrimaryLabel:   "重新连接本机通道",
		SecondaryLabel: "重新部署 ComfyUI",
		CancelLabel:    "关闭",
	})
}

func (s *Service) OpenWorkloadWebUI(accountID string) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	rt := s.StateFor(accountID)
	if rt.DisplayUIURL != "" {
		s.openURL(rt.DisplayUIURL)
		return
	}
	if rt.ActiveSSHTunnelPort != nil && rt.SSHTunnelActive {
		port := *rt.ActiveSSHTunnelPort
		addr := fmt.Sprintf("127.0.0.1:%d", port)
		if conn, err := net.DialTimeout("tcp", addr, 350*time.Millisecond); err == nil {
			_ = conn.Close()
			s.openURL("http://" + addr)
			return
		}
		s.StopSSHTunnel(accountID)
	} else if rt.ActiveSSHTunnelPort != nil {
		s.openURL(fmt.Sprintf("http://127.0.0.1:%d", *rt.ActiveSSHTunnelPort))
		return
	}
	if !rt.Phase.IsRunning() {
		s.ShowProblem("暂时无法打开工作界面", "请先回到主页开机，等算力实例运行后再试。")
		return
	}
	sessionRecipe, _, _, sessionEnableLLM := rt.EffectiveSessionState(acc)
	if sessionRecipe.IsVideoComfy() && !sessionEnableLLM {
		go s.OpenComfyUI(accountID)
		return
	}
	if sessionEnableLLM {
		s.ShowProblem("大模型代理没有独立的工作界面", "请直接使用「同步工具」或「Claude 终端」。")
		return
	}
	if rt.IsFreeRuntimeRestricted(acc) {
		s.ShowProblem("免费版不支持本机加密通道", "请前往 Colab 网页操作。")
		return
	}

	_, finishOpen, started := s.tryBeginRuntimeOp(
		accountID,
		func(st core.AccountRuntimeState) (string, string) {
			if st.ComfyOpening {
				return "", "正在为你建立本机加密通道，请稍等几秒…"
			}
			return "", ""
		},
		func(st *core.AccountRuntimeState, v bool) { st.ComfyOpening = v },
	)
	if !started {
		return
	}
	waitTimeout, _ := s.comfyTunnelTimeouts()

	s.ShowToast("正在自动建立本机加密通道并打开 WebUI…")
	go func() {
		defer finishOpen()

		port, errText, err := s.establishLocalSSHTunnelOpts(accountID, "", 0, 1, waitTimeout, 0, false, false)
		if err == nil {
			s.openURL(fmt.Sprintf("http://127.0.0.1:%d", port))
			return
		}
		if errors.Is(err, errSSHTunnelStarting) {
			s.ShowToast(err.Error())
			return
		}
		if errors.Is(err, context.Canceled) {
			return
		}
		if isSSH429Hint(errText) {
			s.ShowProblem("工作界面尚未连接", "旧连接已清理。请稍等十几秒，再点一次「打开工作界面」。")
		} else if errText != "" {
			s.ShowProblemWithDetail("工作界面尚未连接", "本机通道暂未连通，请检查云端服务是否已启动。", errText)
		} else {
			s.ShowProblem("工作界面尚未连接", "本机通道暂未连通，请确认云端服务已在对应端口启动。")
		}
	}()
}

func buildComfyViewURL(port int, item core.SessionVideoOutput) string {
	q := url.Values{}
	q.Set("filename", item.Filename)
	if item.Subfolder != "" {
		q.Set("subfolder", item.Subfolder)
	}
	outType := item.Type
	if outType == "" {
		outType = "output"
	}
	q.Set("type", outType)
	return fmt.Sprintf("http://127.0.0.1:%d/view?%s", port, q.Encode())
}

func sanitizeLocalOutputFilename(raw string) string {
	base := filepath.Base(strings.TrimSpace(raw))
	if base == "" || base == "." || base == ".." || strings.HasPrefix(base, ".") {
		return ""
	}
	base = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\\:`, r) || r < 32 || (runtime.GOOS == "windows" && strings.ContainsRune(`<>"|?*`, r)) {
			return '_'
		}
		return r
	}, base)
	if runtime.GOOS == "windows" {
		base = strings.TrimRight(base, ". ")
		if base != "" && !filepath.IsLocal(base) {
			base = "_" + base
		}
	}
	return base
}

// publishUniqueTempFile atomically publishes an exclusive temp file to a unique non-clobbering filename in destDir.
// Uses os.Link so concurrent downloads across accounts can never overwrite each other's files.
func publishUniqueTempFile(tmpPath, destDir, safeName string) (string, error) {
	ext := filepath.Ext(safeName)
	stem := strings.TrimSuffix(safeName, ext)
	for i := 1; i < 1000; i++ {
		name := safeName
		if i > 1 {
			name = fmt.Sprintf("%s-%d%s", stem, i, ext)
		}
		target := filepath.Join(destDir, name)
		err := os.Link(tmpPath, target)
		if err == nil {
			_ = os.Remove(tmpPath)
			return target, nil
		}
		if errors.Is(err, os.ErrExist) {
			continue
		}
		// Fallback for filesystems without hard-link support: O_CREATE|O_EXCL copy
		f, fErr := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if errors.Is(fErr, os.ErrExist) {
			continue
		}
		if fErr != nil {
			return "", fErr
		}
		src, sErr := os.Open(tmpPath)
		if sErr != nil {
			_ = f.Close()
			_ = os.Remove(target)
			return "", sErr
		}
		_, cpErr := io.Copy(f, src)
		_ = src.Close()
		cErr := f.Close()
		if cpErr != nil || cErr != nil {
			_ = os.Remove(target)
			if cpErr != nil {
				return "", cpErr
			}
			return "", cErr
		}
		_ = os.Remove(tmpPath)
		return target, nil
	}
	return "", errors.New("下载目录同名文件过多，请先清理后再试")
}

func (s *Service) localDownloadDir() (string, error) {
	dir := s.downloadBaseDir
	if strings.TrimSpace(dir) == "" {
		downloads, err := localDownloadsDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(downloads, "ColabTools")
	}
	return dir, nil
}

func (s *Service) resolveLocalDownloadDir() (string, error) {
	dir, err := s.localDownloadDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

func (s *Service) ensureLocalComfyPort(accountID string, acc core.AccountProfile, rt core.AccountRuntimeState) (int, error) {
	if rt.SSHTunnelActive && rt.ActiveSSHTunnelPort != nil && probeLocalComfyHTTP(*rt.ActiveSSHTunnelPort) {
		return *rt.ActiveSSHTunnelPort, nil
	}
	if rt.IsFreeRuntimeRestricted(acc) {
		return 0, errors.New("免费版不支持本机加密通道")
	}
	waitTimeout, retryPause := s.comfyTunnelTimeouts()
	port, _, err := s.establishLocalSSHTunnelOpts(accountID, "", 0, 2, waitTimeout, retryPause, true, false)
	return port, err
}

// PreviewLatestSessionVideo opens the newest video produced in the current session via the encrypted local ComfyUI tunnel.
func (s *Service) PreviewLatestSessionVideo(accountID string) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	rt := s.StateFor(accountID)
	if !rt.Phase.IsRunning() {
		s.ShowProblem("算力实例已停止", "请前往网盘或本机下载目录查看成片。")
		return
	}
	if len(rt.SessionOutputs) == 0 {
		s.ShowToast("本次开机还没有可预览的新视频")
		return
	}
	port, err := s.ensureLocalComfyPort(accountID, acc, rt)
	if err != nil {
		s.ShowProblem("暂时无法预览成片", "本机加密通道暂未连通。请先打开画布再试。")
		return
	}
	s.openURL(buildComfyViewURL(port, rt.SessionOutputs[0]))
}

// DownloadLatestSessionVideo downloads the newest video produced in the current session to ~/Downloads/ColabTools/.
func (s *Service) DownloadLatestSessionVideo(accountID string) {
	s.downloadSessionOutputs(accountID, false)
}

func (s *Service) DownloadAllTempVideos(accountID string) {
	s.downloadSessionOutputs(accountID, true)
}

func (s *Service) downloadSessionOutputs(accountID string, allTemporary bool) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	expected := s.StateFor(accountID)
	if !allTemporary && len(expected.SessionOutputs) == 0 {
		s.ShowToast("本次开机还没有可下载的新视频")
		return
	}
	rt, finishDownload, started := s.tryBeginRuntimeOp(
		accountID,
		func(st core.AccountRuntimeState) (string, string) {
			if !sameSession(st, expected) {
				return "未开始下载", "算力实例已更换，请重新选择要下载的成片。"
			}
			if !st.Phase.IsRunning() {
				return "无法下载临时成片", "算力实例已停止或正在关机。请在记录中查看是否有保存到 Drive 或本机的成片。"
			}
			if st.DownloadingOutput {
				return "", "正在下载成片到本机，请稍候…"
			}
			return "", ""
		},
		func(st *core.AccountRuntimeState, v bool) {
			if sameSession(*st, expected) {
				st.DownloadingOutput = v
			}
		},
	)
	if !started {
		return
	}
	defer finishDownload()
	if !allTemporary {
		s.saveVideoFiles(acc, rt, expected.SessionOutputs[:1], false)
		return
	}
	targets, listErr := s.Engine.ListRemoteTempVideos(context.Background(), acc)
	if !s.updateVideoResult(acc, rt, func(v *core.VideoResult) {
		v.Partial = v.Partial || listErr != nil
		if listErr == nil || len(targets) > 0 {
			v.TempCount = len(targets)
			v.Outputs = mergeVideoOutputs(v.Outputs, targets, "")
			v.ObservedCount = max(v.ObservedCount, len(v.Outputs))
		}
	}) {
		return
	}
	if len(targets) == 0 {
		if listErr == nil {
			s.ShowToast("临时盘未发现成片")
			return
		}
		for _, out := range rt.SessionOutputs {
			if !out.SavedToDrive {
				targets = append(targets, out)
			}
		}
	}
	if len(targets) == 0 {
		s.ShowProblem("无法确认临时盘有哪些成片", "正在打开 ComfyUI。请在关机前手动核对并保存成片。")
		go s.OpenComfyUI(accountID)
		return
	}
	s.saveVideoFiles(acc, rt, targets, listErr != nil)
}

func publishOrRemoveTempFile(tmpPath, destDir, safeName string) (string, error) {
	pub, err := publishUniqueTempFile(tmpPath, destDir, safeName)
	if err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return pub, nil
}

func downloadOutputViaHTTP(client *http.Client, port int, item core.SessionVideoOutput, destDir, safeName string) (string, error) {
	resp, err := client.Get(buildComfyViewURL(port, item))
	if err != nil {
		return "", errors.New("本机通道读取失败")
	}
	defer func() { _ = resp.Body.Close() }()
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if resp.StatusCode != http.StatusOK || strings.Contains(ct, "text/html") || strings.Contains(ct, "application/json") {
		return "", fmt.Errorf("云端返回异常状态 (%d)", resp.StatusCode)
	}
	tmpF, err := os.CreateTemp(destDir, ".colab-dl-*.part")
	if err != nil {
		return "", err
	}
	tmpPath := tmpF.Name()
	written, cpErr := io.Copy(tmpF, resp.Body)
	closeErr := tmpF.Close()
	if cpErr != nil {
		_ = os.Remove(tmpPath)
		return "", cpErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return "", closeErr
	}
	if written <= 0 {
		_ = os.Remove(tmpPath)
		return "", errors.New("云端返回空文件")
	}
	return publishOrRemoveTempFile(tmpPath, destDir, safeName)
}

func (s *Service) downloadOutputViaCLI(acc core.AccountProfile, rt core.AccountRuntimeState, item core.SessionVideoOutput, isExplicitRoot bool, destDir, safeName string) (string, error) {
	outBase := rt.EffectiveOutputDir
	if isExplicitRoot {
		outBase = item.Type
	} else if outBase == "" {
		if acc.UseGoogleDrive && rt.DriveActuallyMounted && acc.DriveOutputDir != "" {
			outBase = acc.DriveOutputDir
		} else {
			outBase = "/content/output"
		}
	}
	remotePath := path.Join(outBase, item.Subfolder, item.Filename)
	tmpF, err := os.CreateTemp(destDir, ".colab-cli-dl-*.part")
	if err != nil {
		return "", err
	}
	tmpPath := tmpF.Name()
	_ = tmpF.Close()
	if err := s.Engine.DownloadRemoteFile(context.Background(), acc, remotePath, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	st, err := os.Lstat(tmpPath)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 {
		_ = os.Remove(tmpPath)
		return "", errors.New("下载文件为空")
	}
	return publishOrRemoveTempFile(tmpPath, destDir, safeName)
}

func (s *Service) saveVideoFiles(acc core.AccountProfile, rt core.AccountRuntimeState, items []core.SessionVideoOutput, incompleteInventory bool) {
	accountID := acc.ID
	destDir, err := s.resolveLocalDownloadDir()
	if err != nil {
		s.ShowProblemWithDetail("无法写入下载目录", "成片还没有保存到本机。请检查下载目录的可用空间和权限，关机前重新下载。", err.Error())
		return
	}

	port, tunnelErr := s.ensureLocalComfyPort(accountID, acc, rt)
	httpClient := &http.Client{Timeout: 120 * time.Second}
	var savedPaths []string
	var failedNames []string
	var lastErr error

	for _, item := range items {
		if !sameSession(rt, s.StateFor(accountID)) {
			return
		}
		safeName := sanitizeLocalOutputFilename(item.Filename)
		if safeName == "" {
			failedNames = append(failedNames, "无法识别文件名的成片")
			lastErr = errors.New("无法识别成片文件名")
			continue
		}
		var publishedPath string

		// 1. Prefer local encrypted SSH tunnel when item belongs to ComfyUI's active output directory
		isExplicitRoot := strings.HasPrefix(item.Type, "/")
		if !isExplicitRoot && tunnelErr == nil && port > 0 {
			if pub, err := downloadOutputViaHTTP(httpClient, port, item, destDir, safeName); err == nil {
				publishedPath = pub
			} else {
				lastErr = err
			}
		}

		// 2. Reliable fallback via official `colab download` into an exclusive 0600 temp file
		if publishedPath == "" {
			if !sameSession(rt, s.StateFor(accountID)) {
				return
			}
			if pub, err := s.downloadOutputViaCLI(acc, rt, item, isExplicitRoot, destDir, safeName); err == nil {
				publishedPath = pub
			} else {
				lastErr = err
			}
		}

		if publishedPath != "" {
			if !s.updateVideoResult(acc, rt, func(v *core.VideoResult) {
				name := filepath.Base(publishedPath)
				if !slices.Contains(v.Downloads, name) {
					v.Downloads = append(v.Downloads, name)
				}
			}) {
				return
			}
			savedPaths = append(savedPaths, publishedPath)
		} else {
			failedNames = append(failedNames, safeName)
		}
	}

	retry := "请重试下载。"
	if incompleteInventory {
		retry = "暂无法确认临时盘其余成片，" + retry
	}
	if len(savedPaths) == 0 {
		errMsg := ""
		if lastErr != nil {
			errMsg = lastErr.Error()
		}
		s.ShowProblemWithDetail("成片未能下载", "暂勿关机。请先检查网络和下载目录。\n"+retry, errMsg)
		return
	}
	if len(failedNames) > 0 {
		s.ShowProblem("部分成片未保存", fmt.Sprintf("已保存 %d/%d 条，暂勿关机。\n%s\n未保存的文件\n%s", len(savedPaths), len(items), retry, strings.Join(failedNames, "\n")))
	} else if incompleteInventory {
		s.ShowProblem("成片清单不完整，暂勿关机", fmt.Sprintf("已保存 %d 条。\n%s", len(savedPaths), retry))
	} else if len(savedPaths) == 1 {
		s.ShowToast("已下回本机：" + filepath.Base(savedPaths[0]))
	} else {
		s.ShowToast(fmt.Sprintf("已将清单中的 %d 份文件下载到本机", len(savedPaths)))
	}
	if s.revealFileFn != nil {
		s.revealFileFn(savedPaths[0])
	}
}

func (s *Service) OpenDriveOutputs(accountID ...string) {
	var acc core.AccountProfile
	hasAcc := false
	if len(accountID) > 0 && strings.TrimSpace(accountID[0]) != "" {
		acc, hasAcc = s.accountByID(accountID[0])
	}
	if !hasAcc {
		acc, hasAcc = s.SelectedAccount()
	}
	queryTerm := "ColabTools"
	authEmail := ""
	if hasAcc {
		authEmail = strings.TrimSpace(acc.Email)
		rt := s.StateFor(acc.ID)
		if len(rt.SessionOutputs) > 0 && rt.SessionOutputs[0].SavedToDrive && strings.TrimSpace(rt.SessionOutputs[0].Filename) != "" {
			queryTerm = strings.TrimSpace(rt.SessionOutputs[0].Filename)
		} else if dir := strings.TrimSpace(acc.DriveOutputDir); dir != "" {
			cleaned := path.Clean(strings.ReplaceAll(dir, `\`, "/"))
			base := path.Base(cleaned)
			if base != "" && base != "." && base != "/" {
				if strings.EqualFold(base, "outputs") {
					parent := path.Base(path.Dir(cleaned))
					if parent != "" && parent != "." && parent != "/" && !strings.EqualFold(parent, "MyDrive") {
						queryTerm = parent
					} else {
						queryTerm = base
					}
				} else {
					queryTerm = base
				}
			}
		}
	}
	s.openDriveSearch(queryTerm, authEmail)
}

func (s *Service) openDriveSearch(queryTerm, authEmail string) {
	target := "https://drive.google.com/drive/search?q=" + url.QueryEscape(queryTerm)
	if authEmail != "" {
		target += "&authuser=" + url.QueryEscape(authEmail)
	}
	s.openURL(target)
}

func (s *Service) OpenColabWebHome(accountID string) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	target := "https://colab.research.google.com/"
	if email := strings.TrimSpace(acc.Email); email != "" {
		target += "?authuser=" + url.QueryEscape(email)
	}
	s.openURL(target)
}

func (s *Service) OpenColabInBrowser(accountID string) {
	acc, ok := s.accountByID(accountID)
	if !ok {
		return
	}
	go func() {
		if u := s.Engine.ResolveColabURL(context.Background(), acc, acc.SessionName); u != "" && s.openURL(u) {
			return
		}
		s.OpenColabWebHome(accountID)
	}()
}

func (s *Service) OpenColabPayPage() {
	s.openURL("https://colab.research.google.com/signup")
}
