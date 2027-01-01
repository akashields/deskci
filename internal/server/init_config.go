package server

import (
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/akashields/deskci/internal/config"
	"github.com/akashields/deskci/internal/tlscfg"
	"gopkg.in/yaml.v3"
)

type initConfigLoadRequest struct {
	Dir string `json:"dir"`
}

type initConfigLoadResponse struct {
	Dir     string             `json:"dir"`
	Exists  bool               `json:"exists"`
	Path    string             `json:"path"`
	Content string             `json:"content,omitempty"`
	Config  *config.FileConfig `json:"config,omitempty"`
}

type initConfigSaveRequest struct {
	Dir       string `json:"dir"`
	Content   string `json:"content"`
	Overwrite bool   `json:"overwrite"`
}

type initConfigTestTLSRequest struct {
	BaseDir     string `json:"baseDir"`
	PFXFile     string `json:"pfxFile"`
	PFXPassword string `json:"pfxPassword"`
	CertFile    string `json:"certFile"`
	KeyFile     string `json:"keyFile"`
	Thumbprint  string `json:"thumbprint"`
}

type initConfigTestTLSResponse struct {
	OK       bool     `json:"ok"`
	Subject  string   `json:"subject,omitempty"`
	Issuer   string   `json:"issuer,omitempty"`
	NotAfter string   `json:"notAfter,omitempty"`
	DNSNames []string `json:"dnsNames,omitempty"`
	Message  string   `json:"message"`
}

// registerInitConfigRoutes registers the deskci.config.yml wizard endpoints
// on both the full orchestrator server and the lightweight standalone init-config server.
func registerInitConfigRoutes(mux *http.ServeMux, defaultDir string) {
	mux.HandleFunc("GET /api/init-config/defaults", func(w http.ResponseWriter, r *http.Request) {
		dir := strings.TrimSpace(defaultDir)
		if dir == "" {
			if wd, err := os.Getwd(); err == nil {
				dir = wd
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"dir": dir})
	})

	mux.HandleFunc("POST /api/init-config/load", handleInitConfigLoad)
	mux.HandleFunc("POST /api/init-config/save", handleInitConfigSave)
	mux.HandleFunc("POST /api/init-config/test-tls", handleInitConfigTestTLS)
}

func handleInitConfigLoad(w http.ResponseWriter, r *http.Request) {
	var req initConfigLoadRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	dir := strings.TrimSpace(req.Dir)
	if dir == "" {
		if wd, err := os.Getwd(); err == nil {
			dir = wd
		}
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		absDir = dir
	}

	target := filepath.Join(absDir, config.DefaultFilename)
	alt := filepath.Join(absDir, "deskci.config.yaml")
	found := ""
	if _, err := os.Stat(target); err == nil {
		found = target
	} else if _, err := os.Stat(alt); err == nil {
		found = alt
	}

	if found == "" {
		writeJSON(w, http.StatusOK, initConfigLoadResponse{
			Dir:    absDir,
			Exists: false,
			Path:   target,
		})
		return
	}

	b, err := os.ReadFile(found)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("read %s: %v", found, err))
		return
	}
	var cfg config.FileConfig
	_ = yaml.Unmarshal(b, &cfg)
	writeJSON(w, http.StatusOK, initConfigLoadResponse{
		Dir:     absDir,
		Exists:  true,
		Path:    found,
		Content: string(b),
		Config:  &cfg,
	})
}

