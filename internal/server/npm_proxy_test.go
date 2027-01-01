package server

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/akashields/deskci/internal/scheduler"
	"github.com/akashields/deskci/internal/store"
)

func TestRunScopedNpmProxyAndTarballCache(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() {
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				_ = os.Chmod(p, 0o644)
			}
			return nil
		})
	})

	const testPAT = "super-secret-azure-pat"
	var upstreamHits atomic.Int32
	var upstreamAuth string

	var upstream *httptest.Server
	upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		upstreamAuth = r.Header.Get("Authorization")
		if strings.HasSuffix(r.URL.Path, ".tgz") {
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("fake-tarball-bytes"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"@qnxt/oidc","versions":{"1.0.0":{"dist":{"tarball":"` + upstream.URL + `/@qnxt/oidc/-/oidc-1.0.0.tgz"}}}}`))
	}))
	defer upstream.Close()

	st, err := store.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.SetSetting("npm_registry_url", upstream.URL+"/")
	_ = st.SetSetting("npm_pat", testPAT)

	eng := scheduler.NewEngine(st, "http://127.0.0.1:5050", "", dir)
	srv := New(st, eng)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	run := &store.RunRecord{ID: "run-npm-1", PipelineName: "T", BuildNumber: "1", Status: "running", WorkspaceDir: dir, ArtifactsDir: filepath.Join(dir, "art")}
	if err := st.CreateRun(run, nil); err != nil {
		t.Fatal(err)
	}

	// 1. Fetch scoped package metadata: verify Basic auth injected server-side & tarball URL rewritten
	metaResp, err := http.Get(ts.URL + "/api/runs/run-npm-1/npm/@qnxt%2foidc")
	if err != nil || metaResp.StatusCode != http.StatusOK {
		t.Fatalf("metadata fetch failed: err=%v resp=%v", err, metaResp)
	}
	metaBody, _ := io.ReadAll(metaResp.Body)
	metaResp.Body.Close()

	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(":"+testPAT))
	if upstreamAuth != wantAuth {
		t.Fatalf("expected Basic auth header injected upstream, got %q", upstreamAuth)
	}
	if strings.Contains(string(metaBody), testPAT) {
		t.Fatalf("PAT leaked into metadata response!")
	}
	if !strings.Contains(string(metaBody), "/api/runs/run-npm-1/npm/@qnxt/oidc/-/oidc-1.0.0.tgz") {
		t.Fatalf("expected tarball URL rewritten through proxy, got: %s", string(metaBody))
	}

	// 2. Fetch tarball twice -> second fetch MUST be served from disk cache
	hitsBefore := upstreamHits.Load()
	for i := 0; i < 2; i++ {
		tgzResp, err := http.Get(ts.URL + "/api/runs/run-npm-1/npm/@qnxt/oidc/-/oidc-1.0.0.tgz")
		if err != nil || tgzResp.StatusCode != http.StatusOK {
			t.Fatalf("tarball fetch %d failed: err=%v resp=%v", i, err, tgzResp)
		}
		b, _ := io.ReadAll(tgzResp.Body)
		tgzResp.Body.Close()
		if string(b) != "fake-tarball-bytes" {
			t.Fatalf("unexpected tarball body: %q", string(b))
		}
	}
	if got := upstreamHits.Load() - hitsBefore; got != 1 {
		t.Fatalf("expected 1 upstream hit due to tarball disk cache, got %d", got)
	}

	// 3. Settings API must mask PAT
	cfgResp, _ := http.Get(ts.URL + "/api/config")
	cfgBody, _ := io.ReadAll(cfgResp.Body)
	cfgResp.Body.Close()
	if strings.Contains(string(cfgBody), testPAT) {
		t.Fatalf("PAT leaked into /api/config response!")
	}

	// 4. Finished run closes the proxy (410 Gone)
	_ = st.UpdateRunStatus(run.ID, "succeeded", nil, nil)
	closedResp, _ := http.Get(ts.URL + "/api/runs/run-npm-1/npm/@qnxt%2foidc")
	closedResp.Body.Close()
	if closedResp.StatusCode != http.StatusGone {
		t.Fatalf("expected 410 Gone for finished run npm proxy, got %d", closedResp.StatusCode)
	}
}
