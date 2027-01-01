package runner

import (
	"runtime"
	"testing"
	"time"

	"github.com/akashields/deskci/internal/pipeline"
	"github.com/akashields/deskci/internal/protocol"
)

func TestExecuteJobDoesNotHangOnInheritedPipeAfterExit(t *testing.T) {
	dir := t.TempDir()
	var step pipeline.StepSpec
	if runtime.GOOS == "windows" {
		step = pipeline.StepSpec{
			Name: "Simulate Build succeeded with lingering child",
			Pwsh: `Write-Output "Build succeeded."; Start-Process -NoNewWindow -FilePath "powershell.exe" -ArgumentList "-NoProfile","-Command","Start-Sleep -Seconds 20"; exit 0`,
		}
	} else {
		step = pipeline.StepSpec{
			Name: "Simulate Build succeeded with lingering child",
			Bash: `echo "Build succeeded."; (sleep 20) & exit 0`,
		}
	}

	var stepStatuses []string
	cb := Callbacks{
		OnStepUpdate: func(p protocol.StepUpdatePayload) {
			stepStatuses = append(stepStatuses, p.Status)
		},
		OnLogBatch: func(protocol.LogBatchPayload) {},
		OnIssue:    func(protocol.IssuePayload) {},
		OnSetVar:   func(protocol.SetVarPayload) {},
	}

	job := protocol.JobAssignment{
		RunID:          "run-pipe-test",
		JobID:          "Build_ApiSharedLibrary",
		WorkspaceDir:   dir,
		ArtifactsDir:   dir,
		TimeoutMinutes: 1,
		Steps:          []pipeline.StepSpec{step},
	}

	start := time.Now()
	res := ExecuteJob(t.Context(), job, nil, cb)
	elapsed := time.Since(start)

	if res.Status != "succeeded" || res.ExitCode != 0 {
		t.Fatalf("expected succeeded/0, got %+v", res)
	}
	if elapsed > 12*time.Second {
		t.Fatalf("expected fast exit after main process completed, took %s", elapsed)
	}
	if len(stepStatuses) < 2 || stepStatuses[len(stepStatuses)-1] != "succeeded" {
		t.Fatalf("expected final step status=succeeded, got %v", stepStatuses)
	}
}
