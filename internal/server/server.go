package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/akashields/deskci/internal/gitrepo"
	"github.com/akashields/deskci/internal/pipeline"
	"github.com/akashields/deskci/internal/protocol"
	"github.com/akashields/deskci/internal/scheduler"
	"github.com/akashields/deskci/internal/store"
	"github.com/gorilla/websocket"
)

var wsUpgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
}

type Server struct {
	store  *store.Store
	engine *scheduler.Engine
	git    *gitrepo.Manager
	nuget  *nugetFeedManager
	npm    *npmProxyManager
	mux    *http.ServeMux
}

// computeGitRoot picks the single active Git repository root:
// - When pipelinesRoot is inside dataDir (default ~/.deskci/pipelines), use dataDir (~/.deskci).
// - When pipelinesRoot is a custom folder outside dataDir, use pipelinesRoot directly
//   so the default ~/.deskci/.git folder is not used at all.
func computeGitRoot(dataDir, pipelinesRoot string) string {
	if strings.TrimSpace(pipelinesRoot) == "" {
		return dataDir
	}
	dAbs, err1 := filepath.Abs(dataDir)
	pAbs, err2 := filepath.Abs(pipelinesRoot)
	if err1 != nil || err2 != nil {
		return dataDir
	}
	rel, err := filepath.Rel(dAbs, pAbs)
	if err == nil && !strings.HasPrefix(rel, "..") {
		return dAbs
	}
	return pAbs
}

