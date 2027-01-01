# DeskCI

**DeskCI** (`deskci`) is a single-binary, xcopy-deployable, VCS-agnostic local build orchestrator and distributed agent runner inspired by Azure DevOps Pipelines—built in **Go** with an embedded **React + TypeScript** Web UI.

Designed for large multi-solution .NET + Cake codebases (TFVC or Git), DeskCI decomposes monolithic local builds into parallel, DAG-scheduled stages and jobs across one or more Windows, WSL, or Linux agents.

---

## Key Capabilities

- **Single Xcopy Binary (`~12 MB`)**: Embeds the orchestrator, worker agent, pure-Go SQLite database, React Web UI, JSON Schema, YAML documentation portal, optional pure-Go HTTPS/TLS (PFX/P12, PEM, or Windows Certificate Store thumbprint), and Streamable HTTP MCP server—zero Node.js, IIS, or external database required at runtime.
- **Centralized Multi-Pipeline Registry (`~/.deskci`)**: Keep local build configurations out of TFVC/Git until you want them there. Register multiple pipelines across branches (`Suite - Dev`, `Suite - Main`, `Suite - Hotfix 27.1`) and separate repositories, each with its own managed YAML folder (`~/.deskci/pipelines/<slug>/`), editable **Source Workspace Folder**, **Variable Overrides** (`Major`, `Minor`), and one-click **Clone Pipeline** as branches drift over time.
- **Azure DevOps–Style YAML (`deskci.yml`)**: `stages` → `jobs` → `steps`, stage- and job-level `dependsOn`, modular `include:` files, reusable `template:` + `matrix:` expansion, typed `parameters`, `variables`, `condition`, and agent `demands`.
- **Built-In Build Versioning & `.nupkg` Dogfooding**: `$(Major).$(Minor).$(Date:yyyyMMdd)$(Rev:r)` with persistent SQLite daily revision rollover + zero-copy local / HTTP remote artifact store.
- **Collision-Free Local Parallelism**: Named resource `locks:` serialize jobs that share `.csproj`/`.vbproj` files across multiple `.sln` files without sacrificing parallelism elsewhere.
- **Process-Tree Isolation**: Windows Job Objects and POSIX process groups cleanly terminate `dotnet`, `MSBuild`, `VBCSCompiler`, and `cake` child process trees on cancellation or timeout.
- **6-Tab Web UI (with Draggable Split Panes & Top-Left Version Badge)**:
  - **Pipelines**: Interactive DAG graph with **`By Stage` | `By Dependency`** toggle and status filters, Agent-slot Gantt timeline with **critical-path highlighting**, scrollable ANSI log drawer with `##vso[...]` & MSBuild error extraction, scoped `--target` / `--from` runs, **Delete** completed builds (`DELETE /api/runs/{id}`), **Retry Failed & Downstream**, **mid-run `Retry Job`**, and **step-level `Retry from step N`** (keeping the same `buildNumber`).
  - **Editor**: **CodeMirror 6** YAML editor (collapsible fold gutters, GitHub-Dark syntax highlighting, `Ctrl+F` search), **Outline** visual tree with **drag-and-drop reordering** and inline `Settings` / `Insert above` / `Insert below` / `+ New step` / `+ New job` links, comment-preserving **Matrix Table** spreadsheet editor, two-way **YAML Assistant** (`.sln`/`.slnx` Wizard, `dotnet`, `MSBuild`, `devenv`, Cake v6, Docker/Helm/kubectl, full Job/Stage forms), **Save & Commit** prompt, and **Live DAG Preview** (clicking any node — including `matrix:` rows — auto-switches to its defining file and highlights it).
  - **History**: Built-in Git revision timeline (`~/.deskci/.git`, or directly inside your custom **Central Pipelines Storage Root** when moved outside `~/.deskci`) filtered per pipeline or across all pipelines, unified `+`/`-` YAML diff viewer, and safe forward-commit **Restore to Snapshot** & **Undo Commit**.
  - **Agents & Locks**: Real-time connected agent capabilities/tags, slot utilization, Drain/Resume controls, **Clear Offline**, auto-cleanup of ephemeral broker-leased workers, active lock holders, and the **Shared Worker Pool (`deskci broker`)** view with **Pause 1h / Resume** controls.
  - **Docs**: Built-in searchable YAML syntax & multi-pipeline guide (also served as plain Markdown at `/llms.txt` and `/api/docs/markdown`).
  - **Settings**: Live configuration editor with native OS **Browse** pickers for paths & executables (`git.exe`, `devenv.exe`, `MSBuild.exe`, `docker`, `helm`, `kubectl`, **Broker URL / Token**), validation feedback, and saved-override reset.
