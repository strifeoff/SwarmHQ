@echo off
setlocal
title Agentum - SSH deploy@195.208.2.195
"%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe" -NoLogo -NoProfile -File "%~dp0Connect-VPS.ps1"
set "result=%ERRORLEVEL%"
pause
exit /b %result%
