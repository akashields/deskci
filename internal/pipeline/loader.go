package pipeline

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

var paramExprRe = regexp.MustCompile(`\$\{\{\s*(?:parameters\.)?([A-Za-z0-9_.-]+)\s*\}\}`)

// Load parses a root deskci.yml file, processes modular includes, expands templates/matrices,
// applies parameter overrides, and validates the resulting DAG.
func Load(filePath string, paramOverrides map[string]any) (*Pipeline, error) {
	return LoadWithOverrides(filePath, paramOverrides, nil)
}

// LoadWithOverrides behaves like Load but substitutes in-memory file contents for any
// absolute file paths present in fileOverrides (used for live unsaved editor validation).
func LoadWithOverrides(filePath string, paramOverrides map[string]any, fileOverrides map[string][]byte) (*Pipeline, error) {
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		return nil, fmt.Errorf("resolve pipeline path: %w", err)
	}

	normOverrides := make(map[string][]byte, len(fileOverrides))
	for k, v := range fileOverrides {
		if ak, err := filepath.Abs(k); err == nil {
			normOverrides[strings.ToLower(filepath.Clean(ak))] = v
		}
	}
	readFile := func(p string) ([]byte, error) {
		if data, ok := normOverrides[strings.ToLower(filepath.Clean(p))]; ok {
			return data, nil
		}
		return os.ReadFile(p)
	}

	merged, err := loadWithIncludes(absPath, map[string]bool{}, readFile)
	if err != nil {
		return nil, err
	}

	// Resolve parameters (defaults + overrides)
	resolvedParams := make(map[string]any, len(merged.Parameters))
	for _, p := range merged.Parameters {
		resolvedParams[p.Name] = p.Default
	}
	for k, v := range paramOverrides {
		if v != nil {
			resolvedParams[k] = v
		}
	}

	// Validate enum values if specified
	for _, p := range merged.Parameters {
		val := resolvedParams[p.Name]
		if len(p.Values) > 0 && val != nil {
			s := fmt.Sprint(val)
			found := false
			for _, allowed := range p.Values {
				if s == allowed {
					found = true
					break
				}
			}
			if !found {
				return nil, fmt.Errorf("parameter %q value %q not in allowed values %v", p.Name, s, p.Values)
			}
		}
	}

	p := &Pipeline{
		Name:              merged.Name,
		SourceFile:        absPath,
		BuildNumberFormat: merged.BuildNumberFormat,
		ArtifactsDir:      merged.ArtifactsDir,
		Parameters:        merged.Parameters,
		ResolvedParams:    resolvedParams,
		Variables:         cloneStringMap(merged.Variables),
		Locks:             make(map[string]int, len(merged.Locks)),
		ToolPaths:         cleanNonEmpty(substituteSlice(merged.Tools, resolvedParams)),
		NuGetFeeds:        append([]NuGetFeedSpec(nil), merged.NuGetFeeds...),
		Jobs:              make(map[string]*Job),
	}
	if p.Name == "" {
		p.Name = strings.TrimSuffix(filepath.Base(absPath), filepath.Ext(absPath))
	}
	if p.BuildNumberFormat == "" {
		p.BuildNumberFormat = "$(Date:yyyyMMdd).$(Rev:r)"
	}
	if p.ArtifactsDir == "" {
		p.ArtifactsDir = "artifacts"
	}

	for lockName, capVal := range merged.Locks {
		if capVal <= 0 {
			return nil, fmt.Errorf("lock %q capacity must be > 0 (got %d)", lockName, capVal)
		}
		p.Locks[lockName] = capVal
	}

	// Expand stages & jobs (including templates/matrices)
	baseDir := filepath.Dir(absPath)
	stageIndex := map[string]int{}

	for _, rs := range merged.Stages {
		if rs.Stage == "" {
			return nil, fmt.Errorf("stage missing 'stage' identifier")
		}
		stageID := substituteString(rs.Stage, resolvedParams)
		displayName := substituteString(rs.DisplayName, resolvedParams)
		if displayName == "" {
			displayName = stageID
		}

		idx, exists := stageIndex[stageID]
		if !exists {
			st := Stage{
				ID:          stageID,
				DisplayName: displayName,
				DependsOn:   substituteSlice(rs.DependsOn, resolvedParams),
				Condition:   substituteString(rs.Condition, resolvedParams),
				Variables:   substituteMap(rs.Variables, resolvedParams),
			}
			p.Stages = append(p.Stages, st)
			idx = len(p.Stages) - 1
			stageIndex[stageID] = idx
		} else {
			// Merge dependencies & variables if stage was extended via include
			p.Stages[idx].DependsOn = appendUnique(p.Stages[idx].DependsOn, substituteSlice(rs.DependsOn, resolvedParams)...)
			for k, v := range substituteMap(rs.Variables, resolvedParams) {
				if p.Stages[idx].Variables == nil {
					p.Stages[idx].Variables = map[string]string{}
				}
				p.Stages[idx].Variables[k] = v
			}
		}

		for _, rj := range rs.Jobs {
			expandedJobs, err := expandJobRef(rj, baseDir, stageID, resolvedParams, readFile)
			if err != nil {
				return nil, fmt.Errorf("stage %q: %w", stageID, err)
			}
			for _, job := range expandedJobs {
				if job.ID == "" {
					return nil, fmt.Errorf("stage %q: job missing 'job' identifier", stageID)
				}
				if _, dup := p.Jobs[job.ID]; dup {
					return nil, fmt.Errorf("duplicate job id %q", job.ID)
				}
				if job.DisplayName == "" {
					job.DisplayName = job.ID
				}
				// Ensure any lock referenced by a job exists (default capacity 1)
				for _, lk := range job.Locks {
					if _, ok := p.Locks[lk]; !ok {
						p.Locks[lk] = 1
					}
				}
				// Default step names
				for i := range job.Steps {
					if job.Steps[i].Name == "" {
						job.Steps[i].Name = fmt.Sprintf("Step %d (%s)", i+1, job.Steps[i].Kind())
					}
				}
				p.Jobs[job.ID] = job
				p.Stages[idx].JobIDs = append(p.Stages[idx].JobIDs, job.ID)
			}
		}
	}

	if err := p.buildAndValidateDAG(); err != nil {
		return nil, err
	}
	return p, nil
}

