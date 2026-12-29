# DeskCI YAML Pipeline Reference & AI Authoring Guide

> **For AI Assistants:** DeskCI is a local-first, VCS-agnostic (TFVC, Git, or plain folders) distributed build orchestrator modeled after Azure DevOps Pipelines. Use this guide and the JSON Schema (`/api/schema` or `deskci schema`) to author valid `deskci.yml` pipelines, modular `include:` files, and reusable `template:` + `matrix:` files. Always validate generated pipelines with `deskci validate -f deskci.yml`.

---

## 1. Quick Mental Model

A DeskCI pipeline is a **Directed Acyclic Graph (DAG)** of:
`Pipeline (deskci.yml)` → `Stages` → `Jobs` → `Steps`

- **Single Root Entry Point per Pipeline:** Each pipeline has a root `deskci.yml` (which can pull in modular `pipelines/*.yml` via `include:` and reusable job blueprints via `template:`).
- **Centralized `~/.deskci` Home & Multi-Pipeline Registry:** By default, DeskCI stores its SQLite database, logs, and managed pipeline YAML folders under `~/.deskci/pipelines/<slug>/`—keeping local build configs out of TFVC/Git until you choose otherwise. Register multiple pipelines (e.g., `Suite - Dev`, `Suite - Main`, `Suite - Hotfix 27.1`, or separate projects), point each at its own **Source Workspace Folder** (`C:\TFS\Dev` vs. `C:\TFS\Hotfix-27.1`), set **Pipeline Variable Overrides** (`Major`, `Minor`), and **Clone** pipelines in one click as branches drift over time.
- **Fine-Grained Parallelism:** `dependsOn` works at **both** Stage and Job levels. If a job in Stage B declares explicit `dependsOn: [Lib_Domain]` (a job in Stage A), it starts **immediately** when `Lib_Domain` succeeds without waiting for unrelated jobs in Stage A. If a job omits `dependsOn`, it automatically waits on all jobs in its stage's upstream stages.
- **Collision-Free Local Parallelism:** Multiple local agents share the developer's working tree (no multi-GB copying). Use `locks:` (named semaphores) to serialize any two jobs that touch the same shared `.csproj`/`.vbproj` (`bin/`/`obj/`), NuGet restore, or LocalDB.
- **Failure Handling:** By default, independent branches continue running when one job fails, while only transitive downstream dependents are marked `skipped`. Developers fix the bug and click **Retry Failed & Downstream** without rebuilding already-passed jobs.

---

## 2. Root Pipeline Schema (`deskci.yml`)

```yaml
name: Enterprise .NET Suite                     # Display name in UI/CLI
buildNumberFormat: "27.1.$(Date:yyyyMMdd)$(Rev:r)" # Azure DevOps-style run version
artifactsDir: artifacts/nupkg                   # Shared local/HTTP artifact directory

parameters:
  - name: configuration
    displayName: Build Configuration
    type: string                                # string | boolean | number
    default: Debug
    values: [Debug, Release]                    # Optional enum choices (renders dropdown in UI)
  - name: runTests
    displayName: Run Unit Tests
    type: boolean
    default: true

variables:
  Major: "27"
  Minor: "1"
  DOTNET_CLI_TELEMETRY_OPTOUT: "1"

# Named concurrency limits (semaphores). Any undeclared lock referenced on a job defaults to 1.
locks:
  nuget-restore: 1
  shared-common-proj: 1
  localdb-tests: 2

# Merge modular stage/job YAML files into this single root pipeline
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

## 3. Stages & Jobs Reference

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
| `condition` | `string` | No | Job execution condition (`true`, `false`, `eq(a,b)`, `ne(a,b)`). |
| `workingDirectory` | `string` | No | Relative to workspace root (or absolute). |
| `timeoutMinutes` | `int` | No | Kills the entire process tree if exceeded. |
| `continueOnError` | `bool` | No | Reserved for non-blocking jobs. |
| `variables` | `map[string]string` | No | Job-scoped variables (also injected as env vars). |
| `steps` | `list` | Yes | Ordered list of steps executed sequentially on the assigned agent slot. |

---

## 4. Step Types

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

### Cake .NET Step (`cake`)
First-class support for decomposing monolithic Cake builds while keeping targets portable back to Azure DevOps:
```yaml
- name: Build Billing Domain
  cake:
    script: build.cake                 # Optional (omit if using default build.cake)
    target: Build-Domain-Billing       # Passed as --target="Build-Domain-Billing"
    exclusive: true                    # Passes --exclusive so DeskCI owns the DAG!
    args: "--configuration=${{ parameters.configuration }} --version=$(Build.BuildNumber)"
    command: dotnet cake               # Optional override (default: "dotnet cake")
