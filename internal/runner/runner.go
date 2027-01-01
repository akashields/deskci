package runner

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/akashields/deskci/internal/pipeline"
	"github.com/akashields/deskci/internal/protocol"
	"github.com/akashields/deskci/internal/store"
)

var runtimeVarRe = regexp.MustCompile(`\$\(([A-Za-z0-9_.-]+)\)`)

type Callbacks struct {
	WorkDir      string // Optional base dir for synced job workspaces (defaults to <temp>/deskci-src/)
	OnStepUpdate func(protocol.StepUpdatePayload)
	OnLogBatch   func(protocol.LogBatchPayload)
	OnIssue      func(protocol.IssuePayload)
	OnSetVar     func(protocol.SetVarPayload)
}

type PathMapping struct {
	From string
	To   string
}

type JobResult struct {
	Status   string
	ExitCode int
	ErrorMsg string
	Outputs  map[string]string
}

// ExecuteJob runs all steps in a JobAssignment sequentially, streaming logs,
// parsing ##vso[...] directives, and handling cancellation/timeouts cleanly.
func ExecuteJob(ctx context.Context, job protocol.JobAssignment, pathMaps []PathMapping, cb Callbacks) JobResult {
	if job.TimeoutMinutes > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(job.TimeoutMinutes)*time.Minute)
		defer cancel()
	}

	wsDir := applyPathMaps(job.WorkspaceDir, pathMaps)
	artDir := applyPathMaps(job.ArtifactsDir, pathMaps)

	// If job opted into sources: sync and we are executing on a remote host,
	// download & extract the orchestrator's sources.zip into a clean local temp workspace.
	localHost, _ := os.Hostname()
	isRemoteHost := job.OrchestratorHost != "" && localHost != "" && !strings.EqualFold(localHost, job.OrchestratorHost)
	if strings.EqualFold(job.Sources, "sync") && isRemoteHost && job.ServerURL != "" {
		syncStart := time.Now()
		log.Printf("[runner] syncing sources runId=%s jobId=%s from=%s", job.RunID, job.JobID, job.ServerURL)
		syncedDir, syncErr := downloadAndExtractSources(ctx, job.ServerURL, job.RunID, job.JobID, cb.WorkDir)
		if syncErr != nil {
			log.Printf("[runner] source sync failed runId=%s jobId=%s duration=%s err=%v", job.RunID, job.JobID, time.Since(syncStart).Round(time.Millisecond), syncErr)
			return JobResult{Status: "failed", ExitCode: 1, ErrorMsg: fmt.Sprintf("source sync failed: %v", syncErr)}
		}
		log.Printf("[runner] sources ready runId=%s jobId=%s dir=%s duration=%s", job.RunID, job.JobID, syncedDir, time.Since(syncStart).Round(time.Millisecond))
		wsDir = syncedDir
		defer os.RemoveAll(syncedDir) // Auto-cleanup ephemeral workspace on remote dev machines
		if !filepath.IsAbs(artDir) || len(pathMaps) == 0 {
			artDir = filepath.Join(wsDir, "artifacts")
		}
		// Inside ephemeral synced workspaces ONLY, rewrite Azure Artifacts URLs in
		// package-lock.json / .npmrc to route through the run-scoped npm proxy (no PAT in container).
		if proxyURL := strings.TrimSpace(job.Variables["DESKCI_NPM_PROXY_URL"]); proxyURL != "" {
			regURL := strings.TrimSpace(job.Variables["DESKCI_AZURE_NPM_REGISTRY"])
			if regURL == "" {
				regURL = "https://pkgs.dev.azure.com/TriZettoT3/QNXT/_packaging/QNXT/npm/registry/"
			}
			rewriteCount := rewriteEphemeralNpmFiles(syncedDir, regURL, proxyURL)
			if rewriteCount > 0 {
				log.Printf("[runner] rewrote %d ephemeral npm file(s) to use run npm proxy (runId=%s jobId=%s)", rewriteCount, job.RunID, job.JobID)
			}
		}
	}

	vars := make(map[string]string, len(job.Variables)+4)
	for k, v := range job.Variables {
		vars[k] = v
	}
	vars["DeskCI.Workspace"] = wsDir
	vars["Build.SourcesDirectory"] = wsDir
	vars["DeskCI.ArtifactsDir"] = artDir
	vars["System.ArtifactsDirectory"] = artDir
	if _, ok := job.Variables["DeskCI.PackagesDir"]; !ok {
		vars["DeskCI.PackagesDir"] = filepath.Join(artDir, "nupkg")
	}
	if _, ok := job.Variables["DeskCI.PublishDir"]; !ok {
		vars["DeskCI.PublishDir"] = filepath.Join(artDir, "publish")
	}
	if _, ok := job.Variables["DeskCI.ContentDir"]; !ok {
		vars["DeskCI.ContentDir"] = filepath.Join(artDir, "content")
	}

	// Generate an aggregated run-scoped NuGet.config when DESKCI_NUGET_FEEDS or
	// DESKCI_NUGET_FEED_URL is provided so both `dotnet` and `pwsh`/`bash` steps
	// can restore from deskci-run + static feeds + nuget.org without modifying repo files.
	if cfgPath, cleanupNuget := writeGeneratedNuGetConfig(job, vars); cfgPath != "" {
		defer cleanupNuget()
		vars["DESKCI_NUGET_CONFIG"] = cfgPath
		vars["DeskCI.NuGetConfig"] = cfgPath
	}
	isRemoteAgent := len(pathMaps) > 0
	if isRemoteAgent {
		vars["DESKCI_IS_REMOTE_AGENT"] = "true"
	}

	outputs := make(map[string]string)
	var seqCounter atomic.Int64

	// Seed job-scoped PATH prepends from pipeline + job tools: declarations
	var prependPaths []string
	for _, tp := range job.ToolPaths {
		resolved := resolveToolDir(expandVars(tp, vars), wsDir)
		if resolved != "" {
			prependPaths = append(prependPaths, resolved)
		}
	}

	// Buffered log batcher
	var logMu sync.Mutex
	var logBuf []store.LogEntry
	flushLogs := func() {
		logMu.Lock()
		if len(logBuf) == 0 {
			logMu.Unlock()
			return
		}
		batch := logBuf
		logBuf = nil
		logMu.Unlock()
		if cb.OnLogBatch != nil {
			cb.OnLogBatch(protocol.LogBatchPayload{
				RunID:   job.RunID,
				JobID:   job.JobID,
				Entries: batch,
			})
		}
	}
	emitLog := func(stepIdx int, stream, text string) {
		entry := store.LogEntry{
			Seq:       seqCounter.Add(1),
			Timestamp: time.Now().UTC(),
			StepIndex: stepIdx,
			Stream:    stream,
			Text:      text,
		}
		logMu.Lock()
		logBuf = append(logBuf, entry)
		shouldFlush := len(logBuf) >= 32
		logMu.Unlock()
		if shouldFlush {
			flushLogs()
		}
	}

	flusherDone := make(chan struct{})
	go func() {
		ticker := time.NewTicker(120 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				flushLogs()
			case <-flusherDone:
				flushLogs()
				return
			}
		}
	}()
	defer close(flusherDone)

	jobFailed := false
	lastExit := 0
	var lastErr string

	for i, step := range job.Steps {
		if i < job.StartStepIndex {
			// Preserve PATH registration for skipped tool: steps on resumed jobs
			if step.Tool != nil {
				p := expandVars(step.Tool.Path, vars)
				if dir := resolveToolDir(p, wsDir); dir != "" {
					prependPaths = append(prependPaths, dir)
				}
			}
			continue
		}
		if ctx.Err() != nil {
			cb.OnStepUpdate(protocol.StepUpdatePayload{
				RunID: job.RunID, JobID: job.JobID, StepIndex: i, Status: "cancelled", Timestamp: time.Now().UTC(),
			})
			continue
		}

		// Evaluate step condition (default: run only if job hasn't failed yet)
		cond := strings.TrimSpace(expandVars(step.Condition, vars))
		shouldRun := !jobFailed
		if cond != "" {
			switch strings.ToLower(cond) {
			case "always()":
				shouldRun = true
			case "failed()":
				shouldRun = jobFailed
			case "succeeded()":
				shouldRun = !jobFailed
			default:
				shouldRun = !jobFailed && pipeline.EvalCondition(cond, vars)
			}
		}

		if !shouldRun {
			cb.OnStepUpdate(protocol.StepUpdatePayload{
				RunID: job.RunID, JobID: job.JobID, StepIndex: i, Status: "skipped", Timestamp: time.Now().UTC(),
			})
			continue
		}

		stepStartedAt := time.Now().UTC()
		cb.OnStepUpdate(protocol.StepUpdatePayload{
			RunID: job.RunID, JobID: job.JobID, StepIndex: i, Status: "running", Timestamp: stepStartedAt,
		})

		stepCtx := ctx
		var stepCancel context.CancelFunc
		if step.TimeoutMinutes > 0 {
			stepCtx, stepCancel = context.WithTimeout(ctx, time.Duration(step.TimeoutMinutes)*time.Minute)
		}

		exitCode, stepErr := runSingleStep(stepCtx, job, i, step, wsDir, artDir, vars, outputs, &prependPaths, emitLog, cb)
		if stepCancel != nil {
			stepCancel()
		}
		flushLogs()

		status := "succeeded"
		if ctx.Err() != nil {
			status = "cancelled"
			lastExit = exitCode
			lastErr = "cancelled"
		} else if stepErr != nil || exitCode != 0 {
			if step.ContinueOnError {
				status = "succeeded"
				emitLog(i, "system", fmt.Sprintf("Step exited with %d (continueOnError=true)", exitCode))
			} else {
				status = "failed"
				jobFailed = true
				lastExit = exitCode
				if stepErr != nil {
					lastErr = stepErr.Error()
				} else {
					lastErr = fmt.Sprintf("step %q exited with code %d", step.Name, exitCode)
				}
			}
		}

		stepDur := time.Since(stepStartedAt).Round(time.Millisecond)
		log.Printf("[runner] step finished runId=%s jobId=%s stepIndex=%d exitCode=%d status=%s duration=%s processFinished=true",
			job.RunID, job.JobID, i, exitCode, status, stepDur)

		cb.OnStepUpdate(protocol.StepUpdatePayload{
			RunID: job.RunID, JobID: job.JobID, StepIndex: i, Status: status, ExitCode: exitCode, Timestamp: time.Now().UTC(),
		})
	}

	flushLogs()

	if ctx.Err() != nil {
		return JobResult{Status: "cancelled", ExitCode: -1, ErrorMsg: ctx.Err().Error(), Outputs: outputs}
	}
	if jobFailed {
		return JobResult{Status: "failed", ExitCode: lastExit, ErrorMsg: lastErr, Outputs: outputs}
	}
	return JobResult{Status: "succeeded", ExitCode: 0, Outputs: outputs}
}

