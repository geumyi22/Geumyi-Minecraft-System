//go:build windows

package main

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestSetupClientRunScopeAndUpgradeDefault(t *testing.T) {
	exe := `C:\Program Files\설치 위치\GeumyiServerCenter.exe`
	value := func(command string) selfUpdateVersionValue {
		u, err := syscall.UTF16FromString(command)
		if err != nil {
			t.Fatal(err)
		}
		data := make([]byte, 2*len(u))
		for i := range u {
			binary.LittleEndian.PutUint16(data[i*2:], u[i])
		}
		return selfUpdateVersionValue{KeyExists: true, Exists: true, Type: syscall.REG_SZ, Data: data}
	}
	if on, err := clientRunRegistered(value(`"`+exe+`" --background`), exe); !on || err != nil {
		t.Fatal("owned registration not recognized")
	}
	if _, err := clientRunRegistered(value(`"C:\Different\GeumyiServerCenter.exe" --background`), exe); err == nil {
		t.Fatal("unrelated same-named registration accepted")
	}
	if on, err := clientRunRegistered(selfUpdateVersionValue{}, exe); on || err != nil {
		t.Fatal("absent registration not recognized")
	}
	for _, tc := range []struct {
		old, next        int
		preserve, change bool
	}{
		{0, 3, true, true}, {2, 2, true, false}, {3, 2, true, false}, {2, 3, false, true}, {3, 1, true, true},
	} {
		if got := changeClientStartup(tc.old, InstallOptions{Role: tc.next, PreserveClientStartup: tc.preserve}); got != tc.change {
			t.Fatalf("old=%d new=%d change=%v", tc.old, tc.next, got)
		}
	}
}

func TestSetupProcessFixture(t *testing.T) {
	if os.Getenv("GSC_SETUP_PROCESS_TEST_CHILD") == "1" {
		time.Sleep(time.Minute)
	}
}

func TestSetupClosesOnlyClientAtChosenInstallPath(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	name := "GSCSetupProcessFixture-" + filepath.Base(t.TempDir()) + ".exe"
	start := func() string {
		path := filepath.Join(t.TempDir(), name)
		if err := copyFileStrict(self, path, 0700); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(path, "-test.run=^TestSetupProcessFixture$")
		cmd.Env = append(os.Environ(), "GSC_SETUP_PROCESS_TEST_CHILD=1")
		hideCmd(cmd)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		return path
	}
	chosen, other := start(), start()
	if yes, err := installedClientProcesses(chosen, true); !yes || err != nil {
		t.Fatalf("chosen Client close failed: %v", err)
	}
	if yes, err := installedClientProcesses(other, false); !yes || err != nil {
		t.Fatalf("same-name Client at another path affected: %v", err)
	}
	if yes, err := installedClientProcesses(chosen, false); yes || err != nil {
		t.Fatalf("closed Client still present: %v", err)
	}
}
