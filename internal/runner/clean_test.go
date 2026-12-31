package runner

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCleanBuildOutputsPreservesSourceAndVCS(t *testing.T) {
	ws := t.TempDir()
	art := filepath.Join(ws, "artifacts")

	mustMk := func(rel string) {
		p := filepath.Join(ws, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Build outputs that MUST be removed
	mustMk("src/App/bin/Debug/App.dll")
	mustMk("src/App/obj/project.assets.json")
	mustMk("src/App.Tests/TestResults/out.trx")
	mustMk("artifacts/nupkg/MyPkg.1.0.0.nupkg")
	mustMk("artifacts/publish/App/App.exe")
	mustMk("artifacts/Legacy.nupkg")

	// Source, VCS, and package cache (should stay intact when cleanPackageCache=false)
	mustMk("src/App/Program.cs")
	mustMk(".git/HEAD")
	mustMk(".nuget/packages/foo/foo.nupkg")

	cleanBuildOutputs(ws, art, false, nil)

	for _, removed := range []string{
		"src/App/bin",
		"src/App/obj",
		"src/App.Tests/TestResults",
		"artifacts/nupkg",
		"artifacts/publish",
		"artifacts/Legacy.nupkg",
	} {
		if _, err := os.Stat(filepath.Join(ws, removed)); !os.IsNotExist(err) {
			t.Errorf("expected %s to be removed", removed)
		}
	}
	for _, kept := range []string{
		"src/App/Program.cs",
		".git/HEAD",
		".nuget/packages/foo/foo.nupkg",
	} {
		if _, err := os.Stat(filepath.Join(ws, kept)); err != nil {
			t.Errorf("expected %s to be preserved, err=%v", kept, err)
		}
	}

	// Explicitly requesting cleanPackageCache=true removes .nuget as well
	cleanBuildOutputs(ws, art, true, nil)
	if _, err := os.Stat(filepath.Join(ws, ".nuget")); !os.IsNotExist(err) {
		t.Errorf("expected .nuget to be removed when cleanPackageCache=true")
	}
	if _, err := os.Stat(filepath.Join(ws, "src/App/Program.cs")); err != nil {
		t.Errorf("expected source file to remain preserved")
	}
}
