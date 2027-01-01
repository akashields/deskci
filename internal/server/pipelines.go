package server

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/akashields/deskci/internal/pipeline"
	"github.com/akashields/deskci/internal/store"
	"github.com/google/uuid"
)

var slugSanitizeRe = regexp.MustCompile(`[^a-z0-9]+`)

func (s *Server) registerPipelineRegistryRoutes() {
	s.mux.HandleFunc("GET /api/pipelines", s.handleListPipelines)
	s.mux.HandleFunc("POST /api/pipelines", s.handleCreatePipeline)
	s.mux.HandleFunc("POST /api/pipelines/{id}/select", s.handleSelectPipeline)
	s.mux.HandleFunc("PUT /api/pipelines/{id}", s.handleUpdatePipeline)
	s.mux.HandleFunc("POST /api/pipelines/{id}/clone", s.handleClonePipeline)
	s.mux.HandleFunc("POST /api/pipelines/{id}/import", s.handleImportPipelineToManaged)
	s.mux.HandleFunc("DELETE /api/pipelines/{id}", s.handleDeletePipeline)
}

func (s *Server) handleListPipelines(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListPipelineRecords()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"activePipelineId": s.engine.ActivePipelineID(),
		"pipelinesRoot":    s.engine.PipelinesStorageRoot(),
		"pipelines":        list,
	})
}