```

### Artifact Steps (`publish`, `download`)
On same-machine local agents, artifacts targeting `default`/`nupkg` map directly to `artifactsDir` with zero network copy; remote/WSL agents transfer files over HTTP (`/api/runs/{id}/artifacts/...`).
```yaml
- name: Publish NuPkgs
  publish:
    name: nupkg
    path: "artifacts/nupkg/Suite.Foundation.*.nupkg"

- name: Ensure NuPkgs Available
  download:
    name: nupkg
    path: "artifacts/nupkg"
```

---

## 5. Scaling to 70+ Apps: `include:`, `template:`, & `matrix:`

Avoid copy-pasting 70 verbose job blocks. Split layers into modular files (`include:`) and define each layer with a reusable template + compact `matrix:` table.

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

## 6. Expressions, Variables & Build Numbering

### Compile-Time vs. Run-Time Syntax
- **`${{ parameters.foo }}`**: Expanded when loading/validating `deskci.yml` (before scheduling). Works in job IDs, `dependsOn`, `locks`, `demands`, `condition`, and step commands.
- **`$(VarName)`**: Expanded at execution time by the agent (case-insensitive). Also injected into child process environment variables (dots/hyphens normalized to `UPPER_SNAKE_CASE`, e.g., `BUILD_BUILDNUMBER`, `DESKCI_ARTIFACTSDIR`).

### Built-In Run-Time Variables
| Variable | Environment Variable | Description |
| :--- | :--- | :--- |
| `$(Build.BuildNumber)` | `BUILD_BUILDNUMBER` | Rendered build number (e.g. `27.1.202612281`). |
| `$(Build.BuildId)` | `BUILD_BUILDID` | Monotonically increasing integer run ID. |
| `$(Build.Rev)` | `BUILD_REV` | Daily revision counter for the current build number prefix. |
| `$(Build.SourcesDirectory)` | `BUILD_SOURCESDIRECTORY` | Workspace root path (after agent `--path-map`). |
| `$(DeskCI.Workspace)` | `DESKCI_WORKSPACE` | Workspace root path. |
| `$(DeskCI.ArtifactsDir)` | `DESKCI_ARTIFACTSDIR` | Resolved artifacts directory (e.g. `C:\src\artifacts\nupkg`). |
| `$(System.ArtifactsDirectory)` | `SYSTEM_ARTIFACTSDIRECTORY` | Azure DevOps-compatible alias for `DeskCI.ArtifactsDir`. |
| `$(DeskCI.JobId)` | `DESKCI_JOBID` | Current job ID. |
| `$(DeskCI.StageId)` | `DESKCI_STAGEID` | Current stage ID. |
| `$(UpstreamJob.MyVar)` | `UPSTREAMJOB_MYVAR` | Dynamic output variable emitted by an upstream `dependsOn` job. |

### Build Number Format Tokens (`buildNumberFormat`)
- `$(Date:yyyyMMdd)` — Supports `.NET` date tokens (`yyyy`, `yy`, `MM`, `dd`, `HH`, `mm`, `ss`).
- `$(Rev:r)`, `$(Rev:rr)`, `$(Rev:rrr)` — 1-based counter persisted in SQLite, automatically resetting to `1` whenever the rendered date/prefix changes.
- `$(Major)`, `$(Minor)` — Any top-level `variables:` entry.
- Example: `"$(Major).$(Minor).$(Date:yyyyMMdd)$(Rev:r)"` → `27.1.202612281`, `27.1.202612282`, and `27.1.202612291` the next day.

### Conditions (`condition:`)
Supported values: `true`, `false`, `succeeded()`, `failed()`, `always()`, `eq(a, b)`, `ne(a, b)`.

---

## 7. Azure DevOps `##vso[...]` Commands & Compiler Issues

DeskCI agents automatically parse standard stdout directives and MSBuild/Roslyn diagnostics:
- **Set dynamic variable (same job or downstream jobs):**
  ```powershell
  Write-Host "##vso[task.setvariable variable=PackageVersion;isOutput=true]$(Build.BuildNumber)"
  ```
  Downstream jobs that depend on this job receive `$(JobId.PackageVersion)`.
