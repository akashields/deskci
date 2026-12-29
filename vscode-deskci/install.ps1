param(
    [switch]$Uninstall
)

$ErrorActionPreference = "Stop"
$ExtDir = Join-Path $env:USERPROFILE ".vscode\extensions\akashields.deskci-vscode-0.1.0"
$SrcDir = Split-Path -Parent $MyInvocation.MyCommand.Path

if ($Uninstall) {
    if (Test-Path $ExtDir) {
        Remove-Item $ExtDir -Recurse -Force
        Write-Host "Uninstalled DeskCI VS Code extension from $ExtDir" -ForegroundColor Yellow
    } else {
        Write-Host "DeskCI VS Code extension is not installed."
    }
    exit 0
}

# Sync latest canonical schema before sideloading
$CanonicalSchema = Join-Path (Split-Path -Parent $SrcDir) "internal\server\deskci.schema.json"
$LocalSchemaDir = Join-Path $SrcDir "schemas"
New-Item -ItemType Directory -Force -Path $LocalSchemaDir | Out-Null
if (Test-Path $CanonicalSchema) {
    Copy-Item $CanonicalSchema (Join-Path $LocalSchemaDir "deskci.schema.json") -Force
}

if (Test-Path $ExtDir) {
    Remove-Item $ExtDir -Recurse -Force
}
Copy-Item $SrcDir $ExtDir -Recurse -Force
Write-Host "Sideloaded DeskCI VS Code extension into $ExtDir" -ForegroundColor Green
Write-Host "Reload VS Code (Ctrl+Shift+P -> 'Developer: Reload Window')." -ForegroundColor Cyan
Write-Host "Tip: Install the 'YAML' extension (redhat.vscode-yaml) for live schema autocomplete & hover docs." -ForegroundColor Gray
