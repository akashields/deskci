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

type nugetFeedManager struct {
	mu    sync.Mutex
	feeds map[string]*nugetRunFeed // runID -> feed
}

func newNugetFeedManager() *nugetFeedManager {
	return &nugetFeedManager{
		feeds: make(map[string]*nugetRunFeed),
	}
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

type nuspecXML struct {
	Metadata struct {
		ID      string `xml:"id"`
		Version string `xml:"version"`
	} `xml:"metadata"`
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
