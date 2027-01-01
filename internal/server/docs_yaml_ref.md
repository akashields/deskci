# DeskCI YAML Pipeline Reference & AI Authoring Guide

> **For AI Assistants:** DeskCI is a local-first, VCS-agnostic (TFVC, Git, or plain folders) distributed build orchestrator modeled after Azure DevOps Pipelines. Use this guide and the JSON Schema (`/api/schema` or `deskci schema`) to author valid `deskci.yml` pipelines, modular `include:` files, and reusable `template:` + `matrix:` files. Always validate generated pipelines with `deskci validate -f deskci.yml` (or the `deskci_validate_pipeline` MCP tool).

---

## 1. Quick Mental Model

A DeskCI pipeline is a **Directed Acyclic Graph (DAG)** of:
`Pipeline (deskci.yml)` → `Stages` → `Jobs` → `Steps`

- **Single Root Entry Point per Pipeline:** Each registered pipeline has one root `deskci.yml` (which can pull in modular `pipelines/*.yml` via `include:` and reusable job blueprints via `template:`).
- **Centralized Multi-Pipeline Home (`~/.deskci`):** One DeskCI server and agent pool manages all of your local branches and projects without requiring local build YAML to be checked into source control.
- **Fine-Grained Parallelism:** `dependsOn` works at **both** Stage and Job levels. If a job in Stage B declares explicit `dependsOn: [Lib_Domain]` (a job in Stage A), it starts **immediately** when `Lib_Domain` succeeds without waiting for unrelated jobs in Stage A. If a job omits `dependsOn`, it automatically waits on all jobs in its stage's upstream stages.
- **Collision-Free Local Parallelism:** Multiple local agents share the pipeline's source working tree (no multi-GB copying). Use `locks:` (named semaphores) to serialize any two jobs that touch the same shared `.csproj`/`.vbproj` (`bin/`/`obj/`), NuGet restore, or LocalDB.
- **Failure Handling:** By default, independent branches continue running when one job fails, while only transitive downstream dependents are marked `skipped`. Fix the bug and click **Retry Failed & Downstream** without rebuilding already-passed jobs.

### Stages vs. Jobs vs. Steps — Recommended Pattern
> **For AI Assistants & Authors:** Do **not** remove `stages:` just to achieve parallelism, and do **not** rely solely on stage-level `dependsOn:` when branches can overlap.

| Construct | Execution Semantics | When to Use |
| :--- | :--- | :--- |
| **`step:`** | Runs **strictly sequentially** on **one agent slot** (shares process tree, `PATH`, and `workingDirectory`). | Ordered actions inside a single build unit (e.g. `restore` → `build` → `test` → `publish`). |
| **`job:`** | The unit of **parallelism and agent distribution**. Runs concurrently across slots on one machine or across machines (`demands:`). | Independent solutions, apps, libraries, container builds, or deployments that can run in parallel. |
| **`stage:`** | **Visual grouping / column** plus optional shared `variables:` and coarse `dependsOn:` barriers. | Organizing logical layers (e.g. `Prepare` → `Core Libs` → `Domains` → `Apps` → `Deploy`) so the DAG reads cleanly left to right. |

**Best practice:**
1. Keep **4–5 logical Stages** as readable horizontal columns.
2. Put **explicit job-level `dependsOn: [UpstreamJob]`** on jobs so fast branches start immediately across stage boundaries instead of waiting for unrelated jobs in the previous stage.
3. In the **DAG Graph**, toggle **`By Stage` | `By Dependency`** anytime to view columns either by stage grouping or by topological dependency layer (`Layer 1 (Roots)` → `Layer 2` → ...). Single-stage pipelines with job dependencies default to **`By Dependency`** automatically.
4. Use the **Gantt Timeline** tab to verify actual parallel overlap across worker slots.

---

## 2. Multi-Pipeline Registry, `~/.deskci` Storage & Branch Workflows

Unlike cloud CI where `azure-pipelines.yml` must live inside the repository root, local TFVC and multi-repo workflows often benefit from keeping local build definitions **outside source control** while pointing at different source folders on disk (`C:\TFS\Dev`, `C:\TFS\Main`, `C:\TFS\Hotfix-27.1`).

### Centralized `~/.deskci` Directory Layout
By default (overridable via `--data` or `DESKCI_HOME`), DeskCI centralizes all state under your user profile:

```text
C:\Users\<you>\.deskci\
  ├── .git\                             # Built-in Git repo tracking ONLY pipeline YAML history
  ├── .gitignore                        # Ignores *.db, logs/, and artifacts/ automatically
  ├── deskci.db                         # SQLite registry (pipelines, settings, build revisions, run history)
  ├── logs\<run-id>\                    # Streaming append-only JSONL step logs
  └── pipelines\                        # Managed YAML folders (configurable in Settings -> Central Pipelines Storage Root)
        ├── enterprise-suite-dev\       # deskci.yml + pipelines/*.yml + templates/*.yml
        ├── enterprise-suite-hotfix\    # Cloned YAML copy that can evolve/drift independently
        └── auth-microservice\          # Separate codebase pipeline
```

### Built-In Git Revision History & Safe Revert
DeskCI automatically maintains a local Git repository inside `~/.deskci` (or directly inside your custom **Central Pipelines Storage Root** if you move `pipelinesRoot` outside `~/.deskci` — in that case, the default `~/.deskci/.git` is not used at all), using `git` from `PATH` or a portable `git.exe` path configured under **Settings → Git Executable Path** / `DESKCI_GIT_EXE`:
- **Save & Commit:** Saving in the **Editor** prompts for a commit message (pre-filled with a smart default—just press `Enter`). Pipeline **Create**, **Clone**, and **MCP writes** (`deskci_write_pipeline_file`) also auto-commit.
- **Pipeline-Scoped History & Diffs:** Open the **History** tab to filter commits by the **Current** pipeline (`pipelines/<slug>/`) or **All** pipelines and view colorized `+`/`-` YAML diffs.
- **Non-Destructive Revert:** Roll back safely via **Restore to This Snapshot** (restores the pipeline folder to an earlier commit) or **Undo This Commit** (`git revert`)—both create a **new forward commit** so history is never lost.

### Anatomy of a Registered Pipeline
Each entry in the top-bar **Pipeline Switcher** pairs four things:
1. **Pipeline Name & Slug:** Friendly label (e.g., `Suite (Dev)`, `Suite (Hotfix 27.1)`).
2. **Pipeline YAML Storage Folder (`pipelinesDir`):** Defaults to `~/.deskci/pipelines/<slug>/` (managed automatically), or can point to a custom external directory / Git repo if you choose to version-control `deskci.yml`.
3. **Source Code Workspace Folder (`workspaceDir`):** Where builds execute (`$(Build.SourcesDirectory)`) and where the `.NET` workspace scanner inspects `.sln`/`.csproj`/`.cake` files. You can update this path anytime via the **Pencil (Edit Pipeline)** icon if you move or remap a folder.
4. **Pipeline Variable Overrides:** Key/value overrides (e.g., `Major=28, Minor=0` on `Dev` vs. `Major=27, Minor=1` on `Hotfix`). Overrides are merged **before** rendering `buildNumberFormat`, so each branch produces its own build version stream (`28.0.202612281` vs. `27.1.202612281`) with independent daily `$(Rev:r)` counters.

### Common Multi-Branch & Multi-Project Patterns
| Scenario | Recommended Setup in DeskCI |
| :--- | :--- |
| **`Dev` vs. `Hotfix` / `Release` (codebases drift over time)** | Select `Dev` in the top bar → click **Clone** → keep **"Copy YAML files into a separate folder"** checked → set Source Workspace to `C:\TFS\Hotfix-27.1` and adjust `Major`/`Minor` variable overrides. Both YAML trees can now evolve independently as `Dev` adds/removes projects. |
| **Two checkouts with identical structure** | Click **Clone** → **uncheck** *"Copy YAML files"* → point at the second checkout folder. Edits to the shared YAML immediately apply to both profiles. |
| **Unrelated project / microservice** | Click **`+` (New Pipeline)** in the top bar → enter Name and Source Workspace Folder. DeskCI scaffolds a starter `deskci.yml` under `~/.deskci/pipelines/<slug>/` automatically. |
| **Viewing runs across projects** | Use the **`Current` / `All`** toggle at the top of the **Build Runs** sidebar to focus on the active pipeline or monitor runs across every registered pipeline. |

