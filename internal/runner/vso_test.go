package runner

import (
	"archive/zip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/akashields/deskci/internal/pipeline"
)

func TestCopyArchiveAndToolSteps(t *testing.T) {
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src-xml")
	_ = os.MkdirAll(filepath.Join(srcDir, "groupA"), 0o755)
	_ = os.WriteFile(filepath.Join(srcDir, "groupA", "1001.xml"), []byte("<q/>"), 0o644)

	logs := func(int, string, string) {}

	// Test copy (with cleanTarget)
	dstDir := filepath.Join(dir, "out-xml")
	code, err := runCopyStep(0, &pipeline.CopyStep{
		Source:      srcDir,
		Target:      dstDir,
		CleanTarget: true,
	}, dir, nil, logs)
	if err != nil || code != 0 {
		t.Fatalf("copy failed: code=%d err=%v", code, err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "groupA", "1001.xml")); err != nil {
		t.Fatalf("expected copied file: %v", err)
	}

	// Test archive (.zip)
	zipPath := filepath.Join(dir, "bundle", "queries.zip")
	code, err = runArchiveStep(0, &pipeline.ArchiveStep{
		Source:      dstDir,
		Destination: zipPath,
	}, dir, nil, logs)
	if err != nil || code != 0 {
		t.Fatalf("archive failed: code=%d err=%v", code, err)
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	defer zr.Close()
	if len(zr.File) != 1 || zr.File[0].Name != "groupA/1001.xml" {
		t.Fatalf("unexpected zip entries: %+v", zr.File)
	}

	// Test tool step + PATH prepend
	toolDir := filepath.Join(dir, "tools", "ilmerge")
	_ = os.MkdirAll(toolDir, 0o755)
	var prepended []string
	code, err = runToolStep(0, &pipeline.ToolStep{Path: "tools/ilmerge"}, dir, nil, &prepended, logs)
	if err != nil || code != 0 || len(prepended) != 1 {
		t.Fatalf("tool step failed: code=%d err=%v prepended=%v", code, err, prepended)
	}
	env := prependPathEnv([]string{"PATH=/usr/bin"}, prepended)
	if !strings.HasPrefix(env[0], "PATH="+toolDir) {
		t.Fatalf("expected toolDir prepended to PATH, got %s", env[0])
	}
}

func TestFormatMSBuildAndDevenvCommands(t *testing.T) {
	vars := map[string]string{
		"Build.BuildNumber": "27.1.202612291",
		"DESKCI_DEVENV_EXE": `C:\Program Files\Microsoft Visual Studio\2022\Enterprise\Common7\IDE\devenv.exe`,
	}

	// MSBuild with explicit step-level msbuildPath override (e.g. older MSBuild 15)
	mbOverride := formatMSBuildCommand(&pipeline.MSBuildStep{
		MSBuildPath:   `C:\Program Files (x86)\Microsoft Visual Studio\2017\BuildTools\MSBuild\15.0\Bin\MSBuild.exe`,
		Project:       "legacy/LegacySuite.sln",
		Targets:       pipeline.StringList{"Restore", "Build"},
		Configuration: "Release",
		Platform:      "Any CPU",
		Properties:    map[string]string{"Version": "$(Build.BuildNumber)"},
		Args:          "-m",
	}, vars)
	if !containsAll(mbOverride, []string{
		`"C:\Program Files (x86)\Microsoft Visual Studio\2017\BuildTools\MSBuild\15.0\Bin\MSBuild.exe" "legacy/LegacySuite.sln"`,
		`-t:Restore;Build`,
		`-p:Configuration="Release"`,
		`-p:Platform="Any CPU"`,
		`-p:Version="27.1.202612291"`,
		`-m`,
	}) {
		t.Fatalf("unexpected msbuild override command: %s", mbOverride)
	}

	// MSBuild fallback to PATH when neither step msbuildPath nor DESKCI_MSBUILD_EXE is set
	mbDefault := formatMSBuildCommand(&pipeline.MSBuildStep{
		Project:       "build/Custom.msbuildproj",
		Configuration: "Debug",
	}, vars)
	if mbDefault != `msbuild "build/Custom.msbuildproj" -p:Configuration="Debug"` {
		t.Fatalf("unexpected msbuild default command: %s", mbDefault)
	}

	// Devenv using DESKCI_DEVENV_EXE setting, /Rebuild, /Project, and /Out
	dvCmd := formatDevenvCommand(&pipeline.DevenvStep{
		Solution:      "legacy/LegacyApp.sln",
		Action:        "rebuild",
		Configuration: "Release|Any CPU",
		Project:       "LegacyApp.Web",
		Out:           "artifacts/devenv.log",
	}, vars)
	if !containsAll(dvCmd, []string{
		`"C:\Program Files\Microsoft Visual Studio\2022\Enterprise\Common7\IDE\devenv.exe" "legacy/LegacyApp.sln"`,
		`/Rebuild "Release|Any CPU"`,
		`/Project "LegacyApp.Web"`,
		`/Out "artifacts/devenv.log"`,
	}) {
		t.Fatalf("unexpected devenv command: %s", dvCmd)
	}

	// Verify preferDevenvCom swaps devenv.exe -> devenv.com when sibling exists
	dir := t.TempDir()
	fakeExe := filepath.Join(dir, "devenv.exe")
	fakeCom := filepath.Join(dir, "devenv.com")
	_ = os.WriteFile(fakeExe, []byte{}, 0o644)
	_ = os.WriteFile(fakeCom, []byte{}, 0o644)
	if got := preferDevenvCom(fakeExe); got != fakeCom {
		t.Fatalf("expected preferDevenvCom to return %s, got %s", fakeCom, got)
	}
}

func TestFormatCakeCommand(t *testing.T) {
	vars := map[string]string{"Build.BuildNumber": "27.1.202612291"}

	// Cake v6 Cake.Sdk .csproj project with --no-build
	cmd1 := formatCakeCommand(&pipeline.CakeStep{
		Project:       "build/Build.csproj",
		Configuration: "Release",
		NoBuild:       true,
		Target:        "Build-Billing",
		Exclusive:     true,
		Args:          "--version=$(Build.BuildNumber)",
	}, vars)
	want1 := `dotnet run --project "build/Build.csproj" -c "Release" --no-build -- --target="Build-Billing" --exclusive --version=27.1.202612291`
	if cmd1 != want1 {
		t.Fatalf("Cake.Sdk project cmd:\n got: %s\nwant: %s", cmd1, want1)
	}

	// .NET 10 file-based Cake.Sdk .cs script
	cmd2 := formatCakeCommand(&pipeline.CakeStep{
		Script:    "build.cs",
		Target:    "Publish",
		Exclusive: true,
	}, vars)
	want2 := `dotnet run "build.cs" -- --target="Publish" --exclusive`
	if cmd2 != want2 {
		t.Fatalf("Cake.Sdk file cmd:\n got: %s\nwant: %s", cmd2, want2)
	}

	// Classic .cake script
	cmd3 := formatCakeCommand(&pipeline.CakeStep{
		Script:    "build.cake",
		Target:    "Default",
		Exclusive: true,
	}, vars)
	want3 := `dotnet cake build.cake --target="Default" --exclusive`
	if cmd3 != want3 {
		t.Fatalf("Classic cake cmd:\n got: %s\nwant: %s", cmd3, want3)
	}
}

func TestFormatDockerHelmAndKubectlCommands(t *testing.T) {
	vars := map[string]string{
		"Build.BuildNumber": "27.1.202612291",
		"DESKCI_HELM_EXE":   `C:\tools\helm.exe`,
	}

	// Verify Windows -> WSL path conversion on all platforms
	if got := windowsPathToWSL(`C:\TFS\Dev\src\Billing\Dockerfile`); got != "/mnt/c/TFS/Dev/src/Billing/Dockerfile" {
		t.Fatalf("windowsPathToWSL got %q", got)
	}

	// Docker build inside WSL (uses wsl.exe wrapper only on Windows hosts)
	dCmd, dDesc := formatDockerCommand(&pipeline.DockerStep{
		Dockerfile: `C:\TFS\Dev\src\Billing\Dockerfile`,
		Context:    `C:\TFS\Dev\artifacts\publish\Billing`,
		Tags:       pipeline.StringList{"myacr.azurecr.io/billing:$(Build.BuildNumber)"},
		BuildArgs:  map[string]string{"VERSION": "$(Build.BuildNumber)"},
		WSLDistro:  "Ubuntu",
		Push:       true,
	}, `C:\TFS\Dev`, vars)
	expectedDocker := []string{
		`-t "myacr.azurecr.io/billing:27.1.202612291"`,
		`--build-arg "VERSION=27.1.202612291"`,
		`docker push "myacr.azurecr.io/billing:27.1.202612291"`,
	}
	if runtime.GOOS == "windows" {
		expectedDocker = append(expectedDocker,
			"wsl(Ubuntu)",
			`docker build -f "/mnt/c/TFS/Dev/src/Billing/Dockerfile"`,
			`"/mnt/c/TFS/Dev/artifacts/publish/Billing"`,
		)
	}
	if dCmd == nil || !containsAll(dDesc, expectedDocker) {
		t.Fatalf("unexpected docker command: %s", dDesc)
	}

	// Helm upgrade --install with kubeContext guardrail & custom exe path
	hCmd := formatHelmCommand(&pipeline.HelmStep{
		Release:         "billing",
		Chart:           "charts/suite",
		Namespace:       "dev-billing",
		CreateNamespace: true,
		KubeContext:     "aks-dev",
		ValuesFiles:     pipeline.StringList{"charts/values-dev.yaml"},
		Set:             map[string]string{"image.tag": "$(Build.BuildNumber)"},
		Wait:            true,
	}, vars)
	if !containsAll(hCmd, []string{
		`C:\tools\helm.exe upgrade --install "billing" "charts/suite"`,
		`--kube-context "aks-dev"`,
		`--namespace "dev-billing"`,
		`--create-namespace`,
		`-f "charts/values-dev.yaml"`,
		`--set "image.tag=27.1.202612291"`,
		`--wait`,
	}) {
		t.Fatalf("unexpected helm command: %s", hCmd)
	}

	// Kubectl idempotent ACR imagePullSecret
	kCmd := formatKubectlCommand(&pipeline.KubectlStep{
		Namespace:   "dev-billing",
		KubeContext: "aks-dev",
		Secret: &pipeline.K8sSecretSpec{
			Name:     "acr-pull",
			Server:   "myacr.azurecr.io",
			Username: "u",
			Password: "p",
		},
	}, vars)
	if !containsAll(kCmd, []string{
		`kubectl --context "aks-dev" --namespace "dev-billing" create secret docker-registry "acr-pull"`,
		`--docker-server="myacr.azurecr.io"`,
		`--dry-run=client -o yaml | kubectl --context "aks-dev" --namespace "dev-billing" apply -f -`,
	}) {
		t.Fatalf("unexpected kubectl secret command: %s", kCmd)
	}

	// Kubectl Kustomize apply
	kkCmd := formatKubectlCommand(&pipeline.KubectlStep{
		KubeContext: "aks-dev",
		Namespace:   "dev-billing",
		Kustomize:   "deploy/overlays/dev",
	}, vars)
	if !containsAll(kkCmd, []string{`kubectl --context "aks-dev" --namespace "dev-billing" apply -k "deploy/overlays/dev"`}) {
		t.Fatalf("unexpected kubectl kustomize command: %s", kkCmd)
	}
}

func containsAll(s string, subs []string) bool {
	for _, sub := range subs {
		if !containsSub(s, sub) {
			return false
		}
	}
	return true
}

func containsSub(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexStr(s, sub) >= 0)
}

func indexStr(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestParseVSOAndCompilerIssues(t *testing.T) {
	cmd, ok := ParseVSO("##vso[task.setvariable variable=PackageVersion;isOutput=true]27.1.202612281")
	if !ok {
		t.Fatal("expected VSO match")
	}
	if cmd.Kind != "task.setvariable" || cmd.Properties["variable"] != "PackageVersion" || cmd.Properties["isoutput"] != "true" || cmd.Value != "27.1.202612281" {
		t.Fatalf("unexpected parsed VSO: %+v", cmd)
	}

	cmd2, ok := ParseVSO("##vso[task.logissue type=warning;sourcepath=Foo.cs]Deprecated API used")
	if !ok || cmd2.Kind != "task.logissue" || cmd2.Properties["type"] != "warning" || cmd2.Value != "Deprecated API used" {
		t.Fatalf("unexpected logissue VSO: %+v", cmd2)
	}

	iss, ok := DetectCompilerIssue("src\\Billing\\Invoice.cs(42,10): error CS1002: ; expected [Billing.csproj]", "Build")
	if !ok || iss.Type != "error" || iss.Step != "Build" {
		t.Fatalf("expected compiler error detection, got %+v", iss)
	}
}
