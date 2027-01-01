# Built-In MCP Server & AI Tooling

← Back to [Documentation Index](README.md)

Every running DeskCI server (`deskci up` or `deskci server`) automatically exposes a **Streamable HTTP MCP** endpoint at **`/mcp`**—no separate process required!

---

## Client Configuration (VS Code / Cursor / Claude / Antigravity)

Point any HTTP-capable MCP client at your running DeskCI instance:

```json
{
  "mcpServers": {
    "deskci": {
      "type": "http",
      "url": "http://127.0.0.1:5050/mcp"
    }
  }
}
```

---

## Exposed MCP Tools & Resources

| Tool / Resource | Purpose |
| :--- | :--- |
| `deskci_list_pipelines` | Lists all registered pipelines (`Dev`, `Main`, `Hotfix`, other repos), their YAML folders, `workspaceDir` paths, variable overrides, and active pipeline ID. |
| `deskci_get_syntax_guide` | Returns the complete YAML reference guide. |
| `deskci_get_schema` | Returns the canonical JSON Schema for `deskci.yml`. |
| `deskci_scan_dotnet_workspace` | Scans a pipeline's `workspaceDir` (optional `pipelineId`, `subdir`, `filter`) for `.sln`, `.slnx`, `.csproj`, `.vbproj`, `.btproj`, and `*.cake` files; detects `<ProjectReference>`s, `1.0.0-*` internal NuPkgs, Cake targets, and **shared projects across multiple solutions** (lock candidates). |
| `deskci_list_pipeline_files` | Lists `deskci.yml`, `pipelines/*.yml`, and `templates/*.yml` for a pipeline (optional `pipelineId`). |
| `deskci_read_pipeline_file` | Reads a pipeline YAML file (optional `pipelineId`). |
| `deskci_validate_pipeline` | Validates the full pipeline (or an unsaved draft override) with DAG cycle checking (optional `pipelineId`). |
| `deskci_write_pipeline_file` | Saves a `.yml` file inside the pipeline's storage folder, auto-commits to `~/.deskci` Git history, and returns validation status (optional `pipelineId`, `commitMessage`). |
| `deskci_list_history` | Lists Git revision commits for DeskCI pipeline YAML configurations (optional `pipelineId`, `limit`). |
| `deskci_get_status` | Lists connected agents, capability tags, active locks, storage paths, and recent build runs. |
| `deskci_configure_paths` | Updates default `pipelinesDir`, `pipelineFile`, or `workspaceDir` at runtime. |
| `deskci_trigger_run` | Triggers a full or targeted (`--target` / `--from`) build for `pipelineId` (or the active pipeline). |
| `deskci://docs/yaml-reference` | MCP Resource serving the live Markdown syntax reference. |
| `deskci://schema` | MCP Resource serving the live JSON Schema. |

---

## Live Plain-Markdown & Schema Endpoints

- `GET /llms.txt` — Combined Markdown reference for AI assistants
- `GET /api/docs/markdown` — Same combined Markdown reference
- `GET /api/schema` — Canonical `deskci.schema.json`

---

## Related Guides

- [YAML Pipeline Reference](yaml-reference.md)
- [Getting Started & Core Concepts](getting-started.md)
