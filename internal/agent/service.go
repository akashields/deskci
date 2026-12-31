package agent

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/kardianos/service"
)

type serviceProgram struct {
	cfg    Config
	cancel context.CancelFunc
	done   chan struct{}
}

func (p *serviceProgram) Start(s service.Service) error {
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	p.done = make(chan struct{})
	if strings.TrimSpace(p.cfg.BrokerURL) != "" {
		pw := NewPoolWorker(PoolConfig{
			BrokerURL:     p.cfg.BrokerURL,
			Token:         p.cfg.Token,
			ControlListen: p.cfg.ControlListen,
			Name:          p.cfg.Name,
			Slots:         p.cfg.Slots,
			Tags:          p.cfg.Tags,
			WorkDir:       p.cfg.WorkDir,
			MaxCPU:        p.cfg.MaxCPU,
			MinFreeRAMMB:  p.cfg.MinFreeRAMMB,
		})
		go func() {
			defer close(p.done)
			_ = pw.Run(ctx)
		}()
		return nil
	}
	ag := New(p.cfg)
	go func() {
		defer close(p.done)
		_ = ag.Run(ctx)
	}()
	return nil
}

func (p *serviceProgram) Stop(s service.Service) error {
	if p.cancel != nil {
		p.cancel()
	}
	if p.done != nil {
		<-p.done
	}
	return nil
}

// BuildServiceArgs builds the explicit CLI arguments stored in the OS service binary path.
// When BrokerURL is set, it always emits `agent run --broker ...` (never bare `agent run`).
func BuildServiceArgs(cfg Config) []string {
	slots := cfg.Slots
	if slots <= 0 {
		slots = 1
	}
	if strings.TrimSpace(cfg.BrokerURL) != "" {
		args := []string{"agent", "run", "--broker", cfg.BrokerURL}
		if cfg.Token != "" {
			args = append(args, "--token", cfg.Token)
		}
		if cfg.Name != "" {
			args = append(args, "--name", cfg.Name)
		}
		args = append(args, "--slots", fmt.Sprintf("%d", slots))
		if len(cfg.Tags) > 0 {
			args = append(args, "--tags", strings.Join(cfg.Tags, ","))
		}
		if cfg.WorkDir != "" {
			args = append(args, "--work-dir", cfg.WorkDir)
		}
		if cfg.ControlListen != "" && cfg.ControlListen != "127.0.0.1:5077" {
			args = append(args, "--control-listen", cfg.ControlListen)
		}
		if cfg.MaxCPU > 0 {
			args = append(args, "--max-cpu", fmt.Sprintf("%g", cfg.MaxCPU))
		}
		if cfg.MinFreeRAMMB > 0 {
			args = append(args, "--min-free-ram-mb", fmt.Sprintf("%d", cfg.MinFreeRAMMB))
		}
		return args
	}

	args := []string{"agent", "run", "--server", cfg.ServerURL}
	if cfg.Name != "" {
		args = append(args, "--name", cfg.Name)
	}
	args = append(args, "--slots", fmt.Sprintf("%d", slots))
	if len(cfg.Tags) > 0 {
		args = append(args, "--tags", strings.Join(cfg.Tags, ","))
	}
	for _, pm := range cfg.PathMaps {
		args = append(args, "--path-map", pm.From+"="+pm.To)
	}
	if cfg.WorkDir != "" {
		args = append(args, "--work-dir", cfg.WorkDir)
	}
	return args
}

func newAgentService(cfg Config, svcName, displayName, workingDir string) (service.Service, error) {
	if svcName == "" {
		if cfg.Name != "" {
			svcName = "deskci-agent-" + cfg.Name
		} else {
			svcName = "deskci-agent"
		}
	}
	if displayName == "" {
		displayName = "DeskCI Build Agent (" + svcName + ")"
	}
	if workingDir != "" {
		if abs, err := filepath.Abs(workingDir); err == nil {
			workingDir = abs
		}
	}

	desc := "DeskCI distributed local build agent."
	if strings.TrimSpace(cfg.BrokerURL) != "" {
		desc = "DeskCI shared broker pool worker agent."
	}
	svcCfg := &service.Config{
		Name:             svcName,
		DisplayName:      displayName,
		Description:      desc,
		WorkingDirectory: workingDir,
		Arguments:        BuildServiceArgs(cfg),
	}
	prg := &serviceProgram{cfg: cfg}
	return service.New(prg, svcCfg)
}

// RunAsServiceIfManaged runs the agent (or shared broker pool worker when BrokerURL is set)
// under the OS service manager when invoked by Windows SCM or systemd; otherwise runs
// normally with Ctrl+C signal handling.
func RunAsServiceIfManaged(cfg Config) error {
	if !service.Interactive() {
		s, err := newAgentService(cfg, "", "", "")
		if err == nil {
			return s.Run()
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if strings.TrimSpace(cfg.BrokerURL) != "" {
		pw := NewPoolWorker(PoolConfig{
			BrokerURL:     cfg.BrokerURL,
			Token:         cfg.Token,
			ControlListen: cfg.ControlListen,
			Name:          cfg.Name,
			Slots:         cfg.Slots,
			Tags:          cfg.Tags,
			WorkDir:       cfg.WorkDir,
			MaxCPU:        cfg.MaxCPU,
			MinFreeRAMMB:  cfg.MinFreeRAMMB,
		})
		return pw.Run(ctx)
	}
	ag := New(cfg)
	return ag.Run(ctx)
}

// ControlService performs install, uninstall, start, stop, or status on the OS service.
func ControlService(action string, cfg Config, svcName, displayName, workingDir string) (string, error) {
	s, err := newAgentService(cfg, svcName, displayName, workingDir)
	if err != nil {
		return "", err
	}
	switch action {
	case "status":
		st, err := s.Status()
		if err != nil {
			return "unknown", err
		}
		switch st {
		case service.StatusRunning:
			return "running", nil
		case service.StatusStopped:
			return "stopped", nil
		default:
			return "unknown", nil
		}
	case "install", "uninstall", "start", "stop", "restart":
		if err := service.Control(s, action); err != nil {
			return "", err
		}
		return action + " ok", nil
	default:
		return "", fmt.Errorf("unknown service action %q (expected install|uninstall|start|stop|restart|status)", action)
	}
}
