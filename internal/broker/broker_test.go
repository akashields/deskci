package broker

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestBrokerRegisterPauseAndLease(t *testing.T) {
	b := NewServer("secret-token")
	srv := httptest.NewServer(b.Handler())
	defer srv.Close()

	// Reject unauthorized request
	res, err := http.Get(srv.URL + "/api/broker/workers")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", res.StatusCode)
	}

	// Connect worker over WebSocket
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/broker/workers/w1/ws?token=secret-token"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial broker ws: %v", err)
	}
	defer conn.Close()

	if err := conn.WriteJSON(WorkerInfo{
		ID:       "w1",
		Name:     "dev-box-2",
		Hostname: "DEVBOX2",
		OS:       "windows",
		Arch:     "amd64",
		Slots:    2,
		Tags:     []string{"dotnet"},
		MaxCPU:   75,
		CPUPct:   20,
	}); err != nil {
		t.Fatal(err)
	}

	// Wait briefly for registration goroutine to record the worker
	var listBody struct {
		Workers []WorkerInfo `json:"workers"`
	}
	for i := 0; i < 25; i++ {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/broker/workers", nil)
		req.Header.Set("Authorization", "Bearer secret-token")
		listResp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		listBody.Workers = nil
		_ = json.NewDecoder(listResp.Body).Decode(&listBody)
		listResp.Body.Close()
		if len(listBody.Workers) == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(listBody.Workers) != 1 {
		t.Fatalf("expected 1 worker, got %d", len(listBody.Workers))
	}

	// Pause worker -> lease should return 503
	pauseReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/broker/workers/w1/pause", bytes.NewBufferString(`{"paused":true,"durationMinutes":60}`))
	pauseReq.Header.Set("Authorization", "Bearer secret-token")
	pResp, _ := http.DefaultClient.Do(pauseReq)
	pResp.Body.Close()

	leaseBody := `{"orchestratorUrl":"http://dev1:5050","runId":"r1","jobId":"App1","demands":["tag=dotnet"]}`
	lReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/broker/lease", bytes.NewBufferString(leaseBody))
	lReq.Header.Set("Authorization", "Bearer secret-token")
	lResp, _ := http.DefaultClient.Do(lReq)
	lResp.Body.Close()
	if lResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when paused, got %d", lResp.StatusCode)
	}

	// Resume worker -> lease succeeds and worker receives ConnectDirective
	resReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/broker/workers/w1/pause", bytes.NewBufferString(`{"paused":false}`))
	resReq.Header.Set("Authorization", "Bearer secret-token")
	rResp, _ := http.DefaultClient.Do(resReq)
	rResp.Body.Close()

	lReq2, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/broker/lease", bytes.NewBufferString(leaseBody))
	lReq2.Header.Set("Authorization", "Bearer secret-token")
	lResp2, _ := http.DefaultClient.Do(lReq2)
	lResp2.Body.Close()
	if lResp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after resume, got %d", lResp2.StatusCode)
	}

	var dir ConnectDirective
	if err := conn.ReadJSON(&dir); err != nil {
		t.Fatalf("read directive: %v", err)
	}
	if dir.OrchestratorURL != "http://dev1:5050" || dir.JobID != "App1" {
		t.Fatalf("unexpected directive: %+v", dir)
	}
}
