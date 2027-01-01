package pipeline

// NuGetFeedSpec declares a static folder of .nupkg files exposed as a read-only NuGet V3 feed.
type NuGetFeedSpec struct {
	Name string `yaml:"name" json:"name"`
	Path string `yaml:"path" json:"path"`
}

// RawPipeline is the YAML representation of an deskci.yml file (or included fragment).
type RawPipeline struct {
	Name              string            `yaml:"name"`
	BuildNumberFormat string            `yaml:"buildNumberFormat"`
	ArtifactsDir      string            `yaml:"artifactsDir"`
	Parameters        []ParameterSpec   `yaml:"parameters"`
	Variables         map[string]string `yaml:"variables"`
	Locks             map[string]int    `yaml:"locks"`
	Tools             StringList        `yaml:"tools"`
	NuGetFeeds        []NuGetFeedSpec   `yaml:"nugetFeeds"`
	Include           []string          `yaml:"include"`
	Stages            []RawStage        `yaml:"stages"`
}

// ParameterSpec defines a typed parameter that can be overridden per run.
type ParameterSpec struct {
	Name        string   `yaml:"name" json:"name"`
	DisplayName string   `yaml:"displayName,omitempty" json:"displayName,omitempty"`
	Type        string   `yaml:"type" json:"type"` // string | boolean | number
	Default     any      `yaml:"default" json:"default"`
	Values      []string `yaml:"values,omitempty" json:"values,omitempty"`
}

type RawStage struct {
	Stage       string      `yaml:"stage"`
	DisplayName string      `yaml:"displayName"`
	DependsOn   StringList  `yaml:"dependsOn"`
	Condition   string      `yaml:"condition"`
	Variables   map[string]string `yaml:"variables"`
	Jobs        []RawJobRef `yaml:"jobs"`
}

// RawJobRef can be either a concrete job definition OR a template (+ optional matrix) reference.
type RawJobRef struct {
	// Direct job fields
	Job              string            `yaml:"job"`
	DisplayName      string            `yaml:"displayName"`
	DependsOn        StringList        `yaml:"dependsOn"`
	Condition        string            `yaml:"condition"`
	Locks            StringList        `yaml:"locks"`
	Demands          StringList        `yaml:"demands"`
	Inputs           StringList        `yaml:"inputs"`
	Sources          string            `yaml:"sources"`   // local (default) | pre-synced | sync
	SyncPaths        StringList        `yaml:"syncPaths"` // Optional relative folders/globs when sources: sync
	Tools            StringList        `yaml:"tools"`
	WorkingDirectory string            `yaml:"workingDirectory"`
	TimeoutMinutes   int               `yaml:"timeoutMinutes"`
	ContinueOnError  bool              `yaml:"continueOnError"`
	Variables        map[string]string `yaml:"variables"`
	Steps            []StepSpec        `yaml:"steps"`

	// Template invocation fields
	Template string         `yaml:"template"`
	With     map[string]any `yaml:"with"`
}

// StepSpec describes one executable step inside a job.
type StepSpec struct {
	Name             string            `yaml:"name" json:"name"`
	Condition        string            `yaml:"condition,omitempty" json:"condition,omitempty"`
	WorkingDirectory string            `yaml:"workingDirectory,omitempty" json:"workingDirectory,omitempty"`
	Env              map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
	ContinueOnError  bool              `yaml:"continueOnError,omitempty" json:"continueOnError,omitempty"`
	TimeoutMinutes   int               `yaml:"timeoutMinutes,omitempty" json:"timeoutMinutes,omitempty"`

	// Command shorthands (exactly one should be set)
	Pwsh       string       `yaml:"pwsh,omitempty" json:"pwsh,omitempty"`
	PowerShell string       `yaml:"powershell,omitempty" json:"powershell,omitempty"`
	Cmd        string       `yaml:"cmd,omitempty" json:"cmd,omitempty"`
	Bash       string       `yaml:"bash,omitempty" json:"bash,omitempty"`
	Script     string       `yaml:"script,omitempty" json:"script,omitempty"`
	Cake       *CakeStep     `yaml:"cake,omitempty" json:"cake,omitempty"`
	MSBuild    *MSBuildStep  `yaml:"msbuild,omitempty" json:"msbuild,omitempty"`
	Devenv     *DevenvStep   `yaml:"devenv,omitempty" json:"devenv,omitempty"`
	Docker     *DockerStep   `yaml:"docker,omitempty" json:"docker,omitempty"`
	Helm       *HelmStep     `yaml:"helm,omitempty" json:"helm,omitempty"`
	Kubectl    *KubectlStep  `yaml:"kubectl,omitempty" json:"kubectl,omitempty"`
	Publish    *ArtifactStep `yaml:"publish,omitempty" json:"publish,omitempty"`
	Download   *ArtifactStep `yaml:"download,omitempty" json:"download,omitempty"`
	Tool       *ToolStep     `yaml:"tool,omitempty" json:"tool,omitempty"`
	Copy       *CopyStep     `yaml:"copy,omitempty" json:"copy,omitempty"`
	Archive    *ArchiveStep  `yaml:"archive,omitempty" json:"archive,omitempty"`
}

