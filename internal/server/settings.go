package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/akashields/deskci/internal/pipeline"
)

// Version is set by main at startup (overridable via -ldflags).
var Version = "dev"

// SettingItem describes one configuration value shown on the UI Settings page.
// Add new entries in buildSettingItems() and they render automatically.
type SettingItem struct {
	Key             string `json:"key"`
	Label           string `json:"label"`
	Description     string `json:"description"`
	Group           string `json:"group"`
	Type            string `json:"type"` // path | string
	Value           string `json:"value"`
	Editable        bool   `json:"editable"`
	RequiresRestart bool   `json:"requiresRestart"`
	Source          string `json:"source"` // saved | startup | runtime
	CLIFlag         string `json:"cliFlag,omitempty"`
	EnvVar          string `json:"envVar,omitempty"`
	Placeholder     string `json:"placeholder,omitempty"`
}

// editableSettingKeys maps UI setting keys to their persisted SQLite keys.
var editableSettingKeys = map[string]string{
	"pipelinesRoot": "pipelines_root",
	"pipelinesDir":  "pipelines_dir",
	"pipelineFile":  "pipeline_file",
	"workspaceDir":  "workspace_dir",
	"gitExe":        "git_exe",
	"devenvExe":     "devenv_exe",
	"msbuildExe":    "msbuild_exe",
	"dockerExe":     "docker_exe",
	"helmExe":       "helm_exe",
	"kubectlExe":    "kubectl_exe",
	"brokerUrl":          "broker_url",
	"brokerToken":        "broker_token",
	"nugetAllowInsecure": "nuget_allow_insecure",
	"npmRegistryUrl":     "npm_registry_url",
	"npmPat":             "npm_pat",
}

func (s *Server) registerSettingsRoutes() {
	s.mux.HandleFunc("GET /api/config", s.handleGetConfig)
	s.mux.HandleFunc("PUT /api/config", s.handleUpdateConfig)
	s.mux.HandleFunc("DELETE /api/config/{key}", s.handleResetConfig)
	s.mux.HandleFunc("POST /api/system/shutdown", s.handleShutdown)
}

func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "stopping"})
	go func() {
		time.Sleep(250 * time.Millisecond)
		os.Exit(0)
	}()
}

func (s *Server) settingSource(key string) string {
	dbKey, ok := editableSettingKeys[key]
	if !ok {
		return "runtime"
	}
	if v, _ := s.store.GetSetting(dbKey); v != "" {
		return "saved"
	}
	return "startup"
}

