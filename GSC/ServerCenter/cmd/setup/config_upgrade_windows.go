//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"geumyi/servercenter/internal/securestore"
)

func readSetupProfile(path string, value any) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var root map[string]json.RawMessage
	if json.Unmarshal(raw, &root) != nil || root == nil || json.Unmarshal(raw, value) != nil {
		return nil, fmt.Errorf("기존 %s 형식을 확인할 수 없습니다.", filepath.Base(path))
	}
	return raw, nil
}

func existingSetupConfig(path string) ([]byte, ServerConfig, error) {
	var cfg ServerConfig
	raw, err := readSetupProfile(path, &cfg)
	if err != nil {
		return nil, cfg, err
	}
	cfg.APIToken, err = securestore.UnprotectString(cfg.APIToken)
	if err != nil {
		return nil, cfg, errors.New("기존 Host 인증 정보를 읽을 수 없습니다.")
	}
	return raw, cfg, nil
}

// The installer knows fewer fields than the Host and GSCM. Only overlay
// fields Setup actually manages; preserve profile, update pin and token fields.
func existingSetupConfigBytes(raw []byte, disk ServerConfig) ([]byte, error) {
	var doc, known map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return nil, errors.New("기존 Host 설정이 올바른 JSON 객체가 아닙니다.")
	}
	data, err := json.Marshal(disk)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &known); err != nil {
		return nil, err
	}
	for _, k := range []string{"bind", "port", "mobile_enabled", "pairing_ttl_seconds", "api_token"} {
		doc[k] = known[k]
	}
	for _, k := range []string{"agent", "update"} {
		nested := map[string]json.RawMessage{}
		if src := doc[k]; len(src) != 0 {
			if err = json.Unmarshal(src, &nested); err != nil {
				return nil, err
			}
		}
		if nested == nil {
			nested = map[string]json.RawMessage{}
		}
		if err = json.Unmarshal(known[k], &nested); err != nil {
			return nil, err
		}
		if doc[k], err = json.Marshal(nested); err != nil {
			return nil, err
		}
	}
	if src := doc["servers"]; len(src) != 0 {
		var rows []map[string]json.RawMessage
		if err = json.Unmarshal(src, &rows); err != nil {
			return nil, err
		}
		if len(rows) != len(disk.Servers) {
			return nil, errors.New("기존 서버 목록이 변경되었습니다.")
		}
		for i, row := range rows {
			var id string
			if err = json.Unmarshal(row["id"], &id); err != nil || id != disk.Servers[i].ID {
				return nil, errors.New("기존 서버 식별자를 확인할 수 없습니다.")
			}
			if id == "wild" || id == "playground" {
				row["path"], _ = json.Marshal(disk.Servers[i].Path)
			}
		}
		if doc["servers"], err = json.Marshal(rows); err != nil {
			return nil, err
		}
	}
	return json.MarshalIndent(doc, "", "  ")
}

func saveSetupConfig(path string, raw []byte, cfg ServerConfig) error {
	var err error
	cfg.APIToken, err = securestore.ProtectString(cfg.APIToken, true)
	if err != nil {
		return err
	}
	if raw == nil {
		return saveSetupProfile(path, nil, cfg)
	}
	data, err := existingSetupConfigBytes(raw, cfg)
	if err != nil {
		return err
	}
	if err := backupSetupConfig(path, raw, "server-before-v"+version+"-*.json"); err != nil {
		return err
	}
	return commitSetupProfile(path, raw, data)
}

func backupSetupConfig(path string, raw []byte, pattern string) error {
	if err := checkSetupProfile(path, raw); err != nil {
		return err
	}
	dir := filepath.Join(filepath.Dir(path), "Backup")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	backup, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return err
	}
	_, err = backup.Write(raw)
	if err == nil {
		err = backup.Sync()
	}
	closeErr := backup.Close()
	if err = errors.Join(err, closeErr); err != nil {
		_ = os.Remove(backup.Name())
	}
	return err
}

// Flat client and role profiles share their files with other GSC versions.
func saveSetupProfile(path string, raw []byte, value any) error {
	doc := make(map[string]json.RawMessage)
	if raw != nil {
		if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
			return errors.New("기존 설정 형식이 변경되었습니다.")
		}
	}
	fields, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(fields, &doc); err != nil {
		return err
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return commitSetupProfile(path, raw, data)
}

func checkSetupProfile(path string, raw []byte) error {
	current, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if (raw == nil) != errors.Is(err, os.ErrNotExist) || !bytes.Equal(current, raw) {
		return fmt.Errorf("%s 파일이 설치 확인 후 변경되었습니다.", filepath.Base(path))
	}
	return nil
}

func commitSetupProfile(path string, raw, data []byte) error {
	if err := checkSetupProfile(path, raw); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return writeSetupMetadata(path, data, raw != nil)
}
