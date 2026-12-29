param(
    [switch]$SkipUI,
    [switch]$SkipTests,
    [switch]$CrossCompile
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $MyInvocation.MyCommand.Path
$DistDir = Join-Path $Root "dist"
New-Item -ItemType Directory -Force -Path $DistDir | Out-Null

# Refresh PATH so newly installed Go / Node are visible
$env:Path = [System.Environment]::GetEnvironmentVariable("Path", "Machine") + ";" + [System.Environment]::GetEnvironmentVariable("Path", "User")

if (-not $SkipUI) {
    Write-Host "==> Building embedded React UI..." -ForegroundColor Cyan
    Push-Location (Join-Path $Root "web")
    try {
        if (-not (Test-Path "node_modules")) {
            npm install
            if ($LASTEXITCODE -ne 0) { throw "npm install failed" }
        }
        npm run build
        if ($LASTEXITCODE -ne 0) { throw "npm run build failed" }
    } finally {
        Pop-Location
    }
}

Push-Location $Root
try {
    if (-not $SkipTests) {
        Write-Host "==> Running Go tests..." -ForegroundColor Cyan
        $env:CGO_ENABLED = "0"
        go test ./... -v
        if ($LASTEXITCODE -ne 0) { throw "go test failed" }
    }

    Write-Host "==> Building Windows binary (dist\deskci.exe)..." -ForegroundColor Cyan
    $env:CGO_ENABLED = "0"
    $env:GOOS = "windows"
    $env:GOARCH = "amd64"
    go build -ldflags="-s -w" -o (Join-Path $DistDir "deskci.exe") ./cmd/deskci
    if ($LASTEXITCODE -ne 0) { throw "Windows build failed" }

    if ($CrossCompile) {
        Write-Host "==> Cross-compiling Linux/WSL binary (dist\deskci-linux-amd64)..." -ForegroundColor Cyan
        $env:CGO_ENABLED = "0"
        $env:GOOS = "linux"
        $env:GOARCH = "amd64"
        go build -ldflags="-s -w" -o (Join-Path $DistDir "deskci-linux-amd64") ./cmd/deskci
        if ($LASTEXITCODE -ne 0) { throw "Linux cross-compile failed" }
    }
} finally {
    Pop-Location
}

Write-Host "==> Build complete!" -ForegroundColor Green
Get-ChildItem $DistDir | Select-Object Name, @{N='MB';E={[math]::Round($_.Length/1MB, 2)}} | Format-Table -AutoSize
