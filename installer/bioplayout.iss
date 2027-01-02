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

#define CasparCGBuildTag "master-31b6ef7"
#define CasparCGDownloadURL "https://casparcg.com/builds/CasparCG%20Server/master/casparcg-server-31b6ef7ec7181832d04d3ca0aa395e502ca62202-windows.zip"
#define YtDlpDownloadURL "https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp.exe"
#define DenoDownloadURL "https://github.com/denoland/deno/releases/latest/download/deno-x86_64-pc-windows-msvc.zip"

[Types]
Name: "full"; Description: "Tam kurulum (BIO Playout + CasparCG Server)"

[Components]
Name: "core"; Description: "BIO Playout ve yardimci araclar (yt-dlp, Deno - yoksa kurulumda indirilir)"; Types: full; Flags: fixed
Name: "casparcg"; Description: "CasparCG Server + FFmpeg/FFprobe (yoksa kurulumda otomatik indirilir)"; Types: full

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
Source: "..\bundle-tools\ffmpeg.exe"; DestDir: "{app}\tools"; Flags: ignoreversion skipifsourcedoesntexist
Source: "..\bundle-tools\ffprobe.exe"; DestDir: "{app}\tools"; Flags: ignoreversion skipifsourcedoesntexist
Source: "..\bundle-tools\yt-dlp.exe"; DestDir: "{app}\tools"; Flags: ignoreversion skipifsourcedoesntexist
Source: "..\bundle-tools\deno.exe"; DestDir: "{app}\tools"; Flags: ignoreversion skipifsourcedoesntexist

[InstallDelete]
Type: files; Name: "{app}\tools\NDI6Runtime.exe"
Type: files; Name: "{app}\tools\ffmpeg.exe"; Check: ShouldCleanCasparCGDir
Type: files; Name: "{app}\tools\ffprobe.exe"; Check: ShouldCleanCasparCGDir
Type: filesandordirs; Name: "{app}\tools\casparcg"; Check: ShouldCleanCasparCGDir
Type: filesandordirs; Name: "{app}\data\casparcg\cef_cache"; Check: ShouldCleanCasparCGDir

[Icons]
Name: "{group}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; Parameters: "-config configs\config.yaml"; WorkingDir: "{app}"
Name: "{group}\{#MyAppName} (Web Paneli)"; Filename: "http://localhost:3000/"
Name: "{group}\{#MyAppName} Kaldir"; Filename: "{uninstallexe}"
Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; Parameters: "-config configs\config.yaml"; WorkingDir: "{app}"; Tasks: desktopicon

[Run]
Filename: "{app}\{#MyAppExeName}"; Parameters: "-config configs\config.yaml"; WorkingDir: "{app}"; Description: "{#MyAppName} uygulamasini simdi baslat"; Flags: nowait postinstall skipifsilent

[Code]
var
  DownloadPage: TDownloadWizardPage;
  CasparZipReady: Boolean;
  YtDlpReady: Boolean;
  DenoZipReady: Boolean;

function ShouldCleanCasparCGDir: Boolean;
begin
  Result := CasparZipReady;
end;

function IsCasparCGInstalledAndCurrent: Boolean;
var
  ExePath, MarkerPath: String;
  MarkerBytes: AnsiString;
begin
  ExePath := ExpandConstant('{app}\tools\casparcg\casparcg.exe');
  MarkerPath := ExpandConstant('{app}\tools\casparcg\.bio_caspar_build');
  Result := False;
  if FileExists(ExePath) and FileExists(MarkerPath) then begin
    if LoadStringFromFile(MarkerPath, MarkerBytes) then begin
      Result := Trim(String(MarkerBytes)) = '{#CasparCGBuildTag}';
    end;
  end;
end;

