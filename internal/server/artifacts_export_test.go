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

func TestArtifactsZipDownloadAndStageToFolder(t *testing.T) {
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

	run := &store.RunRecord{
		ID:           "run-exp-1",
		PipelineName: "Test",
		BuildNumber:  "1.0.0",
		Status:       "succeeded",
		WorkspaceDir: dir,
		ArtifactsDir: filepath.Join(dir, "art"),
	}
	if err := st.CreateRun(run, nil); err != nil {
		t.Fatal(err)
	}

	// Seed canonical artifact store with two named artifacts
	nupkgPath := filepath.Join(dataDir, "artifacts", run.ID, "nupkg", "Core.1.0.0.nupkg")
	pubPath := filepath.Join(dataDir, "artifacts", run.ID, "publish", "Api", "MyApi.dll")
	if err := os.MkdirAll(filepath.Dir(nupkgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(pubPath), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(nupkgPath, []byte("fake-nupkg"), 0o644)
	_ = os.WriteFile(pubPath, []byte("fake-dll"), 0o644)

	eng := scheduler.NewEngine(st, "http://127.0.0.1:5050", "", dir)
	srv := New(st, eng)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Download all as ZIP
	resp, err := http.Get(ts.URL + "/api/runs/" + run.ID + "/artifacts/download")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("download all zip failed: err=%v resp=%v", err, resp)
	}
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	resp.Body.Close()

	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("invalid zip: %v", err)
	}
	if len(zr.File) != 2 {
		t.Fatalf("expected 2 files in zip, got %d", len(zr.File))
	}

	// 2. Download single named artifact as ZIP
	respN, err := http.Get(ts.URL + "/api/runs/" + run.ID + "/artifacts/download?name=nupkg")
	if err != nil || respN.StatusCode != http.StatusOK {
		t.Fatalf("download nupkg zip failed: err=%v resp=%v", err, respN)
	}
	buf.Reset()
	_, _ = buf.ReadFrom(respN.Body)
	respN.Body.Close()
	zrN, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil || len(zrN.File) != 1 || zrN.File[0].Name != "Core.1.0.0.nupkg" {
		t.Fatalf("unexpected nupkg zip contents: err=%v files=%+v", err, zrN.File)
	}

	// 3. Stage directly to local directory
	stageDir := filepath.Join(dir, "staged")
	body, _ := json.Marshal(map[string]any{"destDir": stageDir})
	respS, err := http.Post(ts.URL+"/api/runs/"+run.ID+"/artifacts/stage", "application/json", bytes.NewReader(body))
	if err != nil || respS.StatusCode != http.StatusOK {
		t.Fatalf("stage artifacts failed: err=%v resp=%v", err, respS)
	}
	var stageRes stageArtifactsResponse
	_ = json.NewDecoder(respS.Body).Decode(&stageRes)
	respS.Body.Close()
	if stageRes.CopiedFiles != 2 {
		t.Fatalf("expected 2 copied files, got %+v", stageRes)
	}
	if b, err := os.ReadFile(filepath.Join(stageDir, "publish", "Api", "MyApi.dll")); err != nil || string(b) != "fake-dll" {
		t.Fatalf("expected staged dll, got err=%v body=%q", err, string(b))
	}
}
