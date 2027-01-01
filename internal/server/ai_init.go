package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

type aiTemplateFile struct {
	RelPath string
	Content string
}

var aiStarterFiles = []aiTemplateFile{
	{
		RelPath: ".github/copilot-instructions.md",
		Content: `# DeskCI Pipelines Workspace Instructions

This folder holds DeskCI build pipelines (` + "`deskci.yml`" + `, ` + "`pipelines/*.yml`" + `, ` + "`templates/*.yml`" + `).

## Key Rules
- Always validate changes with ` + "`deskci validate -f deskci.yml`" + ` (or MCP tool ` + "`deskci_validate_pipeline`" + `).
- Prefer fine-grained job-level ` + "`dependsOn:`" + ` across stages for maximum parallelism.
- Use ` + "`locks:`" + ` for jobs sharing the same ` + "`.csproj`/`.vbproj`" + ` (` + "`bin/`/`obj/`" + `).
- Default ` + "`sources: local`" + `; use ` + "`sources: sync`" + ` with explicit ` + "`syncPaths:`" + ` for remote/Kubernetes agents.
- Never embed PATs or secrets in YAML or scripts; use the orchestrator's NuGet V3 feed (` + "`DESKCI_NUGET_CONFIG`" + `) and npm proxy (` + "`DESKCI_NPM_PROXY_URL`" + `).

## Routing (Read Only What You Need)
- Live MCP server: ` + "`POST http://127.0.0.1:5050/mcp`" + ` (` + "`deskci_get_syntax_guide`" + `, ` + "`deskci_get_schema`" + `, ` + "`deskci_scan_dotnet_workspace`" + `)
- Pipeline YAML rules: ` + "`.github/instructions/pipeline-yaml.instructions.md`" + `
- Templates & Matrix rules: ` + "`.github/instructions/templates-matrix.instructions.md`" + `
- Startup config / Services / TLS: ` + "`.github/instructions/config.instructions.md`" + `
`,
	},
	{
		RelPath: "CLAUDE.md",
		Content: `# CLAUDE.md

See ` + "`.github/copilot-instructions.md`" + ` for workspace rules, validation commands, and the live DeskCI MCP server (` + "`http://127.0.0.1:5050/mcp`" + `).
Read topic instructions under ` + "`.github/instructions/`" + ` only when editing matching files.
`,
	},
	{
		RelPath: ".github/instructions/pipeline-yaml.instructions.md",
		Content: `---
applyTo: "**/deskci.yml,**/pipelines/**/*.yml"
---
# Pipeline YAML Instructions

- Keep 4-5 logical ` + "`stages:`" + ` for readability; put explicit job-level ` + "`dependsOn:`" + ` so branches run as soon as upstream jobs pass.
- Route Windows-only legacy builds (` + "`.NET Framework`" + `, BizTalk, WebForms) with ` + "`demands: [os=windows]`" + `.
- Use ` + "`exclusive: true`" + ` on ` + "`cake:`" + ` steps so DeskCI owns DAG scheduling.
- Restore NuGet using ` + "`--configfile $env:DESKCI_NUGET_CONFIG`" + ` (or ` + "`$DESKCI_NUGET_CONFIG`" + ` in bash).
- Validate with ` + "`deskci validate -f deskci.yml`" + ` after every edit.
`,
	},
	{
		RelPath: ".github/instructions/templates-matrix.instructions.md",
		Content: `---
applyTo: "**/templates/**/*.yml"
---
# Templates & Matrix Instructions

- Use compile-time ` + "`${{ parameters.<key> }}`" + ` for job IDs, ` + "`dependsOn`" + `, ` + "`locks`" + `, ` + "`demands`" + `, and conditions.
- When ` + "`${{ parameters.dependsOn }}`" + ` or ` + "`${{ parameters.locks }}`" + ` is the entire YAML scalar value, DeskCI preserves its list type automatically.
- Use run-time ` + "`$(VarName)`" + ` for build numbers (` + "`$(Build.BuildNumber)`" + `) and artifact paths (` + "`$(DeskCI.PackagesDir)`" + `, ` + "`$(DeskCI.PublishDir)`" + `).
`,
	},
	{
		RelPath: ".github/instructions/config.instructions.md",
		Content: `---
applyTo: "**/deskci.config.yml"
---
# Startup Configuration Instructions (` + "`deskci.config.yml`" + `)

- Precedence: CLI flags > ` + "`deskci.config.yml`" + ` > environment variables > built-in defaults.
- ` + "`deskci.yml`" + ` is reserved for pipelines; ` + "`deskci.config.yml`" + ` configures ` + "`agent:`" + `, ` + "`server:`" + `, ` + "`up:`" + `, ` + "`broker:`" + `, ` + "`tls:`" + `, and global ` + "`nugetFeeds:`" + `.
- Use ` + "`stdoutLog`" + ` / ` + "`stderrLog`" + ` for NSSM-style log capture.
`,
	},
	{
		RelPath: ".github/prompts/author-pipeline.prompt.md",
		Content: `---
description: Author or update a DeskCI pipeline from a .NET workspace
---
1. Use MCP tool ` + "`deskci_scan_dotnet_workspace`" + ` (if available) to inspect solutions, projects, and shared-project lock candidates.
2. Group logical layers into stages, add explicit job-level ` + "`dependsOn:`" + `, and add ` + "`locks:`" + ` for shared projects.
3. Save changes and run ` + "`deskci validate -f deskci.yml`" + ` (or ` + "`deskci_validate_pipeline`" + `).
`,
	},
	{
		RelPath: ".github/prompts/debug-run.prompt.md",
		Content: `---
description: Triage a failed DeskCI build run
---
1. Separate capacity/lease failures (broker limit, disconnect, lease timeout) from real build/source-sync failures.
2. Inspect the step with exit code 1 and read the first real compile/restore error.
3. Check ` + "`syncPaths:`" + `, ` + "`nugetFeeds:`" + `, SDK version, OS demands, and npm auth (` + "`vsts-npm-auth`" + ` / Settings Test Connection).
`,
	},
	{
		RelPath: ".github/prompts/analyze-deskci-dir.prompt.md",
		Content: `---
description: Audit the .deskci pipelines directory for stray or unreferenced files
---
1. Call ` + "`GET /api/pipelines/analyze`" + ` (read-only).
2. Report files grouped as ` + "`active-yaml`" + `, ` + "`referenced-asset`" + `, or ` + "`stray`" + `.
3. Never delete files automatically without explicit user approval.
`,
	},
	{
		RelPath: "deskci.code-workspace",
		Content: `{
  "folders": [
    {
      "name": "DeskCI Pipelines",
      "path": "."
    }
  ],
  "settings": {
    "files.exclude": {
      "**/logs": true,
      "**/artifacts": true,
      "**/*.db": true,
      "**/*.db-shm": true,
      "**/*.db-wal": true
    },
    "yaml.schemas": {
      "http://127.0.0.1:5050/api/schema": [
        "**/deskci.yml",
        "**/pipelines/**/*.yml",
        "**/templates/**/*.yml"
      ]
    },
    "github.copilot.chat.codeGeneration.useInstructionFiles": true,
    "editor.tabSize": 2,
    "editor.insertSpaces": true
  },
  "extensions": {
    "recommendations": [
      "redhat.vscode-yaml",
      "github.copilot",
      "github.copilot-chat",
      "ms-dotnettools.csdevkit",
      "ms-azuretools.vscode-docker",
      "ms-vscode.powershell"
    ]
  }
}
`,
	},
	{
		RelPath: ".vscode/extensions.json",
		Content: `{
  "recommendations": [
    "redhat.vscode-yaml",
    "github.copilot",
    "github.copilot-chat",
    "ms-dotnettools.csdevkit",
    "ms-azuretools.vscode-docker",
    "ms-vscode.powershell"
  ]
}
`,
	},
	{
		RelPath: ".agents/README.md",
		Content: `# Tool-Agnostic AI Workspace Files

- **GitHub Copilot:** ` + "`.github/copilot-instructions.md`" + `, ` + "`.github/instructions/`" + `, ` + "`.github/prompts/`" + `
- **Claude Code:** ` + "`CLAUDE.md`" + `
- **VS Code Workspace:** ` + "`deskci.code-workspace`" + ` (configured with live DeskCI JSON Schema validation)
- **Live MCP Endpoint:** ` + "`http://127.0.0.1:5050/mcp`" + `
`,
	},
}

