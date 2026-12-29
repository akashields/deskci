# Architectural Decision Records (ADRs)

Key design decisions locked in for DeskCI:

## ADR-001: Pure Go + Embedded React/TS Single Binary
- **Decision**: Build orchestrator and agent in Go (`CGO_ENABLED=0`) using `modernc.org/sqlite`, with React + TypeScript (Vite) compiled into `internal/server/ui_dist/` via `//go:embed`.
- **Why**: ~12 MB static single binary, instant Windows → Linux/WSL cross-compilation, minimal RAM overhead alongside MSBuild/dotnet, zero Node.js or external DB at runtime.

## ADR-002: VCS-Agnostic Workspaces & Centralized `~/.deskci` Pipeline Registry
- **Decision**: Source workspaces (`workspaceDir`) are treated as arbitrary folders (TFVC, Git, or plain directories). Local pipeline YAML lives under `~/.deskci/pipelines/<slug>/` by default, paired with per-pipeline `workspaceDir` and variable overrides (e.g., `Major`, `Minor`).
- **Why**: Keeps local build configs out of TFVC until ready, allows one DeskCI server to manage `Dev`, `Main`, `Hotfix`, and unrelated projects, and enables one-click **Clone Pipeline** as branches drift.

## ADR-003: Failure Semantics (Continue Independent, Skip Downstream)
- **Decision**: When a job fails, unrelated branches keep executing and only transitive dependents are marked `skipped` (with optional `--fail-fast`).
- **Why**: Matches Azure DevOps behavior and enables selective **Retry Failed & Downstream** without rebuilding already-passed apps.

## ADR-004: Streamable HTTP MCP Inside the Running Server (`/mcp`)
- **Decision**: Serve MCP (`2025-03-26`) directly from `POST /mcp` inside `deskci up` / `deskci server`.
- **Why**: Zero extra processes to spawn or configure; shares live workspace, pipelines, agents, locks, and run state.

## ADR-005: Linear Git Revision History for Pipeline YAML
- **Decision**: Use system or portable `git.exe` (configurable on Settings page) on `~/.deskci/pipelines/` for linear commit history, unified diffs, and file restore/undo.
- **Why**: Lightweight safety net for human and AI (MCP) YAML edits without building a full Git GUI.

## ADR-006: First-Class Cake v6 (`Cake.Sdk`) Support
- **Decision**: Support `cake.project` (`.csproj` with `noBuild: true`), `.NET 10` file-based `#:sdk Cake.Sdk` `.cs` scripts, and classic `.cake` scripts.
- **Why**: Compile the Cake runner once in Stage 1, then run parallel slots with `--no-build` to prevent `build/bin`/`build/obj` locks and cut per-job startup to ~30 ms.

## ADR-007: RID-Agnostic `.NET 10` Builds for Linux Containers
- **Decision**: Keep `.NET 10` REST API builds framework-dependent (no `-r linux-x64` required) when Dockerfiles use the `.NET 10` runtime base image (`ENTRYPOINT ["dotnet", "App.dll"]`).
- **Why**: Compiled IL DLLs built on Windows are portable to Linux containers, and NuGet native assets are bundled under `runtimes/<rid>/native/`.

## ADR-008: Wrap CLIs (`docker`, `helm`, `kubectl`) Instead of Embedding Heavy SDKs
- **Decision**: Wrap native CLIs (auto-detected on `PATH`, overridable on the Settings page like `gitExe`) rather than embedding `client-go` or the Helm Go SDK.
- **Why**: Preserves native `~/.kube/config` exec auth (e.g., AKS `kubelogin`), keeps steps portable back to Azure DevOps, and keeps `deskci.exe` around ~12 MB.

## ADR-009: One Agent per WSL Instance with `--slots N`
- **Decision**: Run a single `deskci-linux-amd64 agent run --slots N` per WSL instance (paired with `locks:` caps for `docker-build`) rather than multiple agent processes.
- **Why**: BuildKit already parallelizes layers internally; one agent minimizes RAM overhead and prevents WSL2 disk/memory thrashing.
