package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/akashields/deskci/internal/broker"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

// PoolConfig configures a developer machine's worker to register with a shared DeskCI broker.
type PoolConfig struct {
	BrokerURL     string
	Token         string
	ControlListen string // e.g. 127.0.0.1:5077
	Name          string
	Slots         int
	Tags          []string
	WorkDir       string // Optional opt-in base dir for synced job workspaces
	MaxCPU        float64
	MinFreeRAMMB  uint64
}

type PoolWorker struct {
	cfg         PoolConfig
	id          string
	mu          sync.Mutex
	paused      bool
	pausedUntil *time.Time
	activeRuns  map[string]context.CancelFunc // leaseID -> cancel
	evictCh     chan struct{}
}

func NewPoolWorker(cfg PoolConfig) *PoolWorker {
	if cfg.Slots <= 0 {
		cfg.Slots = 1
	}
	if cfg.ControlListen == "" {
		cfg.ControlListen = "127.0.0.1:5077"
	}
	host, _ := os.Hostname()
	var id string
	if cfg.Name != "" {
		// Stable deterministic ID per host+name so restarting a service reuses the same identity
		// and separate working dirs/names get distinct identities.
		sum := sha256.Sum256([]byte(strings.ToLower(host + ":" + cfg.Name + ":pool")))
		id = hex.EncodeToString(sum[:4])
	} else {
		id = uuid.NewString()[:8]
	}
	if cfg.Name == "" {
		cfg.Name = fmt.Sprintf("%s-pool-%s", host, id[:4])
	}
	return &PoolWorker{
		cfg:        cfg,
		id:         id,
		activeRuns: make(map[string]context.CancelFunc),
		evictCh:    make(chan struct{}, 1),
	}
}

