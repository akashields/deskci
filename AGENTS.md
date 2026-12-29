# DeskCI — Agent Instructions

DeskCI is a single-binary, xcopy-deployable, VCS-agnostic local build orchestrator and distributed agent runner (Go + embedded React/TypeScript SPA), inspired by Azure DevOps Pipelines.

## Build & Test Commands
- **Build embedded Web UI:** `cd web && npm run build` (outputs to `internal/server/ui_dist/` for `//go:embed`)
- **Run Go tests:** `CGO_ENABLED=0 go test ./... -v`
- **Build Windows & Linux binaries:** `.\build.ps1 -CrossCompile` (outputs `dist/deskci.exe` and `dist/deskci-linux-amd64`)
- **Validate sample pipeline:** `.\dist\deskci.exe validate -f examples\dotnet-cake-suite\deskci.yml`
- **Export JSON Schema:** `.\dist\deskci.exe schema -o internal\server\deskci.schema.json`
- **Cut a GitHub Release:** `git tag -a vX.Y.Z -m "..." && git push origin vX.Y.Z` (triggers `.github/workflows/release.yml` on `ubuntu-latest`)

## Non-Negotiable Invariants
1. **Pure Go / Zero CGO (`CGO_ENABLED=0`)**: SQLite uses `modernc.org/sqlite`. Never add CGO dependencies so Windows → Linux/WSL cross-compilation stays instant and single-binary.
2. **Embedded Web UI**: React/Vite compiles into `internal/server/ui_dist/` and embeds via `//go:embed`. Zero Node.js or external web servers at runtime.
3. **VCS-Agnostic Workspaces**: Target repos may be TFVC, Git, or plain folders. Never require Git in `workspaceDir`. Local pipeline YAML lives under `~/.deskci/pipelines/<slug>/` with optional local Git history (`internal/gitrepo`).
4. **Process-Tree Isolation**: On Windows, step child processes run in a Windows Job Object (`internal/runner/proc_windows.go`); on Linux/WSL, in a dedicated process group (`proc_unix.go`).
5. **Single Source of Truth for YAML Docs & Schema**:
   - Edit `internal/server/docs_yaml_ref.md` and copy to `docs/yaml-reference.md`.
   - Edit `internal/server/deskci.schema.json` and copy to `vscode-deskci/schemas/deskci.schema.json`.
6. **Extensible Settings Registry**: Add new configurable values in `internal/server/settings.go` (`editableSettingKeys` + `buildSettingItems()`) and they render automatically on the UI Settings page.
7. **CLI-First External Tools**: Wrap `git`, `docker`, `helm`, `kubectl` CLIs (auto-detect from `PATH`, with optional explicit path overrides in Settings) instead of bundling heavy SDKs like `client-go`.

## Key Documentation
- Architecture & package map: [docs/architecture/overview.md](docs/architecture/overview.md)
- Decisions & trade-offs (ADRs): [docs/architecture/decisions.md](docs/architecture/decisions.md)
- Roadmap & Phase 3/4 backlog: [docs/architecture/roadmap.md](docs/architecture/roadmap.md)
- Full YAML syntax & MCP reference: [docs/yaml-reference.md](docs/yaml-reference.md)
- Project runbooks (Antigravity skills): `.agents/skills/*/SKILL.md`
