package broker

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	defaultSATokenPath = "/var/run/secrets/kubernetes.io/serviceaccount/token"
	defaultSACACert    = "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt"
	defaultSANSP       = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"
	defaultAPIServer   = "https://kubernetes.default.svc"

	DefaultLinuxDotnetImage   = "mcr.microsoft.com/dotnet/sdk:10.0"
	DefaultWindowsDotnetImage = "mcr.microsoft.com/dotnet/sdk:10.0-nanoserver-ltsc2022"
)

// K8sConfig configures the broker's ephemeral Kubernetes Job agent spawner.
// Zero external k8s dependencies are required: it calls the Kubernetes REST API
// directly using the pod's ServiceAccount token and cluster CA certificate.
type K8sConfig struct {
	Enabled           bool
	APIServer         string
	Namespace         string
	Token             string
	CACertPath        string
	BrokerURL         string // In-cluster URL used by vanilla initContainers to download agent binary (e.g. http://deskci-broker.deskci.svc:5060)
	BrokerTokenSecret string // Optional K8s Secret name containing broker auth token (key: BrokerTokenKey)
	BrokerTokenKey    string // Optional K8s Secret key (default: "token")
	LinuxInitImage    string // Optional custom init image containing /usr/local/bin/deskci (when empty, downloads via vanilla initContainer from BrokerURL)
	WindowsInitImage  string // Optional custom init image containing deskci.exe (when empty, downloads via vanilla initContainer from BrokerURL)
	LinuxImage        string // Stock Linux build image (default mcr.microsoft.com/dotnet/sdk:10.0)
	WindowsImage      string // Stock Windows build image (default mcr.microsoft.com/dotnet/sdk:10.0-nanoserver-ltsc2022)
	ImagePullSecret   string // Optional ACR/private registry imagePullSecret name
	MaxJobs           int    // Max concurrent deskci-broker managed Jobs (default 10)
	TTLSeconds        int    // ttlSecondsAfterFinished for completed Jobs (default 120)
}

func (c *K8sConfig) normalize() {
	if c.APIServer == "" {
		c.APIServer = defaultAPIServer
	}
	c.APIServer = strings.TrimRight(c.APIServer, "/")
	if c.Namespace == "" {
		if b, err := os.ReadFile(defaultSANSP); err == nil {
			c.Namespace = strings.TrimSpace(string(b))
		}
		if c.Namespace == "" {
			c.Namespace = "default"
		}
	}
	if c.Token == "" {
		if b, err := os.ReadFile(defaultSATokenPath); err == nil {
			c.Token = strings.TrimSpace(string(b))
		}
	}
	if c.CACertPath == "" {
		c.CACertPath = defaultSACACert
	}
	c.BrokerURL = strings.TrimRight(strings.TrimSpace(c.BrokerURL), "/")
	if c.BrokerTokenKey == "" {
		c.BrokerTokenKey = "token"
	}
	if c.LinuxImage == "" {
		c.LinuxImage = DefaultLinuxDotnetImage
	}
	if c.WindowsImage == "" {
		c.WindowsImage = DefaultWindowsDotnetImage
	}
	if c.MaxJobs <= 0 {
		c.MaxJobs = 10
	}
	if c.TTLSeconds <= 0 {
		c.TTLSeconds = 120
	}
}

// K8sJobCounts summarizes live Kubernetes Job states for broker capacity accounting.
type K8sJobCounts struct {
	Namespace string    `json:"namespace"`
	Active    int       `json:"activeJobCount"`
	Pending   int       `json:"pendingJobCount"`
	Succeeded int       `json:"succeededJobCount"`
	Failed    int       `json:"failedJobCount"`
	Used      int       `json:"usedCapacity"` // Active + Pending (excludes Succeeded/Failed)
	MaxJobs   int       `json:"configuredMaxJobs"`
	UpdatedAt time.Time `json:"reconciliationTimestamp"`
}

type K8sSpawner struct {
	mu     sync.Mutex
	cfg    K8sConfig
	client *http.Client
}

