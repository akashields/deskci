package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadIncludesTemplatesMatrixAndDAG(t *testing.T) {
	dir := t.TempDir()

	// Create template
	tmplDir := filepath.Join(dir, "templates")
	if err := os.MkdirAll(tmplDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tmplContent := `
job: "${{ parameters.name }}"
displayName: "Build ${{ parameters.name }}"
dependsOn: "${{ parameters.dependsOn }}"
locks: "${{ parameters.locks }}"
steps:
  - name: Build
    pwsh: dotnet build "${{ parameters.project }}" -c "${{ parameters.configuration }}"
  - name: Test
    condition: "${{ parameters.runTests }}"
    pwsh: dotnet test "${{ parameters.project }}"
`
	if err := os.WriteFile(filepath.Join(tmplDir, "app.yml"), []byte(tmplContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// Create included apps file
	incDir := filepath.Join(dir, "pipelines")
	if err := os.MkdirAll(incDir, 0o755); err != nil {
		t.Fatal(err)
	}
	appsContent := `
stages:
  - stage: Apps
    dependsOn: [Core]
    jobs:
      - template: ../templates/app.yml
        with:
          configuration: "${{ parameters.configuration }}"
          runTests: "${{ parameters.runTests }}"
          matrix:
            - { name: AppA, project: src/AppA.csproj, dependsOn: [LibA], locks: [shared-proj] }
            - { name: AppB, project: src/AppB.csproj, dependsOn: [LibB] }
`
	if err := os.WriteFile(filepath.Join(incDir, "apps.yml"), []byte(appsContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// Create root pipeline
	rootContent := `
name: Test Suite
buildNumberFormat: "27.1.$(Date:yyyyMMdd)$(Rev:r)"
parameters:
  - name: configuration
    type: string
    default: Debug
    values: [Debug, Release]
  - name: runTests
    type: boolean
    default: true
locks:
  shared-proj: 1
include:
  - pipelines/apps.yml
stages:
  - stage: Restore
    jobs:
      - job: RestoreAll
        steps:
          - pwsh: echo restore
  - stage: Core
    dependsOn: [Restore]
    jobs:
      - job: LibA
        steps:
          - pwsh: echo libA
      - job: LibB
        dependsOn: [LibA]
        steps:
          - pwsh: echo libB
`
	rootFile := filepath.Join(dir, "deskci.yml")
	if err := os.WriteFile(rootFile, []byte(rootContent), 0o644); err != nil {
		t.Fatal(err)
	}

	p, err := Load(rootFile, map[string]any{"configuration": "Release", "runTests": false})
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if len(p.Jobs) != 5 {
		t.Fatalf("expected 5 jobs, got %d", len(p.Jobs))
	}

	// LibA should automatically inherit RestoreAll from stage Core -> Restore
	libA := p.Jobs["LibA"]
	if len(libA.DependsOn) != 1 || libA.DependsOn[0] != "RestoreAll" {
		t.Fatalf("LibA expected DependsOn [RestoreAll], got %v", libA.DependsOn)
	}

	// AppA explicitly depends on LibA so it should NOT wait on LibB
	appA := p.Jobs["AppA"]
	if len(appA.DependsOn) != 1 || appA.DependsOn[0] != "LibA" {
		t.Fatalf("AppA expected DependsOn [LibA], got %v", appA.DependsOn)
	}
	if len(appA.Locks) != 1 || appA.Locks[0] != "shared-proj" {
		t.Fatalf("AppA expected locks [shared-proj], got %v", appA.Locks)
	}
	if !strings.Contains(appA.Steps[0].Pwsh, "-c \"Release\"") {
		t.Fatalf("expected Release configuration in step, got %q", appA.Steps[0].Pwsh)
	}
	if appA.Steps[1].Condition != "false" {
		t.Fatalf("expected Test condition 'false', got %q", appA.Steps[1].Condition)
	}

	// Verify Ancestors(--target AppA) selects only RestoreAll, LibA, AppA
	anc, err := p.Ancestors([]string{"AppA"})
	if err != nil {
		t.Fatal(err)
	}
	if len(anc) != 3 || !anc["RestoreAll"] || !anc["LibA"] || !anc["AppA"] {
		t.Fatalf("unexpected ancestors for AppA: %v", anc)
	}

	// Verify Descendants(--from LibB) selects LibB, AppB
	desc, err := p.Descendants([]string{"LibB"})
	if err != nil {
		t.Fatal(err)
	}
	if len(desc) != 2 || !desc["LibB"] || !desc["AppB"] {
		t.Fatalf("unexpected descendants for LibB: %v", desc)
	}
}

func TestCycleDetection(t *testing.T) {
	dir := t.TempDir()
	yamlText := `
name: Cyclic
stages:
  - stage: Build
    jobs:
      - job: A
        dependsOn: [C]
        steps: [{ pwsh: echo A }]
      - job: B
        dependsOn: [A]
        steps: [{ pwsh: echo B }]
      - job: C
        dependsOn: [B]
        steps: [{ pwsh: echo C }]
`
	f := filepath.Join(dir, "deskci.yml")
	if err := os.WriteFile(f, []byte(yamlText), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Load(f, nil)
	if err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected cycle error, got: %v", err)
	}
}

func TestLoadWithInMemoryOverride(t *testing.T) {
	dir := t.TempDir()
	incFile := filepath.Join(dir, "extra.yml")
	if err := os.WriteFile(incFile, []byte("stages:\n  - stage: Extra\n    jobs:\n      - job: ExtraJob\n        steps: [{ pwsh: echo ok }]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rootFile := filepath.Join(dir, "deskci.yml")
	if err := os.WriteFile(rootFile, []byte("name: OverrideTest\ninclude: [extra.yml]\nstages:\n  - stage: Base\n    jobs:\n      - job: BaseJob\n        steps: [{ pwsh: echo base }]\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Override extra.yml in memory to add a second job without touching disk
	draft := []byte("stages:\n  - stage: Extra\n    jobs:\n      - job: ExtraJob\n        steps: [{ pwsh: echo ok }]\n      - job: DraftJob\n        dependsOn: [BaseJob]\n        steps: [{ pwsh: echo draft }]\n")
	p, err := LoadWithOverrides(rootFile, nil, map[string][]byte{incFile: draft})
	if err != nil {
		t.Fatalf("LoadWithOverrides failed: %v", err)
	}
	if len(p.Jobs) != 3 || p.Jobs["DraftJob"] == nil {
		t.Fatalf("expected 3 jobs including DraftJob, got %d", len(p.Jobs))
	}
}
