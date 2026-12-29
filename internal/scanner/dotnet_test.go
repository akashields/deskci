package scanner

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScanWorkspaceSharedProjectsAndCake(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(rel, content string) {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("src/Common/Common.csproj", `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net10.0</TargetFramework><PackageId>Suite.Common</PackageId></PropertyGroup></Project>`)
	mustWrite("src/AppA/AppA.csproj", `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net10.0</TargetFramework></PropertyGroup><ItemGroup><ProjectReference Include="..\Common\Common.csproj" /><PackageReference Include="Suite.Foundation" Version="1.0.0-*" /></ItemGroup></Project>`)
	mustWrite("src/AppB/AppB.vbproj", `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net48</TargetFramework></PropertyGroup><ItemGroup><ProjectReference Include="..\Common\Common.csproj" /></ItemGroup></Project>`)

	mustWrite("AppA.sln", `Microsoft Visual Studio Solution File, Format Version 12.00
Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "Common", "src\Common\Common.csproj", "{111}"
EndProject
Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "AppA", "src\AppA\AppA.csproj", "{222}"
EndProject
`)
	mustWrite("AppB.slnx", `<Solution><Project Path="src/Common/Common.csproj" /><Project Path="src/AppB/AppB.vbproj" /></Solution>`)
	mustWrite("build.cake", `Task("Restore").Does(() => {}); Task("Build-AppA").IsDependentOn("Restore").Does(() => {});`)
	mustWrite("build/Build.csproj", `<Project Sdk="Cake.Sdk"><PropertyGroup><TargetFramework>net10.0</TargetFramework></PropertyGroup></Project>`)
	mustWrite("build/Program.cs", `Task("Build-Domain-Billing").Does(() => {}); Task("Test-Domain-Billing").Does(() => {});`)
	mustWrite("ci.cs", "#:sdk Cake.Sdk\nTask(\"QuickSmoke\").Does(() => {});\n")

	res, err := ScanWorkspace(dir, "", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if res.TotalSolutions != 2 || res.TotalProjects != 4 || res.TotalCakeFiles != 3 {
		t.Fatalf("unexpected totals: %+v", res)
	}
	if len(res.SharedProjects) != 1 || res.SharedProjects[0].Project != "src/Common/Common.csproj" || len(res.SharedProjects[0].Solutions) != 2 {
		t.Fatalf("expected Common.csproj detected as shared across 2 solutions, got %+v", res.SharedProjects)
	}
	if len(res.CakeScripts) != 3 {
		t.Fatalf("expected 3 Cake entries (classic .cake, Cake.Sdk .csproj, file-based .cs), got %+v", res.CakeScripts)
	}
}