func (s *Server) buildSettingItems() []SettingItem {
	const storageGroup = "Pipeline Storage & Workspace"
	const gitGroup = "Source Control (Git Revision History)"
	const vsToolsGroup = "Visual Studio & MSBuild Tools"
	const toolsGroup = "Containers & Kubernetes Tools"
	const poolGroup = "Shared Worker Pool (Broker)"
	const npmGroup = "Azure Artifacts npm Proxy"
	const runtimeGroup = "Server & Runtime"

	getToolSetting := func(dbKey, envVar string) string {
		v, _ := s.store.GetSetting(dbKey)
		if v == "" {
			v = os.Getenv(envVar)
		}
		return v
	}
	devenvCfg := getToolSetting("devenv_exe", "DESKCI_DEVENV_EXE")
	msbuildCfg := getToolSetting("msbuild_exe", "DESKCI_MSBUILD_EXE")
	dockerCfg := getToolSetting("docker_exe", "DESKCI_DOCKER_EXE")
	helmCfg := getToolSetting("helm_exe", "DESKCI_HELM_EXE")
	kubectlCfg := getToolSetting("kubectl_exe", "DESKCI_KUBECTL_EXE")

	configuredGit, _ := s.store.GetSetting("git_exe")
	if configuredGit == "" {
		configuredGit = os.Getenv("DESKCI_GIT_EXE")
	}
	resolvedExe, gitVer, gitOK := s.git.ResolveGit()
	gitStatusVal := "Not detected — install Git on PATH or set a portable git.exe path above"
	if gitOK {
		gitStatusVal = fmt.Sprintf("%s (%s)", gitVer, resolvedExe)
	}

	return []SettingItem{
		{
			Key:         "pipelinesRoot",
			Label:       "Central Pipelines Storage Root",
			Description: "Parent folder where newly created and cloned pipelines store their YAML configurations automatically (defaults to ~/.deskci/pipelines). Individual pipeline source workspaces and overrides are configured per pipeline.",
			Group:       storageGroup,
			Type:        "path",
			Value:       s.engine.PipelinesStorageRoot(),
			Editable:    true,
			Source:      s.settingSource("pipelinesRoot"),
			Placeholder: `C:\Users\you\.deskci\pipelines`,
		},
		{
			Key:         "pipelinesDir",
			Label:       "Active Pipeline YAML Folder",
			Description: "Where deskci.yml, pipelines/*.yml, and templates/*.yml are stored. The Editor, Docs, and MCP file tools read and write here. Can live outside your TFVC/Git source tree.",
			Group:       storageGroup,
			Type:        "path",
			Value:       s.engine.DefaultPipelinesDir(),
			Editable:    true,
			Source:      s.settingSource("pipelinesDir"),
			CLIFlag:     "--pipelines-dir",
			EnvVar:      "DESKCI_PIPELINES_DIR",
			Placeholder: `C:\deskci-pipelines`,
		},
		{
			Key:         "pipelineFile",
			Label:       "Root Pipeline File",
			Description: "The root pipeline YAML that runs start from. A relative name resolves inside the Pipelines Storage Folder. Changing the storage folder resets this to <folder>\\deskci.yml.",
			Group:       storageGroup,
			Type:        "path",
			Value:       s.engine.DefaultPipelineFile(),
			Editable:    true,
			Source:      s.settingSource("pipelineFile"),
			CLIFlag:     "--file, -f",
			Placeholder: "deskci.yml",
		},
		{
			Key:         "workspaceDir",
			Label:       "Source Workspace Folder",
			Description: "Root of the source code that builds run against ($(Build.SourcesDirectory)). Also the folder the .NET workspace scanner inspects. Must already exist.",
			Group:       storageGroup,
			Type:        "path",
			Value:       s.engine.DefaultWorkspaceDir(),
			Editable:    true,
			Source:      s.settingSource("workspaceDir"),
			CLIFlag:     "--workspace, -w",
			Placeholder: `C:\TFS\Main`,
		},
		{
			Key:         "gitExe",
			Label:       "Git Executable Path",
			Description: "Path to git.exe used to version-control pipeline YAML edits inside ~/.deskci. Leave blank to auto-detect git from PATH or standard install folders, or enter a portable Git path.",
			Group:       gitGroup,
			Type:        "path",
			Value:       configuredGit,
			Editable:    true,
			Source:      s.settingSource("gitExe"),
			EnvVar:      "DESKCI_GIT_EXE",
			Placeholder: `Auto-detect from PATH (or e.g. D:\PortableGit\cmd\git.exe)`,
		},
		{
			Key:         "gitStatus",
			Label:       "Detected Git Status",
			Description: "Active Git binary and repository status for pipeline revision history and revert.",
			Group:       gitGroup,
			Type:        "string",
			Value:       gitStatusVal,
			Source:      "runtime",
		},
		{
			Key:         "devenvExe",
			Label:       "Visual Studio devenv.exe Path",
			Description: "Path to devenv.exe (or devenv.com) used by devenv steps to build legacy .NET Framework solutions. When devenv.exe is selected and a sibling devenv.com exists, DeskCI invokes devenv.com so build logs stream live.",
			Group:       vsToolsGroup,
			Type:        "path",
			Value:       devenvCfg,
			Editable:    true,
			Source:      s.settingSource("devenvExe"),
			EnvVar:      "DESKCI_DEVENV_EXE",
			Placeholder: `Auto-detect from PATH (or e.g. C:\Program Files\Microsoft Visual Studio\2022\Enterprise\Common7\IDE\devenv.exe)`,
		},
		{
			Key:         "msbuildExe",
			Label:       "Default MSBuild.exe Path",
			Description: "Optional default MSBuild.exe used by msbuild steps when msbuildPath is not overridden on the step. Leave blank to use msbuild on PATH.",
			Group:       vsToolsGroup,
			Type:        "path",
			Value:       msbuildCfg,
			Editable:    true,
			Source:      s.settingSource("msbuildExe"),
			EnvVar:      "DESKCI_MSBUILD_EXE",
			Placeholder: `Auto-detect from PATH (or e.g. C:\Program Files\Microsoft Visual Studio\2022\Enterprise\MSBuild\Current\Bin\MSBuild.exe)`,
		},
		{
			Key:         "dockerExe",
			Label:       "Docker Executable Path",
			Description: "Optional path to docker.exe / docker. Leave blank to auto-detect from PATH. Steps with wslDistro invoke docker inside WSL directly.",
			Group:       toolsGroup,
			Type:        "path",
			Value:       dockerCfg,
			Editable:    true,
			Source:      s.settingSource("dockerExe"),
			EnvVar:      "DESKCI_DOCKER_EXE",
			Placeholder: `Auto-detect from PATH (or e.g. C:\Program Files\Docker\Docker\resources\bin\docker.exe)`,
		},
		{
			Key:         "helmExe",
			Label:       "Helm Executable Path",
			Description: "Optional path to helm.exe / helm. Leave blank to auto-detect from PATH. Uses your local ~/.kube/config for auth.",
			Group:       toolsGroup,
			Type:        "path",
			Value:       helmCfg,
			Editable:    true,
			Source:      s.settingSource("helmExe"),
			EnvVar:      "DESKCI_HELM_EXE",
			Placeholder: `Auto-detect from PATH (or e.g. C:\tools\helm.exe)`,
		},
		{
			Key:         "kubectlExe",
			Label:       "kubectl Executable Path",
			Description: "Optional path to kubectl.exe / kubectl. Leave blank to auto-detect from PATH. Uses your local ~/.kube/config for auth.",
			Group:       toolsGroup,
			Type:        "path",
			Value:       kubectlCfg,
			Editable:    true,
			Source:      s.settingSource("kubectlExe"),
			EnvVar:      "DESKCI_KUBECTL_EXE",
			Placeholder: `Auto-detect from PATH (or e.g. C:\tools\kubectl.exe)`,
		},
		{
			Key:         "brokerUrl",
			Label:       "Pool Broker URL",
			Description: "Optional URL of a shared 'deskci broker' registration service (e.g. AKS container). Used to display and pause/resume shared developer workers in the Agents tab.",
			Group:       poolGroup,
			Type:        "string",
			Value:       getToolSetting("broker_url", "DESKCI_BROKER_URL"),
			Editable:    true,
			Source:      s.settingSource("brokerUrl"),
			EnvVar:      "DESKCI_BROKER_URL",
			Placeholder: "http://deskci-broker.internal:5060",
		},
		{
			Key:         "brokerToken",
			Label:       "Pool Broker Auth Token",
			Description: "Optional shared pre-shared token sent to the pool broker (Authorization: Bearer).",
			Group:       poolGroup,
			Type:        "string",
			Value:       getToolSetting("broker_token", "DESKCI_BROKER_TOKEN"),
			Editable:    true,
			Source:      s.settingSource("brokerToken"),
			EnvVar:      "DESKCI_BROKER_TOKEN",
			Placeholder: "Shared secret matching broker --token",
		},
		{
			Key:         "nugetAllowInsecure",
			Label:       "NuGet Allow Insecure HTTP Sources",
			Description: "Set allowInsecureConnections=\"true\" on http:// feeds inside the auto-generated per-job NuGet.config (required by NuGet 10 / .NET 10 for HTTP feeds). Accepts true/false. https:// sources are never marked insecure.",
			Group:       npmGroup,
			Type:        "string",
			Value: func() string {
				if v := getToolSetting("nuget_allow_insecure", "DESKCI_NUGET_ALLOW_INSECURE"); v != "" {
					return v
				}
				return "true"
			}(),
			Editable:    true,
			Source:      s.settingSource("nugetAllowInsecure"),
			EnvVar:      "DESKCI_NUGET_ALLOW_INSECURE",
			Placeholder: "true",
		},
		{
			Key:         "npmRegistryUrl",
			Label:       "Azure Artifacts npm Registry URL",
			Description: "Upstream npm registry URL proxied at /api/runs/{runId}/npm/ for Linux/Windows containers.",
			Group:       npmGroup,
			Type:        "string",
			Value:       getToolSetting("npm_registry_url", "DESKCI_AZURE_NPM_REGISTRY"),
			Editable:    true,
			Source:      s.settingSource("npmRegistryUrl"),
			EnvVar:      "DESKCI_AZURE_NPM_REGISTRY",
			Placeholder: DefaultAzureNpmRegistry,
		},
		{
			Key:         "npmPat",
			Label:       "Azure Artifacts npm PAT",
			Description: "Read-only Packaging PAT kept strictly on the orchestrator (never sent to containers or logged). Displayed masked.",
			Group:       npmGroup,
			Type:        "string",
			Value:       func() string {
				if getToolSetting("npm_pat", "DESKCI_AZURE_NPM_PAT") != "" {
					return "••••••••"
				}
				return ""
			}(),
			Editable:    true,
			Source:      s.settingSource("npmPat"),
			EnvVar:      "DESKCI_AZURE_NPM_PAT",
			Placeholder: "Azure DevOps PAT (Packaging: Read)",
		},
		{
			Key:             "dataDir",
			Label:           "Runtime Data Folder",
			Description:     "SQLite database (run history, build revisions, saved settings), job logs, and uploaded artifacts. Set at startup only.",
			Group:           runtimeGroup,
			Type:            "path",
			Value:           s.store.DataDir(),
			RequiresRestart: true,
			Source:          "startup",
			CLIFlag:         "--data",
		},
		{
			Key:             "serverUrl",
			Label:           "Server URL",
			Description:     "Address agents, the CLI, and MCP clients use to reach this server. Set at startup only.",
			Group:           runtimeGroup,
			Type:            "string",
			Value:           s.engine.ServerURL(),
			RequiresRestart: true,
			Source:          "startup",
			CLIFlag:         "--listen",
		},
		{
			Key:         "version",
			Label:       "DeskCI Version",
			Description: "Version of the running deskci binary.",
			Group:       runtimeGroup,
			Type:        "string",
			Value:       Version,
			Source:      "runtime",
		},
		{
			Key:         "platform",
			Label:       "Server Platform",
			Description: "Operating system and architecture of the orchestrator process.",
			Group:       runtimeGroup,
			Type:        "string",
			Value:       runtime.GOOS + "/" + runtime.GOARCH,
			Source:      "runtime",
		},
	}
}

