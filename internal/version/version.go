// Package version 是 GUI 侧栏经 App.Version() 绑定取用、CLI 横幅直接引用的
// 版本号来源。
// 改版本需同步本文件 + wails.json + build/windows/winres.json +
// build/windows/wails.exe.manifest + build/installer/installer.iss +
// frontend/dist/index.html + .github/ISSUE_TEMPLATE/bug_report.yml，
// 并按 scripts/build.bat 中的说明重新生成 .syso。
package version

const Version = "v1.6.0"

func Display() string { return Version }
