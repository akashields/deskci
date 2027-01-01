package server

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// nugetPackageEntry represents an immutable .nupkg registered in a run-scoped feed.
type nugetPackageEntry struct {
	ID        string    `json:"id"`
	Version   string    `json:"version"`
	FilePath  string    `json:"filePath"`
	FileName  string    `json:"fileName"`
	SHA256    string    `json:"sha256"`
	Size      int64     `json:"size"`
	JobID     string    `json:"jobId,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// nugetRunStats tracks per-run NuGet feed metrics.
type nugetRunStats struct {
	RunID         string `json:"runId"`
	PackagesCount int    `json:"packagesCount"`
	Requests      int64  `json:"requests"`
	BytesServed   int64  `json:"bytesServed"`
	Hits          int64  `json:"hits"`
	Misses        int64  `json:"misses"`
}

type nugetRunFeed struct {
	mu       sync.RWMutex
	packages map[string]map[string]nugetPackageEntry // lower(id) -> lower(version) -> entry
	loaded   bool
	stats    nugetRunStats
}

type staticNugetFeed struct {
	name string
	dir  string
	feed *nugetRunFeed
}

type nugetFeedManager struct {
	mu          sync.Mutex
	feeds       map[string]*nugetRunFeed     // runID -> run-scoped feed
	staticFeeds map[string]*staticNugetFeed  // lower(name) -> persistent read-only folder feed
}

func newNugetFeedManager() *nugetFeedManager {
	return &nugetFeedManager{
		feeds:       make(map[string]*nugetRunFeed),
		staticFeeds: make(map[string]*staticNugetFeed),
	}
}

func (m *nugetFeedManager) registerStatic(name, dir string) {
	key := strings.ToLower(strings.TrimSpace(name))
	dir = strings.TrimSpace(dir)
	if key == "" || dir == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, ok := m.staticFeeds[key]; ok && cur.dir == dir {
		return
	}
	m.staticFeeds[key] = &staticNugetFeed{
		name: name,
		dir:  dir,
		feed: &nugetRunFeed{
			packages: make(map[string]map[string]nugetPackageEntry),
			stats:    nugetRunStats{RunID: "static:" + name},
		},
	}
}

func (m *nugetFeedManager) getStatic(name string) (*staticNugetFeed, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sf, ok := m.staticFeeds[strings.ToLower(strings.TrimSpace(name))]
	return sf, ok
}

func (m *nugetFeedManager) getOrCreate(runID string) *nugetRunFeed {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, ok := m.feeds[runID]
	if !ok {
		f = &nugetRunFeed{
			packages: make(map[string]map[string]nugetPackageEntry),
			stats:    nugetRunStats{RunID: runID},
		}
		m.feeds[runID] = f
	}
	return f
}

func (m *nugetFeedManager) remove(runID string) {
	m.mu.Lock()
	delete(m.feeds, runID)
	m.mu.Unlock()
}

type nuspecDependency struct {
	ID      string `xml:"id,attr" json:"id"`
	Version string `xml:"version,attr" json:"version"`
}

type nuspecDepGroup struct {
	TargetFramework string             `xml:"targetFramework,attr" json:"targetFramework"`
	Dependencies    []nuspecDependency `xml:"dependency" json:"dependencies"`
}

type nuspecXML struct {
	Metadata struct {
		ID           string           `xml:"id"`
		Version      string           `xml:"version"`
		Authors      string           `xml:"authors"`
		Description  string           `xml:"description"`
		Dependencies struct {
			Groups []nuspecDepGroup   `xml:"group"`
			Flat   []nuspecDependency `xml:"dependency"`
		} `xml:"dependencies"`
	} `xml:"metadata"`
}

// NuGetPackageDetails is returned by GET /api/runs/{id}/nuget/inspect for the UI Package Explorer.
type NuGetPackageDetails struct {
	ID               string           `json:"id"`
	Version          string           `json:"version"`
	Authors          string           `json:"authors,omitempty"`
	Description      string           `json:"description,omitempty"`
	FileName         string           `json:"fileName"`
	Size             int64            `json:"size"`
	SHA256           string           `json:"sha256"`
	DependencyGroups []nuspecDepGroup `json:"dependencyGroups"`
	Files            []string         `json:"files"`
}

func inspectNupkgFile(path string) (*NuGetPackageDetails, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return nil, err
	}

	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("open nupkg zip: %w", err)
	}
	defer zr.Close()

	details := &NuGetPackageDetails{
		FileName:         filepath.Base(path),
		Size:             n,
		SHA256:           hex.EncodeToString(h.Sum(nil)),
		DependencyGroups: []nuspecDepGroup{},
		Files:            []string{},
	}

	for _, zf := range zr.File {
		if strings.HasSuffix(zf.Name, "/") {
			continue
		}
		if !strings.HasPrefix(zf.Name, "_rels/") && !strings.HasPrefix(zf.Name, "package/") && zf.Name != "[Content_Types].xml" {
			details.Files = append(details.Files, zf.Name)
		}
		if strings.HasSuffix(strings.ToLower(zf.Name), ".nuspec") && !strings.Contains(strings.TrimPrefix(zf.Name, "/"), "/") {
			rc, err := zf.Open()
			if err != nil {
				return nil, err
			}
			var spec nuspecXML
			decErr := xml.NewDecoder(rc).Decode(&spec)
			rc.Close()
			if decErr != nil {
				return nil, fmt.Errorf("parse nuspec %s: %w", zf.Name, decErr)
			}
			details.ID = strings.TrimSpace(spec.Metadata.ID)
			details.Version = strings.TrimSpace(spec.Metadata.Version)
			details.Authors = strings.TrimSpace(spec.Metadata.Authors)
			details.Description = strings.TrimSpace(spec.Metadata.Description)
			if len(spec.Metadata.Dependencies.Groups) > 0 {
				details.DependencyGroups = spec.Metadata.Dependencies.Groups
			} else if len(spec.Metadata.Dependencies.Flat) > 0 {
				details.DependencyGroups = []nuspecDepGroup{{
					TargetFramework: "Any",
					Dependencies:    spec.Metadata.Dependencies.Flat,
				}}
			}
		}
	}
	sort.Strings(details.Files)
	if details.ID == "" || details.Version == "" {
		return nil, fmt.Errorf("no valid root .nuspec found in %s", filepath.Base(path))
	}
	return details, nil
}

// extractNupkgMeta reads <id> and <version> from the embedded .nuspec and computes SHA-256.
func extractNupkgMeta(path string) (id, version, digest string, size int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", "", 0, err
	}
	defer f.Close()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", "", "", 0, err
	}
	digest = hex.EncodeToString(h.Sum(nil))
	size = n

	zr, err := zip.OpenReader(path)
	if err != nil {
		return "", "", "", 0, fmt.Errorf("open nupkg zip: %w", err)
	}
	defer zr.Close()

	for _, zf := range zr.File {
		if strings.HasSuffix(strings.ToLower(zf.Name), ".nuspec") && !strings.Contains(strings.TrimPrefix(zf.Name, "/"), "/") {
			rc, err := zf.Open()
			if err != nil {
				return "", "", "", 0, err
			}
			var spec nuspecXML
			decErr := xml.NewDecoder(rc).Decode(&spec)
			rc.Close()
			if decErr != nil {
				return "", "", "", 0, fmt.Errorf("parse nuspec %s: %w", zf.Name, decErr)
			}
			id = strings.TrimSpace(spec.Metadata.ID)
			version = strings.TrimSpace(spec.Metadata.Version)
			if id == "" || version == "" {
				return "", "", "", 0, fmt.Errorf("nuspec %s missing id or version", zf.Name)
			}
			return id, version, digest, size, nil
		}
	}
	return "", "", "", 0, fmt.Errorf("no root .nuspec found in %s", filepath.Base(path))
}

func (f *nugetRunFeed) indexFile(path, jobID string) (nugetPackageEntry, bool, error) {
	id, ver, digest, size, err := extractNupkgMeta(path)
	if err != nil {
		return nugetPackageEntry{}, false, err
	}
	idKey := strings.ToLower(id)
	verKey := strings.ToLower(ver)

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.packages[idKey] == nil {
		f.packages[idKey] = make(map[string]nugetPackageEntry)
	}
	if existing, ok := f.packages[idKey][verKey]; ok {
		if existing.SHA256 == digest {
			return existing, true, nil
		}
		return existing, false, fmt.Errorf("package %s %s already exists in run feed with a different digest", id, ver)
	}
	entry := nugetPackageEntry{
		ID:        id,
		Version:   ver,
		FilePath:  path,
		FileName:  filepath.Base(path),
		SHA256:    digest,
		Size:      size,
		JobID:     jobID,
		CreatedAt: time.Now().UTC(),
	}
	f.packages[idKey][verKey] = entry
	count := 0
	for _, vers := range f.packages {
		count += len(vers)
	}
	f.stats.PackagesCount = count
	return entry, false, nil
}

func (s *Server) ensureNugetFeedLoaded(runID string) (*nugetRunFeed, error) {
	rec, err := s.store.GetRun(runID)
	if err != nil {
		return nil, err
	}
	feed := s.nuget.getOrCreate(runID)
	feed.mu.RLock()
	loaded := feed.loaded
	feed.mu.RUnlock()
	if loaded {
		return feed, nil
	}

	// Scan canonical store first, then local feed fallback
	roots := []string{
		s.artifactStoreDir(runID, "nupkg"),
	}
	if rec.ArtifactsDir != "" {
		roots = append(roots, filepath.Join(rec.ArtifactsDir, "nupkg"))
	}
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(strings.ToLower(p), ".nupkg") {
				return nil
			}
			_, _, _ = feed.indexFile(p, "")
			return nil
		})
	}
	feed.mu.Lock()
	feed.loaded = true
	feed.mu.Unlock()
	return feed, nil
}

func requestBaseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (s *Server) handleNugetIndex(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("id")
	if _, err := s.ensureNugetFeedLoaded(runID); err != nil {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	base := requestBaseURL(r) + "/api/runs/" + runID + "/nuget/v3/flatcontainer/"
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"version": "3.0.0",
		"resources": []map[string]any{
			{
				"@id":     base,
				"@type":   "PackageBaseAddress/3.0.0",
				"comment": "DeskCI run-scoped NuGet V3 flat container",
			},
		},
	})
}

func (s *Server) handleNugetFlatVersions(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("id")
	pkgID := strings.ToLower(strings.TrimSpace(r.PathValue("pkgid")))
	feed, err := s.ensureNugetFeedLoaded(runID)
	if err != nil {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}

	feed.mu.Lock()
	feed.stats.Requests++
	versMap := feed.packages[pkgID]
	if len(versMap) == 0 {
		feed.stats.Misses++
		feed.mu.Unlock()
		writeError(w, http.StatusNotFound, "package not found in run feed")
		return
	}
	versions := make([]string, 0, len(versMap))
	for _, entry := range versMap {
		versions = append(versions, entry.Version)
	}
	feed.stats.Hits++
	feed.mu.Unlock()

	sort.Strings(versions)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"versions": versions})
}

func (s *Server) handleNugetFlatPackage(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("id")
	pkgID := strings.ToLower(strings.TrimSpace(r.PathValue("pkgid")))
	version := strings.ToLower(strings.TrimSpace(r.PathValue("version")))
	feed, err := s.ensureNugetFeedLoaded(runID)
	if err != nil {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}

	feed.mu.Lock()
	feed.stats.Requests++
	entry, ok := feed.packages[pkgID][version]
	if !ok {
		feed.stats.Misses++
		feed.mu.Unlock()
		writeError(w, http.StatusNotFound, "package version not found in run feed")
		return
	}
	feed.stats.Hits++
	feed.stats.BytesServed += entry.Size
	feed.mu.Unlock()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeFile(w, r, entry.FilePath)
}

func (s *Server) handleNugetStats(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("id")
	feed, err := s.ensureNugetFeedLoaded(runID)
	if err != nil {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	feed.mu.RLock()
	st := feed.stats
	feed.mu.RUnlock()
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) ensureStaticNugetFeedLoaded(name string) (*staticNugetFeed, error) {
	// Sync static feeds from engine's registered pipelines so newly edited/loaded pipelines work immediately
	for _, nf := range s.engine.StaticNuGetFeeds() {
		s.nuget.registerStatic(nf.Name, nf.Path)
	}
	sf, ok := s.nuget.getStatic(name)
	if !ok {
		return nil, fmt.Errorf("static nuget feed %q not found", name)
	}
	sf.feed.mu.RLock()
	loaded := sf.feed.loaded
	sf.feed.mu.RUnlock()
	if !loaded {
		_ = filepath.WalkDir(sf.dir, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(strings.ToLower(p), ".nupkg") {
				return nil
			}
			_, _, _ = sf.feed.indexFile(p, "static")
			return nil
		})
		sf.feed.mu.Lock()
		sf.feed.loaded = true
		sf.feed.mu.Unlock()
	}
	return sf, nil
}

func (s *Server) handleStaticNugetIndex(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	if _, err := s.ensureStaticNugetFeedLoaded(name); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	base := requestBaseURL(r) + "/api/nuget/feeds/" + name + "/v3/flatcontainer/"
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"version": "3.0.0",
		"resources": []map[string]any{
			{
				"@id":     base,
				"@type":   "PackageBaseAddress/3.0.0",
				"comment": "DeskCI persistent read-only static NuGet V3 feed (" + name + ")",
			},
		},
	})
}

func (s *Server) handleStaticNugetFlatVersions(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	pkgID := strings.ToLower(strings.TrimSpace(r.PathValue("pkgid")))
	sf, err := s.ensureStaticNugetFeedLoaded(name)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	sf.feed.mu.Lock()
	sf.feed.stats.Requests++
	versMap := sf.feed.packages[pkgID]
	if len(versMap) == 0 {
		sf.feed.stats.Misses++
		sf.feed.mu.Unlock()
		writeError(w, http.StatusNotFound, "package not found in static feed")
		return
	}
	versions := make([]string, 0, len(versMap))
	for _, entry := range versMap {
		versions = append(versions, entry.Version)
	}
	sf.feed.stats.Hits++
	sf.feed.mu.Unlock()
	sort.Strings(versions)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"versions": versions})
}

func (s *Server) handleStaticNugetFlatPackage(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	pkgID := strings.ToLower(strings.TrimSpace(r.PathValue("pkgid")))
	version := strings.ToLower(strings.TrimSpace(r.PathValue("version")))
	sf, err := s.ensureStaticNugetFeedLoaded(name)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	sf.feed.mu.Lock()
	sf.feed.stats.Requests++
	entry, ok := sf.feed.packages[pkgID][version]
	if !ok {
		sf.feed.stats.Misses++
		sf.feed.mu.Unlock()
		writeError(w, http.StatusNotFound, "package version not found in static feed")
		return
	}
	sf.feed.stats.Hits++
	sf.feed.stats.BytesServed += entry.Size
	sf.feed.mu.Unlock()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	http.ServeFile(w, r, entry.FilePath)
}

func (s *Server) handleNugetInspect(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("id")
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		name = "nupkg"
	}
	relPath := filepath.Clean(r.URL.Query().Get("path"))
	if strings.HasPrefix(relPath, "..") || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		writeError(w, http.StatusBadRequest, "invalid artifact path")
		return
	}
	cands, err := s.artifactCandidatePaths(runID, name, relPath)
	if err != nil {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	// Also check raw relative path directly under run's ArtifactsDir if listed as "artifacts"
	if rec, rErr := s.store.GetRun(runID); rErr == nil && rec.ArtifactsDir != "" {
		cands = append(cands, filepath.Join(rec.ArtifactsDir, relPath))
	}
	for _, p := range cands {
		if info, statErr := os.Stat(p); statErr == nil && !info.IsDir() {
			details, dErr := inspectNupkgFile(p)
			if dErr != nil {
				writeError(w, http.StatusBadRequest, dErr.Error())
				return
			}
			writeJSON(w, http.StatusOK, details)
			return
		}
	}
	writeError(w, http.StatusNotFound, "nupkg artifact not found")
}

func (s *Server) handleListStaticNugetFeeds(w http.ResponseWriter, r *http.Request) {
	feeds := s.engine.StaticNuGetFeeds()
	for _, nf := range feeds {
		s.nuget.registerStatic(nf.Name, nf.Path)
	}
	out := make([]map[string]any, 0, len(feeds))
	for _, nf := range feeds {
		out = append(out, map[string]any{
			"name":     nf.Name,
			"path":     nf.Path,
			"indexUrl": requestBaseURL(r) + "/api/nuget/feeds/" + nf.Name + "/v3/index.json",
		})
	}
	writeJSON(w, http.StatusOK, out)
}
