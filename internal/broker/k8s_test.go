package broker

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestBuildJobManifestLinuxAndWindows(t *testing.T) {
	sp, err := NewK8sSpawner(K8sConfig{
		Enabled:          true,
		Namespace:        "deskci",
		LinuxInitImage:   "myacr.azurecr.io/deskci-broker:v0.4.8",
		WindowsInitImage: "myacr.azurecr.io/deskci-agent-init-win:v0.4.8",
		ImagePullSecret:  "acr-pull",
		TTLSeconds:       90,
	})
	if err != nil {
		t.Fatal(err)
	}

	req := LeaseRequest{
		OrchestratorURL: "http://dev-vm-01.corp.local:5050",
		RunID:           "run-123",
		JobID:           "Build_Api",
		Demands:         []string{"os=linux"},
	}
	name, manifest, err := sp.BuildJobManifest(req, "abc123", TargetOSFromDemands(req.Demands))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(name, "deskci-agent-") {
		t.Fatalf("unexpected job name: %s", name)
	}
	b, _ := json.Marshal(manifest)
	s := string(b)
	for _, want := range []string{
		`"mcr.microsoft.com/dotnet/sdk:10.0"`,
		`"myacr.azurecr.io/deskci-broker:v0.4.8"`,
		`"acr-pull"`,
		`"--max-jobs","1"`,
		`"kubernetes.io/os":"linux"`,
		`"ttlSecondsAfterFinished":90`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("linux manifest missing %s:\n%s", want, s)
		}
	}

	winReq := LeaseRequest{
		OrchestratorURL: "http://dev-vm-01.corp.local:5050",
		RunID:           "run-123",
		JobID:           "Build_WinApi",
		Demands:         []string{"os=windows"},
	}
	_, winManifest, err := sp.BuildJobManifest(winReq, "def456", TargetOSFromDemands(winReq.Demands))
	if err != nil {
		t.Fatal(err)
	}
	wb, _ := json.Marshal(winManifest)
	ws := string(wb)
	for _, want := range []string{
		`"mcr.microsoft.com/dotnet/sdk:10.0-nanoserver-ltsc2022"`,
		`"myacr.azurecr.io/deskci-agent-init-win:v0.4.8"`,
		`"C:\\deskci\\deskci.exe"`,
		`"kubernetes.io/os":"windows"`,
	} {
		if !strings.Contains(ws, want) {
			t.Fatalf("windows manifest missing %s:\n%s", want, ws)
		}
	}
}

func TestHandleLeaseSpawnsK8sJob(t *testing.T) {
	var createdJob map[string]any
	mockK8s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/jobs"):
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/jobs"):
			_ = json.NewDecoder(r.Body).Decode(&createdJob)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(createdJob)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockK8s.Close()

	sp, err := NewK8sSpawner(K8sConfig{
		Enabled:        true,
		APIServer:      mockK8s.URL,
		Namespace:      "deskci",
		Token:          "fake-sa-token",
		LinuxInitImage: "myacr.azurecr.io/deskci-broker:v0.4.8",
		MaxJobs:        5,
	})
	if err != nil {
		t.Fatal(err)
	}

	srv := NewServer("tok")
	srv.SetK8sSpawner(sp)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	body := bytes.NewBufferString(`{"orchestratorUrl":"http://dev-vm:5050","runId":"r1","jobId":"j1","demands":["os=linux"]}`)
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/broker/lease", body)
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from lease, got %d", resp.StatusCode)
	}
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if out["kind"] != "k8s-job" || out["os"] != "linux" {
		t.Fatalf("unexpected lease response: %+v", out)
	}
	if createdJob == nil {
		t.Fatalf("expected mock k8s API to receive Job POST")
	}
}