// ToolStep prepends a directory (e.g. a freshly built tool or custom SDK folder)
// to PATH for all subsequent steps in the current job (like ##vso[task.prependpath]).
type ToolStep struct {
	Path string `yaml:"path" json:"path"`
}

// CopyStep copies or moves files matching a glob/directory across platforms.
type CopyStep struct {
	Source      string `yaml:"source" json:"source"`
	Target      string `yaml:"target" json:"target"`
	Move        bool   `yaml:"move,omitempty" json:"move,omitempty"`
	Flatten     bool   `yaml:"flatten,omitempty" json:"flatten,omitempty"`
	CleanTarget bool   `yaml:"cleanTarget,omitempty" json:"cleanTarget,omitempty"`
	Overwrite   *bool  `yaml:"overwrite,omitempty" json:"overwrite,omitempty"` // default true
}

// ArchiveStep creates a .zip archive from a folder or file glob using pure Go archive/zip.
type ArchiveStep struct {
	Source            string `yaml:"source" json:"source"`
	Destination       string `yaml:"destination" json:"destination"`
	IncludeRootFolder bool   `yaml:"includeRootFolder,omitempty" json:"includeRootFolder,omitempty"`
	ReplaceExisting   *bool  `yaml:"replaceExisting,omitempty" json:"replaceExisting,omitempty"` // default true
}

type DockerStep struct {
	Action     string            `yaml:"action,omitempty" json:"action,omitempty"`         // build (default) | push
	Dockerfile string            `yaml:"dockerfile,omitempty" json:"dockerfile,omitempty"` // e.g. src/MyApi/Dockerfile
	Context    string            `yaml:"context,omitempty" json:"context,omitempty"`       // e.g. . or publish/MyApi
	Tags       StringList        `yaml:"tags,omitempty" json:"tags,omitempty"`             // e.g. [myacr.azurecr.io/api:$(Build.BuildNumber)]
	BuildArgs  map[string]string `yaml:"buildArgs,omitempty" json:"buildArgs,omitempty"`
	Target     string            `yaml:"target,omitempty" json:"target,omitempty"`
	NoCache    bool              `yaml:"noCache,omitempty" json:"noCache,omitempty"`
	Push       bool              `yaml:"push,omitempty" json:"push,omitempty"`             // Also push tags after build
	WSLDistro  string            `yaml:"wslDistro,omitempty" json:"wslDistro,omitempty"`   // Optional: run via 'wsl -d <distro>' from Windows
	Args       string            `yaml:"args,omitempty" json:"args,omitempty"`
}

type HelmStep struct {
	Action          string            `yaml:"action,omitempty" json:"action,omitempty"`                   // upgrade (default) | install | template | lint | uninstall
	Release         string            `yaml:"release,omitempty" json:"release,omitempty"`
	Chart           string            `yaml:"chart,omitempty" json:"chart,omitempty"`
	Namespace       string            `yaml:"namespace,omitempty" json:"namespace,omitempty"`
	CreateNamespace bool              `yaml:"createNamespace,omitempty" json:"createNamespace,omitempty"`
	KubeContext     string            `yaml:"kubeContext,omitempty" json:"kubeContext,omitempty"`         // Guardrail: passed as --kube-context
	ValuesFiles     StringList        `yaml:"valuesFiles,omitempty" json:"valuesFiles,omitempty"`
	Set             map[string]string `yaml:"set,omitempty" json:"set,omitempty"`
	Wait            bool              `yaml:"wait,omitempty" json:"wait,omitempty"`
	Atomic          bool              `yaml:"atomic,omitempty" json:"atomic,omitempty"`
	Timeout         string            `yaml:"timeout,omitempty" json:"timeout,omitempty"`                 // e.g. 5m
	Args            string            `yaml:"args,omitempty" json:"args,omitempty"`
}

