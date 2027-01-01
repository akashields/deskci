package broker

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

// WorkerInfo describes a developer machine's shared worker registered with the broker.
type WorkerInfo struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Hostname     string            `json:"hostname"`
	OS           string            `json:"os"`
	Arch         string            `json:"arch"`
	Slots        int               `json:"slots"`
	BusySlots    int               `json:"busySlots"`
	Tags         []string          `json:"tags,omitempty"`
	Capabilities map[string]string `json:"capabilities,omitempty"`
	Paused       bool              `json:"paused"`
	PausedUntil  *time.Time        `json:"pausedUntil,omitempty"`
	CPUPct       float64           `json:"cpuPct"`
	FreeRAMMB    uint64            `json:"freeRamMB"`
	MaxCPU       float64           `json:"maxCpu"`
	MinFreeRAMMB uint64            `json:"minFreeRamMB"`
	Online       bool              `json:"online"`
	LastSeenAt   time.Time         `json:"lastSeenAt"`
}

// ConnectDirective tells an idle pool worker to dial out directly to a requesting orchestrator.
type ConnectDirective struct {
	LeaseID         string `json:"leaseId"`
	OrchestratorURL string `json:"orchestratorUrl"`
	RunID           string `json:"runId"`
	JobID           string `json:"jobId"`
}

// LeaseRequest is sent by a developer's local orchestrator for a queued sources:sync job.
type LeaseRequest struct {
	OrchestratorURL string   `json:"orchestratorUrl"`
	RunID           string   `json:"runId"`
	JobID           string   `json:"jobId"`
	Demands         []string `json:"demands,omitempty"`
}

type workerConn struct {
	info WorkerInfo
	conn *websocket.Conn
	mu   sync.Mutex
}

type Server struct {
	token             string
	linuxBinaryPath   string
	windowsBinaryPath string
	k8s               *K8sSpawner
	mu                sync.Mutex
	workers           map[string]*workerConn
	upgrader          websocket.Upgrader
	mux               *http.ServeMux
}

// SetAgentBinaries configures explicit file paths for the downloadable Linux/Windows agent binaries.
func (s *Server) SetAgentBinaries(linuxPath, windowsPath string) {
	s.mu.Lock()
	s.linuxBinaryPath = strings.TrimSpace(linuxPath)
	s.windowsBinaryPath = strings.TrimSpace(windowsPath)
	s.mu.Unlock()
}

func (s *Server) SetK8sSpawner(sp *K8sSpawner) {
	s.mu.Lock()
	s.k8s = sp
	s.mu.Unlock()
}

func NewServer(token string) *Server {
	s := &Server{
		token:   strings.TrimSpace(token),
		workers: make(map[string]*workerConn),
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool { return true },
		},
		mux: http.NewServeMux(),
	}
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	s.mux.HandleFunc("GET /api/broker/workers", s.withAuth(s.handleListWorkers))
	s.mux.HandleFunc("GET /api/broker/k8s", s.withAuth(s.handleK8sStatus))
	s.mux.HandleFunc("GET /api/broker/agent/{os}/{arch}", s.withAuth(s.handleDownloadAgentBinary))
	s.mux.HandleFunc("GET /api/broker/workers/{id}/ws", s.withAuth(s.handleWorkerWS))
	s.mux.HandleFunc("POST /api/broker/workers/{id}/heartbeat", s.withAuth(s.handleHeartbeat))
	s.mux.HandleFunc("POST /api/broker/workers/{id}/pause", s.withAuth(s.handlePauseWorker))
	s.mux.HandleFunc("POST /api/broker/lease", s.withAuth(s.handleLease))
}

func (s *Server) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.token == "" {
			next(w, r)
			return
		}
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if got == "" {
			got = r.URL.Query().Get("token")
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing broker token"})
			return
		}
		next(w, r)
	}
}

func (s *Server) handleListWorkers(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	s.mu.Lock()
	out := make([]WorkerInfo, 0, len(s.workers))
	for _, wc := range s.workers {
		info := wc.info
		if info.Paused && info.PausedUntil != nil && now.After(*info.PausedUntil) {
			info.Paused = false
			info.PausedUntil = nil
			wc.info.Paused = false
			wc.info.PausedUntil = nil
		}
		out = append(out, info)
	}
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	writeJSON(w, http.StatusOK, map[string]any{"workers": out})
}