func (s *Server) pipelineValidationSummary() map[string]any {
	rf := s.engine.DefaultPipelineFile()
	if rf == "" {
		return map[string]any{"valid": false, "error": "no root pipeline file is configured"}
	}
	if _, err := os.Stat(rf); err != nil {
		return map[string]any{"valid": false, "error": fmt.Sprintf("root pipeline file not found: %s", rf)}
	}
	p, err := pipeline.Load(rf, nil)
	if err != nil {
		return map[string]any{"valid": false, "error": err.Error()}
	}
	return map[string]any{
		"valid":        true,
		"pipelineName": p.Name,
		"stages":       len(p.Stages),
		"jobs":         len(p.Jobs),
	}
}

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"items":      s.buildSettingItems(),
		"validation": s.pipelineValidationSummary(),
	})
}

func (s *Server) handleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Values map[string]string `json:"values"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	for k := range body.Values {
		if _, ok := editableSettingKeys[k]; !ok {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("setting %q is read-only or unknown", k))
			return
		}
	}
	// Never overwrite the saved PAT with the masked display placeholder.
	if body.Values["npmPat"] == "••••••••" {
		delete(body.Values, "npmPat")
	}

	pRoot := strings.TrimSpace(body.Values["pipelinesRoot"])
	pDir := strings.TrimSpace(body.Values["pipelinesDir"])
	pFile := strings.TrimSpace(body.Values["pipelineFile"])
	ws := strings.TrimSpace(body.Values["workspaceDir"])

	if pRoot != "" {
		if err := os.MkdirAll(pRoot, 0o755); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("cannot create central pipelines root: %v", err))
			return
		}
		_ = s.store.SetSetting("pipelines_root", pRoot)
		s.git.SetRootDir(computeGitRoot(s.store.DataDir(), pRoot))
		s.git.EnsureBaseline()
	}

	if pDir != "" {
		if err := os.MkdirAll(pDir, 0o755); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("cannot create pipelines folder: %v", err))
			return
		}
	}
	if ws != "" {
		info, err := os.Stat(ws)
		if err != nil || !info.IsDir() {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("workspace folder does not exist: %s", ws))
			return
		}
	}
	if gitExe, hasGit := body.Values["gitExe"]; hasGit {
		trimmed := strings.TrimSpace(gitExe)
		if trimmed == "" {
			_ = s.store.DeleteSetting("git_exe")
		} else {
			if out, err := exec.Command(trimmed, "--version").Output(); err != nil {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid git executable %q: %v", trimmed, err))
				return
			} else if !strings.Contains(strings.ToLower(string(out)), "git version") {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("%q did not report a valid git version", trimmed))
				return
			}
			_ = s.store.SetSetting("git_exe", trimmed)
			s.git.EnsureBaseline()
		}
	}
	for uiKey, dbKey := range map[string]string{
		"devenvExe":  "devenv_exe",
		"msbuildExe": "msbuild_exe",
		"dockerExe":  "docker_exe",
		"helmExe":     "helm_exe",
		"kubectlExe":  "kubectl_exe",
		"brokerUrl":   "broker_url",
		"brokerToken": "broker_token",
	} {
		if raw, has := body.Values[uiKey]; has {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				_ = s.store.DeleteSetting(dbKey)
			} else {
				_ = s.store.SetSetting(dbKey, trimmed)
			}
		}
	}

	if err := s.engine.UpdatePaths(pDir, pFile, ws, true); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.handleGetConfig(w, r)
}

// handleResetConfig clears a saved override so the startup value (CLI flag,
// environment variable, or default) is used again on the next restart.
func (s *Server) handleResetConfig(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	dbKey, ok := editableSettingKeys[key]
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("setting %q is read-only or unknown", key))
		return
	}
	if err := s.store.DeleteSetting(dbKey); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if key == "pipelinesRoot" {
		s.git.SetRootDir(computeGitRoot(s.store.DataDir(), s.engine.PipelinesStorageRoot()))
		s.git.EnsureBaseline()
	}
	s.handleGetConfig(w, r)
}