---

## 3. Root Pipeline Schema (`deskci.yml`)

```yaml
name: Enterprise .NET Suite                        # Default display name
buildNumberFormat: "$(Major).$(Minor).$(Date:yyyyMMdd)$(Rev:r)" # Azure DevOps-style run version
artifactsDir: artifacts/nupkg                      # Shared local/HTTP artifact directory (relative to workspaceDir)

parameters:
  - name: configuration
    displayName: Build Configuration
    type: string                                   # string | boolean | number
    default: Debug
    values: [Debug, Release]                       # Optional enum choices (renders dropdown in UI)
  - name: runTests
    displayName: Run Unit Tests
    type: boolean
    default: true

variables:
  Major: "27"                                      # Overridable per registered pipeline (e.g. Dev=28, Hotfix=27)
  Minor: "1"
  DOTNET_CLI_TELEMETRY_OPTOUT: "1"

# Named concurrency limits (semaphores). Any undeclared lock referenced on a job defaults to 1.
locks:
  nuget-restore: 1
  shared-common-proj: 1
  localdb-tests: 2

# Merge modular stage/job YAML files (resolved relative to this YAML file)
include:
  - pipelines/domains.yml
  - pipelines/apps.yml

stages:
  - stage: Restore
    displayName: 1. Prepare & Restore
    jobs:
      - job: RestoreAll
        locks: [nuget-restore]
        steps:
          - name: Restore Solution
            pwsh: dotnet restore Suite.slnx
```

---

## 4. Stages & Jobs Reference

### Stage Properties
| Key | Type | Required | Description |
| :--- | :--- | :---: | :--- |
| `stage` | `string` | Yes | Unique stage identifier (e.g. `CoreLibraries`). |
| `displayName` | `string` | No | Friendly label shown in UI column headers. |
| `dependsOn` | `string \| string[]` | No | Upstream stage IDs. |
| `condition` | `string` | No | Stage-level condition expression. |
| `variables` | `map[string]string` | No | Variables scoped to all jobs in this stage. |
| `jobs` | `list` | Yes | List of direct `job:` objects or `template:` references. |

### Job Properties
| Key | Type | Required | Description |
| :--- | :--- | :---: | :--- |
| `job` | `string` | Yes | Globally unique job ID across the pipeline (e.g. `App_Billing`). |
| `displayName` | `string` | No | Friendly node title shown in DAG & Gantt views. |
| `dependsOn` | `string \| string[]` | No | Upstream **job IDs or stage IDs** (can cross stages for max parallelism). |
| `locks` | `string \| string[]` | No | Named locks acquired atomically before leasing the job (deadlock-free). |
| `demands` | `string \| string[]` | No | Agent routing rules: `os=windows`, `os=linux`, `arch=amd64`, `tag=biztalk`, `dotnet=10.0.405`, or bare tag `vs2022`. |
| `sources` | `string` | No | Remote agent source mode: **`local`** (default — same-host agents only; multiple agents on the same machine all match), **`pre-synced`** (any agent; assumes workspace exists on remote via checkout/`--path-map`), or **`sync`** (any agent; orchestrator zips & serves `syncPaths:` automatically to remote agents). |
| `syncPaths` | `string \| string[]` | No | Optional relative folders/globs zipped when `sources: sync` (defaults to the whole workspace, skipping `bin/`, `obj/`, `.git/`, `.deskci/`, `node_modules/`, `artifacts/`, `packages/`). |
| `inputs` | `string \| string[]` | No | Content-hash caching globs (supports `**`, e.g. `src/Billing/**`). Skips unchanged jobs as `cached` on TFVC, Git, or plain folders! Bypass per run with `--no-cache`. |
| `condition` | `string` | No | Job execution condition (`true`, `false`, `eq(a,b)`, `ne(a,b)`). |
| `workingDirectory` | `string` | No | Relative to the pipeline's `workspaceDir` (or absolute). |
| `timeoutMinutes` | `int` | No | Kills the entire process tree if exceeded. |
| `continueOnError` | `bool` | No | Reserved for non-blocking jobs. |
| `variables` | `map[string]string` | No | Job-scoped variables (also injected as env vars). |
| `steps` | `list` | Yes | Ordered list of steps executed sequentially on the assigned agent slot. |

---

## 5. Step Types

Every step supports common keys: `name`, `condition`, `workingDirectory`, `env` (`map[string]string`), `timeoutMinutes`, and `continueOnError`. Specify **one** execution type per step:

### Shell Steps (`pwsh`, `powershell`, `cmd`, `bash`, `script`)
```yaml
- name: Build Library
  pwsh: |
    dotnet pack src/Core/Core.csproj -c ${{ parameters.configuration }} -p:PackageVersion=$(Build.BuildNumber) -o "$(DeskCI.ArtifactsDir)"
```
- `pwsh`: Uses PowerShell 7 if installed and executable; automatically falls back to Windows PowerShell (`powershell.exe`) on Windows.
- `powershell`: Windows PowerShell (`powershell.exe`).
- `cmd`: Windows `cmd /C`.
- `bash`: Linux/WSL/macOS `bash -euo pipefail -c`.
- `script`: Default OS shell (`powershell` on Windows, `sh -e` on Linux/WSL).

### Cake .NET Step (`cake`) — Cake v6 (`Cake.Sdk`) & Classic `.cake`
First-class support for **Cake v6 (`Cake.Sdk` `.csproj` projects & `.NET 10` file-based `.cs` scripts)** as well as **classic `.cake` scripts**, keeping build targets portable back to Azure DevOps:

**1. Cake v6 `Cake.Sdk` Project (`.csproj`) — Recommended Parallel Pattern:**
Compile the Cake build project **once** in Stage 1 (`dotnet build build/Build.csproj -c Release`), then run all parallel downstream jobs with `noBuild: true` so concurrent agent slots never lock `build/bin` or `build/obj` and launch in ~30 ms:
```yaml
- name: Build Billing Domain
  cake:
    project: build/Build.csproj        # Runs: dotnet run --project "build/Build.csproj" -c "Release" --no-build -- ...
    configuration: Release
    noBuild: true                      # Prevents parallel bin/obj collisions across agent slots
    target: Build-Domain-Billing       # Passed as --target="Build-Domain-Billing"
    exclusive: true                    # Passes --exclusive so DeskCI owns the DAG!
    args: "--configuration=${{ parameters.configuration }} --version=$(Build.BuildNumber)"
```

**2. Cake v6 File-Based Script (`#:sdk Cake.Sdk` `.cs`):**
```yaml
- name: Publish
  cake:
    script: build.cs                   # .cs suffix automatically uses: dotnet run "build.cs" -- ...
    target: Publish
    exclusive: true
```

**3. Classic `.cake` Script:**
```yaml
- name: Build Billing Domain
  cake:
    script: build.cake                 # Optional (omit if using default build.cake)
    target: Build-Domain-Billing       # Passed as --target="Build-Domain-Billing"
    exclusive: true                    # Passes --exclusive so DeskCI owns the DAG!
    args: "--configuration=${{ parameters.configuration }} --version=$(Build.BuildNumber)"
    command: dotnet cake               # Optional raw command override
```

### MSBuild Step (`msbuild`) — With Step-Level `msbuildPath` Override
Runs MSBuild against a `.sln`, `.slnx`, `.csproj`, `.vbproj`, or `.msbuildproj`/script. Because legacy and modern solutions often need different MSBuild versions, set `msbuildPath:` directly on a step to override the default **Settings → Default MSBuild.exe Path** (`DESKCI_MSBUILD_EXE`) or `msbuild` on `PATH`:
```yaml
- name: Build Legacy .NET Framework Suite
  msbuild:
    project: legacy/LegacySuite.sln
    targets: [Restore, Build]          # Emitted as -t:Restore;Build
    configuration: Release
    platform: Any CPU
    properties:
      Version: "$(Build.BuildNumber)"
    msbuildPath: 'C:\Program Files (x86)\Microsoft Visual Studio\2017\BuildTools\MSBuild\15.0\Bin\MSBuild.exe'
    args: "-m"
```

