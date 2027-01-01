package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	DefaultAzureNpmRegistry = "https://pkgs.dev.azure.com/TriZettoT3/QNXT/_packaging/QNXT/npm/registry/"
	npmMetadataTTL          = 60 * time.Second
)

type npmMetaCacheEntry struct {
	body        []byte
	contentType string
	expiresAt   time.Time
}

type npmProxyManager struct {
	mu       sync.Mutex
	metadata map[string]npmMetaCacheEntry // key -> cached metadata JSON
	client   *http.Client
}

func newNpmProxyManager() *npmProxyManager {
	return &npmProxyManager{
		metadata: make(map[string]npmMetaCacheEntry),
		client:   &http.Client{Timeout: 60 * time.Second},
	}
}

func (s *Server) npmUpstreamConfig() (registryURL, pat string) {
	registryURL, _ = s.store.GetSetting("npm_registry_url")
	if strings.TrimSpace(registryURL) == "" {
		registryURL = os.Getenv("DESKCI_AZURE_NPM_REGISTRY")
	}
	if strings.TrimSpace(registryURL) == "" {
		registryURL = DefaultAzureNpmRegistry
	}
	registryURL = strings.TrimRight(strings.TrimSpace(registryURL), "/") + "/"

	pat, _ = s.store.GetSetting("npm_pat")
	if strings.TrimSpace(pat) == "" {
		pat = os.Getenv("DESKCI_AZURE_NPM_PAT")
	}
	return registryURL, strings.TrimSpace(pat)
}

func (s *Server) npmTarballCachePath(upstreamURL string) string {
	sum := sha256.Sum256([]byte(upstreamURL))
	return filepath.Join(s.store.DataDir(), "cache", "npm", hex.EncodeToString(sum[:])+".tgz")
}

