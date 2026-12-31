package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var vcsSkipDirs = map[string]bool{
	".git":         true,
	".deskci":      true,
	".tf":          true,
	".svn":         true,
	"node_modules": true,
}

var cleanTargetDirs = map[string]bool{
	"bin":         true,
	"obj":         true,
	"testresults": true,
}

// cleanBuildOutputs removes prior build outputs (bin/, obj/, TestResults/, and
// generated .nupkg/artifacts) without touching source files or VCS directories.
// Package cache directories (.nuget / packages) are only removed when
// cleanPackageCache is explicitly true.
func cleanBuildOutputs(workDir, artDir string, cleanPackageCache bool, emitLog func(int, string, string)) {
	removedDirs := 0
	if workDir != "" {
		_ = filepath.WalkDir(workDir, func(p string, d os.DirEntry, err error) error {
			if err != nil || !d.IsDir() || p == workDir {
				return nil
			}
			low := strings.ToLower(d.Name())
			if vcsSkipDirs[low] {
				return filepath.SkipDir
			}
			if cleanTargetDirs[low] {
				if err := os.RemoveAll(p); err == nil {
					removedDirs++
				}
				return filepath.SkipDir
			}
			if cleanPackageCache && (low == ".nuget" || low == "packages") {
				if err := os.RemoveAll(p); err == nil {
					removedDirs++
				}
				return filepath.SkipDir
			}
			return nil
		})
	}

	removedArt := 0
	if artDir != "" {
		for _, sub := range []string{"nupkg", "publish", "content"} {
			p := filepath.Join(artDir, sub)
			if _, err := os.Stat(p); err == nil {
				if err := os.RemoveAll(p); err == nil {
					removedArt++
				}
			}
		}
		if entries, err := os.ReadDir(artDir); err == nil {
			for _, e := range entries {
				if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".nupkg") {
					if err := os.Remove(filepath.Join(artDir, e.Name())); err == nil {
						removedArt++
					}
				}
			}
		}
	}

	if emitLog != nil {
		extra := ""
		if cleanPackageCache {
			extra = " (including package cache)"
		}
		emitLog(0, "system", fmt.Sprintf("clean: removed %d build dir(s) and %d artifact entry/entries%s; source & VCS untouched", removedDirs, removedArt, extra))
	}
}
