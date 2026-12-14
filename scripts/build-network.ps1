[CmdletBinding()]
param([string] $Go = 'go', [switch] $IncludeGateway)
$ErrorActionPreference = 'Stop'
$prevOS, $prevArch, $prevCgo, $prevAMD64 = $env:GOOS, $env:GOARCH, $env:CGO_ENABLED, $env:GOAMD64
Push-Location (Join-Path $PSScriptRoot '..')
try {
    $env:CGO_ENABLED = '0'
    $env:GOARCH = 'amd64'
    $env:GOAMD64 = 'v1'
    $version = (Get-Content -LiteralPath 'VERSION' -First 1).Trim()
    $dir = 'build/network-dist/static-page/bin'
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    $env:GOOS = 'windows'
    Write-Host "Building Windows x64 desktop"
    & $Go build -mod=readonly -trimpath -buildvcs=false -ldflags "-s -w -X main.version=$version-network -X agentum/internal/network.DefaultGateway=https://static-page.ru" -o "$dir/Agentum.exe" ./cmd/agentum-ui
    if ($LASTEXITCODE -ne 0) { throw "Windows x64 desktop build failed" }

    if (-not $IncludeGateway) { return }
    $env:GOOS = 'linux'
    Write-Host "Building Linux x64 gateway"
    & $Go build -mod=readonly -trimpath -buildvcs=false -ldflags "-s -w" -o "$dir/agentum-gateway" ./cmd/agentum-gateway
    if ($LASTEXITCODE -ne 0) { throw "Gateway build failed" }
} finally {
    $env:GOOS, $env:GOARCH, $env:CGO_ENABLED, $env:GOAMD64 = $prevOS, $prevArch, $prevCgo, $prevAMD64
    Pop-Location
}
