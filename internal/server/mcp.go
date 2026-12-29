package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/akashields/deskci/internal/pipeline"
	"github.com/akashields/deskci/internal/scanner"
	"github.com/akashields/deskci/internal/scheduler"
)

// Streamable HTTP MCP (JSON-RPC 2.0, spec 2025-03-26) served directly at POST /mcp
// inside the running DeskCI server — zero extra processes required!

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id,omitempty"`
	Result  any       `json:"result,omitempty"`
	Error   *mcpError `json:"error,omitempty"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (s *Server) registerMCPRoutes() {
	s.mux.HandleFunc("POST /mcp", s.handleMCP)
	s.mux.HandleFunc("POST /api/mcp", s.handleMCP)
	s.mux.HandleFunc("DELETE /mcp", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	s.mux.HandleFunc("GET /mcp", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"name":            "deskci",
			"protocol":        "MCP Streamable HTTP (2025-03-26)",
			"endpoint":        "/mcp",
			"pipelinesDir":    s.engine.DefaultPipelinesDir(),
			"workspace":       s.engine.DefaultWorkspaceDir(),
			"pipelineFile":    s.engine.DefaultPipelineFile(),
			"instructionsUrl": "/llms.txt",
		})
	})
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	var req mcpRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusOK, mcpResponse{
			JSONRPC: "2.0",
			Error:   &mcpError{Code: -32700, Message: "parse error: " + err.Error()},
		})
		return
	}

	// JSON-RPC notifications (no id) require 202 Accepted with empty body
	if req.ID == nil && strings.HasPrefix(req.Method, "notifications/") {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	resp := mcpResponse{JSONRPC: "2.0", ID: req.ID}

	switch req.Method {
	case "initialize":
		resp.Result = map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities": map[string]any{
				"tools":     map[string]any{},
				"resources": map[string]any{},
			},
			"serverInfo": map[string]any{
				"name":    "deskci",
				"version": "0.1.0",
			},
			"instructions": "DeskCI is a local distributed build orchestrator. Call deskci_get_syntax_guide or read resource deskci://docs/yaml-reference before authoring deskci.yml. Use deskci_scan_dotnet_workspace to inspect .sln/.slnx/.csproj/.vbproj/.btproj and .cake files, and always validate edits with deskci_validate_pipeline.",
		}

	case "ping":
		resp.Result = map[string]any{}

	case "resources/list":
		resp.Result = map[string]any{
			"resources": []map[string]any{
				{
					"uri":         "deskci://docs/yaml-reference",
					"name":        "DeskCI YAML Pipeline Reference & AI Authoring Guide",
					"description": "Complete YAML syntax, stages/jobs/steps, templates/matrices, locks, built-in variables, Cake targets, and best practices.",
					"mimeType":    "text/markdown",
				},
				{
					"uri":         "deskci://schema",
					"name":        "DeskCI Pipeline JSON Schema",
					"description": "Canonical JSON Schema for deskci.yml, included stage files, and templates.",
					"mimeType":    "application/schema+json",
				},
			},
		}

	case "resources/read":
		var p struct {
			URI string `json:"uri"`
		}
		_ = json.Unmarshal(req.Params, &p)
		switch p.URI {
		case "deskci://docs/yaml-reference":
			resp.Result = map[string]any{
				"contents": []map[string]any{{
					"uri":      p.URI,
					"mimeType": "text/markdown",
					"text":     string(DeskCIDocsMarkdown),
				}},
			}
		case "deskci://schema":
			resp.Result = map[string]any{
				"contents": []map[string]any{{
					"uri":      p.URI,
					"mimeType": "application/schema+json",
					"text":     string(DeskCISchemaJSON),
				}},
			}
		default:
			resp.Error = &mcpError{Code: -32602, Message: "unknown resource URI: " + p.URI}
		}

	case "tools/list":
		resp.Result = map[string]any{"tools": mcpToolDefinitions()}

	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			resp.Error = &mcpError{Code: -32602, Message: "invalid params: " + err.Error()}
			break
		}
		text, isErr := s.executeMCPTool(p.Name, p.Arguments)
		resp.Result = map[string]any{
			"content": []map[string]any{{
				"type": "text",
				"text": text,
			}},
			"isError": isErr,
		}

	default:
		resp.Error = &mcpError{Code: -32601, Message: "method not found: " + req.Method}
	}

	writeJSON(w, http.StatusOK, resp)
}

func mcpToolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name":        "deskci_get_syntax_guide",
			"description": "Returns the complete DeskCI YAML syntax reference and AI authoring guide (stages, jobs, steps, Cake targets, templates/matrices, locks, built-in variables, and ##vso commands).",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "deskci_get_schema",
			"description": "Returns the canonical JSON Schema for deskci.yml.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "deskci_list_pipelines",
			"description": "Lists all registered pipelines in DeskCI (e.g. Dev, Main, Hotfix, other projects) along with their YAML storage path, source code workspaceDir, variable overrides, and active pipeline ID.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "deskci_scan_dotnet_workspace",
			"description": "Scans a DeskCI pipeline's source code workspace for .sln, .slnx, .csproj, .vbproj, .btproj, and *.cake files. Extracts ProjectReferences, internal 1.0.0-* PackageReferences, Cake Task() targets, and detects shared projects appearing in multiple solutions (recommended for DeskCI locks:).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"pipelineId":  map[string]any{"type": "string", "description": "Optional pipeline ID or slug (defaults to active pipeline)."},
					"subdir":      map[string]any{"type": "string", "description": "Optional relative subdirectory to scan."},
					"filter":      map[string]any{"type": "string", "description": "Optional case-insensitive substring filter on solution/project names or paths."},
					"maxProjects": map[string]any{"type": "integer", "description": "Maximum projects to return (default 250)."},
				},
			},
		},
		{
			"name":        "deskci_list_pipeline_files",
			"description": "Lists all YAML pipeline files (deskci.yml, included pipelines/*.yml, and templates/*.yml) for a pipeline.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"pipelineId": map[string]any{"type": "string", "description": "Optional pipeline ID or slug (defaults to active pipeline)."},
				},
			},
		},
		{
			"name":        "deskci_read_pipeline_file",
			"description": "Reads the contents of a YAML pipeline file relative to the pipeline's storage folder.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"path"},
				"properties": map[string]any{
					"pipelineId": map[string]any{"type": "string", "description": "Optional pipeline ID or slug."},
					"path":       map[string]any{"type": "string", "description": "Relative path, e.g. 'deskci.yml' or 'pipelines/domains.yml'."},
				},
			},
		},
		{
			"name":        "deskci_validate_pipeline",
			"description": "Validates the full DeskCI pipeline (including includes, templates, matrices, locks, and DAG cycle detection). Optionally pass path + content to validate an unsaved draft in memory before writing.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"pipelineId": map[string]any{"type": "string", "description": "Optional pipeline ID or slug."},
					"path":       map[string]any{"type": "string", "description": "Optional relative path of an unsaved draft file to override in memory."},
					"content":    map[string]any{"type": "string", "description": "Unsaved YAML content for 'path'."},
				},
			},
		},
		{
			"name":        "deskci_write_pipeline_file",
			"description": "Creates or updates a .yml/.yaml pipeline file inside the pipeline's storage folder, auto-commits to DeskCI Git history, and returns the full-pipeline validation result.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"path", "content"},
				"properties": map[string]any{
					"pipelineId":    map[string]any{"type": "string", "description": "Optional pipeline ID or slug."},
					"path":          map[string]any{"type": "string", "description": "Relative .yml/.yaml path inside pipeline storage."},
					"content":       map[string]any{"type": "string", "description": "Full YAML file contents to write."},
					"commitMessage": map[string]any{"type": "string", "description": "Optional Git commit message for pipeline revision history."},
				},
			},
		},
		{
			"name":        "deskci_list_history",
			"description": "Lists Git revision history commits for DeskCI pipeline YAML configurations (optionally filtered by pipelineId).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"pipelineId": map[string]any{"type": "string", "description": "Optional pipeline ID or slug."},
					"limit":      map[string]any{"type": "integer", "description": "Max commits to return (default 25)."},
				},
			},
		},
		{
			"name":        "deskci_get_status",
			"description": "Returns connected DeskCI agents (OS, slots, tags, capabilities), active resource locks, and the 10 most recent build runs with pass/fail/skip counts.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "deskci_configure_paths",
			"description": "Configures where DeskCI stores pipeline YAML files (pipelinesDir), the root pipelineFile, and/or the source code workspaceDir. Persists across restarts.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"pipelinesDir": map[string]any{"type": "string", "description": "Directory storing deskci.yml, pipelines/*.yml, and templates/*.yml."},
					"pipelineFile": map[string]any{"type": "string", "description": "Optional root pipeline YAML filename or full path."},
					"workspaceDir": map[string]any{"type": "string", "description": "Source code workspace root where builds execute."},
				},
			},
		},
		{
			"name":        "deskci_trigger_run",
			"description": "Triggers a DeskCI pipeline build against the running server (supports pipelineId, scoped --target / --from runs, and parameter overrides).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"pipelineId": map[string]any{"type": "string", "description": "Optional pipeline ID or slug (defaults to active pipeline)."},
					"targets":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Build only these target jobs/stages and their dependencies."},
					"from":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Build starting from these jobs/stages and downstream dependents."},
					"params":     map[string]any{"type": "object", "description": "Parameter overrides (key/value)."},
					"failFast":   map[string]any{"type": "boolean", "description": "Cancel remaining jobs on first failure."},
				},
			},
		},
	}
}

func (s *Server) executeMCPTool(name string, args map[string]any) (string, bool) {
	if args == nil {
		args = map[string]any{}
	}
	strArg := func(k string) string {
		if v, ok := args[k]; ok && v != nil {
			return fmt.Sprint(v)
		}
		return ""
	}
	intArg := func(k string) int {
		if v, ok := args[k]; ok {
			if f, ok := v.(float64); ok {
				return int(f)
			}
		}
		return 0
	}
	strSliceArg := func(k string) []string {
		raw, ok := args[k].([]any)
		if !ok {
			return nil
		}
		out := make([]string, 0, len(raw))
		for _, item := range raw {
			if s := strings.TrimSpace(fmt.Sprint(item)); s != "" {
				out = append(out, s)
			}
		}
		return out
	}

	switch name {
	case "deskci_get_syntax_guide":
		return string(DeskCIDocsMarkdown), false

	case "deskci_get_schema":
		return string(DeskCISchemaJSON), false

	case "deskci_list_pipelines":
		list, _ := s.store.ListPipelineRecords()
		b, _ := json.MarshalIndent(map[string]any{
			"activePipelineId": s.engine.ActivePipelineID(),
			"pipelinesRoot":    s.engine.PipelinesStorageRoot(),
			"pipelines":        list,
		}, "", "  ")
		return string(b), false

	case "deskci_scan_dotnet_workspace":
		_, _, ws, _, _, err := s.engine.ResolvePipelineContext(strArg("pipelineId"))
		if err != nil {
			return err.Error(), true
		}
		if ws == "" {
			return "No workspace directory is configured on this DeskCI pipeline.", true
		}
		res, err := scanner.ScanWorkspace(ws, strArg("subdir"), strArg("filter"), intArg("maxProjects"))
		if err != nil {
			return "Scan failed: " + err.Error(), true
		}
		b, _ := json.MarshalIndent(res, "", "  ")
		return string(b), false

	case "deskci_list_pipeline_files":
		files := s.collectEditorFilesFor(strArg("pipelineId"))
		b, _ := json.MarshalIndent(files, "", "  ")
		return string(b), false

	case "deskci_read_pipeline_file":
		full, err := s.resolvePipelineFileFor(strArg("pipelineId"), strArg("path"))
		if err != nil {
			return err.Error(), true
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return err.Error(), true
		}
		return string(data), false

	case "deskci_validate_pipeline":
		pID := strArg("pipelineId")
		_, rootFile, _, _, _, err := s.engine.ResolvePipelineContext(pID)
		if err != nil || rootFile == "" {
			return "No root deskci.yml configured.", true
		}
		overrides := map[string][]byte{}
		if p := strArg("path"); p != "" {
			full, err := s.resolvePipelineFileFor(pID, p)
			if err != nil {
				return err.Error(), true
			}
			overrides[full] = []byte(strArg("content"))
		}
		p, err := pipeline.LoadWithOverrides(rootFile, nil, overrides)
		if err != nil {
			b, _ := json.MarshalIndent(map[string]any{"valid": false, "error": err.Error()}, "", "  ")
			return string(b), true
		}
		b, _ := json.MarshalIndent(map[string]any{
			"valid":        true,
			"pipelineName": p.Name,
			"stages":       len(p.Stages),
			"jobs":         len(p.Jobs),
			"locks":        p.Locks,
			"order":        p.Order,
		}, "", "  ")
		return string(b), false

	case "deskci_write_pipeline_file":
		pID := strArg("pipelineId")
		rel := strArg("path")
		content := strArg("content")
		full, err := s.resolvePipelineFileFor(pID, rel)
		if err != nil {
			return err.Error(), true
		}
		ext := strings.ToLower(filepath.Ext(full))
		if ext != ".yml" && ext != ".yaml" {
			return "deskci_write_pipeline_file only writes .yml/.yaml files", true
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err.Error(), true
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			return err.Error(), true
		}
		pDir, rf, _, _, rec, _ := s.engine.ResolvePipelineContext(pID)
		cmsg := strArg("commitMessage")
		if cmsg == "" {
			if rec != nil {
				cmsg = fmt.Sprintf("MCP: Update %s in %s", filepath.ToSlash(rel), rec.Name)
			} else {
				cmsg = fmt.Sprintf("MCP: Update %s", filepath.ToSlash(rel))
			}
		}
		sha, committed, _ := s.git.Commit(cmsg, pDir)
		out := map[string]any{"saved": true, "committed": committed, "commitSha": sha, "path": filepath.ToSlash(rel)}
		if rf != "" {
			if p, verr := pipeline.Load(rf, nil); verr != nil {
				out["valid"] = false
				out["validationError"] = verr.Error()
			} else {
				out["valid"] = true
				out["jobs"] = len(p.Jobs)
				out["stages"] = len(p.Stages)
			}
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		return string(b), false

	case "deskci_list_history":
		targetDir := ""
		if pID := strArg("pipelineId"); pID != "" {
			if rec, err := s.store.GetPipelineRecord(pID); err == nil {
				targetDir = rec.PipelinesDir
			}
		}
		limit := intArg("limit")
		if limit <= 0 {
			limit = 25
		}
		commits, err := s.git.ListCommits(targetDir, limit)
		if err != nil {
			return err.Error(), true
		}
		b, _ := json.MarshalIndent(commits, "", "  ")
		return string(b), false

	case "deskci_get_status":
		agents, _ := s.store.ListAgents()
		runs, _ := s.store.ListRuns(10)
		b, _ := json.MarshalIndent(map[string]any{
			"pipelinesDir": s.engine.DefaultPipelinesDir(),
			"workspace":    s.engine.DefaultWorkspaceDir(),
			"pipelineFile": s.engine.DefaultPipelineFile(),
			"dataDir":      s.store.DataDir(),
			"agents":       agents,
			"locks":        s.engine.LockSnapshots(),
			"recentRuns":   runs,
		}, "", "  ")
		return string(b), false

	case "deskci_configure_paths":
		pDir := strArg("pipelinesDir")
		if pDir != "" {
			if err := os.MkdirAll(pDir, 0o755); err != nil {
				return "cannot create pipelinesDir: " + err.Error(), true
			}
		}
		if err := s.engine.UpdatePaths(pDir, strArg("pipelineFile"), strArg("workspaceDir"), true); err != nil {
			return err.Error(), true
		}
		b, _ := json.MarshalIndent(map[string]any{
			"pipelinesDir": s.engine.DefaultPipelinesDir(),
			"pipelineFile": s.engine.DefaultPipelineFile(),
			"workspaceDir": s.engine.DefaultWorkspaceDir(),
		}, "", "  ")
		return string(b), false

	case "deskci_trigger_run":
		var params map[string]any
		if pm, ok := args["params"].(map[string]any); ok {
			params = pm
		}
		failFast, _ := args["failFast"].(bool)
		run, err := s.engine.StartRun(scheduler.StartRunRequest{
			PipelineID: strArg("pipelineId"),
			Targets:    strSliceArg("targets"),
			From:       strSliceArg("from"),
			Params:     params,
			FailFast:   failFast,
		})
		if err != nil {
			return "Failed to start run: " + err.Error(), true
		}
		b, _ := json.MarshalIndent(run, "", "  ")
		return string(b), false

	default:
		return "unknown tool: " + name, true
	}
}
