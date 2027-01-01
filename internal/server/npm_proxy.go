package server

import (
	"bufio"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

func defaultUserNpmrcPath() string {
	if p := strings.TrimSpace(os.Getenv("NPM_CONFIG_USERCONFIG")); p != "" {
		return p
	}
	if p := strings.TrimSpace(os.Getenv("npm_config_userconfig")); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".npmrc")
}

// resolveNpmAuthHeader returns the HTTP Authorization header and its source ("pat" or "npmrc")
// for upstream Azure Artifacts requests. It checks explicit PAT configuration first, then
// falls back to credentials written to the user's .npmrc (e.g. by vsts-npm-auth).
func (s *Server) resolveNpmAuthHeader(upstreamBase, pat string) (authHeader, source string) {
	if pat != "" {
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(":"+pat)), "pat"
	}
	if npmrcPath := defaultUserNpmrcPath(); npmrcPath != "" {
		if hdr := lookupNpmrcAuthHeader(npmrcPath, upstreamBase); hdr != "" {
			return hdr, "npmrc"
		}
	}
	return "", ""
}

// lookupNpmrcAuthHeader parses a user .npmrc file and returns an Authorization header
// matching the longest prefix of upstreamBase. Supports:
//   - //<host>/<path>/:_authToken=<token>      -> Bearer <token>
//   - //<host>/<path>/:_auth=<base64>          -> Basic <base64>
//   - //<host>/<path>/:username=<u> + :_password=<base64-pw> -> Basic base64(u:pw)
func lookupNpmrcAuthHeader(npmrcPath, upstreamBase string) string {
	f, err := os.Open(npmrcPath)
	if err != nil {
		return ""
	}
	defer f.Close()

	parsed, err := url.Parse(upstreamBase)
	if err != nil || parsed.Host == "" {
		return ""
	}
	target := strings.ToLower(strings.TrimRight(parsed.Host+parsed.Path, "/"))

	type entry struct {
		prefix   string
		username string
		password string
		token    string
		auth     string
	}
	entries := map[string]*entry{}

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if !strings.HasPrefix(line, "//") {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		keyPart := strings.TrimSpace(line[:eq])
		val := strings.Trim(strings.TrimSpace(line[eq+1:]), `"'`)
		colon := strings.LastIndex(keyPart, ":")
		if colon <= 2 {
			continue
		}
		prefix := strings.ToLower(strings.TrimRight(strings.TrimPrefix(keyPart[:colon], "//"), "/"))
		field := strings.TrimSpace(keyPart[colon+1:])
		if prefix == "" || val == "" {
			continue
		}
		if target != prefix && !strings.HasPrefix(target, prefix+"/") {
			continue
		}
		e, ok := entries[prefix]
		if !ok {
			e = &entry{prefix: prefix}
			entries[prefix] = e
		}
		switch field {
		case "_authToken":
			e.token = val
		case "_auth":
			e.auth = val
		case "username":
			e.username = val
		case "_password":
			e.password = val
		}
	}

	var best *entry
	for _, e := range entries {
		if e.token == "" && e.auth == "" && e.password == "" {
			continue
		}
		if best == nil || len(e.prefix) > len(best.prefix) {
			best = e
		}
	}
	if best == nil {
		return ""
	}
	if best.token != "" {
		return "Bearer " + best.token
	}
	if best.auth != "" {
		return "Basic " + best.auth
	}
	pw := best.password
	if decoded, decErr := base64.StdEncoding.DecodeString(pw); decErr == nil {
		pw = string(decoded)
	}
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(best.username+":"+pw))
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
	authHeader, authSource := s.resolveNpmAuthHeader(upstreamBase, pat)
	if authHeader == "" {
		writeError(w, http.StatusServiceUnavailable, "Azure Artifacts npm credentials not configured (set DESKCI_AZURE_NPM_PAT, Settings -> Azure Artifacts npm Proxy, or authenticate with vsts-npm-auth into ~/.npmrc)")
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

	// 3. Fetch from upstream Azure Artifacts with auth header (never logged!)
	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid upstream URL")
		return
	}
	upReq.Header.Set("Authorization", authHeader)
	if acc := r.Header.Get("Accept"); acc != "" {
		upReq.Header.Set("Accept", acc)
	}

	resp, err := s.npm.client.Do(upReq)
	if err != nil {
		log.Printf("[npm-proxy] runId=%s path=%s authSource=%s status=502 err=%v", runID, rawPath, authSource, err)
		writeError(w, http.StatusBadGateway, "upstream Azure Artifacts request failed")
		return
	}
	defer resp.Body.Close()

	ct := resp.Header.Get("Content-Type")
	if resp.StatusCode == http.StatusUnauthorized && authSource == "npmrc" {
		log.Printf("[npm-proxy] runId=%s path=%s authSource=npmrc status=401 (cached .npmrc token may be expired; rerun vsts-npm-auth)", runID, rawPath)
		writeError(w, http.StatusUnauthorized, "Azure Artifacts rejected cached .npmrc credentials (401); rerun vsts-npm-auth to refresh or configure a PAT")
		return
	}
	if resp.StatusCode >= 300 {
		log.Printf("[npm-proxy] runId=%s path=%s authSource=%s status=%d cache=miss", runID, rawPath, authSource, resp.StatusCode)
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

type npmProxyTestRequest struct {
	RegistryURL string `json:"registryUrl"`
	Package     string `json:"package"`
}

type npmProxyTestResponse struct {
	OK          bool   `json:"ok"`
	Status      int    `json:"status"`
	AuthSource  string `json:"authSource"`
	RegistryURL string `json:"registryUrl"`
	TestedURL   string `json:"testedUrl"`
	LatencyMs   int64  `json:"latencyMs"`
	Message     string `json:"message"`
}

// handleNpmProxyTest tests connectivity and authentication against the configured
// Azure Artifacts npm registry using the exact same credential resolution order
// (PAT first, then local ~/.npmrc) as the live run-scoped proxy.
func (s *Server) handleNpmProxyTest(w http.ResponseWriter, r *http.Request) {
	var req npmProxyTestRequest
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}

	upstreamBase, pat := s.npmUpstreamConfig()
	if strings.TrimSpace(req.RegistryURL) != "" {
		upstreamBase = strings.TrimRight(strings.TrimSpace(req.RegistryURL), "/") + "/"
	}

	authHeader, authSource := s.resolveNpmAuthHeader(upstreamBase, pat)
	if authHeader == "" {
		writeJSON(w, http.StatusOK, npmProxyTestResponse{
			OK:          false,
			Status:      http.StatusServiceUnavailable,
			AuthSource:  "none",
			RegistryURL: upstreamBase,
			TestedURL:   upstreamBase,
			Message:     "No credentials found. Set a PAT above, DESKCI_AZURE_NPM_PAT, or run vsts-npm-auth into ~/.npmrc.",
		})
		return
	}

	testURL := upstreamBase
	pkg := strings.TrimSpace(req.Package)
	if pkg != "" {
		// Scoped packages (@scope/pkg) should escape the slash as %2f
		if strings.HasPrefix(pkg, "@") {
			pkg = strings.Replace(pkg, "/", "%2f", 1)
		}
		testURL = upstreamBase + strings.TrimLeft(pkg, "/")
	}

	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, testURL, nil)
	if err != nil {
		writeJSON(w, http.StatusOK, npmProxyTestResponse{
			OK:          false,
			Status:      http.StatusBadRequest,
			AuthSource:  authSource,
			RegistryURL: upstreamBase,
			TestedURL:   testURL,
			Message:     fmt.Sprintf("Invalid registry or package URL: %v", err),
		})
		return
	}
	upReq.Header.Set("Authorization", authHeader)
	upReq.Header.Set("Accept", "application/json")

	start := time.Now()
	resp, err := s.npm.client.Do(upReq)
	latencyMs := time.Since(start).Milliseconds()
	if err != nil {
		writeJSON(w, http.StatusOK, npmProxyTestResponse{
			OK:          false,
			Status:      http.StatusBadGateway,
			AuthSource:  authSource,
			RegistryURL: upstreamBase,
			TestedURL:   testURL,
			LatencyMs:   latencyMs,
			Message:     fmt.Sprintf("Connection failed: %v", err),
		})
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	res := npmProxyTestResponse{
		OK:          resp.StatusCode >= 200 && resp.StatusCode < 300,
		Status:      resp.StatusCode,
		AuthSource:  authSource,
		RegistryURL: upstreamBase,
		TestedURL:   testURL,
		LatencyMs:   latencyMs,
	}
	switch {
	case res.OK:
		res.Message = fmt.Sprintf("Connected via %s (%d, %dms)", authSource, resp.StatusCode, latencyMs)
	case resp.StatusCode == http.StatusUnauthorized && authSource == "npmrc":
		res.Message = "401 Unauthorized — cached .npmrc token may be expired; rerun vsts-npm-auth to refresh or configure a PAT."
	case resp.StatusCode == http.StatusUnauthorized:
		res.Message = "401 Unauthorized — verify your PAT has Azure Artifacts Packaging (Read) scope."
	case resp.StatusCode == http.StatusNotFound && pkg != "":
		res.Message = fmt.Sprintf("404 Not Found — authenticated via %s, but package %q was not found in this feed.", authSource, req.Package)
	default:
		res.Message = fmt.Sprintf("Upstream returned HTTP %d via %s (%dms)", resp.StatusCode, authSource, latencyMs)
	}
	log.Printf("[npm-proxy] test registry=%s pkg=%q authSource=%s status=%d latencyMs=%d ok=%v", upstreamBase, req.Package, authSource, resp.StatusCode, latencyMs, res.OK)
	writeJSON(w, http.StatusOK, res)
}
