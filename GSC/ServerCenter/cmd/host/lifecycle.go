package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"geumyi/servercenter/internal/javaruntime"
	"geumyi/servercenter/internal/loopbackpeer"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type agentActionReq struct {
	Action string `json:"action"`
}

type LaunchStatus struct {
	Phase           string `json:"phase"`
	Message         string `json:"message"`
	Error           string `json:"error,omitempty"`
	Java            string `json:"java,omitempty"`
	JavaHome        string `json:"java_home,omitempty"`
	LogPath         string `json:"log_path,omitempty"`
	PID             int    `json:"pid,omitempty"`
	ExitCode        *int   `json:"exit_code,omitempty"`
	FailureCode     string `json:"failure_code,omitempty"`
	FailureTitle    string `json:"failure_title,omitempty"`
	FailureHint     string `json:"failure_hint,omitempty"`
	FailureSource   string `json:"failure_source,omitempty"`
	FailureLine     string `json:"failure_line,omitempty"`
	FailureDetected string `json:"failure_detected,omitempty"`
	Updated         string `json:"updated"`
}
type launchProcess struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
}

var runtimeMu sync.Mutex
var launchStates = map[string]LaunchStatus{}
var launches = map[string]*launchProcess{}
var serverProcesses = map[string]*processWatch{}
var agentDesired atomic.Bool
var activeAgent *os.Process // guarded by agentStartMu
var activeAgentWatch *processWatch
var activeAgentDone <-chan struct{}
var shuttingDown atomic.Bool
var supervisionPaused atomic.Bool
var hostQuit = make(chan struct{})
var finishShutdown = make(chan struct{}, 1)
var quitOnce sync.Once