// handleNpmProxy proxies read-only npm metadata and tarball requests for an active run
// to Azure Artifacts, injecting the operator's PAT strictly server-side so containers
// never see any credentials.
func (s *Server) handleNpmProxy(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("id")
	rec, err := s.store.GetRun(runID)
	if err != nil {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	if rec.Status == "succeeded" || rec.Status == "failed" || rec.Status == "cancelled" {
		writeError(w, http.StatusGone, "npm proxy closed because run is finished")
		return
	}

	upstreamBase, pat := s.npmUpstreamConfig()
	if pat == "" {
		writeError(w, http.StatusServiceUnavailable, "Azure Artifacts npm PAT not configured (set DESKCI_AZURE_NPM_PAT or Settings -> Azure Artifacts npm Proxy)")
		return
	}

	rawPath := r.PathValue("rest")
	// Preserve raw escaped path for scoped packages (@scope%2fpkg)
	prefix := "/api/runs/" + runID + "/npm/"
	if idx := strings.Index(r.URL.EscapedPath(), prefix); idx >= 0 {
		rawPath = r.URL.EscapedPath()[idx+len(prefix):]
	}
	rawPath = strings.TrimLeft(rawPath, "/")
	if strings.Contains(rawPath, "..") {
		writeError(w, http.StatusBadRequest, "invalid npm path")
		return
	}
	targetURL := upstreamBase + rawPath
	if r.URL.RawQuery != "" {
		targetURL += "?" + r.URL.RawQuery
	}

	isTarball := strings.HasSuffix(strings.ToLower(rawPath), ".tgz")
	proxyBase := requestBaseURL(r) + "/api/runs/" + runID + "/npm/"

	// 1. Check immutable tarball disk cache
	if isTarball && r.Method == http.MethodGet {
		cachePath := s.npmTarballCachePath(targetURL)
		if info, statErr := os.Stat(cachePath); statErr == nil && !info.IsDir() {
			log.Printf("[npm-proxy] runId=%s path=%s status=200 cache=hit bytes=%d", runID, rawPath, info.Size())
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			http.ServeFile(w, r, cachePath)
			return
		}
	}

	// 2. Check short-TTL metadata cache
	if !isTarball && r.Method == http.MethodGet {
		s.npm.mu.Lock()
		cached, ok := s.npm.metadata[runID+"\x00"+targetURL]
		s.npm.mu.Unlock()
		if ok && time.Now().Before(cached.expiresAt) {
			log.Printf("[npm-proxy] runId=%s path=%s status=200 cache=hit bytes=%d", runID, rawPath, len(cached.body))
			w.Header().Set("Content-Type", cached.contentType)
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(cached.body)
			return
		}
	}

	// 3. Fetch from upstream Azure Artifacts with Basic auth (never logged!)
	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid upstream URL")
		return
	}
	authHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte(":"+pat))
	upReq.Header.Set("Authorization", authHeader)
	if acc := r.Header.Get("Accept"); acc != "" {
		upReq.Header.Set("Accept", acc)
	}

	resp, err := s.npm.client.Do(upReq)
	if err != nil {
		log.Printf("[npm-proxy] runId=%s path=%s status=502 err=%v", runID, rawPath, err)
		writeError(w, http.StatusBadGateway, "upstream Azure Artifacts request failed")
		return
	}
	defer resp.Body.Close()

	ct := resp.Header.Get("Content-Type")
	if resp.StatusCode >= 300 {
		log.Printf("[npm-proxy] runId=%s path=%s status=%d cache=miss", runID, rawPath, resp.StatusCode)
		if ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
		return
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		writeError(w, http.StatusBadGateway, "failed reading upstream response")
		return
	}

	if isTarball {
		if r.Method == http.MethodGet {
			cachePath := s.npmTarballCachePath(targetURL)
			_ = os.MkdirAll(filepath.Dir(cachePath), 0o755)
			_ = os.WriteFile(cachePath, body, 0o644)
		}
		log.Printf("[npm-proxy] runId=%s path=%s status=%d cache=miss bytes=%d", runID, rawPath, resp.StatusCode, len(body))
		if ct == "" {
			ct = "application/octet-stream"
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		_, _ = w.Write(body)
		return
	}

	// Rewrite Azure Artifacts tarball URLs inside npm metadata so `npm ci` / `npm install`
	// always routes back through this authenticated proxy instead of hitting Azure Artifacts directly.
	rewritten := rewriteNpmRegistryURLs(body, upstreamBase, proxyBase)
	if r.Method == http.MethodGet {
		if ct == "" {
			ct = "application/json"
		}
		s.npm.mu.Lock()
		s.npm.metadata[runID+"\x00"+targetURL] = npmMetaCacheEntry{
			body:        rewritten,
			contentType: ct,
			expiresAt:   time.Now().Add(npmMetadataTTL),
		}
		s.npm.mu.Unlock()
	}

	log.Printf("[npm-proxy] runId=%s path=%s status=%d cache=miss bytes=%d", runID, rawPath, resp.StatusCode, len(rewritten))
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(rewritten)
}

func rewriteNpmRegistryURLs(body []byte, upstreamBase, proxyBase string) []byte {
	s := string(body)
	// Replace exact base URL (with and without trailing slash / escaped slashes)
	uNoSlash := strings.TrimRight(upstreamBase, "/")
	pNoSlash := strings.TrimRight(proxyBase, "/")
	s = strings.ReplaceAll(s, upstreamBase, proxyBase)
	s = strings.ReplaceAll(s, uNoSlash, pNoSlash)

	// Also handle JSON-escaped forward slashes if present
	if parsed, err := url.Parse(upstreamBase); err == nil && parsed.Host != "" {
		escapedUp := strings.ReplaceAll(upstreamBase, "/", `\/`)
		escapedProxy := strings.ReplaceAll(proxyBase, "/", `\/`)
		s = strings.ReplaceAll(s, escapedUp, escapedProxy)
	}
	return []byte(s)
}
