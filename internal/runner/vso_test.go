package runner

import "testing"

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
