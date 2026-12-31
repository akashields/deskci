package agent

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/akashields/deskci/internal/config"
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

	var args []string
	if workingDir != "" && config.HasConfigFile(workingDir) {
		// Config-driven service: read settings from deskci.config.yml in WorkingDirectory
		// so editing the file and restarting the service takes effect without reinstalling.
		args = []string{"agent", "run"}
	} else {
		args = []string{"agent", "run", "--server", cfg.ServerURL, "--slots", fmt.Sprintf("%d", cfg.Slots)}
		if cfg.Name != "" {
			args = append(args, "--name", cfg.Name)
		}
		for _, t := range cfg.Tags {
			args = append(args, "--tags", t)
		}
		for _, pm := range cfg.PathMaps {
			args = append(args, "--path-map", pm.From+"="+pm.To)
		}
		if cfg.WorkDir != "" {
			args = append(args, "--work-dir", cfg.WorkDir)
		}
	}
	svcCfg := &service.Config{
		Name:             svcName,
		DisplayName:      displayName,
		Description:      "DeskCI distributed local build agent.",
		WorkingDirectory: workingDir,
		Arguments:        args,
	}
	prg := &serviceProgram{cfg: cfg}
	return service.New(prg, svcCfg)
}

// RunAsServiceIfManaged runs the agent under the OS service manager when invoked by
// Windows SCM or systemd; otherwise runs normally with Ctrl+C signal handling.
func RunAsServiceIfManaged(cfg Config) error {
	if !service.Interactive() {
		s, err := newAgentService(cfg, "", "", "")
		if err == nil {
			return s.Run()
		}
	}
	ag := New(cfg)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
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
