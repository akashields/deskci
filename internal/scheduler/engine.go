package scheduler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/akashields/deskci/internal/cache"
	"github.com/akashields/deskci/internal/pipeline"
	"github.com/akashields/deskci/internal/protocol"
	"github.com/akashields/deskci/internal/runner"
	"github.com/akashields/deskci/internal/store"
	"github.com/akashields/deskci/internal/version"
	"github.com/google/uuid"
)

// AgentSender abstracts sending messages over an agent's connection (WebSocket or in-memory test mock).
type AgentSender interface {
	Send(env protocol.Envelope) error
	Close() error
}

type StartRunRequest struct {
	PipelineID   string            `json:"pipelineId,omitempty"`
	PipelineFile string            `json:"pipelineFile,omitempty"`
	WorkspaceDir string            `json:"workspaceDir,omitempty"`
	Params       map[string]any    `json:"params,omitempty"`
	Variables    map[string]string `json:"variables,omitempty"`
	Targets           []string          `json:"targets,omitempty"`
	From              []string          `json:"from,omitempty"`
	FailFast          bool              `json:"failFast,omitempty"`
	NoCache           bool              `json:"noCache,omitempty"`
	BuildMode         string            `json:"buildMode,omitempty"`         // incremental (default) | clean | resume
	CleanPackageCache bool              `json:"cleanPackageCache,omitempty"` // explicit opt-in for shared package caches
}

type LockSnapshot struct {
	Name     string   `json:"name"`
	Capacity int      `json:"capacity"`
	InUse    int      `json:"inUse"`
	Holders  []string `json:"holders"`
}

type connectedAgent struct {
	record        store.AgentRecord
	sender        AgentSender
	activeSlots   map[int]string // slotIndex -> "runID:jobID"
	ephemeral     bool
	zeroBusyBeats int
}

type activeRun struct {
	record      *store.RunRecord
	pipeline    *pipeline.Pipeline
	jobs        map[string]*store.JobRunRecord
	included    map[string]bool // jobs included by --target / --from
	cacheKeys   map[string]string
	startSteps        map[string]int // jobID -> StartStepIndex for step-level resume
	buildMode         string
	cleanPackageCache bool
	noCache           bool
	cancelReq   bool
	failFastHit bool
}

type Engine struct {
	mu                  sync.Mutex
	store               *store.Store
	serverURL           string
	brokerURL           string
	brokerToken         string
	defaultFile         string
	defaultPipelinesDir string
	defaultWS           string
	runs                map[string]*activeRun
	agents              map[string]*connectedAgent
	rrIndex             int                  // Round-robin tie-breaker cursor across agents
	brokerLeases        map[string]time.Time // "runID:jobID" -> last lease request timestamp
	leasedAt            map[string]time.Time // "runID:jobID" -> when leased to an agent (cleared on first step or completion)
	leaseAcked          map[string]bool      // "runID:jobID" -> agent sent MsgLeaseAck{accepted:true}
	leaseTimeout        time.Duration        // max wait in `leased` before auto-releasing & requeuing
	staticNugetFeeds    map[string]pipeline.NuGetFeedSpec // lower(name) -> {name, absPath}
	lockCaps            map[string]int
	lockHolders         map[string]map[string]bool // lockName -> set of "runID:jobID"
	subsMu              sync.RWMutex
	subscribers         map[chan protocol.UIEvent]string // chan -> optional runID filter
}

func NewEngine(st *store.Store, serverURL, defaultFile, defaultWS string) *Engine {
	_ = st.MarkAllAgentsOffline()
	pDir := ""
	if defaultFile != "" {
		pDir = filepath.Dir(defaultFile)
	} else {
		pDir = defaultWS
	}
	eng := &Engine{
		store:               st,
		serverURL:           strings.TrimRight(serverURL, "/"),
		defaultFile:         defaultFile,
		defaultPipelinesDir: pDir,
		defaultWS:           defaultWS,
		runs:                make(map[string]*activeRun),
		agents:              make(map[string]*connectedAgent),
		brokerLeases:        make(map[string]time.Time),
		leasedAt:            make(map[string]time.Time),
		leaseAcked:          make(map[string]bool),
		leaseTimeout:        20 * time.Second,
		staticNugetFeeds:    make(map[string]pipeline.NuGetFeedSpec),
		lockCaps:            make(map[string]int),
		lockHolders:         make(map[string]map[string]bool),
		subscribers:         make(map[chan protocol.UIEvent]string),
	}
	go eng.runLeaseWatchdog()
	return eng
}

// SetLeaseTimeout overrides the lease-to-start timeout before a stalled lease is requeued.
func (e *Engine) SetLeaseTimeout(d time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if d > 0 {
		e.leaseTimeout = d
	}
}

func (e *Engine) runLeaseWatchdog() {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for range t.C {
		e.CheckStaleLeases(time.Now().UTC())
	}
}

// CheckStaleLeases releases and requeues any job stuck in `leased` past leaseTimeout
// without starting its first step.
func (e *Engine) CheckStaleLeases(now time.Time) int {
	e.mu.Lock()
	var stale []struct {
		runID     string
		jobID     string
		agentName string
		agentID   string
		slotIdx   int
		acked     bool
		elapsed   time.Duration
	}
	for key, started := range e.leasedAt {
		elapsed := now.Sub(started)
		if elapsed < e.leaseTimeout {
			continue
		}
		parts := strings.SplitN(key, ":", 2)
		if len(parts) != 2 {
			delete(e.leasedAt, key)
			delete(e.leaseAcked, key)
			continue
		}
		ar, ok := e.runs[parts[0]]
		if !ok {
			delete(e.leasedAt, key)
			delete(e.leaseAcked, key)
			continue
		}
		jr, ok := ar.jobs[parts[1]]
		if !ok || jr.Status != "leased" {
			delete(e.leasedAt, key)
			delete(e.leaseAcked, key)
			continue
		}
		stale = append(stale, struct {
			runID     string
			jobID     string
			agentName string
			agentID   string
			slotIdx   int
			acked     bool
			elapsed   time.Duration
		}{
			runID:     parts[0],
			jobID:     parts[1],
			agentName: jr.AgentName,
			agentID:   jr.AgentID,
			slotIdx:   jr.SlotIndex,
			acked:     e.leaseAcked[key],
			elapsed:   elapsed,
		})
	}

	if len(stale) == 0 {
		// Also wake dispatchLocked() if any running run has a queued job whose
		// broker lease cooldown has expired (e.g., after orchestrator restart or
		// ephemeral Kubernetes pod disconnect with zero matching agents online).
		hasReadyQueued := false
		for runID, ar := range e.runs {
			if ar.record.Status != "running" {
				continue
			}
			for jid, jr := range ar.jobs {
				if jr.Status != "queued" {
					continue
				}
				spec := ar.pipeline.Jobs[jid]
				if !strings.EqualFold(spec.Sources, "sync") {
					continue
				}
				if lastReq, hasPending := e.brokerLeases[runID+":"+jid]; !hasPending || !now.Before(lastReq) {
					hasReadyQueued = true
					break
				}
			}
			if hasReadyQueued {
				break
			}
		}
		if hasReadyQueued {
			e.dispatchLocked()
		}
		e.mu.Unlock()
		return 0
	}

	type evtBatch struct {
		events []protocol.UIEvent
	}
	var batch evtBatch
	for _, s := range stale {
		reason := fmt.Sprintf("lease timed out on %s (slot %d, acked=%v) after %s before first step started — releasing lease and requeuing",
			s.agentName, s.slotIdx, s.acked, s.elapsed.Round(time.Millisecond))
		log.Printf("[scheduler] %s/%s: %s", s.runID, s.jobID, reason)
		evts := e.requeueLeasedJobLocked(s.runID, s.jobID, reason, now)
		batch.events = append(batch.events, evts...)
	}
	e.dispatchLocked()
	e.mu.Unlock()

	for _, evt := range batch.events {
		e.broadcast(evt)
	}
	return len(stale)
}

func (e *Engine) requeueLeasedJobLocked(runID, jobID, reason string, now time.Time) []protocol.UIEvent {
	key := runID + ":" + jobID
	delete(e.leasedAt, key)
	delete(e.leaseAcked, key)
	delete(e.brokerLeases, key)

	ar, ok := e.runs[runID]
	if !ok {
		return nil
	}
	jr, ok := ar.jobs[jobID]
	if !ok || jr.Status != "leased" {
		return nil
	}
	var evts []protocol.UIEvent
	if ag, ok := e.agents[jr.AgentID]; ok {
		// Release only if this slot still points at this job (guards against stale leases)
		if cur, exists := ag.activeSlots[jr.SlotIndex]; exists && cur == key {
			delete(ag.activeSlots, jr.SlotIndex)
		}
		ag.record.BusySlots = len(ag.activeSlots)
		ag.record.LastSeenAt = now
		_ = e.store.UpsertAgent(&ag.record)
		evts = append(evts, protocol.UIEvent{Type: "agent_updated", Data: ag.record})
	}
	e.releaseLocksLocked(runID, jobID)
	jr.Status = "queued"
	jr.AgentID = ""
	jr.AgentName = ""
	jr.SlotIndex = 0
	jr.StartedAt = nil
	jr.ErrorMsg = reason
	_ = e.store.UpdateJobRun(jr)

	logEntry := store.LogEntry{
		Timestamp: now,
		StepIndex: 0,
		Stream:    "system",
		Text:      reason,
	}
	_ = e.store.AppendLog(runID, jobID, logEntry)
	evts = append(evts,
		protocol.UIEvent{Type: "log_batch", RunID: runID, JobID: jobID, Data: []store.LogEntry{logEntry}},
		protocol.UIEvent{Type: "job_updated", RunID: runID, JobID: jobID, Data: *jr},
		protocol.UIEvent{Type: "locks_updated", Data: e.lockSnapshotsLocked()},
	)
	return evts
}

