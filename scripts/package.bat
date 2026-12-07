@echo off
REM package.bat - produces two local artifacts from one payload via scripts\package.ps1:
REM   portable  build\bin\Literature-Translation-<ver>-windows-amd64-portable.zip
REM   installer build\bin\Literature-Translation-Setup-<ver>-windows-amd64.exe (needs Inno Setup 6)
REM payload: Literature-Translation.exe, typst\typst.exe, licenses\LICENSE, licenses\THIRD_PARTY_NOTICES.txt (audit files kept in build\package\audit)
REM Options: pass --no-pause (or set PACKAGE_NO_PAUSE=1 / CI=true) to disable pausing when double-clicked on failure.
setlocal
cd /d "%~dp0.."
chcp 65001 >nul

set "NO_PAUSE=0"
if defined CI set "NO_PAUSE=1"
if defined GITHUB_ACTIONS set "NO_PAUSE=1"
if "%PACKAGE_NO_PAUSE%"=="1" set "NO_PAUSE=1"

:parse_args
if "%~1"=="" goto :run_pkg
if /i "%~1"=="--no-pause" goto :arg_no_pause
if /i "%~1"=="-NoPause" goto :arg_no_pause
if /i "%~1"=="/nopause" goto :arg_no_pause
echo [!] Unknown argument: %~1
echo Usage: scripts\package.bat [--no-pause]
set "PKG_EXIT=1"
goto :after_pkg

:arg_no_pause
set "NO_PAUSE=1"
shift
goto :parse_args

:run_pkg
powershell -NoProfile -ExecutionPolicy Bypass -File "scripts\package.ps1"
set "PKG_EXIT=%ERRORLEVEL%"

:after_pkg
if "%PKG_EXIT%"=="0" goto :finish
echo.
echo [!] Packaging failed ^(exit code %PKG_EXIT%^).
if not "%NO_PAUSE%"=="0" goto :finish
echo %cmdcmdline% | "%SystemRoot%\System32\find.exe" /i "%~nx0" >nul
if not errorlevel 1 pause

:finish
endlocal & exit /b %PKG_EXIT%
