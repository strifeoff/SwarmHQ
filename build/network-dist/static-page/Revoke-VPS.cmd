@echo off
setlocal
title Agentum - Revoke temporary SSH access
"%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe" -NoLogo -NoProfile -File "%~dp0Connect-VPS.ps1" -Revoke
set "result=%ERRORLEVEL%"
pause
exit /b %result%
