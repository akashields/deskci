package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/akashields/deskci/internal/protocol"
	"github.com/akashields/deskci/internal/runner"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

type Config struct {
	ServerURL string
	Name      string
	Slots     int
	Tags      []string
	PathMaps  []runner.PathMapping
	WorkDir   string // Optional opt-in base dir for synced job workspaces (default <temp>/deskci-src/)
	Quiet     bool
	// Pool worker fields (when BrokerURL is set, the agent runs as a shared broker worker
	// instead of a regular orchestrator agent).
	BrokerURL     string
	Token         string
	ControlListen string
	MaxCPU        float64
	MinFreeRAMMB  uint64
	// MaxJobs > 0 disconnects automatically after executing that many jobs (used for temporary broker leases).
	MaxJobs   int
	doneCount int
}

type Agent struct {
	cfg      Config
	id       string
	mu       sync.Mutex
	active   map[string]context.CancelFunc // "runID:jobID" -> cancel
	sendMu   sync.Mutex
	conn     *websocket.Conn
}

func New(cfg Config) *Agent {
	if cfg.Slots <= 0 {
		cfg.Slots = 1
	}
	host, _ := os.Hostname()
	var id string
	if cfg.Name != "" && cfg.MaxJobs == 0 {
		// Stable deterministic ID per host+name so restarting `deskci up` updates the existing row
		sum := sha256.Sum256([]byte(strings.ToLower(host + ":" + cfg.Name)))
		id = hex.EncodeToString(sum[:4])
	} else {
		id = uuid.NewString()[:8]
	}
	if cfg.Name == "" {
		cfg.Name = fmt.Sprintf("%s-%s", host, id[:4])
	}
	return &Agent{
		cfg:    cfg,
		id:     id,
		active: make(map[string]context.CancelFunc),
	}
}

// Run connects outbound to the orchestrator and loops with reconnect backoff until ctx is cancelled.
func (a *Agent) Run(ctx context.Context) error {
	backoff := 500 * time.Millisecond
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := a.connectAndServe(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if a.cfg.MaxJobs > 0 {
			a.mu.Lock()
			done := a.cfg.doneCount >= a.cfg.MaxJobs
			a.mu.Unlock()
			if done {
				return nil
			}
		}
		if !a.cfg.Quiet {
			log.Printf("[agent %s] disconnected (%v), reconnecting in %v...", a.cfg.Name, err, backoff)
		}
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return ctx.Err()
		}
		if backoff < 5*time.Second {
			backoff *= 2
		}
	}
}