func runSingleStep(
	ctx context.Context,
	job protocol.JobAssignment,
	stepIdx int,
	step pipeline.StepSpec,
	wsDir, artDir string,
	vars, outputs map[string]string,
	prependPaths *[]string,
	emitLog func(stepIdx int, stream, text string),
	cb Callbacks,
) (int, error) {
	// Resolve working directory
	workDir := wsDir
	if job.WorkingDirectory != "" {
		jd := expandVars(job.WorkingDirectory, vars)
		if filepath.IsAbs(jd) {
			workDir = jd
		} else {
			workDir = filepath.Join(wsDir, jd)
		}
	}
	if step.WorkingDirectory != "" {
		sd := expandVars(step.WorkingDirectory, vars)
		if filepath.IsAbs(sd) {
			workDir = sd
		} else {
			workDir = filepath.Join(workDir, sd)
		}
	}

	// Built-in artifact publish step
	if step.Publish != nil {
		return runPublishStep(ctx, job, stepIdx, step.Publish, workDir, artDir, vars, emitLog)
	}
	// Built-in artifact download step
	if step.Download != nil {
		return runDownloadStep(ctx, job, stepIdx, step.Download, workDir, artDir, vars, emitLog)
	}
	// Built-in tool PATH prepend step
	if step.Tool != nil {
		return runToolStep(stepIdx, step.Tool, workDir, vars, prependPaths, emitLog)
	}
	// Built-in cross-platform copy/move step
	if step.Copy != nil {
		return runCopyStep(stepIdx, step.Copy, workDir, vars, emitLog)
	}
	// Built-in cross-platform zip archive step
	if step.Archive != nil {
		return runArchiveStep(stepIdx, step.Archive, workDir, vars, emitLog)
	}

	cmd, cmdDesc, err := buildExecCommand(step, workDir, vars)
	if err != nil {
		emitLog(stepIdx, "stderr", err.Error())
		return 1, err
	}

	emitLog(stepIdx, "system", fmt.Sprintf("▶ %s  [cwd: %s]", cmdDesc, workDir))

	// Build environment: inherited OS env + prepended tool PATHs + run/job vars + step env
	env := os.Environ()
	if prependPaths != nil && len(*prependPaths) > 0 {
		env = prependPathEnv(env, *prependPaths)
	}
	// Prevent MSBuild/dotnet node reuse from keeping inherited stdout/stderr pipes open
	// after a build finishes or is cancelled (a classic deadlock on large .NET solutions).
	env = append(env, "MSBUILDDISABLENODEREUSE=1", "DOTNET_CLI_USE_MSBUILD_SERVER=0")
	for k, v := range vars {
		envKey := strings.ToUpper(strings.NewReplacer(".", "_", "-", "_").Replace(k))
		env = append(env, envKey+"="+v)
		// Also pass original key if valid simple identifier (e.g. DOTNET_CLI_TELEMETRY_OPTOUT)
		if !strings.ContainsAny(k, ". -") {
			env = append(env, k+"="+v)
		}
	}
	for k, v := range step.Env {
		env = append(env, k+"="+expandVars(v, vars))
	}
	cmd.Env = env
	cmd.Dir = workDir

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return 1, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return 1, err
	}

	cleanup, err := startWithProcessTree(ctx, cmd)
	if err != nil {
		emitLog(stepIdx, "stderr", fmt.Sprintf("failed to start command: %v", err))
		return 1, err
	}
	defer cleanup()

	var wg sync.WaitGroup
	var varsMu sync.Mutex

	consume := func(r io.Reader, stream string) {
		defer wg.Done()
		br := bufio.NewReaderSize(r, 64*1024)
		for {
			line, readErr := br.ReadString('\n')
			if len(line) > 0 {
				line = strings.TrimRight(line, "\r\n")
				if vso, ok := ParseVSO(line); ok {
					switch vso.Kind {
					case "task.setvariable":
						name := vso.Properties["variable"]
						isOut := strings.EqualFold(vso.Properties["isoutput"], "true")
						if name != "" {
							varsMu.Lock()
							vars[name] = vso.Value
							if isOut {
								outputs[name] = vso.Value
							}
							varsMu.Unlock()
							if cb.OnSetVar != nil {
								cb.OnSetVar(protocol.SetVarPayload{
									RunID: job.RunID, JobID: job.JobID, Name: name, Value: vso.Value, IsOutput: isOut,
								})
							}
						}
						emitLog(stepIdx, "system", fmt.Sprintf("[var] %s = %s (output=%v)", name, vso.Value, isOut))
						if readErr != nil {
							return
						}
						continue
					case "task.logissue":
						itype := vso.Properties["type"]
						if itype == "" {
							itype = "warning"
						}
						if cb.OnIssue != nil {
							cb.OnIssue(protocol.IssuePayload{
								RunID: job.RunID, JobID: job.JobID,
								Issue: store.Issue{Type: itype, Message: vso.Value, Step: step.Name, Source: "vso"},
							})
						}
						emitLog(stepIdx, stream, line)
						if readErr != nil {
							return
						}
						continue
					case "task.prependpath":
						if vso.Value != "" {
							resolved := resolveToolDir(vso.Value, workDir)
							varsMu.Lock()
							*prependPaths = append(*prependPaths, resolved)
							varsMu.Unlock()
							emitLog(stepIdx, "system", fmt.Sprintf("[path] prepended %s to PATH", resolved))
						}
						if readErr != nil {
							return
						}
						continue
					}
				}

				if iss, ok := DetectCompilerIssue(line, step.Name); ok && cb.OnIssue != nil {
					cb.OnIssue(protocol.IssuePayload{RunID: job.RunID, JobID: job.JobID, Issue: *iss})
				}
				emitLog(stepIdx, stream, line)
			}
			if readErr != nil {
				return
			}
		}
	}

	wg.Add(2)
	go consume(stdoutPipe, "stdout")
	go consume(stderrPipe, "stderr")

	// Wait for the main process to exit FIRST (in parallel with pipe readers draining).
	// If a grandchild process (e.g. VBCSCompiler / Roslyn / MSBuild node on Linux or Windows)
	// inherited stdout/stderr pipe handles, force-close the pipes shortly after the main process
	// exits instead of hanging forever until job timeout cancels a succeeded build.
	readersDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(readersDone)
	}()

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	var waitErr error
	select {
	case waitErr = <-waitCh:
		// Process exited cleanly or with exit code: give readers up to 3s to flush buffered output.
		select {
		case <-readersDone:
		case <-time.After(3 * time.Second):
			_ = stdoutPipe.Close()
			_ = stderrPipe.Close()
			emitLog(stepIdx, "system", "Force-closed inherited output pipes 3s after process exit")
		}
	case <-ctx.Done():
		// Cancelled or timed out: force-close pipes if readers don't drain within 3s, then reap cmd.
		select {
		case <-readersDone:
		case <-time.After(3 * time.Second):
			_ = stdoutPipe.Close()
			_ = stderrPipe.Close()
			emitLog(stepIdx, "system", "Force-closed output pipes after cancel timeout")
		}
		waitErr = <-waitCh
	}

	if waitErr != nil {
		if ee, ok := waitErr.(*exec.ExitError); ok {
			return ee.ExitCode(), waitErr
		}
		return 1, waitErr
	}
	return 0, nil
}

