package broker

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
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
	Enabled          bool
	APIServer        string
	Namespace        string
	Token            string
	CACertPath       string
	LinuxInitImage   string // Image containing /usr/local/bin/deskci (e.g. your deskci-broker image)
	WindowsInitImage string // Image containing deskci.exe (e.g. C:\deskci\deskci.exe)
	LinuxImage       string // Stock Linux build image (default mcr.microsoft.com/dotnet/sdk:10.0)
	WindowsImage     string // Stock Windows build image (default mcr.microsoft.com/dotnet/sdk:10.0-nanoserver-ltsc2022)
	ImagePullSecret  string // Optional ACR/private registry imagePullSecret name
	MaxJobs          int    // Max concurrent deskci-broker managed Jobs (default 10)
	TTLSeconds       int    // ttlSecondsAfterFinished for completed Jobs (default 120)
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

type K8sSpawner struct {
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
		"enabled":          sp.cfg.Enabled,
		"namespace":        sp.cfg.Namespace,
		"linuxImage":       sp.cfg.LinuxImage,
		"windowsImage":     sp.cfg.WindowsImage,
		"linuxInitImage":   sp.cfg.LinuxInitImage,
		"windowsInitImage": sp.cfg.WindowsInitImage,
		"imagePullSecret":  sp.cfg.ImagePullSecret,
		"maxJobs":          sp.cfg.MaxJobs,
		"ttlSeconds":       sp.cfg.TTLSeconds,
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

// BuildJobManifest constructs the batch/v1 Job manifest using an initContainer to inject
// the deskci binary into an out-of-the-box Microsoft .NET SDK build container.
func (sp *K8sSpawner) BuildJobManifest(req LeaseRequest, leaseID, targetOS string) (string, map[string]any, error) {
	if targetOS != "windows" {
		targetOS = "linux"
	}
	var initImage, buildImage string
	if targetOS == "windows" {
		initImage = sp.cfg.WindowsInitImage
		buildImage = sp.cfg.WindowsImage
	} else {
		initImage = sp.cfg.LinuxInitImage
		buildImage = sp.cfg.LinuxImage
	}
	if strings.TrimSpace(initImage) == "" {
		return "", nil, fmt.Errorf("no init image configured for %s Kubernetes jobs", targetOS)
	}

	jobName := fmt.Sprintf("deskci-agent-%s", sanitizeK8sName(leaseID))
	agentName := fmt.Sprintf("k8s-%s-%s", targetOS, sanitizeK8sName(leaseID))

	var initCmd []string
	var mountPath string
	var mainCmd []string
	var mainArgs []string

	if targetOS == "windows" {
		mountPath = `C:\deskci`
		initCmd = []string{"cmd", "/c", `if exist C:\usr\local\bin\deskci.exe (copy /Y C:\usr\local\bin\deskci.exe C:\deskci\deskci.exe) else (copy /Y C:\deskci.exe C:\deskci\deskci.exe)`}
		mainCmd = []string{`C:\deskci\deskci.exe`}
		mainArgs = []string{
			"agent", "run",
			"--server", req.OrchestratorURL,
			"--name", agentName,
			"--slots", "1",
			"--max-jobs", "1",
			"--tags", "container,k8s,dotnet,windows",
		}
	} else {
		mountPath = "/deskci"
		initCmd = []string{"sh", "-c", "cp /usr/local/bin/deskci /deskci/deskci && chmod +x /deskci/deskci"}
		mainCmd = []string{"/deskci/deskci"}
		mainArgs = []string{
			"agent", "run",
			"--server", req.OrchestratorURL,
			"--name", agentName,
			"--slots", "1",
			"--max-jobs", "1",
			"--tags", "container,k8s,dotnet,linux",
		}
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
		},
		"initContainers": []map[string]any{
			{
				"name":            "inject-deskci",
				"image":           initImage,
				"imagePullPolicy": "IfNotPresent",
				"command":         initCmd,
				"volumeMounts": []map[string]any{
					{"name": "deskci-bin", "mountPath": mountPath},
				},
			},
		},
		"containers": []map[string]any{
			{
				"name":            "deskci-agent",
				"image":           buildImage,
				"imagePullPolicy": "IfNotPresent",
				"command":         mainCmd,
				"args":            mainArgs,
				"volumeMounts": []map[string]any{
					{"name": "deskci-bin", "mountPath": mountPath},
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

func (sp *K8sSpawner) activeJobCount(ctx context.Context) (int, error) {
	url := fmt.Sprintf("%s/apis/batch/v1/namespaces/%s/jobs?labelSelector=app.kubernetes.io/managed-by=deskci-broker",
		sp.cfg.APIServer, sp.cfg.Namespace)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	if sp.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+sp.cfg.Token)
	}
	resp, err := sp.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return 0, fmt.Errorf("list k8s jobs HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var list struct {
		Items []struct {
			Status struct {
				Active int `json:"active"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return 0, err
	}
	active := 0
	for _, it := range list.Items {
		if it.Status.Active > 0 {
			active++
		}
	}
	return active, nil
}

// SpawnJob creates an ephemeral Kubernetes Job that runs deskci agent inside a stock .NET SDK image.
func (sp *K8sSpawner) SpawnJob(ctx context.Context, req LeaseRequest, leaseID string) (string, string, error) {
	targetOS := TargetOSFromDemands(req.Demands)
	if sp.cfg.MaxJobs > 0 {
		active, err := sp.activeJobCount(ctx)
		if err != nil {
			return "", targetOS, err
		}
		if active >= sp.cfg.MaxJobs {
			return "", targetOS, fmt.Errorf("k8s job limit reached (%d/%d active)", active, sp.cfg.MaxJobs)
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