func TestDownloadAgentBinariesAndVanillaInitContainer(t *testing.T) {
	dir := t.TempDir()
	linBin := dir + "/deskci-linux-amd64"
	winBin := dir + "/deskci-windows-amd64.exe"
	if err := writeTestFile(linBin, "fake-linux-elf"); err != nil {
		t.Fatal(err)
	}
	if err := writeTestFile(winBin, "fake-windows-pe"); err != nil {
		t.Fatal(err)
	}

	srv := NewServer("tok")
	srv.SetAgentBinaries(linBin, winBin)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Linux binary download
	reqL, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/broker/agent/linux/amd64", nil)
	reqL.Header.Set("Authorization", "Bearer tok")
	respL, err := http.DefaultClient.Do(reqL)
	if err != nil || respL.StatusCode != http.StatusOK {
		t.Fatalf("linux download failed: err=%v resp=%v", err, respL)
	}
	respL.Body.Close()

	// Windows binary download
	reqW, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/broker/agent/windows/amd64", nil)
	reqW.Header.Set("Authorization", "Bearer tok")
	respW, err := http.DefaultClient.Do(reqW)
	if err != nil || respW.StatusCode != http.StatusOK {
		t.Fatalf("windows download failed: err=%v resp=%v", err, respW)
	}
	respW.Body.Close()

	// Vanilla initContainer manifests (no custom init images)
	sp, err := NewK8sSpawner(K8sConfig{
		Enabled:           true,
		Namespace:         "deskci",
		BrokerURL:         "http://deskci-broker.deskci.svc:5060",
		BrokerTokenSecret: "deskci-broker-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, linMan, err := sp.BuildJobManifest(LeaseRequest{OrchestratorURL: "http://vm114:5050", RunID: "r1", JobID: "j1"}, "l1", "linux")
	if err != nil {
		t.Fatal(err)
	}
	lb, _ := json.Marshal(linMan)
	ls := string(lb)
	for _, want := range []string{
		"/api/broker/agent/linux/amd64",
		`"deskci-broker-secret"`,
		`"deskci-work"`,
		`"--work-dir","/work"`,
		`curl -fsSL`,
	} {
		if !strings.Contains(ls, want) {
			t.Fatalf("vanilla linux manifest missing %s:\n%s", want, ls)
		}
	}

	_, winMan, err := sp.BuildJobManifest(LeaseRequest{OrchestratorURL: "http://vm114:5050", RunID: "r1", JobID: "j2"}, "w1", "windows")
	if err != nil {
		t.Fatal(err)
	}
	wb, _ := json.Marshal(winMan)
	ws := string(wb)
	for _, want := range []string{
		"/api/broker/agent/windows/amd64",
		`"deskci-broker-secret"`,
		`"deskci-work"`,
		`"--work-dir","C:\\work"`,
		`Invoke-WebRequest`,
	} {
		if !strings.Contains(ws, want) {
			t.Fatalf("vanilla windows manifest missing %s:\n%s", want, ws)
		}
	}
}

func writeTestFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o755)
}

func TestK8sSpawnerAtomicCapacityExcludesCompletedAndCountsPending(t *testing.T) {
	var items []map[string]any
	mockK8s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/jobs"):
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/jobs"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			// Newly created Job starts pending (active=0, succeeded=0, failed=0)
			items = append(items, map[string]any{"status": map[string]int{}})
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(body)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockK8s.Close()

	// Seed: 1 active, 1 pending, 5 succeeded, 3 failed -> used capacity MUST be 2 (not 10!)
	items = append(items, map[string]any{"status": map[string]int{"active": 1}})
	items = append(items, map[string]any{"status": map[string]int{}})
	for i := 0; i < 5; i++ {
		items = append(items, map[string]any{"status": map[string]int{"succeeded": 1}})
	}
	for i := 0; i < 3; i++ {
		items = append(items, map[string]any{"status": map[string]int{"failed": 1}})
	}

	sp, err := NewK8sSpawner(K8sConfig{
		Enabled:   true,
		APIServer: mockK8s.URL,
		Namespace: "desk-ci",
		Token:     "tok",
		BrokerURL: "http://deskci-broker:5060",
		MaxJobs:   4,
	})
	if err != nil {
		t.Fatal(err)
	}

	counts, err := sp.ReconcileJobs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if counts.Active != 1 || counts.Pending != 1 || counts.Succeeded != 5 || counts.Failed != 3 || counts.Used != 2 {
		t.Fatalf("unexpected counts: %+v", counts)
	}

	// Fire 8 concurrent SpawnJob calls with 2 slots remaining (max=4, used=2):
	// strictly 2 MUST succeed and 6 MUST be rejected (never exceeding 4!).
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func(idx int) {
			_, _, err := sp.SpawnJob(t.Context(), LeaseRequest{
				OrchestratorURL: "http://vm:5050",
				RunID:           "r1",
				JobID:           "j1",
				Demands:         []string{"os=linux"},
			}, "lease-"+string(rune('a'+idx)))
			results <- err
		}(i)
	}
	okCount, errCount := 0, 0
	for i := 0; i < 8; i++ {
		if <-results == nil {
			okCount++
		} else {
			errCount++
		}
	}
	if okCount != 2 || errCount != 6 {
		t.Fatalf("expected strictly 2 succeeded / 6 rejected, got ok=%d err=%d", okCount, errCount)
	}
}
