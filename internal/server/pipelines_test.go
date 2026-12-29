package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akashields/deskci/internal/scheduler"
	"github.com/akashields/deskci/internal/store"
)

func TestPipelineCreateCloneAndVariableOverrides(t *testing.T) {
	dir := writableTempDir(t)
	st, err := store.Open(filepath.Join(dir, ".deskci"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	wsDev := filepath.Join(dir, "tfs-dev")
	wsHotfix := filepath.Join(dir, "tfs-hotfix")
	_ = os.MkdirAll(wsDev, 0o755)
	_ = os.MkdirAll(wsHotfix, 0o755)

	eng := scheduler.NewEngine(st, "http://127.0.0.1:5050", "", wsDev)
	srv := New(st, eng)

	reqJSON := func(method, path string, payload any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(payload)
		req := httptest.NewRequest(method, path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}

	// 1. Create "Suite (Dev)" stored automatically under .deskci/pipelines/suite-dev
	r1 := reqJSON(http.MethodPost, "/api/pipelines", map[string]any{
		"name":         "Suite (Dev)",
		"workspaceDir": wsDev,
		"variables":    map[string]string{"Major": "28", "Minor": "0"},
	})
	if r1.Code != http.StatusCreated {
		t.Fatalf("create failed (%d): %s", r1.Code, r1.Body.String())
	}
	var devRec store.PipelineRecord
	_ = json.Unmarshal(r1.Body.Bytes(), &devRec)
	if devRec.Slug != "suite-dev" || !strings.HasPrefix(devRec.PipelinesDir, filepath.Join(dir, ".deskci", "pipelines")) {
		t.Fatalf("unexpected dev pipeline dir: %+v", devRec)
	}

	// 2. Clone into "Suite (Hotfix 27.1)" pointing to wsHotfix with overridden Major/Minor
	r2 := reqJSON(http.MethodPost, "/api/pipelines/"+devRec.ID+"/clone", map[string]any{
		"name":          "Suite (Hotfix 27.1)",
		"workspaceDir":  wsHotfix,
		"copyYamlFiles": true,
		"variables":     map[string]string{"Major": "27", "Minor": "1"},
	})
	if r2.Code != http.StatusCreated {
		t.Fatalf("clone failed (%d): %s", r2.Code, r2.Body.String())
	}
	var hfRec store.PipelineRecord
	_ = json.Unmarshal(r2.Body.Bytes(), &hfRec)
	if hfRec.PipelinesDir == devRec.PipelinesDir || hfRec.WorkspaceDir != wsHotfix {
		t.Fatalf("expected cloned YAML dir and wsHotfix, got %+v", hfRec)
	}
	if _, err := os.Stat(filepath.Join(hfRec.PipelinesDir, "deskci.yml")); err != nil {
		t.Fatalf("expected cloned deskci.yml to exist: %v", err)
	}

	// 3. Trigger runs on each pipeline and verify build numbers & workspaces follow each pipeline!
	devRun, err := eng.StartRun(scheduler.StartRunRequest{PipelineID: devRec.ID})
	if err != nil {
		t.Fatalf("start dev run: %v", err)
	}
	hfRun, err := eng.StartRun(scheduler.StartRunRequest{PipelineID: hfRec.ID})
	if err != nil {
		t.Fatalf("start hotfix run: %v", err)
	}
	if !strings.HasPrefix(devRun.BuildNumber, "28.0.") || devRun.WorkspaceDir != wsDev {
		t.Fatalf("unexpected dev run: bn=%s ws=%s", devRun.BuildNumber, devRun.WorkspaceDir)
	}
	if !strings.HasPrefix(hfRun.BuildNumber, "27.1.") || hfRun.WorkspaceDir != wsHotfix {
		t.Fatalf("unexpected hotfix run: bn=%s ws=%s", hfRun.BuildNumber, hfRun.WorkspaceDir)
	}

	// 4. Filtered run list returns only runs for that pipeline
	hfRuns, _ := st.ListRunsByPipeline(hfRec.ID, 10)
	if len(hfRuns) != 1 || hfRuns[0].ID != hfRun.ID {
		t.Fatalf("expected 1 hotfix run, got %+v", hfRuns)
	}
}
