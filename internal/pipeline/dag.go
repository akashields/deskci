package pipeline

import (
	"fmt"
	"sort"
	"strings"
)

// buildAndValidateDAG resolves effective job dependencies (combining stage-level
// and job-level dependsOn), verifies all referenced stages/jobs exist, and checks
// for cycles via Kahn's topological sort + DFS cycle finder.
func (p *Pipeline) buildAndValidateDAG() error {
	stageMap := make(map[string]*Stage, len(p.Stages))
	for i := range p.Stages {
		stageMap[p.Stages[i].ID] = &p.Stages[i]
	}

	// Validate stage-level dependencies
	for _, st := range p.Stages {
		for _, depStageID := range st.DependsOn {
			if _, ok := stageMap[depStageID]; !ok {
				return fmt.Errorf("stage %q depends on unknown stage %q", st.ID, depStageID)
			}
			if depStageID == st.ID {
				return fmt.Errorf("stage %q cannot depend on itself", st.ID)
			}
		}
	}

	// Compute effective job dependencies:
	// - Every explicit job dependsOn is validated and included.
	// - If a job has NO explicit cross-stage dependencies AND its stage depends on
	//   upstream stages, then if the job also has no same-stage dependencies, it
	//   inherits dependencies on all jobs in its stage's upstream stages.
	//   (Jobs that declare explicit cross-stage deps like App -> Lib_Domain start
	//   as soon as Lib_Domain completes without waiting for unrelated libraries!)
	for _, st := range p.Stages {
		sameStage := make(map[string]bool, len(st.JobIDs))
		for _, jid := range st.JobIDs {
			sameStage[jid] = true
		}

		// Collect all jobs from upstream stages
		var upstreamStageJobs []string
		for _, depStageID := range st.DependsOn {
			upstreamStageJobs = append(upstreamStageJobs, stageMap[depStageID].JobIDs...)
		}

		for _, jid := range st.JobIDs {
			job := p.Jobs[jid]
			var deps []string
			hasCrossStageDep := false
			hasSameStageDep := false

			for _, d := range job.ExplicitDeps {
				if d == jid {
					return fmt.Errorf("job %q cannot depend on itself", jid)
				}
				if _, ok := p.Jobs[d]; !ok {
					// Check if user referenced a stage name in job dependsOn
					if depSt, okSt := stageMap[d]; okSt {
						for _, sj := range depSt.JobIDs {
							deps = appendUnique(deps, sj)
						}
						hasCrossStageDep = true
						continue
					}
					return fmt.Errorf("job %q depends on unknown job or stage %q", jid, d)
				}
				deps = appendUnique(deps, d)
				if sameStage[d] {
					hasSameStageDep = true
				} else {
					hasCrossStageDep = true
				}
			}

			if !hasCrossStageDep && !hasSameStageDep && len(upstreamStageJobs) > 0 {
				deps = appendUnique(deps, upstreamStageJobs...)
			}
			job.DependsOn = deps
		}
	}

	// Kahn's topological sort
	inDegree := make(map[string]int, len(p.Jobs))
	dependents := make(map[string][]string, len(p.Jobs))
	for id, job := range p.Jobs {
		inDegree[id] = len(job.DependsOn)
		for _, dep := range job.DependsOn {
			dependents[dep] = append(dependents[dep], id)
		}
	}

	var queue []string
	for id, deg := range inDegree {
		if deg == 0 {
			queue = append(queue, id)
		}
	}
	sort.Strings(queue)

	var order []string
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		order = append(order, curr)

		nexts := dependents[curr]
		sort.Strings(nexts)
		for _, nxt := range nexts {
			inDegree[nxt]--
			if inDegree[nxt] == 0 {
				queue = append(queue, nxt)
			}
		}
	}

	if len(order) != len(p.Jobs) {
		cycle := p.findCycle()
		return fmt.Errorf("dependency cycle detected: %s", strings.Join(cycle, " -> "))
	}

	p.Order = order
	return nil
}

