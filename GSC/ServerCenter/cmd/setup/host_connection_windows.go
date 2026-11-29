//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"geumyi/servercenter/internal/loopbackpeer"
	"net"
	"net/http"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"
)

func setupHostURL(dataDir string) string {
	port := readExistingServerConfig(filepath.Join(dataDir, "server.json")).Port
	if port == 0 {
		port = 8787
	}
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

func setupHostStatus() (state, pid uint32, err error) {
	return windowsServiceStatus(hostServiceName)
}

func windowsServiceStatus(serviceName string) (state, pid uint32, err error) {
	a := syscall.NewLazyDLL("advapi32.dll")
	closeService := a.NewProc("CloseServiceHandle")
	scm, _, err := a.NewProc("OpenSCManagerW").Call(0, 0, 1)
	if scm == 0 {
		return 0, 0, err
	}
	defer closeService.Call(scm)
	name, err := syscall.UTF16PtrFromString(serviceName)
	if err != nil {
		return 0, 0, err
	}
	service, _, err := a.NewProc("OpenServiceW").Call(scm, uintptr(unsafe.Pointer(name)), 4)
	if service == 0 {
		return 0, 0, err
	}
	defer closeService.Call(service)
	var status [9]uint32 // SERVICE_STATUS_PROCESS
	var needed uint32
	ok, _, err := a.NewProc("QueryServiceStatusEx").Call(service, 0, uintptr(unsafe.Pointer(&status[0])), unsafe.Sizeof(status), uintptr(unsafe.Pointer(&needed)))
	if ok == 0 {
		return 0, 0, err
	}
	return status[1], status[7], nil
}

func setupHostHTTPClient(timeout time.Duration) *http.Client {
	tr := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", address)
		if err != nil {
			return nil, err
		}
		remote := conn.RemoteAddr().(*net.TCPAddr)
		local := conn.LocalAddr().(*net.TCPAddr)
		state, pid, err := setupHostStatus()
		if err != nil || state != 4 || !remote.IP.Equal(net.IPv4(127, 0, 0, 1)) || !loopbackpeer.Owned(remote.Port, local.Port, pid) {
			conn.Close()
			return nil, errors.New("로컬 API 연결이 실행 중인 Host 서비스의 소켓과 일치하지 않습니다.")
		}
		return conn, nil
	}}
	return &http.Client{Transport: tr, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
