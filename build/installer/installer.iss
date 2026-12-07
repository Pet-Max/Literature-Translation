; Literature Translation 安装器（Inno Setup 6）。
; 由 package.bat 或发布工作流传入 AppVersion；PayloadDir 可选，默认读取打包暂存目录。
; 安装到用户可写目录（不弹 UAC），归档默认跟随 exe——程序与文献库自包含。

#define AppName "Literature Translation"
#ifndef AppVersion
#define AppVersion "1.6.0"
#endif
#ifndef PayloadDir
#define PayloadDir "..\package\Literature-Translation"
#endif

[Setup]
AppId={{8F4C2A6E-1D3B-4E7F-9A2C-5B6D8E1F3A90}}
AppName={#AppName}
AppVersion={#AppVersion}
AppVerName={#AppName} v{#AppVersion}
AppPublisher=Pet-Max
AppPublisherURL=https://github.com/Pet-Max/Literature-Translation
DefaultDirName={localappdata}\Programs\{#AppName}
PrivilegesRequired=lowest
DefaultGroupName={#AppName}
DisableProgramGroupPage=yes
OutputDir=..\bin
OutputBaseFilename=Literature-Translation-Setup-v{#AppVersion}-windows-amd64
SetupIconFile=..\windows\icon.ico
UninstallDisplayIcon={app}\Literature-Translation.exe
Compression=lzma2/max
SolidCompression=yes
WizardStyle=modern
LicenseFile=..\..\LICENSE
CloseApplications=yes
DirExistsWarning=no

[Languages]
; 使用仓库内的简体中文语言文件，不依赖构建环境安装的语言包。来源及署名见文件头。
Name: "chinesesimplified"; MessagesFile: "ChineseSimplified.isl"

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"; Flags: unchecked

[InstallDelete]
; 许可与第三方声明统一置于 {app}\licenses，Typst 独立置于 {app}\typst。
; 覆盖升级时先清理旧版残留（v1.5.0 {app}\licenses 旧拆分文件、v1.5.1 根目录 LICENSE / THIRD_PARTY_NOTICES.txt，以及早期开发构建根目录 typst.exe），绝不影响文献库与配置。
Type: filesandordirs; Name: "{app}\licenses"
Type: files; Name: "{app}\LICENSE"
Type: files; Name: "{app}\THIRD_PARTY_NOTICES.txt"
Type: files; Name: "{app}\typst.exe"

[Files]
Source: "{#PayloadDir}\Literature-Translation.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#PayloadDir}\typst\typst.exe"; DestDir: "{app}\typst"; Flags: ignoreversion
Source: "{#PayloadDir}\licenses\LICENSE"; DestDir: "{app}\licenses"; Flags: ignoreversion
Source: "{#PayloadDir}\licenses\THIRD_PARTY_NOTICES.txt"; DestDir: "{app}\licenses"; Flags: ignoreversion

[Icons]
Name: "{group}\{#AppName}"; Filename: "{app}\Literature-Translation.exe"
Name: "{autodesktop}\{#AppName}"; Filename: "{app}\Literature-Translation.exe"; Tasks: desktopicon

[Run]
Filename: "{app}\Literature-Translation.exe"; Description: "{cm:LaunchProgram,{#AppName}}"; Flags: nowait postinstall skipifsilent
