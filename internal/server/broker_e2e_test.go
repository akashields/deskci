package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/akashields/deskci/internal/agent"
	"github.com/akashields/deskci/internal/broker"
	"github.com/akashields/deskci/internal/scheduler"
	"github.com/akashields/deskci/internal/store"
)

func TestEndToEndBrokerSourcesSyncLease(t *testing.T) {
	// 1. Start real pool broker
	b := broker.NewServer("e2e-token")
	brokerSrv := httptest.NewServer(b.Handler())
	defer brokerSrv.Close()

	// 2. Create real workspace with a synced source file + pipeline
	dataDir := t.TempDir()
	t.Cleanup(func() {
		// Clear read-only flags on Windows .git/objects so t.TempDir() cleanup succeeds cleanly
		_ = filepath.WalkDir(dataDir, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				_ = os.Chmod(p, 0o644)
			}
			return nil
		})
	})
	wsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(wsDir, "hello.txt"), []byte("synced-from-orchestrator"), 0o644); err != nil {
		t.Fatal(err)
	}

	stepCmd := "cat hello.txt"
	if runtime.GOOS == "windows" {
		stepCmd = `$c = (Get-Content -Raw hello.txt).Trim(); Write-Host "##vso[task.setvariable variable=Synced;isOutput=true]$c"`
	} else {
		stepCmd = `c=$(cat hello.txt); echo "##vso[task.setvariable variable=Synced;isOutput=true]$c"`
	}

	yml := `name: E2E Broker Sync
stages:
  - stage: Build
    jobs:
      - job: SyncedJob
        sources: sync
        syncPaths: [hello.txt]
        steps:
          - name: Read synced file
            script: |
              ` + stepCmd + `
`
	pFile := filepath.Join(wsDir, "deskci.yml")
	if err := os.WriteFile(pFile, []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. Start real DeskCI orchestrator server with NO local agents attached
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	eng := scheduler.NewEngine(st, "http://127.0.0.1:0", pFile, wsDir)
	eng.SetBroker(brokerSrv.URL, "e2e-token")
	appSrv := New(st, eng)
	orchSrv := httptest.NewServer(appSrv.Handler())
	defer orchSrv.Close()
	eng.SetServerURL(orchSrv.URL)

	// 4. Register a real PoolWorker with the broker
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pw := agent.NewPoolWorker(agent.PoolConfig{
		BrokerURL:     brokerSrv.URL,
		Token:         "e2e-token",
		ControlListen: "127.0.0.1:0",
		Name:          "pool-e2e-worker",
		Slots:         1,
	})
	go func() { _ = pw.Run(ctx) }()

	// Wait until the worker finishes registering with the broker before triggering the run
	regDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(regDeadline) {
		req, _ := http.NewRequest(http.MethodGet, brokerSrv.URL+"/api/broker/workers", nil)
		req.Header.Set("Authorization", "Bearer e2e-token")
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			var body struct {
				Workers []broker.WorkerInfo `json:"workers"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&body)
			resp.Body.Close()
			if len(body.Workers) == 1 {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}

	res, err := eng.StartRun(scheduler.StartRunRequest{PipelineFile: pFile, WorkspaceDir: wsDir})
	if err != nil {
		t.Fatal(err)
	}
	runID := res.ID
	doneDeadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(doneDeadline) {
		rec, err := st.GetRun(runID)
		if err == nil && (rec.Status == "succeeded" || rec.Status == "failed") {
			jobs, _ := st.GetJobRuns(runID)
			if rec.Status != "succeeded" {
				t.Fatalf("expected run succeeded, got %s (jobs=%+v)", rec.Status, jobs)
			}
			if len(jobs) != 1 || jobs[0].AgentName != "pool-e2e-worker" {
				t.Fatalf("expected job to run on pool-e2e-worker, got %+v", jobs)
			}
			got := strings.TrimSpace(jobs[0].Outputs["Synced"])
			if got != "synced-from-orchestrator" {
				t.Fatalf("expected synced output 'synced-from-orchestrator', got %q", got)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for broker-leased sources: sync job %s to complete", runID)
}