- **Standard Artifact Folders, Build-Scoped NuGet V3 Feed & Auto Local/Remote Transfer**: Pre-configured `$(DeskCI.PackagesDir)` (`nupkg`), `$(DeskCI.PublishDir)` (`publish`), and `$(DeskCI.ContentDir)` (`content`) subfolders, recursive directory `publish:` / `download:`, automatic zero-copy local vs. HTTP remote transfer, **plus a run-scoped immutable NuGet V3 flat-container feed (`DESKCI_NUGET_FEED_URL`)** so container agents can restore only the packages they need.
- **Azure Artifacts npm Proxy**: Credentialed run-scoped npm proxy (`/api/runs/{id}/npm/`) keeping the operator's `DESKCI_AZURE_NPM_PAT` strictly on the orchestrator, with immutable tarball disk caching and ephemeral `package-lock.json` URL rewriting (zero PAT in containers/YAML/logs).
- **Job-Level Remote Source Modes (`sources:` & `syncPaths:`)**: Choose `local` (default — same-host agents only), `pre-synced` (checkout/`--path-map`), or `sync` (automatic `sources.zip` transfer & temp-dir cleanup).
- **Shared Worker Pool Broker (`deskci broker`) & Kubernetes Job Agents**: Run the same zero-CGO binary as a lightweight registration/mediation service (AKS Dockerfile at [deploy/broker/Dockerfile](deploy/broker/Dockerfile), RBAC at [deploy/broker/k8s-rbac.yaml](deploy/broker/k8s-rbac.yaml)) so teams can share idle dev workstation slots (with CPU/RAM guardrails, instant **Pause / Evict**, and auto-requeue) **and** burst `sources: sync` builds into ephemeral Linux/Windows `.NET SDK` Kubernetes Jobs ([docs/kubernetes-job-agents.md](docs/kubernetes-job-agents.md)).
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
- Full documentation index: [docs/README.md](docs/README.md) (YAML syntax: [docs/yaml-reference.md](docs/yaml-reference.md), NuGet/npm feeds: [docs/packages-and-feeds.md](docs/packages-and-feeds.md), Broker & remote agents: [docs/remote-agents-and-broker.md](docs/remote-agents-and-broker.md), Services & HTTPS: [docs/configuration-and-services.md](docs/configuration-and-services.md)).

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

# Run the lightweight Shared Worker Pool Broker (AKS / Docker via deploy/broker/Dockerfile)
.\dist\deskci.exe broker --listen 0.0.0.0:5060 --token <shared-secret>

# Register a dev workstation's shared worker with CPU/RAM guardrails
.\dist\deskci.exe agent run --broker http://deskci-broker.internal:5060 --token <shared-secret> --slots 2 --max-cpu 70 --min-free-ram-mb 2048

# Pause / Resume / Evict borrowed jobs on the host machine
.\dist\deskci.exe agent pause --minutes 60
.\dist\deskci.exe agent resume
.\dist\deskci.exe agent evict
.\dist\deskci.exe agent status

# Trigger targeted builds from CLI
.\dist\deskci.exe run --target App_BillingWeb
.\dist\deskci.exe run --from Lib_Data --param configuration=Release