func handleInitConfigSave(w http.ResponseWriter, r *http.Request) {
	var req initConfigSaveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	dir := strings.TrimSpace(req.Dir)
	if dir == "" {
		writeError(w, http.StatusBadRequest, "dir is required")
		return
	}
	var parsed config.FileConfig
	if err := yaml.Unmarshal([]byte(req.Content), &parsed); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid YAML: %v", err))
		return
	}

	absDir, err := filepath.Abs(dir)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid dir: %v", err))
		return
	}
	target := filepath.Join(absDir, config.DefaultFilename)
	if !req.Overwrite {
		if _, err := os.Stat(target); err == nil {
			writeError(w, http.StatusConflict, fmt.Sprintf("%s already exists; confirm overwrite to replace it", target))
			return
		}
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("create dir: %v", err))
		return
	}
	if err := os.WriteFile(target, []byte(req.Content), 0o644); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("write %s: %v", target, err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"saved": true,
		"path":  target,
		"dir":   absDir,
	})
}

func handleInitConfigTestTLS(w http.ResponseWriter, r *http.Request) {
	var req initConfigTestTLSRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	baseDir := strings.TrimSpace(req.BaseDir)
	opts := tlscfg.Options{
		PFXFile:     config.ResolvePath(baseDir, req.PFXFile),
		PFXPassword: req.PFXPassword,
		CertFile:    config.ResolvePath(baseDir, req.CertFile),
		KeyFile:     config.ResolvePath(baseDir, req.KeyFile),
		Thumbprint:  strings.TrimSpace(req.Thumbprint),
	}
	if !opts.Enabled() {
		writeJSON(w, http.StatusOK, initConfigTestTLSResponse{
			OK:      false,
			Message: "No TLS certificate configured (provide a PFX/P12 file, PEM cert/key, or Windows thumbprint).",
		})
		return
	}
	tlsCfg, err := opts.Load()
	if err != nil {
		writeJSON(w, http.StatusOK, initConfigTestTLSResponse{
			OK:      false,
			Message: err.Error(),
		})
		return
	}
	if tlsCfg == nil || len(tlsCfg.Certificates) == 0 || len(tlsCfg.Certificates[0].Certificate) == 0 {
		writeJSON(w, http.StatusOK, initConfigTestTLSResponse{
			OK:      false,
			Message: "TLS certificate loaded but contained no X.509 certificate data.",
		})
		return
	}
	leaf, err := x509.ParseCertificate(tlsCfg.Certificates[0].Certificate[0])
	if err != nil {
		writeJSON(w, http.StatusOK, initConfigTestTLSResponse{
			OK:      true,
			Message: "TLS certificate loaded successfully (could not parse leaf metadata).",
		})
		return
	}
	exp := leaf.NotAfter.UTC().Format(time.RFC3339)
	expired := time.Now().After(leaf.NotAfter)
	msg := fmt.Sprintf("Certificate valid: %s (expires %s)", leaf.Subject.CommonName, leaf.NotAfter.Format("2006-01-02"))
	if expired {
		msg = fmt.Sprintf("Certificate loaded, but EXPIRED on %s (%s)", leaf.NotAfter.Format("2006-01-02"), leaf.Subject.CommonName)
	}
	writeJSON(w, http.StatusOK, initConfigTestTLSResponse{
		OK:       !expired,
		Subject:  leaf.Subject.String(),
		Issuer:   leaf.Issuer.CommonName,
		NotAfter: exp,
		DNSNames: leaf.DNSNames,
		Message:  msg,
	})
}

// NewInitConfigHandler returns a standalone HTTP handler serving the embedded React UI
// with only the init-config and native OS file/folder picker endpoints (no SQLite DB or agents).
func NewInitConfigHandler(defaultDir string) http.Handler {
	mux := http.NewServeMux()
	registerInitConfigRoutes(mux, defaultDir)
	s := &Server{}
	mux.HandleFunc("POST /api/system/pick-folder", s.handlePickFolder)
	mux.HandleFunc("POST /api/system/pick-file", s.handlePickFile)
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "mode": "init-config"})
	})
	if uiFS, err := embeddedUI(); err == nil {
		fileServer := http.FileServer(http.FS(uiFS))
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeError(w, http.StatusNotFound, "not found")
				return
			}
			fileServer.ServeHTTP(w, r)
		})
	}
	return mux
}