func New(st *store.Store, eng *scheduler.Engine) *Server {
	gitRoot := computeGitRoot(st.DataDir(), eng.PipelinesStorageRoot())
	gitMgr := gitrepo.NewManager(gitRoot, func() string {
		if v, _ := st.GetSetting("git_exe"); v != "" {
			return v
		}
		return os.Getenv("DESKCI_GIT_EXE")
	})
	gitMgr.EnsureBaseline()

	s := &Server{
		store:  st,
		engine: eng,
		git:    gitMgr,
		nuget:  newNugetFeedManager(),
		npm:    newNpmProxyManager(),
		mux:    http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) Handler() http.Handler {
	return corsMiddleware(s.mux)
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/pipeline", s.handleGetPipeline)
	s.mux.HandleFunc("POST /api/pipeline/validate", s.handleValidatePipeline)

	s.mux.HandleFunc("GET /api/runs", s.handleListRuns)
	s.mux.HandleFunc("POST /api/runs", s.handleStartRun)
	s.mux.HandleFunc("GET /api/runs/{id}", s.handleGetRun)
	s.mux.HandleFunc("DELETE /api/runs/{id}", s.handleDeleteRun)
	s.mux.HandleFunc("POST /api/runs/{id}/cancel", s.handleCancelRun)
	s.mux.HandleFunc("POST /api/runs/{id}/retry", s.handleRetryRun)
	s.mux.HandleFunc("POST /api/runs/{id}/jobs/{jobId}/retry", s.handleRetryJob)
	s.mux.HandleFunc("GET /api/runs/{id}/jobs/{jobId}/sources.zip", s.handleGetJobSourcesZip)
	s.mux.HandleFunc("GET /api/runs/{id}/jobs/{jobId}/logs", s.handleGetJobLogs)

	s.mux.HandleFunc("GET /api/runs/{id}/artifacts", s.handleListArtifacts)
	s.mux.HandleFunc("GET /api/runs/{id}/artifacts/download", s.handleDownloadArtifactsZip)
	s.mux.HandleFunc("POST /api/runs/{id}/artifacts/stage", s.handleStageArtifacts)
	s.mux.HandleFunc("PUT /api/runs/{id}/artifacts/{name}/{filepath...}", s.handlePutArtifact)
	s.mux.HandleFunc("GET /api/runs/{id}/artifacts/{name}/{filepath...}", s.handleGetArtifact)

	// Run-scoped NuGet V3 flat-container feed
	s.mux.HandleFunc("GET /api/runs/{id}/nuget/v3/index.json", s.handleNugetIndex)
	s.mux.HandleFunc("GET /api/runs/{id}/nuget/v3/flatcontainer/{pkgid}/index.json", s.handleNugetFlatVersions)
	s.mux.HandleFunc("GET /api/runs/{id}/nuget/v3/flatcontainer/{pkgid}/{version}/{file}", s.handleNugetFlatPackage)
	s.mux.HandleFunc("GET /api/runs/{id}/nuget/stats", s.handleNugetStats)
	s.mux.HandleFunc("GET /api/runs/{id}/nuget/inspect", s.handleNugetInspect)

	// Persistent read-only static NuGet V3 feeds (e.g. checked-in BinaryPackages/nupkg folders)
	s.mux.HandleFunc("GET /api/nuget/feeds", s.handleListStaticNugetFeeds)
	s.mux.HandleFunc("GET /api/nuget/feeds/{name}/v3/index.json", s.handleStaticNugetIndex)
	s.mux.HandleFunc("GET /api/nuget/feeds/{name}/v3/flatcontainer/{pkgid}/index.json", s.handleStaticNugetFlatVersions)
	s.mux.HandleFunc("GET /api/nuget/feeds/{name}/v3/flatcontainer/{pkgid}/{version}/{file}", s.handleStaticNugetFlatPackage)

	// Run-scoped Azure Artifacts npm proxy (credentials stay strictly server-side)
	s.mux.HandleFunc("GET /api/runs/{id}/npm/{rest...}", s.handleNpmProxy)
	s.mux.HandleFunc("POST /api/npm/test", s.handleNpmProxyTest)
	s.mux.HandleFunc("GET /api/pipelines/backup", s.handleBackupPipelines)
	s.mux.HandleFunc("POST /api/pipelines/restore", s.handleRestorePipelines)
	s.mux.HandleFunc("GET /api/pipelines/analyze", s.handleAnalyzePipelines)
	s.mux.HandleFunc("POST /api/system/init-ai", s.handleInitAIWorkspace)

	s.mux.HandleFunc("GET /api/agents", s.handleListAgents)
	s.mux.HandleFunc("DELETE /api/agents/{id}", s.handleDeleteAgent)
	s.mux.HandleFunc("POST /api/agents/clear-offline", s.handleClearOfflineAgents)
	s.mux.HandleFunc("POST /api/agents/{id}/drain", s.handleDrainAgent)
	s.mux.HandleFunc("GET /api/pool/workers", s.handleListPoolWorkers)
	s.mux.HandleFunc("POST /api/pool/workers/{id}/pause", s.handlePausePoolWorker)
	s.mux.HandleFunc("GET /api/locks", s.handleListLocks)

	s.mux.HandleFunc("GET /api/events", s.handleSSE)
	s.mux.HandleFunc("GET /api/agent/ws", s.handleAgentWS)

	s.registerEditorRoutes()
	s.registerDocsRoutes()
	s.registerMCPRoutes()
	s.registerSettingsRoutes()
	s.registerPipelineRegistryRoutes()
	registerInitConfigRoutes(s.mux, s.store.DataDir())
	s.registerHistoryRoutes()
	s.registerPickerRoutes()

	// Serve embedded React SPA on all non-/api paths
	uiFS, err := embeddedUI()
	if err == nil {
		fileServer := http.FileServer(http.FS(uiFS))
		s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				http.NotFound(w, r)
				return
			}
			clean := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(r.URL.Path)), "/")
			if clean == "" || clean == "." {
				clean = "index.html"
			}
			if _, err := fs.Stat(uiFS, clean); err != nil {
				// SPA fallback to index.html
				data, rerr := fs.ReadFile(uiFS, "index.html")
				if rerr != nil {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write(data)
				return
			}
			fileServer.ServeHTTP(w, r)
		})
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":       "ok",
		"pipelinesDir": s.engine.DefaultPipelinesDir(),
		"pipelineFile": s.engine.DefaultPipelineFile(),
		"workspaceDir": s.engine.DefaultWorkspaceDir(),
		"dataDir":      s.store.DataDir(),
		"time":         time.Now().UTC(),
	})
}

