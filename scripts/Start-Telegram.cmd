@echo off
setlocal
chcp 65001 >nul
title Agentum Operator
python -B "%~dp0telegram_operator.py"
if errorlevel 1 pause
