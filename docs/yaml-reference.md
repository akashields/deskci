# DeskCI YAML Pipeline Reference

← Back to [Documentation Index](README.md)

> **For AI Assistants:** DeskCI is a local-first, VCS-agnostic (TFVC, Git, or plain folders) distributed build orchestrator modeled after Azure DevOps Pipelines. Use this guide and the JSON Schema (`/api/schema` or `deskci schema`) to author valid `deskci.yml` pipelines, modular `include:` files, and reusable `template:` + `matrix:` files. Always validate generated pipelines with `deskci validate -f deskci.yml` (or the `deskci_validate_pipeline` MCP tool).

For concepts, multi-pipeline setup, CLI commands, and best practices, see [Getting Started & Core Concepts](getting-started.md). For NuGet/npm feeds, see [Packages, Feeds & npm Proxy](packages-and-feeds.md). For remote agents and broker setup, see [Remote Agents & Shared Pool Broker](remote-agents-and-broker.md).

---

## 1. Root Pipeline Schema (`deskci.yml`)

```yaml
name: Enterprise .NET Suite                        # Default display name
buildNumberFormat: "$(Major).$(Minor).$(Date:yyyyMMdd)$(Rev:r)" # Azure DevOps-style run version
artifactsDir: artifacts/nupkg                      # Shared local/HTTP artifact directory (relative to workspaceDir)

# Optional pipeline-scoped read-only NuGet V3 feeds (see packages-and-feeds.md)
nugetFeeds:
  - name: binary-packages
    path: QFrame/BinaryPackages/nupkg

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
            pwsh: dotnet restore Suite.slnx --configfile $env:DESKCI_NUGET_CONFIG
```

---

## 2. Stages & Jobs Reference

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
| `sources` | `string` | No | Remote source mode: **`local`** (default), **`pre-synced`**, or **`sync`**. See [Remote Agents & Shared Pool Broker](remote-agents-and-broker.md). |
| `syncPaths` | `string \| string[]` | No | Optional relative folders/globs zipped when `sources: sync`. |
| `inputs` | `string \| string[]` | No | Content-hash caching globs (supports `**`, e.g. `src/Billing/**`). Bypass per run with `--no-cache`. |
| `condition` | `string` | No | Job execution condition (`true`, `false`, `eq(a,b)`, `ne(a,b)`). |
| `workingDirectory` | `string` | No | Relative to the pipeline's `workspaceDir` (or absolute). |
| `timeoutMinutes` | `int` | No | Kills the entire process tree if exceeded. |
| `continueOnError` | `bool` | No | Reserved for non-blocking jobs. |
| `variables` | `map[string]string` | No | Job-scoped variables (also injected as env vars). |
| `steps` | `list` | Yes | Ordered list of steps executed sequentially on the assigned agent slot. |

---

## 3. Step Types

Every step supports common keys: `name`, `condition`, `workingDirectory`, `env` (`map[string]string`), `timeoutMinutes`, and `continueOnError`. Specify **one** execution type per step:

### Shell Steps (`pwsh`, `powershell`, `cmd`, `bash`, `script`)

```yaml
- name: Build Library
  pwsh: |
    dotnet pack src/Core/Core.csproj -c ${{ parameters.configuration }} -p:PackageVersion=$(Build.BuildNumber) -o "$(DeskCI.PackagesDir)"
```

- `pwsh`: Uses PowerShell 7 if installed; automatically falls back to `powershell.exe` on Windows.
- `powershell`: Windows PowerShell (`powershell.exe`).
- `cmd`: Windows `cmd /C`.
- `bash`: Linux/WSL/macOS `bash -euo pipefail -c`.
- `script`: Default OS shell (`powershell` on Windows, `sh -e` on Linux/WSL).

### Cake .NET Step (`cake`) — Cake v6 (`Cake.Sdk`) & Classic `.cake`

**1. Cake v6 `Cake.Sdk` Project (`.csproj`) — Recommended Parallel Pattern:**
Compile the Cake build project once in Stage 1 (`dotnet build build/Build.csproj -c Release`), then run parallel downstream jobs with `noBuild: true`:

```yaml
- name: Build Billing Domain
  cake:
    project: build/Build.csproj
    configuration: Release
    noBuild: true
    target: Build-Domain-Billing
    exclusive: true
    args: "--configuration=${{ parameters.configuration }} --version=$(Build.BuildNumber)"
```

**2. Cake v6 File-Based Script (`#:sdk Cake.Sdk` `.cs`):**

```yaml
- name: Publish
  cake:
    script: build.cs
    target: Publish
    exclusive: true
```

