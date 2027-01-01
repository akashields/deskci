package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInitConfigLoadSaveAndTestTLS(t *testing.T) {
	dir := t.TempDir()
	h := NewInitConfigHandler(dir)
	ts := httptest.NewServer(h)
	defer ts.Close()

	// 1. Load on empty folder reports exists=false
	reqLoad, _ := json.Marshal(map[string]string{"dir": dir})
	resp, err := http.Post(ts.URL+"/api/init-config/load", "application/json", bytes.NewReader(reqLoad))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("load failed: err=%v resp=%v", err, resp)
	}
	var loaded initConfigLoadResponse
	_ = json.NewDecoder(resp.Body).Decode(&loaded)
	resp.Body.Close()
	if loaded.Exists {
		t.Fatalf("expected exists=false on empty dir, got %+v", loaded)
	}

	// 2. Save valid deskci.config.yml
	sampleYAML := "stdoutLog: logs/stdout.log\nserver:\n  listen: 0.0.0.0:5050\n"
	reqSave, _ := json.Marshal(map[string]any{"dir": dir, "content": sampleYAML, "overwrite": false})
	respS, err := http.Post(ts.URL+"/api/init-config/save", "application/json", bytes.NewReader(reqSave))
	if err != nil || respS.StatusCode != http.StatusOK {
		t.Fatalf("save failed: err=%v resp=%v", err, respS)
	}
	respS.Body.Close()

	// 3. Second save without overwrite returns 409 Conflict
	respConflict, err := http.Post(ts.URL+"/api/init-config/save", "application/json", bytes.NewReader(reqSave))
	if err != nil || respConflict.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict without overwrite, got err=%v status=%d", err, respConflict.StatusCode)
	}
	respConflict.Body.Close()

	// 4. Load now returns exists=true and parsed config
	resp2, _ := http.Post(ts.URL+"/api/init-config/load", "application/json", bytes.NewReader(reqLoad))
	var loaded2 initConfigLoadResponse
	_ = json.NewDecoder(resp2.Body).Decode(&loaded2)
	resp2.Body.Close()
	if !loaded2.Exists || loaded2.Config == nil || loaded2.Config.Server.Listen != "0.0.0.0:5050" {
		t.Fatalf("expected loaded server.listen=0.0.0.0:5050, got %+v", loaded2)
	}
	if _, err := os.Stat(filepath.Join(dir, "deskci.config.yml")); err != nil {
		t.Fatalf("expected deskci.config.yml on disk: %v", err)
	}

	// 5. Test TLS with missing PFX returns ok=false with readable error
	reqTLS, _ := json.Marshal(map[string]string{"baseDir": dir, "pfxFile": "missing.pfx", "pfxPassword": "secret"})
	respTLS, err := http.Post(ts.URL+"/api/init-config/test-tls", "application/json", bytes.NewReader(reqTLS))
	if err != nil || respTLS.StatusCode != http.StatusOK {
		t.Fatalf("test-tls failed: err=%v resp=%v", err, respTLS)
	}
	var tlsRes initConfigTestTLSResponse
	_ = json.NewDecoder(respTLS.Body).Decode(&tlsRes)
	respTLS.Body.Close()
	if tlsRes.OK || !strings.Contains(tlsRes.Message, "missing.pfx") {
		t.Fatalf("expected clear missing PFX error, got %+v", tlsRes)
	}
}
