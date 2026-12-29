# DeskCI Roadmap

## Completed
- **Milestone 1 (v0.1.0)**: Go orchestrator + outbound WS agents, YAML parser (`include:` / `template:` / `matrix:`), DAG scheduler with atomic `locks:` & `demands:`, Windows Job Objects / POSIX process groups, `##vso[...]` & MSBuild error parsing, SQLite store + flat JSONL logs, Azure DevOps-style `$(Date:...)$(Rev:r)` build numbering, embedded React UI (DAG, Gantt critical path, ANSI logs, Agents & Locks), Editor (Matrix Table, Step Assistant, Live DAG Preview), `deskci.schema.json`, sideloadable `vscode-deskci/` extension, GitHub Actions release workflow.
- **Milestone 2 (v0.2.0)**: Built-in Docs Portal (`/llms.txt` & `/api/docs/markdown`), Streamable HTTP MCP server (`POST /mcp`) + `.NET`/Cake workspace scanner, Multi-Pipeline Registry under `~/.deskci` (per-pipeline `workspaceDir`, variable overrides, Clone), Settings page (`/api/config`), Git revision history (`Save & Commit`, diff, restore/undo, portable `git.exe`), first-class Cake v6 (`Cake.Sdk`) support.

## Phase 3 — Containers, Kubernetes & Tooling Paths *(In Progress)*
- **Settings entries** for external CLIs (auto-detected on `PATH`, overridable for portable installs):
  - `dockerExe` (`DESKCI_DOCKER_EXE`)
  - `helmExe` (`DESKCI_HELM_EXE`)
  - `kubectlExe` (`DESKCI_KUBECTL_EXE`)
- **First-class step types** (YAML schema, `internal/runner`, Step Assistant, VS Code snippets, Docs):
  - `docker:` — `build` (with `dockerfile`, `context`, `tags`, `buildArgs`, `target`, `noCache`, `push`, optional `wslDistro` to execute inside WSL without requiring a separate manual agent!) and `push`.
  - `helm:` — `upgrade` / `install` / `template` / `lint` with `release`, `chart`, `namespace`, `createNamespace`, `valuesFiles`, `set`, `wait`, `atomic`, `timeout`, and **`kubeContext` guardrail**.
  - `kubectl:` — `apply` (files or `kustomize: true`), `delete`, `rollout` (restart/status), `createSecret` (generic or `docker-registry` imagePullSecret for ACR), or raw `args:`, all honoring **`kubeContext` guardrail**.
- **Optional `--wsl-distro <name>` helper on `deskci up`** (future follow-up) to auto-start a single `deskci-linux-amd64` agent inside WSL2.

## Phase 4 — Scale, Services & Caching
- **Windows Service & Linux `systemd` installer** (`deskci agent service install/uninstall/start/stop` via `kardianos/service`).
- **Content-hash input caching** (VCS-agnostic caching for TFVC/Git/plain folders to mark unchanged jobs `Cached`).
- **Remote LAN/WSL workspace delta sync** for self-contained modern apps built off-machine.
