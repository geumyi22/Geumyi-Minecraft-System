//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSetupPreservesHostProfilesAndBeforeImage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.json")
	input := []byte(`{"github_token":"fixture","keep":9007199254740993,"api_token":"old-local-fixture","auto_start_agent":false,"update":{"enabled":false,"extension":42},"agent":{"extension":true},"servers":[{"id":"wild","path":"before","role":"lobby","update_policy":"pinned","update_pin":"4.0","auto_start":false},{"id":"other","future_field":{"unchanged":true}}]}`)
	if err := os.WriteFile(path, input, 0600); err != nil {
		t.Fatal(err)
	}
	raw, cfg, err := existingSetupConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Servers[0].Path = "after"
	if err = saveSetupConfig(path, raw, cfg); err != nil {
		t.Fatal(err)
	}
	got, reread, err := existingSetupConfig(path)
	if err != nil || reread.APIToken != cfg.APIToken || reread.Servers[0].Path != "after" {
		t.Fatal("settings readback")
	}
	for _, field := range []string{"github_token", "9007199254740993", "extension", "future_field", "update_pin", "pinned", "dpapi-m:"} {
		if !bytes.Contains(got, []byte(field)) {
			t.Fatalf("missing field %s", field)
		}
	}
	if bytes.Contains(got, []byte("old-local-fixture")) || reread.AutoStartAgent || reread.Servers[0].AutoStart {
		t.Fatal("unexpected startup or storage change")
	}
	files, err := filepath.Glob(filepath.Join(dir, "Backup", "*.json"))
	if err != nil || len(files) != 1 {
		t.Fatal("missing backup")
	}
	backup, err := os.ReadFile(files[0])
	if err != nil || !bytes.Equal(input, backup) {
		t.Fatal("before-image differs")
	}
	if err = saveSetupConfig(path, raw, cfg); err == nil {
		t.Fatal("stale profile accepted")
	}
}

func TestSetupRejectsUnreadableProfilesAndMergesKnownRoleFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile.json")
	for _, input := range []string{"{", "null", "[]", `{"api_token":"dpapi-m:INVALID!"}`} {
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := existingSetupConfig(path); err == nil {
			t.Fatal("invalid profile accepted")
		}
		current, _ := os.ReadFile(path)
		if string(current) != input {
			t.Fatal("invalid profile was rewritten")
		}
	}
	old := []byte(`{"role":2,"operator_field":{"id":9007199254740993}}`)
	if err := os.WriteFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveSetupProfile(path, old, RoleState{Role: 3, Version: version}); err != nil {
		t.Fatal(err)
	}
	var role RoleState
	raw, err := readSetupProfile(path, &role)
	if err != nil || role.Role != 3 || !bytes.Contains(raw, []byte("9007199254740993")) || !json.Valid(raw) {
		t.Fatal("role extension lost")
	}
	if err := saveSetupProfile(path, nil, RoleState{}); err == nil {
		t.Fatal("new profile overwrote existing file")
	}
}