func buildExecCommand(step pipeline.StepSpec, workDir string, vars map[string]string) (*exec.Cmd, string, error) {
	switch step.Kind() {
	case "pwsh":
		body := expandVars(step.Pwsh, vars)
		shell := resolvePwsh()
		return exec.Command(shell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", body),
			fmt.Sprintf("%s: %s", filepath.Base(shell), firstLine(body)), nil

	case "powershell":
		body := expandVars(step.PowerShell, vars)
		shell := "powershell"
		if runtime.GOOS != "windows" {
			shell = "pwsh"
		}
		return exec.Command(shell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", body),
			fmt.Sprintf("%s: %s", shell, firstLine(body)), nil

	case "cmd":
		body := expandVars(step.Cmd, vars)
		return exec.Command("cmd", "/C", body), "cmd: " + firstLine(body), nil

	case "bash":
		body := expandVars(step.Bash, vars)
		return exec.Command("bash", "-euo", "pipefail", "-c", body), "bash: " + firstLine(body), nil

	case "cake":
		full := formatCakeCommand(step.Cake, vars)
		if runtime.GOOS == "windows" {
			return exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", full), full, nil
		}
		return exec.Command("sh", "-c", full), full, nil

	case "msbuild":
		full := formatMSBuildCommand(step.MSBuild, vars)
		if runtime.GOOS == "windows" {
			psCmd := full
			if strings.HasPrefix(psCmd, `"`) {
				psCmd = "& " + psCmd
			}
			return exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", psCmd), full, nil
		}
		return exec.Command("sh", "-c", full), full, nil

	case "devenv":
		full := formatDevenvCommand(step.Devenv, vars)
		if runtime.GOOS == "windows" {
			psCmd := full
			if strings.HasPrefix(psCmd, `"`) {
				psCmd = "& " + psCmd
			}
			return exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", psCmd), full, nil
		}
		return exec.Command("sh", "-c", full), full, nil

	case "docker":
		cmd, desc := formatDockerCommand(step.Docker, workDir, vars)
		return cmd, desc, nil

	case "helm":
		full := formatHelmCommand(step.Helm, vars)
		if runtime.GOOS == "windows" {
			return exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", full), full, nil
		}
		return exec.Command("sh", "-c", full), full, nil

	case "kubectl":
		full := formatKubectlCommand(step.Kubectl, vars)
		if runtime.GOOS == "windows" {
			return exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", full), full, nil
		}
		return exec.Command("sh", "-c", full), full, nil

	default:
		body := expandVars(step.Script, vars)
		if runtime.GOOS == "windows" {
			return exec.Command("powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", body),
				"script: " + firstLine(body), nil
		}
		return exec.Command("sh", "-e", "-c", body), "script: " + firstLine(body), nil
	}
}

func runPublishStep(
	ctx context.Context,
	job protocol.JobAssignment,
	stepIdx int,
	pub *pipeline.ArtifactStep,
	workDir, artDir string,
	vars map[string]string,
	emitLog func(int, string, string),
) (int, error) {
	name := expandVars(pub.Name, vars)
	if name == "" {
		name = "default"
	}
	pattern := expandVars(pub.Path, vars)
	if !filepath.IsAbs(pattern) {
		pattern = filepath.Join(workDir, pattern)
	}

	type uploadItem struct {
		fullPath string
		relPath  string
		size     int64
	}
	var items []uploadItem

	// Support publishing either a directory recursively OR a file/glob pattern
	if info, statErr := os.Stat(pattern); statErr == nil && info.IsDir() {
		err := filepath.WalkDir(pattern, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || d.IsDir() {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return nil
			}
			rel, err := filepath.Rel(pattern, p)
			if err != nil {
				rel = filepath.Base(p)
			}
			items = append(items, uploadItem{
				fullPath: p,
				relPath:  filepath.ToSlash(rel),
				size:     fi.Size(),
			})
			return nil
		})
		if err != nil {
			return 1, err
		}
	} else {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			return 1, err
		}
		for _, m := range matches {
			fi, err := os.Stat(m)
			if err != nil || fi.IsDir() {
				continue
			}
			items = append(items, uploadItem{
				fullPath: m,
				relPath:  filepath.Base(m),
				size:     fi.Size(),
			})
		}
	}

	if len(items) == 0 {
		emitLog(stepIdx, "system", fmt.Sprintf("publish(%s): no files matched %s", name, pattern))
		return 0, nil
	}

	uploaded := 0
	for _, it := range items {
		// Always register published artifacts synchronously in the orchestrator's canonical
		// per-run store (even for local jobs) so downstream remote/broker/K8s jobs and retries
		// always see every package published by earlier or parallel jobs.
		if job.ServerURL != "" {
			f, err := os.Open(it.fullPath)
			if err != nil {
				return 1, err
			}
			urlStr := fmt.Sprintf("%s/api/runs/%s/artifacts/%s/%s", strings.TrimRight(job.ServerURL, "/"), job.RunID, name, it.relPath)
			req, err := http.NewRequestWithContext(ctx, http.MethodPut, urlStr, f)
			if err != nil {
				f.Close()
				return 1, err
			}
			resp, err := http.DefaultClient.Do(req)
			f.Close()
			if err != nil {
				return 1, fmt.Errorf("upload artifact %s: %w", it.relPath, err)
			}
			resp.Body.Close()
			if resp.StatusCode >= 300 {
				return 1, fmt.Errorf("upload artifact %s: HTTP %d", it.relPath, resp.StatusCode)
			}
			emitLog(stepIdx, "system", fmt.Sprintf("publish(%s): registered %s (%d bytes)", name, it.relPath, it.size))
			uploaded++
			continue
		}
		nupkgDir := filepath.Join(artDir, "nupkg")
		if sameDir(filepath.Dir(it.fullPath), artDir) || sameDir(filepath.Dir(it.fullPath), nupkgDir) {
			emitLog(stepIdx, "system", fmt.Sprintf("publish(%s): %s already in local artifacts dir", name, it.relPath))
			uploaded++
		}
	}
	emitLog(stepIdx, "system", fmt.Sprintf("publish(%s): %d file(s) published", name, uploaded))
	return 0, nil
}

