@echo off
rem Literature Translation one-click build - produces build\bin\Literature-Translation.exe with embedded icon and version info.
rem Both come from rsrc_windows_amd64.syso in the project root, which is generated from
rem build\windows\winres.json (icon groups #1/#2/#3 from the icon-*.png set, manifest, version info).
rem
rem WHEN BUMPING THE VERSION: sync all targets listed in internal\version\version.go
rem (wails.json, winres.json, wails.exe.manifest, installer.iss, index.html, .github/ISSUE_TEMPLATE/bug_report.yml),
rem then regenerate and commit the syso BEFORE tagging - release workflow checks exe == tag:
rem   go run github.com/tc-hib/go-winres@v0.3.3 make --in build/windows/winres.json --arch amd64
rem (plain "rsrc -ico ..." regenerates the icon only and would silently drop version info.)
cd /d "%~dp0.."
go build -trimpath -tags desktop,production -ldflags "-H windowsgui" -o "build/bin/Literature-Translation.exe" .
if %errorlevel%==0 (echo BUILD OK: build\bin\Literature-Translation.exe) else (echo BUILD FAILED)
