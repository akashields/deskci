# Packages, Feeds & npm Proxy

← Back to [Documentation Index](README.md)

DeskCI includes built-in, zero-CGO package hosting and proxying in the orchestrator so remote Windows and Linux container builds can restore internal `.nupkg` and private npm packages **without** deploying a separate Python/BaGet sidecar or copying growing package folders into every pod.

---

## 1. Standard Nested Artifact Folders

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

---

## 2. Build-Scoped NuGet V3 Artifact Feed (`v0.5.0+`)

Every run exposes a minimal **NuGet V3 flat-container feed** backed by the canonical per-run artifact store (`<dataDir>/artifacts/<runId>/nupkg/`) — so downstream Linux/Windows container jobs can `dotnet restore` only the packages they need over HTTP instead of copying the entire package directory.

### Endpoints

- `GET /api/runs/{id}/nuget/v3/index.json` — Service index (`PackageBaseAddress/3.0.0`)
- `GET /api/runs/{id}/nuget/v3/flatcontainer/{pkgid}/index.json` — Available versions (case-insensitive)
- `GET /api/runs/{id}/nuget/v3/flatcontainer/{pkgid}/{version}/{file}` — Immutable `.nupkg` bytes (`Cache-Control: immutable`)
- `GET /api/runs/{id}/nuget/stats` — Feed metrics (`packagesCount`, `requests`, `bytesServed`, `hits`, `misses`)
- `GET /api/runs/{id}/nuget/inspect?file=<path>` — Parsed `.nuspec` metadata, SHA-256, dependency groups by target framework, and ZIP contents (used by the in-UI **NuGet Package Explorer**)

### Immutability & Lifecycle

- `PUT /api/runs/{id}/artifacts/nupkg/{file}` extracts `<id>` and `<version>` from the `.nuspec`, computes SHA-256, rejects conflicting digests (`409 Conflict`), and accepts byte-identical re-uploads (`200 OK`).
- The feed becomes read-only once the run finishes (`409` on further `PUT`s), and is strictly isolated per run.
- Existing `publish: name=nupkg` and `download: name=nupkg` continue working side by side.

### Injected Run Variables

| Variable | Value |
| :--- | :--- |
| `DESKCI_NUGET_FEED_URL` / `$(DeskCI.NuGetFeedUrl)` | `http(s)://<orchestrator>/api/runs/<runId>/nuget/v3/index.json` |
| `DESKCI_NUGET_FEEDS` | Ordered JSON list (`deskci-run` → configured static feeds → `nuget.org`) |
| `DESKCI_NUGET_CONFIG` / `$(DeskCI.NuGetConfig)` | Path to an **auto-generated temp `NuGet.config`** created at job start (with `<clear />`, `deskci-run`, all static feeds, and `nuget.org`) and deleted automatically when the job finishes |

### Restore Examples

```powershell
# Recommended: use the auto-generated aggregated NuGet.config
dotnet restore MySolution.sln --configfile $env:DESKCI_NUGET_CONFIG
```

```bash
# Linux / bash container step
dotnet restore MySolution.sln --configfile "$DESKCI_NUGET_CONFIG"
```

```powershell
# Or pass the run feed directly without a NuGet.config
dotnet restore MySolution.sln --source "$env:DESKCI_NUGET_FEED_URL" --source "https://api.nuget.org/v3/index.json"
```

```xml
<!-- Equivalent manual NuGet.config -->
<configuration>
  <packageSources>
    <clear />
    <add key="deskci-run" value="%DESKCI_NUGET_FEED_URL%" />
    <add key="nuget.org" value="https://api.nuget.org/v3/index.json" />
  </packageSources>
</configuration>
```

---

## 3. Persistent Read-Only Static NuGet Feeds (`nugetFeeds:`)

Expose checked-in `.nupkg` folders (e.g. `QFrame/BinaryPackages/nupkg`) or shared folders as persistent read-only V3 feeds so remote Kubernetes pods query only the packages they need instead of syncing the entire folder.

### Per-Pipeline (`deskci.yml`)

Relative paths resolve from the pipeline's `workspaceDir` (reflecting that pipeline's branch/checkout):

```yaml
nugetFeeds:
  - name: binary-packages
    path: QFrame/BinaryPackages/nupkg
```

### Global (`deskci.config.yml`)

Global feeds are shared across all pipelines and branches (see [Configuration, Windows Services & HTTPS](configuration-and-services.md)):

```yaml
nugetFeeds:
  - name: shared-vendor-pkgs
    path: C:\SharedPackages\nupkg
```

### Static Feed Endpoints

- `GET /api/nuget/feeds` — Lists all registered static feeds and their `indexUrl`
- `GET /api/nuget/feeds/{name}/v3/index.json`
- `GET /api/nuget/feeds/{name}/v3/flatcontainer/{pkgid}/index.json`
- `GET /api/nuget/feeds/{name}/v3/flatcontainer/{pkgid}/{version}/{file}`