### Visual Studio Step (`devenv`) — Legacy Solutions
Runs Visual Studio `devenv.exe` / `devenv.com` for legacy `.NET Framework` solutions or projects that require the full VS IDE build engine. Configure the default path under **Settings → Visual Studio devenv.exe Path** (`DESKCI_DEVENV_EXE`), or override per step with `devenvPath:`.

> **Live Log Tip:** When `devenv.exe` is configured and a sibling `devenv.com` exists in the same folder (standard in Visual Studio installs), DeskCI automatically invokes `devenv.com` so build output streams live into the log viewer instead of spawning a silent GUI process.

```yaml
- name: Build Legacy App with Visual Studio
  devenv:
    solution: legacy/LegacyApp.sln
    action: rebuild                    # build (default) | rebuild | clean | deploy
    configuration: "Release|Any CPU"
    project: LegacyApp.Web             # Optional /Project <name>
    out: artifacts/devenv.log          # Optional /Out <logFile>
```

> **Editor Tip — Two-Way YAML Assistant, CodeMirror 6 & Outline View:**
> - **CodeMirror 6 YAML editor**: Includes collapsible fold gutters (`▾`/`▸`) on every stage/job/step/block, GitHub-Dark syntax highlighting, `Ctrl+F` search, undo/redo, and CRLF-normalized offsets.
> - **Live DAG Preview jump**: Clicking any job node (including `matrix:`-generated nodes!) automatically switches to the defining YAML file and scrolls/highlights that exact job block or matrix row.
> - **Outline mode**: Switch the **Editor** toolbar to **`Outline`** to view every Stage → Job → Step as an indented visual tree with **drag-and-drop grab handles** (moving a stage or job moves all children verbatim) and Azure DevOps-style inline links (**`Settings`**, **`Insert above`**, **`Insert below`**, **`+ New step`**, **`+ New job`**).
> - **Resizable panes**: Drag any divider in **Editor** or **Pipelines** (widths persist in `localStorage`; double-click to reset).
> - In **`YAML`** mode, the slim **action bar** above the editor tracks whichever Stage, Job, or Step your cursor is inside and offers those same links. Clicking **`Settings`** highlights the entire block and opens it pre-filled in the **YAML Assistant** (editing a Job or Stage header preserves its nested `steps:`/`jobs:` verbatim).
> - Use the **`.sln Wizard`** tab in the Assistant to pick a `.sln`/`.slnx` file with the native **Browse** dialog and generate chained `restore` → `build` → `test` → `publish` steps for `dotnet`, `MSBuild`, or `devenv`.
> - The **`Job`** and **`Stage`** tabs expose every supported parameter (`dependsOn`, `locks`, `demands`, `sources`, `syncPaths`, `inputs`, `workingDirectory`, `condition`, `timeoutMinutes`, `continueOnError`, `variables`), and step tabs include a collapsible **Common Step Parameters** section.

### Docker Step (`docker`) — Optional Direct WSL Execution
Build Linux container images using local Docker Desktop **or** directly inside WSL2 (`wslDistro:`) without manually starting a separate WSL agent. DeskCI automatically converts Windows paths (`C:\TFS\...` → `/mnt/c/TFS/...`) when `wslDistro` is set. Configure an explicit `docker.exe` path in **Settings → Containers & Kubernetes Tools** if not on `PATH`.
```yaml
- name: Build Billing Image
  docker:
    dockerfile: src/Billing/Dockerfile
    context: artifacts/publish/Billing
    tags: ["myacr.azurecr.io/billing:$(Build.BuildNumber)"]
    buildArgs:
      BUILD_VERSION: "$(Build.BuildNumber)"
    wslDistro: Ubuntu                  # Optional: run inside WSL without a separate agent
    push: false                        # Set true to push all tags after build
```

### Helm Step (`helm`)
Deploys charts/subcharts using your local `~/.kube/config` (supports AKS `kubelogin` / Entra ID auth natively). Configure an explicit `helm.exe` path in **Settings** if not on `PATH`.
```yaml
- name: Deploy Billing Subchart
  helm:
    action: upgrade                    # upgrade (--install) | install | template | lint | uninstall
    release: suite-dev
    chart: charts/suite
    kubeContext: aks-dev               # Safety guardrail: prevents deploying to the wrong cluster!
    namespace: dev
    createNamespace: true
    valuesFiles: ["charts/values-dev.yaml"]
    set:
      billing.image.tag: "$(Build.BuildNumber)"
    wait: true
```

### Kubectl Step (`kubectl`)
Runs manifests (`files:`), Kustomize (`kustomize:`), rollouts (`rollout:`), or **idempotent secrets** (like ACR `imagePullSecret` via `--dry-run=client -o yaml | kubectl apply -f -`) using your local `~/.kube/config`.
```yaml
- name: Ensure ACR Image Pull Secret
  kubectl:
    kubeContext: aks-dev
    namespace: dev
    secret:
      name: acr-pull-secret
      type: docker-registry
      server: myacr.azurecr.io
      username: "$(ACR_USER)"
      password: "$(ACR_PASSWORD)"

- name: Apply Kustomize Overlay
  kubectl:
    kubeContext: aks-dev
    namespace: dev
    kustomize: deploy/overlays/dev
```

### Artifact Steps (`publish`, `download`) — NuPkgs & Content Artifacts (e.g. Query XML)
DeskCI supports **both** local zero-copy sharing and named HTTP artifacts without requiring a NuGet feed:
- **Build-to-build internal `.nupkg`s (`name: nupkg` or `default`)**: Stored directly in `artifactsDir` (e.g., `<workspaceDir>\artifacts\nupkg`). Downstream jobs on the same machine read them immediately with zero copy (point `nuget.config` at `artifacts/nupkg`).
- **Named content/deployment artifacts (e.g. grouped Query XMLs, installers)**: Any other `name:` (such as `query-xml`) is stored under `<dataDir>/artifacts/<runId>/<name>/` and served over HTTP (`/api/runs/{id}/artifacts/<name>/<file>`). Downstream jobs on **Windows or WSL/Linux** use `download:` to fetch them into any target directory (e.g., inside a Docker build context!).

```yaml
# Example: Build QueryPacker tool once, pack individual query XMLs into group files, publish & archive
- name: Add QueryPacker to PATH
  tool:
    path: artifacts/tools/QueryPacker  # Prepended to PATH for all subsequent steps in this job

- name: Pack Query XML Groups
  pwsh: QueryPacker.exe --in src/Data/Queries --out artifacts/query-xml

- name: Publish Grouped Query XML Artifact
  publish:
    name: query-xml
    path: "artifacts/query-xml/*.xml"

- name: Copy Query XMLs to Installer Staging
  copy:
    source: artifacts/query-xml
    target: artifacts/installer/queries
    cleanTarget: true

- name: Zip Query XML Bundle
  archive:
    source: artifacts/query-xml
    destination: artifacts/query-xml-$(Build.BuildNumber).zip

# Downstream job (even inside WSL for a Linux container build!)
- name: Fetch Query XMLs for Container Context
  download:
    name: query-xml
    path: artifacts/docker-context/queries
```

### Tool PATH Steps (`tools:`, `tool:`, `##vso[task.prependpath]`)
Prepend custom tools (e.g. `ilmerge`, `xsd.exe`, or a tool built earlier in the pipeline) to `PATH`—equivalent to Azure DevOps `##vso[task.prependpath]`:
- **Pipeline- or job-level `tools:`** (applied before the first step runs):
  ```yaml
  tools:
    - tools/ilmerge
    - "C:/Program Files (x86)/Microsoft SDKs/Windows/v10.0A/bin/NETFX 4.8 Tools"
  ```
- **Step-level `tool:`** (useful after building a tool earlier in the job):
  ```yaml
  - name: Register Custom Tool
    tool:
      path: artifacts/tools/QueryPacker
  ```
- **Stdout directive**: `Write-Host "##vso[task.prependpath]C:\path\to\tool"` also works seamlessly for existing scripts!

### Copy / Move Files (`copy`) & Zip Folders (`archive`)
Cross-platform (pure Go) file copy/move and `.zip` creation with zero PowerShell version quirks:
```yaml
- name: Copy Grouped XMLs
  copy:
    source: artifacts/query-xml        # File, glob, or directory
    target: staging/queries
    move: false                        # Set true to move instead of copy
    flatten: false                     # Set true to strip subdirectories
    cleanTarget: true                  # Delete target folder before copying
    overwrite: true                    # Default true

- name: Zip Published App
  archive:
    source: artifacts/publish/Billing
    destination: artifacts/zips/Billing.$(Build.BuildNumber).zip
    includeRootFolder: false           # Default false
    replaceExisting: true              # Default true
```