func (p *Pipeline) findCycle() []string {
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[string]int, len(p.Jobs))
	var stack []string

	var dfs func(u string) []string
	dfs = func(u string) []string {
		state[u] = visiting
		stack = append(stack, u)
		for _, dep := range p.Jobs[u].DependsOn {
			if state[dep] == visiting {
				// Found cycle: slice stack from dep to end + dep
				for i, n := range stack {
					if n == dep {
						out := make([]string, 0, len(stack)-i+1)
						out = append(out, stack[i:]...)
						out = append(out, dep)
						return out
					}
				}
			}
			if state[dep] == unvisited {
				if cyc := dfs(dep); cyc != nil {
					return cyc
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[u] = visited
		return nil
	}

	ids := make([]string, 0, len(p.Jobs))
	for id := range p.Jobs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if state[id] == unvisited {
			if cyc := dfs(id); cyc != nil {
				return cyc
			}
		}
	}
	return []string{"unknown cycle"}
}

// Ancestors returns the set of all jobs in targets plus all transitive dependencies.
func (p *Pipeline) Ancestors(targets []string) (map[string]bool, error) {
	selected := make(map[string]bool)
	var visit func(id string)
	visit = func(id string) {
		if selected[id] {
			return
		}
		selected[id] = true
		for _, dep := range p.Jobs[id].DependsOn {
			visit(dep)
		}
	}
	for _, t := range targets {
		if _, ok := p.Jobs[t]; !ok {
			// Also allow targeting a stage name!
			matchedStage := false
			for _, st := range p.Stages {
				if st.ID == t {
					matchedStage = true
					for _, jid := range st.JobIDs {
						visit(jid)
					}
				}
			}
			if !matchedStage {
				return nil, fmt.Errorf("unknown target job or stage %q", t)
			}
			continue
		}
		visit(t)
	}
	return selected, nil
}

// Descendants returns the set of all jobs in roots plus all transitive dependents.
func (p *Pipeline) Descendants(roots []string) (map[string]bool, error) {
	rev := make(map[string][]string, len(p.Jobs))
	for id, j := range p.Jobs {
		for _, dep := range j.DependsOn {
			rev[dep] = append(rev[dep], id)
		}
	}
	selected := make(map[string]bool)
	var visit func(id string)
	visit = func(id string) {
		if selected[id] {
			return
		}
		selected[id] = true
		for _, child := range rev[id] {
			visit(child)
		}
	}
	for _, r := range roots {
		if _, ok := p.Jobs[r]; !ok {
			matchedStage := false
			for _, st := range p.Stages {
				if st.ID == r {
					matchedStage = true
					for _, jid := range st.JobIDs {
						visit(jid)
					}
				}
			}
			if !matchedStage {
				return nil, fmt.Errorf("unknown source job or stage %q", r)
			}
			continue
		}
		visit(r)
	}
	return selected, nil
}

// EvalCondition evaluates simple Azure DevOps-like condition strings.
func EvalCondition(cond string, vars map[string]string) bool {
	c := strings.TrimSpace(cond)
	if c == "" {
		return true
	}
	switch strings.ToLower(c) {
	case "true", "1", "yes", "always()", "succeeded()":
		return true
	case "false", "0", "no", "failed()":
		return false
	}
	// Support eq(a, b) and ne(a, b)
	lower := strings.ToLower(c)
	if strings.HasPrefix(lower, "eq(") && strings.HasSuffix(c, ")") {
		inner := c[3 : len(c)-1]
		parts := strings.SplitN(inner, ",", 2)
		if len(parts) == 2 {
			a := strings.Trim(strings.TrimSpace(parts[0]), "'\"")
			b := strings.Trim(strings.TrimSpace(parts[1]), "'\"")
			return strings.EqualFold(a, b)
		}
	}
	if strings.HasPrefix(lower, "ne(") && strings.HasSuffix(c, ")") {
		inner := c[3 : len(c)-1]
		parts := strings.SplitN(inner, ",", 2)
		if len(parts) == 2 {
			a := strings.Trim(strings.TrimSpace(parts[0]), "'\"")
			b := strings.Trim(strings.TrimSpace(parts[1]), "'\"")
			return !strings.EqualFold(a, b)
		}
	}
	return true
}
