# Configuration, Windows Services & HTTPS

← Back to [Documentation Index](README.md)

To run **multiple Windows services** (or standalone processes) using the **same `deskci.exe`** with different settings, place a **`deskci.config.yml`** (or `deskci.config.yaml`) file in each service's **working (startup) directory**.

> **Why not `deskci.yml`?** `deskci.yml` is reserved for **pipeline** definitions. Using `deskci.config.yml` avoids collisions when launching `deskci` inside a source repository.

---

## 1. Precedence Rules

1. **Explicit CLI flags** (e.g., `--server`, `--slots`, `--listen`, `--token`) — **highest priority**
2. **`deskci.config.yml`** in the working (startup) directory
3. **Environment variables** (`DESKCI_HOME`, `DESKCI_PIPELINES_DIR`, `DESKCI_BROKER_TOKEN`) — **do NOT override `deskci.config.yml`**
4. **Built-in defaults**

### Log Redirection (NSSM-Style `stdoutLog` / `stderrLog`)

If `stdoutLog` and/or `stderrLog` are set, DeskCI creates parent directories as needed, opens the files in append mode, and redirects `os.Stdout`, `os.Stderr`, and Go's standard `log` output. Relative paths resolve relative to the directory containing `deskci.config.yml`. Setting both to the same file shares a single file handle.

---

## 2. Full Example (`deskci.config.yml`)

```yaml
# Optional stdout/stderr capture (relative paths resolve from this file's directory)
stdoutLog: logs/stdout.log
stderrLog: logs/stderr.log

# Optional global static read-only NuGet V3 feeds (available across all pipelines)
# nugetFeeds:
#   - name: shared-vendor-pkgs
#     path: C:\SharedPackages\nupkg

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

---

## 3. Installing Multiple Windows Services Sharing One `deskci.exe`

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

---

## 4. Optional HTTPS / TLS (Wildcard PFX/P12, PEM, or Windows Certificate Store)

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

---

## Related Guides

- [Remote Agents & Shared Pool Broker](remote-agents-and-broker.md)
- [Kubernetes Ephemeral Job Agents](kubernetes-job-agents.md)
- [Packages, Feeds & npm Proxy](packages-and-feeds.md)
- [Getting Started & Core Concepts](getting-started.md)
