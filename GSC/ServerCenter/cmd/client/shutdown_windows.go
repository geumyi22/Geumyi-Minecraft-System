//go:build windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"geumyi/servercenter/internal/appwindow"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var clientExiting atomic.Bool

func clientConfigSnapshot() ClientConfig {
	clientConfigMu.RLock()
	defer clientConfigMu.RUnlock()
	return cfg
}
func setClientConfigLocked(c ClientConfig) { cfg = c }
func browserProfile() string               { return filepath.Join(filepath.Dir(cfgPath), "DashboardProfile") }
func hiddenClientCommand(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

func runHostTask() error {
	switch hostStartType() {
	case "automatic","delayed-automatic","manual":
		return startHostTarget("service")
	case "missing":
		if installedHostTask(false) { return startHostTarget("task") }
	}
	return fmt.Errorf("시작할 수 있는 GSC Host 서비스 또는 예약 작업이 없습니다.")
}
func ensureLocalHost() {
	if personalClientFlag("--no-start-host") {
		return
	}
	c := clientConfigSnapshot()
	u, e := url.Parse(c.HostURL)
	if e != nil {
		return
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	if !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
		return
	}
	h := http.Client{Timeout: 2 * time.Second}
	r, e := h.Get(c.HostURL + "/api/health")
	if e == nil {
		r.Body.Close()
		return
	}
	if clientExiting.Load() {
		return
	}
	target := activeHostTarget()
	if target == "" { return }
	if startHostTarget(target) != nil {
		exe, e := os.Executable()
		if e != nil {
			return
		}
		// Only the task-start helper elevates; the dashboard keeps the user's profile.
		pShellExecute.Call(0, uintptr(unsafe.Pointer(wptr("runas"))), uintptr(unsafe.Pointer(wptr(exe))), uintptr(unsafe.Pointer(wptr("--start-host-if-automatic"))), 0, 0)
	}
}

func beginClientShutdown() {
	if !clientExiting.CompareAndSwap(false, true) {
		return
	}
	showBalloon("전체 종료", "서버 저장이 끝나면 관리창을 먼저 닫고 Agent와 Host까지 종료합니다.", false)
	go func() {
		if _, e := hostRequest("POST", "/api/shutdown", "{}"); e != nil {
			shutdownClientFailed(e)
			return
		}
		deadline := time.Now().Add(420 * time.Second)
		for time.Now().Before(deadline) {
			b, e := hostRequest("GET", "/api/shutdown/status", "")
			if e != nil {
				shutdownClientFailed(e)
				return
			}
			var s struct {
				Phase, Message string
				Errors         []string
			}
			if e = json.Unmarshal(b, &s); e != nil {
				shutdownClientFailed(e)
				return
			}
			switch s.Phase {
			case "failed":
				shutdownClientFailed(fmt.Errorf("%s: %s", s.Message, strings.Join(s.Errors, "; ")))
				return
			case "ready":
				// Close the UI while the local/remote Host is still alive. This prevents
				// a surviving Edge app window from falling through to its network-error
				// page after Host/Client shutdown.
				if e = closeDashboardBrowsers(); e != nil {
					shutdownClientFailed(e)
					return
				}
				if _, e = hostRequest("POST", "/api/shutdown/finish", "{}"); e != nil {
					shutdownClientFailed(e)
					return
				}
				requestClientQuit()
				return
			}
			time.Sleep(time.Second)
		}
		shutdownClientFailed(fmt.Errorf("종료 확인 시간이 초과되었습니다. 실행 로그를 확인해 주세요"))
	}()
}
func shutdownClientFailed(e error) {
	clientExiting.Store(false)
	showBalloon("전체 종료 미완료", e.Error(), true)
}

func closeDashboardBrowsers() error {
	return appwindow.Close(browserProfile(), strings.TrimRight(localURL, "/"))
}

func requestClientQuit() {
	clientExiting.Store(true)
	// PostQuitMessage must run on the tray thread, not a worker goroutine.
	pPostMessage.Call(mainHWND, WM_APP+2, 0, 0)
}

func closeClientWindows() {
	if !clientExiting.CompareAndSwap(false, true) {
		return
	}
	if e := closeDashboardBrowsers(); e != nil {
		clientExiting.Store(false)
		showBalloon("관리창 종료 실패", e.Error(), true)
		return
	}
	requestClientQuit()
}

func shutdownClientRuntime() {
	// The dashboard process is already gone when this runs. Only now close the
	// loopback HTTP server, so no surviving app window can render a connection
	// error while shutdown is in progress.
	if clientHTTPServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = clientHTTPServer.Shutdown(ctx)
		cancel()
	}
	if clientProxyTransport != nil {
		clientProxyTransport.CloseIdleConnections()
	}
	if clientInstanceProxyTransport != nil {
		clientInstanceProxyTransport.CloseIdleConnections()
	}
}
