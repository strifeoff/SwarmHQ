[CmdletBinding()]
param([string] $Go = 'go', [switch] $IncludeGateway)
$ErrorActionPreference = 'Stop'
$prevOS, $prevArch, $prevCgo, $prevAMD64 = $env:GOOS, $env:GOARCH, $env:CGO_ENABLED, $env:GOAMD64
Push-Location (Join-Path $PSScriptRoot '..')
try {
    $env:CGO_ENABLED = '0'
    $env:GOAMD64 = 'v1'
    $version = (Get-Content -LiteralPath 'VERSION' -First 1).Trim()
    $stamp = 'none'
    if (Get-Command git -ErrorAction SilentlyContinue) {
        $head = git rev-parse --short HEAD 2>$null
        if ($LASTEXITCODE -eq 0) {
            $stamp = $head
            if (git status --porcelain -- cmd internal webui VERSION go.mod go.sum) { $stamp += '-dirty' }
        }
    }
    $dir = 'build/network-dist/static-page/bin'
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    foreach ($target in @(
        @{ OS='windows'; Arch='amd64'; File='Agentum.exe' },
        @{ OS='darwin'; Arch='arm64'; File='Agentum-macos-arm64' }
    )) {
        $env:GOOS = $target.OS
        $env:GOARCH = $target.Arch
        Write-Host "Building $env:GOOS/$env:GOARCH desktop $version ($stamp)"
        & $Go build -mod=readonly -trimpath -buildvcs=false -ldflags "-s -w -X main.version=$version -X main.commit=$stamp -X agentum/internal/network.DefaultGateway=https://static-page.ru" -o "$dir/$($target.File)" ./cmd/agentum-ui
        if ($LASTEXITCODE -ne 0) { throw "$env:GOOS/$env:GOARCH desktop build failed" }
    }

    if (-not $IncludeGateway) { return }
    $env:GOOS = 'linux'
    $env:GOARCH = 'amd64'
    Write-Host "Building Linux x64 gateway"
    & $Go build -mod=readonly -trimpath -buildvcs=false -ldflags "-s -w" -o "$dir/agentum-gateway" ./cmd/agentum-gateway
    if ($LASTEXITCODE -ne 0) { throw "Gateway build failed" }
} finally {
    $env:GOOS, $env:GOARCH, $env:CGO_ENABLED, $env:GOAMD64 = $prevOS, $prevArch, $prevCgo, $prevAMD64
    Pop-Location
}