---

## 4. NuGet Package Explorer (Artifacts Tab)

Open any run's **Artifacts** tab in the Web UI to inspect published `.nupkg` packages directly without downloading and unzipping them locally. Click any `.nupkg` to view:
- Package ID, version, authors, description, and SHA-256 digest
- Dependency groups organized by target framework (e.g. `net10.0`, `net8.0`, `net48`)
- Full ZIP archive file listing

---

## 5. Azure Artifacts npm Proxy (`v0.5.0+`, `.npmrc` Fallback & Test UI in `v0.5.1+`)

For Linux/Windows container builds consuming private Azure Artifacts npm packages without putting a PAT in YAML, source trees, `package-lock.json`, or containers.

### Configuration on the Orchestrator

Configure under **Settings → Azure Artifacts npm Proxy**, or via environment variables:
- `DESKCI_AZURE_NPM_REGISTRY` (default: `https://pkgs.dev.azure.com/TriZettoT3/QNXT/_packaging/QNXT/npm/registry/`)
- `DESKCI_AZURE_NPM_PAT` (optional — masked in Settings API/UI and never logged or sent to containers)

### Credential Lookup Order (Strictly Server-Side)

1. **Explicit PAT** (`npm_pat` in Settings or `DESKCI_AZURE_NPM_PAT`) → sends `Authorization: Basic`.
2. **Local user `.npmrc`** (`NPM_CONFIG_USERCONFIG` or `~/.npmrc` / `%USERPROFILE%\.npmrc`) → matches the **longest host + path prefix** of `DESKCI_AZURE_NPM_REGISTRY` (supports `username` + base64 `_password`, `_auth`, and `_authToken`). Credentials are **only** sent to that matching upstream feed, never to `registry.npmjs.org`.
3. If neither is configured, the proxy returns `503 Service Unavailable`. If a cached `.npmrc` token expires and Azure returns `401`, the proxy returns `401` with a hint to rerun `vsts-npm-auth`.

### Authenticating with `vsts-npm-auth` (No PAT Needed)

1. In Azure DevOps, go to **Artifacts → your npm feed → Connect to feed → npm** to copy your feed's `.npmrc` snippet.
2. Save just the feed URL into a standalone seed `.npmrc` (no need to piggyback on a project folder with `package.json`), for example `~/.deskci/azure-npm/.npmrc`:
   ```ini
   registry=https://pkgs.dev.azure.com/TriZettoT3/QNXT/_packaging/QNXT/npm/registry/
   always-auth=true
   ```
3. Run `vsts-npm-auth` against that file on the orchestrator host (Windows):
   ```powershell
   vsts-npm-auth -config "$HOME\.deskci\azure-npm\.npmrc"
   ```
   Complete the interactive sign-in popup; `vsts-npm-auth` writes the credentials into `%USERPROFILE%\.npmrc`, which DeskCI picks up automatically.
4. When the cached token expires (proxy returns `401`), rerun the same command (or configure a PAT for unattended servers).

### Testing Credentials in the UI (`POST /api/npm/test`)

Open **Settings → Azure Artifacts npm Proxy** and click **Test Connection** (optionally enter a package name such as `@scope/pkg` to verify fetching real package metadata). DeskCI runs the exact same credential resolution order (PAT first, then `~/.npmrc`) and displays an inline result badge — e.g., `Connected via npmrc (200, 142ms)` — without exposing any token.

### Proxy Behavior & Endpoints

- **Run-scoped proxy endpoint:** `GET /api/runs/{id}/npm/{rest...}` (active runs only — returns `410 Gone` once finished).
- Injects `Authorization` strictly server-side (never logged or forwarded to containers).
- Rewrites `dist.tarball` URLs in metadata responses so scoped packages and tarballs always route back through the proxy.
- Caches immutable `.tgz` tarballs under `<dataDir>/cache/npm/` and metadata in memory for `60s`.
- **Injected run variables:** `DESKCI_NPM_PROXY_URL` / `$(DeskCI.NpmProxyUrl)` and `DESKCI_AZURE_NPM_REGISTRY` (never the PAT or `.npmrc` token).
- **Ephemeral `package-lock.json` / `.npmrc` rewriting:** Inside remote `sources: sync` temp workspaces only, Azure Artifacts URLs in `package-lock.json` and `.npmrc` are rewritten to `DESKCI_NPM_PROXY_URL` (never modifying your local repository).

---

## Related Guides

- [YAML Pipeline Reference](yaml-reference.md)
- [Remote Agents & Shared Pool Broker](remote-agents-and-broker.md)
- [Kubernetes Ephemeral Job Agents](kubernetes-job-agents.md)
- [Configuration, Windows Services & HTTPS](configuration-and-services.md)
