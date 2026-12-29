package server

import (
	_ "embed"
	"net/http"
)

//go:embed docs_yaml_ref.md
var DeskCIDocsMarkdown []byte

func (s *Server) registerDocsRoutes() {
	serveDocs := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		_, _ = w.Write(DeskCIDocsMarkdown)
	}
	s.mux.HandleFunc("GET /api/docs/markdown", serveDocs)
	s.mux.HandleFunc("GET /llms.txt", serveDocs)
}