- **Log structured warning or error (surfaced in the UI Issues panel):**
  ```powershell
  Write-Host "##vso[task.logissue type=warning]Deprecated target used"
  Write-Host "##vso[task.logissue type=error]Missing required SDK"
  ```
- **Automatic Compiler Error Detection:** Standard MSBuild/C#/VB lines matching `error CS1234:` / `error MSB1234:` / `warning CS1234:` are automatically extracted into the job's **Issues** box.

---

## 8. CLI Commands & Multi-Agent Recipes

```powershell
# All-in-one local workstation mode (orchestrator + 4 worker slots + Web UI)
deskci up -f deskci.yml --workers 4 --open

# Store pipeline YAML files separately from your TFVC/Git source workspace
deskci up --pipelines-dir C:\Users\alex\deskci-pipelines --workspace C:\TFS\Main --workers 4 --open
# (Also configurable via DESKCI_PIPELINES_DIR, the Web UI Settings page, PUT /api/config, or the deskci_configure_paths MCP tool)

# Standalone server bound for LAN / WSL agents
deskci server -f deskci.yml --listen 0.0.0.0:5050

# Join extra Windows agents with capability tags
deskci agent run --server http://127.0.0.1:5050 --name win-biztalk --slots 2 --tags vs2022,biztalk,msbuild

# Join a WSL / Linux agent with Windows-to-WSL path mapping
./deskci-linux-amd64 agent run --server http://<win-host>:5050 --name wsl-1 --slots 2 --path-map "C:\TFS=/mnt/c/TFS"

# Trigger targeted or downstream-impact builds from CLI
deskci run --target App_BillingWeb,App_OrderPortal
deskci run --from Lib_Data --param configuration=Release --fail-fast

# Validate YAML & DAG acyclicity without running anything
deskci validate -f deskci.yml

# Export JSON Schema for IDE / AI tooling
deskci schema -o deskci.schema.json
```

---

## 9. Best Practices Checklist for Authoring .NET Pipelines

1. **Prevent `bin/`/`obj/` collisions:** If two `.sln` files share a `.csproj`/`.vbproj` and build in parallel on the same workstation, either extract the shared project into an upstream job + build downstream with `--no-dependencies`, OR tag both jobs with the same `locks: [shared-proj-name]`.
2. **Use `exclusive: true` on Cake steps:** Let DeskCI schedule the DAG across parallel slots instead of letting each Cake invocation rebuild upstream dependencies redundantly.
3. **Route legacy vs. modern workloads with `demands:`:** Tag Windows-only legacy jobs (`.NET Framework`, WebForms `aspnet_compiler`, BizTalk `.btproj`) with `demands: [os=windows, tag=vs2022]` while allowing modern `.NET 10` jobs to run on any Windows or WSL/Linux agent.
4. **Always validate before running:** Run `deskci validate` (or check the Web UI **Editor → Live DAG Preview**) to verify zero dependency cycles and zero unknown job references.

---

## 10. Built-In MCP Server (Connect Your AI Assistant)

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
| `deskci_get_syntax_guide` | Returns this complete YAML reference guide. |
| `deskci_get_schema` | Returns the canonical JSON Schema for `deskci.yml`. |
| `deskci_scan_dotnet_workspace` | Scans `.sln`, `.slnx`, `.csproj`, `.vbproj`, `.btproj`, and `*.cake` files; detects `<ProjectReference>`s, `1.0.0-*` internal NuPkgs, Cake targets, and **shared projects across multiple solutions** (lock candidates). |
| `deskci_list_pipeline_files` | Lists `deskci.yml`, `pipelines/*.yml`, and `templates/*.yml` in the workspace. |
| `deskci_read_pipeline_file` | Reads a workspace pipeline YAML file. |
| `deskci_validate_pipeline` | Validates the full pipeline (or an unsaved draft override) with DAG cycle checking. |
| `deskci_write_pipeline_file` | Saves a `.yml` pipeline file inside the workspace and returns immediate validation status. |
| `deskci_get_status` | Lists connected agents, capability tags, active locks, storage paths, and recent build runs. |
| `deskci_configure_paths` | Configures `pipelinesDir` (pipeline YAML storage), `pipelineFile`, and `workspaceDir` at runtime. |
| `deskci_trigger_run` | Triggers a full or targeted (`--target` / `--from`) build on the running server. |
| `deskci://docs/yaml-reference` | MCP Resource serving the live Markdown syntax reference. |
| `deskci://schema` | MCP Resource serving the live JSON Schema. |
