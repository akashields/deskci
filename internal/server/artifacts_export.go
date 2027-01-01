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
	"strings"
)

type runArtifactFile struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	FullPath string `json:"-"`
}

func (s *Server) collectRunArtifacts(runID, filterName string) ([]runArtifactFile, error) {
	rec, err := s.store.GetRun(runID)
	if err != nil {
		return nil, err
	}
	items := []runArtifactFile{}
	seen := map[string]bool{}
	addFile := func(artName, rel, fullPath string, d fs.DirEntry) {
		rel = filepath.ToSlash(rel)
		if rel == "" || rel == "." {
			return
		}
		key := artName + "\x00" + rel
		if seen[key] {
			return
		}
		seen[key] = true
		info, _ := d.Info()
		var sz int64
		if info != nil {
			sz = info.Size()
		}
		items = append(items, runArtifactFile{Name: artName, Path: rel, Size: sz, FullPath: fullPath})
	}

	walkRoot := func(artName, dir string, filter func(rel string) bool) {
		if dir == "" {
			return
		}
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			if filter != nil && !filter(rel) {
				return nil
			}
			addFile(artName, rel, path, d)
			return nil
		})
	}

	if filterName != "" {
		walkRoot(filterName, s.artifactStoreDir(runID, filterName), nil)
		if filterName == "nupkg" && rec.ArtifactsDir != "" {
			walkRoot("nupkg", filepath.Join(rec.ArtifactsDir, "nupkg"), nil)
			walkRoot("nupkg", rec.ArtifactsDir, func(rel string) bool {
				return !strings.Contains(rel, "/") && strings.HasSuffix(strings.ToLower(rel), ".nupkg")
			})
		} else if filterName == "default" && rec.ArtifactsDir != "" {
			walkRoot("default", rec.ArtifactsDir, nil)
		}
	} else {
		storeRoot := filepath.Join(s.store.DataDir(), "artifacts", runID)
		if entries, err := os.ReadDir(storeRoot); err == nil {
			for _, ent := range entries {
				if !ent.IsDir() {
					continue
				}
				walkRoot(ent.Name(), filepath.Join(storeRoot, ent.Name()), nil)
			}
		}
		if rec.ArtifactsDir != "" {
			walkRoot("artifacts", rec.ArtifactsDir, nil)
		}
	}
	return items, nil
}

// handleDownloadArtifactsZip streams all artifacts in a run (or a single named artifact via ?name=...)
// as a ZIP file preserving folder structure.
func (s *Server) handleDownloadArtifactsZip(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("id")
	filterName := strings.TrimSpace(r.URL.Query().Get("name"))
	if strings.Contains(filterName, "..") || strings.ContainsAny(filterName, `/\`) {
		writeError(w, http.StatusBadRequest, "invalid artifact name")
		return
	}
	items, err := s.collectRunArtifacts(runID, filterName)
	if err != nil {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}

	zipName := fmt.Sprintf("deskci-%s-artifacts.zip", runID)
	if filterName != "" {
		zipName = fmt.Sprintf("deskci-%s-%s.zip", runID, filterName)
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, zipName))
	w.Header().Set("Cache-Control", "no-store")

	zw := zip.NewWriter(w)
	defer zw.Close()

	for _, it := range items {
		entryName := filepath.ToSlash(it.Path)
		if filterName == "" {
			entryName = filepath.ToSlash(filepath.Join(it.Name, it.Path))
		}
		if strings.HasPrefix(entryName, "..") || strings.Contains(entryName, "/../") {
			continue
		}
		f, err := os.Open(it.FullPath)
		if err != nil {
			continue
		}
		hw, err := zw.Create(entryName)
		if err != nil {
			f.Close()
			continue
		}
		_, _ = io.Copy(hw, f)
		f.Close()
	}
}

type stageArtifactsRequest struct {
	DestDir   string `json:"destDir"`
	Name      string `json:"name"`
	Overwrite *bool  `json:"overwrite"`
}

type stageArtifactsResponse struct {
	DestDir     string `json:"destDir"`
	CopiedFiles int    `json:"copiedFiles"`
	TotalBytes  int64  `json:"totalBytes"`
}

// handleStageArtifacts copies run artifacts directly into a local directory on the
// orchestrator machine so local developers can seed Visual Studio without a browser ZIP round-trip.
func (s *Server) handleStageArtifacts(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("id")
	var req stageArtifactsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	destDir := strings.TrimSpace(req.DestDir)
	if destDir == "" {
		writeError(w, http.StatusBadRequest, "destDir is required")
		return
	}
	filterName := strings.TrimSpace(req.Name)
	if strings.Contains(filterName, "..") || strings.ContainsAny(filterName, `/\`) {
		writeError(w, http.StatusBadRequest, "invalid artifact name")
		return
	}
	overwrite := true
	if req.Overwrite != nil {
		overwrite = *req.Overwrite
	}

	items, err := s.collectRunArtifacts(runID, filterName)
	if err != nil {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	cleanDest, err := filepath.Abs(destDir)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid destDir")
		return
	}
	if err := os.MkdirAll(cleanDest, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("create destDir: %v", err))
		return
	}

	var copied int
	var totalBytes int64
	for _, it := range items {
		rel := filepath.FromSlash(it.Path)
		if filterName == "" {
			rel = filepath.Join(it.Name, rel)
		}
		targetPath := filepath.Clean(filepath.Join(cleanDest, rel))
		if !strings.HasPrefix(strings.ToLower(targetPath), strings.ToLower(cleanDest)+string(os.PathSeparator)) {
			continue
		}
		if !overwrite {
			if _, statErr := os.Stat(targetPath); statErr == nil {
				continue
			}
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("create parent dir: %v", err))
			return
		}
		src, err := os.Open(it.FullPath)
		if err != nil {
			continue
		}
		dst, err := os.Create(targetPath)
		if err != nil {
			src.Close()
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("write %s: %v", targetPath, err))
			return
		}
		n, copyErr := io.Copy(dst, src)
		src.Close()
		dst.Close()
		if copyErr != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("copy %s: %v", targetPath, copyErr))
			return
		}
		copied++
		totalBytes += n
	}

	writeJSON(w, http.StatusOK, stageArtifactsResponse{
		DestDir:     cleanDest,
		CopiedFiles: copied,
		TotalBytes:  totalBytes,
	})
}
