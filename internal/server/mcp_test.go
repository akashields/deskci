package server

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akashields/deskci/internal/scheduler"
	"github.com/akashields/deskci/internal/store"
)

func writableTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				_ = os.Chmod(p, 0o666)
			}
			return nil
		})
	})
	return dir
}

func TestMCPStreamableHTTP(t *testing.T) {
	dir := writableTempDir(t)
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

	// 5. deskci_configure_paths -> move pipeline storage to a separate directory from source workspace
	sepPipelines := filepath.Join(dir, "external-pipelines")
	cfgParams, _ := json.Marshal(map[string]any{
		"name":      "deskci_configure_paths",
		"arguments": map[string]any{"pipelinesDir": sepPipelines},
	})
	cfgResp := callMCP(mcpRequest{JSONRPC: "2.0", ID: 5, Method: "tools/call", Params: cfgParams})
	if cfgResp.Error != nil {
		t.Fatalf("configure_paths error: %+v", cfgResp.Error)
	}
	if eng.DefaultPipelinesDir() != sepPipelines || eng.DefaultWorkspaceDir() != dir {
		t.Fatalf("expected pipelinesDir=%s workspaceDir=%s, got pipelinesDir=%s workspaceDir=%s",
			sepPipelines, dir, eng.DefaultPipelinesDir(), eng.DefaultWorkspaceDir())
	}

	// Write deskci.yml into the new external pipelines directory via MCP
	writeParams, _ := json.Marshal(map[string]any{
		"name": "deskci_write_pipeline_file",
		"arguments": map[string]any{
			"path":    "deskci.yml",
			"content": "name: External Storage\nstages:\n  - stage: Build\n    jobs:\n      - job: ExtJob\n        steps: [{ pwsh: echo ext }]\n",
		},
	})
	wResp := callMCP(mcpRequest{JSONRPC: "2.0", ID: 6, Method: "tools/call", Params: writeParams})
	wb, _ := json.Marshal(wResp.Result)
	if !strings.Contains(string(wb), `\"valid\": true`) || !strings.Contains(string(wb), `"isError":false`) {
		t.Fatalf("expected valid write into separate pipelinesDir, got %s", string(wb))
	}
	if _, err := os.Stat(filepath.Join(sepPipelines, "deskci.yml")); err != nil {
		t.Fatalf("expected deskci.yml written inside external pipelinesDir: %v", err)
	}
}
