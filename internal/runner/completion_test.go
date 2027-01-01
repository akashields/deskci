package runner

import (
	"os"
	"runtime"
	"strings"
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

func TestWriteGeneratedNuGetConfig(t *testing.T) {
	job := protocol.JobAssignment{RunID: "run-cfg-1", JobID: "Build_App"}
	vars := map[string]string{
		"DESKCI_NUGET_FEEDS": `[
			{"name":"deskci-run","url":"http://vm114:5050/api/runs/run-cfg-1/nuget/v3/index.json"},
			{"name":"deskci-binary-packages","url":"http://vm114:5050/api/nuget/feeds/binary-packages/v3/index.json"},
			{"name":"nuget.org","url":"https://api.nuget.org/v3/index.json"}
		]`,
	}
	cfgPath, cleanup := writeGeneratedNuGetConfig(job, vars)
	if cfgPath == "" {
		t.Fatalf("expected generated NuGet.config path")
	}
	b, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		"<clear />",
		`key="deskci-run"`,
		`key="deskci-binary-packages"`,
		`allowInsecureConnections="true"`,
		`key="nuget.org"`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("generated NuGet.config missing %s:\n%s", want, s)
		}
	}
	if strings.Contains(s, `value="https://api.nuget.org/v3/index.json" allowInsecureConnections`) {
		t.Fatalf("HTTPS nuget.org source must not set allowInsecureConnections:\n%s", s)
	}
	cleanup()
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("expected temp NuGet.config cleaned up")
	}

	// Explicit DESKCI_NUGET_ALLOW_INSECURE=false omits allowInsecureConnections
	vars["DESKCI_NUGET_ALLOW_INSECURE"] = "false"
	cfgPath2, cleanup2 := writeGeneratedNuGetConfig(job, vars)
	defer cleanup2()
	b2, err := os.ReadFile(cfgPath2)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b2), "allowInsecureConnections") {
		t.Fatalf("expected allowInsecureConnections omitted when DESKCI_NUGET_ALLOW_INSECURE=false:\n%s", string(b2))
	}
}
