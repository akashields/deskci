package store

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	db      *sql.DB
	dataDir string
	logMu   sync.Mutex
}

type RunRecord struct {
	ID            string            `json:"id"`
	PipelineID    string            `json:"pipelineId,omitempty"`
	BuildID       int64             `json:"buildId"`
	BuildNumber   string            `json:"buildNumber"`
	PipelineName  string            `json:"pipelineName"`
	PipelineFile  string            `json:"pipelineFile"`
	WorkspaceDir  string            `json:"workspaceDir"`
	ArtifactsDir  string            `json:"artifactsDir"`
	Status        string            `json:"status"`
	FailFast      bool              `json:"failFast"`
	Params        map[string]any    `json:"params"`
	Variables     map[string]string `json:"variables"`
	Targets       []string          `json:"targets,omitempty"`
	From          []string          `json:"from,omitempty"`
	DagJSON       string            `json:"-"`
	CreatedAt     time.Time         `json:"createdAt"`
	StartedAt     *time.Time        `json:"startedAt,omitempty"`
	FinishedAt    *time.Time        `json:"finishedAt,omitempty"`
	JobCounts     JobCounts         `json:"jobCounts"`
}

type PipelineRecord struct {
	ID           string            `json:"id"`
	Slug         string            `json:"slug"`
	Name         string            `json:"name"`
	Description  string            `json:"description,omitempty"`
	PipelinesDir string            `json:"pipelinesDir"`
	PipelineFile string            `json:"pipelineFile"` // Full path or relative to PipelinesDir
	WorkspaceDir string            `json:"workspaceDir"`
	Variables    map[string]string `json:"variables"`
	CreatedAt    time.Time         `json:"createdAt"`
	UpdatedAt    time.Time         `json:"updatedAt"`
	LastRun      *RunRecord        `json:"lastRun,omitempty"`
}

type JobCounts struct {
	Total     int `json:"total"`
	Pending   int `json:"pending"`
	Queued    int `json:"queued"`
	Running   int `json:"running"`
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
	Skipped   int `json:"skipped"`
	Cancelled int `json:"cancelled"`
}

type Issue struct {
	Type    string `json:"type"` // warning | error
	Message string `json:"message"`
	Step    string `json:"step,omitempty"`
	Source  string `json:"source,omitempty"`
}

type JobRunRecord struct {
	RunID       string            `json:"runId"`
	JobID       string            `json:"jobId"`
	StageID     string            `json:"stageId"`
	DisplayName string            `json:"displayName"`
	Status      string            `json:"status"`
	AgentID     string            `json:"agentId,omitempty"`
	AgentName   string            `json:"agentName,omitempty"`
	SlotIndex   int               `json:"slotIndex"`
	Attempt     int               `json:"attempt"`
	DependsOn   []string          `json:"dependsOn"`
	Locks       []string          `json:"locks,omitempty"`
	Demands     []string          `json:"demands,omitempty"`
	Outputs     map[string]string `json:"outputs,omitempty"`
	Issues      []Issue           `json:"issues,omitempty"`
	ExitCode    int               `json:"exitCode"`
	ErrorMsg    string            `json:"errorMsg,omitempty"`
	QueuedAt    *time.Time        `json:"queuedAt,omitempty"`
	StartedAt   *time.Time        `json:"startedAt,omitempty"`
	FinishedAt  *time.Time        `json:"finishedAt,omitempty"`
	Steps       []StepRunRecord   `json:"steps,omitempty"`
}