func (s *Server) handleGetPipeline(w http.ResponseWriter, r *http.Request) {
	pID := r.URL.Query().Get("pipelineId")
	file := r.URL.Query().Get("file")
	var regRec *store.PipelineRecord
	wsDir := s.engine.DefaultWorkspaceDir()
	if file == "" {
		_, ctxFile, ctxWS, _, rec, err := s.engine.ResolvePipelineContext(pID)
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		file = ctxFile
		wsDir = ctxWS
		regRec = rec
	}
	if file == "" {
		writeJSON(w, http.StatusOK, map[string]any{"loaded": false})
		return
	}
	p, err := pipeline.Load(file, nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if regRec != nil {
		p.Name = regRec.Name
		for k, v := range regRec.Variables {
			if p.Variables == nil {
				p.Variables = map[string]string{}
			}
			p.Variables[k] = v
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"loaded":         true,
		"pipeline":       p,
		"pipelineRecord": regRec,
		"workspaceDir":   wsDir,
	})
}

func (s *Server) handleValidatePipeline(w http.ResponseWriter, r *http.Request) {
	var body struct {
		File   string         `json:"file"`
		Params map[string]any `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.File == "" {
		body.File = s.engine.DefaultPipelineFile()
	}
	p, err := pipeline.Load(body.File, body.Params)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"valid": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"valid": true, "pipeline": p})
}

func (s *Server) handleListRuns(w http.ResponseWriter, r *http.Request) {
	pID := r.URL.Query().Get("pipelineId")
	runs, err := s.store.ListRunsByPipeline(pID, 100)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if runs == nil {
		runs = []store.RunRecord{}
	}
	writeJSON(w, http.StatusOK, runs)
}

func (s *Server) handleStartRun(w http.ResponseWriter, r *http.Request) {
	var req scheduler.StartRunRequest
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	run, err := s.engine.StartRun(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, run)
}

func (s *Server) handleGetRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rec, err := s.store.GetRun(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	jobs, err := s.store.GetJobRuns(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var dag pipeline.Pipeline
	_ = json.Unmarshal([]byte(rec.DagJSON), &dag)

	writeJSON(w, http.StatusOK, map[string]any{
		"run":    rec,
		"stages": dag.Stages,
		"locks":  dag.Locks,
		"jobs":   jobs,
	})
}

func (s *Server) handleCancelRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.engine.CancelRun(id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "cancelling"})
}

func (s *Server) handleDeleteRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.engine.DeleteRun(id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.nuget.remove(id)
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleRetryRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	run, err := s.engine.RetryFailed(id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (s *Server) handleRetryJob(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("id")
	jobID := r.PathValue("jobId")
	var body struct {
		FromStep int `json:"fromStep"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	run, err := s.engine.RetryJob(runID, jobID, body.FromStep)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, run)
}

var skipSyncDirs = map[string]bool{
	"bin": true, "obj": true, ".git": true, ".deskci": true,
	"node_modules": true, "artifacts": true, "packages": true,
}

func (s *Server) handleGetJobSourcesZip(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("id")
	jobID := r.PathValue("jobId")
	rec, err := s.store.GetRun(runID)
	if err != nil {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	var dag pipeline.Pipeline
	if err := json.Unmarshal([]byte(rec.DagJSON), &dag); err != nil {
		writeError(w, http.StatusInternalServerError, "invalid run DAG")
		return
	}
	jobSpec, ok := dag.Jobs[jobID]
	if !ok {
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	wsDir := rec.WorkspaceDir
	if wsDir == "" {
		writeError(w, http.StatusBadRequest, "run has no workspaceDir")
		return
	}

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-sources.zip"`, jobID))

	zw := zip.NewWriter(w)
	defer zw.Close()

	seen := map[string]bool{}
	addFile := func(fullPath string) {
		rel, err := filepath.Rel(wsDir, fullPath)
		if err != nil || strings.HasPrefix(rel, "..") {
			return
		}
		slashRel := filepath.ToSlash(rel)
		if seen[slashRel] {
			return
		}
		seen[slashRel] = true
		f, err := os.Open(fullPath)
		if err != nil {
			return
		}
		defer f.Close()
		entry, err := zw.Create(slashRel)
		if err != nil {
			return
		}
		_, _ = io.Copy(entry, f)
	}

	walkRoot := func(root string) {
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if skipSyncDirs[strings.ToLower(d.Name())] {
					return filepath.SkipDir
				}
				return nil
			}
			addFile(p)
			return nil
		})
	}

	if len(jobSpec.SyncPaths) == 0 {
		walkRoot(wsDir)
		return
	}
	for _, pat := range jobSpec.SyncPaths {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		// Strip trailing /** so WalkDir handles arbitrary nesting cleanly
		cleanPat := strings.TrimSuffix(filepath.ToSlash(pat), "/**")
		full := cleanPat
		if !filepath.IsAbs(full) {
			full = filepath.Join(wsDir, filepath.FromSlash(cleanPat))
		}
		if info, err := os.Stat(full); err == nil {
			if info.IsDir() {
				walkRoot(full)
			} else {
				addFile(full)
			}
			continue
		}
		if matches, err := filepath.Glob(full); err == nil {
			for _, m := range matches {
				if info, err := os.Stat(m); err == nil {
					if info.IsDir() {
						walkRoot(m)
					} else {
						addFile(m)
					}
				}
			}
		}
	}
}

