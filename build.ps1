<#
.SYNOPSIS
  Builds the portable WinMCP Agent executable.

.EXAMPLE
  .\build.ps1                         # version from VERSION file
  .\build.ps1 -Version 1.2.0          # explicit version
  .\build.ps1 -FleetToken (Get-Content .\fleet-token.txt)   # bake a shared token for all PCs
  .\build.ps1 -Arch 386               # 32-bit build for old POS hardware
#>
param(
    [string]$Version = (Get-Content -Raw "$PSScriptRoot\VERSION").Trim(),
    [string]$FleetToken = "",
    [ValidateSet("amd64", "386", "arm64")]
    [string]$Arch = "amd64"
)
$ErrorActionPreference = "Stop"
Set-Location $PSScriptRoot

if ($Version -notmatch '^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$') { throw "Version '$Version' is not semver (x.y.z)" }
if ($FleetToken -and $FleetToken.Length -lt 16) { throw "FleetToken must be at least 16 characters" }

$commit = (git rev-parse --short HEAD 2>$null)
if (-not $commit) { $commit = "nogit" }
if (git status --porcelain 2>$null) { $commit += "-dirty" }
$date = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
$numeric = ($Version -split '-')[0]

$winres = Join-Path (go env GOPATH) "bin\go-winres.exe"
if (-not (Test-Path $winres)) {
    Write-Host "Installing go-winres..."
    go install github.com/tc-hib/go-winres@latest
}

Write-Host "==> Embedding icon and version resources (v$Version, $Arch)"
if (-not (Test-Path assets/icon.ico)) { go run ./tools/genicon assets }
Remove-Item cmd/winmcp-agent/*.syso -ErrorAction SilentlyContinue
& $winres simply `
    --arch $Arch `
    --out cmd/winmcp-agent/rsrc `
    --manifest gui `
    --icon assets/icon.ico `
    --product-name "WinMCP Agent" `
    --file-description "WinMCP Agent - remote Windows diagnostics over NetBird" `
    --product-version "$numeric.0" `
    --file-version "$numeric.0" `
    --original-filename "winmcp-agent.exe" `
    --copyright "(c) $((Get-Date).Year)"
if ($LASTEXITCODE -ne 0) { throw "go-winres failed" }

$pkg = "winmcp/internal/buildinfo"
$ldflags = "-s -w -H=windowsgui -X $pkg.Version=$Version -X $pkg.Commit=$commit -X $pkg.Date=$date"
if ($FleetToken) { $ldflags += " -X $pkg.DefaultToken=$FleetToken" }

$outDir = "dist\$Version"
New-Item -ItemType Directory -Force $outDir | Out-Null
$suffix = if ($Arch -eq "amd64") { "" } else { "-$Arch" }
$out = "$outDir\winmcp-agent$suffix.exe"

Write-Host "==> Building $out"
$env:GOOS = "windows"; $env:GOARCH = $Arch; $env:CGO_ENABLED = "0"
go build -trimpath -ldflags $ldflags -o $out ./cmd/winmcp-agent
if ($LASTEXITCODE -ne 0) { throw "go build failed" }

$hash = (Get-FileHash $out -Algorithm SHA256).Hash.ToLower()
"$hash  $(Split-Path $out -Leaf)" | Set-Content "$out.sha256" -Encoding ascii
Write-Host "==> Done: $out ($([math]::Round((Get-Item $out).Length / 1MB, 1)) MB)"
Write-Host "    sha256 $hash"
if ($FleetToken) { Write-Host "    Fleet token baked in: keep this binary private." -ForegroundColor Yellow }