func loadWithIncludes(absPath string, visited map[string]bool, readFile func(string) ([]byte, error)) (*RawPipeline, error) {
	clean := filepath.Clean(absPath)
	if visited[clean] {
		return nil, fmt.Errorf("circular include detected: %s", clean)
	}
	visited[clean] = true
	defer delete(visited, clean)

	data, err := readFile(clean)
	if err != nil {
		return nil, fmt.Errorf("read pipeline file %s: %w", clean, err)
	}

	var raw RawPipeline
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse YAML %s: %w", clean, err)
	}

	// Process includes relative to this file
	dir := filepath.Dir(clean)
	var includedStages []RawStage
	if raw.Variables == nil {
		raw.Variables = map[string]string{}
	}
	if raw.Locks == nil {
		raw.Locks = map[string]int{}
	}

	for _, inc := range raw.Include {
		incPath := inc
		if !filepath.IsAbs(incPath) {
			incPath = filepath.Join(dir, inc)
		}
		incRaw, err := loadWithIncludes(incPath, visited, readFile)
		if err != nil {
			return nil, fmt.Errorf("include %q from %s: %w", inc, filepath.Base(clean), err)
		}
		// Merge parameters (avoid duplicates)
		existingParams := map[string]bool{}
		for _, p := range raw.Parameters {
			existingParams[p.Name] = true
		}
		for _, p := range incRaw.Parameters {
			if !existingParams[p.Name] {
				raw.Parameters = append(raw.Parameters, p)
				existingParams[p.Name] = true
			}
		}
		// Merge variables (root takes precedence)
		for k, v := range incRaw.Variables {
			if _, exists := raw.Variables[k]; !exists {
				raw.Variables[k] = v
			}
		}
		// Merge locks (root takes precedence)
		for k, v := range incRaw.Locks {
			if _, exists := raw.Locks[k]; !exists {
				raw.Locks[k] = v
			}
		}
		raw.Tools = appendUnique(raw.Tools, incRaw.Tools...)
		for _, nf := range incRaw.NuGetFeeds {
			if nf.Name != "" && nf.Path != "" {
				raw.NuGetFeeds = append(raw.NuGetFeeds, nf)
			}
		}
		// Rewrite relative template paths inside included stages so they resolve from incPath's dir
		incDir := filepath.Dir(incPath)
		for si := range incRaw.Stages {
			for ji := range incRaw.Stages[si].Jobs {
				if t := incRaw.Stages[si].Jobs[ji].Template; t != "" && !filepath.IsAbs(t) {
					incRaw.Stages[si].Jobs[ji].Template = filepath.Join(incDir, t)
				}
			}
		}
		includedStages = append(includedStages, incRaw.Stages...)
	}

	// Included stages come before or merged with root stages in order
	raw.Stages = append(raw.Stages, includedStages...)
	return &raw, nil
}

