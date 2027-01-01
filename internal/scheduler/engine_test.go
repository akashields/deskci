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

func TestEphemeralAgentAutoCleanup(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	eng := NewEngine(st, "http://127.0.0.1:5050", "", dir)
	sender := &mockSender{}

	// Subscribe to UI events to verify agent_removed vs agent_updated
	ch := eng.Subscribe("")
	defer eng.Unsubscribe(ch)

	eng.RegisterAgent(sender, protocol.RegisterPayload{
		AgentID: "perm-1", Name: "persistent-host", OS: "windows", Arch: "amd64", Slots: 2, Ephemeral: false,
	})
	eng.RegisterAgent(sender, protocol.RegisterPayload{
		AgentID: "eph-1", Name: "pool-worker", OS: "windows", Arch: "amd64", Slots: 1, Ephemeral: true,
	})

	agents, err := st.ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 2 {
		t.Fatalf("expected 2 online agents, got %d", len(agents))
	}

	eng.UnregisterAgent("eph-1")
	eng.UnregisterAgent("perm-1")

	agents, err = st.ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 1 || agents[0].ID != "perm-1" || agents[0].Status != "offline" {
		t.Fatalf("expected only persistent offline agent perm-1, got %+v", agents)
	}

	var sawRemoved, sawPermOffline bool
	for {
		select {
		case evt := <-ch:
			if evt.Type == "agent_removed" {
				if m, ok := evt.Data.(map[string]string); ok && m["id"] == "eph-1" {
					sawRemoved = true
				}
			}
			if evt.Type == "agent_updated" {
				if a, ok := evt.Data.(store.AgentRecord); ok && a.ID == "perm-1" && a.Status == "offline" {
					sawPermOffline = true
				}
			}
		default:
			goto done
		}
	}
done:
	if !sawRemoved {
		t.Fatalf("expected agent_removed event for eph-1")
	}
	if !sawPermOffline {
		t.Fatalf("expected agent_updated offline event for perm-1")
	}
}