func NewK8sSpawner(cfg K8sConfig) (*K8sSpawner, error) {
	cfg.normalize()
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if cfg.CACertPath != "" {
		if caBytes, err := os.ReadFile(cfg.CACertPath); err == nil {
			pool := x509.NewCertPool()
			if pool.AppendCertsFromPEM(caBytes) {
				tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
			}
		}
	}
	return &K8sSpawner{
		cfg: cfg,
		client: &http.Client{
			Transport: tr,
			Timeout:   15 * time.Second,
		},
	}, nil
}

// ConfigSummary returns non-secret configuration details for status endpoints.
func (sp *K8sSpawner) ConfigSummary() map[string]any {
	return map[string]any{
		"enabled":           sp.cfg.Enabled,
		"namespace":         sp.cfg.Namespace,
		"brokerUrl":         sp.cfg.BrokerURL,
		"brokerTokenSecret": sp.cfg.BrokerTokenSecret,
		"linuxImage":        sp.cfg.LinuxImage,
		"windowsImage":      sp.cfg.WindowsImage,
		"linuxInitImage":    sp.cfg.LinuxInitImage,
		"windowsInitImage":  sp.cfg.WindowsInitImage,
		"imagePullSecret":   sp.cfg.ImagePullSecret,
		"maxJobs":           sp.cfg.MaxJobs,
		"ttlSeconds":        sp.cfg.TTLSeconds,
		"binaryEndpoints": map[string]string{
			"linux":   "/api/broker/agent/linux/amd64",
			"windows": "/api/broker/agent/windows/amd64",
		},
	}
}

// TargetOSFromDemands returns "windows" if os=windows is demanded, otherwise "linux".
func TargetOSFromDemands(demands []string) string {
	for _, d := range demands {
		ld := strings.ToLower(strings.TrimSpace(d))
		if ld == "os=windows" || ld == "windows" {
			return "windows"
		}
	}
	return "linux"
}