func (a *Agent) connectAndServe(ctx context.Context) error {
	wsURL, err := toWSURL(a.cfg.ServerURL)
	if err != nil {
		return err
	}
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	conn, _, err := dialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		return err
	}
	defer conn.Close()

	a.sendMu.Lock()
	a.conn = conn
	a.sendMu.Unlock()

	// Cancel WS read if ctx cancels
	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()

	// Register capabilities
	host, _ := os.Hostname()
	caps := detectCapabilities()
	tags := append([]string(nil), a.cfg.Tags...)
	if _, ok := caps["dotnet"]; ok {
		tags = appendUniqueTag(tags, "dotnet")
	}
	if _, ok := caps["pwsh"]; ok {
		tags = appendUniqueTag(tags, "pwsh")
	}
	if _, ok := caps["msbuild"]; ok {
		tags = appendUniqueTag(tags, "msbuild")
	}

	if err := a.send(protocol.MsgRegister, protocol.RegisterPayload{
		AgentID:      a.id,
		Name:         a.cfg.Name,
		Hostname:     host,
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		CPUCount:     runtime.NumCPU(),
		Slots:        a.cfg.Slots,
		Tags:         tags,
		Capabilities: caps,
		Ephemeral:    a.cfg.MaxJobs > 0,
	}); err != nil {
		return err
	}

	if !a.cfg.Quiet {
		log.Printf("[agent %s] connected to %s (os=%s/%s, slots=%d, tags=%v)",
			a.cfg.Name, a.cfg.ServerURL, runtime.GOOS, runtime.GOARCH, a.cfg.Slots, tags)
	}

	// Heartbeat loop
	hbStop := make(chan struct{})
	defer close(hbStop)
	go func() {
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				a.mu.Lock()
				busy := len(a.active)
				a.mu.Unlock()
				_ = a.send(protocol.MsgHeartbeat, protocol.HeartbeatPayload{AgentID: a.id, BusySlots: busy})
			case <-hbStop:
				return
			}
		}
	}()

	// Read command loop
	for {
		var env protocol.Envelope
		if err := conn.ReadJSON(&env); err != nil {
			return err
		}
		switch env.Type {
		case protocol.MsgAssignJob:
			var job protocol.JobAssignment
			if err := json.Unmarshal(env.Payload, &job); err != nil {
				log.Printf("[agent %s] failed to unmarshal assign_job: %v", a.cfg.Name, err)
				_ = a.send(protocol.MsgLeaseAck, protocol.LeaseAckPayload{
					AgentID:  a.id,
					Accepted: false,
					ErrorMsg: fmt.Sprintf("invalid job assignment payload: %v", err),
				})
				continue
			}
			key := job.RunID + ":" + job.JobID
			a.mu.Lock()
			_, alreadyActive := a.active[key]
			a.mu.Unlock()
			if alreadyActive {
				// Idempotent duplicate delivery of an already-running job on this agent:
				// do NOT send accepted=false (which previously triggered a requeue storm!).
				log.Printf("[agent %s] WARN duplicate lease ignored (already active): runId=%s jobId=%s slot=%d agentId=%s", a.cfg.Name, job.RunID, job.JobID, job.SlotIndex, a.id)
				_ = a.send(protocol.MsgLeaseAck, protocol.LeaseAckPayload{
					AgentID:   a.id,
					RunID:     job.RunID,
					JobID:     job.JobID,
					SlotIndex: job.SlotIndex,
					Accepted:  true,
					ErrorMsg:  "duplicate lease ignored; job already active on agent",
				})
				continue
			}
			log.Printf("[agent %s] accepted lease %s/%s (slot %d)", a.cfg.Name, job.RunID, job.JobID, job.SlotIndex)
			_ = a.send(protocol.MsgLeaseAck, protocol.LeaseAckPayload{
				AgentID:   a.id,
				RunID:     job.RunID,
				JobID:     job.JobID,
				SlotIndex: job.SlotIndex,
				Accepted:  true,
			})
			go a.executeAssignedJob(ctx, job)
		case protocol.MsgCancelJob:
			var c protocol.CancelJobPayload
			if err := json.Unmarshal(env.Payload, &c); err == nil {
				key := c.RunID + ":" + c.JobID
				a.mu.Lock()
				if cancel, ok := a.active[key]; ok {
					cancel()
				}
				a.mu.Unlock()
			}
		}
	}
}

func (a *Agent) executeAssignedJob(parentCtx context.Context, job protocol.JobAssignment) {
	jobCtx, cancel := context.WithCancel(parentCtx)
	key := job.RunID + ":" + job.JobID
	a.mu.Lock()
	a.active[key] = cancel
	a.mu.Unlock()

	defer func() {
		if r := recover(); r != nil {
			errMsg := fmt.Sprintf("agent panic during job execution: %v", r)
			log.Printf("[agent %s] %s (%s/%s)", a.cfg.Name, errMsg, job.RunID, job.JobID)
			_ = a.send(protocol.MsgJobComplete, protocol.JobCompletePayload{
				RunID:    job.RunID,
				JobID:    job.JobID,
				Status:   "failed",
				ExitCode: -1,
				ErrorMsg: errMsg,
			})
		}
		cancel()
		a.mu.Lock()
		delete(a.active, key)
		a.mu.Unlock()
	}()

	if !a.cfg.Quiet {
		log.Printf("[agent %s] starting %s/%s (slot %d, sources=%s)", a.cfg.Name, job.StageID, job.JobID, job.SlotIndex, job.Sources)
	}

	// Always drive source ZIP and artifact HTTP transfers using the exact --server URL
	// this agent connected with rather than the orchestrator's --listen address (e.g. 0.0.0.0:5050).
	if httpURL := toHTTPURL(a.cfg.ServerURL); httpURL != "" {
		job.ServerURL = httpURL
	}

	firstStepLogged := false
	res := runner.ExecuteJob(jobCtx, job, a.cfg.PathMaps, runner.Callbacks{
		WorkDir: a.cfg.WorkDir,
		OnStepUpdate: func(p protocol.StepUpdatePayload) {
			if !firstStepLogged && p.Status == "running" {
				firstStepLogged = true
				if !a.cfg.Quiet {
					log.Printf("[agent %s] first step dispatched runId=%s jobId=%s stepIndex=%d agentId=%s", a.cfg.Name, job.RunID, job.JobID, p.StepIndex, a.id)
				}
			}
			isTerminal := p.Status == "succeeded" || p.Status == "failed" || p.Status == "cancelled" || p.Status == "skipped"
			if isTerminal {
				sent, retries, err := a.sendWithRetry(protocol.MsgStepUpdate, p, 3, 200*time.Millisecond)
				log.Printf("[agent %s] step_update sent=%v retries=%d runId=%s jobId=%s stepIndex=%d agentId=%s status=%s exitCode=%d err=%v",
					a.cfg.Name, sent, retries, job.RunID, job.JobID, p.StepIndex, a.id, p.Status, p.ExitCode, err)
				return
			}
			_ = a.send(protocol.MsgStepUpdate, p)
		},
		OnLogBatch: func(p protocol.LogBatchPayload) {
			_ = a.send(protocol.MsgLogBatch, p)
		},
		OnIssue: func(p protocol.IssuePayload) {
			_ = a.send(protocol.MsgIssue, p)
		},
		OnSetVar: func(p protocol.SetVarPayload) {
			_ = a.send(protocol.MsgSetVar, p)
		},
	})

	completePayload := protocol.JobCompletePayload{
		RunID:    job.RunID,
		JobID:    job.JobID,
		Status:   res.Status,
		ExitCode: res.ExitCode,
		ErrorMsg: res.ErrorMsg,
		Outputs:  res.Outputs,
	}
	sent, retries, err := a.sendWithRetry(protocol.MsgJobComplete, completePayload, 3, 200*time.Millisecond)
	log.Printf("[agent %s] job_complete completionRequestSent=%v completionRetries=%d runId=%s jobId=%s agentId=%s status=%s exitCode=%d err=%v",
		a.cfg.Name, sent, retries, job.RunID, job.JobID, a.id, res.Status, res.ExitCode, err)

	if a.cfg.MaxJobs > 0 {
		a.mu.Lock()
		a.cfg.doneCount++
		done := a.cfg.doneCount
		shouldStop := done >= a.cfg.MaxJobs
		conn := a.conn
		a.mu.Unlock()
		log.Printf("[agent %s] max-jobs progress %d/%d (disconnect=%v)", a.cfg.Name, done, a.cfg.MaxJobs, shouldStop)
		if shouldStop && conn != nil {
			_ = conn.Close()
		}
	}
}

