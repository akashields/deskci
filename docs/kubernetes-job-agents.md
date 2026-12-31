# Kubernetes Ephemeral Job Agents (`deskci broker`)

DeskCI's broker can spawn **ephemeral Kubernetes `batch/v1` Jobs** on demand when a `sources: sync` job is queued and no idle shared pool worker is available.

This lets you burst modern **.NET SDK** builds (Linux or Windows) into parallel Kubernetes pods while keeping heavy legacy builds on your local VM agent.

---

## How It Works (Binary Injection via `initContainer`)

Instead of maintaining custom `.NET SDK` images containing `deskci`, the broker uses an **`initContainer`** to inject the `deskci` binary into **out-of-the-box Microsoft .NET SDK images**:

1. Your local orchestrator calls `POST /api/broker/lease` for a `sources: sync` job.
2. If an idle shared pool worker matches `demands:`, the broker leases that worker as usual.
3. Otherwise, if Kubernetes spawning is enabled (`DESKCI_K8S_ENABLED=true`), the broker calls the Kubernetes REST API directly (zero `client-go` bloat, still `CGO_ENABLED=0`) using the broker pod's ServiceAccount token to create a `batch/v1` Job:
   - **`initContainer` (`inject-deskci`)**: Runs your tiny DeskCI image and copies `/usr/local/bin/deskci` (or `deskci.exe` on Windows) into a shared `emptyDir` volume.
   - **Main container (`deskci-agent`)**: Runs the stock Microsoft image (default: `mcr.microsoft.com/dotnet/sdk:10.0` for Linux, or `mcr.microsoft.com/dotnet/sdk:10.0-nanoserver-ltsc2022` for Windows) with:
     ```text
     deskci agent run --server <orchestratorUrl> --name k8s-<os>-<leaseId> --slots 1 --max-jobs 1 --tags container,k8s,dotnet,<os>
     ```
4. The pod connects **directly** to your VM's DNS name/URL (`--server`), downloads `sources.zip`, builds the project, uploads artifacts, and reports completion.
5. Because `--max-jobs 1` is passed:
   - The agent registers as **ephemeral** (`v0.4.7+`), so your orchestrator automatically removes it from the Agents list when it disconnects.
   - The pod exits cleanly with code `0`, and Kubernetes garbage-collects the Job after `ttlSecondsAfterFinished` (default `120s`).

---

## Step 1: Apply RBAC