func expandJobRef(rj RawJobRef, baseDir, stageID string, pipelineParams map[string]any, readFile func(string) ([]byte, error)) ([]*Job, error) {
	if rj.Template == "" {
		return []*Job{rawJobToJob(rj, stageID, pipelineParams)}, nil
	}

	tmplPath := rj.Template
	if !filepath.IsAbs(tmplPath) {
		tmplPath = filepath.Join(baseDir, tmplPath)
	}
	tmplBytes, err := readFile(tmplPath)
	if err != nil {
		return nil, fmt.Errorf("read template %q: %w", rj.Template, err)
	}

	// Check for matrix inside 'with'
	baseWith := make(map[string]any, len(pipelineParams)+len(rj.With))
	for k, v := range pipelineParams {
		baseWith[k] = v
	}
	var matrixItems []map[string]any
	for k, v := range rj.With {
		if k == "matrix" {
			list, ok := v.([]any)
			if !ok {
				return nil, fmt.Errorf("template %q: 'with.matrix' must be a list", rj.Template)
			}
			for _, item := range list {
				m, ok := item.(map[string]any)
				if !ok {
					return nil, fmt.Errorf("template %q: each matrix item must be a map", rj.Template)
				}
				matrixItems = append(matrixItems, m)
			}
			continue
		}
		// Substitute pipeline params inside template 'with' values
		baseWith[k] = substituteAny(v, pipelineParams)
	}

	if len(matrixItems) == 0 {
		matrixItems = []map[string]any{{}}
	}

	var result []*Job
	for i, item := range matrixItems {
		mergedParams := make(map[string]any, len(baseWith)+len(item))
		for k, v := range baseWith {
			mergedParams[k] = v
		}
		for k, v := range item {
			mergedParams[k] = substituteAny(v, pipelineParams)
		}

		// Parse template as YAML node tree and perform typed substitution!
		var doc yaml.Node
		if err := yaml.Unmarshal(tmplBytes, &doc); err != nil {
			return nil, fmt.Errorf("parse template %q: %w", rj.Template, err)
		}
		substituteYAMLNode(&doc, mergedParams)

		// Decode into either a single RawJobRef or a wrapper with `jobs:`
		var single RawJobRef
		if err := doc.Decode(&single); err != nil {
			return nil, fmt.Errorf("decode template %q (item %d): %w", rj.Template, i, err)
		}
		if single.Job != "" {
			result = append(result, rawJobToJob(single, stageID, mergedParams))
			continue
		}
		var multi struct {
			Jobs []RawJobRef `yaml:"jobs"`
		}
		if err := doc.Decode(&multi); err == nil && len(multi.Jobs) > 0 {
			for _, mj := range multi.Jobs {
				result = append(result, rawJobToJob(mj, stageID, mergedParams))
			}
			continue
		}
		return nil, fmt.Errorf("template %q (item %d) produced no job definition", rj.Template, i)
	}
	return result, nil
}