func (a *Agent) sendWithRetry(msgType string, payload any, attempts int, backoff time.Duration) (bool, int, error) {
	if attempts <= 0 {
		attempts = 1
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		if err := a.send(msgType, payload); err == nil {
			return true, i, nil
		} else {
			lastErr = err
		}
		if i+1 < attempts {
			time.Sleep(backoff << i)
		}
	}
	return false, attempts - 1, lastErr
}

func (a *Agent) send(msgType string, payload any) error {
	env, err := protocol.MakeEnvelope(msgType, payload)
	if err != nil {
		return err
	}
	a.sendMu.Lock()
	defer a.sendMu.Unlock()
	if a.conn == nil {
		return fmt.Errorf("not connected")
	}
	_ = a.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	return a.conn.WriteJSON(env)
}

func toHTTPURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return strings.TrimRight(raw, "/")
	}
	switch u.Scheme {
	case "ws":
		u.Scheme = "http"
	case "wss":
		u.Scheme = "https"
	case "http", "https":
	default:
		u.Scheme = "http"
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return strings.TrimRight(u.String(), "/")
}

func toWSURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		u.Scheme = "ws"
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/api/agent/ws"
	return u.String(), nil
}

func detectCapabilities() map[string]string {
	caps := map[string]string{
		"os":   runtime.GOOS,
		"arch": runtime.GOARCH,
	}
	if out, err := exec.Command("dotnet", "--version").Output(); err == nil {
		v := strings.TrimSpace(string(out))
		if v != "" {
			caps["dotnet"] = v
		}
	}
	if _, err := exec.LookPath("pwsh"); err == nil {
		caps["pwsh"] = "true"
	}
	if _, err := exec.LookPath("powershell"); err == nil {
		caps["powershell"] = "true"
	}
	if _, err := exec.LookPath("msbuild"); err == nil {
		caps["msbuild"] = "true"
	}
	if _, err := exec.LookPath("devenv.com"); err == nil {
		caps["devenv"] = "true"
	} else if _, err := exec.LookPath("devenv"); err == nil {
		caps["devenv"] = "true"
	}
	if _, err := exec.LookPath("bash"); err == nil {
		caps["bash"] = "true"
	}
	if _, err := exec.LookPath("docker"); err == nil {
		caps["docker"] = "true"
	}
	if _, err := exec.LookPath("helm"); err == nil {
		caps["helm"] = "true"
	}
	if _, err := exec.LookPath("kubectl"); err == nil {
		caps["kubectl"] = "true"
	}
	if _, err := exec.LookPath("wsl"); err == nil {
		caps["wsl"] = "true"
	}
	return caps
}

func appendUniqueTag(tags []string, tag string) []string {
	for _, t := range tags {
		if strings.EqualFold(t, tag) {
			return tags
		}
	}
	return append(tags, tag)
}
