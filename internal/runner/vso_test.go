package runner

import (
	"testing"

	"github.com/akashields/deskci/internal/pipeline"
)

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
