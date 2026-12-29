# DeskCI

**DeskCI** is a single-binary, xcopy-deployable, VCS-agnostic local build orchestrator and distributed agent runner inspired by Azure DevOps Pipelines—built in **Go** with an embedded **React + TypeScript** Web UI.

Designed for large multi-solution .NET + Cake codebases (TFVC or Git), DeskCI breaks monolithic builds into parallel, DAG-scheduled stages and jobs across one or more Windows, WSL, or Linux agents.

## Features
- **Single xcopy binary** (`deskci.exe` / `deskci-linux-amd64`) with the React monitoring UI and pure-Go SQLite database embedded inside—zero Node.js, IIS, or external DB required at runtime.
- **Azure DevOps–style YAML (`deskci.yml`)**: `stages` → `jobs` → `steps`, stage- and job-level `dependsOn`, modular `include:` files, reusable `template:` + `matrix:` expansion, typed `parameters`, `variables`, and `demands`.
- **Built-in Build Versioning & `.nupkg` Artifacts**: `$(Major).$(Minor).$(Date:yyyyMMdd)$(Rev:r)` with persistent SQLite daily revision rollover + local/HTTP artifact store.
- **Collision-Free Local Parallelism**: Named resource `locks:` serialize jobs sharing projects across multiple `.sln` files without sacrificing parallelism elsewhere.
- **Process-Tree Isolation**: Windows Job Objects and POSIX process groups cleanly terminate `dotnet`, `MSBuild`, `VBCSCompiler`, and `cake` child trees on cancellation.
- **Live Web UI**: Interactive DAG graph with status filters, Gantt timeline with **critical-path highlighting**, real-time ANSI log streaming with `##vso[...]` & compiler error callouts, Agents & Locks monitor, and one-click **Retry Failed & Downstream**.

## Quick Start

```powershell
# Build DeskCI (embeds React UI into single Go binary)
.\build.ps1 -CrossCompile

# Validate the sample multi-layer .NET + Cake pipeline
.\dist\deskci.exe validate -f examples\dotnet-cake-suite\deskci.yml

# Launch orchestrator + 4 local worker slots + Web UI
.\dist\deskci.exe up -f examples\dotnet-cake-suite\deskci.yml --workers 4 --open

# Or join additional agents (same box, WSL, or another machine on LAN)
.\dist\deskci.exe agent run --server http://127.0.0.1:5050 --name win-worker-2 --slots 2 --tags dotnet10,vs2022
./deskci-linux-amd64 agent run --server http://<win-host>:5050 --name wsl-worker --slots 2 --path-map "C:\TFS=/mnt/c/TFS"

# Trigger targeted builds from CLI
.\dist\deskci.exe run --target App_BillingWeb
.\dist\deskci.exe run --from Lib_Data --param configuration=Release
```