type KubectlStep struct {
	Action      string            `yaml:"action,omitempty" json:"action,omitempty"`           // apply (default) | delete | rollout | secret | args
	Namespace   string            `yaml:"namespace,omitempty" json:"namespace,omitempty"`
	KubeContext string            `yaml:"kubeContext,omitempty" json:"kubeContext,omitempty"` // Guardrail: passed as --context
	Files       StringList        `yaml:"files,omitempty" json:"files,omitempty"`             // For apply/delete -f
	Kustomize   string            `yaml:"kustomize,omitempty" json:"kustomize,omitempty"`     // For apply/delete -k <dir>
	Rollout     string            `yaml:"rollout,omitempty" json:"rollout,omitempty"`         // e.g. "restart deployment/billing-api"
	Secret      *K8sSecretSpec    `yaml:"secret,omitempty" json:"secret,omitempty"`           // Idempotent docker-registry or generic secret apply
	Args        string            `yaml:"args,omitempty" json:"args,omitempty"`
}

type K8sSecretSpec struct {
	Name        string            `yaml:"name" json:"name"`
	Type        string            `yaml:"type,omitempty" json:"type,omitempty"` // docker-registry | generic
	Server      string            `yaml:"server,omitempty" json:"server,omitempty"`
	Username    string            `yaml:"username,omitempty" json:"username,omitempty"`
	Password    string            `yaml:"password,omitempty" json:"password,omitempty"`
	Email       string            `yaml:"email,omitempty" json:"email,omitempty"`
	Literals    map[string]string `yaml:"literals,omitempty" json:"literals,omitempty"`
}

type CakeStep struct {
	Project       string `yaml:"project,omitempty" json:"project,omitempty"`             // Cake.Sdk .csproj (uses dotnet run --project ... --)
	Script        string `yaml:"script,omitempty" json:"script,omitempty"`               // Classic .cake or .NET 10 file-based .cs script
	Target        string `yaml:"target" json:"target"`
	Exclusive     bool   `yaml:"exclusive,omitempty" json:"exclusive,omitempty"`
	NoBuild       bool   `yaml:"noBuild,omitempty" json:"noBuild,omitempty"`             // Pass --no-build with Cake.Sdk project (recommended for parallel slots)
	Configuration string `yaml:"configuration,omitempty" json:"configuration,omitempty"` // Optional -c Release/Debug for Cake.Sdk project
	Args          string `yaml:"args,omitempty" json:"args,omitempty"`
	Command       string `yaml:"command,omitempty" json:"command,omitempty"`             // Optional raw command override
}

// MSBuildStep invokes MSBuild on a solution, project, or MSBuild script.
// Supports a step-level msbuildPath override so different steps can target different MSBuild versions.
type MSBuildStep struct {
	Project       string            `yaml:"project,omitempty" json:"project,omitempty"`             // .sln, .slnx, .csproj, .vbproj, .msbuildproj, or script
	Targets       StringList        `yaml:"targets,omitempty" json:"targets,omitempty"`             // e.g. [Restore, Build]
	Configuration string            `yaml:"configuration,omitempty" json:"configuration,omitempty"` // e.g. Release | Debug
	Platform      string            `yaml:"platform,omitempty" json:"platform,omitempty"`           // e.g. Any CPU | x64 | x86
	Properties    map[string]string `yaml:"properties,omitempty" json:"properties,omitempty"`       // Emitted as -p:Key="Value"
	MSBuildPath   string            `yaml:"msbuildPath,omitempty" json:"msbuildPath,omitempty"`     // Step-level MSBuild.exe override (blank = setting/PATH)
	Args          string            `yaml:"args,omitempty" json:"args,omitempty"`
}