**3. Classic `.cake` Script:**

```yaml
- name: Build Billing Domain
  cake:
    script: build.cake
    target: Build-Domain-Billing
    exclusive: true
    args: "--configuration=${{ parameters.configuration }} --version=$(Build.BuildNumber)"
    command: dotnet cake
```

### MSBuild Step (`msbuild`)

```yaml
- name: Build Legacy .NET Framework Suite
  msbuild:
    project: legacy/LegacySuite.sln
    targets: [Restore, Build]
    configuration: Release
    platform: Any CPU
    properties:
      Version: "$(Build.BuildNumber)"
    msbuildPath: 'C:\Program Files (x86)\Microsoft Visual Studio\2017\BuildTools\MSBuild\15.0\Bin\MSBuild.exe'
    args: "-m"
```

### Visual Studio Step (`devenv`)

```yaml
- name: Build Legacy App with Visual Studio
  devenv:
    solution: legacy/LegacyApp.sln
    action: rebuild                    # build (default) | rebuild | clean | deploy
    configuration: "Release|Any CPU"
    project: LegacyApp.Web
    out: artifacts/devenv.log
```

> **Live Log Tip:** When `devenv.exe` is configured and a sibling `devenv.com` exists in the same folder, DeskCI automatically invokes `devenv.com` so build output streams live into the log viewer.

### Docker Step (`docker`)

```yaml
- name: Build Billing Image
  docker:
    dockerfile: src/Billing/Dockerfile
    context: artifacts/publish/Billing
    tags: ["myacr.azurecr.io/billing:$(Build.BuildNumber)"]
    buildArgs:
      BUILD_VERSION: "$(Build.BuildNumber)"
    wslDistro: Ubuntu                  # Optional: run inside WSL without a separate agent
    push: false
```

### Helm Step (`helm`)

```yaml
- name: Deploy Billing Subchart
  helm:
    action: upgrade                    # upgrade (--install) | install | template | lint | uninstall
    release: suite-dev
    chart: charts/suite
    kubeContext: aks-dev
    namespace: dev
    createNamespace: true
    valuesFiles: ["charts/values-dev.yaml"]
    set:
      billing.image.tag: "$(Build.BuildNumber)"
    wait: true
```

### Kubectl Step (`kubectl`)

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

### Artifact Steps (`publish`, `download`)

```yaml
- name: Publish Grouped Query XML Artifact
  publish:
    name: query-xml
    path: "artifacts/query-xml/*.xml"

- name: Fetch Query XMLs for Container Context
  download:
    name: query-xml
    path: artifacts/docker-context/queries
```

See [Packages, Feeds & npm Proxy](packages-and-feeds.md) for standard folder variables (`$(DeskCI.PackagesDir)`, `$(DeskCI.PublishDir)`, `$(DeskCI.ContentDir)`), the run-scoped NuGet V3 feed, and the Azure Artifacts npm proxy.

### Tool PATH Steps (`tools:`, `tool:`, `##vso[task.prependpath]`)

```yaml
# Job-level or pipeline-level
tools:
  - tools/ilmerge

# Or step-level (after building a tool earlier in the job)
- name: Register Custom Tool
  tool:
    path: artifacts/tools/QueryPacker
```

### Copy / Move Files (`copy`) & Zip Folders (`archive`)

```yaml
- name: Copy Grouped XMLs
  copy:
    source: artifacts/query-xml
    target: staging/queries
    move: false
    flatten: false
    cleanTarget: true
    overwrite: true

- name: Zip Published App
  archive:
    source: artifacts/publish/Billing
    destination: artifacts/zips/Billing.$(Build.BuildNumber).zip
    includeRootFolder: false
    replaceExisting: true
```

---

## 4. Content-Hash Input Caching (`inputs:`)

DeskCI computes a deterministic **SHA-256 cache key** before queuing any job that declares `inputs:` (from matched file contents, job definition/variables, and upstream `dependsOn` cache keys). Unchanged jobs finish as **`cached`** in ~0s.

```yaml
- job: PackQueryXml
  inputs:
    - "src/Data/Queries/**/*.xml"
    - "src/Tools/QueryPacker/**/*.cs"
    - "src/Tools/QueryPacker/QueryPacker.csproj"
  steps:
    - name: Build QueryPacker
      pwsh: dotnet build src/Tools/QueryPacker/QueryPacker.csproj -c Release -o artifacts/tools/QueryPacker
    - name: Pack Query XMLs
      pwsh: artifacts/tools/QueryPacker/QueryPacker.exe --in src/Data/Queries --out artifacts/query-xml
    - name: Publish Query XMLs
      publish:
        name: query-xml
        path: "artifacts/query-xml/*.xml"
```

