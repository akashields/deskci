# Kubernetes Ephemeral Job Agents (`deskci broker`)

DeskCI's broker can spawn **ephemeral Kubernetes `batch/v1` Jobs** on demand when a `sources: sync` job is queued and no idle shared pool worker is available.

This lets you burst modern **.NET SDK** builds (Linux or Windows) into parallel Kubernetes pods while keeping heavy legacy builds on your local VM agent.

---

## How It Works (Vanilla `initContainer` Binary Download — Zero Custom Init Images!)

You do **not** need custom `.NET SDK` images or custom init images.

1. The broker container image ([deploy/broker/Dockerfile](../deploy/broker/Dockerfile)) bundles **both** binaries from `dist/`:
   - `/usr/local/share/deskci/deskci-linux-amd64` (also at `/usr/local/bin/deskci`)
   - `/usr/local/share/deskci/deskci-windows-amd64.exe`
2. The broker exposes authenticated binary download endpoints:
   - `GET /api/broker/agent/linux/amd64`
   - `GET /api/broker/agent/windows/amd64`
3. When a `sources: sync` job needs a pod, the broker spawns a `batch/v1` Job using **two `emptyDir` volumes**:
   - **`deskci-bin`** mounted at `/deskci` (Linux) or `C:\deskci` (Windows)
   - **`deskci-work`** (writable build workspace) mounted at `/work` (Linux) or `C:\work` (Windows)
4. A **vanilla `initContainer`** (using the stock Microsoft .NET SDK image itself — no extra image pull!) downloads the agent executable directly from the broker:
   - **Linux:** `curl -fsSL -H "Authorization: Bearer $DESKCI_BROKER_TOKEN" -o /deskci/deskci http://<broker>/api/broker/agent/linux/amd64 && chmod +x /deskci/deskci`
   - **Windows:** `Invoke-WebRequest -UseBasicParsing -Headers @{ Authorization = "Bearer $env:DESKCI_BROKER_TOKEN" } -Uri "http://<broker>/api/broker/agent/windows/amd64" -OutFile "C:\deskci\deskci.exe"`
5. The main container runs the stock Microsoft image with:
   ```text
   deskci agent run --server <orchestratorUrl> --name k8s-<os>-<leaseId> --slots 1 --max-jobs 1 --work-dir /work --tags container,k8s,dotnet,<os>
   ```
6. Because `--max-jobs 1` is passed:
   - The agent registers as **ephemeral** (`v0.4.7+`), sends `lease_ack`, runs the single job in `/work` (or `C:\work`), uploads artifacts, and exits `0`.
   - The orchestrator automatically removes it from the Agents list on disconnect.
   - Kubernetes automatically garbage-collects the finished Job and Pod after `ttlSecondsAfterFinished` (default `120s`).

*(Legacy custom init-image mode via `DESKCI_K8S_LINUX_INIT_IMAGE` / `DESKCI_K8S_WINDOWS_INIT_IMAGE` is still supported if you prefer copying from a prebuilt image instead of downloading over HTTP.)*

---

## Step 1: Build the Broker Image (with Linux + Windows Binaries)

```powershell
# Cross-compile both Linux & Windows binaries into dist/
.\build.ps1 -SkipUI -SkipTests -CrossCompile

# Build & push the broker image (bundles deskci-linux-amd64 AND deskci-windows-amd64.exe)
docker build -f deploy/broker/Dockerfile -t myacr.azurecr.io/deskci-broker:v0.4.11 dist/
docker push myacr.azurecr.io/deskci-broker:v0.4.11
```

---

## Step 2: Apply RBAC

Apply [deploy/broker/k8s-rbac.yaml](../deploy/broker/k8s-rbac.yaml) in the namespace where `deskci-broker` runs:

```powershell
kubectl apply -f deploy/broker/k8s-rbac.yaml
```

---

## Step 3: Deploy the Broker (Vanilla `initContainer` Mode)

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
          image: myacr.azurecr.io/deskci-broker:v0.4.11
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
            # In-cluster URL that vanilla initContainers download deskci binaries from
            - name: DESKCI_K8S_BROKER_URL
              value: "http://deskci-broker.deskci.svc:5060"
            # Passed via secretKeyRef to the initContainer (never embedded in pod args)
            - name: DESKCI_K8S_BROKER_TOKEN_SECRET
              value: "deskci-broker-secret"
            - name: DESKCI_K8S_BROKER_TOKEN_KEY
              value: "token"
            # Stock Microsoft .NET SDK build images (no custom images needed!)
            - name: DESKCI_K8S_LINUX_IMAGE
              value: "mcr.microsoft.com/dotnet/sdk:10.0"
            - name: DESKCI_K8S_WINDOWS_IMAGE
              value: "mcr.microsoft.com/dotnet/sdk:10.0-nanoserver-ltsc2022"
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