func (pw *PoolWorker) StartControlServer(ctx context.Context) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		pw.mu.Lock()
		defer pw.mu.Unlock()
		writeCtrlJSON(w, http.StatusOK, map[string]any{
			"id":          pw.id,
			"name":        pw.cfg.Name,
			"brokerUrl":   pw.cfg.BrokerURL,
			"paused":      pw.paused,
			"pausedUntil": pw.pausedUntil,
			"busySlots":   len(pw.activeRuns),
			"slots":       pw.cfg.Slots,
			"maxCpu":      pw.cfg.MaxCPU,
			"minFreeRam":  pw.cfg.MinFreeRAMMB,
		})
	})
	mux.HandleFunc("POST /pause", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Minutes int `json:"minutes"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		pw.mu.Lock()
		pw.paused = true
		if body.Minutes > 0 {
			u := time.Now().UTC().Add(time.Duration(body.Minutes) * time.Minute)
			pw.pausedUntil = &u
		} else {
			pw.pausedUntil = nil
		}
		pw.mu.Unlock()
		log.Printf("[pool %s] paused sharing (minutes=%d)", pw.cfg.Name, body.Minutes)
		writeCtrlJSON(w, http.StatusOK, map[string]any{"paused": true, "pausedUntil": pw.pausedUntil})
	})
	mux.HandleFunc("POST /resume", func(w http.ResponseWriter, r *http.Request) {
		pw.mu.Lock()
		pw.paused = false
		pw.pausedUntil = nil
		pw.mu.Unlock()
		log.Printf("[pool %s] resumed sharing", pw.cfg.Name)
		writeCtrlJSON(w, http.StatusOK, map[string]bool{"paused": false})
	})
	mux.HandleFunc("POST /evict", func(w http.ResponseWriter, r *http.Request) {
		count := pw.EvictAll()
		writeCtrlJSON(w, http.StatusOK, map[string]any{"evicted": count})
	})

	srv := &http.Server{Addr: pw.cfg.ControlListen, Handler: mux}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	go func() {
		log.Printf("[pool %s] local control API listening on http://%s", pw.cfg.Name, pw.cfg.ControlListen)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("[pool %s] control API error: %v", pw.cfg.Name, err)
		}
	}()
}

// EvictAll immediately terminates all currently executing borrowed jobs and marks
// them evicted so requesting orchestrators automatically re-queue them.
func (pw *PoolWorker) EvictAll() int {
	pw.mu.Lock()
	defer pw.mu.Unlock()
	count := len(pw.activeRuns)
	for leaseID, cancel := range pw.activeRuns {
		cancel()
		delete(pw.activeRuns, leaseID)
	}
	if count > 0 {
		log.Printf("[pool %s] evicted %d borrowed job(s)", pw.cfg.Name, count)
	}
	return count
}

func (pw *PoolWorker) Run(ctx context.Context) error {
	pw.StartControlServer(ctx)
	backoff := 1 * time.Second
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := pw.connectBroker(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		log.Printf("[pool %s] broker disconnected (%v), retrying in %v...", pw.cfg.Name, err, backoff)
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return ctx.Err()
		}
		if backoff < 10*time.Second {
			backoff *= 2
		}
	}
}

func (pw *PoolWorker) connectBroker(ctx context.Context) error {
	raw := strings.TrimRight(pw.cfg.BrokerURL, "/")
	wsURL := strings.Replace(strings.Replace(raw, "https://", "wss://", 1), "http://", "ws://", 1) +
		"/api/broker/workers/" + pw.id + "/ws"
	if pw.cfg.Token != "" {
		wsURL += "?token=" + pw.cfg.Token
	}

	conn, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		return err
	}
	defer conn.Close()

	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()

	host, _ := os.Hostname()
	caps := detectCapabilities()
	tags := append([]string(nil), pw.cfg.Tags...)
	if _, ok := caps["dotnet"]; ok {
		tags = appendUniqueTag(tags, "dotnet")
	}

	info := broker.WorkerInfo{
		ID:           pw.id,
		Name:         pw.cfg.Name,
		Hostname:     host,
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		Slots:        pw.cfg.Slots,
		Tags:         tags,
		Capabilities: caps,
		MaxCPU:       pw.cfg.MaxCPU,
		MinFreeRAMMB: pw.cfg.MinFreeRAMMB,
	}
	if err := conn.WriteJSON(info); err != nil {
		return err
	}
	log.Printf("[pool %s] registered with broker %s (slots=%d, maxCpu=%.0f%%, minFreeRam=%dMB)",
		pw.cfg.Name, pw.cfg.BrokerURL, pw.cfg.Slots, pw.cfg.MaxCPU, pw.cfg.MinFreeRAMMB)

	var writeMu sync.Mutex
	hbDone := make(chan struct{})
	defer close(hbDone)
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				pw.mu.Lock()
				if pw.paused && pw.pausedUntil != nil && time.Now().UTC().After(*pw.pausedUntil) {
					pw.paused = false
					pw.pausedUntil = nil
				}
				hb := broker.WorkerInfo{
					BusySlots:   len(pw.activeRuns),
					Paused:      pw.paused,
					PausedUntil: pw.pausedUntil,
				}
				pw.mu.Unlock()
				writeMu.Lock()
				_ = conn.WriteJSON(hb)
				writeMu.Unlock()
			case <-hbDone:
				return
			}
		}
	}()

	for {
		var dir broker.ConnectDirective
		if err := conn.ReadJSON(&dir); err != nil {
			return err
		}
		if dir.OrchestratorURL == "" {
			continue
		}
		go pw.serveLease(ctx, dir)
	}
}

func (pw *PoolWorker) serveLease(parentCtx context.Context, dir broker.ConnectDirective) {
	leaseCtx, cancel := context.WithCancel(parentCtx)
	pw.mu.Lock()
	pw.activeRuns[dir.LeaseID] = cancel
	pw.mu.Unlock()
	defer func() {
		cancel()
		pw.mu.Lock()
		delete(pw.activeRuns, dir.LeaseID)
		pw.mu.Unlock()
	}()

	log.Printf("[pool %s] connecting directly to orchestrator %s for lease %s (%s/%s)",
		pw.cfg.Name, dir.OrchestratorURL, dir.LeaseID, dir.RunID, dir.JobID)
	ag := New(Config{
		ServerURL: dir.OrchestratorURL,
		Name:      pw.cfg.Name,
		Slots:     1,
		Tags:      pw.cfg.Tags,
		WorkDir:   pw.cfg.WorkDir,
		Quiet:     false,
		MaxJobs:   1,
	})
	// Connect once for this lease (disconnects after completing 1 job, or when evicted/stopped)
	_ = ag.connectAndServe(leaseCtx)
}

func writeCtrlJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