func (s *Server) handleWorkerWS(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		id = uuid.NewString()[:8]
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	// Expect initial registration message containing WorkerInfo JSON
	var info WorkerInfo
	if err := conn.ReadJSON(&info); err != nil {
		return
	}
	if info.ID == "" {
		info.ID = id
	}
	if info.Slots <= 0 {
		info.Slots = 1
	}
	info.Online = true
	info.LastSeenAt = time.Now().UTC()

	wc := &workerConn{info: info, conn: conn}
	s.mu.Lock()
	s.workers[info.ID] = wc
	s.mu.Unlock()
	log.Printf("[broker] worker registered: %s (%s, os=%s/%s, slots=%d)", info.Name, info.Hostname, info.OS, info.Arch, info.Slots)

	defer func() {
		s.mu.Lock()
		if cur, ok := s.workers[info.ID]; ok && cur == wc {
			delete(s.workers, info.ID)
		}
		s.mu.Unlock()
		log.Printf("[broker] worker disconnected: %s", info.Name)
	}()

	// Keep reading heartbeat updates until socket closes
	for {
		var hb WorkerInfo
		if err := conn.ReadJSON(&hb); err != nil {
			return
		}
		s.mu.Lock()
		wc.info.BusySlots = hb.BusySlots
		wc.info.CPUPct = hb.CPUPct
		wc.info.FreeRAMMB = hb.FreeRAMMB
		wc.info.Paused = hb.Paused
		wc.info.PausedUntil = hb.PausedUntil
		wc.info.LastSeenAt = time.Now().UTC()
		s.mu.Unlock()
	}
}

func (s *Server) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var hb struct {
		BusySlots   int        `json:"busySlots"`
		CPUPct      float64    `json:"cpuPct"`
		FreeRAMMB   uint64     `json:"freeRamMB"`
		Paused      bool       `json:"paused"`
		PausedUntil *time.Time `json:"pausedUntil,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&hb); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	wc, ok := s.workers[id]
	if ok {
		wc.info.BusySlots = hb.BusySlots
		wc.info.CPUPct = hb.CPUPct
		wc.info.FreeRAMMB = hb.FreeRAMMB
		wc.info.Paused = hb.Paused
		wc.info.PausedUntil = hb.PausedUntil
		wc.info.LastSeenAt = time.Now().UTC()
	}
	s.mu.Unlock()
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "worker not found"})
		return
	}
	writeJSON(w, http.StatusOK, wc.info)
}

func (s *Server) handlePauseWorker(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Paused          bool `json:"paused"`
		DurationMinutes int  `json:"durationMinutes,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	wc, ok := s.workers[id]
	if !ok {
		s.mu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "worker not found"})
		return
	}
	wc.info.Paused = body.Paused
	if body.Paused && body.DurationMinutes > 0 {
		until := time.Now().UTC().Add(time.Duration(body.DurationMinutes) * time.Minute)
		wc.info.PausedUntil = &until
	} else {
		wc.info.PausedUntil = nil
	}
	infoCopy := wc.info
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, infoCopy)
}

func (s *Server) handleLease(w http.ResponseWriter, r *http.Request) {
	var req LeaseRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if strings.TrimSpace(req.OrchestratorURL) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "orchestratorUrl is required"})
		return
	}

	now := time.Now().UTC()
	s.mu.Lock()
	var best *workerConn
	for _, wc := range s.workers {
		if !wc.info.Online {
			continue
		}
		if wc.info.Paused {
			if wc.info.PausedUntil != nil && now.After(*wc.info.PausedUntil) {
				wc.info.Paused = false
				wc.info.PausedUntil = nil
			} else {
				continue
			}
		}
		// Enforce host CPU/RAM guardrails at broker level so overloaded devs are never bothered
		if wc.info.MaxCPU > 0 && wc.info.CPUPct > wc.info.MaxCPU {
			continue
		}
		if wc.info.MinFreeRAMMB > 0 && wc.info.FreeRAMMB > 0 && wc.info.FreeRAMMB < wc.info.MinFreeRAMMB {
			continue
		}
		if wc.info.BusySlots >= wc.info.Slots {
			continue
		}
		if !workerMatchesDemands(wc.info, req.Demands) {
			continue
		}
		if best == nil || wc.info.BusySlots < best.info.BusySlots {
			best = wc
		}
	}
	if best == nil {
		k8sSpawner := s.k8s
		s.mu.Unlock()
		if k8sSpawner != nil {
			leaseID := uuid.NewString()[:8]
			jobName, targetOS, err := k8sSpawner.SpawnJob(r.Context(), req, leaseID)
			if err != nil {
				log.Printf("[broker] k8s job spawn failed for %s/%s: %v", req.RunID, req.JobID, err)
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{
					"error": fmt.Sprintf("no idle pool worker and k8s job spawn failed: %v", err),
				})
				return
			}
			log.Printf("[broker] spawned k8s job %s (os=%s) for %s/%s -> %s", jobName, targetOS, req.RunID, req.JobID, req.OrchestratorURL)
			writeJSON(w, http.StatusOK, map[string]any{
				"leased":          true,
				"kind":            "k8s-job",
				"leaseId":         leaseID,
				"jobName":         jobName,
				"os":              targetOS,
				"orchestratorUrl": req.OrchestratorURL,
			})
			return
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "no eligible idle pool worker available"})
		return
	}
	directive := ConnectDirective{
		LeaseID:         uuid.NewString()[:8],
		OrchestratorURL: req.OrchestratorURL,
		RunID:           req.RunID,
		JobID:           req.JobID,
	}
	best.info.BusySlots++
	workerInfo := best.info
	s.mu.Unlock()

	best.mu.Lock()
	err := best.conn.WriteJSON(directive)
	best.mu.Unlock()
	if err != nil {
		s.mu.Lock()
		if best.info.BusySlots > 0 {
			best.info.BusySlots--
		}
		s.mu.Unlock()
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": fmt.Sprintf("failed to notify worker: %v", err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"leased":          true,
		"leaseId":         directive.LeaseID,
		"orchestratorUrl": directive.OrchestratorURL,
		"worker":          workerInfo,
	})
}