# Sideload the VS Code extension
.\vscode-deskci\install.ps1
```

### Build-Scoped NuGet V3 Feed & Azure Artifacts npm Proxy (`v0.5.0+`)

Do **not** deploy a separate Python/sidecar NuGet server — DeskCI's orchestrator already hosts a run-scoped **NuGet V3 flat-container feed** and an **Azure Artifacts npm proxy** in pure Go.

- **NuGet V3 feed URL (injected automatically into every job):** `DESKCI_NUGET_FEED_URL` / `$(DeskCI.NuGetFeedUrl)` → `http(s)://<orchestrator>/api/runs/<runId>/nuget/v3/index.json`
- **Endpoints:**
  - `GET /api/runs/{id}/nuget/v3/index.json`
  - `GET /api/runs/{id}/nuget/v3/flatcontainer/{pkgid}/index.json`
  - `GET /api/runs/{id}/nuget/v3/flatcontainer/{pkgid}/{version}/{file}`
  - `GET /api/runs/{id}/nuget/stats`

```xml
<!-- Run-scoped NuGet.config -->
<configuration>
  <packageSources>
    <clear />
    <add key="deskci-run" value="%DESKCI_NUGET_FEED_URL%" />
    <add key="nuget.org" value="https://api.nuget.org/v3/index.json" />
  </packageSources>
</configuration>
```

```powershell
# Or pass directly to dotnet restore (no NuGet.config change required)
dotnet restore MySolution.sln --source "$(DeskCI.NuGetFeedUrl)" --source "https://api.nuget.org/v3/index.json"
```

- **Azure Artifacts npm proxy:** Set `DESKCI_AZURE_NPM_REGISTRY` and optionally `DESKCI_AZURE_NPM_PAT` (or configure under **Settings → Azure Artifacts npm Proxy**). If no PAT is set, the orchestrator automatically falls back to credentials written to your user profile `.npmrc` (e.g., via `vsts-npm-auth`). To authenticate without a PAT, save your feed URL from **Azure DevOps → Artifacts → Connect to feed → npm** into a standalone seed file like `~/.deskci/azure-npm/.npmrc` and run `vsts-npm-auth -config "$HOME\.deskci\azure-npm\.npmrc"`. Every job receives `DESKCI_NPM_PROXY_URL` / `$(DeskCI.NpmProxyUrl)` pointing to `/api/runs/<runId>/npm/` — credentials stay strictly on the orchestrator, tarballs are cached under `<dataDir>/cache/npm/`, and ephemeral `sources: sync` workspaces automatically rewrite `package-lock.json` and `.npmrc`.

### Convention-Based Startup Config (`deskci.config.yml`) & Multiple Windows Services

To run multiple Windows services (or processes) from the same `deskci.exe` with different configs, place a **`deskci.config.yml`** in each service's startup (working) directory (`deskci.yml` remains reserved for pipeline definitions).

- **Precedence:** explicit CLI flags > `deskci.config.yml` > environment variables (`DESKCI_HOME`, `DESKCI_PIPELINES_DIR`, `DESKCI_BROKER_TOKEN`) > built-in defaults.
- **Log capture (NSSM-style):** set `stdoutLog` and/or `stderrLog` (relative paths resolve from the config file's directory; parent directories are created automatically and files are opened in append mode).
- **Config-driven Windows Services:** pass `--working-dir` when installing:
  ```powershell
  deskci agent service install --service-name deskci-agent-a --working-dir C:\deskci\services\agent-a
  deskci agent service install --service-name deskci-agent-b --working-dir C:\deskci\services\agent-b
  ```
  When `deskci.config.yml` is present in `--working-dir`, `service install` reads its `agent` section and embeds the explicit `agent run --broker ...` or `agent run --server ...` flags into the Windows Service binary path so broker workers always launch as shared pool workers.
- See **Section 13** of [docs/yaml-reference.md](docs/yaml-reference.md) for the full `deskci.config.yml` schema and example.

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