func configSnapshot() Config {
	configMu.RLock()
	defer configMu.RUnlock()
	c := cfg
	c.Servers = append([]ServerConfig(nil), cfg.Servers...)
	return c
}
func cachedJavaStats(port int) (JavaStats, bool) {
	statusMu.Lock()
	defer statusMu.Unlock()
	v, ok := javaCache[port]
	return v, ok
}
func cachedTCPListener(port int) bool {
	statusMu.Lock()
	defer statusMu.Unlock()
	_, ok := javaCache[port]
	return ok
}
func launcherLogPath(id string) string {
	return filepath.Join(filepath.Dir(configPath), "logs", id+"-launcher.log")
}
func launchStatus(id string) LaunchStatus {
	runtimeMu.Lock()
	defer runtimeMu.Unlock()
	return launchStates[id]
}
func setLaunchPhase(id, phase, msg, errText string) {
	runtimeMu.Lock()
	defer runtimeMu.Unlock()
	v := launchStates[id]
	v.Phase = phase
	v.Message = msg
	v.Error = errText
	v.Updated = time.Now().Format(time.RFC3339)
	v.LogPath = launcherLogPath(id)
	launchStates[id] = v
}
func recordResult(id, action, msg string, e error) {
	phase := "online"
	if action == "stop" {
		phase = "stopped"
	}
	errText := ""
	if e != nil {
		phase = "error"
		errText = e.Error()
	}
	setLaunchPhase(id, phase, msg, errText)
	if err := os.MkdirAll(filepath.Dir(launcherLogPath(id)), 0755); err != nil {
		return
	}
	f, err := os.OpenFile(launcherLogPath(id), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err == nil {
		defer f.Close()
		fmt.Fprintf(f, "[%s] %s: %s %s\r\n", time.Now().Format(time.RFC3339), action, msg, errText)
	}
}
func setAgentDesired(v bool) {
	if v && shuttingDown.Load() {
		v = false
	}
	if v {
		supervisionPaused.Store(false)
	}
	agentDesired.Store(v)
}
func getAgentDesired() bool { return agentDesired.Load() }
func getLaunch(id string) *launchProcess {
	runtimeMu.Lock()
	defer runtimeMu.Unlock()
	return launches[id]
}
func launchAlive(id string) bool {
	p := getLaunch(id)
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}
func stopLaunchShell(id string) {
	if p := getLaunch(id); p != nil && launchAlive(id) {
		_ = p.cmd.Process.Kill()
	}
}

// forceStopLauncherTree terminates the tracked start.bat/cmd.exe process tree.
// Unlike stopLaunchShell, this intentionally kills child Java processes too.
func forceStopLauncherTree(id string) error {
	p := getLaunch(id)
	if p == nil || !launchAlive(id) || p.cmd == nil || p.cmd.Process == nil {
		return errors.New("start.bat is not running")
	}
	pid := p.cmd.Process.Pid
	if pid <= 0 {
		return errors.New("start.bat PID unavailable")
	}
	if err := killProcessTree(pid); err != nil {
		return err
	}
	appendLauncherNote(id, fmt.Sprintf("start.bat process tree force-stopped (PID %d)", pid))
	return nil
}
func trackedServerAlive(id string) bool {
	runtimeMu.Lock()
	defer runtimeMu.Unlock()
	p := serverProcesses[id]
	if p == nil {
		return false
	}
	if p.alive() {
		return true
	}
	p.close()
	delete(serverProcesses, id)
	return false
}
func trackedServerPID(id string) int {
	runtimeMu.Lock()
	defer runtimeMu.Unlock()
	p := serverProcesses[id]
	if p == nil {
		return 0
	}
	if !p.alive() {
		p.close()
		delete(serverProcesses, id)
		return 0
	}
	return p.pidValue()
}
func rememberServerProcess(s ServerConfig) error {
	if trackedServerAlive(s.ID) {
		return nil
	}
	pid, e := portPID(s.JavaPort)
	if e != nil {
		return e
	}
	p, e := watchPID(pid)
	if e != nil {
		return e
	}
	runtimeMu.Lock()
	defer runtimeMu.Unlock()
	if old := serverProcesses[s.ID]; old != nil {
		old.close()
	}
	serverProcesses[s.ID] = p
	return nil
}

// Resolve the user's existing batch inside the server directory. Both start and
// restart call this function, so they use exactly the same file and environment.
func resolveLaunch(command, dir string) (line, actual string, err error) {
	command = strings.TrimSpace(command)
	if command == "" {
		command = "start.bat"
	}
	plain := strings.Trim(command, "\"")
	ext := strings.ToLower(filepath.Ext(plain))
	if ext == ".bat" || ext == ".cmd" {
		full := plain
		if !filepath.IsAbs(full) {
			full = filepath.Join(dir, full)
		}
		if _, e := os.Stat(full); e != nil {
			if strings.EqualFold(plain, "start.bat") {
				for _, alt := range []string{"start.cmd", "run.bat", "run.cmd", "server.bat", "server.cmd"} {
					p := filepath.Join(dir, alt)
					if info, e := os.Stat(p); e == nil && !info.IsDir() {
						full = p
						break
					}
				}
			}
		}
		info, e := os.Stat(full)
		if e != nil {
			return "", "", fmt.Errorf("start.bat 실행 파일 확인 실패: %s: %w", full, e)
		}
		if info.IsDir() {
			return "", "", fmt.Errorf("배치파일 경로가 폴더입니다: %s", full)
		}
		// One expansion, no CALL second pass: paths containing percent signs remain literal.
		return `"%GSC_LAUNCH_FILE%"`, full, nil
	}
	if strings.ContainsAny(command, "\r\n\x00") {
		return "", "", errors.New("start_command에 줄바꿈이 포함되어 있습니다")
	}
	return command, "", nil
}
func runDetachedCommand(command, dir, id string) error {
	if runtime.GOOS != "windows" {
		return errors.New("Windows only")
	}
	return launchCommand(command, dir, id)
}
func launchCommand(command, dir, id string) error {
	if dir == "" {
		return errors.New("서버 작업 폴더가 없습니다")
	}
	line, actual, e := resolveLaunch(command, dir)
	if e != nil {
		return e
	}
	java, e := javaruntime.Resolve(configSnapshot().Agent.JavaPath)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(filepath.Dir(launcherLogPath(id)), 0755); e != nil {
		return e
	}
	f, e := os.OpenFile(launcherLogPath(id), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if e != nil {
		return e
	}
	c := shellCommand(line)
	c.Dir = dir
	env := os.Environ()
	env = setEnvValue(env, "JAVA_HOME", java.Home)
	env = setEnvValue(env, "PATH", filepath.Dir(java.Executable)+string(os.PathListSeparator)+envValue(env, "PATH"))
	env = setEnvValue(env, "GSC_LAUNCH_FILE", actual)
	c.Env = env
	c.Stdout = f
	c.Stderr = f // cmd syntax failures are captured too, before any batch redirection.
	fmt.Fprintf(f, "\r\n[%s] GSC v%s launcher\r\ndir=%s\r\ncommand=%s\r\njava=%s\r\njava_home=%s\r\njava_version=%s\r\n", time.Now().Format(time.RFC3339), appVersion, dir, command, java.Executable, java.Home, java.Version)
	if e = c.Start(); e != nil {
		fmt.Fprintf(f, "CreateProcess failed: %v\r\n", e)
		f.Close()
		return e
	}
	p := &launchProcess{cmd: c, done: make(chan struct{})}
	runtimeMu.Lock()
	launches[id] = p
	launchStates[id] = LaunchStatus{Phase: "starting", Message: "start.bat 실행 후 서버 응답 확인 중", Java: java.Executable, JavaHome: java.Home, LogPath: launcherLogPath(id), PID: c.Process.Pid, Updated: time.Now().Format(time.RFC3339)}
	runtimeMu.Unlock()
	go func() {
		p.err = c.Wait()
		code := c.ProcessState.ExitCode()
		fmt.Fprintf(f, "[%s] launcher exited: code=%d error=%v\r\n", time.Now().Format(time.RFC3339), code, p.err)
		f.Close()
		runtimeMu.Lock()
		v := launchStates[id]
		v.ExitCode = &code
		launchStates[id] = v
		runtimeMu.Unlock()
		close(p.done)
	}()
	return nil
}
func startServerLocked(s ServerConfig) (string, error) {
	if shuttingDown.Load() || !getDesired(s.ID) {
		return "시작 취소", errors.New("start cancelled")
	}
	if tcpOpen("127.0.0.1", s.JavaPort, 400*time.Millisecond) {
		if e := rememberServerProcess(s); e != nil {
			return "실행 중인 서버 프로세스 확인 실패", e
		}
		return s.Name + " 이미 실행 중", nil
	}
	// A new backend lifetime must not inherit RCON health from the previous one.
	clearRCONSuccess(s.RCONPort)
	markAttempt(s.ID)
	probe := newStartupLogCursor(s)
	if !launchAlive(s.ID) && !trackedServerAlive(s.ID) {
		dir := resolveServerDir(s)
		if dir == "" {
			return "서버 폴더를 찾지 못함", errors.New("server directory unavailable")
		}
		setLaunchPhase(s.ID, "updating", "서버 시작 전 자체 플러그인 업데이트 확인 중", "")
		ust := runPreStartUpdater(s)
		if ust.Error != "" {
			appendLauncherNote(s.ID, "pre-start updater warning: "+ust.Error)
		} else if len(ust.Applied) > 0 {
			appendLauncherNote(s.ID, "pre-start updater applied: "+strings.Join(ust.Applied, ", "))
		}
		if ust.BlockStart {
			return "업데이트 복구 실패로 서버 시작 차단", errors.New(ust.Error)
		}
		setLaunchPhase(s.ID, "starting", "기존 start.bat 실행 준비 중", "")
		if e := runDetachedCommand(s.StartCommand, dir, s.ID); e != nil {
			return "서버 시작 실패", e
		}
	}
	deadline := time.Now().Add(150 * time.Second)
	for time.Now().Before(deadline) {
		if shuttingDown.Load() || !getDesired(s.ID) {
			return "종료 요청으로 시작 확인 취소", errors.New("start cancelled")
		}
		if failure := probe.detect(); failure != nil {
			applyStartupFailure(s.ID, failure)
			return "서버 부팅 실패 감지 · 자동 재시작 중지", fmt.Errorf("%s: %s", failure.Title, failure.Line)
		}
		if tcpOpen("127.0.0.1", s.JavaPort, 300*time.Millisecond) {
			if e := rememberServerProcess(s); e != nil {
				return "서버 프로세스 확인 실패", e
			}
			outcome, e := verifyPendingUpdateAfterStart(s, func() error {
				if failure := probe.detect(); failure != nil {
					return fmt.Errorf("%s: %s", failure.Title, failure.Line)
				}
				return nil
			})
			if e != nil {
				return "업데이트 health 검증/롤백 실패", e
			}
			if outcome == "rolled_back" {
				return s.Name + " ONLINE · 업데이트 자동 롤백 완료", nil
			}
			return s.Name + " ONLINE", nil
		}
		if p := getLaunch(s.ID); p != nil {
			select {
			case <-p.done:
				if p.err != nil {
					return "start.bat 실행 실패 · 실행 로그를 확인하세요", p.err
				}
			default:
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	if failure := probe.detect(); failure != nil {
		applyStartupFailure(s.ID, failure)
		return "서버 부팅 실패 감지 · 자동 재시작 중지", fmt.Errorf("%s: %s", failure.Title, failure.Line)
	}
	return "150초 안에 서버 응답을 확인하지 못했습니다 · 실행 로그를 확인하세요", errors.New("startup timeout")
}

func agentShutdownURL(healthURL string) string {
	u, err := url.Parse(strings.TrimSpace(healthURL))
	if err != nil || u.Scheme != "http" || u.User != nil ||
		(u.Hostname() != "127.0.0.1" && !strings.EqualFold(u.Hostname(), "localhost")) {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	u.Host = net.JoinHostPort("127.0.0.1", port)
	u.Path = "/shutdown"
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

var errAgentPeer = errors.New("Agent 종료 연결의 소유 프로세스를 확인하지 못했습니다. 실행 중인 Agent를 원래 관리 화면에서 확인하세요.")

func requestAgentGracefulShutdown(healthURL string, owned func(serverPort, clientPort int) bool) (bool, error) {
	u := agentShutdownURL(healthURL)
	if u == "" {
		if healthURL == "" {
			return false, nil
		}
		return false, errAgentPeer
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1400*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader("{}"))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	// Connect once and verify the exact socket before sending a byte. No proxy or redirect.
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", req.URL.Host)
	if err != nil {
		return false, nil
	}
	defer conn.Close()
	remote, local := conn.RemoteAddr().(*net.TCPAddr), conn.LocalAddr().(*net.TCPAddr)
	if !remote.IP.Equal(net.IPv4(127, 0, 0, 1)) || !owned(remote.Port, local.Port) {
		return false, errAgentPeer
	}
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return false, err
	}
	req.Close = true
	if err := req.Write(conn); err != nil {
		return false, nil
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		return false, nil
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusOK, nil
}

func agentExited(done <-chan struct{}, timeout time.Duration) bool {
	select {
	case <-done:
		return true
	default:
	}
	if timeout <= 0 {
		return false
	}
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

func stopAgentLocked() error {
	return stopConfiguredAgentLocked(configSnapshot().Agent)
}

func stopConfiguredAgentLocked(agent AgentConfig) error {
	work := strings.TrimSpace(agent.WorkingDir)
	if work == "" && activeAgent == nil {
		return nil
	}
	if work == "" {
		return errors.New("실행 중인 Agent의 작업 폴더를 확인하세요")
	}
	file := filepath.Join(work, "agent.pid")
	data, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	saved := 0
	if err == nil {
		saved, err = strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil || saved <= 0 {
			return errors.New("Agent PID 파일이 잘못되었습니다")
		}
	}
	if activeAgent == nil {
		// A PID persisted by an earlier Host is not proof of process identity.
		if saved > 0 {
			alive, _, err := instanceProcessIdentity(saved)
			if err != nil || alive {
				return errAgentPeer
			}
		}
		if agent.HealthURL != "" {
			if agentShutdownURL(agent.HealthURL) == "" {
				return errAgentPeer
			}
			if _, online := getTextURL(agent.HealthURL); online {
				return errAgentPeer
			}
		}
	} else {
		if saved != 0 && activeAgent.Pid != saved {
			return errAgentPeer
		}
		if !agentExited(activeAgentDone, 0) {
			accepted, err := requestAgentGracefulShutdown(agent.HealthURL, func(server, local int) bool {
				return activeAgentWatch != nil && activeAgentWatch.alive() && loopbackpeer.Owned(server, local, uint32(activeAgent.Pid))
			})
			if err != nil {
				return err
			}
			if !accepted || !agentExited(activeAgentDone, 5*time.Second) {
				// Only the original os.Process handle can use the older Agent fallback.
				if err := activeAgent.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
					return err
				}
				if !agentExited(activeAgentDone, 5*time.Second) {
					return errors.New("Agent 프로세스 종료를 확인하지 못했습니다")
				}
			}
		}
		if activeAgentWatch != nil {
			activeAgentWatch.close()
		}
		activeAgent, activeAgentWatch, activeAgentDone = nil, nil, nil
	}
	if saved != 0 {
		// Keep any receipt replaced by another owner while the Agent was stopping.
		now, err := os.ReadFile(file)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if string(now) != string(data) {
			return errAgentPeer
		}
		return os.Remove(file)
	}
	return nil
}

type ShutdownStatus struct {
	Phase   string   `json:"phase"`
	Message string   `json:"message"`
	Errors  []string `json:"errors,omitempty"`
}

var shutdownMu sync.Mutex
var shutdownState = ShutdownStatus{Phase: "idle"}

func shutdownStatus() ShutdownStatus {
	shutdownMu.Lock()
	defer shutdownMu.Unlock()
	s := shutdownState
	s.Errors = append([]string(nil), s.Errors...)
	return s
}
func setShutdownState(phase, msg string, errs []string) {
	shutdownMu.Lock()
	shutdownState = ShutdownStatus{phase, msg, errs}
	shutdownMu.Unlock()
}
func apiShutdown(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "POST required", 405)
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "JSON required", 415)
		return
	}
	if shuttingDown.CompareAndSwap(false, true) {
		if err := instanceInstallShutdownError(); err != nil {
			shuttingDown.Store(false)
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if err := managedInstanceShutdownBlock(); err != nil {
			shuttingDown.Store(false)
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		supervisionPaused.Store(true)
		setAgentDesired(false)
		for _, s := range configSnapshot().Servers {
			setDesired(s.ID, false)
		}
		setShutdownState("stopping", "서버 저장 및 정상 종료 중", nil)
		go shutdownAll()
	}
	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, shutdownStatus())
}
func apiShutdownStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		http.Error(w, "GET required", 405)
		return
	}
	writeJSON(w, shutdownStatus())
}
func apiShutdownFinish(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "POST required", 405)
		return
	}
	if shutdownStatus().Phase != "ready" {
		http.Error(w, "종료 준비가 끝나지 않았습니다", 409)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
	select {
	case finishShutdown <- struct{}{}:
	default:
	}
}

// Dependencies are explicit so failure/ordering behavior is integration-testable.
func stopManagedComponents(servers []ServerConfig, stop func(ServerConfig) (string, error), agent func() error) []string {
	errs := make(chan string, len(servers))
	var wg sync.WaitGroup
	for _, s := range servers {
		wg.Add(1)
		go func(s ServerConfig) {
			defer wg.Done()
			if msg, e := stop(s); e != nil {
				errs <- s.Name + ": " + msg + " (" + e.Error() + ")"
			}
		}(s)
	}
	wg.Wait()
	close(errs)
	var failures []string
	for e := range errs {
		failures = append(failures, e)
	}
	if len(failures) > 0 {
		return failures
	}
	if e := agent(); e != nil {
		return []string{"Agent: " + e.Error()}
	}
	return nil
}
func shutdownAll() {
	failures := stopManagedComponents(configSnapshot().Servers, stopServer, stopAgent)
	if len(failures) > 0 {
		setShutdownState("failed", "전체 종료를 완료하지 못했습니다. 서버 로그를 확인해 주세요", failures)
		shuttingDown.Store(false)
		return
	}
	c := configSnapshot()
	if c.Agent.HealthURL != "" {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if _, ok := getTextURL(c.Agent.HealthURL); !ok {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		if _, ok := getTextURL(c.Agent.HealthURL); ok {
			setShutdownState("failed", "Agent가 아직 실행 중입니다", []string{"Agent 종료 확인 실패"})
			shuttingDown.Store(false)
			return
		}
	}
	setShutdownState("ready", "서버와 Agent 종료 완료 · Host 종료 중", nil)
	select {
	case <-finishShutdown:
	case <-time.After(15 * time.Second):
	}
	time.Sleep(300 * time.Millisecond)
	quitOnce.Do(func() { close(hostQuit) })
}