---

## 5b. Content-Hash Input Caching (`inputs:`) — How It Works & Why It Matters

DeskCI includes **VCS-agnostic content-hash caching** that works equally well on **TFVC, Git, or plain local folders**—without needing to query source control history.

### How It Works
When a job declares `inputs:` (file paths or globs, including `**`), DeskCI computes a deterministic **SHA-256 cache key** before queuing the job from:
1. **Matched source file contents** (automatically skipping `bin/`, `obj/`, `.git/`, `.deskci/`, `node_modules/`, `artifacts/`, `packages/`).
2. **The job's step definitions, variables, and working directory.**
3. **The cache keys of all upstream `dependsOn` jobs** (if an upstream library changes, every downstream app automatically invalidates and rebuilds!).

On a **cache hit** (found in SQLite `job_cache`):
- The job is marked **`cached`** (teal badge in the DAG) in **~0s** without launching an agent process.
- Saved `outputs:` variables are restored automatically.
- Downstream jobs treat `cached` identically to `succeeded`.

### Example: Skip Unchanged Query XML Packing & Libraries
```yaml
- job: PackQueryXml
  inputs:
    - "src/Data/Queries/**/*.xml"
    - "src/Tools/QueryPacker/**/*.cs"
    - "src/Tools/QueryPacker/QueryPacker.csproj"
  steps:
    - name: Build QueryPacker
      pwsh: dotnet build src/Tools/QueryPacker/QueryPacker.csproj -c Release -o artifacts/tools/QueryPacker
    - name: Add QueryPacker to PATH
      tool:
        path: artifacts/tools/QueryPacker
    - name: Pack Query XMLs
      pwsh: QueryPacker.exe --in src/Data/Queries --out artifacts/query-xml
    - name: Publish Query XMLs
      publish:
        name: query-xml
        path: "artifacts/query-xml/*.xml"
```

> **Tip:** To force a clean rebuild bypassing all cached jobs, pass `--no-cache` (`deskci run --no-cache`). Note: cached jobs skip execution, so make sure their output files already sit in your shared local `artifacts/` folder (or are published/retained) if downstream jobs read them from disk.

---

## 5c. Remote Sources (`sources:` & `syncPaths:`), Standard Artifact Folders & Auto Local/Remote Transfer (`v0.3.10`–`v0.3.11`)

### Standard Nested Artifact Folders
Keep `artifactsDir` as the root (default: `artifacts`, relative to `workspaceDir`). DeskCI automatically provides three standard nested folder variables (each overridable in `variables:` or step `path:`):
| Variable | Default Path | Typical Contents |
| :--- | :--- | :--- |
| `$(DeskCI.ArtifactsDir)` | `<workspaceDir>/artifacts` | Artifacts root (`$(System.ArtifactsDirectory)` alias) |
| `$(DeskCI.PackagesDir)` | `<artifactsDir>/nupkg` | Internal `.nupkg` packages for build-to-build consumption |
| `$(DeskCI.PublishDir)` | `<artifactsDir>/publish` | Published applications (`dotnet publish -o`) |
| `$(DeskCI.ContentDir)` | `<artifactsDir>/content` | Grouped Query XML, configs, misc deployment content |

### Recursive & Automatic Local vs. Remote `publish:` / `download:`
- **Directory publishing:** Pointing `publish:` at a folder (e.g. `path: "$(DeskCI.PublishDir)/MyApi"`) recursively uploads every file preserving relative subpaths — no manual zipping required.
- **Zero-config local vs. remote handling:**
  - When **all** online agents are on the same host as the orchestrator (and `name:` is `default` or `nupkg`), `publish:` / `download:` use a **zero-copy** fast path on disk.
  - Whenever **any** online agent is on a remote host (or uses `--path-map`), or when `name:` is a custom artifact name (e.g. `query-xml`, `billing-app`), `publish:` **always uploads** over HTTP (`PUT /api/runs/{id}/artifacts/{name}/{relPath}`) and `download:` **always pulls** over HTTP recreating the exact directory tree.

### Job-Level `sources:` Mode (`local` | `pre-synced` | `sync`)
Controls whether a job may run on remote agents and whether source files are transferred automatically:
```yaml
- job: Build_MyApi
  sources: sync                  # local (default) | pre-synced | sync
  syncPaths:                     # Optional relative folders/globs (blank = whole workspace)
    - "src/MyApi/**"
    - "Directory.Build.props"
    - "nuget.config"
  steps:
    - name: Publish API
      pwsh: dotnet publish src/MyApi/MyApi.csproj -c Release -o "$(DeskCI.PublishDir)/MyApi"
    - name: Publish Artifact
      publish:
        name: myapi
        path: "$(DeskCI.PublishDir)/MyApi"
```
- **`local` (default):** Schedules **only** on agents sharing the orchestrator's hostname (multiple agents on the same machine all match). Prevents accidentally dispatching jobs to remote machines that don't have the source tree.
- **`pre-synced`:** Allows any matching agent (local or remote); assumes the workspace already exists on the remote via its own checkout, SMB share, or `--path-map`.
- **`sync`:** Allows any matching agent. On a remote host, the agent downloads and extracts **`GET /api/runs/{id}/jobs/{jobId}/sources.zip`** (skipping `bin/`, `obj/`, `.git/`, `.deskci/`, `node_modules/`, `artifacts/`, `packages/`) into `<temp>/deskci-src/<runId>-<jobId>/` (or `<workDir>/<runId>-<jobId>/` when opted in via `--work-dir` / `agent.workDir`) and **auto-cleans** it on completion.

---

## 6. Scaling to 70+ Apps: `include:`, `template:`, & `matrix:`

Avoid copy-pasting 70 verbose job blocks. Split layers into modular files (`include:`) and define each layer with a reusable template + compact `matrix:` table (editable as a spreadsheet in the Web UI **Editor → Matrix Table** mode).

### Modular Include (`pipelines/domains.yml`)
```yaml
stages:
  - stage: ApiDomains
    displayName: 3. API Domains
    dependsOn: [CoreLibraries]
    jobs:
      - template: ../templates/domain.yml
        with:
          configuration: "${{ parameters.configuration }}"
          runTests: "${{ parameters.runTests }}"
          matrix:
            - { name: Domain_Billing,   dependsOn: [Lib_Domain], locks: [shared-common-proj] }
            - { name: Domain_Orders,    dependsOn: [Lib_Domain], locks: [shared-common-proj] }
            - { name: Domain_Inventory, dependsOn: [Lib_Data] }
```

### Reusable Job Template (`templates/domain.yml`)
Use `${{ parameters.<key> }}` (compile-time expansion). When `${{ parameters.dependsOn }}` or `${{ parameters.locks }}` is the entire YAML scalar value, DeskCI preserves its **YAML list type** automatically!
```yaml
job: "${{ parameters.name }}"
displayName: "${{ parameters.name }}"
dependsOn: "${{ parameters.dependsOn }}"
locks: "${{ parameters.locks }}"
demands: "${{ parameters.demands }}"
steps:
  - name: Build
    cake:
      target: "Build-${{ parameters.name }}"
      exclusive: true
      args: "--configuration=${{ parameters.configuration }} --version=$(Build.BuildNumber)"
  - name: Test
    condition: "${{ parameters.runTests }}"
    pwsh: dotnet test "tests/${{ parameters.name }}.Tests" -c "${{ parameters.configuration }}" --no-build
```

---

## 7. Expressions, Variables & Build Numbering

### Compile-Time vs. Run-Time Syntax & Precedence
- **`${{ parameters.foo }}`**: Expanded when loading/validating `deskci.yml` (before scheduling). Works in job IDs, `dependsOn`, `locks`, `demands`, `condition`, and step commands.
- **`$(VarName)`**: Expanded at execution time by the agent (case-insensitive). Variable precedence (highest wins):
  `Step env:` → `Job variables:` → `Stage variables:` → `Registered Pipeline Variable Overrides` → `Root YAML variables:`.
