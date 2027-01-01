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

func TestNpmProxyFallsBackToNpmrcBasicAndBearerAuth(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() {
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				_ = os.Chmod(p, 0o644)
			}
			return nil
		})
	})
	var gotAuth string
	var statusToReturn int = http.StatusOK

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if statusToReturn != http.StatusOK {
			w.WriteHeader(statusToReturn)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"test-pkg"}`))
	}))
	defer upstream.Close()

	// Strip scheme for .npmrc prefix matching
	hostPath := strings.TrimPrefix(strings.TrimPrefix(upstream.URL, "http://"), "https://") + "/org/_packaging/feed/npm/registry"
	encodedPw := base64.StdEncoding.EncodeToString([]byte("vsts-secret-pw"))
	npmrcFile := filepath.Join(dir, ".npmrc")
	npmrcContent := strings.Join([]string{
		"# user npmrc written by vsts-npm-auth",
		"//" + hostPath + "/:username=VssSessionToken",
		"//" + hostPath + "/:_password=" + encodedPw,
		"",
	}, "\n")
	if err := os.WriteFile(npmrcFile, []byte(npmrcContent), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NPM_CONFIG_USERCONFIG", npmrcFile)
	t.Setenv("DESKCI_AZURE_NPM_PAT", "")

	st, err := store.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.SetSetting("npm_registry_url", upstream.URL+"/org/_packaging/feed/npm/registry/")
	_ = st.SetSetting("npm_pat", "")

	eng := scheduler.NewEngine(st, "http://127.0.0.1:5050", "", dir)
	srv := New(st, eng)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	run := &store.RunRecord{ID: "run-npm-rc", PipelineName: "T", BuildNumber: "1", Status: "running", WorkspaceDir: dir, ArtifactsDir: filepath.Join(dir, "art")}
	if err := st.CreateRun(run, nil); err != nil {
		t.Fatal(err)
	}

	// 1. Basic auth via username + base64 _password
	resp, err := http.Get(ts.URL + "/api/runs/run-npm-rc/npm/test-pkg")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 using .npmrc basic auth, got err=%v resp=%v", err, resp)
	}
	resp.Body.Close()
	wantBasic := "Basic " + base64.StdEncoding.EncodeToString([]byte("VssSessionToken:vsts-secret-pw"))
	if gotAuth != wantBasic {
		t.Fatalf("expected %q, got %q", wantBasic, gotAuth)
	}

	// 2. Expired .npmrc token returns 401 with vsts-npm-auth refresh hint
	statusToReturn = http.StatusUnauthorized
	resp401, err := http.Get(ts.URL + "/api/runs/run-npm-rc/npm/other-pkg")
	if err != nil {
		t.Fatal(err)
	}
	body401, _ := io.ReadAll(resp401.Body)
	resp401.Body.Close()
	if resp401.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body401), "vsts-npm-auth") {
		t.Fatalf("expected 401 with vsts-npm-auth hint, got status=%d body=%q", resp401.StatusCode, string(body401))
	}

	// 3. Bearer auth via _authToken on longer matching prefix wins
	statusToReturn = http.StatusOK
	bearerContent := strings.Join([]string{
		"//" + hostPath + "/:_authToken=my-bearer-token",
		"",
	}, "\n")
	if err := os.WriteFile(npmrcFile, []byte(bearerContent), 0o600); err != nil {
		t.Fatal(err)
	}
	respBearer, err := http.Get(ts.URL + "/api/runs/run-npm-rc/npm/bearer-pkg")
	if err != nil || respBearer.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 using .npmrc bearer auth, got err=%v resp=%v", err, respBearer)
	}
	respBearer.Body.Close()
	if gotAuth != "Bearer my-bearer-token" {
		t.Fatalf("expected Bearer token header, got %q", gotAuth)
	}

	// 4. POST /api/npm/test reports ok=true and authSource=npmrc without leaking the token
	testReq := strings.NewReader(`{"package":"@qnxt/oidc"}`)
	testResp, err := http.Post(ts.URL+"/api/npm/test", "application/json", testReq)
	if err != nil || testResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/npm/test failed: err=%v resp=%v", err, testResp)
	}
	testBody, _ := io.ReadAll(testResp.Body)
	testResp.Body.Close()
	if !strings.Contains(string(testBody), `"ok":true`) || !strings.Contains(string(testBody), `"authSource":"npmrc"`) {
		t.Fatalf("unexpected /api/npm/test response: %s", string(testBody))
	}
	if strings.Contains(string(testBody), "my-bearer-token") {
		t.Fatalf("token leaked in /api/npm/test response!")
	}
}
