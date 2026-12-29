package cache

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/akashields/deskci/internal/pipeline"
)

func TestComputeJobKeyChangesOnInputOrUpstream(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src", "Core", "Foo.cs")
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("class Foo { int X = 1; }"), 0o644); err != nil {
		t.Fatal(err)
	}

	// File inside obj/ must be ignored
	objFile := filepath.Join(dir, "src", "Core", "obj", "cache.txt")
	_ = os.MkdirAll(filepath.Dir(objFile), 0o755)
	_ = os.WriteFile(objFile, []byte("v1"), 0o644)

	job := &pipeline.Job{
		ID:        "Lib_Core",
		DependsOn: []string{"Prepare"},
		Inputs:    []string{"src/Core/**/*.cs"},
		Steps:     []pipeline.StepSpec{{Name: "Build", Pwsh: "dotnet build"}},
	}

	k1, err := ComputeJobKey(dir, job, map[string]string{"Prepare": "up1"})
	if err != nil || k1 == "" {
		t.Fatalf("expected non-empty key, got %q err=%v", k1, err)
	}

	// Changing obj/ should NOT change the cache key
	_ = os.WriteFile(objFile, []byte("v2"), 0o644)
	k2, _ := ComputeJobKey(dir, job, map[string]string{"Prepare": "up1"})
	if k2 != k1 {
		t.Fatalf("expected unchanged key after obj/ edit, got %q vs %q", k1, k2)
	}

	// Changing source file MUST change the cache key
	_ = os.WriteFile(src, []byte("class Foo { int X = 2; }"), 0o644)
	k3, _ := ComputeJobKey(dir, job, map[string]string{"Prepare": "up1"})
	if k3 == k1 {
		t.Fatal("expected different key after source file edit")
	}

	// Changing upstream key MUST change the cache key
	k4, _ := ComputeJobKey(dir, job, map[string]string{"Prepare": "up2"})
	if k4 == k3 {
		t.Fatal("expected different key after upstream key change")
	}
}
