package server

import (
	"encoding/json"
	"net/http"
)

func (s *Server) registerPickerRoutes() {
	s.mux.HandleFunc("POST /api/system/pick-folder", s.handlePickFolder)
	s.mux.HandleFunc("POST /api/system/pick-file", s.handlePickFile)
}

func (s *Server) handlePickFolder(w http.ResponseWriter, r *http.Request) {
	var body struct {
		InitialDir string `json:"initialDir"`
		Title      string `json:"title"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	p, cancelled, err := pickFolderNative(body.InitialDir, body.Title)
	if err != nil {
		writeError(w, http.StatusNotImplemented, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":      p,
		"cancelled": cancelled,
	})
}

func (s *Server) handlePickFile(w http.ResponseWriter, r *http.Request) {
	var body struct {
		InitialDir string `json:"initialDir"`
		Title      string `json:"title"`
		Filter     string `json:"filter"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	p, cancelled, err := pickFileNative(body.InitialDir, body.Title, body.Filter)
	if err != nil {
		writeError(w, http.StatusNotImplemented, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":      p,
		"cancelled": cancelled,
	})
}
