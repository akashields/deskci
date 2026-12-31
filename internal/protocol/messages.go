package protocol

import (
	"encoding/json"
	"time"

	"github.com/akashields/deskci/internal/pipeline"
	"github.com/akashields/deskci/internal/store"
)

// Envelope wraps every WebSocket message between an agent and the orchestrator.
type Envelope struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

const (
	// Agent -> Server
	MsgRegister    = "register"
	MsgHeartbeat   = "heartbeat"
	MsgLeaseAck    = "lease_ack"
	MsgStepUpdate  = "step_update"
	MsgLogBatch    = "log_batch"
	MsgIssue       = "issue"
	MsgSetVar      = "set_var"
	MsgJobComplete = "job_complete"

	// Server -> Agent
	MsgRegistered = "registered"
	MsgAssignJob  = "assign_job"
	MsgCancelJob  = "cancel_job"
	MsgDrain      = "drain"
)

type RegisterPayload struct {
	AgentID      string            `json:"agentId"`
	Name         string            `json:"name"`
	Hostname     string            `json:"hostname"`
	OS           string            `json:"os"`
	Arch         string            `json:"arch"`
	CPUCount     int               `json:"cpuCount"`
	Slots        int               `json:"slots"`
	Tags         []string          `json:"tags"`
	Capabilities map[string]string `json:"capabilities"`
	Ephemeral    bool              `json:"ephemeral,omitempty"`
}

type RegisteredPayload struct {
	ServerID string `json:"serverId"`
	Accepted bool   `json:"accepted"`
	Message  string `json:"message,omitempty"`
}

type HeartbeatPayload struct {
	AgentID   string `json:"agentId"`
	BusySlots int    `json:"busySlots"`
}

// LeaseAckPayload confirms whether an agent accepted a MsgAssignJob lease before step 0 begins.
type LeaseAckPayload struct {
	AgentID   string `json:"agentId"`
	RunID     string `json:"runId"`
	JobID     string `json:"jobId"`
	SlotIndex int    `json:"slotIndex"`
	Accepted  bool   `json:"accepted"`
	ErrorMsg  string `json:"errorMsg,omitempty"`
}

type JobAssignment struct {
	RunID            string              `json:"runId"`
	BuildID          int64               `json:"buildId"`
	BuildNumber      string              `json:"buildNumber"`
	JobID            string              `json:"jobId"`
	StageID          string              `json:"stageId"`
	SlotIndex        int                 `json:"slotIndex"`
	Attempt          int                 `json:"attempt"`
	WorkspaceDir     string              `json:"workspaceDir"`
	WorkingDirectory string              `json:"workingDirectory,omitempty"`
	ArtifactsDir     string              `json:"artifactsDir"`
	ServerURL        string              `json:"serverUrl"`
	OrchestratorHost string              `json:"orchestratorHost,omitempty"`
	Sources          string              `json:"sources,omitempty"`
	SyncPaths        []string            `json:"syncPaths,omitempty"`
	Variables        map[string]string   `json:"variables"`
	ToolPaths        []string            `json:"toolPaths,omitempty"`
	TimeoutMinutes    int                 `json:"timeoutMinutes"`
	StartStepIndex    int                 `json:"startStepIndex,omitempty"`
	BuildMode         string              `json:"buildMode,omitempty"` // incremental (default) | clean | resume
	CleanPackageCache bool                `json:"cleanPackageCache,omitempty"`
	Steps             []pipeline.StepSpec `json:"steps"`
}

type CancelJobPayload struct {
	RunID string `json:"runId"`
	JobID string `json:"jobId"`
}

type DrainPayload struct {
	Drained bool `json:"drained"`
}

type StepUpdatePayload struct {
	RunID     string    `json:"runId"`
	JobID     string    `json:"jobId"`
	StepIndex int       `json:"stepIndex"`
	Status    string    `json:"status"` // running | succeeded | failed | skipped | cancelled
	ExitCode  int       `json:"exitCode"`
	Timestamp time.Time `json:"timestamp"`
}

type LogBatchPayload struct {
	RunID   string           `json:"runId"`
	JobID   string           `json:"jobId"`
	Entries []store.LogEntry `json:"entries"`
}

type IssuePayload struct {
	RunID string      `json:"runId"`
	JobID string      `json:"jobId"`
	Issue store.Issue `json:"issue"`
}

type SetVarPayload struct {
	RunID    string `json:"runId"`
	JobID    string `json:"jobId"`
	Name     string `json:"name"`
	Value    string `json:"value"`
	IsOutput bool   `json:"isOutput"`
}

type JobCompletePayload struct {
	RunID    string            `json:"runId"`
	JobID    string            `json:"jobId"`
	Status   string            `json:"status"` // succeeded | failed | cancelled
	ExitCode int               `json:"exitCode"`
	ErrorMsg string            `json:"errorMsg,omitempty"`
	Outputs  map[string]string `json:"outputs,omitempty"`
}

// UIEvent is streamed over Server-Sent Events (/api/events) to the Web UI and CLI.
type UIEvent struct {
	Type      string    `json:"type"`
	RunID     string    `json:"runId,omitempty"`
	JobID     string    `json:"jobId,omitempty"`
	Timestamp time.Time `json:"ts"`
	Data      any       `json:"data"`
}

func MakeEnvelope(msgType string, payload any) (Envelope, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return Envelope{}, err
	}
	return Envelope{Type: msgType, Payload: b}, nil
}