// HandleLeaseAck records agent acceptance of a leased job, or immediately releases
// and requeues it ONLY if the authoritative current owner explicitly rejected the lease.
// Duplicate/stale rejections from non-owner agents or "already active" duplicates are ignored.
func (e *Engine) HandleLeaseAck(p protocol.LeaseAckPayload) {
	if p.RunID == "" || p.JobID == "" {
		return
	}
	key := p.RunID + ":" + p.JobID
	now := time.Now().UTC()

	e.mu.Lock()
	ar, ok := e.runs[p.RunID]
	if !ok {
		e.mu.Unlock()
		log.Printf("[scheduler] WARN lease_ack ignored (run missing) runId=%s jobId=%s candidateAgentId=%s action=ignore", p.RunID, p.JobID, p.AgentID)
		return
	}
	jr, ok := ar.jobs[p.JobID]
	if !ok {
		e.mu.Unlock()
		log.Printf("[scheduler] WARN lease_ack ignored (job missing) runId=%s jobId=%s candidateAgentId=%s action=ignore", p.RunID, p.JobID, p.AgentID)
		return
	}

	dbBefore := jr.Status
	ownerID := jr.AgentID

	// Ignore any ack from an agent that does not own the active lease.
	if p.AgentID != "" && ownerID != "" && p.AgentID != ownerID {
		e.mu.Unlock()
		log.Printf("[scheduler] WARN lease_ack ignored (non-owner) runId=%s jobId=%s candidateAgentId=%s currentOwnerAgentId=%s slotIndex=%d accepted=%v action=ignore dbBefore=%s dbAfter=%s reason=%q",
			p.RunID, p.JobID, p.AgentID, ownerID, p.SlotIndex, p.Accepted, dbBefore, dbBefore, p.ErrorMsg)
		return
	}

	if !p.Accepted {
		// If job is already running or already completed, never requeue it on a late/duplicate rejection.
		if jr.Status != "leased" {
			e.mu.Unlock()
			log.Printf("[scheduler] WARN lease_ack reject ignored (not leased) runId=%s jobId=%s candidateAgentId=%s currentOwnerAgentId=%s action=ignore dbBefore=%s dbAfter=%s reason=%q",
				p.RunID, p.JobID, p.AgentID, ownerID, dbBefore, dbBefore, p.ErrorMsg)
			return
		}
		// Never requeue if the owning agent says the job is already active on it.
		if strings.Contains(strings.ToLower(p.ErrorMsg), "already active") {
			e.leaseAcked[key] = true
			delete(e.leasedAt, key)
			e.mu.Unlock()
			log.Printf("[scheduler] WARN lease_ack already-active treated as accepted: runId=%s jobId=%s candidateAgentId=%s currentOwnerAgentId=%s action=ignore dbBefore=%s dbAfter=%s",
				p.RunID, p.JobID, p.AgentID, ownerID, dbBefore, dbBefore)
			return
		}
		reason := fmt.Sprintf("agent %s rejected lease (slot %d): %s — requeuing", p.AgentID, p.SlotIndex, p.ErrorMsg)
		log.Printf("[scheduler] lease_ack rejected runId=%s jobId=%s candidateAgentId=%s currentOwnerAgentId=%s slotIndex=%d action=reject dbBefore=%s dbAfter=queued reason=%q",
			p.RunID, p.JobID, p.AgentID, ownerID, p.SlotIndex, dbBefore, p.ErrorMsg)
		evts := e.requeueLeasedJobLocked(p.RunID, p.JobID, reason, now)
		e.dispatchLocked()
		e.mu.Unlock()
		for _, evt := range evts {
			e.broadcast(evt)
		}
		return
	}

	if jr.Status == "leased" {
		e.leaseAcked[key] = true
		// Once the authoritative owner acknowledges the lease, clear the lease-to-start
		// timeout so slow source-sync/extraction (e.g. large Windows repos) never causes
		// premature requeueing or duplicate leases on other pods.
		delete(e.leasedAt, key)
		if jr.ErrorMsg != "" {
			jr.ErrorMsg = ""
			_ = retryDBWrite(fmt.Sprintf("clear error %s/%s", p.RunID, p.JobID), func() error {
				return e.store.UpdateJobRun(jr)
			})
		}
		log.Printf("[scheduler] lease_ack accepted (timeout cleared) runId=%s jobId=%s candidateAgentId=%s currentOwnerAgentId=%s slotIndex=%d action=accept dbBefore=%s dbAfter=%s",
			p.RunID, p.JobID, p.AgentID, ownerID, jr.SlotIndex, dbBefore, jr.Status)
	} else {
		log.Printf("[scheduler] WARN lease_ack late/duplicate accept ignored runId=%s jobId=%s candidateAgentId=%s currentOwnerAgentId=%s action=ignore dbBefore=%s dbAfter=%s",
			p.RunID, p.JobID, p.AgentID, ownerID, dbBefore, dbBefore)
	}
	e.mu.Unlock()
}

func (e *Engine) SetServerURL(u string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.serverURL = strings.TrimRight(u, "/")
}

// RegisterStaticNuGetFeed registers a persistent read-only folder of .nupkg files
// exposed at /api/nuget/feeds/<name>/v3/index.json.
func (e *Engine) RegisterStaticNuGetFeed(name, dir string) {
	name = strings.TrimSpace(name)
	dir = strings.TrimSpace(dir)
	if name == "" || dir == "" {
		return
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	e.mu.Lock()
	e.staticNugetFeeds[strings.ToLower(name)] = pipeline.NuGetFeedSpec{Name: name, Path: dir}
	e.mu.Unlock()
}

// StaticNuGetFeeds returns all registered static NuGet V3 feeds in deterministic order.
func (e *Engine) StaticNuGetFeeds() []pipeline.NuGetFeedSpec {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]pipeline.NuGetFeedSpec, 0, len(e.staticNugetFeeds))
	for _, nf := range e.staticNugetFeeds {
		out = append(out, nf)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

func (e *Engine) ServerURL() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.serverURL
}

func (e *Engine) SetBroker(brokerURL, token string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.brokerURL = strings.TrimRight(strings.TrimSpace(brokerURL), "/")
	e.brokerToken = strings.TrimSpace(token)
}

func (e *Engine) BrokerConfig() (string, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.brokerConfigLocked()
}

func (e *Engine) brokerConfigLocked() (string, string) {
	u, t := e.brokerURL, e.brokerToken
	if u == "" {
		if v, _ := e.store.GetSetting("broker_url"); strings.TrimSpace(v) != "" {
			u = strings.TrimRight(strings.TrimSpace(v), "/")
		} else if env := strings.TrimSpace(os.Getenv("DESKCI_BROKER_URL")); env != "" {
			u = strings.TrimRight(env, "/")
		}
	}
	if t == "" {
		if v, _ := e.store.GetSetting("broker_token"); strings.TrimSpace(v) != "" {
			t = strings.TrimSpace(v)
		} else if env := strings.TrimSpace(os.Getenv("DESKCI_BROKER_TOKEN")); env != "" {
			t = env
		}
	}
	return u, t
}

func routableOrchestratorURL(raw string) string {
	if pub := strings.TrimRight(strings.TrimSpace(os.Getenv("DESKCI_PUBLIC_URL")), "/"); pub != "" {
		return pub
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return strings.TrimRight(raw, "/")
	}
	host := u.Hostname()
	if host == "0.0.0.0" || host == "::" || host == "" {
		if hn, err := os.Hostname(); err == nil && hn != "" {
			if port := u.Port(); port != "" {
				u.Host = hn + ":" + port
			} else {
				u.Host = hn
			}
		}
	}
	return strings.TrimRight(u.String(), "/")
}