Bypass all cached jobs for a run with `deskci run --no-cache`.

---

## 5. Scaling to 70+ Apps: `include:`, `template:`, & `matrix:`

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

- **`${{ parameters.foo }}`**: Compile-time expansion (before scheduling). Works in job IDs, `dependsOn`, `locks`, `demands`, `condition`, and step commands.
- **`$(VarName)`**: Run-time expansion (case-insensitive). Precedence (highest wins):
  `Step env:` → `Job variables:` → `Stage variables:` → `Registered Pipeline Variable Overrides` → `Root YAML variables:`.

### Built-In Run-Time Variables

| Variable | Environment Variable | Description |
| :--- | :--- | :--- |
| `$(Build.BuildNumber)` | `BUILD_BUILDNUMBER` | Rendered build number (e.g. `27.1.202612281`). |
| `$(Build.BuildId)` | `BUILD_BUILDID` | Monotonically increasing integer run ID. |
| `$(Build.Rev)` | `BUILD_REV` | Daily revision counter. |
| `$(Build.SourcesDirectory)` | `BUILD_SOURCESDIRECTORY` | Pipeline source workspace path (after `--path-map`). |
| `$(DeskCI.Workspace)` | `DESKCI_WORKSPACE` | Pipeline source workspace path. |
| `$(DeskCI.ArtifactsDir)` | `DESKCI_ARTIFACTSDIR` | Resolved artifacts root directory. |
| `$(DeskCI.PackagesDir)` | `DESKCI_PACKAGESDIR` | Standard NuPkg folder (`$(DeskCI.ArtifactsDir)/nupkg`). |
| `$(DeskCI.PublishDir)` | `DESKCI_PUBLISHDIR` | Standard published apps folder (`$(DeskCI.ArtifactsDir)/publish`). |
| `$(DeskCI.ContentDir)` | `DESKCI_CONTENTDIR` | Standard content/misc folder (`$(DeskCI.ArtifactsDir)/content`). |
| `$(DeskCI.NuGetFeedUrl)` | `DESKCI_NUGET_FEED_URL` | Run-scoped NuGet V3 feed URL. |
| `$(DeskCI.NuGetConfig)` | `DESKCI_NUGET_CONFIG` | Auto-generated per-job `NuGet.config` path. |
| `$(DeskCI.NpmProxyUrl)` | `DESKCI_NPM_PROXY_URL` | Run-scoped Azure Artifacts npm proxy URL. |
| `$(System.ArtifactsDirectory)` | `SYSTEM_ARTIFACTSDIRECTORY` | Azure DevOps-compatible alias for `DeskCI.ArtifactsDir`. |
| `$(DeskCI.JobId)` | `DESKCI_JOBID` | Current job ID. |
| `$(DeskCI.StageId)` | `DESKCI_STAGEID` | Current stage ID. |
| `$(UpstreamJob.MyVar)` | `UPSTREAMJOB_MYVAR` | Dynamic output variable from an upstream `dependsOn` job. |

### Conditions (`condition:`)

Supported values: `true`, `false`, `succeeded()`, `failed()`, `always()`, `eq(a, b)`, `ne(a, b)`.

---

## 7. Azure DevOps `##vso[...]` Commands & Compiler Issues

```powershell
# Set dynamic variable (same job or downstream jobs via $(JobId.PackageVersion))
Write-Host "##vso[task.setvariable variable=PackageVersion;isOutput=true]$(Build.BuildNumber)"

# Prepend a directory to PATH for subsequent steps in the job
Write-Host "##vso[task.prependpath]$(Build.SourcesDirectory)\tools\ilmerge"

# Log structured warning or error (surfaced in the UI Issues panel)
Write-Host "##vso[task.logissue type=warning]Deprecated target used"
Write-Host "##vso[task.logissue type=error]Missing required SDK"
```

Standard MSBuild/C#/VB lines matching `error CS1234:` / `error MSB1234:` / `warning CS1234:` are automatically extracted into the job's **Issues** box.

---

## Related Guides

- [Documentation Index](README.md)
- [Getting Started & Core Concepts](getting-started.md)
- [Packages, Feeds & npm Proxy](packages-and-feeds.md)
- [Remote Agents & Shared Pool Broker](remote-agents-and-broker.md)
- [Kubernetes Ephemeral Job Agents](kubernetes-job-agents.md)
- [Configuration, Windows Services & HTTPS](configuration-and-services.md)
- [Built-In MCP Server & AI Tooling](mcp-and-ai.md)
