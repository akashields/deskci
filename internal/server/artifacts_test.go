package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/akashields/deskci/internal/pipeline"
	"github.com/akashields/deskci/internal/protocol"
	"github.com/akashields/deskci/internal/runner"
	"github.com/akashields/deskci/internal/scheduler"
	"github.com/akashields/deskci/internal/store"
)

func TestArtifactsNupkgStyleSheetsAndRemoteDownloadFreshness(t *testing.T) {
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
	wsDir := filepath.Join(dir, "ws")
	artDir := filepath.Join(wsDir, "artifacts")
	nupkgFeed := filepath.Join(artDir, "nupkg")
	_ = os.MkdirAll(nupkgFeed, 0o755)

	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	eng := scheduler.NewEngine(st, "http://127.0.0.1:5050", "", wsDir)
	srv := New(st, eng)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	runRec := &store.RunRecord{
		ID:           "run-art-1",
		PipelineName: "Test",
		BuildNumber:  "1.0.1",
		Status:       "running",
		WorkspaceDir: wsDir,
		ArtifactsDir: artDir,
	}
	if err := st.CreateRun(runRec, nil); err != nil {
		t.Fatal(err)
	}

	// 1. Earlier local job publishes StyleSheets.1.0.0.nupkg into named `nupkg` artifact
	//    (with DESKCI_HAS_REMOTE_AGENTS=false — simulating before remote workers join).
	stylePath := filepath.Join(nupkgFeed, "StyleSheets.1.0.0.nupkg")
	if err := os.WriteFile(stylePath, []byte("stylesheets-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	localJob1 := protocol.JobAssignment{
		RunID:        runRec.ID,
		JobID:        "Build_StyleSheets",
		ServerURL:    ts.URL,
		WorkspaceDir: wsDir,
		ArtifactsDir: artDir,
		Variables:    map[string]string{"DESKCI_HAS_REMOTE_AGENTS": "false"},
		Steps: []pipeline.StepSpec{
			{Publish: &pipeline.ArtifactStep{Name: "nupkg", Path: stylePath}},
		},
	}
	noopCB := runner.Callbacks{
		OnStepUpdate: func(protocol.StepUpdatePayload) {},
		OnLogBatch:   func(protocol.LogBatchPayload) {},
		OnIssue:      func(protocol.IssuePayload) {},
		OnSetVar:     func(protocol.SetVarPayload) {},
	}
	if res := runner.ExecuteJob(t.Context(), localJob1, nil, noopCB); res.Status != "succeeded" {
		t.Fatalf("localJob1 failed: %+v", res)
	}

	// 2. Later job removes StyleSheets from a fresh feed folder and publishes the whole feed
	//    containing only Core.1.0.0.nupkg into `nupkg`.
	feed2 := filepath.Join(dir, "feed2")
	_ = os.MkdirAll(feed2, 0o755)
	if err := os.WriteFile(filepath.Join(feed2, "Core.1.0.0.nupkg"), []byte("core-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	localJob2 := protocol.JobAssignment{
		RunID:        runRec.ID,
		JobID:        "Build_Core_Feed",
		ServerURL:    ts.URL,
		WorkspaceDir: wsDir,
		ArtifactsDir: artDir,
		Variables:    map[string]string{"DESKCI_HAS_REMOTE_AGENTS": "false"},
		Steps: []pipeline.StepSpec{
			{Publish: &pipeline.ArtifactStep{Name: "nupkg", Path: feed2}},
		},
	}
	if res := runner.ExecuteJob(t.Context(), localJob2, nil, noopCB); res.Status != "succeeded" {
		t.Fatalf("localJob2 failed: %+v", res)
	}

	// 3. Downstream remote job downloads `nupkg` and MUST receive BOTH StyleSheets and Core.
	remoteDest := filepath.Join(dir, "remote-dest")
	remoteJob := protocol.JobAssignment{
		RunID:        runRec.ID,
		JobID:        "Build_Remote_App",
		ServerURL:    ts.URL,
		WorkspaceDir: filepath.Join(dir, "remote-ws"),
		ArtifactsDir: filepath.Join(dir, "remote-art"),
		Variables:    map[string]string{"DESKCI_IS_REMOTE_AGENT": "true"},
		Steps: []pipeline.StepSpec{
			{Download: &pipeline.ArtifactStep{Name: "nupkg", Path: remoteDest}},
		},
	}
	if res := runner.ExecuteJob(t.Context(), remoteJob, nil, noopCB); res.Status != "succeeded" {
		t.Fatalf("remoteJob failed: %+v", res)
	}
	gotStyle, err := os.ReadFile(filepath.Join(remoteDest, "StyleSheets.1.0.0.nupkg"))
	if err != nil || string(gotStyle) != "stylesheets-v1" {
		t.Fatalf("expected StyleSheets.1.0.0.nupkg preserved for remote download, err=%v got=%q", err, string(gotStyle))
	}
	gotCore, err := os.ReadFile(filepath.Join(remoteDest, "Core.1.0.0.nupkg"))
	if err != nil || string(gotCore) != "core-v1" {
		t.Fatalf("expected Core.1.0.0.nupkg in remote download, err=%v got=%q", err, string(gotCore))
	}

	// 4. Retry / later update overwrites Core.1.0.0.nupkg with new bytes and adds Core.1.0.1.nupkg.
	//    Verify API returns Cache-Control: no-store and remote download sees the fresh bytes.
	putReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/runs/"+runRec.ID+"/artifacts/nupkg/Core.1.0.0.nupkg", bytes.NewBufferString("core-v2-retry"))
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil || putResp.StatusCode >= 300 {
		t.Fatalf("put core-v2 failed: err=%v resp=%v", err, putResp)
	}
	putResp.Body.Close()

	listResp, err := http.Get(ts.URL + "/api/runs/" + runRec.ID + "/artifacts?name=nupkg")
	if err != nil {
		t.Fatal(err)
	}
	defer listResp.Body.Close()
	if cc := listResp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", cc)
	}
	var items []struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	bodyBytes, _ := io.ReadAll(listResp.Body)
	if err := json.Unmarshal(bodyBytes, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) < 2 {
		t.Fatalf("expected at least 2 nupkg items, got %+v", items)
	}

	remoteDest2 := filepath.Join(dir, "remote-dest-retry")
	remoteJob.Steps = []pipeline.StepSpec{{Download: &pipeline.ArtifactStep{Name: "nupkg", Path: remoteDest2}}}
	if res := runner.ExecuteJob(t.Context(), remoteJob, nil, noopCB); res.Status != "succeeded" {
		t.Fatalf("remoteJob retry failed: %+v", res)
	}
	gotCore2, err := os.ReadFile(filepath.Join(remoteDest2, "Core.1.0.0.nupkg"))
	if err != nil || string(gotCore2) != "core-v2-retry" {
		t.Fatalf("expected fresh Core.1.0.0.nupkg on retry download, err=%v got=%q", err, string(gotCore2))
	}
}
