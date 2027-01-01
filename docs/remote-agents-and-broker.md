# Remote Agents & Shared Pool Broker

← Back to [Documentation Index](README.md)

This guide covers how DeskCI distributes jobs across remote machines using job-level `sources:` modes and the lightweight **`deskci broker`** registration/mediation service. For spawning ephemeral Linux/Windows pods in Kubernetes, see [Kubernetes Ephemeral Job Agents](kubernetes-job-agents.md).

---

## 1. Job-Level `sources:` Mode (`local` | `pre-synced` | `sync`)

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

## 2. Shared Worker Pool Broker (`deskci broker`) & Host Guardrails

DeskCI lets a team share idle developer workstation capacity through a **lightweight registration/mediation broker** built into the **same zero-CGO `deskci` binary** — each developer still runs their own local orchestrator and UI.

### Architecture (Hybrid Broker → Direct Worker Connection)

1. Volunteer developer machines run a background agent registered with **`deskci broker`** (e.g., a tiny AKS container using [../deploy/broker/Dockerfile](../deploy/broker/Dockerfile)).
2. The broker tracks each worker's `capabilities`, `slots`, `busySlots`, `paused` / `pausedUntil`, and guardrail thresholds (`maxCpu`, `minFreeRamMB`).
3. When a developer's local orchestrator requests a lease (`POST /api/broker/lease`), the broker picks an eligible, unpaused, idle worker and sends it a **`ConnectDirective`** telling it to dial out **directly** to the requesting developer's orchestrator.
4. Once connected, **`sources.zip`, HTTP artifacts, logs, and job completion flow directly** between the orchestrator and worker (zero build traffic passes through the broker).

### Deploying the Broker (AKS / Docker)

```powershell
# Cross-compile Linux binary (also published in GitHub Releases as deskci-linux-amd64)
.\build.ps1 -SkipUI -SkipTests -CrossCompile

# Build tiny Alpine container image from deploy/broker/Dockerfile
docker build -f deploy/broker/Dockerfile -t myacr.azurecr.io/deskci-broker:v0.5.1 dist/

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
- **Zero-CGO host control API (`127.0.0.1:5077`) & CLI:**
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

---

## 3. Broker HTTP Endpoints

Authenticated via `Authorization: Bearer <token>` or `?token=`:

| Endpoint | Description |
| :--- | :--- |
| `GET /healthz` | Unauthenticated liveness probe for Kubernetes / AKS. |
| `GET /api/broker/workers` | Lists all registered pool workers, slot usage, and pause state. |
| `GET /api/broker/k8s` | Returns non-secret Kubernetes Job spawner config (`enabled`, `namespace`, base images, `maxJobs`, `ttlSeconds`, `capacity`, `binaryEndpoints`). |
| `GET /api/broker/agent/{os}/{arch}` | Downloads the Linux (`deskci-linux-amd64`) or Windows (`deskci-windows-amd64.exe`) agent binary so vanilla Kubernetes `initContainer`s can stage it without custom init images. |
| `GET /api/broker/workers/{id}/ws` | Outbound WebSocket from a pool worker for heartbeats and `ConnectDirective`s. |
| `POST /api/broker/workers/{id}/heartbeat` | HTTP heartbeat update (`busySlots`, `cpuPct`, `freeRamMB`, `paused`). |
| `POST /api/broker/workers/{id}/pause` | Pauses (`{"paused": true, "durationMinutes": 60}`) or resumes (`{"paused": false}`) a worker. |
| `POST /api/broker/lease` | Matches an eligible worker for `{ orchestratorUrl, runId, jobId, demands }` and sends a `ConnectDirective`. |

---

## 4. Orchestrator Build Modes & Agent Cleanup

### Build Modes (Per-Run)

- **`incremental` (default):** Preserves prior build outputs and respects content-hash caching.
- **`clean`:** Performs **one-time cleanup at run start** (removing `bin/`, `obj/`, `TestResults/`, generated `.nupkg`/artifacts, and optionally package-cache entries), then builds and publishes prerequisites normally across all jobs.
- **`resume`:** Preserves outputs and retries from the selected failed step (`clean` and `resume` are mutually exclusive).

### Agent Lifecycle & Cleanup

- **Persistent agents** (`--max-jobs 0`) use a deterministic ID (`sha256(host:name)` for regular agents; `sha256(host:name:pool)` for broker pool workers) so restarts reuse the existing row. Use **Clear Offline** (`POST /api/agents/clear-offline`) or `DELETE /api/agents/{id}` to remove stale offline entries.
- **Ephemeral agents** (`--max-jobs 1`, used by broker-leased workers and Kubernetes Job pods) register with `ephemeral: true`, appear live during their job, exit `0` when done, and are **automatically deleted** from SQLite and the UI (`agent_removed`) on disconnect.

---

## Related Guides

- [Kubernetes Ephemeral Job Agents](kubernetes-job-agents.md)
- [Configuration, Windows Services & HTTPS](configuration-and-services.md)
- [Packages, Feeds & npm Proxy](packages-and-feeds.md)
- [YAML Pipeline Reference](yaml-reference.md)
