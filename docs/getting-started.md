# Getting Started & Core Concepts

← Back to [Documentation Index](README.md)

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

DeskCI automatically maintains a local Git repository inside `~/.deskci` (or directly inside your custom **Central Pipelines Storage Root** if you move `pipelinesRoot` outside `~/.deskci`), using `git` from `PATH` or a portable `git.exe` path configured under **Settings → Git Executable Path** / `DESKCI_GIT_EXE`:
- **Save & Commit:** Saving in the **Editor** prompts for a commit message (pre-filled with a smart default—just press `Enter`). Pipeline **Create**, **Clone**, and **MCP writes** (`deskci_write_pipeline_file`) also auto-commit.
- **Pipeline-Scoped History & Diffs:** Open the **History** tab to filter commits by the **Current** pipeline (`pipelines/<slug>/`) or **All** pipelines and view colorized `+`/`-` YAML diffs.
- **Non-Destructive Revert:** Roll back safely via **Restore to This Snapshot** or **Undo This Commit** (`git revert`)—both create a **new forward commit** so history is never lost.

### Anatomy of a Registered Pipeline

Each entry in the top-bar **Pipeline Switcher** pairs four things:
1. **Pipeline Name & Slug:** Friendly label (e.g., `Suite (Dev)`, `Suite (Hotfix 27.1)`).
2. **Pipeline YAML Storage Folder (`pipelinesDir`):** Defaults to `~/.deskci/pipelines/<slug>/` (managed automatically), or can point to a custom external directory / Git repo.
3. **Source Code Workspace Folder (`workspaceDir`):** Where builds execute (`$(Build.SourcesDirectory)`) and where the `.NET` workspace scanner inspects `.sln`/`.csproj`/`.cake` files.
4. **Pipeline Variable Overrides:** Key/value overrides (e.g., `Major=28, Minor=0` on `Dev` vs. `Major=27, Minor=1` on `Hotfix`). Overrides are merged **before** rendering `buildNumberFormat`, so each branch gets its own version stream with independent daily `$(Rev:r)` counters.

### Common Multi-Branch & Multi-Project Patterns

| Scenario | Recommended Setup in DeskCI |
| :--- | :--- |
| **`Dev` vs. `Hotfix` / `Release` (codebases drift over time)** | Select `Dev` in the top bar → click **Clone** → keep **"Copy YAML files into a separate folder"** checked → set Source Workspace to `C:\TFS\Hotfix-27.1` and adjust `Major`/`Minor` variable overrides. |
| **Two checkouts with identical structure** | Click **Clone** → **uncheck** *"Copy YAML files"* → point at the second checkout folder. Edits apply to both profiles. |
| **Unrelated project / microservice** | Click **`+` (New Pipeline)** in the top bar → enter Name and Source Workspace Folder. DeskCI scaffolds a starter `deskci.yml` automatically. |
| **Viewing runs across projects** | Use the **`Current` / `All`** toggle at the top of the **Build Runs** sidebar. |

---

## 3. CLI Commands, Settings & Multi-Agent Recipes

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

# Trigger targeted or downstream-impact builds against the active pipeline
deskci run --target App_BillingWeb,App_OrderPortal
deskci run --from Lib_Data --param configuration=Release --fail-fast
deskci run --no-cache

# Stop DeskCI: press Ctrl+C in its terminal, or click Settings -> Stop Server, or:
Stop-Process -Name deskci

# Validate YAML & DAG acyclicity without running anything
deskci validate -f deskci.yml

# Export JSON Schema for IDE / AI tooling
deskci schema -o deskci.schema.json
```

For Windows Service installation and `deskci.config.yml`, see [Configuration, Windows Services & HTTPS](configuration-and-services.md). For `deskci broker` and shared pool commands, see [Remote Agents & Shared Pool Broker](remote-agents-and-broker.md).

### Mid-Run Retry & Step-Level Resume

- **Retry Failed & Downstream** (`POST /api/runs/{id}/retry`): Re-runs all failed/cancelled jobs and their skipped downstream dependents after a run completes.
- **Mid-run per-job Retry** (`POST /api/runs/{id}/jobs/{jobId}/retry`): Click **`Retry Job`** inside a failed job's **Log Viewer** to retry that job and immediately unblock its downstream dependents **even while other unrelated branches are still running** — keeping the exact same `buildId` and `buildNumber`.
- **Step-level resume** (`{ "fromStep": N }`): Click **`Retry from step N`** on any failed/cancelled step header after step 1 to skip earlier `succeeded` steps (preserving earlier `tool:` `PATH` entries) and resume directly at step `N`.

### Deleting Runs

Completed, failed, or cancelled build runs can be removed via the **Delete** button in the run header (or `DELETE /api/runs/{id}`), removing SQLite records along with `<dataDir>/logs/<runId>` and `<dataDir>/artifacts/<runId>`. Active `running` builds must be cancelled first.

---

## 4. Best Practices Checklist for Authoring .NET Pipelines

1. **Prevent `bin/`/`obj/` collisions:** If two `.sln` files share a `.csproj`/`.vbproj` and build in parallel on the same workstation, either extract the shared project into an upstream job + build downstream with `--no-dependencies`, OR tag both jobs with the same `locks: [shared-proj-name]`.
2. **Use `exclusive: true` on Cake steps:** Let DeskCI schedule the DAG across parallel slots instead of letting each Cake invocation rebuild upstream dependencies redundantly.
3. **Route legacy vs. modern workloads with `demands:`:** Tag Windows-only legacy jobs (`.NET Framework`, WebForms `aspnet_compiler`, BizTalk `.btproj`) with `demands: [os=windows, tag=vs2022]` while allowing modern `.NET 10` jobs to run on any Windows or WSL/Linux agent.
4. **Clone pipelines when branches diverge:** Use the top-bar **Clone** button to give `Hotfix` or `Release` branches their own snapshot of `deskci.yml` + `Major`/`Minor` variable overrides.
5. **Always validate before running:** Run `deskci validate` (or check **Editor → Live DAG Preview**) to verify zero dependency cycles and zero unknown job references.

---

## Related Guides

- [YAML Pipeline Reference](yaml-reference.md)
- [Packages, Feeds & npm Proxy](packages-and-feeds.md)
- [Remote Agents & Shared Pool Broker](remote-agents-and-broker.md)
- [Configuration, Windows Services & HTTPS](configuration-and-services.md)
- [Built-In MCP Server & AI Tooling](mcp-and-ai.md)
