//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDedicatedProfileUpgradePreservesActiveBaseline(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "SystemProfile", serverProfileStateFile)
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	old := ServerPCProfileState{Version: "5.2.0", Applied: true}
	for _, w := range dedicatedRegSettings {
		old.Registry = append(old.Registry, RegSnapshot{Key: w.Key, Name: w.Name, NewData: w.Data, Exists: true, Type: "REG_DWORD", Data: "0x1"})
	}
	save := func() {
		t.Helper()
		data, err := json.Marshal(old)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	save()
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if state, err := applyDedicatedServerProfile(dir); err != nil || state.Version != "5.2.0" {
		t.Fatal("existing profile was not preserved", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("existing baseline changed")
	}
	old.Pending = true
	save()
	if _, err = applyDedicatedServerProfile(dir); err == nil {
		t.Fatal("incomplete baseline reapplied")
	}
	old.Pending = false
	old.Registry[0].Name = "UnrecognizedPlaceholder"
	save()
	if _, err = restoreDedicatedServerProfile(dir); err == nil {
		t.Fatal("unexpected data accepted by restore")
	}
	old.Registry[0].Name = dedicatedRegSettings[0].Name
	old.DedicatedPowerGUID = "invalid"
	save()
	if _, err = dedicatedProfileState(dir); err == nil {
		t.Fatal("invalid scheme accepted")
	}
}