func (s *Server) handleCreatePipeline(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name         string            `json:"name"`
		Description  string            `json:"description"`
		WorkspaceDir string            `json:"workspaceDir"`
		PipelinesDir string            `json:"pipelinesDir"` // optional; defaults to <pipelinesRoot>/<slug>
		PipelineFile string            `json:"pipelineFile"` // optional; defaults to deskci.yml
		Variables    map[string]string `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "pipeline name is required")
		return
	}
	slug := s.uniqueSlug(slugify(name), "")

	pDir := strings.TrimSpace(body.PipelinesDir)
	if pDir == "" {
		pDir = filepath.Join(s.engine.PipelinesStorageRoot(), slug)
	}
	pDir, _ = filepath.Abs(pDir)
	if err := os.MkdirAll(pDir, 0o755); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("create pipeline storage folder: %v", err))
		return
	}

	pFile := strings.TrimSpace(body.PipelineFile)
	if pFile == "" {
		pFile = "deskci.yml"
	}
	fullYml := pFile
	if !filepath.IsAbs(fullYml) {
		fullYml = filepath.Join(pDir, pFile)
	}
	// Scaffold a clean starter deskci.yml if the folder doesn't already have one
	if _, err := os.Stat(fullYml); os.IsNotExist(err) {
		starter := starterPipelineYAML(name)
		if err := os.WriteFile(fullYml, []byte(starter), 0o644); err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("scaffold deskci.yml: %v", err))
			return
		}
	}

	wsDir := strings.TrimSpace(body.WorkspaceDir)
	if wsDir == "" {
		writeError(w, http.StatusBadRequest, "workspaceDir (source code folder) is required for each pipeline")
		return
	}
	wsDir, _ = filepath.Abs(wsDir)

	rec := &store.PipelineRecord{
		ID:           uuid.NewString()[:8],
		Slug:         slug,
		Name:         name,
		Description:  strings.TrimSpace(body.Description),
		PipelinesDir: pDir,
		PipelineFile: pFile,
		WorkspaceDir: wsDir,
		Variables:    cleanVarsMap(body.Variables),
	}
	if err := s.store.CreatePipelineRecord(rec); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, _, _ = s.git.Commit(fmt.Sprintf("Create pipeline %q", rec.Name), rec.PipelinesDir)
	_, _ = s.engine.SelectPipeline(rec.ID)
	writeJSON(w, http.StatusCreated, rec)
}

func (s *Server) handleSelectPipeline(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rec, err := s.engine.SelectPipeline(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) handleUpdatePipeline(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rec, err := s.store.GetPipelineRecord(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "pipeline not found")
		return
	}
	var body struct {
		Name         *string           `json:"name"`
		Description  *string           `json:"description"`
		WorkspaceDir *string           `json:"workspaceDir"`
		PipelinesDir *string           `json:"pipelinesDir"`
		PipelineFile *string           `json:"pipelineFile"`
		Variables    map[string]string `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Name != nil && strings.TrimSpace(*body.Name) != "" {
		rec.Name = strings.TrimSpace(*body.Name)
		rec.Slug = s.uniqueSlug(slugify(rec.Name), rec.ID)
	}
	if body.Description != nil {
		rec.Description = strings.TrimSpace(*body.Description)
	}
	if body.WorkspaceDir != nil && strings.TrimSpace(*body.WorkspaceDir) != "" {
		abs, _ := filepath.Abs(strings.TrimSpace(*body.WorkspaceDir))
		rec.WorkspaceDir = abs
	}
	if body.PipelinesDir != nil && strings.TrimSpace(*body.PipelinesDir) != "" {
		abs, _ := filepath.Abs(strings.TrimSpace(*body.PipelinesDir))
		_ = os.MkdirAll(abs, 0o755)
		rec.PipelinesDir = abs
	}
	if body.PipelineFile != nil && strings.TrimSpace(*body.PipelineFile) != "" {
		rec.PipelineFile = strings.TrimSpace(*body.PipelineFile)
	}
	if body.Variables != nil {
		rec.Variables = cleanVarsMap(body.Variables)
	}
	if err := s.store.UpdatePipelineRecord(rec); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.engine.ActivePipelineID() == rec.ID {
		_, _ = s.engine.SelectPipeline(rec.ID)
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) handleClonePipeline(w http.ResponseWriter, r *http.Request) {
	srcID := r.PathValue("id")
	src, err := s.store.GetPipelineRecord(srcID)
	if err != nil {
		writeError(w, http.StatusNotFound, "source pipeline not found")
		return
	}
	var body struct {
		Name          string            `json:"name"`
		Description   string            `json:"description"`
		WorkspaceDir  string            `json:"workspaceDir"`
		CopyYamlFiles *bool             `json:"copyYamlFiles"` // default true
		Variables     map[string]string `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = src.Name + " (Clone)"
	}
	slug := s.uniqueSlug(slugify(name), "")

	copyFiles := true
	if body.CopyYamlFiles != nil {
		copyFiles = *body.CopyYamlFiles
	}

	destDir := src.PipelinesDir
	destFile := src.PipelineFile
	if copyFiles {
		destDir = filepath.Join(s.engine.PipelinesStorageRoot(), slug)
		if err := copyYAMLTree(src.PipelinesDir, destDir); err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("copy pipeline YAML files: %v", err))
			return
		}
		if filepath.IsAbs(destFile) {
			if rel, rerr := filepath.Rel(src.PipelinesDir, destFile); rerr == nil && !strings.HasPrefix(rel, "..") {
				destFile = rel
			} else {
				destFile = filepath.Base(destFile)
			}
		}
	}

	wsDir := strings.TrimSpace(body.WorkspaceDir)
	if wsDir == "" {
		wsDir = src.WorkspaceDir
	} else {
		wsDir, _ = filepath.Abs(wsDir)
	}

	// Inherit source variables and merge overrides
	mergedVars := make(map[string]string, len(src.Variables))
	for k, v := range src.Variables {
		mergedVars[k] = v
	}
	if body.Variables != nil {
		// If caller sent explicit full map from UI form, use cleanVarsMap(body.Variables)
		mergedVars = cleanVarsMap(body.Variables)
	}

	desc := strings.TrimSpace(body.Description)
	if desc == "" {
		desc = fmt.Sprintf("Cloned from %s", src.Name)
	}

	rec := &store.PipelineRecord{
		ID:           uuid.NewString()[:8],
		Slug:         slug,
		Name:         name,
		Description:  desc,
		PipelinesDir: destDir,
		PipelineFile: destFile,
		WorkspaceDir: wsDir,
		Variables:    mergedVars,
	}
	if err := s.store.CreatePipelineRecord(rec); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, _, _ = s.git.Commit(fmt.Sprintf("Clone pipeline %q from %q", rec.Name, src.Name), rec.PipelinesDir)
	_, _ = s.engine.SelectPipeline(rec.ID)
	writeJSON(w, http.StatusCreated, rec)
}

// handleImportPipelineToManaged copies an external pipeline's YAML tree into
// ~/.deskci/pipelines/<slug> so its edits are version-controlled by DeskCI Git.
func (s *Server) handleImportPipelineToManaged(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rec, err := s.store.GetPipelineRecord(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "pipeline not found")
		return
	}
	if _, inside := s.git.RelScope(rec.PipelinesDir); inside {
		_, _, _ = s.git.Commit(fmt.Sprintf("Snapshot pipeline %q", rec.Name), rec.PipelinesDir)
		writeJSON(w, http.StatusOK, rec)
		return
	}
	destDir := filepath.Join(s.engine.PipelinesStorageRoot(), rec.Slug)
	if err := copyYAMLTree(rec.PipelinesDir, destDir); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("import YAML files: %v", err))
		return
	}
	if filepath.IsAbs(rec.PipelineFile) {
		if rel, rerr := filepath.Rel(rec.PipelinesDir, rec.PipelineFile); rerr == nil && !strings.HasPrefix(rel, "..") {
			rec.PipelineFile = rel
		} else {
			rec.PipelineFile = filepath.Base(rec.PipelineFile)
		}
	}
	rec.PipelinesDir = destDir
	if err := s.store.UpdatePipelineRecord(rec); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, _, _ = s.git.Commit(fmt.Sprintf("Import pipeline %q into ~/.deskci Git storage", rec.Name), rec.PipelinesDir)
	if s.engine.ActivePipelineID() == rec.ID {
		_, _ = s.engine.SelectPipeline(rec.ID)
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) handleDeletePipeline(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rec, err := s.store.GetPipelineRecord(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "pipeline not found")
		return
	}
	deleteFiles := strings.EqualFold(r.URL.Query().Get("deleteFiles"), "true")
	deleteArtifacts := strings.EqualFold(r.URL.Query().Get("deleteArtifacts"), "true")
	if deleteArtifacts {
		if runs, rErr := s.store.ListRuns(500); rErr == nil {
			for _, run := range runs {
				if run.PipelineID != rec.ID && run.PipelineName != rec.Name {
					continue
				}
				_ = os.RemoveAll(filepath.Join(s.store.DataDir(), "artifacts", run.ID))
				_ = os.RemoveAll(filepath.Join(s.store.DataDir(), "logs", run.ID))
				_ = s.store.DeleteRun(run.ID)
			}
		}
	}
	if err := s.store.DeletePipelineRecord(rec.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if deleteFiles {
		rootAbs, _ := filepath.Abs(s.engine.PipelinesStorageRoot())
		dirAbs, _ := filepath.Abs(rec.PipelinesDir)
		if rel, err := filepath.Rel(rootAbs, dirAbs); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			_ = os.RemoveAll(dirAbs)
			_, _, _ = s.git.Commit(fmt.Sprintf("Remove pipeline %q", rec.Name), "")
		}
	}
	// If deleted pipeline was active, select another if available
	if list, err := s.store.ListPipelineRecords(); err == nil && len(list) > 0 {
		_, _ = s.engine.SelectPipeline(list[0].ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": rec.ID})
}

func (s *Server) uniqueSlug(base, excludeID string) string {
	if base == "" {
		base = "pipeline"
	}
	candidate := base
	for i := 2; i < 1000; i++ {
		existing, err := s.store.GetPipelineRecord(candidate)
		if err != nil || existing == nil || existing.ID == excludeID {
			return candidate
		}
		candidate = fmt.Sprintf("%s-%d", base, i)
	}
	return base + "-" + uuid.NewString()[:4]
}

func slugify(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = slugSanitizeRe.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

func cleanVarsMap(in map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		k = strings.TrimSpace(k)
		if k != "" {
			out[k] = v
		}
	}
	return out
}

func copyYAMLTree(srcDir, dstDir string) error {
	srcAbs, err := filepath.Abs(srcDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	return filepath.WalkDir(srcAbs, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			n := strings.ToLower(d.Name())
			if n == ".git" || n == ".deskci" || n == "node_modules" || n == "bin" || n == "obj" || n == "artifacts" || n == "dist" {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if ext != ".yml" && ext != ".yaml" {
			return nil
		}
		rel, err := filepath.Rel(srcAbs, path)
		if err != nil {
			return nil
		}
		target := filepath.Join(dstDir, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}

func starterPipelineYAML(name string) string {
	return fmt.Sprintf(`name: %s
buildNumberFormat: "$(Major).$(Minor).$(Date:yyyyMMdd)$(Rev:r)"
artifactsDir: artifacts/nupkg

parameters:
  - name: configuration
    displayName: Build Configuration
    type: string
    default: Debug
    values: [Debug, Release]

variables:
  Major: "1"
  Minor: "0"

locks:
  nuget-restore: 1

stages:
  - stage: Build
    displayName: Build
    jobs:
      - job: BuildSolution
        displayName: Build Solution
        steps:
          - name: Build
            pwsh: |
              Write-Host "Building $(Build.BuildNumber) in $(Build.SourcesDirectory)"
`, name)
}

// AutoRegisterStartupPipeline registers an explicit --file startup pipeline into SQLite
// if it isn't already registered, or selects the active pipeline from SQLite when starting bare.
func AutoRegisterStartupPipeline(st *store.Store, eng interface {
	SelectPipeline(string) (*store.PipelineRecord, error)
	ActivePipelineID() string
}, explicitFile, workspaceDir string) {
	list, _ := st.ListPipelineRecords()
	if explicitFile != "" {
		absFile, _ := filepath.Abs(explicitFile)
		if _, err := os.Stat(absFile); err == nil {
			for _, existing := range list {
				ef := existing.PipelineFile
				if !filepath.IsAbs(ef) {
					ef = filepath.Join(existing.PipelinesDir, ef)
				}
				if strings.EqualFold(filepath.Clean(ef), filepath.Clean(absFile)) {
					_, _ = eng.SelectPipeline(existing.ID)
					return
				}
			}
			// Derive friendly name from YAML if valid
			name := filepath.Base(filepath.Dir(absFile))
			if p, err := pipeline.Load(absFile, nil); err == nil && p.Name != "" {
				name = p.Name
			}
			pDir := filepath.Dir(absFile)
			ws := workspaceDir
			if ws == "" {
				ws = pDir
			}
			slug := slugify(name)
			if slug == "" {
				slug = "default"
			}
			if _, err := st.GetPipelineRecord(slug); err == nil {
				slug = slug + "-" + uuid.NewString()[:4]
			}
			rec := &store.PipelineRecord{
				ID:           uuid.NewString()[:8],
				Slug:         slug,
				Name:         name,
				Description:  "Imported on startup",
				PipelinesDir: pDir,
				PipelineFile: filepath.Base(absFile),
				WorkspaceDir: ws,
				Variables:    map[string]string{},
			}
			if st.CreatePipelineRecord(rec) == nil {
				_, _ = eng.SelectPipeline(rec.ID)
				return
			}
		}
	}
	if activeID := eng.ActivePipelineID(); activeID != "" {
		_, _ = eng.SelectPipeline(activeID)
	}
}
