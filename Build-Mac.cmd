@echo off
setlocal
pushd "%~dp0" || exit /b 1
where python >nul 2>nul || (echo Install Python 3.9 or newer. & goto failed)
python -B scripts\package-network.py --build-mac || goto failed
popd
exit /b 0
:failed
popd
echo Mac build failed. Check the messages above.
if not defined CI pause
exit /b 1