// buildWorkspaceJSON generates a dynamic deskci.code-workspace tailored to the
// running orchestrator's actual pipelines root and registered pipeline directories
// (zero hardcoded drive letters or paths).
func (s *Server) buildWorkspaceJSON(targetRoot string) []byte {
	type wsFolder struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	folders := []wsFolder{
		{Name: "DeskCI Config & AI Instructions", Path: "."},
	}
	seen := map[string]bool{
		strings.ToLower(filepath.Clean(targetRoot)): true,
	}
	addDir := func(name, dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		abs, err := filepath.Abs(dir)
		if err != nil {
			abs = dir
		}
		key := strings.ToLower(filepath.Clean(abs))
		if seen[key] {
			return
		}
		seen[key] = true
		folders = append(folders, wsFolder{Name: name, Path: filepath.ToSlash(abs)})
	}

	if pRoot := strings.TrimSpace(s.engine.PipelinesStorageRoot()); pRoot != "" {
		addDir("DeskCI Pipelines Root", pRoot)
	}
	if recs, err := s.store.ListPipelineRecords(); err == nil {
		for _, rec := range recs {
			addDir(rec.Name+" (Pipelines)", rec.PipelinesDir)
			addDir(rec.Name+" (Source)", rec.WorkspaceDir)
		}
	}

	ws := map[string]any{
		"folders": folders,
		"settings": map[string]any{
			"files.exclude": map[string]bool{
				"**/logs":      true,
				"**/artifacts": true,
				"**/*.db":      true,
				"**/*.db-shm":  true,
				"**/*.db-wal":  true,
			},
			"yaml.schemas": map[string][]string{
				"http://127.0.0.1:5050/api/schema": {
					"**/deskci.yml",
					"**/deskci.yaml",
					"**/pipelines/**/*.yml",
					"**/pipelines/**/*.yaml",
					"**/templates/**/*.yml",
					"**/templates/**/*.yaml",
				},
			},
			"github.copilot.chat.codeGeneration.useInstructionFiles": true,
			"editor.tabSize":      2,
			"editor.insertSpaces": true,
		},
		"extensions": map[string][]string{
			"recommendations": {
				"redhat.vscode-yaml",
				"github.copilot",
				"github.copilot-chat",
				"ms-dotnettools.csdevkit",
				"ms-azuretools.vscode-docker",
				"ms-vscode.powershell",
			},
		},
	}
	b, _ := json.MarshalIndent(ws, "", "  ")
	return append(b, '\n')
}

