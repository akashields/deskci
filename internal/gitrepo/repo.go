package gitrepo

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

type CommitInfo struct {
	SHA       string    `json:"sha"`
	ShortSHA  string    `json:"shortSha"`
	Author    string    `json:"author"`
	Timestamp time.Time `json:"timestamp"`
	Message   string    `json:"message"`
	Files     []string  `json:"files"`
	Pipelines []string  `json:"pipelines"` // Slugs extracted from pipelines/<slug>/...
}

type CommitDetail struct {
	Commit CommitInfo `json:"commit"`
	Diff   string     `json:"diff"`
}

// Manager coordinates serialized git operations inside the central ~/.deskci directory.
type Manager struct {
	mu      sync.Mutex
	rootDir string
	getExe  func() string // returns configured git_exe setting (or "")
}

func NewManager(rootDir string, getConfiguredExe func() string) *Manager {
	abs, _ := filepath.Abs(rootDir)
	return &Manager{
		rootDir: abs,
		getExe:  getConfiguredExe,
	}
}

func (m *Manager) RootDir() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rootDir
}

// SetRootDir switches the active Git repository root (e.g. when the user
// moves Central Pipelines Storage Root outside ~/.deskci). Only one repo root
// is active at a time.
func (m *Manager) SetRootDir(dir string) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	abs, err := filepath.Abs(strings.TrimSpace(dir))
	if err != nil {
		return
	}
	m.mu.Lock()
	m.rootDir = abs
	m.mu.Unlock()
}

// ResolveGit locates a working git executable using the configured path first,
// falling back to PATH and common Windows Git installations.
func (m *Manager) ResolveGit() (exePath string, version string, ok bool) {
	var candidates []string
	if m.getExe != nil {
		if custom := strings.TrimSpace(m.getExe()); custom != "" {
			candidates = append(candidates, custom)
		}
	}
	if p, err := exec.LookPath("git"); err == nil {
		candidates = append(candidates, p)
	}
	if runtime.GOOS == "windows" {
		candidates = append(candidates,
			`C:\Program Files\Git\cmd\git.exe`,
			`C:\Program Files\Git\bin\git.exe`,
		)
		if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
			candidates = append(candidates, filepath.Join(localApp, `Programs\Git\cmd\git.exe`))
		}
	}

	for _, c := range candidates {
		out, err := exec.Command(c, "--version").Output()
		if err == nil {
			return c, strings.TrimSpace(string(out)), true
		}
	}
	return "", "", false
}

// RelScope returns the git-relative slash path if targetDir is inside rootDir.
func (m *Manager) RelScope(targetDir string) (string, bool) {
	if strings.TrimSpace(targetDir) == "" {
		return "", false
	}
	tAbs, err := filepath.Abs(targetDir)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(m.rootDir, tAbs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", false
	}
	if rel == "." {
		return "", true
	}
	return filepath.ToSlash(rel), true
}

func (m *Manager) ensureRepoLocked(exe string) error {
	if err := os.MkdirAll(m.rootDir, 0o755); err != nil {
		return err
	}
	gitignorePath := filepath.Join(m.rootDir, ".gitignore")
	const ignoreContent = "# DeskCI runtime state (only YAML pipelines are tracked)\n*.db\n*.db-shm\n*.db-wal\n/logs/\n/artifacts/\n*.tmp\n"
	if _, err := os.Stat(gitignorePath); os.IsNotExist(err) {
		_ = os.WriteFile(gitignorePath, []byte(ignoreContent), 0o644)
	}

	gitDir := filepath.Join(m.rootDir, ".git")
	if _, err := os.Stat(gitDir); os.IsNotExist(err) {
		if _, err := m.runGitLocked(exe, "init", "-b", "main"); err != nil {
			// Fallback for older git versions without -b
			if _, err2 := m.runGitLocked(exe, "init"); err2 != nil {
				return fmt.Errorf("git init: %w", err2)
			}
		}
		// Commit .gitignore as initial root commit so subsequent scoped commits keep their own messages
		_, _, _ = m.commitLocked(exe, "Initialize DeskCI pipeline repository", ".gitignore")
	}
	return nil
}

