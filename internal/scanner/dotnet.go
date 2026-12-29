package scanner

import (
	"encoding/xml"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type WorkspaceScan struct {
	WorkspaceDir   string            `json:"workspaceDir"`
	TotalSolutions int               `json:"totalSolutions"`
	TotalProjects  int               `json:"totalProjects"`
	TotalCakeFiles int               `json:"totalCakeFiles"`
	Solutions      []SolutionInfo    `json:"solutions"`
	Projects       []ProjectInfo     `json:"projects"`
	SharedProjects []SharedProject   `json:"sharedProjects"` // Projects appearing in 2+ solutions (bin/obj collision risks)
	CakeScripts    []CakeScriptInfo  `json:"cakeScripts"`
	Truncated      bool              `json:"truncated,omitempty"`
}

type SolutionInfo struct {
	Name     string   `json:"name"`
	Path     string   `json:"path"`
	Format   string   `json:"format"` // sln | slnx
	Projects []string `json:"projects"`
}

type ProjectInfo struct {
	Name                string   `json:"name"`
	Path                string   `json:"path"`
	Kind                string   `json:"kind"` // csproj | vbproj | btproj
	SDK                 string   `json:"sdk,omitempty"`
	IsCakeProject       bool     `json:"isCakeProject,omitempty"`
	TargetFramework     string   `json:"targetFramework,omitempty"`
	PackageID           string   `json:"packageId,omitempty"`
	ProjectReferences   []string `json:"projectReferences,omitempty"`
	InternalPackageRefs []string `json:"internalPackageRefs,omitempty"` // 1.0.0-* or matching workspace PackageId
}

type SharedProject struct {
	Project   string   `json:"project"`
	Solutions []string `json:"solutions"`
}

type CakeScriptInfo struct {
	Path    string   `json:"path"`
	Kind    string   `json:"kind"` // cake | cake-sdk-project | cake-sdk-file
	Targets []string `json:"targets"`
}

var (
	slnProjectRe   = regexp.MustCompile(`Project\("\{[^}]+\}"\)\s*=\s*"([^"]+)",\s*"([^"]+)"`)
	cakeTaskRe     = regexp.MustCompile(`Task\s*\(\s*"([^"]+)"\s*\)`)
	frostingTaskRe = regexp.MustCompile(`\[TaskName\s*\(\s*"([^"]+)"\s*\)\]`)
)

// ScanWorkspace inspects a directory for .sln/.slnx, .csproj/.vbproj/.btproj, and *.cake files.
// Optional filter narrows returned projects/solutions by substring; maxProjects caps output size.
func ScanWorkspace(rootDir, subdir, filter string, maxProjects int) (*WorkspaceScan, error) {
	scanDir := rootDir
	if strings.TrimSpace(subdir) != "" {
		scanDir = filepath.Join(rootDir, filepath.FromSlash(subdir))
	}
	absRoot, err := filepath.Abs(scanDir)
	if err != nil {
		return nil, err
	}
	if maxProjects <= 0 {
		maxProjects = 250
	}

	var solutions []SolutionInfo
	var projects []ProjectInfo
	var cakeScripts []CakeScriptInfo

	knownPkgIDs := map[string]bool{}
	projToSolutions := map[string][]string{}

	err = filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			n := strings.ToLower(d.Name())
			if n == ".git" || n == ".deskci" || n == "node_modules" || n == "bin" || n == "obj" || n == "artifacts" || n == "packages" || n == "dist" || n == ".vs" {
				return filepath.SkipDir
			}
			return nil
		}

		ext := strings.ToLower(filepath.Ext(d.Name()))
		rel, _ := filepath.Rel(absRoot, path)
		relSlash := filepath.ToSlash(rel)

		switch ext {
		case ".sln":
			if sol, ok := parseClassicSln(absRoot, path, relSlash); ok {
				solutions = append(solutions, sol)
				for _, p := range sol.Projects {
					projToSolutions[p] = appendUnique(projToSolutions[p], sol.Path)
				}
			}
		case ".slnx":
			if sol, ok := parseSlnx(absRoot, path, relSlash); ok {
				solutions = append(solutions, sol)
				for _, p := range sol.Projects {
					projToSolutions[p] = appendUnique(projToSolutions[p], sol.Path)
				}
			}
		case ".csproj", ".vbproj", ".btproj":
			if proj, ok := parseMSBuildProject(absRoot, path, relSlash, strings.TrimPrefix(ext, ".")); ok {
				projects = append(projects, proj)
				if proj.PackageID != "" {
					knownPkgIDs[strings.ToLower(proj.PackageID)] = true
				}
				knownPkgIDs[strings.ToLower(proj.Name)] = true
				if proj.IsCakeProject {
					if cs, ok := scanCakeProjectTargets(filepath.Dir(path), relSlash); ok {
						cakeScripts = append(cakeScripts, cs)
					}
				}
			}
		case ".cake":
			if cs, ok := parseCakeScript(path, relSlash, "cake"); ok {
				cakeScripts = append(cakeScripts, cs)
			}
		case ".cs":
			// Detect .NET 10 file-based Cake.Sdk scripts (#:sdk Cake.Sdk)
			if cs, ok := parseCakeSDKFile(path, relSlash); ok {
				cakeScripts = append(cakeScripts, cs)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Detect shared projects appearing in 2+ solutions (prime bin/obj lock candidates!)
	var shared []SharedProject
	for projPath, sols := range projToSolutions {
		if len(sols) > 1 {
			sort.Strings(sols)
			shared = append(shared, SharedProject{Project: projPath, Solutions: sols})
		}
	}
	sort.Slice(shared, func(i, j int) bool { return shared[i].Project < shared[j].Project })
	sort.Slice(solutions, func(i, j int) bool { return solutions[i].Path < solutions[j].Path })
	sort.Slice(projects, func(i, j int) bool { return projects[i].Path < projects[j].Path })
	sort.Slice(cakeScripts, func(i, j int) bool { return cakeScripts[i].Path < cakeScripts[j].Path })

	res := &WorkspaceScan{
		WorkspaceDir:   absRoot,
		TotalSolutions: len(solutions),
		TotalProjects:  len(projects),
		TotalCakeFiles: len(cakeScripts),
		SharedProjects: shared,
		CakeScripts:    cakeScripts,
	}

	lf := strings.ToLower(strings.TrimSpace(filter))
	for _, s := range solutions {
		if lf == "" || strings.Contains(strings.ToLower(s.Path), lf) || strings.Contains(strings.ToLower(s.Name), lf) {
			res.Solutions = append(res.Solutions, s)
		}
	}
	for _, p := range projects {
		if lf != "" && !strings.Contains(strings.ToLower(p.Path), lf) && !strings.Contains(strings.ToLower(p.Name), lf) {
			continue
		}
		if len(res.Projects) >= maxProjects {
			res.Truncated = true
			break
		}
		res.Projects = append(res.Projects, p)
	}
	if res.Solutions == nil {
		res.Solutions = []SolutionInfo{}
	}
	if res.Projects == nil {
		res.Projects = []ProjectInfo{}
	}
	if res.SharedProjects == nil {
		res.SharedProjects = []SharedProject{}
	}
	if res.CakeScripts == nil {
		res.CakeScripts = []CakeScriptInfo{}
	}
	return res, nil
}

func parseClassicSln(rootDir, slnAbs, relSlash string) (SolutionInfo, bool) {
	b, err := os.ReadFile(slnAbs)
	if err != nil {
		return SolutionInfo{}, false
	}
	slnDir := filepath.Dir(slnAbs)
	matches := slnProjectRe.FindAllStringSubmatch(string(b), -1)
	var projs []string
	for _, m := range matches {
		rawPath := strings.ReplaceAll(m[2], `\`, string(filepath.Separator))
		ext := strings.ToLower(filepath.Ext(rawPath))
		if ext != ".csproj" && ext != ".vbproj" && ext != ".btproj" {
			continue
		}
		resolved := filepath.Clean(filepath.Join(slnDir, rawPath))
		if r, err := filepath.Rel(rootDir, resolved); err == nil {
			projs = appendUnique(projs, filepath.ToSlash(r))
		} else {
			projs = appendUnique(projs, filepath.ToSlash(rawPath))
		}
	}
	return SolutionInfo{
		Name:     strings.TrimSuffix(filepath.Base(slnAbs), filepath.Ext(slnAbs)),
		Path:     relSlash,
		Format:   "sln",
		Projects: projs,
	}, true
}

func parseSlnx(rootDir, slnxAbs, relSlash string) (SolutionInfo, bool) {
	b, err := os.ReadFile(slnxAbs)
	if err != nil {
		return SolutionInfo{}, false
	}
	type slnxProject struct {
		Path string `xml:"Path,attr"`
	}
	type slnxFolder struct {
		Projects []slnxProject `xml:"Project"`
	}
	type slnxDoc struct {
		Projects []slnxProject `xml:"Project"`
		Folders  []slnxFolder  `xml:"Folder"`
	}
	var doc slnxDoc
	if err := xml.Unmarshal(b, &doc); err != nil {
		return SolutionInfo{}, false
	}
	slnDir := filepath.Dir(slnxAbs)
	var projs []string
	add := func(raw string) {
		if raw == "" {
			return
		}
		resolved := filepath.Clean(filepath.Join(slnDir, filepath.FromSlash(strings.ReplaceAll(raw, `\`, `/`))))
		if r, err := filepath.Rel(rootDir, resolved); err == nil {
			projs = appendUnique(projs, filepath.ToSlash(r))
		}
	}
	for _, p := range doc.Projects {
		add(p.Path)
	}
	for _, f := range doc.Folders {
		for _, p := range f.Projects {
			add(p.Path)
		}
	}
	return SolutionInfo{
		Name:     strings.TrimSuffix(filepath.Base(slnxAbs), filepath.Ext(slnxAbs)),
		Path:     relSlash,
		Format:   "slnx",
		Projects: projs,
	}, true
}

func parseMSBuildProject(rootDir, projAbs, relSlash, kind string) (ProjectInfo, bool) {
	b, err := os.ReadFile(projAbs)
	if err != nil {
		return ProjectInfo{}, false
	}
	type propGroup struct {
		TargetFramework        string `xml:"TargetFramework"`
		TargetFrameworks       string `xml:"TargetFrameworks"`
		TargetFrameworkVersion string `xml:"TargetFrameworkVersion"`
		PackageId              string `xml:"PackageId"`
		AssemblyName           string `xml:"AssemblyName"`
	}
	type refItem struct {
		Include string `xml:"Include,attr"`
		Version string `xml:"Version,attr"`
	}
	type itemGroup struct {
		ProjectRefs []refItem `xml:"ProjectReference"`
		PackageRefs []refItem `xml:"PackageReference"`
	}
	type msbuildDoc struct {
		SDK        string      `xml:"Sdk,attr"`
		PropGroups []propGroup `xml:"PropertyGroup"`
		ItemGroups []itemGroup `xml:"ItemGroup"`
	}

	var doc msbuildDoc
	_ = xml.Unmarshal(b, &doc) // Tolerant of legacy MSBuild quirks

	info := ProjectInfo{
		Name: strings.TrimSuffix(filepath.Base(projAbs), filepath.Ext(projAbs)),
		Path: relSlash,
		Kind: kind,
		SDK:  strings.TrimSpace(doc.SDK),
	}
	if strings.HasPrefix(strings.ToLower(info.SDK), "cake.sdk") {
		info.IsCakeProject = true
	}
	for _, pg := range doc.PropGroups {
		if pg.TargetFramework != "" && info.TargetFramework == "" {
			info.TargetFramework = strings.TrimSpace(pg.TargetFramework)
		} else if pg.TargetFrameworks != "" && info.TargetFramework == "" {
			info.TargetFramework = strings.TrimSpace(pg.TargetFrameworks)
		} else if pg.TargetFrameworkVersion != "" && info.TargetFramework == "" {
			info.TargetFramework = strings.TrimSpace(pg.TargetFrameworkVersion)
		}
		if pg.PackageId != "" && info.PackageID == "" {
			info.PackageID = strings.TrimSpace(pg.PackageId)
		}
	}

	projDir := filepath.Dir(projAbs)
	for _, ig := range doc.ItemGroups {
		for _, pr := range ig.ProjectRefs {
			if pr.Include == "" {
				continue
			}
			resolved := filepath.Clean(filepath.Join(projDir, filepath.FromSlash(strings.ReplaceAll(pr.Include, `\`, `/`))))
			if r, err := filepath.Rel(rootDir, resolved); err == nil {
				info.ProjectReferences = appendUnique(info.ProjectReferences, filepath.ToSlash(r))
			} else {
				info.ProjectReferences = appendUnique(info.ProjectReferences, filepath.ToSlash(pr.Include))
			}
		}
		for _, pkg := range ig.PackageRefs {
			if pkg.Include == "" {
				continue
			}
			if strings.EqualFold(pkg.Include, "Cake.Frosting") || strings.EqualFold(pkg.Include, "Cake.Sdk") {
				info.IsCakeProject = true
			}
			// Flag internal dogfooded packages (e.g., 1.0.0-* convention)
			if strings.HasPrefix(pkg.Version, "1.0.0-") || strings.Contains(pkg.Version, "*") {
				info.InternalPackageRefs = appendUnique(info.InternalPackageRefs, pkg.Include+"@"+pkg.Version)
			}
		}
	}
	return info, true
}

func parseCakeScript(path, relSlash, kind string) (CakeScriptInfo, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return CakeScriptInfo{}, false
	}
	targets := extractCakeTargets(string(b))
	return CakeScriptInfo{Path: relSlash, Kind: kind, Targets: targets}, true
}

func parseCakeSDKFile(path, relSlash string) (CakeScriptInfo, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return CakeScriptInfo{}, false
	}
	text := string(b)
	// Fast check: only inspect .cs files with #:sdk Cake.Sdk directive
	head := text
	if len(head) > 512 {
		head = head[:512]
	}
	if !strings.Contains(strings.ToLower(head), "#:sdk cake.sdk") {
		return CakeScriptInfo{}, false
	}
	return CakeScriptInfo{Path: relSlash, Kind: "cake-sdk-file", Targets: extractCakeTargets(text)}, true
}

func scanCakeProjectTargets(projDir, projRelSlash string) (CakeScriptInfo, bool) {
	var targets []string
	_ = filepath.WalkDir(projDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			n := strings.ToLower(d.Name())
			if n == "bin" || n == "obj" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.EqualFold(filepath.Ext(d.Name()), ".cs") {
			if b, rerr := os.ReadFile(path); rerr == nil {
				for _, t := range extractCakeTargets(string(b)) {
					targets = appendUnique(targets, t)
				}
			}
		}
		return nil
	})
	return CakeScriptInfo{Path: projRelSlash, Kind: "cake-sdk-project", Targets: targets}, true
}

func extractCakeTargets(text string) []string {
	var targets []string
	for _, m := range cakeTaskRe.FindAllStringSubmatch(text, -1) {
		targets = appendUnique(targets, m[1])
	}
	for _, m := range frostingTaskRe.FindAllStringSubmatch(text, -1) {
		targets = appendUnique(targets, m[1])
	}
	return targets
}

func appendUnique(dst []string, v string) []string {
	for _, x := range dst {
		if strings.EqualFold(x, v) {
			return dst
		}
	}
	return append(dst, v)
}