// handleInitAIWorkspace scaffolds lean, progressive-disclosure AI instructions
// (.github/, CLAUDE.md, .agents/, deskci.code-workspace) into the orchestrator's
// Git/pipelines root so users can open that folder in VS Code with Copilot,
// Claude Code, or Antigravity.
func (s *Server) handleInitAIWorkspace(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TargetDir string `json:"targetDir"`
		Force     bool   `json:"force"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	targetRoot := strings.TrimSpace(req.TargetDir)
	if targetRoot == "" {
		targetRoot = s.git.RootDir()
	}
	if targetRoot == "" {
		targetRoot = s.store.DataDir()
	}
	if err := os.MkdirAll(targetRoot, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	created := []string{}
	skipped := []string{}
	for _, tf := range aiStarterFiles {
		full := filepath.Join(targetRoot, filepath.FromSlash(tf.RelPath))
		if !req.Force {
			if _, err := os.Stat(full); err == nil {
				skipped = append(skipped, tf.RelPath)
				continue
			}
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		content := []byte(tf.Content)
		if tf.RelPath == "deskci.code-workspace" {
			content = s.buildWorkspaceJSON(targetRoot)
		}
		if err := os.WriteFile(full, content, 0o644); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		created = append(created, tf.RelPath)
	}

	if len(created) > 0 {
		_, _, _ = s.git.Commit("Initialize AI workspace instructions", "")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"targetDir": targetRoot,
		"created":   created,
		"skipped":   skipped,
	})
}