// BuildJobManifest constructs the batch/v1 Job manifest.
//   - If BrokerURL is configured and no custom init image is set (recommended vanilla mode),
//     an initContainer using the stock Microsoft .NET SDK image downloads the agent binary
//     directly from GET /api/broker/agent/{os}/amd64 into a shared emptyDir volume.
//   - If LinuxInitImage / WindowsInitImage is set, it copies the binary from that image instead.
//
// Both modes also mount a writable emptyDir volume at /work (Linux) or C:\work (Windows).
func (sp *K8sSpawner) BuildJobManifest(req LeaseRequest, leaseID, targetOS string) (string, map[string]any, error) {
	if targetOS != "windows" {
		targetOS = "linux"
	}
	var customInitImage, buildImage string
	if targetOS == "windows" {
		customInitImage = strings.TrimSpace(sp.cfg.WindowsInitImage)
		buildImage = sp.cfg.WindowsImage
	} else {
		customInitImage = strings.TrimSpace(sp.cfg.LinuxInitImage)
		buildImage = sp.cfg.LinuxImage
	}
	if customInitImage == "" && sp.cfg.BrokerURL == "" {
		return "", nil, fmt.Errorf("configure either DESKCI_K8S_BROKER_URL (vanilla initContainer download) or an init image for %s Kubernetes jobs", targetOS)
	}

	jobName := fmt.Sprintf("deskci-agent-%s", sanitizeK8sName(leaseID))
	agentName := fmt.Sprintf("k8s-%s-%s", targetOS, sanitizeK8sName(leaseID))

	var initImage string
	var initCmd []string
	var initEnv []map[string]any
	var mountPath string
	var workPath string
	var mainCmd []string
	var mainArgs []string

	if sp.cfg.BrokerTokenSecret != "" {
		initEnv = append(initEnv, map[string]any{
			"name": "DESKCI_BROKER_TOKEN",
			"valueFrom": map[string]any{
				"secretKeyRef": map[string]string{
					"name": sp.cfg.BrokerTokenSecret,
					"key":  sp.cfg.BrokerTokenKey,
				},
			},
		})
	}

	if targetOS == "windows" {
		mountPath = `C:\deskci`
		workPath = `C:\work`
		if customInitImage != "" {
			initImage = customInitImage
			initCmd = []string{"cmd", "/c", `if exist C:\usr\local\bin\deskci.exe (copy /Y C:\usr\local\bin\deskci.exe C:\deskci\deskci.exe) else (copy /Y C:\deskci.exe C:\deskci\deskci.exe)`}
		} else {
			initImage = buildImage
			dlURL := sp.cfg.BrokerURL + "/api/broker/agent/windows/amd64"
			initCmd = []string{"pwsh", "-NoProfile", "-Command",
				fmt.Sprintf(`$h = if ($env:DESKCI_BROKER_TOKEN) { @{ Authorization = "Bearer $env:DESKCI_BROKER_TOKEN" } } else { @{} }; Invoke-WebRequest -UseBasicParsing -Headers $h -Uri '%s' -OutFile 'C:\deskci\deskci.exe'`, dlURL),
			}
		}
		mainCmd = []string{`C:\deskci\deskci.exe`}
		mainArgs = []string{
			"agent", "run",
			"--server", req.OrchestratorURL,
			"--name", agentName,
			"--slots", "1",
			"--max-jobs", "1",
			"--work-dir", workPath,
			"--tags", "container,k8s,dotnet,windows",
		}
	} else {
		mountPath = "/deskci"
		workPath = "/work"
		if customInitImage != "" {
			initImage = customInitImage
			initCmd = []string{"sh", "-c", "cp /usr/local/bin/deskci /deskci/deskci && chmod +x /deskci/deskci"}
		} else {
			initImage = buildImage
			dlURL := sp.cfg.BrokerURL + "/api/broker/agent/linux/amd64"
			initCmd = []string{"sh", "-c",
				fmt.Sprintf(`if [ -n "$DESKCI_BROKER_TOKEN" ]; then curl -fsSL -H "Authorization: Bearer $DESKCI_BROKER_TOKEN" -o /deskci/deskci '%s'; else curl -fsSL -o /deskci/deskci '%s'; fi && chmod +x /deskci/deskci`, dlURL, dlURL),
			}
		}
		mainCmd = []string{"/deskci/deskci"}
		mainArgs = []string{
			"agent", "run",
			"--server", req.OrchestratorURL,
			"--name", agentName,
			"--slots", "1",
			"--max-jobs", "1",
			"--work-dir", workPath,
			"--tags", "container,k8s,dotnet,linux",
		}
	}

	initContainer := map[string]any{
		"name":            "inject-deskci",
		"image":           initImage,
		"imagePullPolicy": "IfNotPresent",
		"command":         initCmd,
		"volumeMounts": []map[string]any{
			{"name": "deskci-bin", "mountPath": mountPath},
		},
	}
	if len(initEnv) > 0 {
		initContainer["env"] = initEnv
	}

	podSpec := map[string]any{
		"restartPolicy": "Never",
		"nodeSelector": map[string]string{
			"kubernetes.io/os": targetOS,
		},
		"volumes": []map[string]any{
			{
				"name":     "deskci-bin",
				"emptyDir": map[string]any{},
			},
			{
				"name":     "deskci-work",
				"emptyDir": map[string]any{},
			},
		},
		"initContainers": []map[string]any{initContainer},
		"containers": []map[string]any{
			{
				"name":            "deskci-agent",
				"image":           buildImage,
				"imagePullPolicy": "IfNotPresent",
				"command":         mainCmd,
				"args":            mainArgs,
				"volumeMounts": []map[string]any{
					{"name": "deskci-bin", "mountPath": mountPath},
					{"name": "deskci-work", "mountPath": workPath},
				},
			},
		},
	}

	if sp.cfg.ImagePullSecret != "" {
		podSpec["imagePullSecrets"] = []map[string]string{
			{"name": sp.cfg.ImagePullSecret},
		}
	}

	manifest := map[string]any{
		"apiVersion": "batch/v1",
		"kind":       "Job",
		"metadata": map[string]any{
			"name":      jobName,
			"namespace": sp.cfg.Namespace,
			"labels": map[string]string{
				"app.kubernetes.io/managed-by": "deskci-broker",
				"deskci.dev/lease-id":          sanitizeK8sName(leaseID),
				"deskci.dev/os":                targetOS,
			},
			"annotations": map[string]string{
				"deskci.dev/run-id": req.RunID,
				"deskci.dev/job-id": req.JobID,
			},
		},
		"spec": map[string]any{
			"backoffLimit":            0,
			"ttlSecondsAfterFinished": sp.cfg.TTLSeconds,
			"template": map[string]any{
				"metadata": map[string]any{
					"labels": map[string]string{
						"app.kubernetes.io/managed-by": "deskci-broker",
						"deskci.dev/lease-id":          sanitizeK8sName(leaseID),
						"deskci.dev/os":                targetOS,
					},
				},
				"spec": podSpec,
			},
		},
	}
	return jobName, manifest, nil
}