type StepRunRecord struct {
	RunID      string     `json:"runId"`
	JobID      string     `json:"jobId"`
	StepIndex  int        `json:"stepIndex"`
	Name       string     `json:"name"`
	Kind       string     `json:"kind"`
	Status     string     `json:"status"`
	ExitCode   int        `json:"exitCode"`
	LogFile    string     `json:"-"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

type AgentRecord struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Hostname     string            `json:"hostname"`
	OS           string            `json:"os"`
	Arch         string            `json:"arch"`
	CPUCount     int               `json:"cpuCount"`
	Slots        int               `json:"slots"`
	BusySlots    int               `json:"busySlots"`
	Tags         []string          `json:"tags"`
	Capabilities map[string]string `json:"capabilities"`
	Status       string            `json:"status"` // online | offline
	Drained      bool              `json:"drained"`
	ConnectedAt  time.Time         `json:"connectedAt"`
	LastSeenAt   time.Time         `json:"lastSeenAt"`
}

type LogEntry struct {
	Seq       int64     `json:"seq"`
	Timestamp time.Time `json:"ts"`
	StepIndex int       `json:"stepIndex"`
	Stream    string    `json:"stream"` // stdout | stderr | system
	Text      string    `json:"text"`
}

func Open(dataDir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dataDir, "logs"), 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	dbPath := filepath.Join(dataDir, "deskci.db")
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)", filepath.ToSlash(dbPath))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Single connection writer avoids SQLITE_BUSY under heavy concurrent updates
	db.SetMaxOpenConns(1)

	s := &Store{db: db, dataDir: dataDir}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) DataDir() string {
	return s.dataDir
}

func (s *Store) migrate() error {
	schema := `
	CREATE TABLE IF NOT EXISTS revisions (
		rev_key TEXT PRIMARY KEY,
		last_rev INTEGER NOT NULL
	);

	CREATE TABLE IF NOT EXISTS settings (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);

	CREATE TABLE IF NOT EXISTS job_cache (
		cache_key TEXT PRIMARY KEY,
		job_id TEXT NOT NULL,
		run_id TEXT NOT NULL,
		outputs_json TEXT NOT NULL DEFAULT '{}',
		created_at DATETIME NOT NULL
	);

	CREATE TABLE IF NOT EXISTS pipelines (
		id TEXT PRIMARY KEY,
		slug TEXT NOT NULL UNIQUE,
		name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		pipelines_dir TEXT NOT NULL,
		pipeline_file TEXT NOT NULL,
		workspace_dir TEXT NOT NULL,
		variables_json TEXT NOT NULL DEFAULT '{}',
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);

	CREATE TABLE IF NOT EXISTS runs (
		id TEXT PRIMARY KEY,
		pipeline_id TEXT NOT NULL DEFAULT '',
		build_id INTEGER NOT NULL,
		build_number TEXT NOT NULL,
		pipeline_name TEXT NOT NULL,
		pipeline_file TEXT NOT NULL,
		workspace_dir TEXT NOT NULL,
		artifacts_dir TEXT NOT NULL,
		status TEXT NOT NULL,
		fail_fast INTEGER NOT NULL DEFAULT 0,
		params_json TEXT NOT NULL DEFAULT '{}',
		variables_json TEXT NOT NULL DEFAULT '{}',
		targets_json TEXT NOT NULL DEFAULT '[]',
		from_json TEXT NOT NULL DEFAULT '[]',
		dag_json TEXT NOT NULL DEFAULT '{}',
		created_at DATETIME NOT NULL,
		started_at DATETIME,
		finished_at DATETIME
	);

	CREATE TABLE IF NOT EXISTS job_runs (
		run_id TEXT NOT NULL,
		job_id TEXT NOT NULL,
		stage_id TEXT NOT NULL,
		display_name TEXT NOT NULL,
		status TEXT NOT NULL,
		agent_id TEXT NOT NULL DEFAULT '',
		agent_name TEXT NOT NULL DEFAULT '',
		slot_index INTEGER NOT NULL DEFAULT 0,
		attempt INTEGER NOT NULL DEFAULT 1,
		depends_on_json TEXT NOT NULL DEFAULT '[]',
		locks_json TEXT NOT NULL DEFAULT '[]',
		demands_json TEXT NOT NULL DEFAULT '[]',
		outputs_json TEXT NOT NULL DEFAULT '{}',
		issues_json TEXT NOT NULL DEFAULT '[]',
		exit_code INTEGER NOT NULL DEFAULT 0,
		error_msg TEXT NOT NULL DEFAULT '',
		queued_at DATETIME,
		started_at DATETIME,
		finished_at DATETIME,
		PRIMARY KEY (run_id, job_id),
		FOREIGN KEY (run_id) REFERENCES runs(id) ON DELETE CASCADE
	);

	CREATE TABLE IF NOT EXISTS step_runs (
		run_id TEXT NOT NULL,
		job_id TEXT NOT NULL,
		step_index INTEGER NOT NULL,
		name TEXT NOT NULL,
		kind TEXT NOT NULL,
		status TEXT NOT NULL,
		exit_code INTEGER NOT NULL DEFAULT 0,
		log_file TEXT NOT NULL DEFAULT '',
		started_at DATETIME,
		finished_at DATETIME,
		PRIMARY KEY (run_id, job_id, step_index),
		FOREIGN KEY (run_id) REFERENCES runs(id) ON DELETE CASCADE
	);

	CREATE TABLE IF NOT EXISTS agents (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		hostname TEXT NOT NULL,
		os TEXT NOT NULL,
		arch TEXT NOT NULL,
		cpu_count INTEGER NOT NULL,
		slots INTEGER NOT NULL,
		busy_slots INTEGER NOT NULL DEFAULT 0,
		tags_json TEXT NOT NULL DEFAULT '[]',
		capabilities_json TEXT NOT NULL DEFAULT '{}',
		status TEXT NOT NULL,
		drained INTEGER NOT NULL DEFAULT 0,
		connected_at DATETIME NOT NULL,
		last_seen_at DATETIME NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_runs_created ON runs(created_at DESC);
	CREATE INDEX IF NOT EXISTS idx_job_runs_run ON job_runs(run_id);
	`
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	// Backwards-compatible migration for existing deskci.db files created before pipeline_id
	_, _ = s.db.Exec(`ALTER TABLE runs ADD COLUMN pipeline_id TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_runs_pipeline ON runs(pipeline_id, created_at DESC)`)
	return nil
}

// NextRevision atomically increments and returns the revision counter for a key.
func (s *Store) NextRevision(key string) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var rev int
	err = tx.QueryRow(`SELECT last_rev FROM revisions WHERE rev_key = ?`, key).Scan(&rev)
	if err == sql.ErrNoRows {
		rev = 1
		if _, err := tx.Exec(`INSERT INTO revisions (rev_key, last_rev) VALUES (?, ?)`, key, rev); err != nil {
			return 0, err
		}
	} else if err != nil {
		return 0, err
	} else {
		rev++
		if _, err := tx.Exec(`UPDATE revisions SET last_rev = ? WHERE rev_key = ?`, rev, key); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return rev, nil
}

// NextBuildID returns a monotonically increasing integer build ID across all runs.
func (s *Store) NextBuildID() (int64, error) {
	rev, err := s.NextRevision("__global_build_id__")
	return int64(rev), err
}

func (s *Store) GetSetting(key string) (string, error) {
	var val string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&val)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return val, err
}

func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`
		INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func (s *Store) DeleteSetting(key string) error {
	_, err := s.db.Exec(`DELETE FROM settings WHERE key = ?`, key)
	return err
}

func (s *Store) GetJobCache(cacheKey string) (outputs map[string]string, runID string, ok bool) {
	if cacheKey == "" {
		return nil, "", false
	}
	var outputsJ string
	err := s.db.QueryRow(`SELECT outputs_json, run_id FROM job_cache WHERE cache_key = ?`, cacheKey).Scan(&outputsJ, &runID)
	if err != nil {
		return nil, "", false
	}
	outputs = map[string]string{}
	_ = json.Unmarshal([]byte(outputsJ), &outputs)
	return outputs, runID, true
}

// ClearJobCache removes all saved content-hash input cache entries (explicit opt-in on clean builds).
func (s *Store) ClearJobCache() error {
	_, err := s.db.Exec(`DELETE FROM job_cache`)
	return err
}

func (s *Store) SetJobCache(cacheKey, jobID, runID string, outputs map[string]string) error {
	if cacheKey == "" {
		return nil
	}
	if outputs == nil {
		outputs = map[string]string{}
	}
	b, _ := json.Marshal(outputs)
	_, err := s.db.Exec(`
		INSERT INTO job_cache (cache_key, job_id, run_id, outputs_json, created_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(cache_key) DO UPDATE SET
			job_id = excluded.job_id,
			run_id = excluded.run_id,
			outputs_json = excluded.outputs_json,
			created_at = excluded.created_at`,
		cacheKey, jobID, runID, string(b), time.Now().UTC())
	return err
}

func (s *Store) CreatePipelineRecord(p *PipelineRecord) error {
	if p.Variables == nil {
		p.Variables = map[string]string{}
	}
	varsB, _ := json.Marshal(p.Variables)
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	_, err := s.db.Exec(`
		INSERT INTO pipelines (id, slug, name, description, pipelines_dir, pipeline_file, workspace_dir, variables_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.Slug, p.Name, p.Description, p.PipelinesDir, p.PipelineFile, p.WorkspaceDir, string(varsB), p.CreatedAt, p.UpdatedAt)
	return err
}

func (s *Store) UpdatePipelineRecord(p *PipelineRecord) error {
	if p.Variables == nil {
		p.Variables = map[string]string{}
	}
	varsB, _ := json.Marshal(p.Variables)
	p.UpdatedAt = time.Now().UTC()
	_, err := s.db.Exec(`
		UPDATE pipelines SET
			slug = ?, name = ?, description = ?, pipelines_dir = ?, pipeline_file = ?,
			workspace_dir = ?, variables_json = ?, updated_at = ?
		WHERE id = ?`,
		p.Slug, p.Name, p.Description, p.PipelinesDir, p.PipelineFile, p.WorkspaceDir, string(varsB), p.UpdatedAt, p.ID)
	return err
}

func (s *Store) DeletePipelineRecord(id string) error {
	_, err := s.db.Exec(`DELETE FROM pipelines WHERE id = ?`, id)
	return err
}

func (s *Store) GetPipelineRecord(idOrSlug string) (*PipelineRecord, error) {
	var p PipelineRecord
	var varsJ string
	err := s.db.QueryRow(`
		SELECT id, slug, name, description, pipelines_dir, pipeline_file, workspace_dir, variables_json, created_at, updated_at
		FROM pipelines WHERE id = ? OR slug = ? LIMIT 1`, idOrSlug, idOrSlug).Scan(
		&p.ID, &p.Slug, &p.Name, &p.Description, &p.PipelinesDir, &p.PipelineFile, &p.WorkspaceDir, &varsJ, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return nil, err
	}
	p.Variables = map[string]string{}
	_ = json.Unmarshal([]byte(varsJ), &p.Variables)
	if recent, err := s.ListRunsByPipeline(p.ID, 1); err == nil && len(recent) > 0 {
		p.LastRun = &recent[0]
	}
	return &p, nil
}

func (s *Store) ListPipelineRecords() ([]PipelineRecord, error) {
	rows, err := s.db.Query(`
		SELECT id, slug, name, description, pipelines_dir, pipeline_file, workspace_dir, variables_json, created_at, updated_at
		FROM pipelines ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []PipelineRecord
	for rows.Next() {
		var p PipelineRecord
		var varsJ string
		if err := rows.Scan(&p.ID, &p.Slug, &p.Name, &p.Description, &p.PipelinesDir, &p.PipelineFile, &p.WorkspaceDir, &varsJ, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.Variables = map[string]string{}
		_ = json.Unmarshal([]byte(varsJ), &p.Variables)
		list = append(list, p)
	}
	for i := range list {
		if recent, err := s.ListRunsByPipeline(list[i].ID, 1); err == nil && len(recent) > 0 {
			list[i].LastRun = &recent[0]
		}
	}
	if list == nil {
		list = []PipelineRecord{}
	}
	return list, nil
}

func (s *Store) CreateRun(r *RunRecord, jobs []JobRunRecord) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	paramsB, _ := json.Marshal(r.Params)
	varsB, _ := json.Marshal(r.Variables)
	targetsB, _ := json.Marshal(r.Targets)
	fromB, _ := json.Marshal(r.From)

	_, err = tx.Exec(`
		INSERT INTO runs (id, pipeline_id, build_id, build_number, pipeline_name, pipeline_file, workspace_dir, artifacts_dir,
			status, fail_fast, params_json, variables_json, targets_json, from_json, dag_json, created_at, started_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.PipelineID, r.BuildID, r.BuildNumber, r.PipelineName, r.PipelineFile, r.WorkspaceDir, r.ArtifactsDir,
		r.Status, boolToInt(r.FailFast), string(paramsB), string(varsB), string(targetsB), string(fromB),
		r.DagJSON, r.CreatedAt.UTC(), r.StartedAt, r.FinishedAt)
	if err != nil {
		return fmt.Errorf("insert run: %w", err)
	}

	for _, j := range jobs {
		depsB, _ := json.Marshal(j.DependsOn)
		locksB, _ := json.Marshal(j.Locks)
		demandsB, _ := json.Marshal(j.Demands)
		outputsB, _ := json.Marshal(j.Outputs)
		issuesB, _ := json.Marshal(j.Issues)
		_, err = tx.Exec(`
			INSERT INTO job_runs (run_id, job_id, stage_id, display_name, status, agent_id, agent_name, slot_index,
				attempt, depends_on_json, locks_json, demands_json, outputs_json, issues_json, exit_code, error_msg,
				queued_at, started_at, finished_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, j.JobID, j.StageID, j.DisplayName, j.Status, j.AgentID, j.AgentName, j.SlotIndex,
			j.Attempt, string(depsB), string(locksB), string(demandsB), string(outputsB), string(issuesB),
			j.ExitCode, j.ErrorMsg, j.QueuedAt, j.StartedAt, j.FinishedAt)
		if err != nil {
			return fmt.Errorf("insert job %s: %w", j.JobID, err)
		}

		for _, st := range j.Steps {
			logRel := filepath.Join("logs", r.ID, fmt.Sprintf("%s.jsonl", sanitizeFileName(j.JobID)))
			_, err = tx.Exec(`
				INSERT INTO step_runs (run_id, job_id, step_index, name, kind, status, exit_code, log_file, started_at, finished_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				r.ID, j.JobID, st.StepIndex, st.Name, st.Kind, st.Status, st.ExitCode, logRel, st.StartedAt, st.FinishedAt)
			if err != nil {
				return fmt.Errorf("insert step %s[%d]: %w", j.JobID, st.StepIndex, err)
			}
		}
	}

	return tx.Commit()
}

func (s *Store) UpdateRunStatus(runID, status string, startedAt, finishedAt *time.Time) error {
	_, err := s.db.Exec(`
		UPDATE runs SET
			status = ?,
			started_at = COALESCE(?, started_at),
			finished_at = COALESCE(?, finished_at)
		WHERE id = ?`,
		status, startedAt, finishedAt, runID)
	return err
}

func (s *Store) ClearRunFinished(runID string) error {
	_, err := s.db.Exec(`UPDATE runs SET finished_at = NULL WHERE id = ?`, runID)
	return err
}

func (s *Store) UpdateJobRun(j *JobRunRecord) error {
	outputsB, _ := json.Marshal(j.Outputs)
	issuesB, _ := json.Marshal(j.Issues)
	_, err := s.db.Exec(`
		UPDATE job_runs SET
			status = ?, agent_id = ?, agent_name = ?, slot_index = ?, attempt = ?,
			outputs_json = ?, issues_json = ?, exit_code = ?, error_msg = ?,
			queued_at = ?, started_at = ?, finished_at = ?
		WHERE run_id = ? AND job_id = ?`,
		j.Status, j.AgentID, j.AgentName, j.SlotIndex, j.Attempt,
		string(outputsB), string(issuesB), j.ExitCode, j.ErrorMsg,
		j.QueuedAt, j.StartedAt, j.FinishedAt, j.RunID, j.JobID)
	return err
}

func (s *Store) UpdateStepRun(st *StepRunRecord) error {
	_, err := s.db.Exec(`
		UPDATE step_runs SET
			status = ?, exit_code = ?, started_at = ?, finished_at = ?
		WHERE run_id = ? AND job_id = ? AND step_index = ?`,
		st.Status, st.ExitCode, st.StartedAt, st.FinishedAt, st.RunID, st.JobID, st.StepIndex)
	return err
}

func (s *Store) ListRuns(limit int) ([]RunRecord, error) {
	return s.ListRunsByPipeline("", limit)
}

func (s *Store) ListRunsByPipeline(pipelineID string, limit int) ([]RunRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	var (
		rows *sql.Rows
		err  error
	)
	if pipelineID != "" {
		rows, err = s.db.Query(`
			SELECT id, pipeline_id, build_id, build_number, pipeline_name, pipeline_file, workspace_dir, artifacts_dir,
				status, fail_fast, params_json, variables_json, targets_json, from_json, created_at, started_at, finished_at
			FROM runs WHERE pipeline_id = ? ORDER BY created_at DESC LIMIT ?`, pipelineID, limit)
	} else {
		rows, err = s.db.Query(`
			SELECT id, pipeline_id, build_id, build_number, pipeline_name, pipeline_file, workspace_dir, artifacts_dir,
				status, fail_fast, params_json, variables_json, targets_json, from_json, created_at, started_at, finished_at
			FROM runs ORDER BY created_at DESC LIMIT ?`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var runs []RunRecord
	for rows.Next() {
		var r RunRecord
		var failFast int
		var paramsJ, varsJ, targetsJ, fromJ string
		if err := rows.Scan(&r.ID, &r.PipelineID, &r.BuildID, &r.BuildNumber, &r.PipelineName, &r.PipelineFile,
			&r.WorkspaceDir, &r.ArtifactsDir, &r.Status, &failFast, &paramsJ, &varsJ, &targetsJ, &fromJ,
			&r.CreatedAt, &r.StartedAt, &r.FinishedAt); err != nil {
			return nil, err
		}
		r.FailFast = failFast != 0
		_ = json.Unmarshal([]byte(paramsJ), &r.Params)
		_ = json.Unmarshal([]byte(varsJ), &r.Variables)
		_ = json.Unmarshal([]byte(targetsJ), &r.Targets)
		_ = json.Unmarshal([]byte(fromJ), &r.From)
		runs = append(runs, r)
	}
	for i := range runs {
		counts, _ := s.getJobCounts(runs[i].ID)
		runs[i].JobCounts = counts
	}
	return runs, nil
}

func (s *Store) GetRun(runID string) (*RunRecord, error) {
	var r RunRecord
	var failFast int
	var paramsJ, varsJ, targetsJ, fromJ string
	err := s.db.QueryRow(`
		SELECT id, pipeline_id, build_id, build_number, pipeline_name, pipeline_file, workspace_dir, artifacts_dir,
			status, fail_fast, params_json, variables_json, targets_json, from_json, dag_json, created_at, started_at, finished_at
		FROM runs WHERE id = ?`, runID).Scan(
		&r.ID, &r.PipelineID, &r.BuildID, &r.BuildNumber, &r.PipelineName, &r.PipelineFile,
		&r.WorkspaceDir, &r.ArtifactsDir, &r.Status, &failFast, &paramsJ, &varsJ, &targetsJ, &fromJ,
		&r.DagJSON, &r.CreatedAt, &r.StartedAt, &r.FinishedAt)
	if err != nil {
		return nil, err
	}
	r.FailFast = failFast != 0
	_ = json.Unmarshal([]byte(paramsJ), &r.Params)
	_ = json.Unmarshal([]byte(varsJ), &r.Variables)
	_ = json.Unmarshal([]byte(targetsJ), &r.Targets)
	_ = json.Unmarshal([]byte(fromJ), &r.From)
	r.JobCounts, _ = s.getJobCounts(r.ID)
	return &r, nil
}

func (s *Store) getJobCounts(runID string) (JobCounts, error) {
	var c JobCounts
	rows, err := s.db.Query(`SELECT status, COUNT(*) FROM job_runs WHERE run_id = ? GROUP BY status`, runID)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var cnt int
		if err := rows.Scan(&st, &cnt); err != nil {
			return c, err
		}
		c.Total += cnt
		switch st {
		case "pending":
			c.Pending += cnt
		case "queued":
			c.Queued += cnt
		case "leased", "running":
			c.Running += cnt
		case "succeeded", "cached":
			c.Succeeded += cnt
		case "failed":
			c.Failed += cnt
		case "skipped":
			c.Skipped += cnt
		case "cancelled":
			c.Cancelled += cnt
		}
	}
	return c, nil
}

func (s *Store) GetJobRuns(runID string) ([]JobRunRecord, error) {
	rows, err := s.db.Query(`
		SELECT run_id, job_id, stage_id, display_name, status, agent_id, agent_name, slot_index, attempt,
			depends_on_json, locks_json, demands_json, outputs_json, issues_json, exit_code, error_msg,
			queued_at, started_at, finished_at
		FROM job_runs WHERE run_id = ?`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var jobs []JobRunRecord
	for rows.Next() {
		var j JobRunRecord
		var depsJ, locksJ, demandsJ, outputsJ, issuesJ string
		if err := rows.Scan(&j.RunID, &j.JobID, &j.StageID, &j.DisplayName, &j.Status,
			&j.AgentID, &j.AgentName, &j.SlotIndex, &j.Attempt,
			&depsJ, &locksJ, &demandsJ, &outputsJ, &issuesJ,
			&j.ExitCode, &j.ErrorMsg, &j.QueuedAt, &j.StartedAt, &j.FinishedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(depsJ), &j.DependsOn)
		_ = json.Unmarshal([]byte(locksJ), &j.Locks)
		_ = json.Unmarshal([]byte(demandsJ), &j.Demands)
		_ = json.Unmarshal([]byte(outputsJ), &j.Outputs)
		_ = json.Unmarshal([]byte(issuesJ), &j.Issues)
		jobs = append(jobs, j)
	}

	// Load steps for each job
	for i := range jobs {
		srows, err := s.db.Query(`
			SELECT run_id, job_id, step_index, name, kind, status, exit_code, log_file, started_at, finished_at
			FROM step_runs WHERE run_id = ? AND job_id = ? ORDER BY step_index ASC`, runID, jobs[i].JobID)
		if err != nil {
			return nil, err
		}
		for srows.Next() {
			var st StepRunRecord
			if err := srows.Scan(&st.RunID, &st.JobID, &st.StepIndex, &st.Name, &st.Kind,
				&st.Status, &st.ExitCode, &st.LogFile, &st.StartedAt, &st.FinishedAt); err != nil {
				srows.Close()
				return nil, err
			}
			jobs[i].Steps = append(jobs[i].Steps, st)
		}
		srows.Close()
	}
	return jobs, nil
}

// UpsertAgent persists agent metadata and current connection status.
func (s *Store) UpsertAgent(a *AgentRecord) error {
	tagsB, _ := json.Marshal(a.Tags)
	capsB, _ := json.Marshal(a.Capabilities)
	_, err := s.db.Exec(`
		INSERT INTO agents (id, name, hostname, os, arch, cpu_count, slots, busy_slots, tags_json, capabilities_json, status, drained, connected_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, hostname=excluded.hostname, os=excluded.os, arch=excluded.arch,
			cpu_count=excluded.cpu_count, slots=excluded.slots, busy_slots=excluded.busy_slots,
			tags_json=excluded.tags_json, capabilities_json=excluded.capabilities_json,
			status=excluded.status, drained=excluded.drained, last_seen_at=excluded.last_seen_at`,
		a.ID, a.Name, a.Hostname, a.OS, a.Arch, a.CPUCount, a.Slots, a.BusySlots,
		string(tagsB), string(capsB), a.Status, boolToInt(a.Drained), a.ConnectedAt.UTC(), a.LastSeenAt.UTC())
	return err
}

func (s *Store) MarkAllAgentsOffline() error {
	_, err := s.db.Exec(`UPDATE agents SET status = 'offline', busy_slots = 0`)
	return err
}

func (s *Store) DeleteAgent(id string) error {
	_, err := s.db.Exec(`DELETE FROM agents WHERE id = ?`, id)
	return err
}

func (s *Store) DeleteOfflineAgents() (int64, error) {
	res, err := s.db.Exec(`DELETE FROM agents WHERE status = 'offline'`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) ListAgents() ([]AgentRecord, error) {
	rows, err := s.db.Query(`
		SELECT id, name, hostname, os, arch, cpu_count, slots, busy_slots, tags_json, capabilities_json, status, drained, connected_at, last_seen_at
		FROM agents ORDER BY status DESC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentRecord
	for rows.Next() {
		var a AgentRecord
		var tagsJ, capsJ string
		var drained int
		if err := rows.Scan(&a.ID, &a.Name, &a.Hostname, &a.OS, &a.Arch, &a.CPUCount,
			&a.Slots, &a.BusySlots, &tagsJ, &capsJ, &a.Status, &drained, &a.ConnectedAt, &a.LastSeenAt); err != nil {
			return nil, err
		}
		a.Drained = drained != 0
		_ = json.Unmarshal([]byte(tagsJ), &a.Tags)
		_ = json.Unmarshal([]byte(capsJ), &a.Capabilities)
		out = append(out, a)
	}
	return out, nil
}

// AppendLog writes a single log entry to the job's append-only JSONL file on disk.
func (s *Store) AppendLog(runID, jobID string, entry LogEntry) error {
	return s.AppendLogs(runID, jobID, []LogEntry{entry})
}

// AppendLogs writes an entire batch of log entries to the job's JSONL file in a single
// open/write/close cycle so high-volume compiler warnings never stall the agent WebSocket loop.
func (s *Store) AppendLogs(runID, jobID string, entries []LogEntry) error {
	if len(entries) == 0 {
		return nil
	}
	s.logMu.Lock()
	defer s.logMu.Unlock()

	logDir := filepath.Join(s.dataDir, "logs", runID)
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return err
	}
	logPath := filepath.Join(logDir, fmt.Sprintf("%s.jsonl", sanitizeFileName(jobID)))
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()

	var buf []byte
	for _, entry := range entries {
		b, err := json.Marshal(entry)
		if err != nil {
			continue
		}
		buf = append(buf, b...)
		buf = append(buf, '\n')
	}
	if len(buf) == 0 {
		return nil
	}
	_, err = f.Write(buf)
	return err
}

// ClearJobLog removes a previous attempt's log file when retrying a job.
func (s *Store) ClearJobLog(runID, jobID string) error {
	s.logMu.Lock()
	defer s.logMu.Unlock()
	logPath := filepath.Join(s.dataDir, "logs", runID, fmt.Sprintf("%s.jsonl", sanitizeFileName(jobID)))
	if err := os.Remove(logPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// DeleteRun removes a run record (plus its jobs/steps) from SQLite and deletes
// its persisted logs and server-hosted artifacts directories.
func (s *Store) DeleteRun(runID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM step_runs WHERE run_id = ?`,
		`DELETE FROM job_runs WHERE run_id = ?`,
		`DELETE FROM runs WHERE id = ?`,
	} {
		if _, err := tx.Exec(q, runID); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.logMu.Lock()
	defer s.logMu.Unlock()
	_ = os.RemoveAll(filepath.Join(s.dataDir, "logs", runID))
	_ = os.RemoveAll(filepath.Join(s.dataDir, "artifacts", runID))
	return nil
}

// ReadLogs loads all persisted log entries for a job.
func (s *Store) ReadLogs(runID, jobID string) ([]LogEntry, error) {
	logPath := filepath.Join(s.dataDir, "logs", runID, fmt.Sprintf("%s.jsonl", sanitizeFileName(jobID)))
	f, err := os.Open(logPath)
	if err != nil {
		if os.IsNotExist(err) {
			return []LogEntry{}, nil
		}
		return nil, err
	}
	defer f.Close()

	var entries []LogEntry
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		var e LogEntry
		if err := json.Unmarshal(scanner.Bytes(), &e); err == nil {
			entries = append(entries, e)
		}
	}
	return entries, scanner.Err()
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func sanitizeFileName(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			out = append(out, r)
		} else {
			out = append(out, '_')
		}
	}
	return string(out)
}
