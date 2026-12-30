#ifndef MyAppVersion
  #define MyAppVersion "8.0.0"
#endif
#ifndef MyAppTag
  #define MyAppTag "v8.0.0"
#endif

#define MyAppName "BIO Playout"
#define MyAppPublisher "BIO Playout"
#define MyAppExeName "BioPlayout.exe"

[Setup]
AppId={{8D4F6F9E-4A2B-4E1C-9B2D-7C8E5A31F801}
AppName={#MyAppName}
AppVersion={#MyAppVersion}
AppVerName={#MyAppName} {#MyAppTag}
AppPublisher={#MyAppPublisher}
DefaultDirName={localappdata}\Programs\BIO Playout
DefaultGroupName={#MyAppName}
PrivilegesRequired=lowest
OutputDir=..\dist
OutputBaseFilename=BioPlayout-Setup-{#MyAppTag}
Compression=lzma2/max
SolidCompression=yes
WizardStyle=modern
CloseApplications=yes
CloseApplicationsFilter={#MyAppExeName}
RestartApplications=no
SetupIconFile=bioplayout.ico
UninstallDisplayIcon={app}\{#MyAppExeName}
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible

[Languages]
Name: "turkish"; MessagesFile: "compiler:Languages\Turkish.isl"
Name: "english"; MessagesFile: "compiler:Default.isl"

[Types]
Name: "full"; Description: "Tam kurulum (CasparCG Server dahil)"
Name: "compact"; Description: "Standart kurulum"
Name: "custom"; Description: "Ozel kurulum"; Flags: iscustom

[Components]
Name: "core"; Description: "BIO Playout ve yardimci araclar (yt-dlp, Deno, FFprobe)"; Types: full compact custom; Flags: fixed
#if DirExists("..\bundle-tools\casparcg")
Name: "casparcg"; Description: "CasparCG Server (Basliksiz profesyonel yayin motoru - NDI/SDI/HTML5 dahil)"; Types: full
#endif

[Tasks]
Name: "desktopicon"; Description: "Masaustu kisayolu olustur"; GroupDescription: "Ek gorevler:"

[Dirs]
Name: "{app}\configs"
Name: "{app}\data"
Name: "{app}\data\hls"
Name: "{app}\data\media"
Name: "{app}\data\media\uploads"
Name: "{app}\data\rtuk_quarantine"
Name: "{app}\data\rtuk_spots"
Name: "{app}\tools"
Name: "{app}\tools\casparcg"
Name: "{app}\data\casparcg"
Name: "{app}\data\casparcg\logs"
Name: "{app}\data\casparcg\data"
Name: "{app}\data\casparcg\templates"
Name: "{app}\data\casparcg\cef_cache"

[Files]
Source: "..\dist\BioPlayout.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\configs\config.yaml"; DestDir: "{app}\configs"; Flags: onlyifdoesntexist uninsneveruninstall
Source: "..\run.bat"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\bundle-tools\ffmpeg.exe"; DestDir: "{app}\tools"; Flags: ignoreversion
Source: "..\bundle-tools\ffprobe.exe"; DestDir: "{app}\tools"; Flags: ignoreversion
Source: "..\bundle-tools\yt-dlp.exe"; DestDir: "{app}\tools"; Flags: ignoreversion
Source: "..\bundle-tools\deno.exe"; DestDir: "{app}\tools"; Flags: ignoreversion
#if DirExists("..\bundle-tools\casparcg")
Source: "..\bundle-tools\casparcg\*"; DestDir: "{app}\tools\casparcg"; Flags: ignoreversion recursesubdirs createallsubdirs; Components: casparcg
#endif

[InstallDelete]
Type: files; Name: "{app}\tools\NDI6Runtime.exe"
Type: files; Name: "{app}\tools\casparcg\ffmpeg.exe"
Type: files; Name: "{app}\tools\casparcg\ffprobe.exe"
Type: files; Name: "{app}\tools\casparcg\casparcg.config"
Type: files; Name: "{app}\tools\casparcg\casparcg.exp"
Type: files; Name: "{app}\tools\casparcg\casparcg.lib"
Type: files; Name: "{app}\tools\casparcg\casparcg_auto_restart.bat"
Type: files; Name: "{app}\tools\casparcg\CHANGELOG.md"
Type: files; Name: "{app}\tools\casparcg\README.md"
Type: files; Name: "{app}\tools\casparcg\casparcg-scanner*.exe"
Type: files; Name: "{app}\tools\casparcg\cg20.fth.*"

[Icons]
Name: "{group}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; Parameters: "-config configs\config.yaml"; WorkingDir: "{app}"
Name: "{group}\{#MyAppName} (Web Paneli)"; Filename: "http://localhost:3000/"
Name: "{group}\{#MyAppName} Kaldir"; Filename: "{uninstallexe}"
Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; Parameters: "-config configs\config.yaml"; WorkingDir: "{app}"; Tasks: desktopicon

[Run]
Filename: "{app}\{#MyAppExeName}"; Parameters: "-config configs\config.yaml"; WorkingDir: "{app}"; Description: "{#MyAppName} uygulamasini simdi baslat"; Flags: nowait postinstall skipifsilent