- Variables are also injected into child process environment variables (dots/hyphens normalized to `UPPER_SNAKE_CASE`, e.g., `BUILD_BUILDNUMBER`, `DESKCI_ARTIFACTSDIR`).

### Built-In Run-Time Variables
| Variable | Environment Variable | Description |
| :--- | :--- | :--- |
| `$(Build.BuildNumber)` | `BUILD_BUILDNUMBER` | Rendered build number (e.g. `27.1.202612281`). |
| `$(Build.BuildId)` | `BUILD_BUILDID` | Monotonically increasing integer run ID. |
| `$(Build.Rev)` | `BUILD_REV` | Daily revision counter for the current build number prefix. |
| `$(Build.SourcesDirectory)` | `BUILD_SOURCESDIRECTORY` | Pipeline's source workspace path (after agent `--path-map`). |
| `$(DeskCI.Workspace)` | `DESKCI_WORKSPACE` | Pipeline's source workspace path. |
| `$(DeskCI.ArtifactsDir)` | `DESKCI_ARTIFACTSDIR` | Resolved artifacts root directory (e.g. `C:\TFS\Dev\artifacts`). |
| `$(DeskCI.PackagesDir)` | `DESKCI_PACKAGESDIR` | Standard NuPkg folder (`$(DeskCI.ArtifactsDir)/nupkg`). Overridable in `variables:`. |
| `$(DeskCI.PublishDir)` | `DESKCI_PUBLISHDIR` | Standard published apps folder (`$(DeskCI.ArtifactsDir)/publish`). Overridable in `variables:`. |
| `$(DeskCI.ContentDir)` | `DESKCI_CONTENTDIR` | Standard content/misc folder (`$(DeskCI.ArtifactsDir)/content`). Overridable in `variables:`. |
| `$(System.ArtifactsDirectory)` | `SYSTEM_ARTIFACTSDIRECTORY` | Azure DevOps-compatible alias for `DeskCI.ArtifactsDir`. |
| `$(DeskCI.JobId)` | `DESKCI_JOBID` | Current job ID. |
| `$(DeskCI.StageId)` | `DESKCI_STAGEID` | Current stage ID. |
| `$(UpstreamJob.MyVar)` | `UPSTREAMJOB_MYVAR` | Dynamic output variable emitted by an upstream `dependsOn` job. |

### Build Number Format Tokens (`buildNumberFormat`)
- `$(Date:yyyyMMdd)` — Supports `.NET` date tokens (`yyyy`, `yy`, `MM`, `dd`, `HH`, `mm`, `ss`).
- `$(Rev:r)`, `$(Rev:rr)`, `$(Rev:rrr)` — 1-based counter persisted in SQLite, automatically resetting to `1` whenever the rendered date/prefix changes.
- `$(Major)`, `$(Minor)` — Resolved from pipeline variable overrides or top-level YAML `variables:`.
- Example: `"$(Major).$(Minor).$(Date:yyyyMMdd)$(Rev:r)"` → `27.1.202612281`, `27.1.202612282`, and `27.1.202612291` the next day.

### Conditions (`condition:`)
Supported values: `true`, `false`, `succeeded()`, `failed()`, `always()`, `eq(a, b)`, `ne(a, b)`.

---

## 8. Azure DevOps `##vso[...]` Commands & Compiler Issues

DeskCI agents automatically parse standard stdout directives and MSBuild/Roslyn diagnostics:
- **Set dynamic variable (same job or downstream jobs):**
  ```powershell
  Write-Host "##vso[task.setvariable variable=PackageVersion;isOutput=true]$(Build.BuildNumber)"
  ```
  Downstream jobs that depend on this job receive `$(JobId.PackageVersion)`.
- **Prepend a directory to `PATH` for subsequent steps in the job:**
  ```powershell
  Write-Host "##vso[task.prependpath]$(Build.SourcesDirectory)\tools\ilmerge"
  ```
- **Log structured warning or error (surfaced in the UI Issues panel):**
  ```powershell
  Write-Host "##vso[task.logissue type=warning]Deprecated target used"
  Write-Host "##vso[task.logissue type=error]Missing required SDK"
  ```
- **Automatic Compiler Error Detection:** Standard MSBuild/C#/VB lines matching `error CS1234:` / `error MSB1234:` / `warning CS1234:` are automatically extracted into the job's **Issues** box.

---

## 9. CLI Commands, Settings & Multi-Agent Recipes

```powershell
# Launch DeskCI using your centralized ~/.deskci registry (from any directory!)
deskci up --workers 4 --open

# Or import/run a specific pipeline file & workspace on first launch
deskci up -f C:\pipelines\suite\deskci.yml --workspace C:\TFS\Dev --workers 4 --open

# Override central DeskCI home (default ~/.deskci; env: DESKCI_HOME)
deskci up --data D:\DeskCIHome --workers 4 --open

# Standalone server bound for LAN / WSL agents
deskci server --listen 0.0.0.0:5050

# Join extra Windows agents with capability tags
deskci agent run --server http://127.0.0.1:5050 --name win-biztalk --slots 2 --tags vs2022,biztalk,msbuild

# Join a WSL / Linux agent with Windows-to-WSL path mapping
./deskci-linux-amd64 agent run --server http://<win-host>:5050 --name wsl-1 --slots 2 --path-map "C:\TFS=/mnt/c/TFS"

# All-in-one with an auto-started WSL companion Linux agent
deskci up --workers 4 --wsl-distro Ubuntu --wsl-slots 2 --open

# Install / manage an agent as a Windows Service or Linux systemd unit
deskci agent service install --server http://127.0.0.1:5050 --name win-svc-1 --slots 4 --tags vs2022,dotnet10
deskci agent service start --name win-svc-1
deskci agent service status --name win-svc-1

# Shared Worker Pool Broker (e.g. lightweight AKS container via deploy/broker/Dockerfile)
deskci broker --listen 0.0.0.0:5060 --token <shared-secret>

# Register a dev machine's shared worker with guardrails (CPU/RAM opt-out + temp auto-cleanup)
deskci agent run --broker http://deskci-broker.internal:5060 --token <shared-secret> --slots 2 --max-cpu 70 --min-free-ram-mb 2048

# Pause / Resume / Evict borrowed work on the host dev machine (zero-CGO localhost control API at 127.0.0.1:5077)
deskci agent pause --minutes 60
deskci agent resume
deskci agent evict            # Terminates borrowed jobs; orchestrators auto-requeue them!
deskci agent status

# Trigger targeted or downstream-impact builds against the active pipeline
deskci run --target App_BillingWeb,App_OrderPortal
deskci run --from Lib_Data --param configuration=Release --fail-fast
deskci run --no-cache

# Stop DeskCI: press Ctrl+C in its terminal, or from another PowerShell prompt:
Stop-Process -Name deskci

# Validate YAML & DAG acyclicity without running anything
deskci validate -f deskci.yml

# Export JSON Schema for IDE / AI tooling
deskci schema -o deskci.schema.json
```

Global settings (such as **Central Pipelines Storage Root** under `~/.deskci/pipelines`, **Visual Studio `devenv.exe` Path** / `DESKCI_DEVENV_EXE`, **Default `MSBuild.exe` Path** / `DESKCI_MSBUILD_EXE`, and `docker`/`helm`/`kubectl` paths) can be viewed, edited (with native **Browse** pickers), and reset to startup defaults on the Web UI **Settings** tab (`GET/PUT /api/config`).

Completed, failed, or cancelled build runs can be removed from the UI via the **Delete** button in the run header (or `DELETE /api/runs/{id}`), which deletes the SQLite records along with `<dataDir>/logs/<runId>` and `<dataDir>/artifacts/<runId>`. Active `running` builds must be cancelled first.

### Mid-Run Retry & Step-Level Resume (`v0.3.10`)
- **Retry Failed & Downstream** (`POST /api/runs/{id}/retry`): Re-runs all failed/cancelled jobs and their skipped downstream dependents after a run completes.
- **Mid-run per-job Retry** (`POST /api/runs/{id}/jobs/{jobId}/retry`): Click **`Retry Job`** inside a failed job's **Log Viewer** to retry that job and immediately unblock its downstream dependents **even while other unrelated branches are still running** — keeping the **exact same `buildId` and `buildNumber`** and incrementing `attempt`.
- **Step-level resume** (`{ "fromStep": N }`): Click **`Retry from step N`** on any failed/cancelled step header after step 1 to skip earlier `succeeded` steps (while preserving earlier `tool:` `PATH` entries) and resume directly at step `N`.