// EnsureBaseline initializes the repo if needed and commits any uncommitted baseline files.
func (m *Manager) EnsureBaseline() {
	m.mu.Lock()
	defer m.mu.Unlock()
	exe, _, ok := m.ResolveGit()
	if !ok {
		return
	}
	if err := m.ensureRepoLocked(exe); err == nil {
		_, _, _ = m.commitLocked(exe, "Baseline pipeline configuration snapshot", "")
	}
}

// Commit stages changes (scoped to relScope or entire repo) and creates a commit if anything changed.
func (m *Manager) Commit(message, targetDir string) (sha string, committed bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	exe, _, ok := m.ResolveGit()
	if !ok {
		return "", false, nil // Gracefully no-op when git is not installed
	}
	if err := m.ensureRepoLocked(exe); err != nil {
		return "", false, err
	}

	scope := ""
	if targetDir != "" {
		rel, inside := m.RelScope(targetDir)
		if !inside {
			// Target directory lives outside ~/.deskci — nothing to commit in ~/.deskci
			return "", false, nil
		}
		scope = rel
	}
	return m.commitLocked(exe, message, scope)
}

func (m *Manager) commitLocked(exe, message, relScope string) (string, bool, error) {
	if strings.TrimSpace(message) == "" {
		message = "Update pipeline configuration"
	}
	_, _ = m.runGitLocked(exe, "add", ".gitignore")
	if relScope != "" {
		if _, err := m.runGitLocked(exe, "add", "-A", "--", relScope); err != nil {
			return "", false, err
		}
	} else {
		if _, err := m.runGitLocked(exe, "add", "-A"); err != nil {
			return "", false, err
		}
	}

	status, err := m.runGitLocked(exe, "status", "--porcelain")
	if err != nil {
		return "", false, err
	}
	if strings.TrimSpace(status) == "" {
		return "", false, nil
	}

	args := m.withAuthorFallbackLocked(exe, "commit", "-m", strings.TrimSpace(message))
	if _, err := m.runGitLocked(exe, args...); err != nil {
		return "", false, err
	}
	sha, _ := m.runGitLocked(exe, "rev-parse", "--short", "HEAD")
	return strings.TrimSpace(sha), true, nil
}

// ListCommits returns recent commits optionally filtered to a specific pipeline directory.
func (m *Manager) ListCommits(targetDir string, limit int) ([]CommitInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	exe, _, ok := m.ResolveGit()
	if !ok {
		return []CommitInfo{}, nil
	}
	if err := m.ensureRepoLocked(exe); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}

	// Check if repository has at least one commit
	if _, err := m.runGitLocked(exe, "rev-parse", "--verify", "HEAD"); err != nil {
		return []CommitInfo{}, nil
	}

	const marker = "__DESKCI_COMMIT__"
	args := []string{
		"log",
		"-n", strconv.Itoa(limit),
		"--date=iso-strict",
		"--pretty=format:" + marker + "%H\x1f%h\x1f%an\x1f%ad\x1f%s",
		"--name-only",
	}
	if targetDir != "" {
		rel, inside := m.RelScope(targetDir)
		if !inside {
			return []CommitInfo{}, nil
		}
		if rel != "" {
			args = append(args, "--", rel)
		}
	}

	out, err := m.runGitLocked(exe, args...)
	if err != nil {
		return nil, err
	}
	return parseGitLog(out, marker), nil
}

