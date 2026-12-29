# DeskCI Roadmap

## Completed
- **Milestone 1 (v0.1.0)**: Go orchestrator + outbound WS agents, YAML parser (`include:` / `template:` / `matrix:`), DAG scheduler with atomic `locks:` & `demands:`, Windows Job Objects / POSIX process groups, `##vso[...]` & MSBuild error parsing, SQLite store + flat JSONL logs, Azure DevOps-style `$(Date:...)$(Rev:r)` build numbering, embedded React UI (DAG, Gantt critical path, ANSI logs, Agents & Locks), Editor (Matrix Table, Step Assistant, Live DAG Preview), `deskci.schema.json`, sideloadable `vscode-deskci/` extension, GitHub Actions release workflow.
- **Milestone 2 (v0.2.0)**: Built-in Docs Portal (`/llms.txt` & `/api/docs/markdown`), Streamable HTTP MCP server (`POST /mcp`) + `.NET`/Cake workspace scanner, Multi-Pipeline Registry under `~/.deskci` (per-pipeline `workspaceDir`, variable overrides, Clone), Settings page (`/api/config`), Git revision history (`Save & Commit`, diff, restore/undo, portable `git.exe`), first-class Cake v6 (`Cake.Sdk`) support.
- **Phase 3 (v0.3.0)**: First-class `docker:` (with direct `wslDistro:` execution), `helm:` (with `kubeContext:` guardrail), and `kubectl:` (apply/Kustomize/rollout/idempotent ACR `imagePullSecret`) step types, Settings rows for `dockerExe`/`helmExe`/`kubectlExe`, Step Assistant tabs, VS Code snippets, and portable cross-tool AI setup (`AGENTS.md`, `CLAUDE.md`, `docs/architecture/`, `.agents/`).
- **Phase 4 (v0.3.0)**: Cross-platform agent OS service installer (`deskci agent service install|uninstall|start|stop|restart|status` via `kardianos/service`), `--wsl-distro` companion WSL agent launcher on `deskci up`, and VCS-agnostic content-hash input caching (`inputs:` globs, SQLite `job_cache`, `cached` DAG status, `--no-cache` bypass).

## Future Ideas
- **Remote LAN workspace delta sync** for self-contained modern apps built off-machine.
- **Embedded local NuGet v3 feed** endpoint (`/nuget/v3/index.json`) for remote agents.
- **Web UI cache manager** (inspect & clear `job_cache` entries from Settings).