func TestLeaseAckTimeoutAndRequeue(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	yml := `
name: Lease Watchdog Test
stages:
  - stage: Build
    jobs:
      - job: ApiShared
        steps: [{ pwsh: echo hello }]
`
	pFile := filepath.Join(dir, "deskci.yml")
	if err := os.WriteFile(pFile, []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := NewEngine(st, "http://127.0.0.1:5050", pFile, dir)
	eng.SetLeaseTimeout(50 * 1e6) // 50ms

	s1 := &mockSender{}
	eng.RegisterAgent(s1, protocol.RegisterPayload{
		AgentID: "local-1", Name: "local-worker", OS: "windows", Arch: "amd64", Slots: 1,
	})

	run, err := eng.StartRun(StartRunRequest{PipelineFile: pFile, WorkspaceDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	leased := s1.popAll()
	if len(leased) != 1 || leased[0].JobID != "ApiShared" {
		t.Fatalf("expected ApiShared leased to local-worker, got %+v", leased)
	}

	getJob := func() store.JobRunRecord {
		jobs, err := st.GetJobRuns(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, j := range jobs {
			if j.JobID == "ApiShared" {
				return j
			}
		}
		t.Fatalf("job ApiShared not found")
		return store.JobRunRecord{}
	}

	// 1. Unacknowledged lease past timeout MUST release slot, log reason, and requeue
	jr := getJob()
	requeued := eng.CheckStaleLeases(jr.StartedAt.Add(1 * 1e9))
	if requeued != 1 {
		t.Fatalf("expected 1 unacked stale lease requeued, got %d", requeued)
	}

	// 2. Confirm ack keeps status == leased AND clears timeout so slow source sync never requeues
	eng.HandleLeaseAck(protocol.LeaseAckPayload{
		AgentID: "local-1", RunID: run.ID, JobID: "ApiShared", SlotIndex: 0, Accepted: true,
	})
	jr = getJob()
	if jr.Status != "leased" {
		t.Fatalf("expected status=leased after ack before first step, got %s", jr.Status)
	}
	if n := eng.CheckStaleLeases(jr.StartedAt.Add(120 * 1e9)); n != 0 {
		t.Fatalf("expected 0 stale leases once acknowledged (slow source sync), got %d", n)
	}

	// 3. Explicit non-already-active reject from owner immediately requeues without waiting for timeout
	eng.HandleLeaseAck(protocol.LeaseAckPayload{
		AgentID: "local-1", RunID: run.ID, JobID: "ApiShared", SlotIndex: 0, Accepted: false, ErrorMsg: "disk full",
	})
	logs, _ := st.ReadLogs(run.ID, "ApiShared")
	if len(logs) == 0 {
		t.Fatalf("expected timeout/reject system log entry recorded for UI visibility")
	}

	// First step update moves leased -> running and prevents stale timeout requeue
	eng.HandleStepUpdate(protocol.StepUpdatePayload{
		RunID: run.ID, JobID: "ApiShared", StepIndex: 0, Status: "running",
	})
	jr = getJob()
	if jr.Status != "running" {
		t.Fatalf("expected status=running after first step update, got %s", jr.Status)
	}
	if n := eng.CheckStaleLeases(jr.StartedAt.Add(60 * 1e9)); n != 0 {
		t.Fatalf("expected 0 stale leases once running, got %d", n)
	}
}

func TestSameAgentDependencyChainAndHeartbeatReconcile(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	yml := `
name: Same Agent Chain Test
stages:
  - stage: Build
    jobs:
      - job: Build_FeatureManagement
        steps: [{ pwsh: echo FM }]
      - job: Build_ApiSharedLibrary
        dependsOn: [Build_FeatureManagement]
        steps: [{ pwsh: echo API }]
`
	pFile := filepath.Join(dir, "deskci.yml")
	if err := os.WriteFile(pFile, []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := NewEngine(st, "http://127.0.0.1:5050", pFile, dir)
	s1 := &mockSender{}
	eng.RegisterAgent(s1, protocol.RegisterPayload{
		AgentID: "k8s-1", Name: "k8s-linux-pool", OS: "linux", Arch: "amd64", Slots: 1, Ephemeral: true,
	})

	run, err := eng.StartRun(StartRunRequest{PipelineFile: pFile, WorkspaceDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	leased := s1.popAll()
	if len(leased) != 1 || leased[0].JobID != "Build_FeatureManagement" {
		t.Fatalf("expected Build_FeatureManagement first, got %+v", leased)
	}

	// Complete first job: same agent must stay registered and immediately receive Build_ApiSharedLibrary
	eng.HandleStepUpdate(protocol.StepUpdatePayload{RunID: run.ID, JobID: "Build_FeatureManagement", StepIndex: 0, Status: "running"})
	eng.HandleStepUpdate(protocol.StepUpdatePayload{RunID: run.ID, JobID: "Build_FeatureManagement", StepIndex: 0, Status: "succeeded", ExitCode: 0})
	eng.HandleJobComplete(protocol.JobCompletePayload{RunID: run.ID, JobID: "Build_FeatureManagement", Status: "succeeded", ExitCode: 0})

	leased = s1.popAll()
	if len(leased) != 1 || leased[0].JobID != "Build_ApiSharedLibrary" {
		t.Fatalf("expected Build_ApiSharedLibrary dispatched to same agent, got %+v", leased)
	}

	// Move second job to running, then simulate agent reporting busySlots=0 on 2 consecutive heartbeats
	eng.HandleStepUpdate(protocol.StepUpdatePayload{RunID: run.ID, JobID: "Build_ApiSharedLibrary", StepIndex: 0, Status: "running"})
	eng.HandleHeartbeat(protocol.HeartbeatPayload{AgentID: "k8s-1", BusySlots: 0})
	eng.HandleHeartbeat(protocol.HeartbeatPayload{AgentID: "k8s-1", BusySlots: 0})

	jobs, err := st.GetJobRuns(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	var apiStatus string
	for _, j := range jobs {
		if j.JobID == "Build_ApiSharedLibrary" {
			apiStatus = j.Status
		}
	}
	if apiStatus != "failed" {
		t.Fatalf("expected heartbeat reconciliation to mark stalled running job failed, got %s", apiStatus)
	}
}

func TestJobCompleteReconcilesStuckRunningStepAndUnblocksDownstream(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	yml := `
name: OutOfOrder Complete Test
stages:
  - stage: Build
    jobs:
      - job: Build_ApiSharedLibrary
        steps:
          - { name: Download, pwsh: echo dl }
          - { name: Restore, pwsh: echo restore }
          - { name: Build, pwsh: echo build }
          - { name: Publish, pwsh: echo pub }
      - job: Build_QFrame
        dependsOn: [Build_ApiSharedLibrary]
        steps:
          - { name: BuildQ, pwsh: echo q }
`
	pFile := filepath.Join(dir, "deskci.yml")
	if err := os.WriteFile(pFile, []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := NewEngine(st, "http://127.0.0.1:5050", pFile, dir)
	s1 := &mockSender{}
	eng.RegisterAgent(s1, protocol.RegisterPayload{
		AgentID: "k8s-linux-1", Name: "k8s-linux-4cbf4fac", OS: "linux", Arch: "amd64", Slots: 1, Ephemeral: true,
	})

	run, err := eng.StartRun(StartRunRequest{PipelineFile: pFile, WorkspaceDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	_ = s1.popAll()

	// Step 0 & 1 succeed, Step 2 enters running, then job_complete arrives with Step 2 still `running`
	eng.HandleStepUpdate(protocol.StepUpdatePayload{RunID: run.ID, JobID: "Build_ApiSharedLibrary", StepIndex: 0, Status: "succeeded"})
	eng.HandleStepUpdate(protocol.StepUpdatePayload{RunID: run.ID, JobID: "Build_ApiSharedLibrary", StepIndex: 1, Status: "succeeded"})
	eng.HandleStepUpdate(protocol.StepUpdatePayload{RunID: run.ID, JobID: "Build_ApiSharedLibrary", StepIndex: 2, Status: "running"})
	eng.HandleJobComplete(protocol.JobCompletePayload{RunID: run.ID, JobID: "Build_ApiSharedLibrary", Status: "succeeded", ExitCode: 0})

	jobs, err := st.GetJobRuns(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	var apiJob *store.JobRunRecord
	for i := range jobs {
		if jobs[i].JobID == "Build_ApiSharedLibrary" {
			apiJob = &jobs[i]
		}
	}
	if apiJob == nil || apiJob.Status != "succeeded" || apiJob.FinishedAt == nil {
		t.Fatalf("expected Build_ApiSharedLibrary succeeded with finishedAt, got %+v", apiJob)
	}
	if apiJob.Steps[2].Status != "succeeded" || apiJob.Steps[2].FinishedAt == nil {
		t.Fatalf("expected stuck Step 2 reconciled to succeeded with finishedAt, got %+v", apiJob.Steps[2])
	}

	leased := s1.popAll()
	if len(leased) != 1 || leased[0].JobID != "Build_QFrame" {
		t.Fatalf("expected downstream Build_QFrame dispatched immediately, got %+v", leased)
	}
}

func TestHighVolumeWarningsDoNotBlockCompletion(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	yml := `
name: High Volume Warnings Test
stages:
  - stage: Build
    jobs:
      - job: Build_ApiSharedLibrary
        steps:
          - { name: Download, pwsh: echo dl }
          - { name: Restore, pwsh: echo restore }
          - { name: Build, pwsh: echo build }
          - { name: Publish, pwsh: echo pub }
`
	pFile := filepath.Join(dir, "deskci.yml")
	if err := os.WriteFile(pFile, []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := NewEngine(st, "http://127.0.0.1:5050", pFile, dir)
	s1 := &mockSender{}
	eng.RegisterAgent(s1, protocol.RegisterPayload{
		AgentID: "k8s-linux-1", Name: "k8s-linux-ab192451", OS: "linux", Arch: "amd64", Slots: 1, Ephemeral: true,
	})
	run, err := eng.StartRun(StartRunRequest{PipelineFile: pFile, WorkspaceDir: dir})
	if err != nil {
		t.Fatal(err)
	}

	eng.HandleStepUpdate(protocol.StepUpdatePayload{RunID: run.ID, JobID: "Build_ApiSharedLibrary", StepIndex: 0, Status: "succeeded"})
	eng.HandleStepUpdate(protocol.StepUpdatePayload{RunID: run.ID, JobID: "Build_ApiSharedLibrary", StepIndex: 1, Status: "succeeded"})
	eng.HandleStepUpdate(protocol.StepUpdatePayload{RunID: run.ID, JobID: "Build_ApiSharedLibrary", StepIndex: 2, Status: "running"})

	entries := make([]store.LogEntry, 0, 2000)
	for i := 0; i < 2000; i++ {
		entries = append(entries, store.LogEntry{Seq: int64(i), StepIndex: 2, Stream: "stdout", Text: "warning CS8602: Dereference of a possibly null reference."})
	}
	eng.HandleLogBatch(protocol.LogBatchPayload{RunID: run.ID, JobID: "Build_ApiSharedLibrary", Entries: entries})
	for i := 0; i < 500; i++ {
		eng.HandleIssue(protocol.IssuePayload{
			RunID: run.ID, JobID: "Build_ApiSharedLibrary",
			Issue: store.Issue{Type: "warning", Message: "CS8602"},
		})
	}
	eng.HandleStepUpdate(protocol.StepUpdatePayload{RunID: run.ID, JobID: "Build_ApiSharedLibrary", StepIndex: 2, Status: "succeeded"})
	eng.HandleStepUpdate(protocol.StepUpdatePayload{RunID: run.ID, JobID: "Build_ApiSharedLibrary", StepIndex: 3, Status: "succeeded"})
	eng.HandleJobComplete(protocol.JobCompletePayload{RunID: run.ID, JobID: "Build_ApiSharedLibrary", Status: "succeeded", ExitCode: 0})

	jobs, err := st.GetJobRuns(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	jr := jobs[0]
	if jr.Status != "succeeded" || jr.Steps[2].Status != "succeeded" || jr.Steps[3].Status != "succeeded" {
		t.Fatalf("expected all succeeded, got job=%s steps=%+v", jr.Status, jr.Steps)
	}
	if len(jr.Issues) != maxPersistedIssuesPerJob {
		t.Fatalf("expected issues capped at %d, got %d", maxPersistedIssuesPerJob, len(jr.Issues))
	}
}

func TestDuplicateLeaseDoesNotRequeueOrClobberOwner(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	yml := `
name: Duplicate Lease Test
stages:
  - stage: Build
    jobs:
      - job: Build_Qnxt_DataServices
        steps: [{ pwsh: echo data }]
`
	pFile := filepath.Join(dir, "deskci.yml")
	if err := os.WriteFile(pFile, []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := NewEngine(st, "http://127.0.0.1:5050", pFile, dir)
	s1 := &mockSender{}
	s2 := &mockSender{}
	eng.RegisterAgent(s1, protocol.RegisterPayload{
		AgentID: "2e1b1f73", Name: "k8s-windows-07d2a44f", OS: "windows", Arch: "amd64", Slots: 1, Ephemeral: true,
	})
	eng.RegisterAgent(s2, protocol.RegisterPayload{
		AgentID: "other999", Name: "k8s-windows-4fc4a09d", OS: "windows", Arch: "amd64", Slots: 1, Ephemeral: true,
	})

	run, err := eng.StartRun(StartRunRequest{PipelineFile: pFile, WorkspaceDir: dir})
	if err != nil {
		t.Fatal(err)
	}

	// Determine whichever agent won the single authoritative lease
	getJob := func() store.JobRunRecord {
		jobs, err := st.GetJobRuns(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return jobs[0]
	}
	owner := getJob()
	if owner.Status != "leased" || owner.AgentID == "" {
		t.Fatalf("expected single authoritative lease, got %+v", owner)
	}
	nonOwnerID := "other999"
	if owner.AgentID == nonOwnerID {
		nonOwnerID = "2e1b1f73"
	}

	// 1. Rejection from non-owner agent MUST be ignored (no requeue, no owner change, no error).
	eng.HandleLeaseAck(protocol.LeaseAckPayload{
		AgentID: nonOwnerID, RunID: run.ID, JobID: "Build_Qnxt_DataServices", SlotIndex: 0, Accepted: false, ErrorMsg: "duplicate",
	})
	after1 := getJob()
	if after1.Status != "leased" || after1.AgentID != owner.AgentID || after1.ErrorMsg != "" {
		t.Fatalf("non-owner rejection clobbered lease: before=%+v after=%+v", owner, after1)
	}

	// 2. "job already active" from owning agent MUST be treated as idempotent accept, NOT requeue.
	eng.HandleLeaseAck(protocol.LeaseAckPayload{
		AgentID: owner.AgentID, RunID: run.ID, JobID: "Build_Qnxt_DataServices", SlotIndex: 0, Accepted: false, ErrorMsg: "job already active on agent",
	})
	after2 := getJob()
	if after2.Status != "leased" || after2.AgentID != owner.AgentID || after2.ErrorMsg != "" {
		t.Fatalf("already-active duplicate requeued owner's job: %+v", after2)
	}

	// 3. First step transitions to running cleanly under the same owner.
	eng.HandleStepUpdate(protocol.StepUpdatePayload{RunID: run.ID, JobID: "Build_Qnxt_DataServices", StepIndex: 0, Status: "running"})
	after3 := getJob()
	if after3.Status != "running" || after3.AgentID != owner.AgentID {
		t.Fatalf("expected running under authoritative owner %s, got %+v", owner.AgentID, after3)
	}
}
