package server

import (
	"encoding/json"
	"net/http"
	"strconv"
)

func (s *Server) registerHistoryRoutes() {
	s.mux.HandleFunc("GET /api/history", s.handleListHistory)
	s.mux.HandleFunc("GET /api/history/{sha}", s.handleGetCommitDetail)
	s.mux.HandleFunc("POST /api/history/restore", s.handleRestoreCommit)
	s.mux.HandleFunc("POST /api/history/revert", s.handleRevertCommit)
}

func (s *Server) handleListHistory(w http.ResponseWriter, r *http.Request) {
	pID := r.URL.Query().Get("pipelineId")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 60
	}

	exe, ver, ok := s.git.ResolveGit()
	targetDir := ""
	managedByGit := true

	if pID != "" {
		if rec, err := s.store.GetPipelineRecord(pID); err == nil {
			targetDir = rec.PipelinesDir
			_, managedByGit = s.git.RelScope(rec.PipelinesDir)
		}
	}

	commits, err := s.git.ListCommits(targetDir, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Build slug -> pipeline display name lookup so UI can show friendly badges
	slugNames := map[string]string{}
	if recs, err := s.store.ListPipelineRecords(); err == nil {
		for _, rec := range recs {
			slugNames[rec.Slug] = rec.Name
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"available":    ok,
		"gitExe":       exe,
		"gitVersion":   ver,
		"repoDir":      s.git.RootDir(),
		"managedByGit": managedByGit,
		"slugNames":    slugNames,
		"commits":      commits,
	})
}

func (s *Server) handleGetCommitDetail(w http.ResponseWriter, r *http.Request) {
	sha := r.PathValue("sha")
	pID := r.URL.Query().Get("pipelineId")
	targetDir := ""
	if pID != "" {
		if rec, err := s.store.GetPipelineRecord(pID); err == nil {
			targetDir = rec.PipelinesDir
		}
	}
	detail, err := s.git.GetCommitDetail(sha, targetDir)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleRestoreCommit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SHA        string `json:"sha"`
		PipelineID string `json:"pipelineId"`
		Message    string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.SHA == "" {
		writeError(w, http.StatusBadRequest, "commit sha is required")
		return
	}
	targetDir := ""
	if body.PipelineID != "" {
		rec, err := s.store.GetPipelineRecord(body.PipelineID)
		if err != nil {
			writeError(w, http.StatusNotFound, "pipeline not found")
			return
		}
		targetDir = rec.PipelinesDir
	}
	newSHA, err := s.git.RestoreToCommit(body.SHA, targetDir, body.Message)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"restored":  true,
		"commitSha": newSHA,
	})
}

func (s *Server) handleRevertCommit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SHA     string `json:"sha"`
		Message string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.SHA == "" {
		writeError(w, http.StatusBadRequest, "commit sha is required")
		return
	}
	newSHA, err := s.git.RevertCommit(body.SHA, body.Message)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"reverted":  true,
		"commitSha": newSHA,
	})
}
