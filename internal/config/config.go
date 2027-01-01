package config

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	// DefaultFilename is the convention-based startup configuration file name.
	DefaultFilename = "deskci.config.yml"
	altFilename     = "deskci.config.yaml"
)

// FileConfig represents deskci.config.yml loaded from the working (startup) directory.
// Precedence: explicit CLI flags > deskci.config.yml > environment variables > built-in defaults.
type FileConfig struct {
	StdoutLog  string          `yaml:"stdoutLog"`
	StderrLog  string          `yaml:"stderrLog"`
	TLS        TLSConfig       `yaml:"tls"`
	NuGetFeeds []NuGetFeedCfg  `yaml:"nugetFeeds"`
	Agent      AgentConfig     `yaml:"agent"`
	Server    ServerConfig `yaml:"server"`
	Up        UpConfig     `yaml:"up"`
	Broker    BrokerConfig `yaml:"broker"`

	SourceDir  string `yaml:"-"`
	SourcePath string `yaml:"-"`
}

// NuGetFeedCfg declares a global persistent read-only static NuGet V3 feed in deskci.config.yml.
type NuGetFeedCfg struct {
	Name string `yaml:"name"`
	Path string `yaml:"path"`
}

// TLSConfig configures optional HTTPS termination (PEM, PFX/P12, or Windows cert thumbprint).
type TLSConfig struct {
	CertFile    string `yaml:"certFile"`
	KeyFile     string `yaml:"keyFile"`
	PFXFile     string `yaml:"pfxFile"`
	PFXPassword string `yaml:"pfxPassword"`
	Thumbprint  string `yaml:"thumbprint"`
}

type AgentConfig struct {
	Server        string   `yaml:"server"`
	Name          string   `yaml:"name"`
	Slots         *int     `yaml:"slots"`
	Tags          []string `yaml:"tags"`
	PathMaps      []string `yaml:"pathMaps"`
	WorkDir       string   `yaml:"workDir"`
	Broker        string   `yaml:"broker"`
	Token         string   `yaml:"token"`
	ControlListen string   `yaml:"controlListen"`
	MaxCPU        *float64 `yaml:"maxCpu"`
	MinFreeRAMMB  *uint64  `yaml:"minFreeRamMb"`
}

type ServerConfig struct {
	Listen       string    `yaml:"listen"`
	PublicURL    string    `yaml:"publicUrl"`
	DataDir      string    `yaml:"dataDir"`
	PipelinesDir string    `yaml:"pipelinesDir"`
	Workspace    string    `yaml:"workspace"`
	WorkspaceDir string    `yaml:"workspaceDir"` // Alias for workspace
	File         string    `yaml:"file"`
	TLS          TLSConfig `yaml:"tls"`
}

func (c ServerConfig) EffectiveWorkspace() string {
	if strings.TrimSpace(c.WorkspaceDir) != "" {
		return c.WorkspaceDir
	}
	return c.Workspace
}

type UpConfig struct {
	Listen       string    `yaml:"listen"`
	PublicURL    string    `yaml:"publicUrl"`
	DataDir      string    `yaml:"dataDir"`
	PipelinesDir string    `yaml:"pipelinesDir"`
	Workspace    string    `yaml:"workspace"`
	WorkspaceDir string    `yaml:"workspaceDir"` // Alias for workspace
	File         string    `yaml:"file"`
	Workers      *int      `yaml:"workers"`
	Tags         []string  `yaml:"tags"`
	Open         *bool     `yaml:"open"`
	Run          *bool     `yaml:"run"`
	WSLDistro    string    `yaml:"wslDistro"`
	WSLSlots     *int      `yaml:"wslSlots"`
	WSLBinary    string    `yaml:"wslBinary"`
	WSLPathMaps  []string  `yaml:"wslPathMaps"`
	TLS          TLSConfig `yaml:"tls"`
}

func (c UpConfig) EffectiveWorkspace() string {
	if strings.TrimSpace(c.WorkspaceDir) != "" {
		return c.WorkspaceDir
	}
	return c.Workspace
}

type BrokerConfig struct {
	Listen string    `yaml:"listen"`
	Token  string    `yaml:"token"`
	TLS    TLSConfig `yaml:"tls"`
}

// LoadFromWorkingDir looks for deskci.config.yml (or deskci.config.yaml) in the current
// working directory. Returns (nil, nil) if neither file exists.
func LoadFromWorkingDir() (*FileConfig, error) {
	wd, err := os.Getwd()
	if err != nil {
		return nil, nil
	}
	return LoadFromDir(wd)
}

// LoadFromDir looks for deskci.config.yml (or deskci.config.yaml) in dir.
// Returns (nil, nil) if neither file exists.
func LoadFromDir(dir string) (*FileConfig, error) {
	for _, name := range []string{DefaultFilename, altFilename} {
		cand := filepath.Join(dir, name)
		data, err := os.ReadFile(cand)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("read %s: %w", cand, err)
		}
		var cfg FileConfig
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return nil, fmt.Errorf("parse %s: %w", cand, err)
		}
		abs, err := filepath.Abs(cand)
		if err != nil {
			abs = cand
		}
		cfg.SourcePath = abs
		cfg.SourceDir = filepath.Dir(abs)
		return &cfg, nil
	}
	return nil, nil
}

// ResolvePath resolves p relative to baseDir if p is non-empty and not absolute.
func ResolvePath(baseDir, p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	if baseDir == "" {
		return filepath.Clean(p)
	}
	return filepath.Join(baseDir, p)
}

// HasConfigFile reports whether dir contains deskci.config.yml or deskci.config.yaml.
func HasConfigFile(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	for _, name := range []string{DefaultFilename, altFilename} {
		if st, err := os.Stat(filepath.Join(dir, name)); err == nil && !st.IsDir() {
			return true
		}
	}
	return false
}

// SetupLogRedirection opens configured stdoutLog / stderrLog files in append mode and
// redirects os.Stdout, os.Stderr, and the default Go logger.
func SetupLogRedirection(cfg *FileConfig) (func(), error) {
	noop := func() {}
	if cfg == nil {
		return noop, nil
	}
	outPath := ResolvePath(cfg.SourceDir, cfg.StdoutLog)
	errPath := ResolvePath(cfg.SourceDir, cfg.StderrLog)
	if outPath == "" && errPath == "" {
		return noop, nil
	}

	origStdout := os.Stdout
	origStderr := os.Stderr
	origLogOut := log.Writer()

	var opened []*os.File
	closeAll := func() {
		os.Stdout = origStdout
		os.Stderr = origStderr
		log.SetOutput(origLogOut)
		for _, f := range opened {
			_ = f.Close()
		}
	}

	openAppend := func(path string) (*os.File, error) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("create log dir for %s: %w", path, err)
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return nil, fmt.Errorf("open log file %s: %w", path, err)
		}
		return f, nil
	}

	var outFile, errFile *os.File
	var err error
	if outPath != "" {
		outFile, err = openAppend(outPath)
		if err != nil {
			closeAll()
			return noop, err
		}
		opened = append(opened, outFile)
		os.Stdout = outFile
	}
	if errPath != "" {
		if outFile != nil && filepath.Clean(errPath) == filepath.Clean(outPath) {
			errFile = outFile
		} else {
			errFile, err = openAppend(errPath)
			if err != nil {
				closeAll()
				return noop, err
			}
			opened = append(opened, errFile)
		}
		os.Stderr = errFile
	}

	if errFile != nil {
		log.SetOutput(errFile)
	} else if outFile != nil {
		log.SetOutput(outFile)
	}
	return closeAll, nil
}
