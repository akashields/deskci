package runner

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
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

	vars := make(map[string]string, len(job.Variables)+4)
	for k, v := range job.Variables {
		vars[k] = v
	}
	vars["DeskCI.Workspace"] = wsDir
	vars["Build.SourcesDirectory"] = wsDir
	vars["DeskCI.ArtifactsDir"] = artDir
	vars["System.ArtifactsDirectory"] = artDir

	outputs := make(map[string]string)
	var seqCounter atomic.Int64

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

		cb.OnStepUpdate(protocol.StepUpdatePayload{
			RunID: job.RunID, JobID: job.JobID, StepIndex: i, Status: "running", Timestamp: time.Now().UTC(),
		})

		stepCtx := ctx
		var stepCancel context.CancelFunc
		if step.TimeoutMinutes > 0 {
			stepCtx, stepCancel = context.WithTimeout(ctx, time.Duration(step.TimeoutMinutes)*time.Minute)
		}

		exitCode, stepErr := runSingleStep(stepCtx, job, i, step, wsDir, artDir, vars, outputs, emitLog, cb)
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

	cmd, cmdDesc, err := buildExecCommand(step, workDir, vars)
	if err != nil {
		emitLog(stepIdx, "stderr", err.Error())
		return 1, err
	}

	emitLog(stepIdx, "system", fmt.Sprintf("▶ %s  [cwd: %s]", cmdDesc, workDir))

	// Build environment: inherited OS env + run/job vars + step env
	env := os.Environ()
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
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			line := sc.Text()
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
					continue
				}
			}

			if iss, ok := DetectCompilerIssue(line, step.Name); ok && cb.OnIssue != nil {
				cb.OnIssue(protocol.IssuePayload{RunID: job.RunID, JobID: job.JobID, Issue: *iss})
			}
			emitLog(stepIdx, stream, line)
		}
	}

	wg.Add(2)
	go consume(stdoutPipe, "stdout")
	go consume(stderrPipe, "stderr")
	wg.Wait()

	waitErr := cmd.Wait()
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
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return 1, err
	}
	if len(matches) == 0 {
		emitLog(stepIdx, "system", fmt.Sprintf("publish(%s): no files matched %s", name, pattern))
		return 0, nil
	}

	uploaded := 0
	for _, m := range matches {
		info, err := os.Stat(m)
		if err != nil || info.IsDir() {
			continue
		}
		baseName := filepath.Base(m)
		// If file is already inside local artDir, skip copying; otherwise upload to server artifact store
		if sameDir(filepath.Dir(m), artDir) && (name == "default" || name == "nupkg") {
			emitLog(stepIdx, "system", fmt.Sprintf("publish(%s): %s already in local artifacts dir", name, baseName))
			uploaded++
			continue
		}
		if job.ServerURL != "" {
			f, err := os.Open(m)
			if err != nil {
				return 1, err
			}
			url := fmt.Sprintf("%s/api/runs/%s/artifacts/%s/%s", strings.TrimRight(job.ServerURL, "/"), job.RunID, name, baseName)
			req, _ := http.NewRequestWithContext(ctx, http.MethodPut, url, f)
			resp, err := http.DefaultClient.Do(req)
			f.Close()
			if err != nil {
				return 1, fmt.Errorf("upload artifact %s: %w", baseName, err)
			}
			resp.Body.Close()
			if resp.StatusCode >= 300 {
				return 1, fmt.Errorf("upload artifact %s: HTTP %d", baseName, resp.StatusCode)
			}
			emitLog(stepIdx, "system", fmt.Sprintf("publish(%s): uploaded %s (%d bytes)", name, baseName, info.Size()))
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
	emitLog(stepIdx, "system", fmt.Sprintf("download(%s): ready at %s", name, dest))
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

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		return s[:idx] + " ..."
	}
	return s
}
