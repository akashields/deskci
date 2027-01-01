package server

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/akashields/deskci/internal/store"
)

type pipelineBackupManifest struct {
	Version    string                 `json:"version"`
	CreatedAt  string                 `json:"createdAt"`
	Pipelines  []store.PipelineRecord `json:"pipelines"`
}

// handleBackupPipelines streams a ZIP archive of all managed pipeline YAML folders
// plus a manifest JSON of their registry records.
func (s *Server) handleBackupPipelines(w http.ResponseWriter, r *http.Request) {
	recs, err := s.store.ListPipelineRecords()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	stamp := time.Now().UTC().Format("20060102-150405")
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="deskci-pipelines-backup-%s.zip"`, stamp))
	w.Header().Set("Cache-Control", "no-store")

	zw := zip.NewWriter(w)
	defer zw.Close()

	manifest := pipelineBackupManifest{
		Version:   "1",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		Pipelines: recs,
	}
	if mb, mErr := json.MarshalIndent(manifest, "", "  "); mErr == nil {
		if hw, hErr := zw.Create("deskci-backup-manifest.json"); hErr == nil {
			_, _ = hw.Write(mb)
		}
	}

	for _, rec := range recs {
		dir := strings.TrimSpace(rec.PipelinesDir)
		if dir == "" {
			continue
		}
		info, statErr := os.Stat(dir)
		if statErr != nil || !info.IsDir() {
			continue
		}
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() {
				return nil
			}
			rel, relErr := filepath.Rel(dir, path)
			if relErr != nil || strings.HasPrefix(rel, "..") {
				return nil
			}
			entry := filepath.ToSlash(filepath.Join("pipelines", rec.ID, rel))
			f, openErr := os.Open(path)
			if openErr != nil {
				return nil
			}
			hw, hErr := zw.Create(entry)
			if hErr == nil {
				_, _ = io.Copy(hw, f)
			}
			f.Close()
			return nil
		})
	}
}

// handleRestorePipelines accepts a multipart ZIP upload produced by /api/pipelines/backup
// and restores pipeline YAML folders into PipelinesStorageRoot() without overwriting
// unrelated files.
func (s *Server) handleRestorePipelines(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "expected multipart form with 'file' ZIP upload")
		return
	}
	f, _, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing 'file' field in upload")
		return
	}
	defer f.Close()

	tmp, err := os.CreateTemp("", "deskci-restore-*.zip")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := io.Copy(tmp, f); err != nil {
		tmp.Close()
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	tmp.Close()

	zr, err := zip.OpenReader(tmpPath)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid ZIP archive")
		return
	}
	defer zr.Close()

	root := s.engine.PipelinesStorageRoot()
	_ = os.MkdirAll(root, 0o755)
	restoredFiles := 0
	var manifest pipelineBackupManifest

	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() {
			continue
		}
		name := filepath.ToSlash(filepath.Clean(zf.Name))
		if name == "deskci-backup-manifest.json" {
			rc, oErr := zf.Open()
			if oErr == nil {
				_ = json.NewDecoder(rc).Decode(&manifest)
				rc.Close()
			}
			continue
		}
		if !strings.HasPrefix(name, "pipelines/") || strings.Contains(name, "..") {
			continue
		}
		rel := strings.TrimPrefix(name, "pipelines/")
		target := filepath.Clean(filepath.Join(root, filepath.FromSlash(rel)))
		if !strings.HasPrefix(strings.ToLower(target), strings.ToLower(root)+string(os.PathSeparator)) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			continue
		}
		rc, oErr := zf.Open()
		if oErr != nil {
			continue
		}
		out, cErr := os.Create(target)
		if cErr != nil {
			rc.Close()
			continue
		}
		_, _ = io.Copy(out, rc)
		rc.Close()
		out.Close()
		restoredFiles++
	}

	restoredPipelines := 0
	for _, rec := range manifest.Pipelines {
		if rec.ID == "" {
			continue
		}
		targetDir := filepath.Join(root, rec.ID)
		rec.PipelinesDir = targetDir
		if rec.PipelineFile == "" {
			rec.PipelineFile = filepath.Join(targetDir, "deskci.yml")
		} else {
			rec.PipelineFile = filepath.Join(targetDir, filepath.Base(rec.PipelineFile))
		}
		if _, getErr := s.store.GetPipelineRecord(rec.ID); getErr == nil {
			if err := s.store.UpdatePipelineRecord(&rec); err == nil {
				restoredPipelines++
			}
		} else {
			if err := s.store.CreatePipelineRecord(&rec); err == nil {
				restoredPipelines++
			}
		}
	}

	_, _, _ = s.git.Commit("Restore pipelines backup", "")
	writeJSON(w, http.StatusOK, map[string]any{
		"restoredFiles":     restoredFiles,
		"restoredPipelines": restoredPipelines,
		"pipelinesRoot":     root,
	})
}

type analyzedFile struct {
	Path     string `json:"path"`
	Category string `json:"category"` // "active-yaml" | "referenced-asset" | "stray"
	Size     int64  `json:"size"`
	Note     string `json:"note,omitempty"`
}

type pipelineAnalysis struct {
	PipelineID   string         `json:"pipelineId"`
	Name         string         `json:"name"`
	PipelinesDir string         `json:"pipelinesDir"`
	ManagedByGit bool           `json:"managedByGit"`
	GitRoot      string         `json:"gitRoot"`
	Files        []analyzedFile `json:"files"`
	StrayCount   int            `json:"strayCount"`
}

var yamlRefRe = regexp.MustCompile(`(?m)(?:include:\s*-\s*|-\s+|template:\s*)["']?([A-Za-z0-9_.\-/\\]+\.(?:yml|yaml))["']?`)

// handleAnalyzePipelines performs a read-only audit of every registered pipeline folder
// and classifies files as active-yaml, referenced-asset, or stray without deleting anything.
func (s *Server) handleAnalyzePipelines(w http.ResponseWriter, r *http.Request) {
	recs, err := s.store.ListPipelineRecords()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	gitRoot := s.git.RootDir()
	results := make([]pipelineAnalysis, 0, len(recs))

	for _, rec := range recs {
		_, managed := s.git.RelScope(rec.PipelinesDir)
		pa := pipelineAnalysis{
			PipelineID:   rec.ID,
			Name:         rec.Name,
			PipelinesDir: rec.PipelinesDir,
			ManagedByGit: managed,
			GitRoot:      gitRoot,
			Files:        []analyzedFile{},
		}
		dir := strings.TrimSpace(rec.PipelinesDir)
		if dir == "" {
			results = append(results, pa)
			continue
		}
		rootFile := rec.PipelineFile
		if rootFile == "" {
			rootFile = filepath.Join(dir, "deskci.yml")
		}
		if !filepath.IsAbs(rootFile) {
			rootFile = filepath.Join(dir, rootFile)
		}

		// Recursively follow include: / template: YAML references starting at rootFile
		activeYAML := map[string]bool{}
		allContent := strings.Builder{}
		queue := []string{filepath.Clean(rootFile)}
		for len(queue) > 0 {
			curr := queue[0]
			queue = queue[1:]
			norm := strings.ToLower(filepath.Clean(curr))
			if activeYAML[norm] {
				continue
			}
			b, readErr := os.ReadFile(curr)
			if readErr != nil {
				continue
			}
			activeYAML[norm] = true
			text := string(b)
			allContent.WriteString("\n")
			allContent.WriteString(text)
			baseDir := filepath.Dir(curr)
			for _, m := range yamlRefRe.FindAllStringSubmatch(text, -1) {
				ref := filepath.Clean(filepath.Join(baseDir, filepath.FromSlash(m[1])))
				if !activeYAML[strings.ToLower(ref)] {
					queue = append(queue, ref)
				}
			}
		}
		blob := strings.ToLower(allContent.String())

		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() {
				return nil
			}
			rel, relErr := filepath.Rel(dir, path)
			if relErr != nil {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			if strings.HasPrefix(relSlash, ".git/") || relSlash == ".gitignore" {
				return nil
			}
			info, _ := d.Info()
			var sz int64
			if info != nil {
				sz = info.Size()
			}
			norm := strings.ToLower(filepath.Clean(path))
			base := strings.ToLower(filepath.Base(path))
			af := analyzedFile{Path: relSlash, Size: sz}
			switch {
			case activeYAML[norm]:
				af.Category = "active-yaml"
				af.Note = "Loaded by pipeline"
			case strings.Contains(blob, base) || strings.Contains(blob, strings.ToLower(relSlash)):
				af.Category = "referenced-asset"
				af.Note = "Referenced inside pipeline YAML"
			default:
				af.Category = "stray"
				af.Note = "Not referenced by deskci.yml"
				pa.StrayCount++
			}
			pa.Files = append(pa.Files, af)
			return nil
		})
		results = append(results, pa)
	}

	writeJSON(w, http.StatusOK, results)
}
