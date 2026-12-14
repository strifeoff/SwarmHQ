[CmdletBinding()]
param(
    [string] $Go = 'go',
    [string[]] $Platforms = @('windows-amd64', 'linux-amd64', 'linux-arm64', 'darwin-arm64', 'darwin-amd64', 'windows-arm64')
)
$ErrorActionPreference = 'Stop'
$prevOS, $prevArch, $prevCgo = $env:GOOS, $env:GOARCH, $env:CGO_ENABLED
Push-Location (Join-Path $PSScriptRoot '..')
try {
    $env:CGO_ENABLED = '0'
    $version = (Get-Content -LiteralPath 'VERSION' -First 1).Trim()
    foreach ($platform in $Platforms) {
        if ($platform -notmatch '^(windows|linux|darwin)-(amd64|arm64)$') { throw "Unsupported target $platform" }
        $env:GOOS, $env:GOARCH = $platform.Split('-')
        $extension = if ($env:GOOS -eq 'windows') { '.exe' } else { '' }
        $dir = "build/network-dist/bin/$platform"
        New-Item -ItemType Directory -Force -Path $dir | Out-Null
        Write-Host "Building $platform"
        & $Go build -mod=readonly -trimpath -buildvcs=false -ldflags "-s -w -X main.version=$version-network" -o "$dir/agentum-ui$extension" ./cmd/agentum-ui
        if ($LASTEXITCODE -ne 0) { throw "Desktop build failed for $platform" }
        if ($env:GOOS -ne 'darwin') {
            & $Go build -mod=readonly -trimpath -buildvcs=false -ldflags "-s -w" -o "$dir/agentum-gateway$extension" ./cmd/agentum-gateway
            if ($LASTEXITCODE -ne 0) { throw "Gateway build failed for $platform" }
        }
    }
} finally {
    $env:GOOS, $env:GOARCH, $env:CGO_ENABLED = $prevOS, $prevArch, $prevCgo
    Pop-Location
}
