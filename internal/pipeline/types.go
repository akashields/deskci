package pipeline

// RawPipeline is the YAML representation of an deskci.yml file (or included fragment).
type RawPipeline struct {
	Name              string            `yaml:"name"`
	BuildNumberFormat string            `yaml:"buildNumberFormat"`
	ArtifactsDir      string            `yaml:"artifactsDir"`
	Parameters        []ParameterSpec   `yaml:"parameters"`
	Variables         map[string]string `yaml:"variables"`
	Locks             map[string]int    `yaml:"locks"`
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
	Cake       *CakeStep    `yaml:"cake,omitempty" json:"cake,omitempty"`
	Publish    *ArtifactStep `yaml:"publish,omitempty" json:"publish,omitempty"`
	Download   *ArtifactStep `yaml:"download,omitempty" json:"download,omitempty"`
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
	case s.Publish != nil:
		return "publish"
	case s.Download != nil:
		return "download"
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
	WorkingDirectory string            `json:"workingDirectory,omitempty"`
	TimeoutMinutes   int               `json:"timeoutMinutes,omitempty"`
	ContinueOnError  bool              `json:"continueOnError,omitempty"`
	Variables        map[string]string `json:"variables,omitempty"`
	Steps            []StepSpec        `json:"steps"`
}