func (s *Server) handleGetJobLogs(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("id")
	jobID := r.PathValue("jobId")
	entries, err := s.store.ReadLogs(runID, jobID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, entries)
}

func (s *Server) artifactStoreDir(runID, name string) string {
	return filepath.Join(s.store.DataDir(), "artifacts", runID, name)
}

func (s *Server) artifactCandidatePaths(runID, name, relPath string) ([]string, error) {
	rec, err := s.store.GetRun(runID)
	if err != nil {
		return nil, err
	}
	var cands []string
	// 1. Canonical per-run artifact store (never loses earlier packages when later jobs publish the feed)
	if name != "" {
		cands = append(cands, filepath.Join(s.artifactStoreDir(runID, name), relPath))
	}
	// 2. Fallback to the run's local ArtifactsDir for files written directly by build tools
	if rec.ArtifactsDir != "" {
		if name == "nupkg" {
			cands = append(cands,
				filepath.Join(rec.ArtifactsDir, "nupkg", relPath),
				filepath.Join(rec.ArtifactsDir, relPath),
			)
		} else if name == "" || name == "default" {
			cands = append(cands, filepath.Join(rec.ArtifactsDir, relPath))
		}
	}
	return cands, nil
}

func (s *Server) handleListArtifacts(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("id")
	filterName := strings.TrimSpace(r.URL.Query().Get("name"))
	rec, err := s.store.GetRun(runID)
	if err != nil {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	type item struct {
		Name string `json:"name"`
		Path string `json:"path"`
		Size int64  `json:"size"`
	}
	items := []item{}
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
		items = append(items, item{Name: artName, Path: rel, Size: sz})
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
		// 1. Always list the canonical per-run store for this exact artifact name first
		walkRoot(filterName, s.artifactStoreDir(runID, filterName), nil)
		// 2. Include local feed fallbacks for nupkg / default
		if filterName == "nupkg" && rec.ArtifactsDir != "" {
			walkRoot("nupkg", filepath.Join(rec.ArtifactsDir, "nupkg"), nil)
			walkRoot("nupkg", rec.ArtifactsDir, func(rel string) bool {
				return !strings.Contains(rel, "/") && strings.HasSuffix(strings.ToLower(rel), ".nupkg")
			})
		} else if filterName == "default" && rec.ArtifactsDir != "" {
			walkRoot("default", rec.ArtifactsDir, nil)
		}
	} else {
		// Unfiltered list: list every named folder inside dataDir/artifacts/<runID>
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

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handlePutArtifact(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("id")
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		name = "default"
	}
	relPath := filepath.Clean(r.PathValue("filepath"))
	if strings.HasPrefix(relPath, "..") || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		writeError(w, http.StatusBadRequest, "invalid artifact path")
		return
	}
	rec, err := s.store.GetRun(runID)
	if err != nil {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	// Run-scoped NuGet feed is read-only once the run reaches a terminal state.
	isNupkg := name == "nupkg" && strings.HasSuffix(strings.ToLower(relPath), ".nupkg")
	if isNupkg && (rec.Status == "succeeded" || rec.Status == "failed" || rec.Status == "cancelled") {
		writeError(w, http.StatusConflict, "run NuGet feed is read-only after run completion")
		return
	}
	// Always store into the canonical per-run artifact store so earlier packages
	// (e.g. StyleSheets) remain intact even when later steps publish the whole local feed.
	fullPath := filepath.Join(s.artifactStoreDir(runID, name), relPath)
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// For .nupkg uploads, stage to a temp file first so we can verify SHA-256 immutability
	// before replacing any existing file on disk.
	writePath := fullPath
	if isNupkg {
		writePath = fullPath + ".tmp"
	}
	f, err := os.Create(writePath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	n, copyErr := io.Copy(f, r.Body)
	closeErr := f.Close()
	if copyErr != nil {
		if isNupkg {
			_ = os.Remove(writePath)
		}
		writeError(w, http.StatusInternalServerError, copyErr.Error())
		return
	}
	if closeErr != nil {
		if isNupkg {
			_ = os.Remove(writePath)
		}
		writeError(w, http.StatusInternalServerError, closeErr.Error())
		return
	}
	if isNupkg {
		feed, fErr := s.ensureNugetFeedLoaded(runID)
		if fErr == nil {
			entry, _, idxErr := feed.indexFile(writePath, "")
			if idxErr != nil && strings.Contains(idxErr.Error(), "different digest") {
				_ = os.Remove(writePath)
				writeError(w, http.StatusConflict, idxErr.Error())
				return
			}
			_ = os.Rename(writePath, fullPath)
			if idxErr == nil {
				feed.mu.Lock()
				idKey := strings.ToLower(entry.ID)
				verKey := strings.ToLower(entry.Version)
				if cur, ok := feed.packages[idKey][verKey]; ok {
					cur.FilePath = fullPath
					feed.packages[idKey][verKey] = cur
				}
				feed.mu.Unlock()
			}
		} else {
			_ = os.Rename(writePath, fullPath)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "path": filepath.ToSlash(relPath), "bytes": n})
}

func (s *Server) handleGetArtifact(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("id")
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		name = "default"
	}
	relPath := filepath.Clean(r.PathValue("filepath"))
	if strings.HasPrefix(relPath, "..") || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		writeError(w, http.StatusBadRequest, "invalid artifact path")
		return
	}
	cands, err := s.artifactCandidatePaths(runID, name, relPath)
	if err != nil {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	for _, p := range cands {
		if info, statErr := os.Stat(p); statErr == nil && !info.IsDir() {
			w.Header().Set("Cache-Control", "no-store")
			http.ServeFile(w, r, p)
			return
		}
	}
	writeError(w, http.StatusNotFound, "artifact not found")
}

func (s *Server) handleListAgents(w http.ResponseWriter, r *http.Request) {
	agents, err := s.store.ListAgents()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if agents == nil {
		agents = []store.AgentRecord{}
	}
	writeJSON(w, http.StatusOK, agents)
}

func (s *Server) handleDeleteAgent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteAgent(id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleClearOfflineAgents(w http.ResponseWriter, r *http.Request) {
	n, err := s.store.DeleteOfflineAgents()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"deleted": n})
}