### Environment Variables / Flags Reference
| Env Var / Flag | Default | Purpose |
| :--- | :--- | :--- |
| `DESKCI_K8S_ENABLED` / `--k8s-enabled` | `false` | Enables spawning K8s Job agents when no idle pool worker is available. |
| `DESKCI_K8S_NAMESPACE` / `--k8s-namespace` | pod namespace | Namespace where spawned Jobs are created. |
| `DESKCI_K8S_BROKER_URL` / `--k8s-broker-url` | *(required for vanilla mode)* | In-cluster URL for vanilla `initContainer` downloads (e.g. `http://deskci-broker.deskci.svc:5060`). |
| `DESKCI_K8S_BROKER_TOKEN_SECRET` / `--k8s-broker-token-secret` | *(optional)* | K8s Secret name holding the broker token for `initContainer` downloads. |
| `DESKCI_K8S_BROKER_TOKEN_KEY` / `--k8s-broker-token-key` | `token` | Key inside `--k8s-broker-token-secret`. |
| `DESKCI_LINUX_BINARY` / `--linux-binary` | auto-detected | Explicit path to `deskci-linux-amd64` served at `/api/broker/agent/linux/amd64`. |
| `DESKCI_WINDOWS_BINARY` / `--windows-binary` | auto-detected | Explicit path to `deskci-windows-amd64.exe` served at `/api/broker/agent/windows/amd64`. |
| `DESKCI_K8S_LINUX_IMAGE` / `--k8s-linux-image` | `mcr.microsoft.com/dotnet/sdk:10.0` | Stock Linux build image. |
| `DESKCI_K8S_WINDOWS_IMAGE` / `--k8s-windows-image` | `mcr.microsoft.com/dotnet/sdk:10.0-nanoserver-ltsc2022` | Stock Windows build image (match your node OS). |
| `DESKCI_K8S_IMAGE_PULL_SECRET` / `--k8s-image-pull-secret` | *(optional)* | Optional `imagePullSecret` name for private registries. |
| `--k8s-max-jobs` | `10` | Maximum concurrent `deskci-broker` managed Jobs. |
| `--k8s-ttl-seconds` | `120` | `ttlSecondsAfterFinished` for automatic pod/Job cleanup. |
| `DESKCI_K8S_LINUX_INIT_IMAGE` / `DESKCI_K8S_WINDOWS_INIT_IMAGE` | *(optional legacy)* | Optional custom init image if copying instead of HTTP downloading. |

---

## Step 4: Verification & Direct Binary Download Check

```powershell
# 1. Confirm K8s spawning & binary endpoints are active
curl -H "Authorization: Bearer <token>" http://<broker-url>/api/broker/k8s

# 2. Test downloading Linux and Windows binaries directly from the broker
curl -fsSL -H "Authorization: Bearer <token>" -o deskci-linux-amd64 http://<broker-url>/api/broker/agent/linux/amd64
curl -fsSL -H "Authorization: Bearer <token>" -o deskci-windows-amd64.exe http://<broker-url>/api/broker/agent/windows/amd64

# 3. Watch ephemeral Jobs as builds run (auto-deleted after TTL)
kubectl get jobs -n deskci -l app.kubernetes.io/managed-by=deskci-broker -w

# 4. Inspect a spawned pod's initContainer + agent logs
kubectl logs -n deskci <pod-name> -c inject-deskci
kubectl logs -n deskci <pod-name> -c deskci-agent
```

### Routing Jobs in Pipeline YAML
```yaml
- job: Build_Modern_Api
  sources: sync
  demands:
    - os=linux        # or os=windows
  steps:
    - dotnet:
        command: build
        projects: src/MyApi/MyApi.csproj
        arguments: -c Release
```
Make sure your orchestrator VM uses `--public-url` (or `publicUrl:` in `deskci.config.yml`) pointing to its DNS name reachable from AKS pods.