// GetCommitDetail returns the metadata and unified diff for a specific commit SHA.
func (m *Manager) GetCommitDetail(sha, targetDir string) (*CommitDetail, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	exe, _, ok := m.ResolveGit()
	if !ok {
		return nil, fmt.Errorf("git executable not found")
	}
	if err := m.ensureRepoLocked(exe); err != nil {
		return nil, err
	}

	const marker = "__DESKCI_COMMIT__"
	metaOut, err := m.runGitLocked(exe, "show", "-s", "--date=iso-strict",
		"--pretty=format:"+marker+"%H\x1f%h\x1f%an\x1f%ad\x1f%s", sha)
	if err != nil {
		return nil, fmt.Errorf("commit %s not found: %w", sha, err)
	}
	parsed := parseGitLog(metaOut, marker)
	var info CommitInfo
	if len(parsed) > 0 {
		info = parsed[0]
	}

	filesOut, _ := m.runGitLocked(exe, "diff-tree", "--no-commit-id", "--name-only", "-r", "--root", sha)
	for _, line := range strings.Split(strings.TrimSpace(filesOut), "\n") {
		f := strings.TrimSpace(line)
		if f != "" {
			info.Files = append(info.Files, f)
		}
	}
	info.Pipelines = extractPipelineSlugs(info.Files)

	diffArgs := []string{"show", "--format=", "--unified=4", sha}
	if targetDir != "" {
		if rel, inside := m.RelScope(targetDir); inside && rel != "" {
			diffArgs = append(diffArgs, "--", rel)
		}
	}
	diffOut, err := m.runGitLocked(exe, diffArgs...)
	if err != nil {
		return nil, err
	}

	return &CommitDetail{
		Commit: info,
		Diff:   diffOut,
	}, nil
}

// RestoreToCommit safely restores targetDir (or pipelines/ if empty) to match targetSHA
// and records the restoration as a new forward commit so no history is lost.
func (m *Manager) RestoreToCommit(targetSHA, targetDir, message string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	exe, _, ok := m.ResolveGit()
	if !ok {
		return "", fmt.Errorf("git executable not found")
	}
	if err := m.ensureRepoLocked(exe); err != nil {
		return "", err
	}

	scope := "pipelines"
	if targetDir != "" {
		rel, inside := m.RelScope(targetDir)
		if !inside {
			return "", fmt.Errorf("pipeline folder lives outside ~/.deskci and is not managed by DeskCI Git")
		}
		if rel != "" {
			scope = rel
		}
	}

	// Remove current tracked/untracked YAML files inside scope so files added after targetSHA are also cleaned up
	absScope := filepath.Join(m.rootDir, filepath.FromSlash(scope))
	_ = os.RemoveAll(absScope)

	// Checkout exact tree state from targetSHA
	if _, err := m.runGitLocked(exe, "checkout", targetSHA, "--", scope); err != nil {
		// Restore HEAD if targetSHA didn't contain scope
		_, _ = m.runGitLocked(exe, "checkout", "HEAD", "--", scope)
		return "", fmt.Errorf("restore from %s failed: %w", targetSHA, err)
	}

	if strings.TrimSpace(message) == "" {
		short := targetSHA
		if len(short) > 7 {
			short = short[:7]
		}
		message = fmt.Sprintf("Restore %s to snapshot %s", scope, short)
	}
	newSHA, committed, err := m.commitLocked(exe, message, scope)
	if err != nil {
		return "", err
	}
	if !committed {
		return "", fmt.Errorf("files already match snapshot %s (no changes to restore)", targetSHA)
	}
	return newSHA, nil
}