Apply [deploy/broker/k8s-rbac.yaml](../deploy/broker/k8s-rbac.yaml) in the namespace where `deskci-broker` runs (adjust `namespace:` if you aren't using `deskci`):

```powershell
kubectl apply -f deploy/broker/k8s-rbac.yaml
```

This creates:
- `ServiceAccount` `deskci-broker`
- `Role` `deskci-broker-jobs` (`batch/v1` `jobs`: `create`, `get`, `list`, `watch`, `delete`)
- `RoleBinding` `deskci-broker-jobs`

---

## Step 2: Configure the Broker Deployment

Attach `serviceAccountName: deskci-broker` and set the environment variables on your existing `deskci-broker` Deployment:

| Env Var / Flag | Default | Purpose |
| :--- | :--- | :--- |
| `DESKCI_K8S_ENABLED` / `--k8s-enabled` | `false` | Enables spawning K8s Job agents when no idle pool worker is available. |
| `DESKCI_K8S_NAMESPACE` / `--k8s-namespace` | pod namespace | Namespace where spawned Jobs are created. |
| `DESKCI_K8S_LINUX_INIT_IMAGE` / `--k8s-linux-init-image` | *(required for Linux)* | Image containing `/usr/local/bin/deskci` (you can reuse your `deskci-broker` image!). |
| `DESKCI_K8S_LINUX_IMAGE` / `--k8s-linux-image` | `mcr.microsoft.com/dotnet/sdk:10.0` | Stock Linux build image. |
| `DESKCI_K8S_WINDOWS_INIT_IMAGE` / `--k8s-windows-init-image` | *(required for Windows)* | Minimal Windows image containing `C:\deskci.exe` or `C:\usr\local\bin\deskci.exe`. |
| `DESKCI_K8S_WINDOWS_IMAGE` / `--k8s-windows-image` | `mcr.microsoft.com/dotnet/sdk:10.0-nanoserver-ltsc2022` | Stock Windows build image (match your node OS, e.g. `windowsservercore-ltsc2025` for Windows Server 2025 nodes). |
| `DESKCI_K8S_IMAGE_PULL_SECRET` / `--k8s-image-pull-secret` | *(optional)* | Kubernetes `imagePullSecret` name for pulling your ACR init image. |
| `--k8s-max-jobs` | `10` | Maximum concurrent `deskci-broker` managed Jobs. |
| `--k8s-ttl-seconds` | `120` | `ttlSecondsAfterFinished` for automatic pod/Job cleanup. |

### Optional: Building a Tiny Windows Init Image
If you also want to run **Windows container** build jobs, build a tiny Windows image containing `deskci-windows-amd64.exe` from the release:

```dockerfile
# Dockerfile.agent-init-win (use nanoserver:ltsc2022 or ltsc2025 to match your AKS Windows nodes)
FROM mcr.microsoft.com/windows/nanoserver:ltsc2022
COPY deskci-windows-amd64.exe C:/deskci.exe
```

Push it to your ACR and set `DESKCI_K8S_WINDOWS_INIT_IMAGE`.

---

## Step 3: Route Jobs in Your Pipeline YAML

Any job with `sources: sync` can run on a Kubernetes Job agent:

```yaml
- job: Build_Modern_Api
  sources: sync
  demands:
    - os=linux        # or os=windows
    # - tag=container # optional: ensure only container/k8s agents pick it up
  steps:
    - dotnet:
        command: build
        projects: src/MyApi/MyApi.csproj
        arguments: -c Release
```

### Checking Orchestrator DNS Reachability
- Your orchestrator VM must be listening on a reachable interface (e.g. `deskci server --listen 0.0.0.0:5050` or `deskci up --listen 0.0.0.0:5050`).
- Set **`--public-url`** (or `publicUrl:` in `deskci.config.yml`) to the exact DNS name reachable from your AKS pod subnet (e.g. `http://vm114.corp.local:5050`).
- Make sure firewall / NSG rules allow TCP port `5050` from your AKS pod subnet to your dev VM.

### Complete Example: Secret + Deployment + Service
```yaml
apiVersion: v1
kind: Secret
metadata:
  name: deskci-broker-secret
  namespace: deskci
type: Opaque
stringData:
  token: "<replace-with-shared-secret>"
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: deskci-broker
  namespace: deskci
spec:
  replicas: 1
  selector:
    matchLabels:
      app: deskci-broker
  template:
    metadata:
      labels:
        app: deskci-broker
    spec:
      serviceAccountName: deskci-broker
      imagePullSecrets:
        - name: acr-pull-secret
      containers:
        - name: broker
          image: myacr.azurecr.io/deskci-broker:v0.4.9
          args:
            - broker
            - --listen
            - 0.0.0.0:5060
            - --k8s-max-jobs
            - "10"
            - --k8s-ttl-seconds
            - "120"
          env:
            - name: DESKCI_BROKER_TOKEN
              valueFrom:
                secretKeyRef:
                  name: deskci-broker-secret
                  key: token
            - name: DESKCI_K8S_ENABLED
              value: "true"
            - name: DESKCI_K8S_NAMESPACE
              valueFrom:
                fieldRef:
                  fieldPath: metadata.namespace
            - name: DESKCI_K8S_LINUX_INIT_IMAGE
              value: myacr.azurecr.io/deskci-broker:v0.4.9
            - name: DESKCI_K8S_LINUX_IMAGE
              value: mcr.microsoft.com/dotnet/sdk:10.0
            - name: DESKCI_K8S_IMAGE_PULL_SECRET
              value: acr-pull-secret
          ports:
            - containerPort: 5060
          readinessProbe:
            httpGet:
              path: /healthz
              port: 5060
          livenessProbe:
            httpGet:
              path: /healthz
              port: 5060
---
apiVersion: v1
kind: Service
metadata:
  name: deskci-broker
  namespace: deskci
spec:
  selector:
    app: deskci-broker
  ports:
    - port: 5060
      targetPort: 5060
```

### Verification & Troubleshooting
```powershell
# 1. Confirm Kubernetes Job spawning is enabled on the broker
curl -H "Authorization: Bearer <token>" http://<broker-url>/api/broker/k8s

# 2. Watch ephemeral Jobs as builds run (and auto-delete after TTL)
kubectl get jobs -n deskci -l app.kubernetes.io/managed-by=deskci-broker -w

# 3. Inspect a spawned pod's logs (initContainer + main agent container)
kubectl get pods -n deskci -l app.kubernetes.io/managed-by=deskci-broker
kubectl logs -n deskci <pod-name> -c inject-deskci
kubectl logs -n deskci <pod-name> -c deskci-agent

# 4. Verify multiple devs can share the same broker
# Each dev's orchestrator sends its own --public-url in POST /api/broker/lease.
# Increase --k8s-max-jobs as needed for your cluster capacity.
```
