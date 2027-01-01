package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/akashields/deskci/internal/agent"
	"github.com/akashields/deskci/internal/broker"
	"github.com/akashields/deskci/internal/config"
	"github.com/akashields/deskci/internal/pipeline"
	"github.com/akashields/deskci/internal/protocol"
	"github.com/akashields/deskci/internal/runner"
	"github.com/akashields/deskci/internal/scheduler"
	"github.com/akashields/deskci/internal/server"
	"github.com/akashields/deskci/internal/store"
	"github.com/akashields/deskci/internal/tlscfg"
	"github.com/spf13/cobra"
)

var versionStr = "0.1.0"

func main() {
	server.Version = versionStr
	root := &cobra.Command{
		Use:     "deskci",
		Short:   "DeskCI — local distributed build orchestrator and agent runner",
		Version: versionStr,
	}

	root.AddCommand(
		newUpCmd(),
		newServerCmd(),
		newAgentCmd(),
		newBrokerCmd(),
		newRunCmd(),
		newValidateCmd(),
		newSchemaCmd(),
		newArtifactsCmd(),
		newInitConfigCmd(),
	)

	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

func newUpCmd() *cobra.Command {
	var file, pipelinesDir, workspace, dataDir, listen, publicURL string
	var wslDistro, wslBinary string
	var workers, wslSlots int
	var tags, wslPathMaps []string
	var openBrowser, autoRun bool
	var tlsOpts tlscfg.Options

	cmd := &cobra.Command{
		Use:   "up",
		Short: "Start orchestrator + local worker agent + Web UI in one command",
		RunE: func(cmd *cobra.Command, args []string) error {
			fileCfg, cleanupLogs, err := loadConfigWithLogs()
			if err != nil {
				return err
			}
			defer cleanupLogs()
			var cfgHasPaths bool
			if fileCfg != nil {
				cfgHasPaths = applyUpConfig(cmd, fileCfg, &file, &pipelinesDir, &workspace, &dataDir, &listen, &publicURL, &workers, &tags, &openBrowser, &autoRun, &wslDistro, &wslSlots, &wslBinary, &wslPathMaps)
				applyTLSConfig(cmd, fileCfg.SourceDir, fileCfg.TLS, fileCfg.Up.TLS, &tlsOpts)
				log.Printf("Loaded config from %s", fileCfg.SourcePath)
			}
			applyTLSPasswordEnv(cmd, &tlsOpts)
			tlsConfig, err := tlsOpts.Load()
			if err != nil {
				return fmt.Errorf("tls config: %w", err)
			}
			if dataDir == "" {
				dataDir = defaultDeskCIHome()
			}

			st, err := store.Open(dataDir)
			if err != nil {
				return err
			}
			defer st.Close()

			if pipelinesDir == "" && !cfgHasPaths {
				pipelinesDir = os.Getenv("DESKCI_PIPELINES_DIR")
			}
			file, pipelinesDir, workspace = initStartupPaths(cmd, st, dataDir, file, pipelinesDir, workspace, cfgHasPaths)

			serverURL := buildServerURL(listen, publicURL, tlsConfig != nil)
			eng := scheduler.NewEngine(st, serverURL, file, workspace)
			if fileCfg != nil {
				for _, nf := range fileCfg.NuGetFeeds {
					eng.RegisterStaticNuGetFeed(nf.Name, config.ResolvePath(fileCfg.SourceDir, nf.Path))
				}
			}
			if pipelinesDir != "" || file != "" || workspace != "" {
				_ = eng.UpdatePaths(pipelinesDir, file, workspace, false)
			}
			server.AutoRegisterStartupPipeline(st, eng, file, workspace)
			srv := server.New(st, eng)

			httpSrv := &http.Server{
				Addr:    listen,
				Handler: srv.Handler(),
			}

			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			go func() {
				log.Printf("DeskCI UI & API listening on %s (tls=%v | pipelines: %s | workspace: %s)", serverURL, tlsConfig != nil, eng.DefaultPipelinesDir(), eng.DefaultWorkspaceDir())
				if err := tlscfg.ServeHTTP(httpSrv, tlsConfig); err != nil && err != http.ErrServerClosed {
					log.Fatalf("server error: %v", err)
				}
			}()

			// Give HTTP listener a brief moment to bind
			time.Sleep(150 * time.Millisecond)

			ag := agent.New(agent.Config{
				ServerURL: serverURL,
				Name:      "local-worker",
				Slots:     workers,
				Tags:      tags,
			})
			go func() {
				_ = ag.Run(ctx)
			}()

			if runtime.GOOS == "windows" && strings.TrimSpace(wslDistro) != "" {
				go startWSLAgent(ctx, wslDistro, wslBinary, serverURL, wslSlots, wslPathMaps)
			}

			if openBrowser {
				openURL(serverURL)
			}

			if autoRun && file != "" {
				time.Sleep(300 * time.Millisecond)
				if _, err := eng.StartRun(scheduler.StartRunRequest{PipelineFile: file, WorkspaceDir: workspace}); err != nil {
					log.Printf("auto-run failed: %v", err)
				}
			}

			<-ctx.Done()
			log.Printf("Shutting down DeskCI...")
			shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return httpSrv.Shutdown(shutCtx)
		},
	}

	cmd.Flags().StringVarP(&file, "file", "f", "", "Path to deskci.yml pipeline file")
	cmd.Flags().StringVar(&pipelinesDir, "pipelines-dir", "", "Directory storing pipeline YAML files (default: directory of --file or workspace; env: DESKCI_PIPELINES_DIR)")
	cmd.Flags().StringVarP(&workspace, "workspace", "w", "", "Source code workspace root directory")
	cmd.Flags().StringVar(&dataDir, "data", "", "Central DeskCI home directory for SQLite DB, managed pipelines & logs (default ~/.deskci; env: DESKCI_HOME)")
	cmd.Flags().StringVar(&listen, "listen", "127.0.0.1:5050", "HTTP listen address (use 0.0.0.0:5050 for LAN agents)")
	cmd.Flags().StringVar(&publicURL, "public-url", "", "External/routable base URL advertised to remote agents and broker leases (e.g. http://vm114.corp.local:5050)")
	cmd.Flags().IntVar(&workers, "workers", 4, "Number of concurrent local worker slots")
	cmd.Flags().StringSliceVar(&tags, "tags", nil, "Additional capability tags for the local worker")
	cmd.Flags().BoolVar(&openBrowser, "open", false, "Open the Web UI in your default browser")
	cmd.Flags().BoolVar(&autoRun, "run", false, "Immediately trigger a pipeline run on startup")
	cmd.Flags().StringVar(&wslDistro, "wsl-distro", "", "Optional WSL distro (e.g. Ubuntu) to auto-start a companion Linux agent")
	cmd.Flags().IntVar(&wslSlots, "wsl-slots", 2, "Concurrent job slots for the auto-started WSL agent")
	cmd.Flags().StringVar(&wslBinary, "wsl-binary", "", "Optional path to deskci-linux-amd64 (defaults to sibling of deskci.exe)")
	cmd.Flags().StringSliceVar(&wslPathMaps, "wsl-path-map", nil, "Path maps for the auto-started WSL agent (default auto-maps C:\\=/mnt/c/)")
	addTLSFlags(cmd, &tlsOpts)
	return cmd
}

func newServerCmd() *cobra.Command {
	var file, pipelinesDir, workspace, dataDir, listen, publicURL string
	var tlsOpts tlscfg.Options

	cmd := &cobra.Command{
		Use:   "server",
		Short: "Run the standalone DeskCI orchestrator server & Web UI",
		RunE: func(cmd *cobra.Command, args []string) error {
			fileCfg, cleanupLogs, err := loadConfigWithLogs()
			if err != nil {
				return err
			}
			defer cleanupLogs()
			var cfgHasPaths bool
			if fileCfg != nil {
				cfgHasPaths = applyServerConfig(cmd, fileCfg, &file, &pipelinesDir, &workspace, &dataDir, &listen, &publicURL)
				applyTLSConfig(cmd, fileCfg.SourceDir, fileCfg.TLS, fileCfg.Server.TLS, &tlsOpts)
				log.Printf("Loaded config from %s", fileCfg.SourcePath)
			}
			applyTLSPasswordEnv(cmd, &tlsOpts)
			tlsConfig, err := tlsOpts.Load()
			if err != nil {
				return fmt.Errorf("tls config: %w", err)
			}
			if dataDir == "" {
				dataDir = defaultDeskCIHome()
			}

			st, err := store.Open(dataDir)
			if err != nil {
				return err
			}
			defer st.Close()

			if pipelinesDir == "" && !cfgHasPaths {
				pipelinesDir = os.Getenv("DESKCI_PIPELINES_DIR")
			}
			file, pipelinesDir, workspace = initStartupPaths(cmd, st, dataDir, file, pipelinesDir, workspace, cfgHasPaths)

			serverURL := buildServerURL(listen, publicURL, tlsConfig != nil)
			eng := scheduler.NewEngine(st, serverURL, file, workspace)
			if fileCfg != nil {
				for _, nf := range fileCfg.NuGetFeeds {
					eng.RegisterStaticNuGetFeed(nf.Name, config.ResolvePath(fileCfg.SourceDir, nf.Path))
				}
			}
			if pipelinesDir != "" || file != "" || workspace != "" {
				_ = eng.UpdatePaths(pipelinesDir, file, workspace, false)
			}
			server.AutoRegisterStartupPipeline(st, eng, file, workspace)
			srv := server.New(st, eng)

			httpSrv := &http.Server{Addr: listen, Handler: srv.Handler()}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			go func() {
				log.Printf("DeskCI server listening on %s (tls=%v | Web UI: %s | pipelines: %s | workspace: %s)", listen, tlsConfig != nil, serverURL, eng.DefaultPipelinesDir(), eng.DefaultWorkspaceDir())
				if err := tlscfg.ServeHTTP(httpSrv, tlsConfig); err != nil && err != http.ErrServerClosed {
					log.Fatalf("server error: %v", err)
				}
			}()

			<-ctx.Done()
			shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return httpSrv.Shutdown(shutCtx)
		},
	}

	cmd.Flags().StringVarP(&file, "file", "f", "", "Default deskci.yml pipeline file")
	cmd.Flags().StringVar(&pipelinesDir, "pipelines-dir", "", "Directory storing pipeline YAML files (default: directory of --file or workspace; env: DESKCI_PIPELINES_DIR)")
	cmd.Flags().StringVarP(&workspace, "workspace", "w", "", "Default source code workspace directory")
	cmd.Flags().StringVar(&dataDir, "data", "", "Data directory for SQLite DB & logs")
	cmd.Flags().StringVar(&listen, "listen", "0.0.0.0:5050", "HTTP listen address")
	cmd.Flags().StringVar(&publicURL, "public-url", "", "External/routable base URL advertised to remote agents and broker leases (e.g. http://vm114.corp.local:5050)")
	addTLSFlags(cmd, &tlsOpts)
	return cmd
}

func newAgentCmd() *cobra.Command {
	agentCmd := &cobra.Command{
		Use:   "agent",
		Short: "Run and manage DeskCI build agents",
	}

	var serverURL, name, brokerURL, brokerToken, controlListen, workDir string
	var slots, maxJobs int
	var maxCPU float64
	var minFreeRAMMB uint64
	var tags, pathMaps []string

	runCmd := &cobra.Command{
		Use:   "run",
		Short: "Connect an agent to a DeskCI orchestrator (or shared broker pool) and execute jobs",
		RunE: func(cmd *cobra.Command, args []string) error {
			fileCfg, cleanupLogs, err := loadConfigWithLogs()
			if err != nil {
				return err
			}
			defer cleanupLogs()
			if fileCfg != nil {
				applyAgentConfig(cmd, fileCfg, &serverURL, &name, &slots, &tags, &pathMaps, &workDir, &brokerURL, &brokerToken, &controlListen, &maxCPU, &minFreeRAMMB)
				log.Printf("Loaded config from %s", fileCfg.SourcePath)
			}
			if brokerToken == "" && !cmd.Flags().Changed("token") {
				brokerToken = os.Getenv("DESKCI_BROKER_TOKEN")
			}
			return agent.RunAsServiceIfManaged(agent.Config{
				ServerURL:     serverURL,
				Name:          name,
				Slots:         slots,
				Tags:          tags,
				PathMaps:      parsePathMaps(pathMaps),
				WorkDir:       workDir,
				BrokerURL:     brokerURL,
				Token:         brokerToken,
				ControlListen: controlListen,
				MaxCPU:        maxCPU,
				MinFreeRAMMB:  minFreeRAMMB,
				MaxJobs:       maxJobs,
			})
		},
	}

	runCmd.Flags().StringVarP(&serverURL, "server", "s", "http://127.0.0.1:5050", "Orchestrator server URL")
	runCmd.Flags().StringVar(&brokerURL, "broker", "", "Shared DeskCI broker URL to register as a pool worker (e.g. http://deskci-broker:5060)")
	runCmd.Flags().StringVar(&brokerToken, "token", "", "Shared broker auth token (fallback env: DESKCI_BROKER_TOKEN)")
	runCmd.Flags().StringVar(&controlListen, "control-listen", "127.0.0.1:5077", "Localhost control API address for pause/resume/evict")
	runCmd.Flags().Float64Var(&maxCPU, "max-cpu", 70, "Auto-pause accepting borrowed pool jobs above this CPU %")
	runCmd.Flags().Uint64Var(&minFreeRAMMB, "min-free-ram-mb", 2048, "Auto-pause accepting borrowed pool jobs below this free RAM (MB)")
	runCmd.Flags().StringVarP(&name, "name", "n", "", "Display name for this agent")
	runCmd.Flags().IntVar(&slots, "slots", 2, "Concurrent job slots on this agent")
	runCmd.Flags().StringSliceVar(&tags, "tags", nil, "Capability tags (e.g. vs2022,dotnet10,biztalk)")
	runCmd.Flags().StringSliceVar(&pathMaps, "path-map", nil, "Path prefix rewrite for WSL/Linux (e.g. C:\\TFS=/mnt/c/TFS)")
	runCmd.Flags().StringVar(&workDir, "work-dir", "", "Optional opt-in base directory for synced job workspaces (default: OS temp dir)")
	runCmd.Flags().IntVar(&maxJobs, "max-jobs", 0, "Disconnect and exit after completing N jobs (marks agent ephemeral; used by Kubernetes Job pods)")

	// Host control CLI commands (talk to local agent control API — zero-CGO tray-friendly)
	controlCall := func(method, path, body string) error {
		url := "http://" + strings.TrimPrefix(strings.TrimPrefix(controlListen, "http://"), "https://") + path
		req, err := http.NewRequest(method, url, strings.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return fmt.Errorf("cannot reach local agent control API at %s: %w", url, err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		fmt.Println(string(out))
		return nil
	}
	var pauseMinutes int
	pauseCmd := &cobra.Command{
		Use:   "pause",
		Short: "Pause sharing this machine's pool worker with remote developers",
		RunE: func(cmd *cobra.Command, args []string) error {
			return controlCall(http.MethodPost, "/pause", fmt.Sprintf(`{"minutes":%d}`, pauseMinutes))
		},
	}
	pauseCmd.Flags().IntVar(&pauseMinutes, "minutes", 60, "Auto-resume after N minutes (0 = until resumed)")
	pauseCmd.Flags().StringVar(&controlListen, "control-listen", "127.0.0.1:5077", "Local agent control API address")

	resumeCmd := &cobra.Command{
		Use:   "resume",
		Short: "Resume sharing this machine's pool worker",
		RunE: func(cmd *cobra.Command, args []string) error {
			return controlCall(http.MethodPost, "/resume", `{}`)
		},
	}
	resumeCmd.Flags().StringVar(&controlListen, "control-listen", "127.0.0.1:5077", "Local agent control API address")

	evictCmd := &cobra.Command{
		Use:   "evict",
		Short: "Immediately evict all borrowed jobs (orchestrators auto-requeue them)",
		RunE: func(cmd *cobra.Command, args []string) error {
			return controlCall(http.MethodPost, "/evict", `{}`)
		},
	}
	evictCmd.Flags().StringVar(&controlListen, "control-listen", "127.0.0.1:5077", "Local agent control API address")

	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Show local pool worker sharing status",
		RunE: func(cmd *cobra.Command, args []string) error {
			return controlCall(http.MethodGet, "/status", "")
		},
	}
	statusCmd.Flags().StringVar(&controlListen, "control-listen", "127.0.0.1:5077", "Local agent control API address")

	// Cross-platform OS service management (Windows Service / Linux systemd)
	var svcName, svcDisplay, svcWorkDir string
	var svcServerURL, svcAgentName, svcBrokerURL, svcBrokerToken, svcControlListen, svcAgentWorkDir string
	var svcSlots int
	var svcMaxCPU float64
	var svcMinFreeRAMMB uint64
	var svcTags, svcPathMaps []string
	svcCmd := &cobra.Command{
		Use:       "service <install|uninstall|start|stop|restart|status>",
		Short:     "Install or manage the DeskCI agent as a Windows Service or Linux systemd unit",
		Args:      cobra.ExactArgs(1),
		ValidArgs: []string{"install", "uninstall", "start", "stop", "restart", "status"},
		RunE: func(cmd *cobra.Command, args []string) error {
			// Load deskci.config.yml from --working-dir (or current working directory)
			// so `service install` embeds the resolved `agent run --broker ...` or `--server ...`
			// arguments into the OS service binary path.
			cfgDir := svcWorkDir
			if cfgDir == "" {
				cfgDir, _ = os.Getwd()
			}
			if cfgDir != "" {
				fileCfg, err := config.LoadFromDir(cfgDir)
				if err != nil {
					return err
				}
				if fileCfg != nil {
					applyAgentConfig(cmd, fileCfg, &svcServerURL, &svcAgentName, &svcSlots, &svcTags, &svcPathMaps, &svcAgentWorkDir, &svcBrokerURL, &svcBrokerToken, &svcControlListen, &svcMaxCPU, &svcMinFreeRAMMB)
					log.Printf("Loaded config from %s", fileCfg.SourcePath)
				}
			}
			if svcBrokerToken == "" && !cmd.Flags().Changed("token") {
				svcBrokerToken = os.Getenv("DESKCI_BROKER_TOKEN")
			}
			cfg := agent.Config{
				ServerURL:     svcServerURL,
				Name:          svcAgentName,
				Slots:         svcSlots,
				Tags:          svcTags,
				PathMaps:      parsePathMaps(svcPathMaps),
				WorkDir:       svcAgentWorkDir,
				BrokerURL:     svcBrokerURL,
				Token:         svcBrokerToken,
				ControlListen: svcControlListen,
				MaxCPU:        svcMaxCPU,
				MinFreeRAMMB:  svcMinFreeRAMMB,
			}
			msg, err := agent.ControlService(strings.ToLower(args[0]), cfg, svcName, svcDisplay, svcWorkDir)
			if err != nil {
				return err
			}
			fmt.Printf("Service %s: %s\n", svcNameOrDefault(svcName, svcAgentName), msg)
			return nil
		},
	}
	svcCmd.Flags().StringVar(&svcName, "service-name", "", "OS service name (default deskci-agent-<name>)")
	svcCmd.Flags().StringVar(&svcDisplay, "display-name", "", "OS service display name")
	svcCmd.Flags().StringVar(&svcWorkDir, "working-dir", "", "Startup/working directory for the service (loads deskci.config.yml if present)")
	svcCmd.Flags().StringVarP(&svcServerURL, "server", "s", "http://127.0.0.1:5050", "Orchestrator server URL")
	svcCmd.Flags().StringVar(&svcBrokerURL, "broker", "", "Shared DeskCI broker URL to register as a pool worker")
	svcCmd.Flags().StringVar(&svcBrokerToken, "token", "", "Shared broker auth token (fallback env: DESKCI_BROKER_TOKEN)")
	svcCmd.Flags().StringVar(&svcControlListen, "control-listen", "127.0.0.1:5077", "Localhost control API address for pause/resume/evict")
	svcCmd.Flags().Float64Var(&svcMaxCPU, "max-cpu", 70, "Auto-pause accepting borrowed pool jobs above this CPU %")
	svcCmd.Flags().Uint64Var(&svcMinFreeRAMMB, "min-free-ram-mb", 2048, "Auto-pause accepting borrowed pool jobs below this free RAM (MB)")
	svcCmd.Flags().StringVarP(&svcAgentName, "name", "n", "", "Display name for this agent")
	svcCmd.Flags().IntVar(&svcSlots, "slots", 2, "Concurrent job slots on this agent")
	svcCmd.Flags().StringSliceVar(&svcTags, "tags", nil, "Capability tags (e.g. vs2022,dotnet10,biztalk)")
	svcCmd.Flags().StringSliceVar(&svcPathMaps, "path-map", nil, "Path prefix rewrite for WSL/Linux (e.g. C:\\TFS=/mnt/c/TFS)")
	svcCmd.Flags().StringVar(&svcAgentWorkDir, "work-dir", "", "Optional opt-in base directory for synced job workspaces (default: OS temp dir)")

	agentCmd.AddCommand(runCmd, svcCmd, pauseCmd, resumeCmd, evictCmd, statusCmd)
	return agentCmd
}

func newBrokerCmd() *cobra.Command {
	var listen, token, linuxBin, winBin string
	var k8sEnabled bool
	var k8sNamespace, k8sBrokerURL, k8sTokenSecret, k8sTokenKey string
	var k8sLinuxInit, k8sWinInit, k8sLinuxImg, k8sWinImg, k8sPullSecret string
	var k8sMaxJobs, k8sTTL int
	var tlsOpts tlscfg.Options

	cmd := &cobra.Command{
		Use:   "broker",
		Short: "Run the lightweight DeskCI registration/pool broker (for sharing idle dev workers & Kubernetes Job agents)",
		RunE: func(cmd *cobra.Command, args []string) error {
			fileCfg, cleanupLogs, err := loadConfigWithLogs()
			if err != nil {
				return err
			}
			defer cleanupLogs()
			if fileCfg != nil {
				if !cmd.Flags().Changed("listen") && fileCfg.Broker.Listen != "" {
					listen = fileCfg.Broker.Listen
				}
				if !cmd.Flags().Changed("token") && fileCfg.Broker.Token != "" {
					token = fileCfg.Broker.Token
				}
				applyTLSConfig(cmd, fileCfg.SourceDir, fileCfg.TLS, fileCfg.Broker.TLS, &tlsOpts)
				log.Printf("Loaded config from %s", fileCfg.SourcePath)
			}
			applyTLSPasswordEnv(cmd, &tlsOpts)
			tlsConfig, err := tlsOpts.Load()
			if err != nil {
				return fmt.Errorf("tls config: %w", err)
			}
			if token == "" && !cmd.Flags().Changed("token") {
				token = os.Getenv("DESKCI_BROKER_TOKEN")
			}
			if !cmd.Flags().Changed("k8s-enabled") && strings.EqualFold(os.Getenv("DESKCI_K8S_ENABLED"), "true") {
				k8sEnabled = true
			}
			if k8sNamespace == "" {
				k8sNamespace = os.Getenv("DESKCI_K8S_NAMESPACE")
			}
			if linuxBin == "" {
				linuxBin = os.Getenv("DESKCI_LINUX_BINARY")
			}
			if winBin == "" {
				winBin = os.Getenv("DESKCI_WINDOWS_BINARY")
			}
			if k8sBrokerURL == "" {
				k8sBrokerURL = os.Getenv("DESKCI_K8S_BROKER_URL")
			}
			if k8sTokenSecret == "" {
				k8sTokenSecret = os.Getenv("DESKCI_K8S_BROKER_TOKEN_SECRET")
			}
			if k8sTokenKey == "" {
				k8sTokenKey = os.Getenv("DESKCI_K8S_BROKER_TOKEN_KEY")
			}
			if k8sLinuxInit == "" {
				k8sLinuxInit = os.Getenv("DESKCI_K8S_LINUX_INIT_IMAGE")
			}
			if k8sWinInit == "" {
				k8sWinInit = os.Getenv("DESKCI_K8S_WINDOWS_INIT_IMAGE")
			}
			if k8sLinuxImg == "" {
				k8sLinuxImg = os.Getenv("DESKCI_K8S_LINUX_IMAGE")
			}
			if k8sWinImg == "" {
				k8sWinImg = os.Getenv("DESKCI_K8S_WINDOWS_IMAGE")
			}
			if k8sPullSecret == "" {
				k8sPullSecret = os.Getenv("DESKCI_K8S_IMAGE_PULL_SECRET")
			}

			srv := broker.NewServer(token)
			srv.SetAgentBinaries(linuxBin, winBin)
			if k8sEnabled {
				sp, err := broker.NewK8sSpawner(broker.K8sConfig{
					Enabled:           true,
					Namespace:         k8sNamespace,
					BrokerURL:         k8sBrokerURL,
					BrokerTokenSecret: k8sTokenSecret,
					BrokerTokenKey:    k8sTokenKey,
					LinuxInitImage:    k8sLinuxInit,
					WindowsInitImage:  k8sWinInit,
					LinuxImage:        k8sLinuxImg,
					WindowsImage:      k8sWinImg,
					ImagePullSecret:   k8sPullSecret,
					MaxJobs:           k8sMaxJobs,
					TTLSeconds:        k8sTTL,
				})
				if err != nil {
					return fmt.Errorf("init k8s spawner: %w", err)
				}
				srv.SetK8sSpawner(sp)
				log.Printf("DeskCI Kubernetes Job spawner enabled (ns=%s maxJobs=%d brokerUrl=%s linuxInit=%s winInit=%s)",
					k8sNamespace, k8sMaxJobs, k8sBrokerURL, k8sLinuxInit, k8sWinInit)
			}
			scheme := "http"
			if tlsConfig != nil {
				scheme = "https"
			}
			log.Printf("DeskCI Pool Broker listening on %s://%s (tls=%v auth=%v k8s=%v)", scheme, listen, tlsConfig != nil, strings.TrimSpace(token) != "", k8sEnabled)
			brokerSrv := &http.Server{Addr: listen, Handler: srv.Handler()}
			return tlscfg.ServeHTTP(brokerSrv, tlsConfig)
		},
	}
	cmd.Flags().StringVar(&listen, "listen", "0.0.0.0:5060", "HTTP listen address")
	cmd.Flags().StringVar(&token, "token", "", "Shared pre-shared token (fallback env: DESKCI_BROKER_TOKEN)")
	cmd.Flags().StringVar(&linuxBin, "linux-binary", "", "Path to deskci-linux-amd64 served at /api/broker/agent/linux/amd64 (env: DESKCI_LINUX_BINARY)")
	cmd.Flags().StringVar(&winBin, "windows-binary", "", "Path to deskci-windows-amd64.exe served at /api/broker/agent/windows/amd64 (env: DESKCI_WINDOWS_BINARY)")
	cmd.Flags().BoolVar(&k8sEnabled, "k8s-enabled", false, "Enable spawning ephemeral Kubernetes Job agents when no idle pool worker is available (env: DESKCI_K8S_ENABLED)")
	cmd.Flags().StringVar(&k8sNamespace, "k8s-namespace", "", "Kubernetes namespace for spawned Jobs (default: broker pod namespace; env: DESKCI_K8S_NAMESPACE)")
	cmd.Flags().StringVar(&k8sBrokerURL, "k8s-broker-url", "", "In-cluster broker URL for vanilla initContainer binary downloads (e.g. http://deskci-broker.deskci.svc:5060; env: DESKCI_K8S_BROKER_URL)")
	cmd.Flags().StringVar(&k8sTokenSecret, "k8s-broker-token-secret", "", "K8s Secret name holding broker auth token for initContainer download (env: DESKCI_K8S_BROKER_TOKEN_SECRET)")
	cmd.Flags().StringVar(&k8sTokenKey, "k8s-broker-token-key", "token", "Key inside --k8s-broker-token-secret (env: DESKCI_K8S_BROKER_TOKEN_KEY)")
	cmd.Flags().StringVar(&k8sLinuxInit, "k8s-linux-init-image", "", "Init container image containing /usr/local/bin/deskci (env: DESKCI_K8S_LINUX_INIT_IMAGE)")
	cmd.Flags().StringVar(&k8sWinInit, "k8s-windows-init-image", "", "Init container image containing deskci.exe (env: DESKCI_K8S_WINDOWS_INIT_IMAGE)")
	cmd.Flags().StringVar(&k8sLinuxImg, "k8s-linux-image", "", "Stock Linux build image (default: mcr.microsoft.com/dotnet/sdk:10.0; env: DESKCI_K8S_LINUX_IMAGE)")
	cmd.Flags().StringVar(&k8sWinImg, "k8s-windows-image", "", "Stock Windows build image (default: mcr.microsoft.com/dotnet/sdk:10.0-nanoserver-ltsc2022; env: DESKCI_K8S_WINDOWS_IMAGE)")
	cmd.Flags().StringVar(&k8sPullSecret, "k8s-image-pull-secret", "", "Optional imagePullSecret name for ACR/private registries (env: DESKCI_K8S_IMAGE_PULL_SECRET)")
	cmd.Flags().IntVar(&k8sMaxJobs, "k8s-max-jobs", 10, "Max concurrent Kubernetes Jobs spawned by this broker")
	cmd.Flags().IntVar(&k8sTTL, "k8s-ttl-seconds", 120, "ttlSecondsAfterFinished for completed Kubernetes Jobs")
	addTLSFlags(cmd, &tlsOpts)
	return cmd
}

func parsePathMaps(pathMaps []string) []runner.PathMapping {
	var parsed []runner.PathMapping
	for _, pm := range pathMaps {
		parts := strings.SplitN(pm, "=", 2)
		if len(parts) == 2 {
			parsed = append(parsed, runner.PathMapping{From: parts[0], To: parts[1]})
		}
	}
	return parsed
}

func svcNameOrDefault(svcName, agentName string) string {
	if svcName != "" {
		return svcName
	}
	if agentName != "" {
		return "deskci-agent-" + agentName
	}
	return "deskci-agent"
}

func startWSLAgent(ctx context.Context, distro, binaryPath, serverURL string, slots int, pathMaps []string) {
	if slots <= 0 {
		slots = 2
	}
	if binaryPath == "" {
		if exe, err := os.Executable(); err == nil {
			cand := filepath.Join(filepath.Dir(exe), "deskci-linux-amd64")
			if _, err := os.Stat(cand); err == nil {
				binaryPath = cand
			}
		}
	}
	if binaryPath == "" {
		log.Printf("[wsl:%s] skipped: deskci-linux-amd64 not found next to deskci.exe (pass --wsl-binary)", distro)
		return
	}
	wslBin := binaryPath
	if len(wslBin) >= 2 && wslBin[1] == ':' {
		wslBin = "/mnt/" + strings.ToLower(wslBin[:1]) + strings.ReplaceAll(wslBin[2:], `\`, "/")
	}
	if len(pathMaps) == 0 {
		pathMaps = []string{`C:\=/mnt/c/`}
	}
	args := []string{"-d", distro, "--", wslBin, "agent", "run", "--server", serverURL, "--name", "wsl-" + strings.ToLower(distro), "--slots", fmt.Sprintf("%d", slots), "--tags", "linux,wsl"}
	for _, pm := range pathMaps {
		args = append(args, "--path-map", pm)
	}
	cmd := exec.CommandContext(ctx, "wsl.exe", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	log.Printf("[wsl:%s] starting companion Linux agent (%s)...", distro, wslBin)
	if err := cmd.Run(); err != nil && ctx.Err() == nil {
		log.Printf("[wsl:%s] exited: %v", distro, err)
	}
}

func newRunCmd() *cobra.Command {
	var serverURL, file, workspace string
	var targets, from, params []string
	var failFast, noCache, watch bool

	cmd := &cobra.Command{
		Use:   "run",
		Short: "Trigger a pipeline run against a running DeskCI server",
		RunE: func(cmd *cobra.Command, args []string) error {
			paramMap := parseParamFlags(params)
			body, _ := json.Marshal(scheduler.StartRunRequest{
				PipelineFile: file,
				WorkspaceDir: workspace,
				Params:       paramMap,
				Targets:      targets,
				From:         from,
				FailFast:     failFast,
				NoCache:      noCache,
			})
			resp, err := http.Post(strings.TrimRight(serverURL, "/")+"/api/runs", "application/json", bytes.NewReader(body))
			if err != nil {
				return fmt.Errorf("connect to %s: %w", serverURL, err)
			}
			defer resp.Body.Close()
			respBytes, _ := io.ReadAll(resp.Body)
			if resp.StatusCode >= 300 {
				return fmt.Errorf("server returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
			}
			var run store.RunRecord
			_ = json.Unmarshal(respBytes, &run)
			fmt.Printf("Started run %s  build=%s  pipeline=%s  jobs=%d\n", run.ID, run.BuildNumber, run.PipelineName, run.JobCounts.Total)
			fmt.Printf("Web UI: %s/runs/%s\n", strings.TrimRight(serverURL, "/"), run.ID)

			if !watch {
				return nil
			}
			return watchRun(serverURL, run.ID)
		},
	}

	cmd.Flags().StringVarP(&serverURL, "server", "s", "http://127.0.0.1:5050", "Orchestrator server URL")
	cmd.Flags().StringVarP(&file, "file", "f", "", "Pipeline file override")
	cmd.Flags().StringVarP(&workspace, "workspace", "w", "", "Workspace directory override")
	cmd.Flags().StringSliceVar(&targets, "target", nil, "Build only these target jobs/stages and their dependencies")
	cmd.Flags().StringSliceVar(&from, "from", nil, "Build starting from these jobs/stages and all downstream dependents")
	cmd.Flags().StringSliceVarP(&params, "param", "p", nil, "Parameter override (key=value)")
	cmd.Flags().BoolVar(&failFast, "fail-fast", false, "Cancel remaining jobs on first failure")
	cmd.Flags().BoolVar(&noCache, "no-cache", false, "Bypass content-hash input cache and rebuild all selected jobs")
	cmd.Flags().BoolVar(&watch, "watch", true, "Stream live job status until run finishes")
	return cmd
}

func newValidateCmd() *cobra.Command {
	var file string
	var params []string

	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Parse and validate deskci.yml includes, templates, matrices, and DAG",
		RunE: func(cmd *cobra.Command, args []string) error {
			file = resolveDefaultPipeline(file)
			if file == "" {
				return fmt.Errorf("no deskci.yml found (pass --file)")
			}
			p, err := pipeline.Load(file, parseParamFlags(params))
			if err != nil {
				return err
			}
			fmt.Printf("Pipeline valid: %s (%s)\n", p.Name, p.SourceFile)
			fmt.Printf("  Build format : %s\n", p.BuildNumberFormat)
			fmt.Printf("  Stages       : %d\n", len(p.Stages))
			fmt.Printf("  Jobs         : %d\n", len(p.Jobs))
			fmt.Printf("  Locks        : %v\n", p.Locks)
			fmt.Printf("  DAG Order    : %s\n", strings.Join(p.Order, " -> "))
			return nil
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "Path to deskci.yml")
	cmd.Flags().StringSliceVarP(&params, "param", "p", nil, "Parameter override (key=value)")
	return cmd
}

func newSchemaCmd() *cobra.Command {
	var outFile string
	cmd := &cobra.Command{
		Use:   "schema",
		Short: "Output the JSON Schema for deskci.yml (for VS Code / Rider / Visual Studio autocomplete)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if outFile != "" {
				if err := os.WriteFile(outFile, server.DeskCISchemaJSON, 0o644); err != nil {
					return err
				}
				fmt.Printf("Wrote schema to %s\n", outFile)
				return nil
			}
			_, err := os.Stdout.Write(server.DeskCISchemaJSON)
			return err
		},
	}
	cmd.Flags().StringVarP(&outFile, "out", "o", "", "Write schema to file instead of stdout")
	return cmd
}

func watchRun(serverURL, runID string) error {
	req, _ := http.NewRequest(http.MethodGet, strings.TrimRight(serverURL, "/")+"/api/events?runId="+runID, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var evt protocol.UIEvent
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &evt); err != nil {
			continue
		}
		switch evt.Type {
		case "job_updated":
			b, _ := json.Marshal(evt.Data)
			var jr store.JobRunRecord
			if json.Unmarshal(b, &jr) == nil {
				fmt.Printf("  [%-9s] %-24s (agent=%s)\n", strings.ToUpper(jr.Status), jr.JobID, jr.AgentName)
			}
		case "run_updated":
			b, _ := json.Marshal(evt.Data)
			var rr store.RunRecord
			if json.Unmarshal(b, &rr) == nil {
				if rr.Status == "succeeded" || rr.Status == "failed" || rr.Status == "cancelled" {
					fmt.Printf("\nRun %s finished: %s (succeeded=%d failed=%d skipped=%d)\n",
						rr.ID, strings.ToUpper(rr.Status), rr.JobCounts.Succeeded, rr.JobCounts.Failed, rr.JobCounts.Skipped)
					if rr.Status != "succeeded" {
						os.Exit(1)
					}
					return nil
				}
			}
		}
	}
	return sc.Err()
}

// initStartupPaths resolves (file, pipelinesDir, workspace) in priority order:
//   1. Explicit CLI flags / DESKCI_PIPELINES_DIR
//   2. Persisted settings or registered pipelines in SQLite (~/.deskci/deskci.db)
//   3. A deskci.yml sitting directly in the current working directory
//   4. Interactive first-run prompt (when running in a TTY) — never silently
//      assumes an unrelated shell directory like F:\Tools\Terminal!
func initStartupPaths(cmd *cobra.Command, st *store.Store, dataDir, file, pipelinesDir, workspace string, cfgHasPaths bool) (string, string, string) {
	explicitFile := cmd.Flags().Changed("file")
	explicitPipelines := cmd.Flags().Changed("pipelines-dir") || (!cfgHasPaths && os.Getenv("DESKCI_PIPELINES_DIR") != "")
	explicitWS := cmd.Flags().Changed("workspace")

	// Check persisted central pipelines root (defaults to ~/.deskci/pipelines)
	savedRoot, _ := st.GetSetting("pipelines_root")

	defaultManagedRoot := savedRoot
	if defaultManagedRoot == "" {
		defaultManagedRoot = filepath.Join(dataDir, "pipelines")
	}

	// If explicit flags or config-file paths were provided, resolve them cleanly
	if explicitFile || explicitPipelines || explicitWS || cfgHasPaths {
		if pipelinesDir != "" {
			pipelinesDir, _ = filepath.Abs(pipelinesDir)
			_ = os.MkdirAll(pipelinesDir, 0o755)
			if file == "" {
				for _, c := range []string{"deskci.yml", "deskci.yaml"} {
					cand := filepath.Join(pipelinesDir, c)
					if _, err := os.Stat(cand); err == nil {
						file = cand
						break
					}
				}
			} else if !filepath.IsAbs(file) {
				file = filepath.Join(pipelinesDir, file)
			}
		} else if file != "" {
			file, _ = filepath.Abs(file)
			pipelinesDir = filepath.Dir(file)
		}
		if workspace == "" && file != "" && pipelinesDir == filepath.Dir(file) {
			workspace = filepath.Dir(file)
		}
		if workspace != "" {
			workspace, _ = filepath.Abs(workspace)
		}
		if pipelinesDir == "" {
			pipelinesDir = defaultManagedRoot
		}
		return file, pipelinesDir, workspace
	}

	// If no explicit flags were passed, simply start DeskCI against its central ~/.deskci home.
	// Pipelines themselves explicitly require their workspaceDir & YAML location when created/run.
	_ = os.MkdirAll(defaultManagedRoot, 0o755)
	return "", defaultManagedRoot, ""
}

func defaultDeskCIHome() string {
	if env := strings.TrimSpace(os.Getenv("DESKCI_HOME")); env != "" {
		abs, _ := filepath.Abs(env)
		return abs
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".deskci")
	}
	wd, _ := os.Getwd()
	return filepath.Join(wd, ".deskci")
}

func loadConfigWithLogs() (*config.FileConfig, func(), error) {
	cfg, err := config.LoadFromWorkingDir()
	if err != nil {
		return nil, func() {}, err
	}
	if cfg == nil {
		return nil, func() {}, nil
	}
	cleanup, err := config.SetupLogRedirection(cfg)
	if err != nil {
		return nil, func() {}, err
	}
	return cfg, cleanup, nil
}

func applyUpConfig(
	cmd *cobra.Command,
	cfg *config.FileConfig,
	file, pipelinesDir, workspace, dataDir, listen, publicURL *string,
	workers *int,
	tags *[]string,
	openBrowser, autoRun *bool,
	wslDistro *string,
	wslSlots *int,
	wslBinary *string,
	wslPathMaps *[]string,
) bool {
	u := cfg.Up
	var hasPaths bool
	if !cmd.Flags().Changed("file") && u.File != "" {
		*file = config.ResolvePath(cfg.SourceDir, u.File)
		hasPaths = true
	}
	if !cmd.Flags().Changed("pipelines-dir") && u.PipelinesDir != "" {
		*pipelinesDir = config.ResolvePath(cfg.SourceDir, u.PipelinesDir)
		hasPaths = true
	}
	if !cmd.Flags().Changed("workspace") && u.EffectiveWorkspace() != "" {
		*workspace = config.ResolvePath(cfg.SourceDir, u.EffectiveWorkspace())
		hasPaths = true
	}
	if !cmd.Flags().Changed("data") && u.DataDir != "" {
		*dataDir = config.ResolvePath(cfg.SourceDir, u.DataDir)
	}
	if !cmd.Flags().Changed("listen") && u.Listen != "" {
		*listen = u.Listen
	}
	if !cmd.Flags().Changed("public-url") && u.PublicURL != "" {
		*publicURL = u.PublicURL
	}
	if !cmd.Flags().Changed("workers") && u.Workers != nil {
		*workers = *u.Workers
	}
	if !cmd.Flags().Changed("tags") && len(u.Tags) > 0 {
		*tags = u.Tags
	}
	if !cmd.Flags().Changed("open") && u.Open != nil {
		*openBrowser = *u.Open
	}
	if !cmd.Flags().Changed("run") && u.Run != nil {
		*autoRun = *u.Run
	}
	if !cmd.Flags().Changed("wsl-distro") && u.WSLDistro != "" {
		*wslDistro = u.WSLDistro
	}
	if !cmd.Flags().Changed("wsl-slots") && u.WSLSlots != nil {
		*wslSlots = *u.WSLSlots
	}
	if !cmd.Flags().Changed("wsl-binary") && u.WSLBinary != "" {
		*wslBinary = config.ResolvePath(cfg.SourceDir, u.WSLBinary)
	}
	if !cmd.Flags().Changed("wsl-path-map") && len(u.WSLPathMaps) > 0 {
		*wslPathMaps = u.WSLPathMaps
	}
	return hasPaths
}

func applyServerConfig(
	cmd *cobra.Command,
	cfg *config.FileConfig,
	file, pipelinesDir, workspace, dataDir, listen, publicURL *string,
) bool {
	s := cfg.Server
	var hasPaths bool
	if !cmd.Flags().Changed("file") && s.File != "" {
		*file = config.ResolvePath(cfg.SourceDir, s.File)
		hasPaths = true
	}
	if !cmd.Flags().Changed("pipelines-dir") && s.PipelinesDir != "" {
		*pipelinesDir = config.ResolvePath(cfg.SourceDir, s.PipelinesDir)
		hasPaths = true
	}
	if !cmd.Flags().Changed("workspace") && s.EffectiveWorkspace() != "" {
		*workspace = config.ResolvePath(cfg.SourceDir, s.EffectiveWorkspace())
		hasPaths = true
	}
	if !cmd.Flags().Changed("data") && s.DataDir != "" {
		*dataDir = config.ResolvePath(cfg.SourceDir, s.DataDir)
	}
	if !cmd.Flags().Changed("listen") && s.Listen != "" {
		*listen = s.Listen
	}
	if !cmd.Flags().Changed("public-url") && s.PublicURL != "" {
		*publicURL = s.PublicURL
	}
	return hasPaths
}

func applyAgentConfig(
	cmd *cobra.Command,
	cfg *config.FileConfig,
	serverURL, name *string,
	slots *int,
	tags, pathMaps *[]string,
	workDir, brokerURL, brokerToken, controlListen *string,
	maxCPU *float64,
	minFreeRAMMB *uint64,
) {
	a := cfg.Agent
	if !cmd.Flags().Changed("server") && a.Server != "" {
		*serverURL = a.Server
	}
	if !cmd.Flags().Changed("name") && a.Name != "" {
		*name = a.Name
	}
	if !cmd.Flags().Changed("slots") && a.Slots != nil {
		*slots = *a.Slots
	}
	if !cmd.Flags().Changed("tags") && len(a.Tags) > 0 {
		*tags = a.Tags
	}
	if !cmd.Flags().Changed("path-map") && len(a.PathMaps) > 0 {
		*pathMaps = a.PathMaps
	}
	if !cmd.Flags().Changed("work-dir") && a.WorkDir != "" {
		*workDir = config.ResolvePath(cfg.SourceDir, a.WorkDir)
	}
	if !cmd.Flags().Changed("broker") && a.Broker != "" {
		*brokerURL = a.Broker
	}
	if !cmd.Flags().Changed("token") && a.Token != "" {
		*brokerToken = a.Token
	}
	if !cmd.Flags().Changed("control-listen") && a.ControlListen != "" {
		*controlListen = a.ControlListen
	}
	if !cmd.Flags().Changed("max-cpu") && a.MaxCPU != nil {
		*maxCPU = *a.MaxCPU
	}
	if !cmd.Flags().Changed("min-free-ram-mb") && a.MinFreeRAMMB != nil {
		*minFreeRAMMB = *a.MinFreeRAMMB
	}
}

func resolveDefaultPipeline(file string) string {
	if file != "" {
		abs, _ := filepath.Abs(file)
		return abs
	}
	for _, candidate := range []string{"deskci.yml", "deskci.yaml"} {
		if _, err := os.Stat(candidate); err == nil {
			abs, _ := filepath.Abs(candidate)
			return abs
		}
	}
	return ""
}

func parseParamFlags(pairs []string) map[string]any {
	out := map[string]any{}
	for _, p := range pairs {
		kv := strings.SplitN(p, "=", 2)
		if len(kv) == 2 {
			val := kv[1]
			if strings.EqualFold(val, "true") {
				out[kv[0]] = true
			} else if strings.EqualFold(val, "false") {
				out[kv[0]] = false
			} else {
				out[kv[0]] = val
			}
		}
	}
	return out
}

func normalizeClientHost(listen string) string {
	if strings.HasPrefix(listen, "0.0.0.0:") {
		return "127.0.0.1:" + strings.TrimPrefix(listen, "0.0.0.0:")
	}
	if strings.HasPrefix(listen, ":") {
		return "127.0.0.1" + listen
	}
	return listen
}

func buildServerURL(listen, publicURL string, useTLS bool) string {
	if strings.TrimSpace(publicURL) != "" {
		return strings.TrimRight(strings.TrimSpace(publicURL), "/")
	}
	scheme := "http"
	if useTLS {
		scheme = "https"
	}
	return scheme + "://" + normalizeClientHost(listen)
}

func addTLSFlags(cmd *cobra.Command, opts *tlscfg.Options) {
	cmd.Flags().StringVar(&opts.CertFile, "tls-cert", "", "Path to TLS certificate (PEM .crt/.pem, or .pfx/.p12 when --tls-key is omitted)")
	cmd.Flags().StringVar(&opts.KeyFile, "tls-key", "", "Path to TLS private key (PEM .key)")
	cmd.Flags().StringVar(&opts.PFXFile, "tls-pfx", "", "Path to TLS PKCS#12 file (.pfx/.p12)")
	cmd.Flags().StringVar(&opts.PFXPassword, "tls-pfx-password", "", "Password for PFX/P12 file (fallback env: DESKCI_TLS_PFX_PASSWORD)")
	cmd.Flags().StringVar(&opts.Thumbprint, "tls-thumbprint", "", "Windows Certificate Store SHA-1 thumbprint (LocalMachine\\My or CurrentUser\\My)")
}

// applyTLSConfig merges top-level tls: with section-level tls: (section wins over top-level,
// and explicit CLI flags win over both).
func applyTLSConfig(cmd *cobra.Command, baseDir string, globalTLS, sectionTLS config.TLSConfig, opts *tlscfg.Options) {
	merge := func(src config.TLSConfig) {
		if !cmd.Flags().Changed("tls-cert") && src.CertFile != "" {
			opts.CertFile = config.ResolvePath(baseDir, src.CertFile)
		}
		if !cmd.Flags().Changed("tls-key") && src.KeyFile != "" {
			opts.KeyFile = config.ResolvePath(baseDir, src.KeyFile)
		}
		if !cmd.Flags().Changed("tls-pfx") && src.PFXFile != "" {
			opts.PFXFile = config.ResolvePath(baseDir, src.PFXFile)
		}
		if !cmd.Flags().Changed("tls-pfx-password") && src.PFXPassword != "" {
			opts.PFXPassword = src.PFXPassword
		}
		if !cmd.Flags().Changed("tls-thumbprint") && src.Thumbprint != "" {
			opts.Thumbprint = src.Thumbprint
		}
	}
	merge(globalTLS)
	merge(sectionTLS)
}

func applyTLSPasswordEnv(cmd *cobra.Command, opts *tlscfg.Options) {
	if opts.PFXPassword == "" && !cmd.Flags().Changed("tls-pfx-password") {
		opts.PFXPassword = os.Getenv("DESKCI_TLS_PFX_PASSWORD")
	}
}

func openURL(u string) {
	switch runtime.GOOS {
	case "windows":
		_ = exec.Command("cmd", "/c", "start", u).Start()
	case "darwin":
		_ = exec.Command("open", u).Start()
	default:
		_ = exec.Command("xdg-open", u).Start()
	}
}