// ReconcileJobs queries live Kubernetes Job status and classifies active, pending,
// succeeded, and failed Jobs. Completed Jobs (succeeded/failed) never consume capacity.
func (sp *K8sSpawner) ReconcileJobs(ctx context.Context) (K8sJobCounts, error) {
	url := fmt.Sprintf("%s/apis/batch/v1/namespaces/%s/jobs?labelSelector=app.kubernetes.io/managed-by=deskci-broker",
		sp.cfg.APIServer, sp.cfg.Namespace)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return K8sJobCounts{}, err
	}
	if sp.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+sp.cfg.Token)
	}
	resp, err := sp.client.Do(req)
	if err != nil {
		return K8sJobCounts{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return K8sJobCounts{}, fmt.Errorf("list k8s jobs HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var list struct {
		Items []struct {
			Metadata struct {
				DeletionTimestamp *string `json:"deletionTimestamp,omitempty"`
			} `json:"metadata"`
			Status struct {
				Active    int `json:"active"`
				Succeeded int `json:"succeeded"`
				Failed    int `json:"failed"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return K8sJobCounts{}, err
	}
	counts := K8sJobCounts{
		Namespace: sp.cfg.Namespace,
		MaxJobs:   sp.cfg.MaxJobs,
		UpdatedAt: time.Now().UTC(),
	}
	for _, it := range list.Items {
		// Skip jobs that are terminating / being deleted
		if it.Metadata.DeletionTimestamp != nil && *it.Metadata.DeletionTimestamp != "" {
			continue
		}
		switch {
		case it.Status.Active > 0:
			counts.Active++
		case it.Status.Succeeded > 0:
			counts.Succeeded++
		case it.Status.Failed > 0:
			counts.Failed++
		default:
			counts.Pending++
		}
	}
	counts.Used = counts.Active + counts.Pending
	log.Printf("[broker] k8s reconcile ns=%s activeJobCount=%d pendingJobCount=%d succeededJobCount=%d failedJobCount=%d usedCapacity=%d configuredMaxJobs=%d",
		counts.Namespace, counts.Active, counts.Pending, counts.Succeeded, counts.Failed, counts.Used, counts.MaxJobs)
	return counts, nil
}

// SpawnJob atomically checks live Kubernetes capacity (active + pending, excluding completed Jobs)
// and creates an ephemeral Kubernetes Job that runs deskci agent inside a stock .NET SDK image.
func (sp *K8sSpawner) SpawnJob(ctx context.Context, req LeaseRequest, leaseID string) (string, string, error) {
	sp.mu.Lock()
	defer sp.mu.Unlock()

	targetOS := TargetOSFromDemands(req.Demands)
	if sp.cfg.MaxJobs > 0 {
		counts, err := sp.ReconcileJobs(ctx)
		if err != nil {
			return "", targetOS, err
		}
		if counts.Used >= sp.cfg.MaxJobs {
			return "", targetOS, fmt.Errorf("k8s job limit reached (%d/%d capacity: active=%d pending=%d succeeded=%d failed=%d)",
				counts.Used, sp.cfg.MaxJobs, counts.Active, counts.Pending, counts.Succeeded, counts.Failed)
		}
	}
	jobName, manifest, err := sp.BuildJobManifest(req, leaseID, targetOS)
	if err != nil {
		return "", targetOS, err
	}
	body, err := json.Marshal(manifest)
	if err != nil {
		return "", targetOS, err
	}
	url := fmt.Sprintf("%s/apis/batch/v1/namespaces/%s/jobs", sp.cfg.APIServer, sp.cfg.Namespace)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", targetOS, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if sp.cfg.Token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+sp.cfg.Token)
	}
	resp, err := sp.client.Do(httpReq)
	if err != nil {
		return "", targetOS, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(resp.Body)
		return "", targetOS, fmt.Errorf("create k8s job HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return jobName, targetOS, nil
}

func sanitizeK8sName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 40 {
		out = out[:40]
	}
	if out == "" {
		return "job"
	}
	return out
}