func runDownloadStep(
	ctx context.Context,
	job protocol.JobAssignment,
	stepIdx int,
	dl *pipeline.ArtifactStep,
	workDir, artDir string,
	vars map[string]string,
	emitLog func(int, string, string),
) (int, error) {
	name := expandVars(dl.Name, vars)
	if name == "" {
		name = "default"
	}
	dest := expandVars(dl.Path, vars)
	if dest == "" {
		dest = artDir
	} else if !filepath.IsAbs(dest) {
		dest = filepath.Join(workDir, dest)
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return 1, err
	}
	hasRemote := strings.EqualFold(vars["DESKCI_HAS_REMOTE_AGENTS"], "true") ||
		strings.EqualFold(vars["DESKCI_IS_REMOTE_AGENT"], "true")
	nupkgDir := filepath.Join(artDir, "nupkg")
	// Only skip HTTP fetch when we are strictly local (no remote agents) and downloading
	// default/nupkg directly into the shared local artifacts dir.
	if !hasRemote && (name == "default" || name == "nupkg") && (sameDir(dest, artDir) || sameDir(dest, nupkgDir)) && job.ServerURL == "" {
		emitLog(stepIdx, "system", fmt.Sprintf("download(%s): ready locally at %s", name, dest))
		return 0, nil
	}
	// Otherwise fetch live matching artifacts from orchestrator HTTP store (always fresh,
	// never a stale snapshot, supporting remote/WSL/broker/K8s agents and retries).
	if job.ServerURL == "" {
		emitLog(stepIdx, "system", fmt.Sprintf("download(%s): directory ready at %s", name, dest))
		return 0, nil
	}
	listURL := fmt.Sprintf("%s/api/runs/%s/artifacts?name=%s", strings.TrimRight(job.ServerURL, "/"), job.RunID, url.QueryEscape(name))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
	if err != nil {
		return 1, err
	}
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 1, fmt.Errorf("list artifacts: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return 1, fmt.Errorf("list artifacts: HTTP %d", resp.StatusCode)
	}
	var items []struct {
		Name string `json:"name"`
		Path string `json:"path"`
		Size int64  `json:"size"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
		return 1, err
	}
	downloaded := 0
	for _, it := range items {
		rel := filepath.ToSlash(it.Path)
		if rel == "" || rel == "." {
			continue
		}
		fileURL := fmt.Sprintf("%s/api/runs/%s/artifacts/%s/%s", strings.TrimRight(job.ServerURL, "/"), job.RunID, name, rel)
		getReq, err := http.NewRequestWithContext(ctx, http.MethodGet, fileURL, nil)
		if err != nil {
			return 1, fmt.Errorf("download artifact %s: %w", rel, err)
		}
		getReq.Header.Set("Cache-Control", "no-cache")
		getResp, err := http.DefaultClient.Do(getReq)
		if err != nil {
			return 1, fmt.Errorf("download artifact %s: %w", rel, err)
		}
		if getResp.StatusCode >= 300 {
			getResp.Body.Close()
			return 1, fmt.Errorf("download artifact %s: HTTP %d", rel, getResp.StatusCode)
		}
		outPath := filepath.Join(dest, filepath.FromSlash(rel))
		_ = os.MkdirAll(filepath.Dir(outPath), 0o755)
		f, ferr := os.Create(outPath)
		if ferr != nil {
			getResp.Body.Close()
			return 1, ferr
		}
		_, copyErr := io.Copy(f, getResp.Body)
		closeErr := f.Close()
		getResp.Body.Close()
		if copyErr != nil {
			return 1, copyErr
		}
		if closeErr != nil {
			return 1, closeErr
		}
		downloaded++
	}
	emitLog(stepIdx, "system", fmt.Sprintf("download(%s): %d file(s) ready at %s", name, downloaded, dest))
	return 0, nil
}

func resolveToolDir(p, baseDir string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if !filepath.IsAbs(p) && baseDir != "" {
		p = filepath.Join(baseDir, p)
	}
	// If user passed a file path (e.g. tools/ilmerge/ILMerge.exe), use its parent directory
	if info, err := os.Stat(p); err == nil && !info.IsDir() {
		return filepath.Dir(p)
	}
	return p
}

func prependPathEnv(env []string, dirs []string) []string {
	if len(dirs) == 0 {
		return env
	}
	prefix := strings.Join(dirs, string(os.PathListSeparator))
	out := make([]string, 0, len(env)+1)
	found := false
	for _, entry := range env {
		idx := strings.IndexByte(entry, '=')
		if idx > 0 && strings.EqualFold(entry[:idx], "PATH") {
			key := entry[:idx]
			val := entry[idx+1:]
			if val != "" {
				out = append(out, key+"="+prefix+string(os.PathListSeparator)+val)
			} else {
				out = append(out, key+"="+prefix)
			}
			found = true
			continue
		}
		out = append(out, entry)
	}
	if !found {
		out = append(out, "PATH="+prefix)
	}
	return out
}

func runToolStep(
	stepIdx int,
	tool *pipeline.ToolStep,
	workDir string,
	vars map[string]string,
	prependPaths *[]string,
	emitLog func(int, string, string),
) (int, error) {
	p := expandVars(tool.Path, vars)
	dir := resolveToolDir(p, workDir)
	if dir == "" {
		return 1, fmt.Errorf("tool step requires a non-empty path")
	}
	if _, err := os.Stat(dir); err != nil {
		emitLog(stepIdx, "stderr", fmt.Sprintf("tool path not found: %s", dir))
		return 1, err
	}
	*prependPaths = append(*prependPaths, dir)
	emitLog(stepIdx, "system", fmt.Sprintf("tool: prepended %s to PATH for subsequent steps", dir))
	return 0, nil
}

func runCopyStep(
	stepIdx int,
	cp *pipeline.CopyStep,
	workDir string,
	vars map[string]string,
	emitLog func(int, string, string),
) (int, error) {
	src := expandVars(cp.Source, vars)
	if !filepath.IsAbs(src) {
		src = filepath.Join(workDir, src)
	}
	dst := expandVars(cp.Target, vars)
	if !filepath.IsAbs(dst) {
		dst = filepath.Join(workDir, dst)
	}
	overwrite := true
	if cp.Overwrite != nil {
		overwrite = *cp.Overwrite
	}
	if cp.CleanTarget {
		_ = os.RemoveAll(dst)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return 1, err
	}

	count := 0
	copyOne := func(from, to string) error {
		if !overwrite {
			if _, err := os.Stat(to); err == nil {
				return nil
			}
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if cp.Move {
			if err := os.Rename(from, to); err == nil {
				count++
				return nil
			}
		}
		in, err := os.Open(from)
		if err != nil {
			return err
		}
		out, err := os.Create(to)
		if err != nil {
			in.Close()
			return err
		}
		_, err = io.Copy(out, in)
		in.Close()
		out.Close()
		if err != nil {
			return err
		}
		if cp.Move {
			_ = os.Remove(from)
		}
		count++
		return nil
	}

	// Directory copy vs glob/file copy
	if info, err := os.Stat(src); err == nil && info.IsDir() {
		err = filepath.WalkDir(src, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || d.IsDir() {
				return nil
			}
			var targetFile string
			if cp.Flatten {
				targetFile = filepath.Join(dst, filepath.Base(p))
			} else {
				rel, _ := filepath.Rel(src, p)
				targetFile = filepath.Join(dst, rel)
			}
			return copyOne(p, targetFile)
		})
		if err != nil {
			return 1, err
		}
	} else {
		matches, err := filepath.Glob(src)
		if err != nil {
			return 1, err
		}
		for _, m := range matches {
			info, err := os.Stat(m)
			if err != nil || info.IsDir() {
				continue
			}
			if err := copyOne(m, filepath.Join(dst, filepath.Base(m))); err != nil {
				return 1, err
			}
		}
	}

	verb := "copied"
	if cp.Move {
		verb = "moved"
	}
	emitLog(stepIdx, "system", fmt.Sprintf("%s %d file(s): %s -> %s", verb, count, src, dst))
	return 0, nil
}

func runArchiveStep(
	stepIdx int,
	ar *pipeline.ArchiveStep,
	workDir string,
	vars map[string]string,
	emitLog func(int, string, string),
) (int, error) {
	src := expandVars(ar.Source, vars)
	if !filepath.IsAbs(src) {
		src = filepath.Join(workDir, src)
	}
	dst := expandVars(ar.Destination, vars)
	if !filepath.IsAbs(dst) {
		dst = filepath.Join(workDir, dst)
	}
	replace := true
	if ar.ReplaceExisting != nil {
		replace = *ar.ReplaceExisting
	}
	if !replace {
		if _, err := os.Stat(dst); err == nil {
			emitLog(stepIdx, "system", fmt.Sprintf("archive: %s already exists (replaceExisting=false)", dst))
			return 0, nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return 1, err
	}
	zipFile, err := os.Create(dst)
	if err != nil {
		return 1, err
	}
	zw := zip.NewWriter(zipFile)
	filesAdded := 0

	addFile := func(fullPath, entryName string) error {
		f, err := os.Open(fullPath)
		if err != nil {
			return err
		}
		defer f.Close()
		w, err := zw.Create(filepath.ToSlash(entryName))
		if err != nil {
			return err
		}
		if _, err := io.Copy(w, f); err != nil {
			return err
		}
		filesAdded++
		return nil
	}

	if info, err := os.Stat(src); err == nil && info.IsDir() {
		rootName := filepath.Base(src)
		err = filepath.WalkDir(src, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || d.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(src, p)
			entry := rel
			if ar.IncludeRootFolder {
				entry = filepath.Join(rootName, rel)
			}
			return addFile(p, entry)
		})
		if err != nil {
			zw.Close()
			zipFile.Close()
			return 1, err
		}
	} else {
		matches, err := filepath.Glob(src)
		if err != nil {
			zw.Close()
			zipFile.Close()
			return 1, err
		}
		for _, m := range matches {
			info, err := os.Stat(m)
			if err != nil || info.IsDir() {
				continue
			}
			if err := addFile(m, filepath.Base(m)); err != nil {
				zw.Close()
				zipFile.Close()
				return 1, err
			}
		}
	}

	if err := zw.Close(); err != nil {
		zipFile.Close()
		return 1, err
	}
	if err := zipFile.Close(); err != nil {
		return 1, err
	}
	emitLog(stepIdx, "system", fmt.Sprintf("archive: created %s (%d files)", dst, filesAdded))
	return 0, nil
}

func expandVars(s string, vars map[string]string) string {
	if s == "" || !strings.Contains(s, "$(") {
		return s
	}
	lower := make(map[string]string, len(vars))
	for k, v := range vars {
		lower[strings.ToLower(k)] = v
	}
	return runtimeVarRe.ReplaceAllStringFunc(s, func(match string) string {
		sub := runtimeVarRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		if val, ok := lower[strings.ToLower(sub[1])]; ok {
			return val
		}
		return match
	})
}

// workBaseDir returns the configured opt-in workDir when non-empty, otherwise
// the default OS temp directory (<temp>/deskci-src/).
func workBaseDir(override string) string {
	if override = strings.TrimSpace(override); override != "" {
		if abs, err := filepath.Abs(override); err == nil {
			return abs
		}
		return override
	}
	return filepath.Join(os.TempDir(), "deskci-src")
}

func downloadAndExtractSources(ctx context.Context, serverURL, runID, jobID, workDirOverride string) (string, error) {
	destDir := filepath.Join(workBaseDir(workDirOverride), fmt.Sprintf("%s-%s", runID, jobID))
	_ = os.RemoveAll(destDir)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", err
	}
	zipURL := fmt.Sprintf("%s/api/runs/%s/jobs/%s/sources.zip", strings.TrimRight(serverURL, "/"), runID, jobID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, zipURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d fetching %s", resp.StatusCode, zipURL)
	}
	tmpZip := filepath.Join(destDir, ".sources.zip")
	f, err := os.Create(tmpZip)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return "", err
	}
	f.Close()
	defer os.Remove(tmpZip)

	zr, err := zip.OpenReader(tmpZip)
	if err != nil {
		return "", err
	}
	defer zr.Close()
	for _, zf := range zr.File {
		target := filepath.Join(destDir, filepath.FromSlash(zf.Name))
		if !strings.HasPrefix(filepath.Clean(target), filepath.Clean(destDir)) {
			continue
		}
		if zf.FileInfo().IsDir() {
			_ = os.MkdirAll(target, 0o755)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return "", err
		}
		rc, err := zf.Open()
		if err != nil {
			return "", err
		}
		out, err := os.Create(target)
		if err != nil {
			rc.Close()
			return "", err
		}
		_, err = io.Copy(out, rc)
		rc.Close()
		out.Close()
		if err != nil {
			return "", err
		}
	}
	return destDir, nil
}

func applyPathMaps(p string, maps []PathMapping) string {
	for _, m := range maps {
		if m.From == "" {
			continue
		}
		normP := strings.ReplaceAll(p, `\`, `/`)
		normFrom := strings.TrimRight(strings.ReplaceAll(m.From, `\`, `/`), `/`)
		if strings.HasPrefix(strings.ToLower(normP), strings.ToLower(normFrom)) {
			rest := normP[len(normFrom):]
			return filepath.FromSlash(strings.TrimRight(m.To, "/") + rest)
		}
	}
	return p
}

func sameDir(a, b string) bool {
	ca, _ := filepath.Abs(a)
	cb, _ := filepath.Abs(b)
	return strings.EqualFold(filepath.Clean(ca), filepath.Clean(cb))
}

var (
	pwshOnce     sync.Once
	resolvedPwsh string
)

// resolvePwsh finds a working pwsh binary, avoiding broken WindowsApps aliases
// by falling back to Windows PowerShell if pwsh cannot execute.
func resolvePwsh() string {
	pwshOnce.Do(func() {
		if runtime.GOOS != "windows" {
			resolvedPwsh = "pwsh"
			return
		}
		candidates := []string{
			`C:\Program Files\PowerShell\7\pwsh.exe`,
		}
		if p, err := exec.LookPath("pwsh"); err == nil {
			candidates = append(candidates, p)
		}
		for _, c := range candidates {
			if _, err := os.Stat(c); err != nil {
				continue
			}
			if exec.Command(c, "-NoProfile", "-Command", "$PSVersionTable.PSVersion.Major").Run() == nil {
				resolvedPwsh = c
				return
			}
		}
		resolvedPwsh = "powershell"
	})
	return resolvedPwsh
}

func formatCakeCommand(c *pipeline.CakeStep, vars map[string]string) string {
	var sb strings.Builder
	baseCmd := expandVars(c.Command, vars)
	proj := expandVars(c.Project, vars)
	sc := expandVars(c.Script, vars)
	cfg := expandVars(c.Configuration, vars)

	switch {
	case baseCmd != "":
		sb.WriteString(baseCmd)
		if sc != "" {
			sb.WriteString(" ")
			sb.WriteString(sc)
		}
	case proj != "":
		// Cake v6 Cake.Sdk / Frosting .csproj project
		sb.WriteString(fmt.Sprintf(`dotnet run --project "%s"`, proj))
		if cfg != "" {
			sb.WriteString(fmt.Sprintf(` -c "%s"`, cfg))
		}
		if c.NoBuild {
			sb.WriteString(" --no-build")
		}
		sb.WriteString(" --")
	case strings.HasSuffix(strings.ToLower(sc), ".cs"):
		// .NET 10 file-based Cake.Sdk script (#:sdk Cake.Sdk)
		sb.WriteString(fmt.Sprintf(`dotnet run "%s" --`, sc))
	default:
		// Classic .cake script
		sb.WriteString("dotnet cake")
		if sc != "" {
			sb.WriteString(" ")
			sb.WriteString(sc)
		}
	}

	if tgt := expandVars(c.Target, vars); tgt != "" {
		sb.WriteString(fmt.Sprintf(` --target="%s"`, tgt))
	}
	if c.Exclusive {
		sb.WriteString(" --exclusive")
	}
	if extra := expandVars(c.Args, vars); extra != "" {
		sb.WriteString(" ")
		sb.WriteString(extra)
	}
	return sb.String()
}

func formatMSBuildCommand(m *pipeline.MSBuildStep, vars map[string]string) string {
	rawExe := strings.TrimSpace(expandVars(m.MSBuildPath, vars))
	if rawExe == "" {
		rawExe = resolveToolExe("msbuild", "DESKCI_MSBUILD_EXE", vars)
	}
	exe := quoteTool(rawExe)

	var sb strings.Builder
	sb.WriteString(exe)
	if proj := strings.TrimSpace(expandVars(m.Project, vars)); proj != "" {
		sb.WriteString(fmt.Sprintf(` "%s"`, proj))
	}
	if len(m.Targets) > 0 {
		var expanded []string
		for _, t := range m.Targets {
			if tv := strings.TrimSpace(expandVars(t, vars)); tv != "" {
				expanded = append(expanded, tv)
			}
		}
		if len(expanded) > 0 {
			sb.WriteString(fmt.Sprintf(` -t:%s`, strings.Join(expanded, ";")))
		}
	}
	if cfg := strings.TrimSpace(expandVars(m.Configuration, vars)); cfg != "" {
		sb.WriteString(fmt.Sprintf(` -p:Configuration="%s"`, cfg))
	}
	if plat := strings.TrimSpace(expandVars(m.Platform, vars)); plat != "" {
		sb.WriteString(fmt.Sprintf(` -p:Platform="%s"`, plat))
	}
	if len(m.Properties) > 0 {
		keys := make([]string, 0, len(m.Properties))
		for k := range m.Properties {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			sb.WriteString(fmt.Sprintf(` -p:%s="%s"`, k, expandVars(m.Properties[k], vars)))
		}
	}
	if extra := strings.TrimSpace(expandVars(m.Args, vars)); extra != "" {
		sb.WriteString(" ")
		sb.WriteString(extra)
	}
	return sb.String()
}

// preferDevenvCom swaps ...\devenv.exe to sibling ...\devenv.com when it exists
// so Visual Studio build output streams to stdout/stderr instead of spawning the GUI.
func preferDevenvCom(exe string) string {
	lower := strings.ToLower(exe)
	if !strings.HasSuffix(lower, "devenv.exe") {
		return exe
	}
	comPath := exe[:len(exe)-4] + ".com"
	if info, err := os.Stat(comPath); err == nil && !info.IsDir() {
		return comPath
	}
	return exe
}

func formatDevenvCommand(d *pipeline.DevenvStep, vars map[string]string) string {
	rawExe := strings.TrimSpace(expandVars(d.DevenvPath, vars))
	if rawExe == "" {
		defaultExe := "devenv.com"
		if runtime.GOOS != "windows" {
			defaultExe = "devenv"
		}
		rawExe = resolveToolExe(defaultExe, "DESKCI_DEVENV_EXE", vars)
	}
	rawExe = preferDevenvCom(rawExe)
	exe := quoteTool(rawExe)

	action := strings.ToLower(strings.TrimSpace(expandVars(d.Action, vars)))
	switch action {
	case "rebuild":
		action = "/Rebuild"
	case "clean":
		action = "/Clean"
	case "deploy":
		action = "/Deploy"
	default:
		action = "/Build"
	}

	var sb strings.Builder
	sb.WriteString(exe)
	if sln := strings.TrimSpace(expandVars(d.Solution, vars)); sln != "" {
		sb.WriteString(fmt.Sprintf(` "%s"`, sln))
	}
	sb.WriteString(" " + action)
	if cfg := strings.TrimSpace(expandVars(d.Configuration, vars)); cfg != "" {
		sb.WriteString(fmt.Sprintf(` "%s"`, cfg))
	}
	if proj := strings.TrimSpace(expandVars(d.Project, vars)); proj != "" {
		sb.WriteString(fmt.Sprintf(` /Project "%s"`, proj))
	}
	if out := strings.TrimSpace(expandVars(d.Out, vars)); out != "" {
		sb.WriteString(fmt.Sprintf(` /Out "%s"`, out))
	}
	if extra := strings.TrimSpace(expandVars(d.Args, vars)); extra != "" {
		sb.WriteString(" ")
		sb.WriteString(extra)
	}
	return sb.String()
}

func resolveToolExe(defaultName, envKey string, vars map[string]string) string {
	if v := strings.TrimSpace(vars[envKey]); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
		return v
	}
	return defaultName
}

func quoteTool(exe string) string {
	if strings.ContainsAny(exe, " \t") && !strings.HasPrefix(exe, `"`) {
		return `"` + exe + `"`
	}
	return exe
}