func workerMatchesDemands(w WorkerInfo, demands []string) bool {
	if len(demands) == 0 {
		return true
	}
	tags := map[string]bool{}
	for _, t := range w.Tags {
		tags[strings.ToLower(t)] = true
	}
	caps := map[string]string{
		"os":       strings.ToLower(w.OS),
		"arch":     strings.ToLower(w.Arch),
		"hostname": strings.ToLower(w.Hostname),
	}
	for k, v := range w.Capabilities {
		caps[strings.ToLower(k)] = strings.ToLower(v)
	}
	for _, d := range demands {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		if strings.Contains(d, "=") {
			p := strings.SplitN(d, "=", 2)
			k := strings.ToLower(strings.TrimSpace(p[0]))
			v := strings.ToLower(strings.TrimSpace(p[1]))
			if k == "tag" {
				if !tags[v] {
					return false
				}
				continue
			}
			if caps[k] != v {
				return false
			}
		} else {
			ld := strings.ToLower(d)
			if !tags[ld] && caps[ld] == "" {
				return false
			}
		}
	}
	return true
}

func (s *Server) handleK8sStatus(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	sp := s.k8s
	s.mu.Unlock()
	if sp == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	summary := sp.ConfigSummary()
	if counts, err := sp.ReconcileJobs(r.Context()); err == nil {
		summary["capacity"] = counts
	} else {
		summary["capacityError"] = err.Error()
	}
	writeJSON(w, http.StatusOK, summary)
}

// handleDownloadAgentBinary serves the Linux or Windows DeskCI executable so vanilla
// Kubernetes initContainers (e.g. stock .NET SDK or curlimages/curl) can stage the agent
// binary without building custom init images.
func (s *Server) handleDownloadAgentBinary(w http.ResponseWriter, r *http.Request) {
	osName := strings.ToLower(strings.TrimSpace(r.PathValue("os")))
	arch := strings.ToLower(strings.TrimSpace(r.PathValue("arch")))
	if arch == "" {
		arch = "amd64"
	}

	s.mu.Lock()
	linPath := s.linuxBinaryPath
	winPath := s.windowsBinaryPath
	s.mu.Unlock()

	exe, _ := os.Executable()
	exeDir := ""
	if exe != "" {
		exeDir = filepath.Dir(exe)
	}

	var filename string
	var candidates []string
	switch osName {
	case "linux":
		filename = fmt.Sprintf("deskci-linux-%s", arch)
		if linPath != "" {
			candidates = append(candidates, linPath)
		}
		if runtime.GOOS == "linux" && runtime.GOARCH == arch && exe != "" {
			candidates = append(candidates, exe)
		}
		candidates = append(candidates,
			filepath.Join("/usr/local/share/deskci", filename),
			filepath.Join("dist", filename),
			filename,
		)
		if exeDir != "" {
			candidates = append(candidates, filepath.Join(exeDir, filename))
		}
	case "windows":
		filename = fmt.Sprintf("deskci-windows-%s.exe", arch)
		if winPath != "" {
			candidates = append(candidates, winPath)
		}
		if runtime.GOOS == "windows" && runtime.GOARCH == arch && exe != "" {
			candidates = append(candidates, exe)
		}
		candidates = append(candidates,
			filepath.Join("/usr/local/share/deskci", filename),
			filepath.Join("dist", filename),
			filename,
		)
		if exeDir != "" {
			candidates = append(candidates, filepath.Join(exeDir, filename))
		}
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("unsupported os %q (expected linux or windows)", osName)})
		return
	}

	for _, cand := range candidates {
		if cand == "" {
			continue
		}
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
			w.Header().Set("Cache-Control", "no-store")
			http.ServeFile(w, r, cand)
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{
		"error":    fmt.Sprintf("agent binary %s not found on broker", filename),
		"searched": candidates,
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