// RevertCommit undoes a single commit via `git revert --no-commit` as a new forward commit.
// If a conflict occurs with newer edits, it aborts cleanly and reports an actionable message.
func (m *Manager) RevertCommit(targetSHA, message string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	exe, _, ok := m.ResolveGit()
	if !ok {
		return "", fmt.Errorf("git executable not found")
	}
	if err := m.ensureRepoLocked(exe); err != nil {
		return "", err
	}

	if _, err := m.runGitLocked(exe, "revert", "--no-commit", targetSHA); err != nil {
		_, _ = m.runGitLocked(exe, "revert", "--abort")
		_, _ = m.runGitLocked(exe, "reset", "--hard", "HEAD")
		return "", fmt.Errorf("cannot cleanly undo commit %s because newer edits modified the same lines; use 'Restore to This Snapshot' instead", shortSHA(targetSHA))
	}

	if strings.TrimSpace(message) == "" {
		subj, _ := m.runGitLocked(exe, "log", "-1", "--format=%s", targetSHA)
		message = fmt.Sprintf("Revert %q (%s)", strings.TrimSpace(subj), shortSHA(targetSHA))
	}
	newSHA, committed, err := m.commitLocked(exe, message, "")
	if err != nil {
		return "", err
	}
	if !committed {
		return "", fmt.Errorf("reverting %s produced no file changes", shortSHA(targetSHA))
	}
	return newSHA, nil
}

func (m *Manager) withAuthorFallbackLocked(exe string, subArgs ...string) []string {
	name, _ := m.runGitLocked(exe, "config", "user.name")
	email, _ := m.runGitLocked(exe, "config", "user.email")
	var prefix []string
	if strings.TrimSpace(name) == "" {
		prefix = append(prefix, "-c", "user.name=DeskCI Local")
	}
	if strings.TrimSpace(email) == "" {
		prefix = append(prefix, "-c", "user.email=deskci@local")
	}
	return append(prefix, subArgs...)
}

func (m *Manager) runGitLocked(exe string, args ...string) (string, error) {
	fullArgs := append([]string{"-c", "core.autocrlf=false"}, args...)
	cmd := exec.Command(exe, fullArgs...)
	cmd.Dir = m.rootDir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		errText := strings.TrimSpace(stderr.String())
		if errText == "" {
			errText = strings.TrimSpace(stdout.String())
		}
		return "", fmt.Errorf("%v: %s", err, errText)
	}
	return stdout.String(), nil
}

func parseGitLog(raw, marker string) []CommitInfo {
	chunks := strings.Split(raw, marker)
	var out []CommitInfo
	for _, chunk := range chunks {
		chunk = strings.TrimSpace(chunk)
		if chunk == "" {
			continue
		}
		lines := strings.Split(chunk, "\n")
		header := strings.SplitN(strings.TrimSpace(lines[0]), "\x1f", 5)
		if len(header) < 5 {
			continue
		}
		ts, _ := time.Parse(time.RFC3339, header[3])
		var files []string
		for _, l := range lines[1:] {
			f := strings.TrimSpace(l)
			if f != "" {
				files = append(files, f)
			}
		}
		if files == nil {
			files = []string{}
		}
		out = append(out, CommitInfo{
			SHA:       header[0],
			ShortSHA:  header[1],
			Author:    header[2],
			Timestamp: ts,
			Message:   header[4],
			Files:     files,
			Pipelines: extractPipelineSlugs(files),
		})
	}
	if out == nil {
		out = []CommitInfo{}
	}
	return out
}

func extractPipelineSlugs(files []string) []string {
	seen := map[string]bool{}
	var slugs []string
	for _, f := range files {
		norm := filepath.ToSlash(f)
		var slug string
		if strings.HasPrefix(norm, "pipelines/") {
			rest := strings.TrimPrefix(norm, "pipelines/")
			parts := strings.SplitN(rest, "/", 2)
			slug = parts[0]
		} else if !strings.HasPrefix(norm, ".") && strings.Contains(norm, "/") {
			// Custom pipelinesRoot repo layout: <slug>/deskci.yml
			parts := strings.SplitN(norm, "/", 2)
			slug = parts[0]
		}
		if slug != "" && !seen[slug] {
			seen[slug] = true
			slugs = append(slugs, slug)
		}
	}
	if slugs == nil {
		slugs = []string{}
	}
	return slugs
}

func shortSHA(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}