func rawJobToJob(rj RawJobRef, stageID string, params map[string]any) *Job {
	job := &Job{
		ID:               substituteString(rj.Job, params),
		StageID:          stageID,
		DisplayName:      substituteString(rj.DisplayName, params),
		ExplicitDeps:     cleanNonEmpty(substituteSlice(rj.DependsOn, params)),
		Condition:        substituteString(rj.Condition, params),
		Locks:            cleanNonEmpty(substituteSlice(rj.Locks, params)),
		Demands:          cleanNonEmpty(substituteSlice(rj.Demands, params)),
		Inputs:           cleanNonEmpty(substituteSlice(rj.Inputs, params)),
		Sources:          strings.ToLower(strings.TrimSpace(substituteString(rj.Sources, params))),
		SyncPaths:        cleanNonEmpty(substituteSlice(rj.SyncPaths, params)),
		ToolPaths:        cleanNonEmpty(substituteSlice(rj.Tools, params)),
		WorkingDirectory: substituteString(rj.WorkingDirectory, params),
		TimeoutMinutes:   rj.TimeoutMinutes,
		ContinueOnError:  rj.ContinueOnError,
		Variables:        substituteMap(rj.Variables, params),
		Steps:            make([]StepSpec, len(rj.Steps)),
	}
	for i, st := range rj.Steps {
		s := st
		s.Name = substituteString(st.Name, params)
		s.Condition = substituteString(st.Condition, params)
		s.WorkingDirectory = substituteString(st.WorkingDirectory, params)
		s.Env = substituteMap(st.Env, params)
		s.Pwsh = substituteString(st.Pwsh, params)
		s.PowerShell = substituteString(st.PowerShell, params)
		s.Cmd = substituteString(st.Cmd, params)
		s.Bash = substituteString(st.Bash, params)
		s.Script = substituteString(st.Script, params)
		if st.Cake != nil {
			c := *st.Cake
			c.Project = substituteString(st.Cake.Project, params)
			c.Script = substituteString(st.Cake.Script, params)
			c.Target = substituteString(st.Cake.Target, params)
			c.Configuration = substituteString(st.Cake.Configuration, params)
			c.Args = substituteString(st.Cake.Args, params)
			c.Command = substituteString(st.Cake.Command, params)
			s.Cake = &c
		}
		if st.MSBuild != nil {
			m := *st.MSBuild
			m.Project = substituteString(m.Project, params)
			m.Targets = substituteSlice(m.Targets, params)
			m.Configuration = substituteString(m.Configuration, params)
			m.Platform = substituteString(m.Platform, params)
			m.Properties = substituteMap(m.Properties, params)
			m.MSBuildPath = substituteString(m.MSBuildPath, params)
			m.Args = substituteString(m.Args, params)
			s.MSBuild = &m
		}
		if st.Devenv != nil {
			dv := *st.Devenv
			dv.Solution = substituteString(dv.Solution, params)
			dv.Action = substituteString(dv.Action, params)
			dv.Configuration = substituteString(dv.Configuration, params)
			dv.Project = substituteString(dv.Project, params)
			dv.Out = substituteString(dv.Out, params)
			dv.DevenvPath = substituteString(dv.DevenvPath, params)
			dv.Args = substituteString(dv.Args, params)
			s.Devenv = &dv
		}
		if st.Docker != nil {
			d := *st.Docker
			d.Action = substituteString(d.Action, params)
			d.Dockerfile = substituteString(d.Dockerfile, params)
			d.Context = substituteString(d.Context, params)
			d.Tags = substituteSlice(d.Tags, params)
			d.BuildArgs = substituteMap(d.BuildArgs, params)
			d.Target = substituteString(d.Target, params)
			d.WSLDistro = substituteString(d.WSLDistro, params)
			d.Args = substituteString(d.Args, params)
			s.Docker = &d
		}
		if st.Helm != nil {
			h := *st.Helm
			h.Action = substituteString(h.Action, params)
			h.Release = substituteString(h.Release, params)
			h.Chart = substituteString(h.Chart, params)
			h.Namespace = substituteString(h.Namespace, params)
			h.KubeContext = substituteString(h.KubeContext, params)
			h.ValuesFiles = substituteSlice(h.ValuesFiles, params)
			h.Set = substituteMap(h.Set, params)
			h.Timeout = substituteString(h.Timeout, params)
			h.Args = substituteString(h.Args, params)
			s.Helm = &h
		}
		if st.Kubectl != nil {
			k := *st.Kubectl
			k.Action = substituteString(k.Action, params)
			k.Namespace = substituteString(k.Namespace, params)
			k.KubeContext = substituteString(k.KubeContext, params)
			k.Files = substituteSlice(k.Files, params)
			k.Kustomize = substituteString(k.Kustomize, params)
			k.Rollout = substituteString(k.Rollout, params)
			k.Args = substituteString(k.Args, params)
			if st.Kubectl.Secret != nil {
				sec := *st.Kubectl.Secret
				sec.Name = substituteString(sec.Name, params)
				sec.Type = substituteString(sec.Type, params)
				sec.Server = substituteString(sec.Server, params)
				sec.Username = substituteString(sec.Username, params)
				sec.Password = substituteString(sec.Password, params)
				sec.Email = substituteString(sec.Email, params)
				sec.Literals = substituteMap(sec.Literals, params)
				k.Secret = &sec
			}
			s.Kubectl = &k
		}
		if st.Publish != nil {
			a := *st.Publish
			a.Name = substituteString(a.Name, params)
			a.Path = substituteString(a.Path, params)
			s.Publish = &a
		}
		if st.Download != nil {
			a := *st.Download
			a.Name = substituteString(a.Name, params)
			a.Path = substituteString(a.Path, params)
			s.Download = &a
		}
		if st.Tool != nil {
			t := *st.Tool
			t.Path = substituteString(t.Path, params)
			s.Tool = &t
		}
		if st.Copy != nil {
			c := *st.Copy
			c.Source = substituteString(c.Source, params)
			c.Target = substituteString(c.Target, params)
			s.Copy = &c
		}
		if st.Archive != nil {
			a := *st.Archive
			a.Source = substituteString(a.Source, params)
			a.Destination = substituteString(a.Destination, params)
			s.Archive = &a
		}
		job.Steps[i] = s
	}
	return job
}