// windowsPathToWSL converts C:\TFS\Dev -> /mnt/c/TFS/Dev when invoking wsl.exe from Windows.
func windowsPathToWSL(p string) string {
	if len(p) >= 2 && p[1] == ':' && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) {
		drive := strings.ToLower(p[:1])
		rest := strings.ReplaceAll(p[2:], `\`, `/`)
		if !strings.HasPrefix(rest, "/") {
			rest = "/" + rest
		}
		return "/mnt/" + drive + rest
	}
	return strings.ReplaceAll(p, `\`, `/`)
}

func formatDockerCommand(d *pipeline.DockerStep, workDir string, vars map[string]string) (*exec.Cmd, string) {
	wslDistro := expandVars(d.WSLDistro, vars)
	useWSL := runtime.GOOS == "windows" && strings.TrimSpace(wslDistro) != ""

	exe := "docker"
	if !useWSL {
		exe = quoteTool(resolveToolExe("docker", "DESKCI_DOCKER_EXE", vars))
	}

	action := strings.ToLower(strings.TrimSpace(expandVars(d.Action, vars)))
	if action == "" {
		action = "build"
	}

	var cmds []string
	if action == "push" {
		for _, t := range d.Tags {
			tag := expandVars(t, vars)
			if tag != "" {
				cmds = append(cmds, fmt.Sprintf(`%s push "%s"`, exe, tag))
			}
		}
	} else {
		var sb strings.Builder
		sb.WriteString(exe + " build")
		if df := expandVars(d.Dockerfile, vars); df != "" {
			if useWSL {
				df = windowsPathToWSL(df)
			}
			sb.WriteString(fmt.Sprintf(` -f "%s"`, df))
		}
		if tgt := expandVars(d.Target, vars); tgt != "" {
			sb.WriteString(fmt.Sprintf(` --target "%s"`, tgt))
		}
		if d.NoCache {
			sb.WriteString(" --no-cache")
		}
		for _, t := range d.Tags {
			tag := expandVars(t, vars)
			if tag != "" {
				sb.WriteString(fmt.Sprintf(` -t "%s"`, tag))
			}
		}
		if len(d.BuildArgs) > 0 {
			keys := make([]string, 0, len(d.BuildArgs))
			for k := range d.BuildArgs {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				sb.WriteString(fmt.Sprintf(` --build-arg "%s=%s"`, k, expandVars(d.BuildArgs[k], vars)))
			}
		}
		if extra := expandVars(d.Args, vars); extra != "" {
			sb.WriteString(" " + extra)
		}
		ctxDir := expandVars(d.Context, vars)
		if ctxDir == "" {
			ctxDir = "."
		}
		if useWSL {
			ctxDir = windowsPathToWSL(ctxDir)
		}
		sb.WriteString(fmt.Sprintf(` "%s"`, ctxDir))
		cmds = append(cmds, sb.String())

		if d.Push {
			for _, t := range d.Tags {
				tag := expandVars(t, vars)
				if tag != "" {
					cmds = append(cmds, fmt.Sprintf(`%s push "%s"`, exe, tag))
				}
			}
		}
	}

	if useWSL {
		wslWork := windowsPathToWSL(workDir)
		script := fmt.Sprintf(`cd "%s" && %s`, wslWork, strings.Join(cmds, " && "))
		desc := fmt.Sprintf("wsl(%s): %s", wslDistro, strings.Join(cmds, " && "))
		return exec.Command("wsl.exe", "-d", wslDistro, "--", "bash", "-euo", "pipefail", "-c", script), desc
	}

	sep := " && "
	if runtime.GOOS == "windows" {
		// PowerShell 5.1 does not support &&, so check $LASTEXITCODE cleanly
		full := strings.Join(cmds, "; if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }; ")
		return exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", full), strings.Join(cmds, sep)
	}
	full := strings.Join(cmds, sep)
	return exec.Command("sh", "-ec", full), full
}

func formatHelmCommand(h *pipeline.HelmStep, vars map[string]string) string {
	exe := quoteTool(resolveToolExe("helm", "DESKCI_HELM_EXE", vars))
	action := strings.ToLower(strings.TrimSpace(expandVars(h.Action, vars)))
	if action == "" {
		action = "upgrade"
	}

	var sb strings.Builder
	sb.WriteString(exe + " " + action)
	if action == "upgrade" {
		sb.WriteString(" --install")
	}
	if rel := expandVars(h.Release, vars); rel != "" && action != "lint" {
		sb.WriteString(fmt.Sprintf(` "%s"`, rel))
	}
	if ch := expandVars(h.Chart, vars); ch != "" {
		sb.WriteString(fmt.Sprintf(` "%s"`, ch))
	}
	if kc := expandVars(h.KubeContext, vars); kc != "" {
		sb.WriteString(fmt.Sprintf(` --kube-context "%s"`, kc))
	}
	if ns := expandVars(h.Namespace, vars); ns != "" {
		sb.WriteString(fmt.Sprintf(` --namespace "%s"`, ns))
	}
	if h.CreateNamespace && (action == "upgrade" || action == "install") {
		sb.WriteString(" --create-namespace")
	}
	for _, vf := range h.ValuesFiles {
		v := expandVars(vf, vars)
		if v != "" {
			sb.WriteString(fmt.Sprintf(` -f "%s"`, v))
		}
	}
	if len(h.Set) > 0 {
		keys := make([]string, 0, len(h.Set))
		for k := range h.Set {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			sb.WriteString(fmt.Sprintf(` --set "%s=%s"`, k, expandVars(h.Set[k], vars)))
		}
	}
	if h.Wait {
		sb.WriteString(" --wait")
	}
	if h.Atomic {
		sb.WriteString(" --atomic")
	}
	if to := expandVars(h.Timeout, vars); to != "" {
		sb.WriteString(fmt.Sprintf(` --timeout "%s"`, to))
	}
	if extra := expandVars(h.Args, vars); extra != "" {
		sb.WriteString(" " + extra)
	}
	return sb.String()
}

func formatKubectlCommand(k *pipeline.KubectlStep, vars map[string]string) string {
	exe := quoteTool(resolveToolExe("kubectl", "DESKCI_KUBECTL_EXE", vars))
	var ctxFlags string
	if kc := expandVars(k.KubeContext, vars); kc != "" {
		ctxFlags += fmt.Sprintf(` --context "%s"`, kc)
	}
	if ns := expandVars(k.Namespace, vars); ns != "" {
		ctxFlags += fmt.Sprintf(` --namespace "%s"`, ns)
	}

	action := strings.ToLower(strings.TrimSpace(expandVars(k.Action, vars)))
	if action == "" {
		if k.Secret != nil {
			action = "secret"
		} else if k.Rollout != "" {
			action = "rollout"
		} else {
			action = "apply"
		}
	}

	switch action {
	case "secret":
		if k.Secret == nil {
			return exe + ctxFlags + " get secrets"
		}
		sec := k.Secret
		st := strings.ToLower(strings.TrimSpace(expandVars(sec.Type, vars)))
		if st == "" {
			if sec.Server != "" {
				st = "docker-registry"
			} else {
				st = "generic"
			}
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf(`%s%s create secret %s "%s"`, exe, ctxFlags, st, expandVars(sec.Name, vars)))
		if st == "docker-registry" {
			if v := expandVars(sec.Server, vars); v != "" {
				sb.WriteString(fmt.Sprintf(` --docker-server="%s"`, v))
			}
			if v := expandVars(sec.Username, vars); v != "" {
				sb.WriteString(fmt.Sprintf(` --docker-username="%s"`, v))
			}
			if v := expandVars(sec.Password, vars); v != "" {
				sb.WriteString(fmt.Sprintf(` --docker-password="%s"`, v))
			}
			if v := expandVars(sec.Email, vars); v != "" {
				sb.WriteString(fmt.Sprintf(` --docker-email="%s"`, v))
			}
		} else {
			keys := make([]string, 0, len(sec.Literals))
			for key := range sec.Literals {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				sb.WriteString(fmt.Sprintf(` --from-literal="%s=%s"`, key, expandVars(sec.Literals[key], vars)))
			}
		}
		// Idempotent upsert via dry-run pipe
		sb.WriteString(fmt.Sprintf(` --dry-run=client -o yaml | %s%s apply -f -`, exe, ctxFlags))
		return sb.String()

	case "rollout":
		return fmt.Sprintf(`%s%s rollout %s`, exe, ctxFlags, expandVars(k.Rollout, vars))

	case "args":
		return fmt.Sprintf(`%s%s %s`, exe, ctxFlags, expandVars(k.Args, vars))

	default: // apply | delete
		var sb strings.Builder
		sb.WriteString(exe + ctxFlags + " " + action)
		if kus := expandVars(k.Kustomize, vars); kus != "" {
			sb.WriteString(fmt.Sprintf(` -k "%s"`, kus))
		}
		for _, f := range k.Files {
			fp := expandVars(f, vars)
			if fp != "" {
				sb.WriteString(fmt.Sprintf(` -f "%s"`, fp))
			}
		}
		if extra := expandVars(k.Args, vars); extra != "" {
			sb.WriteString(" " + extra)
		}
		return sb.String()
	}
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		return s[:idx] + " ..."
	}
	return s
}

// rewriteEphemeralNpmFiles rewrites Azure Artifacts registry URLs in package-lock.json
// and .npmrc files inside an ephemeral synced workspace to point at the run's credentialed
// npm proxy URL so `npm ci` / `npm install` work without exposing a PAT to the container.
func rewriteEphemeralNpmFiles(rootDir, upstreamRegistryURL, proxyURL string) int {
	up := strings.TrimRight(strings.TrimSpace(upstreamRegistryURL), "/")
	pr := strings.TrimRight(strings.TrimSpace(proxyURL), "/")
	if up == "" || pr == "" {
		return 0
	}
	count := 0
	_ = filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		base := strings.ToLower(filepath.Base(p))
		if base != "package-lock.json" && base != ".npmrc" {
			return nil
		}
		b, rErr := os.ReadFile(p)
		if rErr != nil {
			return nil
		}
		orig := string(b)
		updated := strings.ReplaceAll(orig, up+"/", pr+"/")
		updated = strings.ReplaceAll(updated, up, pr)
		if base == ".npmrc" {
			// Strip always-auth / _authToken lines pointing at the old registry inside the ephemeral copy
			updated = strings.ReplaceAll(updated, "always-auth=true", "always-auth=false")
		}
		if updated != orig {
			_ = os.Chmod(p, 0o644)
			if wErr := os.WriteFile(p, []byte(updated), 0o644); wErr == nil {
				count++
			}
		}
		return nil
	})
	return count
}

// writeGeneratedNuGetConfig creates a temporary run-scoped NuGet.config containing
// <clear />, deskci-run, any configured static feeds, and nuget.org.
func writeGeneratedNuGetConfig(job protocol.JobAssignment, vars map[string]string) (string, func()) {
	noop := func() {}
	type nugetFeedRef struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	}
	var feeds []nugetFeedRef
	if raw := strings.TrimSpace(vars["DESKCI_NUGET_FEEDS"]); raw != "" {
		_ = json.Unmarshal([]byte(raw), &feeds)
	}
	if len(feeds) == 0 {
		if runURL := strings.TrimSpace(vars["DESKCI_NUGET_FEED_URL"]); runURL != "" {
			feeds = []nugetFeedRef{
				{Name: "deskci-run", URL: runURL},
				{Name: "nuget.org", URL: "https://api.nuget.org/v3/index.json"},
			}
		}
	}
	if len(feeds) == 0 {
		return "", noop
	}

	dir := filepath.Join(os.TempDir(), "deskci-nuget", fmt.Sprintf("%s-%s", job.RunID, job.JobID))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", noop
	}
	allowInsecure := true
	if raw := strings.ToLower(strings.TrimSpace(vars["DESKCI_NUGET_ALLOW_INSECURE"])); raw != "" {
		allowInsecure = raw != "false" && raw != "0" && raw != "no"
	}

	var sb strings.Builder
	sb.WriteString("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n")
	sb.WriteString("<configuration>\n")
	sb.WriteString("  <packageSources>\n")
	sb.WriteString("    <clear />\n")
	for _, f := range feeds {
		if strings.TrimSpace(f.Name) == "" || strings.TrimSpace(f.URL) == "" {
			continue
		}
		u := strings.TrimSpace(f.URL)
		if allowInsecure && strings.HasPrefix(strings.ToLower(u), "http://") {
			sb.WriteString(fmt.Sprintf("    <add key=%q value=%q allowInsecureConnections=\"true\" />\n", f.Name, u))
		} else {
			sb.WriteString(fmt.Sprintf("    <add key=%q value=%q />\n", f.Name, u))
		}
	}
	sb.WriteString("  </packageSources>\n")
	sb.WriteString("</configuration>\n")

	cfgPath := filepath.Join(dir, "NuGet.config")
	if err := os.WriteFile(cfgPath, []byte(sb.String()), 0o644); err != nil {
		return "", noop
	}
	return cfgPath, func() { _ = os.RemoveAll(dir) }
}