// DevenvStep invokes Visual Studio devenv.com / devenv.exe to build legacy .NET Framework solutions or projects.
type DevenvStep struct {
	Solution      string `yaml:"solution" json:"solution"`                               // .sln, .slnx, .csproj, .vbproj
	Action        string `yaml:"action,omitempty" json:"action,omitempty"`               // build (default) | rebuild | clean | deploy
	Configuration string `yaml:"configuration,omitempty" json:"configuration,omitempty"` // e.g. Release or "Release|Any CPU"
	Project       string `yaml:"project,omitempty" json:"project,omitempty"`             // Optional /Project <name>
	Out           string `yaml:"out,omitempty" json:"out,omitempty"`                     // Optional /Out <logFile>
	DevenvPath    string `yaml:"devenvPath,omitempty" json:"devenvPath,omitempty"`       // Optional step-level devenv.exe / devenv.com override
	Args          string `yaml:"args,omitempty" json:"args,omitempty"`
}

type ArtifactStep struct {
	Name string `yaml:"name" json:"name"`
	Path string `yaml:"path" json:"path"`
}

// Kind returns the normalized step type.
func (s StepSpec) Kind() string {
	switch {
	case s.Pwsh != "":
		return "pwsh"
	case s.PowerShell != "":
		return "powershell"
	case s.Cmd != "":
		return "cmd"
	case s.Bash != "":
		return "bash"
	case s.Script != "":
		return "script"
	case s.Cake != nil:
		return "cake"
	case s.MSBuild != nil:
		return "msbuild"
	case s.Devenv != nil:
		return "devenv"
	case s.Docker != nil:
		return "docker"
	case s.Helm != nil:
		return "helm"
	case s.Kubectl != nil:
		return "kubectl"
	case s.Publish != nil:
		return "publish"
	case s.Download != nil:
		return "download"
	case s.Tool != nil:
		return "tool"
	case s.Copy != nil:
		return "copy"
	case s.Archive != nil:
		return "archive"
	default:
		return "script"
	}
}

// StringList allows a YAML field to be specified as either a single string or a list of strings.
type StringList []string

func (s *StringList) UnmarshalYAML(unmarshal func(any) error) error {
	var single string
	if err := unmarshal(&single); err == nil {
		if single != "" {
			*s = []string{single}
		} else {
			*s = nil
		}
		return nil
	}
	var list []string
	if err := unmarshal(&list); err != nil {
		return err
	}
	*s = list
	return nil
}

// Pipeline is the fully expanded, validated DAG ready for scheduling.
type Pipeline struct {
	Name              string            `json:"name"`
	SourceFile        string            `json:"sourceFile"`
	BuildNumberFormat string            `json:"buildNumberFormat"`
	ArtifactsDir      string            `json:"artifactsDir"`
	Parameters        []ParameterSpec   `json:"parameters"`
	ResolvedParams    map[string]any    `json:"resolvedParams"`
	Variables         map[string]string `json:"variables"`
	Locks             map[string]int    `json:"locks"`
	ToolPaths         []string          `json:"tools,omitempty"`
	NuGetFeeds        []NuGetFeedSpec   `json:"nugetFeeds,omitempty"`
	Stages            []Stage           `json:"stages"`
	Jobs              map[string]*Job   `json:"jobs"`
	Order             []string          `json:"order"` // Topological order of job IDs
}

type Stage struct {
	ID          string            `json:"id"`
	DisplayName string            `json:"displayName"`
	DependsOn   []string          `json:"dependsOn"`
	Condition   string            `json:"condition,omitempty"`
	Variables   map[string]string `json:"variables,omitempty"`
	JobIDs      []string          `json:"jobIds"`
}

type Job struct {
	ID               string            `json:"id"`
	StageID          string            `json:"stageId"`
	DisplayName      string            `json:"displayName"`
	ExplicitDeps     []string          `json:"explicitDeps,omitempty"`
	DependsOn        []string          `json:"dependsOn"` // Effective DAG dependencies
	Condition        string            `json:"condition,omitempty"`
	Locks            []string          `json:"locks,omitempty"`
	Demands          []string          `json:"demands,omitempty"`
	Inputs           []string          `json:"inputs,omitempty"`
	Sources          string            `json:"sources,omitempty"`
	SyncPaths        []string          `json:"syncPaths,omitempty"`
	ToolPaths        []string          `json:"tools,omitempty"`
	WorkingDirectory string            `json:"workingDirectory,omitempty"`
	TimeoutMinutes   int               `json:"timeoutMinutes,omitempty"`
	ContinueOnError  bool              `json:"continueOnError,omitempty"`
	Variables        map[string]string `json:"variables,omitempty"`
	Steps            []StepSpec        `json:"steps"`
}
