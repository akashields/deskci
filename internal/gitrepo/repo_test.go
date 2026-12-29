package gitrepo

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitRepoCommitScopedHistoryRestoreAndRevert(t *testing.T) {
	root := t.TempDir()
	t.Cleanup(func() {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				_ = os.Chmod(p, 0o666)
			}
			return nil
		})
	})
	mgr := NewManager(root, nil)
	if _, _, ok := mgr.ResolveGit(); !ok {
		t.Skip("git not installed on test machine")
	}

	// Simulate SQLite DB file to confirm .gitignore keeps it untracked
	if err := os.WriteFile(filepath.Join(root, "deskci.db"), []byte("sqlite-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	devDir := filepath.Join(root, "pipelines", "suite-dev")
	hfDir := filepath.Join(root, "pipelines", "suite-hotfix")
	_ = os.MkdirAll(devDir, 0o755)
	_ = os.MkdirAll(hfDir, 0o755)

	devYml := filepath.Join(devDir, "deskci.yml")
	hfYml := filepath.Join(hfDir, "deskci.yml")

	// Commit 1: Dev v1
	_ = os.WriteFile(devYml, []byte("name: Dev v1\n"), 0o644)
	sha1, ok1, err := mgr.Commit("Create Suite Dev v1", devDir)
	if err != nil || !ok1 || sha1 == "" {
		t.Fatalf("commit 1 failed: sha=%q ok=%v err=%v", sha1, ok1, err)
	}

	// Commit 2: Hotfix v1
	_ = os.WriteFile(hfYml, []byte("name: Hotfix v1\n"), 0o644)
	_, ok2, err := mgr.Commit("Create Suite Hotfix", hfDir)
	if err != nil || !ok2 {
		t.Fatalf("commit 2 failed: %v", err)
	}

	// Commit 3: Dev v2 + extra file
	extraFile := filepath.Join(devDir, "extra.yml")
	_ = os.WriteFile(devYml, []byte("name: Dev v2\n"), 0o644)
	_ = os.WriteFile(extraFile, []byte("stages: []\n"), 0o644)
	sha3, ok3, err := mgr.Commit("Update Dev to v2", devDir)
	if err != nil || !ok3 {
		t.Fatalf("commit 3 failed: %v", err)
	}

	// Scoped history for suite-dev should show 2 commits (not Hotfix!)
	devCommits, err := mgr.ListCommits(devDir, 20)
	if err != nil || len(devCommits) != 2 {
		t.Fatalf("expected 2 dev commits, got %d (%v): %+v", len(devCommits), err, devCommits)
	}
	if len(devCommits[0].Pipelines) != 1 || devCommits[0].Pipelines[0] != "suite-dev" {
		t.Fatalf("expected pipeline slug 'suite-dev', got %+v", devCommits[0].Pipelines)
	}

	// Diff check on sha3
	detail, err := mgr.GetCommitDetail(sha3, devDir)
	if err != nil || !strings.Contains(detail.Diff, "+name: Dev v2") {
		t.Fatalf("expected diff with '+name: Dev v2', got err=%v diff=%s", err, detail.Diff)
	}

	// Restore suite-dev back to sha1 (forward commit; removes extra.yml and restores Dev v1!)
	restoreSHA, err := mgr.RestoreToCommit(sha1, devDir, "")
	if err != nil || restoreSHA == "" {
		t.Fatalf("RestoreToCommit failed: %v", err)
	}
	restoredBytes, _ := os.ReadFile(devYml)
	if string(restoredBytes) != "name: Dev v1\n" {
		t.Fatalf("expected restored content 'name: Dev v1', got %q", string(restoredBytes))
	}
	if _, err := os.Stat(extraFile); !os.IsNotExist(err) {
		t.Fatalf("expected extra.yml removed after restoring to sha1")
	}
	// Meanwhile Hotfix must remain completely untouched!
	hfBytes, _ := os.ReadFile(hfYml)
	if string(hfBytes) != "name: Hotfix v1\n" {
		t.Fatalf("hotfix should be untouched, got %q", string(hfBytes))
	}

	// Revert the restore commit -> brings back Dev v2!
	if _, err := mgr.RevertCommit(restoreSHA, ""); err != nil {
		t.Fatalf("RevertCommit failed: %v", err)
	}
	revertedBytes, _ := os.ReadFile(devYml)
	if string(revertedBytes) != "name: Dev v2\n" {
		t.Fatalf("expected Dev v2 after reverting restore commit, got %q", string(revertedBytes))
	}
}