func (s *Server) handleDrainAgent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Drained bool `json:"drained"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ag, err := s.engine.SetAgentDrained(id, body.Drained)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ag)
}

func (s *Server) handleListPoolWorkers(w http.ResponseWriter, r *http.Request) {
	bURL, bTok := s.engine.BrokerConfig()
	if bURL == "" {
		if v, _ := s.store.GetSetting("broker_url"); strings.TrimSpace(v) != "" {
			bURL = strings.TrimRight(strings.TrimSpace(v), "/")
		}
		if t, _ := s.store.GetSetting("broker_token"); strings.TrimSpace(t) != "" {
			bTok = strings.TrimSpace(t)
		}
	}
	if bURL == "" {
		writeJSON(w, http.StatusOK, map[string]any{"configured": false, "workers": []any{}})
		return
	}
	req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, bURL+"/api/broker/workers", nil)
	if bTok != "" {
		req.Header.Set("Authorization", "Bearer "+bTok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"configured": true, "brokerUrl": bURL, "error": err.Error(), "workers": []any{}})
		return
	}
	defer resp.Body.Close()
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if body == nil {
		body = map[string]any{}
	}
	body["configured"] = true
	body["brokerUrl"] = bURL
	writeJSON(w, http.StatusOK, body)
}

func (s *Server) handlePausePoolWorker(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	bURL, bTok := s.engine.BrokerConfig()
	if bURL == "" {
		if v, _ := s.store.GetSetting("broker_url"); strings.TrimSpace(v) != "" {
			bURL = strings.TrimRight(strings.TrimSpace(v), "/")
		}
		if t, _ := s.store.GetSetting("broker_token"); strings.TrimSpace(t) != "" {
			bTok = strings.TrimSpace(t)
		}
	}
	if bURL == "" {
		writeError(w, http.StatusBadRequest, "broker URL not configured")
		return
	}
	raw, _ := io.ReadAll(r.Body)
	req, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, bURL+"/api/broker/workers/"+id+"/pause", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if bTok != "" {
		req.Header.Set("Authorization", "Bearer "+bTok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (s *Server) handleListLocks(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.engine.LockSnapshots())
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	runFilter := r.URL.Query().Get("runId")
	ch := s.engine.Subscribe(runFilter)
	defer s.engine.Unsubscribe(ch)

	// Send initial comment to flush headers immediately
	_, _ = fmt.Fprintf(w, ": connected\n\n")
	flusher.Flush()

	keepAlive := time.NewTicker(15 * time.Second)
	defer keepAlive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepAlive.C:
			_, _ = fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		case evt, ok := <-ch:
			if !ok {
				return
			}
			b, err := json.Marshal(evt)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", evt.Type, b)
			flusher.Flush()
		}
	}
}

type wsSender struct {
	mu   sync.Mutex
	conn *websocket.Conn
}

func (w *wsSender) Send(env protocol.Envelope) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	return w.conn.WriteJSON(env)
}

func (w *wsSender) Close() error {
	return w.conn.Close()
}

func (s *Server) handleAgentWS(w http.ResponseWriter, r *http.Request) {
	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	sender := &wsSender{conn: conn}
	var agentID string
	defer func() {
		if agentID != "" {
			s.engine.UnregisterAgent(agentID)
		}
	}()

	for {
		var env protocol.Envelope
		if err := conn.ReadJSON(&env); err != nil {
			if agentID != "" {
				log.Printf("[server] agent ws closed agentId=%s err=%v", agentID, err)
			}
			return
		}
		switch env.Type {
		case protocol.MsgRegister:
			var p protocol.RegisterPayload
			if err := json.Unmarshal(env.Payload, &p); err != nil {
				log.Printf("[server] WARN bad register payload: %v", err)
			} else {
				rec := s.engine.RegisterAgent(sender, p)
				agentID = rec.ID
				if ack, err := protocol.MakeEnvelope(protocol.MsgRegistered, protocol.RegisteredPayload{
					ServerID: "deskci-server",
					Accepted: true,
				}); err == nil {
					_ = sender.Send(ack)
				}
			}
		case protocol.MsgHeartbeat:
			var p protocol.HeartbeatPayload
			if err := json.Unmarshal(env.Payload, &p); err == nil {
				s.engine.HandleHeartbeat(p)
			}
		case protocol.MsgLeaseAck:
			var p protocol.LeaseAckPayload
			if err := json.Unmarshal(env.Payload, &p); err == nil {
				s.engine.HandleLeaseAck(p)
			}
		case protocol.MsgStepUpdate:
			var p protocol.StepUpdatePayload
			if err := json.Unmarshal(env.Payload, &p); err != nil {
				log.Printf("[server] WARN bad step_update payload agentId=%s err=%v", agentID, err)
			} else {
				s.engine.HandleStepUpdate(p)
			}
		case protocol.MsgLogBatch:
			var p protocol.LogBatchPayload
			if err := json.Unmarshal(env.Payload, &p); err == nil {
				s.engine.HandleLogBatch(p)
			}
		case protocol.MsgIssue:
			var p protocol.IssuePayload
			if err := json.Unmarshal(env.Payload, &p); err == nil {
				s.engine.HandleIssue(p)
			}
		case protocol.MsgSetVar:
			var p protocol.SetVarPayload
			if err := json.Unmarshal(env.Payload, &p); err == nil {
				s.engine.HandleSetVar(p)
			}
		case protocol.MsgJobComplete:
			var p protocol.JobCompletePayload
			if err := json.Unmarshal(env.Payload, &p); err != nil {
				log.Printf("[server] WARN bad job_complete payload agentId=%s err=%v", agentID, err)
			} else {
				s.engine.HandleJobComplete(p)
			}
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Accept, Mcp-Session-Id, MCP-Protocol-Version")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
