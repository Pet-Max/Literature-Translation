@echo off
REM check.bat - one-shot health check: static analysis + Go tests (incl.
REM pipeline E2E with in-process Go engine + mock LLM) + frontend E2E + third-party notice audit.
REM Options: pass --strict (or set CHECK_STRICT=1) to fail if typst.exe or Node.js is missing and bypass Go test cache.
setlocal
cd /d "%~dp0.."

set "STRICT=0"
if "%CHECK_STRICT%"=="1" set "STRICT=1"
:parse_args
if "%~1"=="" goto :args_done
if /i "%~1"=="--strict" goto :arg_strict
if /i "%~1"=="-Strict" goto :arg_strict
if /i "%~1"=="/strict" goto :arg_strict
echo [!] Unknown argument: %~1
echo Usage: scripts\check.bat [--strict]
exit /b 1

:arg_strict
set "STRICT=1"
shift
goto :parse_args

:args_done
set /a PASS_COUNT=0
set /a FAIL_COUNT=0
set /a SKIP_COUNT=0
set "PASS_ITEMS="
set "FAIL_ITEMS="
set "SKIP_ITEMS="

rem ---- Resolve TYPST_BIN (explicit env var or default build\tools\typst.exe) to an absolute file path ----
set "TYPST_SRC="
set "TYPST_RAW=%TYPST_BIN%"
if defined TYPST_RAW set "TYPST_RAW=%TYPST_RAW:"=%"
if not defined TYPST_RAW goto :try_default_typst
if "%TYPST_RAW%"=="" goto :try_default_typst
call :resolve_exe_file "%TYPST_RAW%" TYPST_ABS TYPST_STATE
if not "%TYPST_STATE%"=="OK" goto :typst_invalid
set "TYPST_SRC=%TYPST_ABS%"
goto :typst_done

:typst_invalid
echo [!] TYPST_BIN does not point to an existing file ^(%TYPST_STATE%^): "%TYPST_RAW%"
exit /b 1

:try_default_typst
call :resolve_exe_file "build\tools\typst.exe" TYPST_ABS TYPST_STATE
if "%TYPST_STATE%"=="OK" set "TYPST_SRC=%TYPST_ABS%"

:typst_done
if not defined TYPST_SRC goto :typst_missing
set "TYPST_BIN=%TYPST_SRC%"
echo [info] using typst.exe: "%TYPST_SRC%"
goto :resolve_node

:typst_missing
set "TYPST_BIN="
if "%STRICT%"=="1" (
    echo [fail] typst.exe not found ^(--strict requires TYPST_BIN or build\tools\typst.exe^)
    set /a FAIL_COUNT+=1
    set "FAIL_ITEMS=%FAIL_ITEMS% real-Typst-and-sidecar-audit(typst.exe-missing)"
) else (
    echo [note] typst.exe not found ^(set TYPST_BIN or run scripts\fetch-typst.ps1^) - real Typst tests and sidecar SHA-256 check skipped
    set /a SKIP_COUNT+=1
    set "SKIP_ITEMS=%SKIP_ITEMS% real-Typst-and-sidecar-audit(typst.exe-missing)"
)

:resolve_node
rem ---- Resolve Node.js (explicit NODE_BIN first, then PATH) to an absolute file path ----
set "NODE_SRC="
set "NODE_RAW=%NODE_BIN%"
if defined NODE_RAW set "NODE_RAW=%NODE_RAW:"=%"
if not defined NODE_RAW goto :try_path_node
if "%NODE_RAW%"=="" goto :try_path_node
call :resolve_exe_file "%NODE_RAW%" NODE_ABS NODE_STATE
if not "%NODE_STATE%"=="OK" goto :node_invalid
set "NODE_SRC=%NODE_ABS%"
goto :node_done

:node_invalid
echo [!] NODE_BIN does not point to an existing file ^(%NODE_STATE%^): "%NODE_RAW%"
exit /b 1

:try_path_node
for /f "delims=" %%I in ('where node 2^>nul') do if not defined NODE_SRC call :pick_path_node "%%~I"

:node_done
if not defined NODE_SRC goto :node_missing
set "NODE_BIN=%NODE_SRC%"
echo [info] using node: "%NODE_SRC%"
goto :run_checks

:node_missing
set "NODE_BIN="
if "%STRICT%"=="1" (
    echo [fail] node not found ^(--strict requires NODE_BIN or node on PATH^)
    set /a FAIL_COUNT+=1
    set "FAIL_ITEMS=%FAIL_ITEMS% frontend-E2E-and-KaTeX-Node-check(node-missing)"
) else (
    echo [note] node not found ^(set NODE_BIN or install Node.js^) - frontend E2E and KaTeX Node cross-check skipped
    set /a SKIP_COUNT+=1
    set "SKIP_ITEMS=%SKIP_ITEMS% frontend-E2E-and-KaTeX-Node-check(node-missing)"
)