func (e *Engine) requestBrokerLease(brokerURL, token, orchestratorURL, runID, jobID string, demands []string) (leased bool, isK8sJob bool) {
	payload, err := json.Marshal(map[string]any{
		"orchestratorUrl": orchestratorURL,
		"runId":           runID,
		"jobId":           jobID,
		"demands":         demands,
	})
	if err != nil {
		return false, false
	}
	req, err := http.NewRequest(http.MethodPost, brokerURL+"/api/broker/lease", bytes.NewReader(payload))
	if err != nil {
		return false, false
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("[scheduler] broker lease request for %s/%s failed: %v", runID, jobID, err)
		return false, false
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		log.Printf("[scheduler] broker lease for %s/%s unavailable: HTTP %d", runID, jobID, resp.StatusCode)
		return false, false
	}
	var lr struct {
		Kind    string `json:"kind"`
		JobName string `json:"jobName"`
		OS      string `json:"os"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&lr)
	if lr.Kind == "k8s-job" {
		log.Printf("[scheduler] broker spawned k8s job %s (os=%s) for %s/%s (connect -> %s)", lr.JobName, lr.OS, runID, jobID, orchestratorURL)
		return true, true
	}
	log.Printf("[scheduler] broker leased worker for %s/%s (connect -> %s)", runID, jobID, orchestratorURL)
	return true, false
}

func (e *Engine) DefaultPipelineFile() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.defaultFile
}

func (e *Engine) DefaultPipelinesDir() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.defaultPipelinesDir != "" {
		return e.defaultPipelinesDir
	}
	if e.defaultFile != "" {
		return filepath.Dir(e.defaultFile)
	}
	return e.defaultWS
}

func (e *Engine) DefaultWorkspaceDir() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.defaultWS
}

// PipelinesStorageRoot returns the central directory under which managed pipelines
// store their YAML folders (defaults to <dataDir>/pipelines, e.g. ~/.deskci/pipelines).
func (e *Engine) PipelinesStorageRoot() string {
	if custom, _ := e.store.GetSetting("pipelines_root"); strings.TrimSpace(custom) != "" {
		return strings.TrimSpace(custom)
	}
	return filepath.Join(e.store.DataDir(), "pipelines")
}

// ActivePipelineID returns the currently selected pipeline ID (if any).
func (e *Engine) ActivePipelineID() string {
	if id, _ := e.store.GetSetting("active_pipeline_id"); id != "" {
		if _, err := e.store.GetPipelineRecord(id); err == nil {
			return id
		}
	}
	if list, err := e.store.ListPipelineRecords(); err == nil && len(list) > 0 {
		return list[0].ID
	}
	return ""
}

// SelectPipeline switches the active default pipeline to a registered pipeline record.
func (e *Engine) SelectPipeline(idOrSlug string) (*store.PipelineRecord, error) {
	rec, err := e.store.GetPipelineRecord(idOrSlug)
	if err != nil {
		return nil, fmt.Errorf("pipeline %q not found", idOrSlug)
	}
	pFile := rec.PipelineFile
	if !filepath.IsAbs(pFile) {
		pFile = filepath.Join(rec.PipelinesDir, pFile)
	}
	_ = e.store.SetSetting("active_pipeline_id", rec.ID)
	_ = e.UpdatePaths(rec.PipelinesDir, pFile, rec.WorkspaceDir, false)
	return rec, nil
}

// ResolvePipelineContext resolves (pipelinesDir, pipelineFile, workspaceDir, varOverrides, pipelineRec)
// for a given pipelineID (or falls back to the active registered pipeline / engine defaults).
func (e *Engine) ResolvePipelineContext(pipelineID string) (string, string, string, map[string]string, *store.PipelineRecord, error) {
	targetID := strings.TrimSpace(pipelineID)
	if targetID == "" {
		targetID = e.ActivePipelineID()
	}
	if targetID != "" {
		rec, err := e.store.GetPipelineRecord(targetID)
		if err != nil {
			if strings.TrimSpace(pipelineID) != "" {
				return "", "", "", nil, nil, fmt.Errorf("pipeline %q not found", pipelineID)
			}
		} else {
			pf := rec.PipelineFile
			if !filepath.IsAbs(pf) {
				pf = filepath.Join(rec.PipelinesDir, pf)
			}
			return rec.PipelinesDir, pf, rec.WorkspaceDir, rec.Variables, rec, nil
		}
	}
	return e.DefaultPipelinesDir(), e.DefaultPipelineFile(), e.DefaultWorkspaceDir(), nil, nil, nil
}
// UpdatePaths updates the configured pipeline storage dir, root pipeline file, and/or
// source workspace dir at runtime and persists them in SQLite when persist=true.
func (e *Engine) UpdatePaths(pipelinesDir, pipelineFile, workspaceDir string, persist bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if strings.TrimSpace(pipelinesDir) != "" {
		abs, err := filepath.Abs(strings.TrimSpace(pipelinesDir))
		if err != nil {
			return fmt.Errorf("invalid pipelinesDir: %w", err)
		}
		e.defaultPipelinesDir = abs
		if persist {
			_ = e.store.SetSetting("pipelines_dir", abs)
		}
		// If caller didn't specify a custom pipelineFile, point to deskci.yml inside the new pipelinesDir
		if strings.TrimSpace(pipelineFile) == "" {
			candidate := filepath.Join(abs, "deskci.yml")
			e.defaultFile = candidate
			if persist {
				_ = e.store.SetSetting("pipeline_file", candidate)
			}
		}
	}
	if strings.TrimSpace(pipelineFile) != "" {
		pf := strings.TrimSpace(pipelineFile)
		if !filepath.IsAbs(pf) && e.defaultPipelinesDir != "" {
			pf = filepath.Join(e.defaultPipelinesDir, pf)
		}
		abs, err := filepath.Abs(pf)
		if err != nil {
			return fmt.Errorf("invalid pipelineFile: %w", err)
		}
		e.defaultFile = abs
		if strings.TrimSpace(pipelinesDir) == "" {
			e.defaultPipelinesDir = filepath.Dir(abs)
			if persist {
				_ = e.store.SetSetting("pipelines_dir", e.defaultPipelinesDir)
			}
		}
		if persist {
			_ = e.store.SetSetting("pipeline_file", abs)
		}
	}
	if strings.TrimSpace(workspaceDir) != "" {
		abs, err := filepath.Abs(strings.TrimSpace(workspaceDir))
		if err != nil {
			return fmt.Errorf("invalid workspaceDir: %w", err)
		}
		e.defaultWS = abs
		if persist {
			_ = e.store.SetSetting("workspace_dir", abs)
		}
	}
	return nil
}

// Subscribe registers a listener channel for real-time UI/CLI events.
func (e *Engine) Subscribe(runIDFilter string) chan protocol.UIEvent {
	ch := make(chan protocol.UIEvent, 256)
	e.subsMu.Lock()
	e.subscribers[ch] = runIDFilter
	e.subsMu.Unlock()
	return ch
}

func (e *Engine) Unsubscribe(ch chan protocol.UIEvent) {
	e.subsMu.Lock()
	delete(e.subscribers, ch)
	e.subsMu.Unlock()
	close(ch)
}

func (e *Engine) broadcast(evt protocol.UIEvent) {
	evt.Timestamp = time.Now().UTC()
	e.subsMu.RLock()
	defer e.subsMu.RUnlock()
	for ch, filter := range e.subscribers {
		if filter != "" && evt.RunID != "" && evt.RunID != filter {
			continue
		}
		select {
		case ch <- evt:
		default:
			// Drop if slow consumer so scheduler never blocks
		}
	}
}

// StartRun loads the pipeline YAML, allocates a build number, persists state, and begins dispatching.
func (e *Engine) StartRun(req StartRunRequest) (*store.RunRecord, error) {
	_, ctxFile, ctxWS, regVars, regRec, err := e.ResolvePipelineContext(req.PipelineID)
	if err != nil {
		return nil, err
	}

	pFile := req.PipelineFile
	if pFile == "" {
		pFile = ctxFile
	}
	if pFile == "" {
		return nil, fmt.Errorf("no pipeline file specified")
	}
	absFile, err := filepath.Abs(pFile)
	if err != nil {
		return nil, err
	}

	wsDir := req.WorkspaceDir
	if wsDir == "" {
		wsDir = ctxWS
	}
	if wsDir == "" {
		return nil, fmt.Errorf("no source workspace folder configured for this pipeline — edit the pipeline to set its workspaceDir")
	}
	wsDir, _ = filepath.Abs(wsDir)

	p, err := pipeline.Load(absFile, req.Params)
	if err != nil {
		return nil, err
	}

	// Merge registered pipeline variable overrides + per-run variable overrides onto YAML variables
	// BEFORE formatting BuildNumber so Major/Minor overrides per branch/hotfix take effect!
	if p.Variables == nil {
		p.Variables = map[string]string{}
	}
	for k, v := range regVars {
		p.Variables[k] = v
	}
	for k, v := range req.Variables {
		p.Variables[k] = v
	}
	pipelineDisplayName := p.Name
	pipelineID := ""
	if regRec != nil {
		pipelineID = regRec.ID
		pipelineDisplayName = regRec.Name
	}

	// Determine target / from inclusion set
	included := make(map[string]bool, len(p.Jobs))
	if len(req.Targets) == 0 && len(req.From) == 0 {
		for id := range p.Jobs {
			included[id] = true
		}
	} else {
		var ancSet, descSet map[string]bool
		if len(req.Targets) > 0 {
			ancSet, err = p.Ancestors(req.Targets)
			if err != nil {
				return nil, err
			}
		}
		if len(req.From) > 0 {
			descSet, err = p.Descendants(req.From)
			if err != nil {
				return nil, err
			}
		}
		for id := range p.Jobs {
			if ancSet != nil && descSet != nil {
				if ancSet[id] && descSet[id] {
					included[id] = true
				}
			} else if ancSet != nil && ancSet[id] {
				included[id] = true
			} else if descSet != nil && descSet[id] {
				included[id] = true
			}
		}
	}

	// Allocate build ID and formatted build number
	buildID, err := e.store.NextBuildID()
	if err != nil {
		return nil, err
	}
	buildNumber, rev, err := version.Format(p.BuildNumberFormat, p.Variables, time.Now(), e.store.NextRevision)
	if err != nil {
		return nil, err
	}

	runID := uuid.NewString()[:8]
	now := time.Now().UTC()

	artifactsDir := p.ArtifactsDir
	if !filepath.IsAbs(artifactsDir) {
		artifactsDir = filepath.Join(wsDir, artifactsDir)
	}

	// Build runtime variables map
	vars := make(map[string]string, len(p.Variables)+8)
	for k, v := range p.Variables {
		vars[k] = v
	}
	for k, v := range p.ResolvedParams {
		vars["parameters."+k] = fmt.Sprint(v)
	}
	vars["Build.BuildNumber"] = buildNumber
	vars["Build.BuildId"] = strconv.FormatInt(buildID, 10)
	vars["Build.Rev"] = strconv.Itoa(rev)
	vars["Build.SourcesDirectory"] = wsDir
	vars["DeskCI.Workspace"] = wsDir
	vars["DeskCI.ArtifactsDir"] = artifactsDir
	vars["System.ArtifactsDirectory"] = artifactsDir
	if _, ok := vars["DeskCI.PackagesDir"]; !ok {
		vars["DeskCI.PackagesDir"] = filepath.Join(artifactsDir, "nupkg")
	}
	if _, ok := vars["DeskCI.PublishDir"]; !ok {
		vars["DeskCI.PublishDir"] = filepath.Join(artifactsDir, "publish")
	}
	if _, ok := vars["DeskCI.ContentDir"]; !ok {
		vars["DeskCI.ContentDir"] = filepath.Join(artifactsDir, "content")
	}

	dagBytes, _ := json.Marshal(p)

	runRec := &store.RunRecord{
		ID:           runID,
		PipelineID:   pipelineID,
		BuildID:      buildID,
		BuildNumber:  buildNumber,
		PipelineName: pipelineDisplayName,
		PipelineFile: absFile,
		WorkspaceDir: wsDir,
		ArtifactsDir: artifactsDir,
		Status:       "running",
		FailFast:     req.FailFast,
		Params:       p.ResolvedParams,
		Variables:    vars,
		Targets:      req.Targets,
		From:         req.From,
		DagJSON:      string(dagBytes),
		CreatedAt:    now,
		StartedAt:    &now,
	}

	jobRecords := make([]store.JobRunRecord, 0, len(p.Order))
	jobMap := make(map[string]*store.JobRunRecord, len(p.Order))

	for _, jid := range p.Order {
		spec := p.Jobs[jid]
		status := "pending"
		if !included[jid] || !pipeline.EvalCondition(spec.Condition, vars) {
			status = "skipped"
		}
		steps := make([]store.StepRunRecord, len(spec.Steps))
		for i, st := range spec.Steps {
			stStatus := "pending"
			if status == "skipped" {
				stStatus = "skipped"
			}
			steps[i] = store.StepRunRecord{
				RunID:     runID,
				JobID:     jid,
				StepIndex: i,
				Name:      st.Name,
				Kind:      st.Kind(),
				Status:    stStatus,
			}
		}
		jr := store.JobRunRecord{
			RunID:       runID,
			JobID:       jid,
			StageID:     spec.StageID,
			DisplayName: spec.DisplayName,
			Status:      status,
			Attempt:     1,
			DependsOn:   spec.DependsOn,
			Locks:       spec.Locks,
			Demands:     spec.Demands,
			Outputs:     map[string]string{},
			Issues:      []store.Issue{},
			Steps:       steps,
		}
		jobRecords = append(jobRecords, jr)
	}

	if err := e.store.CreateRun(runRec, jobRecords); err != nil {
		return nil, err
	}

	for i := range jobRecords {
		jr := jobRecords[i]
		jobMap[jr.JobID] = &jr
	}

	buildMode := strings.ToLower(strings.TrimSpace(req.BuildMode))
	if buildMode == "" {
		buildMode = "incremental"
	}
	if buildMode == "clean" {
		// Perform cleanup ONCE at run start before any job executes, so downstream
		// jobs never wipe outputs/artifacts published by earlier jobs in the same run.
		runner.CleanBuildOutputs(wsDir, artifactsDir, req.CleanPackageCache, func(_ int, _ string, msg string) {
			log.Printf("[scheduler] run %s: %s", runID, msg)
		})
		if req.CleanPackageCache {
			// Explicit opt-in only: wipe shared input cache table as well
			_ = e.store.ClearJobCache()
		}
	}
	noCache := req.NoCache || buildMode == "clean"

	ar := &activeRun{
		record:            runRec,
		pipeline:          p,
		jobs:              jobMap,
		included:          included,
		cacheKeys:         make(map[string]string),
		buildMode:         buildMode,
		cleanPackageCache: req.CleanPackageCache,
		noCache:           noCache,
	}

	e.mu.Lock()
	for lk, capVal := range p.Locks {
		if existing, ok := e.lockCaps[lk]; !ok || capVal > existing {
			e.lockCaps[lk] = capVal
		}
	}
	e.runs[runID] = ar
	e.evaluateRunLocked(ar)
	e.dispatchLocked()
	runCopy := *ar.record
	runCopy.JobCounts = computeCounts(ar.jobs)
	e.mu.Unlock()

	e.broadcast(protocol.UIEvent{Type: "run_created", RunID: runID, Data: runCopy})
	return &runCopy, nil
}

// RetryFailed resets failed/cancelled jobs and their downstream skipped dependents,
// preserving all already-succeeded jobs in the run.
func (e *Engine) RetryFailed(runID string) (*store.RunRecord, error) {
	e.mu.Lock()
	ar, err := e.ensureActiveRunLocked(runID)
	if err != nil {
		e.mu.Unlock()
		return nil, err
	}

	var failedRoots []string
	for jid, jr := range ar.jobs {
		if jr.Status == "failed" || jr.Status == "cancelled" {
			failedRoots = append(failedRoots, jid)
		}
	}
	if len(failedRoots) == 0 {
		e.mu.Unlock()
		return nil, fmt.Errorf("run %s has no failed or cancelled jobs to retry", runID)
	}

	desc, err := ar.pipeline.Descendants(failedRoots)
	if err != nil {
		e.mu.Unlock()
		return nil, err
	}

	ar.cancelReq = false
	ar.failFastHit = false
	ar.record.Status = "running"
	ar.record.FinishedAt = nil
	_ = e.store.ClearRunFinished(runID)
	_ = e.store.UpdateRunStatus(runID, "running", nil, nil)

	var resetJobs []store.JobRunRecord
	for jid := range desc {
		jr := ar.jobs[jid]
		if !ar.included[jid] {
			continue
		}
		if jr.Status == "succeeded" {
			continue
		}
		leaseKey := runID + ":" + jid
		delete(e.brokerLeases, leaseKey)
		delete(e.leasedAt, leaseKey)
		delete(e.leaseAcked, leaseKey)
		jr.Status = "pending"
		jr.Attempt++
		jr.AgentID = ""
		jr.AgentName = ""
		jr.SlotIndex = 0
		jr.ExitCode = 0
		jr.ErrorMsg = ""
		jr.Issues = []store.Issue{}
		jr.QueuedAt = nil
		jr.StartedAt = nil
		jr.FinishedAt = nil
		_ = e.store.ClearJobLog(runID, jid)
		for i := range jr.Steps {
			jr.Steps[i].Status = "pending"
			jr.Steps[i].ExitCode = 0
			jr.Steps[i].StartedAt = nil
			jr.Steps[i].FinishedAt = nil
			_ = e.store.UpdateStepRun(&jr.Steps[i])
		}
		_ = e.store.UpdateJobRun(jr)
		resetJobs = append(resetJobs, *jr)
	}

	e.evaluateRunLocked(ar)
	e.dispatchLocked()
	runCopy := *ar.record
	runCopy.JobCounts = computeCounts(ar.jobs)
	e.mu.Unlock()

	for _, jr := range resetJobs {
		e.broadcast(protocol.UIEvent{Type: "job_updated", RunID: runID, JobID: jr.JobID, Data: jr})
	}
	e.broadcast(protocol.UIEvent{Type: "run_updated", RunID: runID, Data: runCopy})
	return &runCopy, nil
}

// RetryJob retries a single failed/cancelled job (and resets its downstream dependents)
// inside the existing run — keeping the same buildId/buildNumber — even while other
// independent branches of the run are still executing. When fromStep > 0, earlier
// succeeded steps are preserved and the agent resumes directly at fromStep.
func (e *Engine) RetryJob(runID, jobID string, fromStep int) (*store.RunRecord, error) {
	e.mu.Lock()
	ar, err := e.ensureActiveRunLocked(runID)
	if err != nil {
		e.mu.Unlock()
		return nil, err
	}
	target, ok := ar.jobs[jobID]
	if !ok {
		e.mu.Unlock()
		return nil, fmt.Errorf("job %q not found in run %s", jobID, runID)
	}
	if target.Status == "running" || target.Status == "leased" {
		e.mu.Unlock()
		return nil, fmt.Errorf("job %q is still running", jobID)
	}
	if fromStep < 0 || fromStep >= len(target.Steps) {
		fromStep = 0
	}
	if fromStep > 0 && strings.EqualFold(ar.buildMode, "clean") {
		// Resume from step and Clean build mode are mutually exclusive: switch run to resume
		ar.buildMode = "resume"
		ar.cleanPackageCache = false
	}

	desc, err := ar.pipeline.Descendants([]string{jobID})
	if err != nil {
		e.mu.Unlock()
		return nil, err
	}

	ar.cancelReq = false
	ar.failFastHit = false
	ar.record.Status = "running"
	ar.record.FinishedAt = nil
	_ = e.store.ClearRunFinished(runID)
	_ = e.store.UpdateRunStatus(runID, "running", nil, nil)
	if ar.startSteps == nil {
		ar.startSteps = make(map[string]int)
	}

	var resetJobs []store.JobRunRecord
	for jid := range desc {
		jr := ar.jobs[jid]
		if !ar.included[jid] {
			continue
		}
		if jid != jobID && (jr.Status == "succeeded" || jr.Status == "running" || jr.Status == "leased") {
			continue
		}
		leaseKey := runID + ":" + jid
		delete(e.brokerLeases, leaseKey)
		delete(e.leasedAt, leaseKey)
		delete(e.leaseAcked, leaseKey)
		jr.Status = "pending"
		jr.Attempt++
		jr.AgentID = ""
		jr.AgentName = ""
		jr.SlotIndex = 0
		jr.ExitCode = 0
		jr.ErrorMsg = ""
		jr.Issues = []store.Issue{}
		jr.QueuedAt = nil
		jr.StartedAt = nil
		jr.FinishedAt = nil
		if jid == jobID && fromStep > 0 {
			ar.startSteps[jid] = fromStep
			for i := range jr.Steps {
				if i < fromStep {
					continue
				}
				jr.Steps[i].Status = "pending"
				jr.Steps[i].ExitCode = 0
				jr.Steps[i].StartedAt = nil
				jr.Steps[i].FinishedAt = nil
				_ = e.store.UpdateStepRun(&jr.Steps[i])
			}
		} else {
			delete(ar.startSteps, jid)
			_ = e.store.ClearJobLog(runID, jid)
			for i := range jr.Steps {
				jr.Steps[i].Status = "pending"
				jr.Steps[i].ExitCode = 0
				jr.Steps[i].StartedAt = nil
				jr.Steps[i].FinishedAt = nil
				_ = e.store.UpdateStepRun(&jr.Steps[i])
			}
		}
		_ = e.store.UpdateJobRun(jr)
		resetJobs = append(resetJobs, *jr)
	}

	e.evaluateRunLocked(ar)
	e.dispatchLocked()
	runCopy := *ar.record
	runCopy.JobCounts = computeCounts(ar.jobs)
	e.mu.Unlock()

	for _, jr := range resetJobs {
		e.broadcast(protocol.UIEvent{Type: "job_updated", RunID: runID, JobID: jr.JobID, Data: jr})
	}
	e.broadcast(protocol.UIEvent{Type: "run_updated", RunID: runID, Data: runCopy})
	return &runCopy, nil
}
// If any agent fails to acknowledge completion within 5 seconds, those jobs are force-marked
// cancelled so the UI never stays stuck in "running".
func (e *Engine) CancelRun(runID string) error {
	e.mu.Lock()
	ar, err := e.ensureActiveRunLocked(runID)
	if err != nil {
		e.mu.Unlock()
		return fmt.Errorf("run %s is not active", runID)
	}
	ar.cancelReq = true
	now := time.Now().UTC()

	var cancelledEvents []store.JobRunRecord
	type cancelTarget struct {
		sender AgentSender
		jobID  string
	}
	var toNotify []cancelTarget
	hasInFlight := false

	for _, jr := range ar.jobs {
		switch jr.Status {
		case "pending", "queued":
			jr.Status = "cancelled"
			jr.FinishedAt = &now
			_ = e.store.UpdateJobRun(jr)
			cancelledEvents = append(cancelledEvents, *jr)
		case "leased", "running":
			hasInFlight = true
			if ag, ok := e.agents[jr.AgentID]; ok {
				toNotify = append(toNotify, cancelTarget{sender: ag.sender, jobID: jr.JobID})
			} else {
				// Agent is no longer connected — force-cancel immediately
				jr.Status = "cancelled"
				jr.ErrorMsg = "cancelled (agent offline)"
				jr.FinishedAt = &now
				_ = e.store.UpdateJobRun(jr)
				e.releaseLocksLocked(runID, jr.JobID)
				cancelledEvents = append(cancelledEvents, *jr)
				hasInFlight = false
			}
		}
	}

	e.checkRunCompletionLocked(ar)
	runCopy := *ar.record
	runCopy.JobCounts = computeCounts(ar.jobs)
	e.mu.Unlock()

	for _, t := range toNotify {
		if env, err := protocol.MakeEnvelope(protocol.MsgCancelJob, protocol.CancelJobPayload{
			RunID: runID,
			JobID: t.jobID,
		}); err == nil {
			_ = t.sender.Send(env)
		}
	}
	for _, jr := range cancelledEvents {
		e.broadcast(protocol.UIEvent{Type: "job_updated", RunID: runID, JobID: jr.JobID, Data: jr})
	}
	e.broadcast(protocol.UIEvent{Type: "run_updated", RunID: runID, Data: runCopy})

	// Safety watchdog: force-finalize any job still stuck in leased/running after 5s
	if hasInFlight {
		go func() {
			time.Sleep(5 * time.Second)
			e.mu.Lock()
			ar2, ok := e.runs[runID]
			if !ok || !ar2.cancelReq {
				e.mu.Unlock()
				return
			}
			ts := time.Now().UTC()
			var forced []store.JobRunRecord
			for _, jr := range ar2.jobs {
				if jr.Status == "leased" || jr.Status == "running" {
					jr.Status = "cancelled"
					jr.ErrorMsg = "force-cancelled after agent timeout"
					jr.FinishedAt = &ts
					for i := range jr.Steps {
						if jr.Steps[i].Status == "running" || jr.Steps[i].Status == "pending" {
							jr.Steps[i].Status = "cancelled"
							jr.Steps[i].FinishedAt = &ts
							_ = e.store.UpdateStepRun(&jr.Steps[i])
						}
					}
					_ = e.store.UpdateJobRun(jr)
					if ag, ok := e.agents[jr.AgentID]; ok {
						delete(ag.activeSlots, jr.SlotIndex)
						ag.record.BusySlots = len(ag.activeSlots)
						_ = e.store.UpsertAgent(&ag.record)
					}
					e.releaseLocksLocked(runID, jr.JobID)
					forced = append(forced, *jr)
				}
			}
			if len(forced) == 0 {
				e.mu.Unlock()
				return
			}
			e.checkRunCompletionLocked(ar2)
			rc := *ar2.record
			rc.JobCounts = computeCounts(ar2.jobs)
			locksSnap := e.lockSnapshotsLocked()
			e.mu.Unlock()

			for _, jr := range forced {
				e.broadcast(protocol.UIEvent{Type: "job_updated", RunID: runID, JobID: jr.JobID, Data: jr})
			}
			e.broadcast(protocol.UIEvent{Type: "locks_updated", Data: locksSnap})
			e.broadcast(protocol.UIEvent{Type: "run_updated", RunID: runID, Data: rc})
		}()
	}
	return nil
}

// DeleteRun removes a completed/failed/cancelled run from memory, SQLite, logs, and artifacts.
func (e *Engine) DeleteRun(runID string) error {
	e.mu.Lock()
	if ar, ok := e.runs[runID]; ok && ar.record.Status == "running" {
		e.mu.Unlock()
		return fmt.Errorf("cannot delete run %s while it is still running (cancel it first)", runID)
	}
	if _, err := e.store.GetRun(runID); err != nil {
		e.mu.Unlock()
		return fmt.Errorf("run %s not found", runID)
	}
	delete(e.runs, runID)
	err := e.store.DeleteRun(runID)
	e.mu.Unlock()
	if err != nil {
		return err
	}
	e.broadcast(protocol.UIEvent{Type: "run_deleted", RunID: runID, Data: map[string]string{"id": runID}})
	return nil
}

// RegisterAgent connects an agent and immediately triggers job dispatch.
func (e *Engine) RegisterAgent(sender AgentSender, info protocol.RegisterPayload) store.AgentRecord {
	now := time.Now().UTC()
	if info.Slots <= 0 {
		info.Slots = 1
	}
	if info.AgentID == "" {
		info.AgentID = uuid.NewString()[:8]
	}
	if info.Name == "" {
		info.Name = fmt.Sprintf("%s-%s", info.Hostname, info.AgentID[:4])
	}
	rec := store.AgentRecord{
		ID:           info.AgentID,
		Name:         info.Name,
		Hostname:     info.Hostname,
		OS:           strings.ToLower(info.OS),
		Arch:         strings.ToLower(info.Arch),
		CPUCount:     info.CPUCount,
		Slots:        info.Slots,
		BusySlots:    0,
		Tags:         info.Tags,
		Capabilities: info.Capabilities,
		Status:       "online",
		Drained:      false,
		ConnectedAt:  now,
		LastSeenAt:   now,
	}

	e.mu.Lock()
	e.agents[rec.ID] = &connectedAgent{
		record:      rec,
		sender:      sender,
		activeSlots: make(map[int]string),
		ephemeral:   info.Ephemeral,
	}
	_ = e.store.UpsertAgent(&rec)
	e.dispatchLocked()
	recCopy := e.agents[rec.ID].record
	e.mu.Unlock()

	e.broadcast(protocol.UIEvent{Type: "agent_updated", Data: recCopy})
	return recCopy
}

// UnregisterAgent marks an agent offline, releases locks, and fails any in-flight jobs on it.
func (e *Engine) UnregisterAgent(agentID string) {
	e.mu.Lock()
	ag, ok := e.agents[agentID]
	if !ok {
		e.mu.Unlock()
		return
	}
	ephemeral := ag.ephemeral
	var recCopy store.AgentRecord
	if ephemeral {
		_ = e.store.DeleteAgent(agentID)
	} else {
		now := time.Now().UTC()
		ag.record.Status = "offline"
		ag.record.BusySlots = 0
		ag.record.LastSeenAt = now
		_ = e.store.UpsertAgent(&ag.record)
		recCopy = ag.record
	}

	// Fail any jobs currently assigned to this agent
	var failedKeys []string
	for _, key := range ag.activeSlots {
		failedKeys = append(failedKeys, key)
	}
	delete(e.agents, agentID)

	for _, key := range failedKeys {
		parts := strings.SplitN(key, ":", 2)
		if len(parts) == 2 {
			e.handleJobCompleteLocked(protocol.JobCompletePayload{
				RunID:    parts[0],
				JobID:    parts[1],
				Status:   "failed",
				ExitCode: -1,
				ErrorMsg: "agent disconnected during execution",
			})
		}
	}
	e.dispatchLocked()
	e.mu.Unlock()

	if ephemeral {
		e.broadcast(protocol.UIEvent{Type: "agent_removed", Data: map[string]string{"id": agentID}})
	} else {
		e.broadcast(protocol.UIEvent{Type: "agent_updated", Data: recCopy})
	}
}

func (e *Engine) HandleHeartbeat(hb protocol.HeartbeatPayload) {
	e.mu.Lock()
	ag, ok := e.agents[hb.AgentID]
	if !ok {
		e.mu.Unlock()
		return
	}
	ag.record.LastSeenAt = time.Now().UTC()
	var staleKeys []string
	if hb.BusySlots == 0 && len(ag.activeSlots) > 0 {
		ag.zeroBusyBeats++
		if ag.zeroBusyBeats >= 2 {
			for slotIdx, key := range ag.activeSlots {
				// Only reconcile jobs that are not brand-new leases (<15s old)
				if started, has := e.leasedAt[key]; has && time.Since(started) < 15*time.Second {
					continue
				}
				staleKeys = append(staleKeys, key)
				delete(ag.activeSlots, slotIdx)
			}
			if len(staleKeys) > 0 {
				ag.record.BusySlots = len(ag.activeSlots)
				ag.zeroBusyBeats = 0
				log.Printf("[scheduler] agent %s reported busySlots=0 for consecutive heartbeats while orchestrator held %v — reconciling stale jobs", ag.record.Name, staleKeys)
			}
		}
	} else {
		ag.zeroBusyBeats = 0
	}
	_ = e.store.UpsertAgent(&ag.record)
	recCopy := ag.record

	var events []protocol.UIEvent
	if len(staleKeys) > 0 {
		events = append(events, protocol.UIEvent{Type: "agent_updated", Data: recCopy})
		for _, key := range staleKeys {
			parts := strings.SplitN(key, ":", 2)
			if len(parts) == 2 {
				events = append(events, e.handleJobCompleteLocked(protocol.JobCompletePayload{
					RunID:    parts[0],
					JobID:    parts[1],
					Status:   "failed",
					ExitCode: -1,
					ErrorMsg: fmt.Sprintf("agent %s reported no active process or lease on consecutive heartbeats", recCopy.Name),
				})...)
			}
		}
		e.dispatchLocked()
	}
	e.mu.Unlock()

	for _, evt := range events {
		e.broadcast(evt)
	}
}

func (e *Engine) SetAgentDrained(agentID string, drained bool) (*store.AgentRecord, error) {
	e.mu.Lock()
	ag, ok := e.agents[agentID]
	if !ok {
		e.mu.Unlock()
		return nil, fmt.Errorf("agent %s not online", agentID)
	}
	ag.record.Drained = drained
	_ = e.store.UpsertAgent(&ag.record)
	recCopy := ag.record
	sender := ag.sender
	if !drained {
		e.dispatchLocked()
	}
	e.mu.Unlock()

	if env, err := protocol.MakeEnvelope(protocol.MsgDrain, protocol.DrainPayload{Drained: drained}); err == nil {
		_ = sender.Send(env)
	}
	e.broadcast(protocol.UIEvent{Type: "agent_updated", Data: recCopy})
	return &recCopy, nil
}

func retryDBWrite(label string, fn func() error) error {
	var err error
	for i := 0; i < 4; i++ {
		err = fn()
		if err == nil {
			return nil
		}
		if i < 3 {
			time.Sleep(time.Duration(25*(i+1)) * time.Millisecond)
		}
	}
	log.Printf("[scheduler] ERROR persisting %s to SQLite after retries: %v", label, err)
	return err
}

func (e *Engine) HandleStepUpdate(p protocol.StepUpdatePayload) {
	e.mu.Lock()
	ar, ok := e.runs[p.RunID]
	if !ok {
		e.mu.Unlock()
		log.Printf("[scheduler] WARN step_update ignored: runId=%s not in active runs (jobId=%s stepIndex=%d status=%s)", p.RunID, p.JobID, p.StepIndex, p.Status)
		return
	}
	jr, ok := ar.jobs[p.JobID]
	if !ok || p.StepIndex < 0 || p.StepIndex >= len(jr.Steps) {
		e.mu.Unlock()
		log.Printf("[scheduler] WARN step_update ignored: runId=%s jobId=%s stepIndex=%d out of range or missing", p.RunID, p.JobID, p.StepIndex)
		return
	}
	ts := p.Timestamp
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	if jr.Status == "leased" {
		jr.Status = "running"
		if jr.StartedAt == nil {
			jr.StartedAt = &ts
		}
		key := p.RunID + ":" + p.JobID
		delete(e.leasedAt, key)
		delete(e.leaseAcked, key)
		log.Printf("[scheduler] job %s/%s entered running on %s (first step=%d)", p.RunID, p.JobID, jr.AgentName, p.StepIndex)
		_ = retryDBWrite(fmt.Sprintf("job %s/%s running", p.RunID, p.JobID), func() error {
			return e.store.UpdateJobRun(jr)
		})
	}
	st := &jr.Steps[p.StepIndex]
	dbStepBefore := st.Status
	st.Status = p.Status
	st.ExitCode = p.ExitCode
	if p.Status == "running" && st.StartedAt == nil {
		st.StartedAt = &ts
	}
	if p.Status == "succeeded" || p.Status == "failed" || p.Status == "skipped" || p.Status == "cancelled" {
		st.FinishedAt = &ts
		// Flush accumulated in-memory warning issues on step completion
		_ = retryDBWrite(fmt.Sprintf("job %s/%s issues", p.RunID, p.JobID), func() error {
			return e.store.UpdateJobRun(jr)
		})
	}
	err := retryDBWrite(fmt.Sprintf("step %s/%s[%d]", p.RunID, p.JobID, p.StepIndex), func() error {
		return e.store.UpdateStepRun(st)
	})
	if p.Status != "running" || dbStepBefore != p.Status {
		log.Printf("[scheduler] step_update persisted runId=%s jobId=%s stepIndex=%d agentId=%s exitCode=%d dbBefore=%s dbAfter=%s err=%v",
			p.RunID, p.JobID, p.StepIndex, jr.AgentID, p.ExitCode, dbStepBefore, st.Status, err)
	}
	stCopy := *st
	jrCopy := *jr
	e.mu.Unlock()

	e.broadcast(protocol.UIEvent{Type: "step_updated", RunID: p.RunID, JobID: p.JobID, Data: stCopy})
	e.broadcast(protocol.UIEvent{Type: "job_updated", RunID: p.RunID, JobID: p.JobID, Data: jrCopy})
}

func (e *Engine) HandleLogBatch(b protocol.LogBatchPayload) {
	if len(b.Entries) == 0 {
		return
	}
	_ = e.store.AppendLogs(b.RunID, b.JobID, b.Entries)
	e.broadcast(protocol.UIEvent{
		Type:  "log_batch",
		RunID: b.RunID,
		JobID: b.JobID,
		Data:  b.Entries,
	})
}

const maxPersistedIssuesPerJob = 200

func (e *Engine) HandleIssue(p protocol.IssuePayload) {
	e.mu.Lock()
	ar, ok := e.runs[p.RunID]
	if !ok {
		e.mu.Unlock()
		return
	}
	jr, ok := ar.jobs[p.JobID]
	if !ok {
		e.mu.Unlock()
		return
	}
	if len(jr.Issues) < maxPersistedIssuesPerJob {
		jr.Issues = append(jr.Issues, p.Issue)
	}
	// Only write synchronously to SQLite for errors; warnings are flushed in batch
	// on step completion and job_complete so thousands of MSBuild warnings never stall
	// the agent WebSocket reader loop.
	if strings.EqualFold(p.Issue.Type, "error") {
		_ = e.store.UpdateJobRun(jr)
	}
	jrCopy := *jr
	e.mu.Unlock()

	e.broadcast(protocol.UIEvent{Type: "job_updated", RunID: p.RunID, JobID: p.JobID, Data: jrCopy})
}

func (e *Engine) HandleSetVar(p protocol.SetVarPayload) {
	e.mu.Lock()
	ar, ok := e.runs[p.RunID]
	if ok {
		if jr, ok := ar.jobs[p.JobID]; ok && p.IsOutput {
			if jr.Outputs == nil {
				jr.Outputs = map[string]string{}
			}
			jr.Outputs[p.Name] = p.Value
			_ = e.store.UpdateJobRun(jr)
		}
	}
	e.mu.Unlock()
}

func (e *Engine) HandleJobComplete(p protocol.JobCompletePayload) {
	e.mu.Lock()
	events := e.handleJobCompleteLocked(p)
	e.dispatchLocked()
	e.mu.Unlock()

	for _, evt := range events {
		e.broadcast(evt)
	}
}

func (e *Engine) handleJobCompleteLocked(p protocol.JobCompletePayload) []protocol.UIEvent {
	var events []protocol.UIEvent
	ar, ok := e.runs[p.RunID]
	if !ok {
		log.Printf("[scheduler] WARN job_complete ignored: runId=%s not in active runs (jobId=%s status=%s exitCode=%d)",
			p.RunID, p.JobID, p.Status, p.ExitCode)
		return events
	}
	jr, ok := ar.jobs[p.JobID]
	if !ok {
		log.Printf("[scheduler] WARN job_complete ignored: runId=%s jobId=%s not found in active run (status=%s exitCode=%d)",
			p.RunID, p.JobID, p.Status, p.ExitCode)
		return events
	}

	dbStatusBefore := jr.Status
	now := time.Now().UTC()
	leaseKey := p.RunID + ":" + p.JobID
	delete(e.leasedAt, leaseKey)
	delete(e.leaseAcked, leaseKey)
	delete(e.brokerLeases, leaseKey)

	// If a borrowed remote worker evicted this job (e.g. host developer paused/reclaimed CPU),
	// release its slot & locks and automatically re-queue it without failing the build!
	if p.Status == "evicted" {
		delete(e.brokerLeases, p.RunID+":"+p.JobID)
		if ag, ok := e.agents[jr.AgentID]; ok {
			delete(ag.activeSlots, jr.SlotIndex)
			ag.record.BusySlots = len(ag.activeSlots)
			ag.record.LastSeenAt = now
			_ = e.store.UpsertAgent(&ag.record)
			events = append(events, protocol.UIEvent{Type: "agent_updated", Data: ag.record})
		}
		e.releaseLocksLocked(p.RunID, p.JobID)
		events = append(events, protocol.UIEvent{Type: "locks_updated", Data: e.lockSnapshotsLocked()})
		jr.Status = "queued"
		jr.Attempt++
		jr.AgentID = ""
		jr.AgentName = ""
		jr.SlotIndex = 0
		jr.ErrorMsg = "evicted by host worker — re-queued automatically"
		jr.QueuedAt = &now
		jr.StartedAt = nil
		jr.FinishedAt = nil
		_ = e.store.UpdateJobRun(jr)
		events = append(events, protocol.UIEvent{Type: "job_updated", RunID: p.RunID, JobID: p.JobID, Data: *jr})
		return events
	}

	delete(e.brokerLeases, p.RunID+":"+p.JobID)
	jr.Status = p.Status
	jr.ExitCode = p.ExitCode
	jr.ErrorMsg = p.ErrorMsg
	jr.FinishedAt = &now
	if jr.StartedAt == nil {
		jr.StartedAt = &now
	}
	for k, v := range p.Outputs {
		if jr.Outputs == nil {
			jr.Outputs = map[string]string{}
		}
		jr.Outputs[k] = v
	}
	// Reconcile any steps left in `running` if job_complete arrived out-of-order or a step_update dropped.
	for i := range jr.Steps {
		st := &jr.Steps[i]
		if st.Status == "running" {
			log.Printf("[scheduler] WARN reconciling step stuck in running on job_complete: runId=%s jobId=%s stepIndex=%d jobStatus=%s",
				p.RunID, p.JobID, i, p.Status)
			st.Status = p.Status
			st.ExitCode = p.ExitCode
			if st.FinishedAt == nil {
				st.FinishedAt = &now
			}
			_ = retryDBWrite(fmt.Sprintf("reconcile step %s/%s[%d]", p.RunID, p.JobID, i), func() error {
				return e.store.UpdateStepRun(st)
			})
			events = append(events, protocol.UIEvent{Type: "step_updated", RunID: p.RunID, JobID: p.JobID, Data: *st})
		}
	}
	dbErr := retryDBWrite(fmt.Sprintf("job_complete %s/%s", p.RunID, p.JobID), func() error {
		return e.store.UpdateJobRun(jr)
	})
	log.Printf("[scheduler] job_complete persisted runId=%s jobId=%s agentId=%s exitCode=%d dbBefore=%s dbAfter=%s err=%v",
		p.RunID, p.JobID, jr.AgentID, p.ExitCode, dbStatusBefore, jr.Status, dbErr)
	if dbStatusBefore == jr.Status && (jr.Status == "running" || jr.Status == "leased") {
		log.Printf("[scheduler] WARN job_complete left status unchanged: runId=%s jobId=%s status=%s",
			p.RunID, p.JobID, jr.Status)
	}
	events = append(events, protocol.UIEvent{Type: "job_updated", RunID: p.RunID, JobID: p.JobID, Data: *jr})

	// Persist content-hash cache entry when a job with declared inputs succeeds
	if p.Status == "succeeded" {
		if ck := ar.cacheKeys[p.JobID]; ck != "" {
			_ = e.store.SetJobCache(ck, p.JobID, p.RunID, jr.Outputs)
		}
	}

	// Free agent slot
	if ag, ok := e.agents[jr.AgentID]; ok {
		delete(ag.activeSlots, jr.SlotIndex)
		ag.record.BusySlots = len(ag.activeSlots)
		ag.record.LastSeenAt = now
		_ = e.store.UpsertAgent(&ag.record)
		events = append(events, protocol.UIEvent{Type: "agent_updated", Data: ag.record})
	}

	// Release any resource locks held by this job
	e.releaseLocksLocked(p.RunID, p.JobID)
	events = append(events, protocol.UIEvent{Type: "locks_updated", Data: e.lockSnapshotsLocked()})

	// Fail-fast check
	if p.Status == "failed" && ar.record.FailFast && !ar.failFastHit {
		ar.failFastHit = true
		for _, other := range ar.jobs {
			if other.Status == "pending" || other.Status == "queued" {
				other.Status = "cancelled"
				other.FinishedAt = &now
				_ = e.store.UpdateJobRun(other)
				events = append(events, protocol.UIEvent{Type: "job_updated", RunID: p.RunID, JobID: other.JobID, Data: *other})
			}
		}
	}

	// Re-evaluate downstream jobs (queue ready jobs, skip dependents of failed jobs)
	changedJobs := e.evaluateRunLocked(ar)
	for _, cj := range changedJobs {
		events = append(events, protocol.UIEvent{Type: "job_updated", RunID: p.RunID, JobID: cj.JobID, Data: cj})
	}

	e.checkRunCompletionLocked(ar)
	runCopy := *ar.record
	runCopy.JobCounts = computeCounts(ar.jobs)
	events = append(events, protocol.UIEvent{Type: "run_updated", RunID: p.RunID, Data: runCopy})
	return events
}

// evaluateRunLocked transitions pending jobs to queued (when all deps succeeded)
// or skipped (when any dependency failed/cancelled/skipped due to failure).
func (e *Engine) evaluateRunLocked(ar *activeRun) []store.JobRunRecord {
	var changed []store.JobRunRecord
	now := time.Now().UTC()

	for _, jid := range ar.pipeline.Order {
		jr := ar.jobs[jid]
		if jr.Status != "pending" {
			continue
		}
		allSatisfied := true
		depBlocked := false

		for _, depID := range jr.DependsOn {
			// If depID was excluded by --from filter, treat as satisfied
			if !ar.included[depID] {
				continue
			}
			dep := ar.jobs[depID]
			switch dep.Status {
			case "succeeded", "cached":
				continue
			case "failed", "cancelled", "skipped":
				depBlocked = true
			default:
				allSatisfied = false
			}
		}

		if depBlocked {
			jr.Status = "skipped"
			jr.FinishedAt = &now
			for i := range jr.Steps {
				jr.Steps[i].Status = "skipped"
				_ = e.store.UpdateStepRun(&jr.Steps[i])
			}
			_ = e.store.UpdateJobRun(jr)
			changed = append(changed, *jr)
		} else if allSatisfied {
			spec := ar.pipeline.Jobs[jid]
			if len(spec.Inputs) > 0 {
				if ck, err := cache.ComputeJobKey(ar.record.WorkspaceDir, spec, ar.cacheKeys); err == nil && ck != "" {
					if ar.cacheKeys == nil {
						ar.cacheKeys = make(map[string]string)
					}
					ar.cacheKeys[jid] = ck
					if !ar.noCache {
						if cachedOuts, cachedFromRun, ok := e.store.GetJobCache(ck); ok {
							jr.Status = "cached"
							jr.AgentName = "cache:" + cachedFromRun
							jr.Outputs = cachedOuts
							jr.StartedAt = &now
							jr.FinishedAt = &now
							for i := range jr.Steps {
								jr.Steps[i].Status = "cached"
								_ = e.store.UpdateStepRun(&jr.Steps[i])
							}
							_ = e.store.UpdateJobRun(jr)
							changed = append(changed, *jr)
							continue
						}
					}
				}
			}
			jr.Status = "queued"
			jr.QueuedAt = &now
			_ = e.store.UpdateJobRun(jr)
			changed = append(changed, *jr)
		}
	}
	return changed
}

func (e *Engine) checkRunCompletionLocked(ar *activeRun) {
	counts := computeCounts(ar.jobs)
	if counts.Pending > 0 || counts.Queued > 0 || counts.Running > 0 {
		return
	}
	now := time.Now().UTC()
	status := "succeeded"
	if ar.cancelReq || counts.Cancelled > 0 {
		status = "cancelled"
	} else if counts.Failed > 0 {
		status = "failed"
	}
	ar.record.Status = status
	ar.record.FinishedAt = &now
	_ = e.store.UpdateRunStatus(ar.record.ID, status, nil, &now)
}

// dispatchLocked matches queued jobs to idle capable agent slots while enforcing locks.
func (e *Engine) dispatchLocked() {
	// Collect active run IDs in stable order
	runIDs := make([]string, 0, len(e.runs))
	for id, ar := range e.runs {
		if ar.record.Status == "running" {
			runIDs = append(runIDs, id)
		}
	}
	sort.Strings(runIDs)

	for _, runID := range runIDs {
		ar := e.runs[runID]
		for _, jid := range ar.pipeline.Order {
			jr := ar.jobs[jid]
			if jr.Status != "queued" {
				continue
			}
			spec := ar.pipeline.Jobs[jid]

			// Find a matching online, non-drained agent with a free slot (honoring job sources: mode)
			ag, slotIdx := e.findAvailableAgentLocked(spec.Demands, spec.Sources)
			if strings.EqualFold(spec.Sources, "sync") {
				if bURL, bTok := e.brokerConfigLocked(); bURL != "" {
					leaseKey := runID + ":" + jid
					lastReq, hasPending := e.brokerLeases[leaseKey]
					cooldownActive := hasPending && time.Now().Before(lastReq)
					// Spread work across remote broker workers before stacking a 2nd+ slot
					// onto an already-busy local/connected agent.
					if ag == nil || len(ag.activeSlots) > 0 {
						if cooldownActive {
							continue
						}
						orchURL := routableOrchestratorURL(e.serverURL)
						demandsCopy := append([]string(nil), spec.Demands...)
						// Try leasing synchronously so we only fall back to
						// stacking onto a busy local slot if no idle pool worker or k8s job is available.
						leased, isK8s := e.requestBrokerLease(bURL, bTok, orchURL, runID, jid, demandsCopy)
						if leased {
							cooldown := 10 * time.Second
							if isK8s {
								cooldown = 60 * time.Second
							}
							e.brokerLeases[leaseKey] = time.Now().Add(cooldown)
							continue
						}
					}
				}
			}
			if ag == nil {
				continue
			}
			// Try atomic lock acquisition
			if !e.tryAcquireLocksLocked(runID, jid, spec.Locks) {
				continue
			}

			// Guard against stale lease occupying the same slot
			leaseKey := runID + ":" + jid
			if cur, occupied := ag.activeSlots[slotIdx]; occupied && cur != "" {
				log.Printf("[scheduler] skipping occupied slot %d on %s (held by %s) for %s", slotIdx, ag.record.Name, cur, leaseKey)
				continue
			}

			// Lease job to agent!
			now := time.Now().UTC()
			jr.Status = "leased"
			jr.AgentID = ag.record.ID
			jr.AgentName = ag.record.Name
			jr.SlotIndex = slotIdx
			jr.StartedAt = &now
			jr.ErrorMsg = ""
			_ = e.store.UpdateJobRun(jr)

			ag.activeSlots[slotIdx] = leaseKey
			ag.record.BusySlots = len(ag.activeSlots)
			ag.record.LastSeenAt = now
			_ = e.store.UpsertAgent(&ag.record)
			e.leasedAt[leaseKey] = now
			delete(e.leaseAcked, leaseKey)
			delete(e.brokerLeases, leaseKey)
			log.Printf("[scheduler] leased %s/%s to %s (slot %d)", runID, jid, ag.record.Name, slotIdx)

			// Build full variables map for this job (run vars + stage vars + job vars + upstream job outputs)
			jobVars := e.buildJobVariablesLocked(ar, spec)

			// Combine pipeline-level tools and job-level tools for PATH prepending
			combinedTools := append([]string(nil), ar.pipeline.ToolPaths...)
			combinedTools = append(combinedTools, spec.ToolPaths...)

			assignment := protocol.JobAssignment{
				RunID:            runID,
				BuildID:          ar.record.BuildID,
				BuildNumber:      ar.record.BuildNumber,
				JobID:            jid,
				StageID:          spec.StageID,
				SlotIndex:        slotIdx,
				Attempt:          jr.Attempt,
				WorkspaceDir:     ar.record.WorkspaceDir,
				WorkingDirectory: spec.WorkingDirectory,
				ArtifactsDir:     ar.record.ArtifactsDir,
				ServerURL:        e.serverURL,
				OrchestratorHost: mustHostname(),
				Sources:          spec.Sources,
				SyncPaths:        spec.SyncPaths,
				Variables:        jobVars,
				ToolPaths:        combinedTools,
				TimeoutMinutes:    spec.TimeoutMinutes,
				StartStepIndex:    ar.startSteps[jid],
				BuildMode:         ar.buildMode,
				CleanPackageCache: ar.cleanPackageCache,
				Steps:             spec.Steps,
			}

			env, err := protocol.MakeEnvelope(protocol.MsgAssignJob, assignment)
			if err != nil || ag.sender.Send(env) != nil {
				// Revert lease if sending failed
				delete(ag.activeSlots, slotIdx)
				delete(e.leasedAt, leaseKey)
				delete(e.leaseAcked, leaseKey)
				ag.record.BusySlots = len(ag.activeSlots)
				e.releaseLocksLocked(runID, jid)
				jr.Status = "queued"
				jr.AgentID = ""
				jr.AgentName = ""
				jr.StartedAt = nil
				_ = e.store.UpdateJobRun(jr)
				continue
			}

			jrCopy := *jr
			agCopy := ag.record
			locksSnap := e.lockSnapshotsLocked()
			go func() {
				e.broadcast(protocol.UIEvent{Type: "job_updated", RunID: runID, JobID: jid, Data: jrCopy})
				e.broadcast(protocol.UIEvent{Type: "agent_updated", Data: agCopy})
				e.broadcast(protocol.UIEvent{Type: "locks_updated", Data: locksSnap})
			}()
		}
	}
}

func (e *Engine) buildJobVariablesLocked(ar *activeRun, spec *pipeline.Job) map[string]string {
	vars := make(map[string]string, len(ar.record.Variables)+16)
	for k, v := range ar.record.Variables {
		vars[k] = v
	}
	// Stage variables
	for _, st := range ar.pipeline.Stages {
		if st.ID == spec.StageID {
			for k, v := range st.Variables {
				vars[k] = v
			}
			break
		}
	}
	// Job variables
	for k, v := range spec.Variables {
		vars[k] = v
	}
	vars["DeskCI.JobId"] = spec.ID
	vars["DeskCI.StageId"] = spec.StageID
	if orchURL := routableOrchestratorURL(e.serverURL); orchURL != "" {
		nugetURL := orchURL + "/api/runs/" + ar.record.ID + "/nuget/v3/index.json"
		vars["DESKCI_NUGET_FEED_URL"] = nugetURL
		vars["DeskCI.NuGetFeedUrl"] = nugetURL

		// Build ordered NuGet feed list for per-job NuGet.config generation:
		// 1. deskci-run (dogfooded packages produced in this run)
		// 2. static feeds declared in deskci.yml or deskci.config.yml
		// 3. public nuget.org
		type nugetFeedRef struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		}
		feedList := []nugetFeedRef{
			{Name: "deskci-run", URL: nugetURL},
		}
		seenFeed := map[string]bool{"deskci-run": true}
		for _, nf := range ar.pipeline.NuGetFeeds {
			if nf.Name == "" || nf.Path == "" {
				continue
			}
			dir := nf.Path
			if !filepath.IsAbs(dir) && ar.record.WorkspaceDir != "" {
				dir = filepath.Join(ar.record.WorkspaceDir, dir)
			}
			if abs, err := filepath.Abs(dir); err == nil {
				dir = abs
			}
			key := strings.ToLower(nf.Name)
			e.staticNugetFeeds[key] = pipeline.NuGetFeedSpec{Name: nf.Name, Path: dir}
			if !seenFeed[key] {
				seenFeed[key] = true
				feedList = append(feedList, nugetFeedRef{
					Name: "deskci-" + nf.Name,
					URL:  orchURL + "/api/nuget/feeds/" + nf.Name + "/v3/index.json",
				})
			}
		}
		for key, nf := range e.staticNugetFeeds {
			if !seenFeed[key] {
				seenFeed[key] = true
				feedList = append(feedList, nugetFeedRef{
					Name: "deskci-" + nf.Name,
					URL:  orchURL + "/api/nuget/feeds/" + nf.Name + "/v3/index.json",
				})
			}
		}
		feedList = append(feedList, nugetFeedRef{Name: "nuget.org", URL: "https://api.nuget.org/v3/index.json"})
		if fb, err := json.Marshal(feedList); err == nil {
			vars["DESKCI_NUGET_FEEDS"] = string(fb)
		}
		if _, hasOverride := vars["DESKCI_NUGET_ALLOW_INSECURE"]; !hasOverride {
			allowInsec, _ := e.store.GetSetting("nuget_allow_insecure")
			if strings.TrimSpace(allowInsec) == "" {
				allowInsec = os.Getenv("DESKCI_NUGET_ALLOW_INSECURE")
			}
			if strings.TrimSpace(allowInsec) == "" {
				allowInsec = "true"
			}
			vars["DESKCI_NUGET_ALLOW_INSECURE"] = strings.TrimSpace(allowInsec)
		}

		npmProxyURL := orchURL + "/api/runs/" + ar.record.ID + "/npm/"
		vars["DESKCI_NPM_PROXY_URL"] = npmProxyURL
		vars["DeskCI.NpmProxyUrl"] = npmProxyURL
		regURL, _ := e.store.GetSetting("npm_registry_url")
		if strings.TrimSpace(regURL) == "" {
			regURL = os.Getenv("DESKCI_AZURE_NPM_REGISTRY")
		}
		if strings.TrimSpace(regURL) != "" {
			vars["DESKCI_AZURE_NPM_REGISTRY"] = regURL
		}
	}
	if e.hasRemoteAgentLocked() {
		vars["DESKCI_HAS_REMOTE_AGENTS"] = "true"
	}
	// Inject configured external CLI paths (empty = auto-detect on agent PATH)
	for settingKey, envVar := range map[string]string{
		"devenv_exe":  "DESKCI_DEVENV_EXE",
		"msbuild_exe": "DESKCI_MSBUILD_EXE",
		"docker_exe":  "DESKCI_DOCKER_EXE",
		"helm_exe":    "DESKCI_HELM_EXE",
		"kubectl_exe": "DESKCI_KUBECTL_EXE",
	} {
		if v, _ := e.store.GetSetting(settingKey); strings.TrimSpace(v) != "" {
			vars[envVar] = strings.TrimSpace(v)
		} else if env := strings.TrimSpace(os.Getenv(envVar)); env != "" {
			vars[envVar] = env
		}
	}
	// Upstream job output variables (accessible as $(UpstreamJob.VarName))
	for _, depID := range spec.DependsOn {
		if dep, ok := ar.jobs[depID]; ok {
			for k, v := range dep.Outputs {
				vars[depID+"."+k] = v
				vars["dependencies."+depID+".outputs."+k] = v
			}
		}
	}
	return vars
}

// hasRemoteAgentLocked reports whether any connected online agent runs on a
// different host than the orchestrator (so artifacts must be uploaded over HTTP).
func (e *Engine) hasRemoteAgentLocked() bool {
	localHost, _ := os.Hostname()
	for _, ag := range e.agents {
		if ag.record.Status != "online" || ag.record.Hostname == "" {
			continue
		}
		if localHost == "" || !strings.EqualFold(ag.record.Hostname, localHost) {
			return true
		}
	}
	return false
}

func mustHostname() string {
	h, _ := os.Hostname()
	return h
}

func (e *Engine) findAvailableAgentLocked(demands []string, sourcesMode string) (*connectedAgent, int) {
	// Default sources mode is "local": only schedule on agents sharing the orchestrator's host
	// (multiple agents on the same machine all match!). "pre-synced" and "sync" allow remote agents.
	mode := strings.ToLower(strings.TrimSpace(sourcesMode))
	localOnly := mode == "" || mode == "local"
	localHost := mustHostname()

	// Pick the least-loaded matching agent for balanced distribution
	var best *connectedAgent
	bestSlot := -1
	bestLoad := 1 << 30

	agentIDs := make([]string, 0, len(e.agents))
	for id := range e.agents {
		agentIDs = append(agentIDs, id)
	}
	sort.Strings(agentIDs)

	n := len(agentIDs)
	if n == 0 {
		return nil, -1
	}
	startIdx := e.rrIndex % n
	bestIdx := -1

	for offset := 0; offset < n; offset++ {
		idx := (startIdx + offset) % n
		id := agentIDs[idx]
		ag := e.agents[id]
		if ag.record.Status != "online" || ag.record.Drained {
			continue
		}
		if localOnly && localHost != "" && ag.record.Hostname != "" && !strings.EqualFold(ag.record.Hostname, localHost) {
			continue
		}
		if len(ag.activeSlots) >= ag.record.Slots {
			continue
		}
		if !matchesDemands(ag.record, demands) {
			continue
		}
		if len(ag.activeSlots) < bestLoad {
			for s := 0; s < ag.record.Slots; s++ {
				if _, busy := ag.activeSlots[s]; !busy {
					best = ag
					bestSlot = s
					bestLoad = len(ag.activeSlots)
					bestIdx = idx
					break
				}
			}
		}
	}
	if bestIdx >= 0 {
		e.rrIndex = (bestIdx + 1) % n
	}
	return best, bestSlot
}

func matchesDemands(ag store.AgentRecord, demands []string) bool {
	if len(demands) == 0 {
		return true
	}
	tagSet := make(map[string]bool, len(ag.Tags))
	for _, t := range ag.Tags {
		tagSet[strings.ToLower(strings.TrimSpace(t))] = true
	}
	capMap := make(map[string]string, len(ag.Capabilities)+4)
	for k, v := range ag.Capabilities {
		capMap[strings.ToLower(k)] = strings.ToLower(v)
	}
	capMap["os"] = strings.ToLower(ag.OS)
	capMap["arch"] = strings.ToLower(ag.Arch)
	capMap["hostname"] = strings.ToLower(ag.Hostname)

	for _, raw := range demands {
		d := strings.TrimSpace(raw)
		if d == "" {
			continue
		}
		if strings.Contains(d, "=") {
			parts := strings.SplitN(d, "=", 2)
			k := strings.ToLower(strings.TrimSpace(parts[0]))
			v := strings.ToLower(strings.TrimSpace(parts[1]))
			if k == "tag" {
				if !tagSet[v] {
					return false
				}
				continue
			}
			if capMap[k] != v {
				return false
			}
		} else {
			ld := strings.ToLower(d)
			if !tagSet[ld] && capMap[ld] == "" {
				return false
			}
		}
	}
	return true
}

func (e *Engine) tryAcquireLocksLocked(runID, jobID string, locks []string) bool {
	if len(locks) == 0 {
		return true
	}
	holderKey := runID + ":" + jobID
	// First check all locks have capacity
	for _, lk := range locks {
		capVal := e.lockCaps[lk]
		if capVal <= 0 {
			capVal = 1
			e.lockCaps[lk] = 1
		}
		holders := e.lockHolders[lk]
		if len(holders) >= capVal && !holders[holderKey] {
			return false
		}
	}
	// Acquire all atomically
	for _, lk := range locks {
		if e.lockHolders[lk] == nil {
			e.lockHolders[lk] = make(map[string]bool)
		}
		e.lockHolders[lk][holderKey] = true
	}
	return true
}

func (e *Engine) releaseLocksLocked(runID, jobID string) {
	holderKey := runID + ":" + jobID
	for lk, holders := range e.lockHolders {
		delete(holders, holderKey)
		if len(holders) == 0 {
			delete(e.lockHolders, lk)
		}
	}
}

func (e *Engine) LockSnapshots() []LockSnapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lockSnapshotsLocked()
}

func (e *Engine) lockSnapshotsLocked() []LockSnapshot {
	names := make([]string, 0, len(e.lockCaps))
	for name := range e.lockCaps {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]LockSnapshot, 0, len(names))
	for _, name := range names {
		holders := make([]string, 0, len(e.lockHolders[name]))
		for h := range e.lockHolders[name] {
			holders = append(holders, h)
		}
		sort.Strings(holders)
		out = append(out, LockSnapshot{
			Name:     name,
			Capacity: e.lockCaps[name],
			InUse:    len(holders),
			Holders:  holders,
		})
	}
	return out
}

func (e *Engine) ensureActiveRunLocked(runID string) (*activeRun, error) {
	if ar, ok := e.runs[runID]; ok {
		return ar, nil
	}
	// Rehydrate completed run from SQLite so "Retry Failed" works even after server restart!
	rec, err := e.store.GetRun(runID)
	if err != nil {
		return nil, fmt.Errorf("load run %s: %w", runID, err)
	}
	var p pipeline.Pipeline
	if err := json.Unmarshal([]byte(rec.DagJSON), &p); err != nil {
		return nil, fmt.Errorf("decode run DAG: %w", err)
	}
	jrs, err := e.store.GetJobRuns(runID)
	if err != nil {
		return nil, err
	}
	jobMap := make(map[string]*store.JobRunRecord, len(jrs))
	included := make(map[string]bool, len(jrs))
	for i := range jrs {
		jr := jrs[i]
		jobMap[jr.JobID] = &jr
		// If targets/from were empty, all jobs were included
		if len(rec.Targets) == 0 && len(rec.From) == 0 {
			included[jr.JobID] = true
		} else if jr.Status != "skipped" {
			included[jr.JobID] = true
		}
	}
	if len(rec.Targets) > 0 {
		if anc, err := p.Ancestors(rec.Targets); err == nil {
			included = anc
		}
	}
	if len(rec.From) > 0 {
		if desc, err := p.Descendants(rec.From); err == nil {
			if len(rec.Targets) > 0 {
				for id := range included {
					if !desc[id] {
						delete(included, id)
					}
				}
			} else {
				included = desc
			}
		}
	}

	ar := &activeRun{
		record:   rec,
		pipeline: &p,
		jobs:     jobMap,
		included: included,
	}
	for lk, capVal := range p.Locks {
		if existing, ok := e.lockCaps[lk]; !ok || capVal > existing {
			e.lockCaps[lk] = capVal
		}
	}
	e.runs[runID] = ar
	return ar, nil
}

func computeCounts(jobs map[string]*store.JobRunRecord) store.JobCounts {
	var c store.JobCounts
	for _, j := range jobs {
		c.Total++
		switch j.Status {
		case "pending":
			c.Pending++
		case "queued":
			c.Queued++
		case "leased", "running":
			c.Running++
		case "succeeded", "cached":
			c.Succeeded++
		case "failed":
			c.Failed++
		case "skipped":
			c.Skipped++
		case "cancelled":
			c.Cancelled++
		}
	}
	return c
}