---

## 10. Best Practices Checklist for Authoring .NET Pipelines

1. **Prevent `bin/`/`obj/` collisions:** If two `.sln` files share a `.csproj`/`.vbproj` and build in parallel on the same workstation, either extract the shared project into an upstream job + build downstream with `--no-dependencies`, OR tag both jobs with the same `locks: [shared-proj-name]`.
2. **Use `exclusive: true` on Cake steps:** Let DeskCI schedule the DAG across parallel slots instead of letting each Cake invocation rebuild upstream dependencies redundantly.
3. **Route legacy vs. modern workloads with `demands:`:** Tag Windows-only legacy jobs (`.NET Framework`, WebForms `aspnet_compiler`, BizTalk `.btproj`) with `demands: [os=windows, tag=vs2022]` while allowing modern `.NET 10` jobs to run on any Windows or WSL/Linux agent.
4. **Clone pipelines when branches diverge:** Use the top-bar **Clone** button to give `Hotfix` or `Release` branches their own snapshot of `deskci.yml` + `Major`/`Minor` variable overrides while `Dev` continues to evolve.
5. **Always validate before running:** Run `deskci validate` (or check the Web UI **Editor → Live DAG Preview**) to verify zero dependency cycles and zero unknown job references.

---

## 11. Built-In MCP Server (Connect Your AI Assistant)

Every running DeskCI server (`deskci up` or `deskci server`) automatically exposes a **Streamable HTTP MCP** endpoint at **`/mcp`**—no separate process required!

### Client Configuration (VS Code / Cursor / Claude / Antigravity)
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

### Exposed MCP Tools & Resources
| Tool / Resource | Purpose |
| :--- | :--- |
| `deskci_list_pipelines` | Lists all registered pipelines (`Dev`, `Main`, `Hotfix`, other repos), their YAML folders, `workspaceDir` paths, variable overrides, and active pipeline ID. |
| `deskci_get_syntax_guide` | Returns this complete YAML reference guide. |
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

## 12. Shared Worker Pool Broker (`deskci broker`) & Host Guardrails (`v0.4.0`)

DeskCI lets a team share idle developer workstation capacity through a **lightweight registration/mediation broker** built into the **same zero-CGO `deskci` binary** — each developer still runs their own local orchestrator and UI.

### Architecture (Hybrid Broker → Direct Worker Connection)
1. Volunteer developer machines run a background agent registered with **`deskci broker`** (e.g. a tiny AKS container using [deploy/broker/Dockerfile](../deploy/broker/Dockerfile)).
2. The broker tracks each worker's `capabilities`, `slots`, `busySlots`, `paused` / `pausedUntil`, and guardrail thresholds (`maxCpu`, `minFreeRamMB`).
3. When a developer's local orchestrator requests a lease (`POST /api/broker/lease`), the broker picks an eligible, unpaused, idle worker and sends it a **`ConnectDirective`** telling it to dial out **directly** to the requesting developer's orchestrator.
4. Once connected, **`sources.zip`, HTTP artifacts, logs, and job completion flow directly** between the orchestrator and worker (zero build traffic passes through the broker).

### Deploying the Broker (AKS / Docker)
```powershell
# Cross-compile Linux binary (already included in GitHub Releases as deskci-linux-amd64)
.\build.ps1 -SkipUI -SkipTests -CrossCompile

# Build tiny Alpine container image from deploy/broker/Dockerfile
docker build -f deploy/broker/Dockerfile -t myacr.azurecr.io/deskci-broker:v0.4.0 dist/

# Or run standalone
deskci broker --listen 0.0.0.0:5060 --token <shared-secret>
```

### Registering a Shared Worker with Guardrails
```powershell
deskci agent run `
  --broker http://deskci-broker.internal:5060 `
  --token <shared-secret> `
  --slots 2 `
  --max-cpu 70 `
  --min-free-ram-mb 2048 `
  --control-listen 127.0.0.1:5077
```
- **Ephemeral workspace cleanup:** Borrowed `sources: sync` jobs execute in `<temp>/deskci-src/<runId>-<jobId>/` by default (or `<workDir>/<runId>-<jobId>/` when opted in via `--work-dir` / `agent.workDir`) and automatically delete the folder when finished.
- **Zero-CGO host control API (`127.0.0.1:5077`) & CLI** (ready for a future Windows-only tray helper without breaking Linux/WSL cross-compilation):
  ```powershell
  deskci agent status
  deskci agent pause --minutes 60   # Broker stops sending new leases immediately
  deskci agent resume
  deskci agent evict                # Kills borrowed jobs right away; orchestrators auto-requeue!
  ```
- **Automatic eviction re-queue:** When a host developer evicts borrowed work, the worker reports `status: "evicted"` and the requesting orchestrator **automatically releases the slot/locks and re-queues the job** without failing the build.

### Orchestrator UI & Settings Integration
1. Set **Broker URL** (`DESKCI_BROKER_URL`) and **Broker Auth Token** (`DESKCI_BROKER_TOKEN`) under **Settings → Shared Worker Pool (Broker)**.
2. Open the **Agents** tab to view the **Shared Worker Pool** section, live worker slots/tags, and **Pause 1h / Resume** controls right inside the same UI you use for local builds.

### Broker HTTP Endpoints (Authenticated via `Authorization: Bearer <token>` or `?token=`)
| Endpoint | Description |
| :--- | :--- |
| `GET /healthz` | Unauthenticated liveness probe for Kubernetes / AKS. |
| `GET /api/broker/workers` | Lists all registered pool workers, slot usage, and pause state. |
| `GET /api/broker/k8s` | Returns non-secret Kubernetes Job spawner config (`enabled`, `namespace`, base images, `maxJobs`, `ttlSeconds`, `binaryEndpoints`). |
| `GET /api/broker/agent/{os}/{arch}` | Downloads the Linux (`deskci-linux-amd64`) or Windows (`deskci-windows-amd64.exe`) agent binary so vanilla Kubernetes `initContainer`s can stage it without custom init images. |
| `GET /api/broker/workers/{id}/ws` | Outbound WebSocket from a pool worker for heartbeats and `ConnectDirective`s. |
| `POST /api/broker/workers/{id}/heartbeat` | HTTP heartbeat update (`busySlots`, `cpuPct`, `freeRamMB`, `paused`). |
| `POST /api/broker/workers/{id}/pause` | Pauses (`{"paused": true, "durationMinutes": 60}`) or resumes (`{"paused": false}`) a worker. |
| `POST /api/broker/lease` | Matches an eligible worker for `{ orchestratorUrl, runId, jobId, demands }` and sends a `ConnectDirective`. |

### Kubernetes Ephemeral Job Agents (`v0.4.8+`, Vanilla `initContainer` Download in `v0.4.11+`)
When no idle shared pool worker is available, `deskci broker` can spawn **ephemeral Kubernetes `batch/v1` Jobs** (Linux or Windows) using **stock Microsoft .NET SDK images** (`mcr.microsoft.com/dotnet/sdk:10.0` / `mcr.microsoft.com/dotnet/sdk:10.0-nanoserver-ltsc2022`) — **no custom init images required**:

- The broker image (`deploy/broker/Dockerfile`) bundles both `deskci-linux-amd64` and `deskci-windows-amd64.exe`, served at **`GET /api/broker/agent/linux/amd64`** and **`GET /api/broker/agent/windows/amd64`**.
- Set `DESKCI_K8S_ENABLED=true`, `DESKCI_K8S_BROKER_URL=http://deskci-broker.deskci.svc:5060`, and `DESKCI_K8S_BROKER_TOKEN_SECRET=deskci-broker-secret` (optional: `DESKCI_K8S_LINUX_INIT_IMAGE` / `DESKCI_K8S_WINDOWS_INIT_IMAGE` remain supported for legacy copy mode).
- Each spawned pod mounts two `emptyDir` volumes: `deskci-bin` (`/deskci` or `C:\deskci`) for the downloaded binary and `deskci-work` (`/work` or `C:\work`) for writable build storage (`--work-dir`).
- Each pod runs `deskci agent run --max-jobs 1`, sends `lease_ack`, exits `0` after completing its job, is auto-removed from the orchestrator Agents list, and is garbage-collected via `ttlSecondsAfterFinished`.
- Full RBAC manifest: `deploy/broker/k8s-rbac.yaml`.
- Full setup guide & complete Deployment YAML: `docs/kubernetes-job-agents.md`.
- Check broker K8s status via `GET /api/broker/k8s`.