:run_checks
echo.
echo [1/4] go vet (Go static analysis)...
go vet ./...
if errorlevel 1 (
    set /a FAIL_COUNT+=1
    set "FAIL_ITEMS=%FAIL_ITEMS% go-vet"
) else (
    set /a PASS_COUNT+=1
    set "PASS_ITEMS=%PASS_ITEMS% go-vet"
)

echo.
if "%STRICT%"=="1" goto :run_test_strict
echo [2/4] go test -p 1 ./... (serial: unit + fuzz seeds + pipeline E2E + Typst when available)...
go test -p 1 ./...
goto :after_test

:run_test_strict
echo [2/4] go test -p 1 -count=1 ./... (serial, uncached: unit + fuzz seeds + pipeline E2E + Typst when available)...
go test -p 1 -count=1 ./...

:after_test
if errorlevel 1 (
    set /a FAIL_COUNT+=1
    set "FAIL_ITEMS=%FAIL_ITEMS% go-test"
) else (
    set /a PASS_COUNT+=1
    set "PASS_ITEMS=%PASS_ITEMS% go-test"
)

echo.
echo [3/4] frontend E2E (node tests/e2e_frontend.mjs)...
if not defined NODE_SRC (
    if "%STRICT%"=="1" (
        echo   [fail] skipped blocked by --strict because node is missing
    ) else (
        echo   [skip] node not installed
    )
    goto :step4
)
"%NODE_SRC%" tests/e2e_frontend.mjs
if errorlevel 1 (
    set /a FAIL_COUNT+=1
    set "FAIL_ITEMS=%FAIL_ITEMS% frontend-E2E"
) else (
    set /a PASS_COUNT+=1
    set "PASS_ITEMS=%PASS_ITEMS% frontend-E2E"
)

:step4
echo.
echo [4/4] third-party notice audit (scripts/verify-notices.ps1)...
if defined TYPST_SRC (
    powershell -NoProfile -ExecutionPolicy Bypass -File "scripts\verify-notices.ps1" -Offline -TypstBinary "%TYPST_SRC%"
) else (
    powershell -NoProfile -ExecutionPolicy Bypass -File "scripts\verify-notices.ps1" -Offline
)
if errorlevel 1 (
    set /a FAIL_COUNT+=1
    set "FAIL_ITEMS=%FAIL_ITEMS% notice-audit"
) else (
    set /a PASS_COUNT+=1
    set "PASS_ITEMS=%PASS_ITEMS% notice-audit"
)

echo.
echo ============================================
echo Check Summary: passed=%PASS_COUNT%, failed=%FAIL_COUNT%, skipped=%SKIP_COUNT%
if defined PASS_ITEMS echo   Passed :%PASS_ITEMS%
if defined FAIL_ITEMS echo   Failed :%FAIL_ITEMS%
if defined SKIP_ITEMS echo   Skipped:%SKIP_ITEMS%
if not "%FAIL_COUNT%"=="0" goto :summary_fail
if not "%SKIP_COUNT%"=="0" goto :summary_skip
echo OK - all checks passed
exit /b 0

:summary_skip
echo OK - executed checks passed; SKIPPED:%SKIP_ITEMS%
exit /b 0

:summary_fail
echo X health check FAILED, see output above
exit /b 1

:pick_path_node
call :resolve_exe_file "%~1" _ND_ABS _ND_STATE
if "%_ND_STATE%"=="OK" set "NODE_SRC=%_ND_ABS%"
goto :eof

:resolve_exe_file
set "%~2="
set "%~3=EMPTY"
set "_RAW=%~1"
if not defined _RAW goto :eof
if "%_RAW%"=="" goto :eof
echo "%_RAW%" | findstr /r "[*?]" >nul
if not errorlevel 1 (
    set "%~3=INVALID"
    goto :eof
)
set "_ABS="
set "_ATTR="
for %%I in ("%_RAW%") do (
    set "_ABS=%%~fI"
    set "_ATTR=%%~aI"
)
set "%~2=%_ABS%"
if not defined _ATTR (
    set "%~3=MISSING"
    goto :eof
)
if "%_ATTR:~0,1%"=="d" (
    set "%~3=ISDIR"
    goto :eof
)
set "%~3=OK"
goto :eof
