@echo off
setlocal EnableExtensions DisableDelayedExpansion
pushd "%~dp0" || exit /b 1
set "arch=%PROCESSOR_ARCHITECTURE%"
if defined PROCESSOR_ARCHITEW6432 set "arch=%PROCESSOR_ARCHITEW6432%"
if /i "%arch%"=="AMD64" goto amd64
if /i "%arch%"=="ARM64" goto arm64
echo Unsupported Windows architecture: "%arch%" 1>&2
popd
exit /b 1

:amd64
set "arch=amd64"
goto select
:arm64
set "arch=arm64"
:select
rem Start the web interface when the first argument is --ui or -ui.
set "app=agentum"
if /i "%~1"=="--ui" goto ui
if /i "%~1"=="-ui" goto ui
goto launch
:ui
set "app=agentum-ui"
shift
:launch
".\bin\windows-%arch%\%app%.exe" %*
set "rc=%errorlevel%"
popd
exit /b %rc%