### Orchestrator Build Modes & Agent Cleanup (`v0.4.3+`)
- **Build Modes (per-run):**
  - `incremental` (default): Preserves prior build outputs and respects content-hash caching.
  - `clean`: Performs **one-time cleanup at run start** (removing `bin/`, `obj/`, `TestResults/`, generated `.nupkg`/artifacts, and optionally package-cache entries), then builds and publishes prerequisites normally across all jobs.
  - `resume`: Preserves outputs and retries from the selected failed step (`clean` and `resume` are mutually exclusive).
- **Agent lifecycle & cleanup:**
  - **Persistent agents** (`--max-jobs 0`) use a deterministic ID (`sha256(host:name)` for regular agents; `sha256(host:name:pool)` for broker pool workers) so restarts reuse the existing row. Use **Clear Offline** (`POST /api/agents/clear-offline`) or `DELETE /api/agents/{id}` to remove stale offline entries.
  - **Ephemeral agents** (`--max-jobs 1`, used by broker-leased workers and Kubernetes Job pods) register with `ephemeral: true`, appear live during their job, exit `0` when done, and are **automatically deleted** from SQLite and the UI (`agent_removed`) on disconnect.
- **Stop Server:** Click **Stop Server** in **Settings** (`POST /api/system/shutdown`) to shut down gracefully from the UI.

### Build-Scoped NuGet V3 Artifact Feed (`v0.5.0+`)
Every run exposes a minimal **NuGet V3 flat-container feed** backed by the canonical per-run artifact store (`<dataDir>/artifacts/<runId>/nupkg/`) — so downstream Linux/Windows container jobs can `dotnet restore` only the packages they need over HTTP instead of copying the entire package directory:

- **Endpoints:**
  - `GET /api/runs/{id}/nuget/v3/index.json` — Service index (`PackageBaseAddress/3.0.0`).
  - `GET /api/runs/{id}/nuget/v3/flatcontainer/{pkgid}/index.json` — Available versions (case-insensitive).
  - `GET /api/runs/{id}/nuget/v3/flatcontainer/{pkgid}/{version}/{file}` — Immutable `.nupkg` bytes (`Cache-Control: immutable`).
  - `GET /api/runs/{id}/nuget/stats` — Feed metrics (`packagesCount`, `requests`, `bytesServed`, `hits`, `misses`).
- **Immutability & lifecycle:**
  - `PUT /api/runs/{id}/artifacts/nupkg/{file}` extracts `<id>` and `<version>` from the `.nuspec`, computes SHA-256, rejects conflicting digests (`409 Conflict`), and accepts byte-identical re-uploads (`200 OK`).
  - Feed becomes read-only once the run finishes (`409` on further `PUT`s), and is isolated per run.
  - Existing `publish: name=nupkg` and `download: name=nupkg` continue working side-by-side.
- **Injected run variables:**
  - `DESKCI_NUGET_FEED_URL` / `$(DeskCI.NuGetFeedUrl)` = `http(s)://<orchestrator>/api/runs/<runId>/nuget/v3/index.json`.
  - `DESKCI_NUGET_FEEDS` = ordered JSON list (`deskci-run` → configured static feeds → `nuget.org`).
  - `DESKCI_NUGET_CONFIG` / `$(DeskCI.NuGetConfig)` = path to an **auto-generated temp `NuGet.config`** created at job start (with `<clear />`, `deskci-run`, all static feeds, and `nuget.org`) and deleted automatically when the job finishes.

#### Persistent Read-Only Static NuGet Feeds (`nugetFeeds:`)
Expose checked-in `.nupkg` folders (e.g. `QFrame/BinaryPackages/nupkg`) as persistent read-only V3 feeds so remote Kubernetes pods query only what they need instead of syncing the entire folder:

```yaml
# deskci.yml (per-pipeline; relative paths resolve from workspaceDir)
# Also supported globally in deskci.config.yml
nugetFeeds:
  - name: binary-packages
    path: QFrame/BinaryPackages/nupkg
```
- `GET /api/nuget/feeds` — Lists all registered static feeds and their `indexUrl`.
- `GET /api/nuget/feeds/{name}/v3/index.json`
- `GET /api/nuget/feeds/{name}/v3/flatcontainer/{pkgid}/index.json`
- `GET /api/nuget/feeds/{name}/v3/flatcontainer/{pkgid}/{version}/{file}`

```powershell
# Using the auto-generated aggregated NuGet.config in PowerShell or bash:
dotnet restore MySolution.sln --configfile $env:DESKCI_NUGET_CONFIG
```

```xml
<!-- Example run-scoped NuGet.config -->
<configuration>
  <packageSources>
    <clear />
    <add key="deskci-run" value="%DESKCI_NUGET_FEED_URL%" />
    <add key="nuget.org" value="https://api.nuget.org/v3/index.json" />
  </packageSources>
</configuration>
```

### Azure Artifacts npm Proxy (`v0.5.0+`)
For Linux/Windows container builds consuming private Azure Artifacts npm packages without putting a PAT in YAML, source trees, `package-lock.json`, or containers:

- **Configure on the orchestrator** (Settings → **Azure Artifacts npm Proxy**, or env vars):
  - `DESKCI_AZURE_NPM_REGISTRY` (default: `https://pkgs.dev.azure.com/TriZettoT3/QNXT/_packaging/QNXT/npm/registry/`)
  - `DESKCI_AZURE_NPM_PAT` (optional — masked in Settings API/UI and never logged or sent to containers)
- **Credential lookup order (strictly server-side):**
  1. Explicit PAT (`npm_pat` in Settings or `DESKCI_AZURE_NPM_PAT`) → sends `Authorization: Basic`.
  2. Local user `.npmrc` (`NPM_CONFIG_USERCONFIG` or `~/.npmrc` / `%USERPROFILE%\.npmrc`) → matches the **longest host + path prefix** of `DESKCI_AZURE_NPM_REGISTRY` (supports `username` + base64 `_password`, `_auth`, and `_authToken`). Credentials are **only** sent to that matching upstream feed, never to `registry.npmjs.org`.
  3. If neither is configured, the proxy returns `503 Service Unavailable`. If a cached `.npmrc` token expires and Azure returns `401`, the proxy returns `401` with a hint to rerun `vsts-npm-auth`.
- **Authenticating the orchestrator with `vsts-npm-auth` (no PAT needed):**
  1. In Azure DevOps, go to **Artifacts → your npm feed → Connect to feed → npm** to copy your feed's `.npmrc` snippet.
  2. Save just the feed URL into a dedicated seed `.npmrc` (no need to piggyback on a project folder with `package.json`), for example `~/.deskci/azure-npm/.npmrc`:
     ```ini
     registry=https://pkgs.dev.azure.com/TriZettoT3/QNXT/_packaging/QNXT/npm/registry/
     always-auth=true
     ```
  3. Run `vsts-npm-auth` against that file on the orchestrator host (Windows):
     ```powershell
     vsts-npm-auth -config "$HOME\.deskci\azure-npm\.npmrc"
     ```
     Complete the interactive sign-in popup; `vsts-npm-auth` writes the credentials into your user profile's `%USERPROFILE%\.npmrc`, which DeskCI picks up automatically.
  4. When the cached token expires (proxy logs `401`), rerun the same command (or configure a PAT for unattended servers).
- **Run-scoped proxy endpoint:** `GET /api/runs/{id}/npm/{rest...}` (active runs only — returns `410 Gone` once finished).
  - Injects `Authorization` server-side only (never logged or forwarded to containers).
  - Rewrites `dist.tarball` URLs in metadata responses so scoped packages and tarballs always route back through the proxy.
  - Caches immutable `.tgz` tarballs under `<dataDir>/cache/npm/` and metadata in memory for `60s`.
