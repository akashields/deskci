package scheduler

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/akashields/deskci/internal/protocol"
	"github.com/akashields/deskci/internal/store"
)

type mockSender struct {
	mu       sync.Mutex
	assigned []protocol.JobAssignment
}

func (m *mockSender) Send(env protocol.Envelope) error {
	if env.Type == protocol.MsgAssignJob {
		var a protocol.JobAssignment
		if err := json.Unmarshal(env.Payload, &a); err == nil {
			m.mu.Lock()
			m.assigned = append(m.assigned, a)
			m.mu.Unlock()
		}
	}
	return nil
}

func (m *mockSender) Close() error { return nil }

func (m *mockSender) popAll() []protocol.JobAssignment {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := append([]protocol.JobAssignment(nil), m.assigned...)
	m.assigned = nil
	return out
}

func TestSchedulerLocksFailureSkipAndRetry(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	yml := `
name: Scheduler Test
buildNumberFormat: "27.1.$(Date:yyyyMMdd)$(Rev:r)"
locks:
  shared: 1
stages:
  - stage: Build
    jobs:
      - job: A
        locks: [shared]
        steps: [{ pwsh: echo A }]
      - job: B
        locks: [shared]
        steps: [{ pwsh: echo B }]
      - job: C
        dependsOn: [A]
        steps: [{ pwsh: echo C }]
      - job: D
        dependsOn: [B]
        steps: [{ pwsh: echo D }]
`
	pFile := filepath.Join(dir, "deskci.yml")
	if err := os.WriteFile(pFile, []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := NewEngine(st, "http://127.0.0.1:5050", pFile, dir)
	sender := &mockSender{}
	eng.RegisterAgent(sender, protocol.RegisterPayload{
		AgentID: "a1", Name: "local-1", OS: "windows", Arch: "amd64", Slots: 4,
	})

	run, err := eng.StartRun(StartRunRequest{PipelineFile: pFile, WorkspaceDir: dir})
	if err != nil {
		t.Fatal(err)
	}

	// A and B both require lock 'shared' (capacity 1), so ONLY ONE should be leased!
	leased := sender.popAll()
	if len(leased) != 1 || leased[0].JobID != "A" {
		t.Fatalf("expected only A leased due to shared lock, got %+v", leased)
	}

	// Fail A: C should be skipped, AND B should immediately acquire the lock and be leased!
	eng.HandleJobComplete(protocol.JobCompletePayload{
		RunID: run.ID, JobID: "A", Status: "failed", ExitCode: 1, ErrorMsg: "boom",
	})

	leased = sender.popAll()
	if len(leased) != 1 || leased[0].JobID != "B" {
		t.Fatalf("expected B leased after A released shared lock, got %+v", leased)
	}

	// Succeed B -> D should be leased
	eng.HandleJobComplete(protocol.JobCompletePayload{
		RunID: run.ID, JobID: "B", Status: "succeeded", ExitCode: 0,
	})
	leased = sender.popAll()
	if len(leased) != 1 || leased[0].JobID != "D" {
		t.Fatalf("expected D leased after B succeeded, got %+v", leased)
	}

	// Succeed D -> Run should finish as failed (A failed, C skipped, B & D succeeded)
	eng.HandleJobComplete(protocol.JobCompletePayload{
		RunID: run.ID, JobID: "D", Status: "succeeded", ExitCode: 0,
	})

	rec, err := st.GetRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != "failed" || rec.JobCounts.Succeeded != 2 || rec.JobCounts.Failed != 1 || rec.JobCounts.Skipped != 1 {
		t.Fatalf("unexpected run summary: status=%s counts=%+v", rec.Status, rec.JobCounts)
	}

	// Now RetryFailed: ONLY A should be re-leased (B and D stay succeeded!)
	if _, err := eng.RetryFailed(run.ID); err != nil {
		t.Fatal(err)
	}
	leased = sender.popAll()
	if len(leased) != 1 || leased[0].JobID != "A" || leased[0].Attempt != 2 {
		t.Fatalf("expected A (attempt 2) leased on retry, got %+v", leased)
	}

	// Succeed A -> C should now be leased!
	eng.HandleJobComplete(protocol.JobCompletePayload{
		RunID: run.ID, JobID: "A", Status: "succeeded", ExitCode: 0,
	})
	leased = sender.popAll()
	if len(leased) != 1 || leased[0].JobID != "C" {
		t.Fatalf("expected C leased after A succeeded on retry, got %+v", leased)
	}
	eng.HandleJobComplete(protocol.JobCompletePayload{
		RunID: run.ID, JobID: "C", Status: "succeeded", ExitCode: 0,
	})

	rec, _ = st.GetRun(run.ID)
	if rec.Status != "succeeded" || rec.JobCounts.Succeeded != 4 {
		t.Fatalf("expected full success after retry, got status=%s counts=%+v", rec.Status, rec.JobCounts)
	}
}