function IsToolInstalled(const FileName: String): Boolean;
begin
  Result := FileExists(ExpandConstant('{app}\tools\' + FileName));
end;

function OnDownloadProgress(const Url, FileName: String; const Progress, ProgressMax: Int64): Boolean;
begin
  if ProgressMax > 0 then
    Log(Format('Indiriliyor %s: %d / %d', [FileName, Progress, ProgressMax]));
  Result := True;
end;

function EscapePS(const S: String): String;
begin
  Result := S;
  StringChangeEx(Result, '''', '''''', True);
end;

procedure InitializeWizard;
begin
  CasparZipReady := False;
  YtDlpReady := False;
  DenoZipReady := False;
  DownloadPage := CreateDownloadPage(
    'Gerekli Bilesenler Indiriliyor',
    'Eksik yayin motoru ve yardimci araclar indiriliyor (kurulu olanlar atlanir)...',
    @OnDownloadProgress
  );
end;

function NextButtonClick(CurPageID: Integer): Boolean;
var
  NeedCaspar, NeedYtDlp, NeedDeno: Boolean;
begin
  if CurPageID = wpReady then begin
    CasparZipReady := False;
    YtDlpReady := False;
    DenoZipReady := False;

    NeedCaspar := WizardIsComponentSelected('casparcg') and (not IsCasparCGInstalledAndCurrent);
    NeedYtDlp := not IsToolInstalled('yt-dlp.exe');
    NeedDeno := not IsToolInstalled('deno.exe');

    if (not NeedCaspar) and (not NeedYtDlp) and (not NeedDeno) then begin
      Log('CasparCG, yt-dlp ve Deno zaten kurulu; indirme adimi atlandi.');
      Result := True;
      Exit;
    end;

    DownloadPage.Clear;
    if NeedCaspar then
      DownloadPage.Add('{#CasparCGDownloadURL}', 'casparcg-server.zip', '');
    if NeedYtDlp then
      DownloadPage.Add('{#YtDlpDownloadURL}', 'yt-dlp.exe', '');
    if NeedDeno then
      DownloadPage.Add('{#DenoDownloadURL}', 'deno.zip', '');

    DownloadPage.Show;
    try
      try
        DownloadPage.Download;
        if NeedCaspar then
          CasparZipReady := FileExists(ExpandConstant('{tmp}\casparcg-server.zip'));
        if NeedYtDlp then
          YtDlpReady := FileExists(ExpandConstant('{tmp}\yt-dlp.exe'));
        if NeedDeno then
          DenoZipReady := FileExists(ExpandConstant('{tmp}\deno.zip'));
        Result := True;
      except
        if DownloadPage.AbortedByUser then begin
          Log('Tool download aborted by user.');
          Result := False;
        end else begin
          if NeedCaspar then
            CasparZipReady := FileExists(ExpandConstant('{tmp}\casparcg-server.zip'));
          if NeedYtDlp then
            YtDlpReady := FileExists(ExpandConstant('{tmp}\yt-dlp.exe'));
          if NeedDeno then
            DenoZipReady := FileExists(ExpandConstant('{tmp}\deno.zip'));
          SuppressibleMsgBox(
            'Bazi bilesenler indirilemedi (' + GetExceptionMessage + '). Kurulum devam edecek; uygulama acildiginda eksik araclar tekrar indirilebilir.',
            mbError, MB_OK, IDOK
          );
          Result := True;
        end;
      end;
    finally
      DownloadPage.Hide;
    end;
  end else
    Result := True;
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  Result := '';
  if not WizardSilent then
    Exit;

  if WizardIsComponentSelected('casparcg') and (not IsCasparCGInstalledAndCurrent) and (not CasparZipReady) then begin
    try
      DownloadTemporaryFile('{#CasparCGDownloadURL}', 'casparcg-server.zip', '', @OnDownloadProgress);
      CasparZipReady := FileExists(ExpandConstant('{tmp}\casparcg-server.zip'));
    except
      Log('Silent CasparCG download failed: ' + GetExceptionMessage);
      CasparZipReady := False;
    end;
  end;
  if (not IsToolInstalled('yt-dlp.exe')) and (not YtDlpReady) then begin
    try
      DownloadTemporaryFile('{#YtDlpDownloadURL}', 'yt-dlp.exe', '', @OnDownloadProgress);
      YtDlpReady := FileExists(ExpandConstant('{tmp}\yt-dlp.exe'));
    except
      Log('Silent yt-dlp download failed: ' + GetExceptionMessage);
      YtDlpReady := False;
    end;
  end;
  if (not IsToolInstalled('deno.exe')) and (not DenoZipReady) then begin
    try
      DownloadTemporaryFile('{#DenoDownloadURL}', 'deno.zip', '', @OnDownloadProgress);
      DenoZipReady := FileExists(ExpandConstant('{tmp}\deno.zip'));
    except
      Log('Silent deno download failed: ' + GetExceptionMessage);
      DenoZipReady := False;
    end;
  end;
end;

procedure InstallDownloadedYtDlp;
var
  SrcPath, DstPath: String;
begin
  SrcPath := ExpandConstant('{tmp}\yt-dlp.exe');
  DstPath := ExpandConstant('{app}\tools\yt-dlp.exe');
  if not FileExists(SrcPath) then
    Exit;
  ForceDirectories(ExpandConstant('{app}\tools'));
  if FileCopy(SrcPath, DstPath, False) then
    Log('yt-dlp.exe copied to ' + DstPath)
  else
    Log('Failed to copy yt-dlp.exe to ' + DstPath);
  DeleteFile(SrcPath);
end;

procedure ExtractDownloadedDeno;
var
  ZipPath, TmpDir, DstPath, PSCommand: String;
  ResultCode: Integer;
begin
  ZipPath := ExpandConstant('{tmp}\deno.zip');
  if not FileExists(ZipPath) then
    Exit;
  TmpDir := ExpandConstant('{tmp}\deno-ext');
  DstPath := ExpandConstant('{app}\tools\deno.exe');

  WizardForm.StatusLabel.Caption := 'Deno arsivi cikartiliyor...';
  PSCommand :=
    '$ErrorActionPreference = ''Stop''; ' +
    '$zip = ''' + EscapePS(ZipPath) + '''; ' +
    '$tmp = ''' + EscapePS(TmpDir) + '''; ' +
    '$dst = ''' + EscapePS(DstPath) + '''; ' +
    'if (Test-Path $tmp) { Remove-Item $tmp -Recurse -Force }; ' +
    'Add-Type -AssemblyName System.IO.Compression.FileSystem; ' +
    '[System.IO.Compression.ZipFile]::ExtractToDirectory($zip, $tmp); ' +
    '$exe = Get-ChildItem -Path $tmp -Recurse -Filter ''deno.exe'' | Select-Object -First 1; ' +
    'if (-not $exe) { throw ''deno.exe bulunamadi'' }; ' +
    'New-Item -ItemType Directory -Force -Path (Split-Path -Parent $dst) | Out-Null; ' +
    'Copy-Item -Path $exe.FullName -Destination $dst -Force; ' +
    'Remove-Item -Path $tmp, $zip -Recurse -Force -ErrorAction SilentlyContinue';

  if Exec('powershell.exe', '-NoProfile -NonInteractive -ExecutionPolicy Bypass -Command "' + PSCommand + '"', '', SW_HIDE, ewWaitUntilTerminated, ResultCode) then begin
    if ResultCode <> 0 then
      Log(Format('Deno extraction PowerShell exited with code %d', [ResultCode]))
    else
      Log('Deno extracted cleanly to ' + DstPath);
  end else
    Log('Failed to launch PowerShell for Deno extraction.');
end;

procedure ExtractDownloadedCasparCG;
var
  ZipPath, TmpDir, DstDir, PSCommand: String;
  ResultCode: Integer;
begin
  ZipPath := ExpandConstant('{tmp}\casparcg-server.zip');
  if not FileExists(ZipPath) then
    Exit;

  TmpDir := ExpandConstant('{tmp}\casparcg-ext');
  DstDir := ExpandConstant('{app}\tools\casparcg');

  WizardForm.StatusLabel.Caption := 'CasparCG Server arsivi cikartiliyor...';
  PSCommand :=
    '$ErrorActionPreference = ''Stop''; ' +
    '$zip = ''' + EscapePS(ZipPath) + '''; ' +
    '$tmp = ''' + EscapePS(TmpDir) + '''; ' +
    '$dst = ''' + EscapePS(DstDir) + '''; ' +
    'if (Test-Path $tmp) { Remove-Item $tmp -Recurse -Force }; ' +
    'Add-Type -AssemblyName System.IO.Compression.FileSystem; ' +
    '[System.IO.Compression.ZipFile]::ExtractToDirectory($zip, $tmp); ' +
    '$exe = Get-ChildItem -Path $tmp -Recurse -Filter ''casparcg.exe'' | Select-Object -First 1; ' +
    'if (-not $exe) { throw ''casparcg.exe bulunamadi'' }; ' +
    'New-Item -ItemType Directory -Force -Path $dst | Out-Null; ' +
    'Copy-Item -Path (Join-Path $exe.DirectoryName ''*'') -Destination $dst -Recurse -Force; ' +
    '@(''casparcg.exp'',''casparcg.lib'',''casparcg.config'',''casparcg_auto_restart.bat'',''CHANGELOG.md'',''README.md'') | ForEach-Object { Remove-Item -Path (Join-Path $dst $_) -Force -ErrorAction SilentlyContinue }; ' +
    'Get-ChildItem -Path $dst -Filter ''casparcg-scanner*.exe'' -ErrorAction SilentlyContinue | Remove-Item -Force -ErrorAction SilentlyContinue; ' +
    'Get-ChildItem -Path $dst -Filter ''cg20.fth.*'' -ErrorAction SilentlyContinue | Remove-Item -Force -ErrorAction SilentlyContinue; ' +
    '$loc = Join-Path $dst ''locales''; ' +
    'if (Test-Path $loc) { Get-ChildItem -Path $loc -File | Where-Object { $_.Name -notin @(''en-US.pak'',''tr.pak'') } | Remove-Item -Force -ErrorAction SilentlyContinue }; ' +
    '[System.IO.File]::WriteAllText((Join-Path $dst ''.bio_caspar_build''), ''{#CasparCGBuildTag}''); ' +
    'Remove-Item -Path $tmp, $zip -Recurse -Force -ErrorAction SilentlyContinue';

  if Exec('powershell.exe', '-NoProfile -NonInteractive -ExecutionPolicy Bypass -Command "' + PSCommand + '"', '', SW_HIDE, ewWaitUntilTerminated, ResultCode) then begin
    if ResultCode <> 0 then
      Log(Format('CasparCG extraction PowerShell exited with code %d', [ResultCode]))
    else
      Log('CasparCG Server extracted cleanly to ' + DstDir);
  end else
    Log('Failed to launch PowerShell for CasparCG extraction.');
end;

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if CurStep = ssPostInstall then begin
    if YtDlpReady then
      InstallDownloadedYtDlp;
    if DenoZipReady then
      ExtractDownloadedDeno;
    if CasparZipReady then
      ExtractDownloadedCasparCG;
  end;
end;
