@echo off
setlocal EnableExtensions EnableDelayedExpansion
pushd "%~dp0" || exit /b 1
rem Double-click start of Agentum: opens the web interface in role-chat mode —
rem a fresh chat where you add roles from the interface, each with a provider
rem and a model picked from dropdowns, and the main role delegates tasks to the
rem others. The settings file is created when missing and the workspace is this
rem folder. Use --selfdev to run the self-development project instead (the agent
rem edits its own repository on the dev contour), --cli for the console chat.
rem Arguments after the script flags go to the program.
set "keep=0"
set "app=agentum-ui"
set "selfdev=0"
set "progargs="
:parse_args
if "%~1"=="" goto args_done
set "arg=%~1"
if /i "!arg!"=="--keep-terminal" set "keep=1"
if /i "!arg!"=="--cli" set "app=agentum"
if /i "!arg!"=="--selfdev" set "selfdev=1"
if /i "!arg:~0,2!"=="--" goto skip_arg
set "progargs=!progargs! %1"
:skip_arg
shift
goto parse_args
:args_done
rem The optional secrets.env holds KEY=VALUE lines with the API keys of the
rem providers (no "export" prefix on Windows); the file is gitignored and
rem never part of the repository.
if exist secrets.env (
    for /f "usebackq eol=# tokens=1,* delims==" %%K in ("secrets.env") do set "%%K=%%L"
)
if not exist settings.json (
    (
        echo {
        echo   "model": "lan/main",
        echo   "providers": [
        echo     { "name": "lan", "endpoint": "http://127.0.0.1:11434/v1", "models": [] }
        echo   ]
        echo }
    ) > settings.json
    echo Создан settings.json с настройкой по умолчанию ^(сервер http://127.0.0.1:11434/v1^).
    echo Адрес сервера — в settings.json; провайдеры и модели — в интерфейсе.
)
rem The self-development project needs its specification and a git repository.
if "%selfdev%"=="1" (
    if not exist selfdev.json (
        echo Нет selfdev.json рядом со скриптом — запускайте из корня репозитория Agentum. 1>&2
        popd
        exit /b 1
    )
    if not exist .git (
        where git >nul 2>nul
        if not errorlevel 1 (
            git init -q
            echo Выполнен git init: саморазработка требует git-репозиторий; сделайте первый коммит.
        ) else (
            echo ВНИМАНИЕ: нет каталога .git и команды git — саморазработка откажется запускаться; установите git. 1>&2
        )
    )
)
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
set "bin=portable\bin\windows-%arch%\%app%.exe"
if exist "%bin%" goto launch
set "release=build\releases\Agentum-windows-amd64.zip"
if "%arch%"=="amd64" if "%app%"=="agentum-ui" if exist "%release%" (
    set "bin=build\runtime\Agentum\Agentum.exe"
    goto launch
)
set "bin=build\dev\windows-%arch%\%app%.exe"
if exist "%bin%" goto launch
rem Nothing is built yet: go run builds and starts the current code.
where go >nul 2>nul
if errorlevel 1 (
    echo Бинарник не найден и Go нет в PATH. Соберите: sh scripts/build.sh 1>&2
    popd
    exit /b 1
)
if "%selfdev%"=="1" (
    go run ./cmd/%app% -contour dev -config settings.json -project selfdev.json %progargs%
) else (
    go run ./cmd/%app% -config settings.json -workspace . %progargs%
)
set "rc=%errorlevel%"
popd
exit /b %rc%
:launch
rem The console window is what the app start exists to avoid: it stays on
rem screen for the whole run and closes only when the program ends. So the
rem interface is started detached and this script leaves at once, which is
rem what makes the stock console close itself with no setting to change.
rem An interface that is already running is left alone: the record of its
rem process says so, and a second one would only be refused anyway.
set "running=0"
rem The record of a running interface lives in the state directory of the
rem contour this start would use.
set "statedir=.agentum"
if "%selfdev%"=="1" set "statedir=.agentum-dev"
if "%keep%"=="0" if exist "%statedir%\ui.pid" (
    set /p "UIPID="<"%statedir%\ui.pid"
    if defined UIPID (
        tasklist /FI "PID eq !UIPID!" 2>nul | find "!UIPID!" >nul && set "running=1"
    )
)
if "%bin%"=="build\runtime\Agentum\Agentum.exe" if "%running%"=="0" (
    if not exist "build\runtime" mkdir "build\runtime"
    tar.exe -xf "%release%" -C "build\runtime" Agentum/Agentum.exe || exit /b 1
)
if "%selfdev%"=="1" (set "runargs=-config settings.json -project selfdev.json -contour dev") else (set "runargs=-config settings.json -workspace .")
if "%keep%"=="1" (
    "%bin%" %runargs% %progargs%
    set "rc=%errorlevel%"
    popd
    exit /b %rc%
)
if "%running%"=="1" (
    echo Agentum уже запущен — окно интерфейса выводится на передний план.
    popd
    exit /b 0
)
start "" "%bin%" %runargs% %progargs%
popd
exit /b 0
