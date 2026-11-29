//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const roleStateFile = "role.json"

type RoleState struct {
	Version                string `json:"version"`
	Role                   int    `json:"role"`
	RoleName               string `json:"role_name"`
	UpdatedAt              string `json:"updated_at"`
	DedicatedProfileActive bool   `json:"dedicated_profile_active"`
}

func roleName(role int) string {
	switch role {
	case 1:
		return "서버 PC"
	case 2:
		return "본컴 / 원격 관리 PC"
	case 3:
		return "둘 다"
	default:
		return "미확인"
	}
}

func hasServerRole(role int) bool { return role == 1 || role == 3 }
func hasClientRole(role int) bool { return role == 2 || role == 3 }

func detectInstalledRole(dataDir, installDir string) int {
	var st RoleState
	if b, err := os.ReadFile(filepath.Join(dataDir, roleStateFile)); err == nil {
		if json.Unmarshal(b, &st) == nil && st.Role >= 1 && st.Role <= 3 {
			return st.Role
		}
	}

	server := serviceExists(hostServiceName) || taskExists(hostTaskName)
	if !server {
		if _, err := os.Stat(filepath.Join(installDir, "GeumyiServerHost.exe")); err == nil {
			if _, err2 := os.Stat(filepath.Join(dataDir, "server.json")); err2 == nil {
				server = true
			}
		}
	}

	client := false
	cdir := filepath.Join(envOr("APPDATA", envOr("LOCALAPPDATA", ".")), "GeumyiServerCenter")
	if _, err := os.Stat(filepath.Join(cdir, "client.json")); err == nil {
		client = true
	}
	if !client {
		if _, err := os.Stat(filepath.Join(installDir, "GeumyiServerCenter.exe")); err == nil {
			client = true
		}
	}

	switch {
	case server && client:
		return 3
	case server:
		return 1
	case client:
		return 2
	default:
		return 0
	}
}

func taskExists(name string) bool {
	c := exec.Command("schtasks.exe", "/Query", "/TN", name)
	hideCmd(c)
	return c.Run() == nil
}

func writeRoleState(dataDir string, raw []byte, role int, dedicated bool) error {
	return saveSetupProfile(filepath.Join(dataDir, roleStateFile), raw, RoleState{
		Version: version, Role: role, RoleName: roleName(role),
		UpdatedAt: time.Now().Format(time.RFC3339), DedicatedProfileActive: dedicated,
	})
}

// When a machine stops being a server machine, ask the running Host to save and
// stop all managed Minecraft servers before the Host component is removed.
func gracefulHostShutdownForTransition() error {
	health := setupHostHTTPClient(3 * time.Second)
	defer health.CloseIdleConnections()
	pd := envOr("PROGRAMDATA", `C:\ProgramData`)
	dataDir := filepath.Join(pd, "GeumyiServerCenter")
	baseURL := setupHostURL(dataDir)
	token := readExistingServerConfig(filepath.Join(dataDir, "server.json")).APIToken
	auth := func(req *http.Request) {
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}
	status, err := gsc5ReadExistingHostHealth(health, baseURL+"/api/health")
	if err != nil || !status.OK || !status.Service || status.Generation != 4 {
		return fmt.Errorf("기존 Host 서비스의 상태를 확인할 수 없어 종료 작업을 중단했습니다")
	}

	req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/shutdown", bytes.NewBufferString("{}"))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	r, err := health.Do(req)
	if err != nil {
		return fmt.Errorf("기존 Host에 정상 종료를 요청하지 못했습니다: %w", err)
	}
	_ = r.Body.Close()
	if r.StatusCode != http.StatusAccepted {
		return fmt.Errorf("기존 Host 정상 종료 요청이 거절되었습니다: HTTP %d", r.StatusCode)
	}

	deadline := time.Now().Add(195 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(750 * time.Millisecond)
		statusReq, _ := http.NewRequest(http.MethodGet, baseURL+"/api/shutdown/status", nil)
		auth(statusReq)
		rr, e := health.Do(statusReq)
		if e != nil {
			return fmt.Errorf("기존 Host에서 정상 종료 완료 상태를 확인하지 못했습니다")
		}
		var st struct {
			Phase   string   `json:"phase"`
			Message string   `json:"message"`
			Errors  []string `json:"errors"`
		}
		body, _ := io.ReadAll(io.LimitReader(rr.Body, 1<<20))
		_ = rr.Body.Close()
		if rr.StatusCode/100 != 2 {
			continue
		}
		if json.Unmarshal(body, &st) != nil {
			continue
		}
		switch st.Phase {
		case "failed":
			return fmt.Errorf("서버 저장/종료 실패: %s %s", st.Message, strings.Join(st.Errors, "; "))
		case "ready":
			q, _ := http.NewRequest(http.MethodPost, baseURL+"/api/shutdown/finish", bytes.NewBufferString("{}"))
			q.Header.Set("Content-Type", "application/json")
			auth(q)
			resp, err := health.Do(q)
			if err != nil {
				return fmt.Errorf("Host 종료 완료 요청 실패: %w", err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("Host 종료 완료 요청 거절: HTTP %d", resp.StatusCode)
			}
			for i := 0; i < 40; i++ {
				if serviceState() == "STOPPED" {
					return nil
				}
				time.Sleep(250 * time.Millisecond)
			}
			return fmt.Errorf("Host 서비스의 종료를 확인하지 못했습니다")
		}
	}
	return fmt.Errorf("기존 서버를 195초 안에 정상 종료하지 못했습니다. 데이터 보호를 위해 역할 전환을 중단했습니다")
}

func removeClientComponent(installDir string) {
	removeShortcuts()
	_ = os.Remove(filepath.Join(installDir, "GeumyiServerCenter.exe"))
	setupLog("role transition: client component removed")
}

func removeShortcuts() {
	for _, path := range []string{
		filepath.Join(os.Getenv("USERPROFILE"), "Desktop", "Geumyi Server Center.lnk"),
		filepath.Join(envOr("APPDATA", "."), `Microsoft\Windows\Start Menu\Programs\Geumyi Server Center.lnk`),
	} {
		_ = os.Remove(path)
	}
}

func removeServerComponent(installDir, dataDir string) {
	deleteHostService()
	removeFirewallRule()
	removeMinecraftFirewallRules()
	_ = os.Remove(filepath.Join(installDir, "GeumyiServerHost.exe"))

	// Keep agent.properties and agent data so a future server-role reinstall can
	// restore the same Discord/GDS identity, but remove the executable payload.
	agentDir := filepath.Join(dataDir, "Runtime", "Agent")
	for _, jar := range []string{"GeumyiStatusAgent-0.5.4.jar", "GeumyiStatusAgent-0.5.2.jar", "GeumyiStatusAgent-0.5.1.jar", "GeumyiStatusAgent-0.5.0.jar", "GeumyiStatusAgent-0.4.5.jar"} {
		_ = os.Remove(filepath.Join(agentDir, jar))
	}
	_ = os.Remove(filepath.Join(agentDir, "agent.pid"))
	setupLog("role transition: server Host/Agent runtime removed; Agent config/data preserved")
}
