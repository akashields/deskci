package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akashields/deskci/internal/scheduler"
	"github.com/akashields/deskci/internal/store"
)

func buildFakeNupkg(t *testing.T, id, version, payload string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	nuspec := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://schemas.microsoft.com/packaging/2013/05/nuspec.xsd">
  <metadata><id>%s</id><version>%s</version><authors>DeskCI</authors><description>test</description></metadata>
</package>`, id, version)
	w, err := zw.Create(id + ".nuspec")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(nuspec))
	pw, err := zw.Create("lib/net10.0/test.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = pw.Write([]byte(payload))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestRunScopedNugetV3FeedAndImmutability(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() {
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				_ = os.Chmod(p, 0o644)
			}
			return nil
		})
	})

	st, err := store.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	eng := scheduler.NewEngine(st, "http://127.0.0.1:5050", "", dir)
	srv := New(st, eng)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	run1 := &store.RunRecord{ID: "run-ng-1", PipelineName: "T", BuildNumber: "1", Status: "running", WorkspaceDir: dir, ArtifactsDir: filepath.Join(dir, "art1")}
	run2 := &store.RunRecord{ID: "run-ng-2", PipelineName: "T", BuildNumber: "2", Status: "running", WorkspaceDir: dir, ArtifactsDir: filepath.Join(dir, "art2")}
	if err := st.CreateRun(run1, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateRun(run2, nil); err != nil {
		t.Fatal(err)
	}

	pkgV1 := buildFakeNupkg(t, "QNXT.ApiShared", "1.0.0", "payload-v1")
	pkgV1Conflict := buildFakeNupkg(t, "QNXT.ApiShared", "1.0.0", "payload-DIFFERENT")

	putPkg := func(runID, fname string, data []byte) int {
		req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/runs/"+runID+"/artifacts/nupkg/"+fname, bytes.NewReader(data))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	if code := putPkg("run-ng-1", "QNXT.ApiShared.1.0.0.nupkg", pkgV1); code != http.StatusOK {
		t.Fatalf("expected 200 uploading v1, got %d", code)
	}
	// Identical re-upload is idempotent (200)
	if code := putPkg("run-ng-1", "QNXT.ApiShared.1.0.0.nupkg", pkgV1); code != http.StatusOK {
		t.Fatalf("expected 200 on byte-identical re-upload, got %d", code)
	}
	// Conflicting digest MUST be rejected (409)
	if code := putPkg("run-ng-1", "QNXT.ApiShared.1.0.0.nupkg", pkgV1Conflict); code != http.StatusConflict {
		t.Fatalf("expected 409 on conflicting digest, got %d", code)
	}

	// Verify V3 index.json advertises PackageBaseAddress/3.0.0
	idxResp, err := http.Get(ts.URL + "/api/runs/run-ng-1/nuget/v3/index.json")
	if err != nil || idxResp.StatusCode != http.StatusOK {
		t.Fatalf("index.json failed: err=%v resp=%v", err, idxResp)
	}
	idxBody, _ := io.ReadAll(idxResp.Body)
	idxResp.Body.Close()
	if !strings.Contains(string(idxBody), "PackageBaseAddress/3.0.0") {
		t.Fatalf("index.json missing PackageBaseAddress/3.0.0: %s", string(idxBody))
	}

	// Case-insensitive flatcontainer versions list
	verResp, err := http.Get(ts.URL + "/api/runs/run-ng-1/nuget/v3/flatcontainer/qnxt.apishared/index.json")
	if err != nil || verResp.StatusCode != http.StatusOK {
		t.Fatalf("flatcontainer versions failed: err=%v resp=%v", err, verResp)
	}
	var verOut struct {
		Versions []string `json:"versions"`
	}
	_ = json.NewDecoder(verResp.Body).Decode(&verOut)
	verResp.Body.Close()
	if len(verOut.Versions) != 1 || verOut.Versions[0] != "1.0.0" {
		t.Fatalf("unexpected versions: %+v", verOut.Versions)
	}

	// Cross-run isolation: run-ng-2 must NOT see run-ng-1's package
	otherResp, err := http.Get(ts.URL + "/api/runs/run-ng-2/nuget/v3/flatcontainer/qnxt.apishared/index.json")
	if err != nil {
		t.Fatal(err)
	}
	otherResp.Body.Close()
	if otherResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 cross-run isolation, got %d", otherResp.StatusCode)
	}

	// Download .nupkg bytes from flatcontainer
	dlResp, err := http.Get(ts.URL + "/api/runs/run-ng-1/nuget/v3/flatcontainer/qnxt.apishared/1.0.0/qnxt.apishared.1.0.0.nupkg")
	if err != nil || dlResp.StatusCode != http.StatusOK {
		t.Fatalf("flatcontainer nupkg download failed: err=%v resp=%v", err, dlResp)
	}
	gotBytes, _ := io.ReadAll(dlResp.Body)
	dlResp.Body.Close()
	if !bytes.Equal(gotBytes, pkgV1) {
		t.Fatalf("downloaded nupkg bytes mismatch")
	}

	// Verify stats tracked
	stResp, _ := http.Get(ts.URL + "/api/runs/run-ng-1/nuget/stats")
	var stats nugetRunStats
	_ = json.NewDecoder(stResp.Body).Decode(&stats)
	stResp.Body.Close()
	if stats.PackagesCount != 1 || stats.Hits < 2 || stats.BytesServed != int64(len(pkgV1)) {
		t.Fatalf("unexpected nuget stats: %+v", stats)
	}

	// Finished run feed is read-only (409 on PUT)
	run1.Status = "succeeded"
	_ = st.UpdateRunStatus(run1.ID, "succeeded", nil, nil)
	if code := putPkg("run-ng-1", "QNXT.ApiShared.2.0.0.nupkg", buildFakeNupkg(t, "QNXT.ApiShared", "2.0.0", "v2")); code != http.StatusConflict {
		t.Fatalf("expected 409 on PUT to finished run feed, got %d", code)
	}
}

func TestStaticNugetFeedsEndpoints(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() {
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				_ = os.Chmod(p, 0o644)
			}
			return nil
		})
	})

	feedDirA := filepath.Join(dir, "BinaryPackages", "nupkg")
	feedDirB := filepath.Join(dir, "VendorPackages")
	_ = os.MkdirAll(feedDirA, 0o755)
	_ = os.MkdirAll(feedDirB, 0o755)

	pkgA := buildFakeNupkg(t, "Legacy.Core", "2.3.4", "legacy-bytes")
	pkgB := buildFakeNupkg(t, "Vendor.Lib", "9.0.0", "vendor-bytes")
	if err := os.WriteFile(filepath.Join(feedDirA, "Legacy.Core.2.3.4.nupkg"), pkgA, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(feedDirB, "Vendor.Lib.9.0.0.nupkg"), pkgB, 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	eng := scheduler.NewEngine(st, "http://127.0.0.1:5050", "", dir)
	eng.RegisterStaticNuGetFeed("binary-packages", feedDirA)
	eng.RegisterStaticNuGetFeed("vendor", feedDirB)

	srv := New(st, eng)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// List static feeds
	listResp, err := http.Get(ts.URL + "/api/nuget/feeds")
	if err != nil || listResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/nuget/feeds failed: err=%v resp=%v", err, listResp)
	}
	var list []map[string]any
	_ = json.NewDecoder(listResp.Body).Decode(&list)
	listResp.Body.Close()
	if len(list) != 2 {
		t.Fatalf("expected 2 static feeds, got %+v", list)
	}

	// Verify V3 index + versions + download on binary-packages
	dlResp, err := http.Get(ts.URL + "/api/nuget/feeds/binary-packages/v3/flatcontainer/legacy.core/2.3.4/legacy.core.2.3.4.nupkg")
	if err != nil || dlResp.StatusCode != http.StatusOK {
		t.Fatalf("static feed download failed: err=%v resp=%v", err, dlResp)
	}
	got, _ := io.ReadAll(dlResp.Body)
	dlResp.Body.Close()
	if !bytes.Equal(got, pkgA) {
		t.Fatalf("static feed nupkg bytes mismatch")
	}

	// Verify vendor feed serves its package independently
	vResp, err := http.Get(ts.URL + "/api/nuget/feeds/vendor/v3/flatcontainer/vendor.lib/index.json")
	if err != nil || vResp.StatusCode != http.StatusOK {
		t.Fatalf("vendor feed versions failed: err=%v resp=%v", err, vResp)
	}
	vResp.Body.Close()
}
