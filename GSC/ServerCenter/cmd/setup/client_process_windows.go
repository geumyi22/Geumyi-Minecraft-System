//go:build windows

package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// Keep a handle open while checking the path and stopping this exact Client.
// A PID may be reused between a process listing and a later taskkill command.
func installedClientProcesses(exe string, stop bool) (bool, error) {
	snapshot, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false, err
	}
	defer syscall.CloseHandle(snapshot)
	var entry syscall.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	found := false
	for err = syscall.Process32First(snapshot, &entry); err == nil; err = syscall.Process32Next(snapshot, &entry) {
		if !strings.EqualFold(syscall.UTF16ToString(entry.ExeFile[:]), filepath.Base(exe)) {
			continue
		}
		match, err := checkClientProcess(entry.ProcessID, exe, stop)
		if err != nil {
			return found, err
		}
		found = found || match
	}
	if !errors.Is(err, syscall.ERROR_NO_MORE_FILES) {
		return found, err
	}
	return found, nil
}

func checkClientProcess(pid uint32, exe string, stop bool) (bool, error) {
	const queryLimited = 0x1000
	access := uint32(queryLimited)
	if stop {
		access |= syscall.PROCESS_TERMINATE | syscall.SYNCHRONIZE
	}
	handle, err := syscall.OpenProcess(access, false, pid)
	if errors.Is(err, syscall.Errno(87)) { // already exited
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer syscall.CloseHandle(handle)
	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	ok, _, callErr := syscall.NewLazyDLL("kernel32.dll").NewProc("QueryFullProcessImageNameW").Call(uintptr(handle), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ok == 0 {
		return false, callErr
	}
	if !strings.EqualFold(syscall.UTF16ToString(buf[:size]), filepath.Clean(exe)) {
		return false, nil
	}
	if stop {
		if err := syscall.TerminateProcess(handle, 0); err != nil {
			return true, err
		}
		if result, err := syscall.WaitForSingleObject(handle, 5000); err != nil || result != syscall.WAIT_OBJECT_0 {
			return true, fmt.Errorf("설치된 Client 종료를 확인하지 못했습니다")
		}
	}
	return true, nil
}
