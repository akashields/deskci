package server

import (
	"archive/zip"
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

func TestInitAIWorkspaceAnalyzeAndBackup(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() {
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				_ = os.Chmod(p, 0o644)
			}
			return nil
		})
	})

	dataDir := filepath.Join(dir, "data")
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	pDir := filepath.Join(dataDir, "pipelines", "demo")
	_ = os.MkdirAll(filepath.Join(pDir, "pipelines"), 0o755)
	_ = os.WriteFile(filepath.Join(pDir, "deskci.yml"), []byte("name: Demo\ninclude:\n  - pipelines/a.yml\nstages:\n  - stage: S\n    jobs:\n      - job: J\n        steps:\n          - pwsh: ./helper.ps1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(pDir, "pipelines", "a.yml"), []byte("stages: []\n"), 0o644)
	_ = os.WriteFile(filepath.Join(pDir, "helper.ps1"), []byte("echo ok\n"), 0o644)
	_ = os.WriteFile(filepath.Join(pDir, "stray.yml"), []byte("junk: true\n"), 0o644)

	rec := &store.PipelineRecord{
		ID:           "demo",
		Name:         "Demo",
		PipelinesDir: pDir,
		PipelineFile: filepath.Join(pDir, "deskci.yml"),
		WorkspaceDir: dir,
	}
	if err := st.CreatePipelineRecord(rec); err != nil {
		t.Fatal(err)
	}

	eng := scheduler.NewEngine(st, "http://127.0.0.1:5050", "", dir)
	srv := New(st, eng)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Init AI workspace
	respInit, err := http.Post(ts.URL+"/api/system/init-ai", "application/json", bytes.NewReader([]byte(`{}`)))
	if err != nil || respInit.StatusCode != http.StatusOK {
		t.Fatalf("init-ai failed: err=%v resp=%v", err, respInit)
	}
	var initRes struct {
		TargetDir string   `json:"targetDir"`
		Created   []string `json:"created"`
		Skipped   []string `json:"skipped"`
	}
	_ = json.NewDecoder(respInit.Body).Decode(&initRes)
	respInit.Body.Close()
	if len(initRes.Created) < 8 {
		t.Fatalf("expected >=8 scaffolded files, got %+v", initRes)
	}
	if _, err := os.Stat(filepath.Join(initRes.TargetDir, "deskci.code-workspace")); err != nil {
		t.Fatalf("expected deskci.code-workspace created: %v", err)
	}

	// Second call skips existing files
	respInit2, _ := http.Post(ts.URL+"/api/system/init-ai", "application/json", bytes.NewReader([]byte(`{}`)))
	var initRes2 struct {
		Created []string `json:"created"`
		Skipped []string `json:"skipped"`
	}
	_ = json.NewDecoder(respInit2.Body).Decode(&initRes2)
	respInit2.Body.Close()
	if len(initRes2.Created) != 0 || len(initRes2.Skipped) != len(initRes.Created) {
		t.Fatalf("expected second init-ai to skip all existing files, got %+v", initRes2)
	}

	// 2. Analyze pipelines
	respA, err := http.Get(ts.URL + "/api/pipelines/analyze")
	if err != nil || respA.StatusCode != http.StatusOK {
		t.Fatalf("analyze failed: err=%v resp=%v", err, respA)
	}
	var analyses []pipelineAnalysis
	_ = json.NewDecoder(respA.Body).Decode(&analyses)
	respA.Body.Close()
	if len(analyses) != 1 || analyses[0].StrayCount != 1 {
		t.Fatalf("expected 1 pipeline with 1 stray file, got %+v", analyses)
	}
	cats := map[string]string{}
	for _, f := range analyses[0].Files {
		cats[f.Path] = f.Category
	}
	if cats["deskci.yml"] != "active-yaml" || cats["pipelines/a.yml"] != "active-yaml" || cats["helper.ps1"] != "referenced-asset" || cats["stray.yml"] != "stray" {
		t.Fatalf("unexpected file categories: %+v", cats)
	}

	// 3. Backup pipelines ZIP
	respB, err := http.Get(ts.URL + "/api/pipelines/backup")
	if err != nil || respB.StatusCode != http.StatusOK {
		t.Fatalf("backup failed: err=%v resp=%v", err, respB)
	}
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(respB.Body)
	respB.Body.Close()
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil || len(zr.File) < 3 {
		t.Fatalf("invalid backup zip: err=%v files=%d", err, len(zr.File))
	}
}
