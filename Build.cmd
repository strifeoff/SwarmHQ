@echo off
setlocal
pushd "%~dp0" || exit /b 1
if exist ".toolchain\go\bin\go.exe" (
    set "GOROOT=%CD%\.toolchain\go"
    set "GOPATH=%CD%\.toolchain\gopath"
    set "GOMODCACHE=%CD%\.toolchain\modules"
    set "GOCACHE=%CD%\.toolchain\cache"
    set "PATH=%CD%\.toolchain\go\bin;%PATH%"
)
where go >nul 2>nul || (echo Install Go 1.25 or newer. & goto failed)
python -B -c "import sys; sys.exit(sys.version_info < (3, 9))" >nul 2>nul || (echo Install Python 3.9 or newer to build the ZIP. & goto failed)
set "CGO_ENABLED=0"
set "GOOS=windows"
set "GOARCH=amd64"
set "GOAMD64=v1"
set /p "version="<VERSION
set "stamp=local"
for /f %%G in ('git rev-parse --short HEAD 2^>nul') do set "stamp=%%G"
if not exist build\windows-amd64 mkdir build\windows-amd64
set "out=build\windows-amd64\Agentum.exe"
go build -mod=readonly -trimpath -buildvcs=false -ldflags "-s -w -X main.version=%version% -X main.commit=%stamp% -X agentum/internal/network.DefaultGateway=https://static-page.ru" -o "%out%.new" ./cmd/agentum-ui || goto failed
python -B scripts\package-network.py --publish-windows || goto failed
popd
exit /b 0
:failed
echo Build failed. Close Agentum and check the messages above.
popd
if not defined CI pause
exit /b 1
