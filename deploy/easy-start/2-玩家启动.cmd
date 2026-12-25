@echo off
setlocal
chcp 65001 >nul
title QQTang Player
if not exist "%~dp0tools\easy-start.ps1" goto missing
rem PowerShell 7 would pass on module folders that this version cannot use.
set "PSModulePath="
powershell.exe -NoLogo -NoProfile -ExecutionPolicy Bypass -File "%~dp0tools\easy-start.ps1" -Role Player %*
set "RESULT=%errorlevel%"
echo.
if not defined QQTANG_NO_PAUSE pause
exit /b %RESULT%

:missing
echo 请先把整个压缩包解压出来，再双击运行。
echo Please extract the whole ZIP file first.
pause
exit /b 1
