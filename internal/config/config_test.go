package config

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadFromDirMissing(t *testing.T) {
	dir := t.TempDir()
	cfg, err := LoadFromDir(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg != nil {
		t.Fatalf("expected nil config, got %+v", cfg)
	}
	if HasConfigFile(dir) {
		t.Fatalf("expected HasConfigFile=false")
	}
}

func TestLoadFromDirAndResolve(t *testing.T) {
	dir := t.TempDir()
	content := `
stdoutLog: logs/out.log
stderrLog: logs/err.log
agent:
  name: worker-a
  server: http://orch:5050
  slots: 4
  tags: [vs2022, dotnet10]
  broker: http://broker:5060
  token: secret-token
  maxCpu: 65
  minFreeRamMb: 4096
server:
  listen: 0.0.0.0:5055
  dataDir: ./data
broker:
  listen: 0.0.0.0:5065
  token: broker-secret
`
	if err := os.WriteFile(filepath.Join(dir, DefaultFilename), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if !HasConfigFile(dir) {
		t.Fatalf("expected HasConfigFile=true")
	}
	cfg, err := LoadFromDir(dir)
	if err != nil {
		t.Fatalf("LoadFromDir failed: %v", err)
	}
	if cfg.Agent.Name != "worker-a" || cfg.Agent.Server != "http://orch:5050" || cfg.Agent.Slots == nil || *cfg.Agent.Slots != 4 {
		t.Fatalf("unexpected agent config: %+v", cfg.Agent)
	}
	if cfg.Agent.Token != "secret-token" || cfg.Broker.Listen != "0.0.0.0:5065" || cfg.Server.Listen != "0.0.0.0:5055" {
		t.Fatalf("unexpected server/broker config: server=%+v broker=%+v", cfg.Server, cfg.Broker)
	}
	if got := ResolvePath(cfg.SourceDir, cfg.Server.DataDir); got != filepath.Join(cfg.SourceDir, "data") {
		t.Fatalf("unexpected resolved path: %s", got)
	}
	abs := filepath.Join(dir, "abs.log")
	if got := ResolvePath(cfg.SourceDir, abs); got != filepath.Clean(abs) {
		t.Fatalf("expected absolute path unchanged, got %s", got)
	}
}

func TestWorkspaceDirAlias(t *testing.T) {
	dir := t.TempDir()
	content := `
up:
  workspaceDir: C:\src\repo-up
server:
  workspaceDir: C:\src\repo-srv
`
	if err := os.WriteFile(filepath.Join(dir, DefaultFilename), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFromDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Up.EffectiveWorkspace() != `C:\src\repo-up` {
		t.Fatalf("expected up workspaceDir alias, got %q", cfg.Up.EffectiveWorkspace())
	}
	if cfg.Server.EffectiveWorkspace() != `C:\src\repo-srv` {
		t.Fatalf("expected server workspaceDir alias, got %q", cfg.Server.EffectiveWorkspace())
	}
}

func TestSetupLogRedirection(t *testing.T) {
	dir := t.TempDir()
	cfg := &FileConfig{
		SourceDir: dir,
		StdoutLog: "logs/stdout.log",
		StderrLog: "logs/stderr.log",
	}
	cleanup, err := SetupLogRedirection(cfg)
	if err != nil {
		t.Fatalf("SetupLogRedirection failed: %v", err)
	}
	_, _ = os.Stdout.WriteString("hello-stdout\n")
	log.Printf("hello-stderr")
	cleanup()

	outB, err := os.ReadFile(filepath.Join(dir, "logs", "stdout.log"))
	if err != nil || !strings.Contains(string(outB), "hello-stdout") {
		t.Fatalf("expected stdout captured, err=%v body=%q", err, string(outB))
	}
	errB, err := os.ReadFile(filepath.Join(dir, "logs", "stderr.log"))
	if err != nil || !strings.Contains(string(errB), "hello-stderr") {
		t.Fatalf("expected stderr captured, err=%v body=%q", err, string(errB))
	}
}
