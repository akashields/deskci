package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/akashields/deskci/internal/pipeline"
)

// ComputeJobKey calculates a deterministic SHA-256 cache key for a job from:
//   - its step definitions and working directory
//   - upstream dependency cache keys
//   - resolved contents of all files matched by job.Inputs patterns
//
// Returns ("", nil) when job.Inputs is empty (caching disabled for that job).
func ComputeJobKey(workspaceDir string, job *pipeline.Job, upstreamKeys map[string]string) (string, error) {
	if len(job.Inputs) == 0 {
		return "", nil
	}

	h := sha256.New()
	writeKV := func(k, v string) {
		h.Write([]byte(k))
		h.Write([]byte{0})
		h.Write([]byte(v))
		h.Write([]byte{0})
	}

	writeKV("job", job.ID)
	writeKV("wd", job.WorkingDirectory)

	stepsBytes, _ := json.Marshal(job.Steps)
	writeKV("steps", string(stepsBytes))

	if len(job.Variables) > 0 {
		keys := make([]string, 0, len(job.Variables))
		for k := range job.Variables {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			writeKV("var:"+k, job.Variables[k])
		}
	}

	if len(job.DependsOn) > 0 {
		deps := append([]string(nil), job.DependsOn...)
		sort.Strings(deps)
		for _, d := range deps {
			writeKV("dep:"+d, upstreamKeys[d])
		}
	}

	files, err := matchInputs(workspaceDir, job.Inputs)
	if err != nil {
		return "", err
	}
	for _, rel := range files {
		full := filepath.Join(workspaceDir, filepath.FromSlash(rel))
		f, err := os.Open(full)
		if err != nil {
			continue
		}
		writeKV("file", rel)
		_, _ = io.Copy(h, f)
		_ = f.Close()
		h.Write([]byte{0})
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

// matchInputs expands simple relative paths, standard globs, and /**/ patterns
// relative to workspaceDir, skipping build output directories.
func matchInputs(workspaceDir string, patterns []string) ([]string, error) {
	wsAbs, err := filepath.Abs(workspaceDir)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string

	addRel := func(abs string) {
		rel, err := filepath.Rel(wsAbs, abs)
		if err != nil {
			return
		}
		relSlash := filepath.ToSlash(rel)
		if !seen[relSlash] {
			seen[relSlash] = true
			out = append(out, relSlash)
		}
	}

	for _, raw := range patterns {
		pat := filepath.ToSlash(strings.TrimSpace(raw))
		if pat == "" {
			continue
		}
		// Fast path: no glob wildcards -> single file or directory
		if !strings.ContainsAny(pat, "*?[") {
			target := filepath.Join(wsAbs, filepath.FromSlash(pat))
			info, err := os.Stat(target)
			if err != nil {
				continue
			}
			if !info.IsDir() {
				addRel(target)
				continue
			}
			_ = filepath.WalkDir(target, func(p string, d fs.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if d.IsDir() {
					if shouldSkipCacheDir(d.Name()) {
						return filepath.SkipDir
					}
					return nil
				}
				addRel(p)
				return nil
			})
			continue
		}

		// Glob path (supports ** by walking base prefix)
		basePrefix := pat
		if idx := strings.IndexAny(pat, "*?["); idx >= 0 {
			basePrefix = pat[:idx]
			if slash := strings.LastIndex(basePrefix, "/"); slash >= 0 {
				basePrefix = basePrefix[:slash]
			} else {
				basePrefix = ""
			}
		}
		walkRoot := wsAbs
		if basePrefix != "" {
			walkRoot = filepath.Join(wsAbs, filepath.FromSlash(basePrefix))
		}
		if _, err := os.Stat(walkRoot); err != nil {
			continue
		}
		_ = filepath.WalkDir(walkRoot, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if shouldSkipCacheDir(d.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			rel, rerr := filepath.Rel(wsAbs, p)
			if rerr != nil {
				return nil
			}
			if matchGlob(pat, filepath.ToSlash(rel)) {
				addRel(p)
			}
			return nil
		})
	}

	sort.Strings(out)
	return out, nil
}

func matchGlob(pattern, relSlash string) bool {
	if strings.Contains(pattern, "**") {
		parts := strings.Split(pattern, "**")
		prefix := strings.TrimRight(parts[0], "/")
		suffix := strings.TrimLeft(parts[len(parts)-1], "/")
		if prefix != "" && !strings.HasPrefix(relSlash, prefix+"/") && relSlash != prefix {
			return false
		}
		if suffix == "" {
			return true
		}
		if ok, _ := filepath.Match(suffix, filepath.Base(relSlash)); ok {
			return true
		}
		if ok, _ := filepath.Match(suffix, relSlash); ok {
			return true
		}
		return strings.HasSuffix(relSlash, suffix)
	}
	ok, _ := filepath.Match(pattern, relSlash)
	return ok
}

func shouldSkipCacheDir(name string) bool {
	n := strings.ToLower(name)
	return n == ".git" || n == ".deskci" || n == ".vs" || n == "bin" || n == "obj" || n == "node_modules" || n == "artifacts" || n == "packages"
}