- **Injected run variables:** `DESKCI_NPM_PROXY_URL` / `$(DeskCI.NpmProxyUrl)` and `DESKCI_AZURE_NPM_REGISTRY` (never the PAT or `.npmrc` token).
- **Ephemeral `package-lock.json` / `.npmrc` rewriting:** Inside remote `sources: sync` temp workspaces only, Azure Artifacts URLs in `package-lock.json` and `.npmrc` are rewritten to `DESKCI_NPM_PROXY_URL` (never modifying your local repository).

---

## 13. Startup Configuration File (`deskci.config.yml`) & Multiple Windows Services

To run **multiple Windows services** (or standalone processes) using the **same `deskci.exe`** with different settings, place a **`deskci.config.yml`** (or `deskci.config.yaml`) file in each service's **working (startup) directory**.

> **Why not `deskci.yml`?** `deskci.yml` is reserved for **pipeline** definitions. Using `deskci.config.yml` avoids collisions when launching `deskci` inside a source repository.

### Precedence Rules
1. **Explicit CLI flags** (e.g., `--server`, `--slots`, `--listen`, `--token`) — **highest priority**
2. **`deskci.config.yml`** in the working (startup) directory
3. **Environment variables** (`DESKCI_HOME`, `DESKCI_PIPELINES_DIR`, `DESKCI_BROKER_TOKEN`) — **do NOT override `deskci.config.yml`**
4. **Built-in defaults**

### Log Redirection (NSSM-Style `stdoutLog` / `stderrLog`)
If `stdoutLog` and/or `stderrLog` are set, DeskCI creates parent directories as needed, opens the files in append mode, and redirects `os.Stdout`, `os.Stderr`, and Go's standard `log` output. Relative paths resolve relative to the directory containing `deskci.config.yml`. Setting both to the same file shares a single file handle.

### Full Example (`deskci.config.yml`)
```yaml
# Optional stdout/stderr capture (relative paths resolve from this file's directory)
stdoutLog: logs/stdout.log
stderrLog: logs/stderr.log

# Optional shared HTTPS/TLS configuration (also supported nested under server:, up:, or broker:)
# tls:
#   pfxFile: certs/wildcard.pfx
#   pfxPassword: "<password>"     # or env: DESKCI_TLS_PFX_PASSWORD
#   # certFile: certs/fullchain.pem
#   # keyFile: certs/privkey.pem
#   # thumbprint: "AB12CD34..."   # Windows Cert:\LocalMachine\My or CurrentUser\My

# Settings for `deskci agent run`
agent:
  name: build-agent-1
  server: http://orchestrator:5050
  slots: 4
  tags: [vs2022, dotnet10]
  # Optional opt-in base folder for synced job workspaces (relative to this file's dir).
  # Defaults to <temp>/deskci-src/ when omitted.
  # workDir: _work
  pathMaps:
    - C:\src=/mnt/c/src
  # Or register as a shared pool worker via `deskci broker`:
  # broker: http://deskci-broker:5060
  # token: my-shared-secret
  # controlListen: 127.0.0.1:5077
  # maxCpu: 70
  # minFreeRamMb: 2048

# Settings for `deskci server`
server:
  listen: 0.0.0.0:5050
  publicUrl: http://vm114.corp.local:5050
  dataDir: ./data
  pipelinesDir: ./pipelines
  workspaceDir: C:\src   # alias: workspace
  file: deskci.yml

# Settings for `deskci up`
up:
  listen: 127.0.0.1:5050
  publicUrl: http://vm114.corp.local:5050
  workers: 4
  dataDir: ./data
  pipelinesDir: ./pipelines
  workspaceDir: C:\src   # alias: workspace
  file: deskci.yml
  tags: [local]
  open: false
  run: false
  wslDistro: ""
  wslSlots: 2
  wslBinary: ""
  wslPathMaps: []

# Settings for `deskci broker`
broker:
  listen: 0.0.0.0:5060
  token: my-shared-secret
```

### Installing Multiple Windows Services Sharing One `deskci.exe`
Create one startup folder per service, each with its own `deskci.config.yml`:
```text
C:\deskci\deskci.exe
C:\deskci\services\agent-a\deskci.config.yml
C:\deskci\services\agent-b\deskci.config.yml
```

Install each service using `--working-dir` (no NSSM required):
```powershell
deskci agent service install --service-name deskci-agent-a --display-name "DeskCI Agent A" --working-dir C:\deskci\services\agent-a
deskci agent service install --service-name deskci-agent-b --display-name "DeskCI Agent B" --working-dir C:\deskci\services\agent-b

deskci agent service start --service-name deskci-agent-a
deskci agent service start --service-name deskci-agent-b
```

When `deskci.config.yml` exists in `--working-dir`, `deskci agent service install` loads its `agent` section and embeds the explicit `agent run --broker ...` (for shared broker workers) or `agent run --server ...` (for regular agents) arguments into the Windows Service binary path—so broker workers always launch as pool workers (appearing under `/api/pool/workers`, never `/api/agents`). After editing `deskci.config.yml`, re-run `service install` (or `uninstall` + `install`) if you changed service binary-path flags.

### Verifying Windows Services (Regular vs. Shared Broker Workers)
```powershell
# 1. Confirm the service binary path shows `agent run --broker ...` (NOT bare `agent run`)
sc.exe qc deskci-agent-a

# 2. Check service status via DeskCI or Windows SCM
deskci.exe agent service status --service-name deskci-agent-a
Get-Service deskci-agent-*

# 3. Verify broker workers appear under /api/pool/workers (NOT /api/agents)
Invoke-RestMethod http://localhost:5050/api/pool/workers | ConvertTo-Json -Depth 5
Invoke-RestMethod http://localhost:5050/api/agents | ConvertTo-Json -Depth 5

# 4. Verify the orchestrator advertised URL when using publicUrl
Invoke-RestMethod http://localhost:5050/api/health
```

### Example: Re-Registering Multiple Shared Broker Worker Services
```powershell
# Stop & remove old services (e.g. if previously installed with bare `agent run`)
foreach ($svc in @('deskci-agent-a1', 'deskci-agent-a2')) {
  deskci.exe agent service stop --service-name $svc
  deskci.exe agent service uninstall --service-name $svc
}

# Reinstall each pointing at its own folder containing deskci.config.yml
deskci.exe agent service install --service-name deskci-agent-a1 --working-dir C:\deskci\services\a1
deskci.exe agent service install --service-name deskci-agent-a2 --working-dir C:\deskci\services\a2

deskci.exe agent service start --service-name deskci-agent-a1
deskci.exe agent service start --service-name deskci-agent-a2
```

### Optional HTTPS / TLS (Wildcard PFX/P12, PEM, or Windows Certificate Store)
`deskci up`, `deskci server`, and `deskci broker` all support pure-Go TLS 1.2+ (`CGO_ENABLED=0`) via **PFX/PKCS#12**, **PEM (`.crt`/`.key`)**, or **Windows Certificate Store thumbprint** (`Cert:\LocalMachine\My` / `Cert:\CurrentUser\My`):

```yaml
# Example: PFX/P12 wildcard cert in deskci.config.yml
tls:
  pfxFile: certs/wildcard.pfx
  pfxPassword: "<password>"   # or omit and set DESKCI_TLS_PFX_PASSWORD

server:
  listen: 0.0.0.0:5050
  publicUrl: https://vm114.corp.local:5050
```

```powershell
# CLI examples:
# 1. PFX / P12 (or pass a .pfx directly to --tls-cert without --tls-key)
deskci.exe server --listen 0.0.0.0:5050 --public-url https://vm114.corp.local:5050 --tls-pfx C:\certs\wildcard.pfx --tls-pfx-password "<password>"

# 2. PEM certificate + private key
deskci.exe server --listen 0.0.0.0:5050 --public-url https://vm114.corp.local:5050 --tls-cert C:\certs\fullchain.pem --tls-key C:\certs\privkey.pem

# 3. Windows Certificate Store thumbprint (exported in-memory only; never written to disk)
deskci.exe server --listen 0.0.0.0:5050 --public-url https://vm114.corp.local:5050 --tls-thumbprint AB12CD34EF56...
```
When TLS is enabled, `serverURL` automatically defaults to `https://` unless `--public-url` / `publicUrl` is explicitly set. Section-level `tls:` overrides top-level `tls:`, and explicit CLI flags override both.
