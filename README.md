# DeskCI

**DeskCI** (`deskci`) is a single-binary, xcopy-deployable, VCS-agnostic local build orchestrator and distributed agent runner inspired by Azure DevOps Pipelines—built in **Go** with an embedded **React + TypeScript** Web UI.

Designed for large multi-solution .NET + Cake codebases (TFVC or Git), DeskCI decomposes monolithic local builds into parallel, DAG-scheduled stages and jobs across one or more Windows, WSL, or Linux agents.

---

## Key Capabilities

- **Single Xcopy Binary (`~12 MB`)**: Embeds the orchestrator, worker agent, pure-Go SQLite database, React Web UI, JSON Schema, YAML documentation portal, and Streamable HTTP MCP server—zero Node.js, IIS, or external database required at runtime.
- **Centralized Multi-Pipeline Registry (`~/.deskci`)**: Keep local build configurations out of TFVC/Git until you want them there. Register multiple pipelines across branches (`Suite - Dev`, `Suite - Main`, `Suite - Hotfix 27.1`) and separate repositories, each with its own managed YAML folder (`~/.deskci/pipelines/<slug>/`), editable **Source Workspace Folder**, **Variable Overrides** (`Major`, `Minor`), and one-click **Clone Pipeline** as branches drift over time.
- **Azure DevOps–Style YAML (`deskci.yml`)**: `stages` → `jobs` → `steps`, stage- and job-level `dependsOn`, modular `include:` files, reusable `template:` + `matrix:` expansion, typed `parameters`, `variables`, `condition`, and agent `demands`.
- **Built-In Build Versioning & `.nupkg` Dogfooding**: `$(Major).$(Minor).$(Date:yyyyMMdd)$(Rev:r)` with persistent SQLite daily revision rollover + zero-copy local / HTTP remote artifact store.
- **Collision-Free Local Parallelism**: Named resource `locks:` serialize jobs that share `.csproj`/`.vbproj` files across multiple `.sln` files without sacrificing parallelism elsewhere.
- **Process-Tree Isolation**: Windows Job Objects and POSIX process groups cleanly terminate `dotnet`, `MSBuild`, `VBCSCompiler`, and `cake` child process trees on cancellation or timeout.
- **6-Tab Web UI**:
  - **Pipelines**: Interactive DAG graph with status filters, Agent-slot Gantt timeline with **critical-path highlighting**, live ANSI log drawer with `##vso[...]` & MSBuild error extraction, scoped `--target` / `--from` runs, and one-click **Retry Failed & Downstream**.
  - **Editor**: Workspace YAML file switcher, comment-preserving **Matrix Table** spreadsheet editor, Azure DevOps–style **Step & Block Assistant**, **Save & Commit** prompt, and **Live DAG Preview** of unsaved drafts.
  - **History**: Built-in Git revision timeline (`~/.deskci/.git`) filtered per pipeline or across all pipelines, unified `+`/`-` YAML diff viewer, and safe forward-commit **Restore to Snapshot** & **Undo Commit** (supports system `git` or a portable `git.exe` path).
  - **Agents & Locks**: Real-time connected agent capabilities/tags, slot utilization, Drain/Resume controls, and active lock holders.
  - **Docs**: Built-in searchable YAML syntax & multi-pipeline guide (also served as plain Markdown at `/llms.txt` and `/api/docs/markdown`).
  - **Settings**: Live configuration editor (including portable **Git Executable Path**) with validation feedback and saved-override reset.
- **Built-In MCP Server (`POST /mcp`) & `.NET`/Cake Scanner**: Connect Claude, Cursor, VS Code Copilot, or Antigravity straight to `http://127.0.0.1:5050/mcp` (no separate process!) to scan `.sln`/`.slnx`/`.csproj`/`.vbproj`/`.btproj`/`*.cake` files, detect shared-project lock candidates, and author/validate pipelines automatically.
- **Sideloadable VS Code Extension (`vscode-deskci/`)**: Bundled schema autocomplete, hover docs, snippets, and commands (`.\vscode-deskci\install.ps1`).

---

## Multi-Pipeline & `~/.deskci` Overview

By default, DeskCI stores its database, logs, and managed pipeline configurations under `~/.deskci` (overridable via `--data` or `DESKCI_HOME`):

```text
~/.deskci/
  ├── deskci.db                     # Pipelines registry, settings, build revisions & run history
  ├── logs/<run-id>/                # Streaming append-only JSONL step logs
  └── pipelines/<slug>/             # Managed YAML folders (deskci.yml, pipelines/*.yml, templates/*.yml)
```

- **Create / Edit / Clone in the Top Bar**: Use the pipeline selector next to `DESKCI` to switch projects/branches, fix or move a pipeline's **Source Code Workspace Folder** (`C:\TFS\Dev` vs. `C:\TFS\Hotfix-27.1`), set **Variable Overrides** (`Major=28, Minor=0`), or **Clone** a pipeline into an independent YAML folder so hotfix and dev builds can diverge cleanly over time.
- Full syntax & architecture reference: [docs/yaml-reference.md](docs/yaml-reference.md).

---

## Quick Start

```powershell
# Build DeskCI from source (embeds React UI into single Go binaries)
.\build.ps1 -CrossCompile

# Start orchestrator + 4 local worker slots + Web UI (imports sample pipeline on first run)
.\dist\deskci.exe up -f examples\dotnet-cake-suite\deskci.yml --workers 4 --open

# Subsequent launches from any folder load your saved ~/.deskci pipelines automatically
.\dist\deskci.exe up --workers 4 --open

# Join additional agents (same box, WSL, or another machine on LAN)
.\dist\deskci.exe agent run --server http://127.0.0.1:5050 --name win-worker-2 --slots 2 --tags dotnet10,vs2022
./deskci-linux-amd64 agent run --server http://<win-host>:5050 --name wsl-worker --slots 2 --path-map "C:\TFS=/mnt/c/TFS"

# Trigger targeted builds from CLI
.\dist\deskci.exe run --target App_BillingWeb
.\dist\deskci.exe run --from Lib_Data --param configuration=Release

# Sideload the VS Code extension
.\vscode-deskci\install.ps1
```

### PowerShell Alias & Tab Completion

You can invoke `deskci` without renaming the downloaded `deskci-windows-amd64.exe` binary by adding an alias and Cobra's built-in tab completion to your PowerShell `$PROFILE`:

```powershell
# Open (or create) your PowerShell profile
if (!(Test-Path $PROFILE)) { New-Item -Type File -Path $PROFILE -Force | Out-Null }
notepad $PROFILE
```

Add these lines (adjusting the path to wherever you placed `deskci-windows-amd64.exe`):

```powershell
# Run as `deskci` without renaming deskci-windows-amd64.exe
Set-Alias -Name deskci -Value "C:\tools\deskci-windows-amd64.exe"

# Enable PowerShell tab completion for `deskci` commands and flags
deskci completion powershell | Out-String | Invoke-Expression
```

Reload your profile with `. $PROFILE`.

*(Alternatively, if you prefer it to work from `cmd.exe`, VS Code tasks, and other tools—not just PowerShell—a tiny `deskci.cmd` shim on your `PATH` works everywhere without renaming the exe: `@"C:\tools\deskci-windows-amd64.exe" %*`.)*

### Connect an AI Assistant via MCP
While DeskCI is running, add to your MCP client configuration:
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

## License

MIT — see [LICENSE](LICENSE).
