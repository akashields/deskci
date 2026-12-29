package server

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/akashields/deskci/internal/pipeline"
	"github.com/akashields/deskci/internal/store"
)

type EditorFileInfo struct {
	Path      string `json:"path"`      // Relative slash path inside workspace
	Kind      string `json:"kind"`      // root | include | template | yaml
	HasMatrix bool   `json:"hasMatrix"` // True if file contains a matrix: block
}

func (s *Server) registerEditorRoutes() {
	s.mux.HandleFunc("GET /api/schema", s.handleGetSchema)
	s.mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	s.mux.HandleFunc("PUT /api/settings", s.handleUpdateSettings)
	s.mux.HandleFunc("GET /api/editor/files", s.handleListEditorFiles)
	s.mux.HandleFunc("GET /api/editor/file", s.handleReadEditorFile)
	s.mux.HandleFunc("PUT /api/editor/file", s.handleWriteEditorFile)
	s.mux.HandleFunc("POST /api/editor/validate", s.handleValidateDraft)
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"pipelinesDir": s.engine.DefaultPipelinesDir(),
		"pipelineFile": s.engine.DefaultPipelineFile(),
		"workspaceDir": s.engine.DefaultWorkspaceDir(),
		"dataDir":      s.store.DataDir(),
	})
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PipelinesDir string `json:"pipelinesDir"`
		PipelineFile string `json:"pipelineFile"`
		WorkspaceDir string `json:"workspaceDir"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.PipelinesDir != "" {
		if err := os.MkdirAll(body.PipelinesDir, 0o755); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("cannot create pipelinesDir: %v", err))
			return
		}
	}
	if err := s.engine.UpdatePaths(body.PipelinesDir, body.PipelineFile, body.WorkspaceDir, true); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.handleGetSettings(w, r)
}

func (s *Server) handleGetSchema(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/schema+json")
	_, _ = w.Write(DeskCISchemaJSON)
}

func (s *Server) resolvePipelineFileFor(pipelineID, rel string) (string, error) {
	base, _, _, _, _, err := s.engine.ResolvePipelineContext(pipelineID)
	if err != nil {
		return "", err
	}
	if base == "" {
		return "", fmt.Errorf("no pipelines directory configured")
	}
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	cleanRel := filepath.Clean(filepath.FromSlash(strings.TrimSpace(rel)))
	if cleanRel == "" || cleanRel == "." || filepath.IsAbs(cleanRel) || strings.HasPrefix(cleanRel, "..") {
		return "", fmt.Errorf("invalid relative file path: %q", rel)
	}
	full := filepath.Join(baseAbs, cleanRel)
	// Confirm full path stays inside pipelinesDir root
	checkRel, err := filepath.Rel(baseAbs, full)
	if err != nil || strings.HasPrefix(checkRel, "..") {
		return "", fmt.Errorf("path escapes pipelines storage directory")
	}
	return full, nil
}

func (s *Server) resolvePipelineFile(rel string) (string, error) {
	return s.resolvePipelineFileFor("", rel)
}

func (s *Server) handleListEditorFiles(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.collectEditorFilesFor(r.URL.Query().Get("pipelineId")))
}

func (s *Server) collectEditorFiles() []EditorFileInfo {
	return s.collectEditorFilesFor("")
}

func (s *Server) collectEditorFilesFor(pipelineID string) []EditorFileInfo {
	base, rootFile, _, _, _, err := s.engine.ResolvePipelineContext(pipelineID)
	if err != nil || base == "" {
		return []EditorFileInfo{}
	}
	wsAbs, _ := filepath.Abs(base)
	rootFileAbs := ""
	if rootFile != "" {
		rootFileAbs, _ = filepath.Abs(rootFile)
	}

	var files []EditorFileInfo
	_ = filepath.WalkDir(wsAbs, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == ".deskci" || name == "node_modules" || name == "bin" || name == "obj" || name == "artifacts" || name == "dist" {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if ext != ".yml" && ext != ".yaml" {
			return nil
		}
		rel, err := filepath.Rel(wsAbs, path)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		kind := "yaml"
		if rootFileAbs != "" && strings.EqualFold(filepath.Clean(path), filepath.Clean(rootFileAbs)) {
			kind = "root"
		} else if strings.Contains(strings.ToLower(relSlash), "template") {
			kind = "template"
		} else if strings.Contains(strings.ToLower(relSlash), "pipeline") {
			kind = "include"
		}
		hasMatrix := false
		if raw, rerr := os.ReadFile(path); rerr == nil {
			hasMatrix = strings.Contains(string(raw), "matrix:")
		}
		files = append(files, EditorFileInfo{
			Path:      relSlash,
			Kind:      kind,
			HasMatrix: hasMatrix,
		})
		return nil
	})

	// Sort: root first, then includes, then templates, then alphabetical
	rank := map[string]int{"root": 0, "include": 1, "template": 2, "yaml": 3}
	sort.Slice(files, func(i, j int) bool {
		if rank[files[i].Kind] != rank[files[j].Kind] {
			return rank[files[i].Kind] < rank[files[j].Kind]
		}
		return files[i].Path < files[j].Path
	})
	if files == nil {
		files = []EditorFileInfo{}
	}
	return files
}

func (s *Server) handleReadEditorFile(w http.ResponseWriter, r *http.Request) {
	rel := r.URL.Query().Get("path")
	pID := r.URL.Query().Get("pipelineId")
	full, err := s.resolvePipelineFileFor(pID, rel)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	data, err := os.ReadFile(full)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":      filepath.ToSlash(rel),
		"content":   string(data),
		"hasMatrix": strings.Contains(string(data), "matrix:"),
	})
}

func (s *Server) handleWriteEditorFile(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PipelineID    string `json:"pipelineId"`
		Path          string `json:"path"`
		Content       string `json:"content"`
		CommitMessage string `json:"commitMessage"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	full, err := s.resolvePipelineFileFor(body.PipelineID, body.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ext := strings.ToLower(filepath.Ext(full))
	if ext != ".yml" && ext != ".yaml" {
		writeError(w, http.StatusBadRequest, "editor only writes .yml/.yaml files")
		return
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := os.WriteFile(full, []byte(body.Content), 0o644); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Commit to DeskCI's Git revision history if inside ~/.deskci
	pDir, _, _, _, rec, _ := s.engine.ResolvePipelineContext(body.PipelineID)
	msg := strings.TrimSpace(body.CommitMessage)
	if msg == "" {
		if rec != nil {
			msg = fmt.Sprintf("Update %s in %s", filepath.ToSlash(body.Path), rec.Name)
		} else {
			msg = fmt.Sprintf("Update %s", filepath.ToSlash(body.Path))
		}
	}
	sha, committed, _ := s.git.Commit(msg, pDir)

	writeJSON(w, http.StatusOK, map[string]any{
		"saved":     true,
		"committed": committed,
		"commitSha": sha,
		"path":      filepath.ToSlash(body.Path),
		"hasMatrix": strings.Contains(body.Content, "matrix:"),
	})
}

// handleValidateDraft validates the full pipeline with an unsaved in-memory override
// for the currently open editor file, returning preview stages & jobs for DagGraph.
func (s *Server) handleValidateDraft(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PipelineID string `json:"pipelineId"`
		Path       string `json:"path"`
		Content    string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, rootFile, _, _, _, err := s.engine.ResolvePipelineContext(body.PipelineID)
	if err != nil || rootFile == "" {
		writeJSON(w, http.StatusOK, map[string]any{"valid": false, "error": "no root deskci.yml configured"})
		return
	}

	overrides := map[string][]byte{}
	if body.Path != "" {
		if full, err := s.resolvePipelineFileFor(body.PipelineID, body.Path); err == nil {
			overrides[full] = []byte(body.Content)
		}
	}

	p, err := pipeline.LoadWithOverrides(rootFile, nil, overrides)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"valid": false,
			"error": err.Error(),
		})
		return
	}

	// Build preview JobRunRecords so the UI can render DagGraph directly!
	previewJobs := make([]store.JobRunRecord, 0, len(p.Order))
	for _, jid := range p.Order {
		spec := p.Jobs[jid]
		steps := make([]store.StepRunRecord, len(spec.Steps))
		for i, st := range spec.Steps {
			steps[i] = store.StepRunRecord{
				JobID:     jid,
				StepIndex: i,
				Name:      st.Name,
				Kind:      st.Kind(),
				Status:    "pending",
			}
		}
		previewJobs = append(previewJobs, store.JobRunRecord{
			JobID:       spec.ID,
			StageID:     spec.StageID,
			DisplayName: spec.DisplayName,
			Status:      "pending",
			Attempt:     1,
			DependsOn:   spec.DependsOn,
			Locks:       spec.Locks,
			Demands:     spec.Demands,
			Steps:       steps,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"valid":        true,
		"pipelineName": p.Name,
		"stages":       p.Stages,
		"jobs":         previewJobs,
		"locks":        p.Locks,
		"order":        p.Order,
	})
}