// substituteYAMLNode walks a yaml.Node tree and replaces exact "${{ parameters.x }}"
// nodes with properly typed YAML nodes (including lists like dependsOn/locks/demands),
// and performs inline string interpolation for embedded expressions.
func substituteYAMLNode(node *yaml.Node, params map[string]any) {
	if node == nil {
		return
	}
	if node.Kind == yaml.ScalarNode {
		trimmed := strings.TrimSpace(node.Value)
		if m := paramExprRe.FindStringSubmatch(trimmed); m != nil && m[0] == trimmed {
			val, ok := params[m[1]]
			if !ok || val == nil {
				node.Tag = "!!null"
				node.Value = ""
				return
			}
			var replacement yaml.Node
			if err := replacement.Encode(val); err == nil {
				*node = replacement
				return
			}
		}
		node.Value = substituteString(node.Value, params)
		return
	}
	for _, child := range node.Content {
		substituteYAMLNode(child, params)
	}
}

func substituteAny(v any, params map[string]any) any {
	switch tv := v.(type) {
	case string:
		trimmed := strings.TrimSpace(tv)
		if m := paramExprRe.FindStringSubmatch(trimmed); m != nil && m[0] == trimmed {
			if val, ok := params[m[1]]; ok {
				return val
			}
			return ""
		}
		return substituteString(tv, params)
	case []any:
		out := make([]any, len(tv))
		for i, elem := range tv {
			out[i] = substituteAny(elem, params)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(tv))
		for k, elem := range tv {
			out[k] = substituteAny(elem, params)
		}
		return out
	default:
		return v
	}
}

func substituteString(s string, params map[string]any) string {
	if s == "" || !strings.Contains(s, "${{") {
		return s
	}
	return paramExprRe.ReplaceAllStringFunc(s, func(match string) string {
		sub := paramExprRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		val, ok := params[sub[1]]
		if !ok || val == nil {
			return ""
		}
		return formatParamValue(val)
	})
}

func formatParamValue(v any) string {
	switch tv := v.(type) {
	case string:
		return tv
	case bool:
		return strconv.FormatBool(tv)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case float64:
		return strconv.FormatFloat(tv, 'f', -1, 64)
	default:
		return fmt.Sprint(tv)
	}
}

func substituteSlice(in []string, params map[string]any) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, item := range in {
		s := substituteString(item, params)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func substituteMap(in map[string]string, params map[string]any) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = substituteString(v, params)
	}
	return out
}

func cloneStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cleanNonEmpty(in []string) []string {
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func appendUnique(dst []string, items ...string) []string {
	seen := make(map[string]bool, len(dst))
	for _, d := range dst {
		seen[d] = true
	}
	for _, it := range items {
		if !seen[it] {
			dst = append(dst, it)
			seen[it] = true
		}
	}
	return dst
}
