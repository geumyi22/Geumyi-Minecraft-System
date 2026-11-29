//go:build windows

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
)

const clientRunKey = `Software\Microsoft\Windows\CurrentVersion\Run`

func registryText(v selfUpdateVersionValue) (string, bool) {
	if !v.Exists || (v.Type != syscall.REG_SZ && v.Type != syscall.REG_EXPAND_SZ) || len(v.Data)%2 != 0 {
		return "", false
	}
	u := make([]uint16, len(v.Data)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(v.Data[2*i:])
	}
	return strings.TrimRight(string(utf16.Decode(u)), "\x00"), true
}

// Setup creates a single service command. A matching display name alone
// does not establish ownership, including when the service was reconfigured.
func installedHostService(installDir, dataDir string) (bool, error) {
	key := `SYSTEM\CurrentControlSet\Services\` + hostServiceName
	image, err := readSetupRegistryValue(syscall.HKEY_LOCAL_MACHINE, key, "ImagePath")
	if err != nil || !image.KeyExists {
		return false, err
	}
	command, ok := registryText(image)
	want := fmt.Sprintf(`"%s" --service --config "%s"`, filepath.Join(installDir, "GeumyiServerHost.exe"), filepath.Join(dataDir, "server.json"))
	if !ok || !strings.EqualFold(command, want) {
		return false, errors.New("Host 서비스 실행 파일 또는 설정 경로가 기존 설치와 일치하지 않습니다.")
	}
	return true, nil
}

func clientRunRegistered(v selfUpdateVersionValue, exe string) (bool, error) {
	if !v.Exists {
		return false, nil
	}
	command, ok := registryText(v)
	if !ok || v.Type != syscall.REG_SZ || !strings.EqualFold(command, `"`+exe+`" --background`) {
		return false, errors.New("같은 이름의 로그인 시작 항목이 다른 명령을 가리킵니다. 기존 항목을 보존했습니다.")
	}
	return true, nil
}

func installedClientRun(exe string) (bool, error) {
	v, err := readSetupRegistryValue(syscall.HKEY_CURRENT_USER, clientRunKey, "Geumyi Server Center")
	if err != nil {
		return false, err
	}
	return clientRunRegistered(v, exe)
}

func changeClientStartup(oldRole int, options InstallOptions) bool {
	return !hasClientRole(options.Role) || !hasClientRole(oldRole) || !options.PreserveClientStartup
}
