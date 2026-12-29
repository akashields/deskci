package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/akashields/deskci/internal/scheduler"
	"github.com/akashields/deskci/internal/store"
)

func TestSettingsConfigAPI(t *testing.T) {
	dir := writableTempDir(t)
	st, err := store.Open(filepath.Join(dir, ".deskci"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	pFile := filepath.Join(dir, "deskci.yml")
	if err := os.WriteFile(pFile, []byte("name: Settings Test\nstages:\n  - stage: Build\n    jobs:\n      - job: A\n        steps: [{ pwsh: echo ok }]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng := scheduler.NewEngine(st, "http://127.0.0.1:5050", pFile, dir)
	srv := New(st, eng)

	type configResp struct {
		Items      []SettingItem  `json:"items"`
		Validation map[string]any `json:"validation"`
	}
	call := func(method, path string, body any) (int, configResp) {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		var out configResp
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	find := func(items []SettingItem, key string) SettingItem {
		for _, it := range items {
			if it.Key == key {
				return it
			}
		}
		t.Fatalf("setting %q not found", key)
		return SettingItem{}
	}

	// GET returns editable path settings plus a valid pipeline summary
	code, cfg := call(http.MethodGet, "/api/config", nil)
	if code != http.StatusOK || !find(cfg.Items, "pipelinesDir").Editable || find(cfg.Items, "dataDir").Editable {
		t.Fatalf("unexpected GET /api/config: code=%d items=%+v", code, cfg.Items)
	}
	if cfg.Validation["valid"] != true {
		t.Fatalf("expected valid pipeline summary, got %+v", cfg.Validation)
	}

	// Read-only settings are rejected
	if code, _ := call(http.MethodPut, "/api/config", map[string]any{"values": map[string]string{"dataDir": "x"}}); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for read-only setting, got %d", code)
	}
	// Nonexistent workspace folder is rejected
	if code, _ := call(http.MethodPut, "/api/config", map[string]any{"values": map[string]string{"workspaceDir": filepath.Join(dir, "missing")}}); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing workspace, got %d", code)
	}

	// Moving pipeline storage persists as a saved override
	newDir := filepath.Join(dir, "pipelines-store")
	code, cfg = call(http.MethodPut, "/api/config", map[string]any{"values": map[string]string{"pipelinesDir": newDir}})
	if code != http.StatusOK {
		t.Fatalf("expected 200 updating pipelinesDir, got %d", code)
	}
	item := find(cfg.Items, "pipelinesDir")
	if item.Value != newDir || item.Source != "saved" {
		t.Fatalf("expected saved pipelinesDir=%s, got %+v", newDir, item)
	}

	// Reset clears the saved override
	code, cfg = call(http.MethodDelete, "/api/config/pipelinesDir", nil)
	if code != http.StatusOK || find(cfg.Items, "pipelinesDir").Source != "startup" {
		t.Fatalf("expected source=startup after reset, got code=%d item=%+v", code, find(cfg.Items, "pipelinesDir"))
	}
}
