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

	"github.com/akashields/deskci/internal/scheduler"
	"github.com/akashields/deskci/internal/store"
)

func TestMCPStreamableHTTP(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, ".deskci"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	pFile := filepath.Join(dir, "deskci.yml")
	yml := "name: MCP Test\nstages:\n  - stage: Build\n    jobs:\n      - job: JobA\n        steps: [{ pwsh: echo ok }]\n"
	if err := os.WriteFile(pFile, []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := scheduler.NewEngine(st, "http://127.0.0.1:5050", pFile, dir)
	srv := New(st, eng)

	callMCP := func(req mcpRequest) mcpResponse {
		body, _ := json.Marshal(req)
		httpReq := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
		httpReq.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httpReq)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var out mcpResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		return out
	}

	// 1. initialize
	initResp := callMCP(mcpRequest{JSONRPC: "2.0", ID: 1, Method: "initialize"})
	if initResp.Error != nil {
		t.Fatalf("initialize error: %+v", initResp.Error)
	}

	// 2. tools/list
	listResp := callMCP(mcpRequest{JSONRPC: "2.0", ID: 2, Method: "tools/list"})
	b, _ := json.Marshal(listResp.Result)
	if !strings.Contains(string(b), "deskci_scan_dotnet_workspace") || !strings.Contains(string(b), "deskci_validate_pipeline") {
		t.Fatalf("expected tools in tools/list, got %s", string(b))
	}

	// 3. tools/call -> deskci_validate_pipeline
	callParams, _ := json.Marshal(map[string]any{"name": "deskci_validate_pipeline", "arguments": map[string]any{}})
	valResp := callMCP(mcpRequest{JSONRPC: "2.0", ID: 3, Method: "tools/call", Params: callParams})
	vb, _ := json.Marshal(valResp.Result)
	if !strings.Contains(string(vb), "MCP Test") {
		t.Fatalf("expected MCP Test in validate result, got %s", string(vb))
	}

	// 4. resources/read -> deskci://docs/yaml-reference
	readParams, _ := json.Marshal(map[string]any{"uri": "deskci://docs/yaml-reference"})
	resResp := callMCP(mcpRequest{JSONRPC: "2.0", ID: 4, Method: "resources/read", Params: readParams})
	rb, _ := json.Marshal(resResp.Result)
	if !strings.Contains(string(rb), "DeskCI YAML Pipeline Reference") {
		t.Fatalf("expected YAML reference markdown in resource read, got %s", string(rb))
	}
}
