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
Name: "full"; Description: "Tam kurulum (CasparCG ve NDI dahil)"
Name: "compact"; Description: "Standart kurulum (yalnizca FFmpeg)"
Name: "custom"; Description: "Ozel kurulum"; Flags: iscustom

[Components]
Name: "core"; Description: "BIO Playout ve temel yayin araclari (FFmpeg, FFprobe, yt-dlp, Deno)"; Types: full compact custom; Flags: fixed
#if DirExists("..\bundle-tools\casparcg")
Name: "casparcg"; Description: "CasparCG Server (Basliksiz profesyonel yayin motoru - ek pencere acilmaz)"; Types: full
#endif
#if FileExists("..\bundle-tools\NDI6Runtime.exe")
Name: "ndi"; Description: "NDI icin gerekli bilesen (NDI 6 Runtime - dogrudan ag yayini)"; Types: full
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
#if FileExists("..\bundle-tools\NDI6Runtime.exe")
Source: "..\bundle-tools\NDI6Runtime.exe"; DestDir: "{app}\tools"; Flags: ignoreversion; Components: ndi
#endif

[Icons]
Name: "{group}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; Parameters: "-config configs\config.yaml"; WorkingDir: "{app}"
Name: "{group}\{#MyAppName} (Web Paneli)"; Filename: "http://localhost:3000/"
Name: "{group}\{#MyAppName} Kaldir"; Filename: "{uninstallexe}"
Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; Parameters: "-config configs\config.yaml"; WorkingDir: "{app}"; Tasks: desktopicon

[Run]
#if FileExists("..\bundle-tools\NDI6Runtime.exe")
Filename: "{app}\tools\NDI6Runtime.exe"; Parameters: "/SP- /VERYSILENT /SUPPRESSMSGBOXES /NORESTART"; StatusMsg: "NDI icin gerekli bilesen (NDI 6 Runtime) kuruluyor..."; Flags: waituntilterminated runhidden skipifdoesntexist; Components: ndi
#endif
Filename: "{app}\{#MyAppExeName}"; Parameters: "-config configs\config.yaml"; WorkingDir: "{app}"; Description: "{#MyAppName} uygulamasini simdi baslat"; Flags: nowait postinstall skipifsilent
