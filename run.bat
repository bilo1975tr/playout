@echo off
chcp 65001 >nul
setlocal enabledelayedexpansion
title BIO Playout (Go + CasparCG) - Otomatik Kurulum ve Baslatici

cd /d "%~dp0"

echo ============================================================
echo   BIO Playout - Go + CasparCG Yayin Otomasyonu Baslatiliyor
echo ============================================================
echo.

:: Calisma klasorlerini olustur
for %%D in ("bin" "tools" "tools\casparcg" "data" "data\hls" "data\media" "data\rtuk_quarantine" "data\rtuk_spots" "data\casparcg" "data\casparcg\logs" "data\casparcg\data" "data\casparcg\templates" "data\casparcg\cef_cache") do (
    if not exist "%%~D" mkdir "%%~D"
)

:: 1. GO KONTROL VE OTOMATIK KURULUM (Yonetici izni gerektirmez - tools\go)
where go >nul 2>&1
if %errorlevel% neq 0 (
    if exist "C:\Program Files\Go\bin\go.exe" (
        set "PATH=C:\Program Files\Go\bin;%PATH%"
    ) else if exist "%~dp0tools\go\bin\go.exe" (
        set "PATH=%~dp0tools\go\bin;%PATH%"
    )
)

where go >nul 2>&1
if %errorlevel% neq 0 (
    echo [!] Go bulunamadi. Resmi go.dev uzerinden otomatik indiriliyor...
    powershell -NoProfile -ExecutionPolicy Bypass -Command ^
        "[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12; " ^
        "$ver = ((Invoke-WebRequest -UseBasicParsing 'https://go.dev/VERSION?m=text').Content -split \"`n\")[0].Trim(); " ^
        "$url = \"https://go.dev/dl/$ver.windows-amd64.zip\"; " ^
        "Write-Host ('Indiriliyor: ' + $url); " ^
        "Invoke-WebRequest -UseBasicParsing -Uri $url -OutFile 'tools\go.zip'; " ^
        "Expand-Archive -Path 'tools\go.zip' -DestinationPath 'tools' -Force; " ^
        "Remove-Item 'tools\go.zip' -Force"
    if exist "%~dp0tools\go\bin\go.exe" (
        set "PATH=%~dp0tools\go\bin;%PATH%"
        echo [OK] Go basariyla indirildi ve hazirlandi.
    ) else (
        echo [HATA] Go indirilemedi. Lutfen https://go.dev/dl/ adresinden kurun.
        pause
        exit /b 1
    )
) else (
    for /f "tokens=*" %%v in ('go version') do echo [OK] %%v
)

:: 2. CASPARCG SERVER KONTROL VE OTOMATIK INDIRME (Setup ile birebir ayni URL - FFmpeg 8 abuffersink duzeltmeli master-31b6ef7)
set "PATH=%~dp0tools;%~dp0tools\casparcg;%PATH%"
set "CASPAR_TAG=master-31b6ef7"
set "CASPAR_MARKER=%~dp0tools\casparcg\.bio_caspar_build"
set "CASPAR_URL=https://casparcg.com/builds/CasparCG%%20Server/master/casparcg-server-31b6ef7ec7181832d04d3ca0aa395e502ca62202-windows.zip"
set "CASPAR_ZIP=tools\casparcg-server-windows.zip"
set "CASPARCG_OK=0"
if exist "C:\CasparCG\casparcg.exe" set "CASPARCG_OK=1"
if exist "C:\Program Files\CasparCG\casparcg.exe" set "CASPARCG_OK=1"
if exist "%~dp0tools\casparcg\casparcg.exe" (
    if exist "%CASPAR_MARKER%" (
        set /p CUR_CASPAR_TAG=<"%CASPAR_MARKER%"
        if "!CUR_CASPAR_TAG!"=="%CASPAR_TAG%" set "CASPARCG_OK=1"
    )
)
if "!CASPARCG_OK!"=="1" goto :casparcg_ready

if exist "%~dp0tools\casparcg\casparcg.exe" (
    echo [!] CasparCG eski/uyumsuz surum tespit edildi; setup surumu ^(%CASPAR_TAG%^) indiriliyor...
) else (
    echo [!] CasparCG Server bulunamadi. Setup surumu ^(%CASPAR_TAG%^) indiriliyor...
)

where curl.exe >nul 2>&1
if %errorlevel% equ 0 (
    curl.exe -fSL --http1.1 -C - --retry 5 --retry-delay 2 --connect-timeout 20 -o "%CASPAR_ZIP%" "%CASPAR_URL%"
    if errorlevel 1 if exist "%CASPAR_ZIP%" del /f /q "%CASPAR_ZIP%" >nul 2>&1
)
if exist "%CASPAR_ZIP%" goto :casparcg_extract

echo [*] Alternatif indirici deneniyor ^(BITS / WebClient^)...
powershell -NoProfile -ExecutionPolicy Bypass -Command ^
    "$ErrorActionPreference = 'Stop'; $ProgressPreference = 'SilentlyContinue'; " ^
    "[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12; " ^
    "try { Start-BitsTransfer -Source '%CASPAR_URL%' -Destination '%CASPAR_ZIP%'; } catch { " ^
    "  try { (New-Object Net.WebClient).DownloadFile('%CASPAR_URL%', '%CASPAR_ZIP%'); } catch { " ^
    "    Write-Host ('[UYARI] CasparCG indirilemedi: ' + $_.Exception.Message); " ^
    "    if (Test-Path '%CASPAR_ZIP%') { Remove-Item '%CASPAR_ZIP%' -Force } " ^
    "  } " ^
    "}"

:casparcg_extract
if not exist "%CASPAR_ZIP%" goto :casparcg_ready

echo [*] CasparCG arsivi dogrulaniyor ve cikartiliyor...
powershell -NoProfile -ExecutionPolicy Bypass -Command ^
    "$ErrorActionPreference = 'Stop'; $ProgressPreference = 'SilentlyContinue'; " ^
    "Add-Type -AssemblyName System.IO.Compression.FileSystem; " ^
    "$zip = '%CASPAR_ZIP%'; $tmp = 'tools\casparcg_tmp'; $dst = 'tools\casparcg'; " ^
    "try { " ^
    "  $fs = [IO.File]::OpenRead($zip); $sig = New-Object byte[] 2; [void]$fs.Read($sig,0,2); $len = $fs.Length; $fs.Close(); " ^
    "  if ($sig[0] -ne 0x50 -or $sig[1] -ne 0x4B -or $len -lt 20971520) { throw ('Gecersiz veya eksik ZIP dosyasi (' + $len + ' bayt).') }; " ^
    "  $arch = [IO.Compression.ZipFile]::OpenRead($zip); $arch.Dispose(); " ^
    "  if (Test-Path $tmp) { Remove-Item $tmp -Recurse -Force }; " ^
    "  [IO.Compression.ZipFile]::ExtractToDirectory($zip, $tmp); " ^
    "  $exe = Get-ChildItem -Path $tmp -Filter 'casparcg.exe' -Recurse | Select-Object -First 1; " ^
    "  if (-not $exe) { throw 'Arsivde casparcg.exe bulunamadi.' }; " ^
    "  if (Test-Path $dst) { Remove-Item $dst -Recurse -Force }; " ^
    "  New-Item -ItemType Directory -Path $dst -Force | Out-Null; " ^
    "  Copy-Item -Path (Join-Path $exe.Directory.FullName '*') -Destination $dst -Recurse -Force; " ^
    "  @('casparcg.exp','casparcg.lib','casparcg.config','casparcg_auto_restart.bat','CHANGELOG.md','README.md') | ForEach-Object { Remove-Item -Path (Join-Path $dst $_) -Force -ErrorAction SilentlyContinue }; " ^
    "  Get-ChildItem -Path $dst -Filter 'casparcg-scanner*.exe' -ErrorAction SilentlyContinue | Remove-Item -Force -ErrorAction SilentlyContinue; " ^
    "  Get-ChildItem -Path $dst -Filter 'cg20.fth.*' -ErrorAction SilentlyContinue | Remove-Item -Force -ErrorAction SilentlyContinue; " ^
    "  $loc = Join-Path $dst 'locales'; " ^
    "  if (Test-Path $loc) { Get-ChildItem -Path $loc -File | Where-Object { $_.Name -notin @('en-US.pak','tr.pak') } | Remove-Item -Force -ErrorAction SilentlyContinue }; " ^
    "  Set-Content -Path (Join-Path $dst '.bio_caspar_build') -Value '%CASPAR_TAG%' -NoNewline; " ^
    "} catch { " ^
    "  Write-Host ('[UYARI] CasparCG kurulamadi: ' + $_.Exception.Message); " ^
    "} finally { " ^
    "  Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue; " ^
    "  Remove-Item $zip -Force -ErrorAction SilentlyContinue; " ^
    "}"
if exist "%~dp0tools\casparcg\casparcg.exe" if exist "%CASPAR_MARKER%" set "CASPARCG_OK=1"

:casparcg_ready
if "!CASPARCG_OK!"=="1" (
    echo [OK] CasparCG Server hazir ^(%CASPAR_TAG%^).
) else (
    echo [UYARI] CasparCG Server kurulamadi. Paneldeki Cikislar sekmesinden tekrar kurabilirsiniz.
)

:: 2b. FFMPEG + FFPROBE KONTROLU (Harici indirme yapilmaz; CasparCG veya sistem PATH kullanilir)
where ffmpeg >nul 2>&1
if %errorlevel% neq 0 (
    for /f "delims=" %%i in ('dir /s /b /ad "%~dp0tools\ffmpeg\*bin" 2^>nul') do set "FFMPEG_BIN=%%i"
    if not defined FFMPEG_BIN (
        for /f "delims=" %%i in ('dir /s /b /ad "C:\ffmpeg\*bin" 2^>nul') do set "FFMPEG_BIN=%%i"
    )
    if defined FFMPEG_BIN (
        set "PATH=!FFMPEG_BIN!;%PATH%"
    )
)
where ffmpeg >nul 2>&1
if %errorlevel% equ 0 (
    echo [OK] FFmpeg ve FFprobe hazir.
) else (
    echo [UYARI] FFmpeg bulunamadi. CasparCG paketi veya sistem FFmpeg kullanilacaktir.
)

:: 3. YT-DLP KONTROL VE OTOMATIK INDIRME (YouTube / Canli URL destegi icin)
where yt-dlp >nul 2>&1
if %errorlevel% neq 0 (
    echo [!] yt-dlp indiriliyor ^(YouTube ve canli yayin URL girisleri icin^)...
    powershell -NoProfile -ExecutionPolicy Bypass -Command ^
        "[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12; " ^
        "try { Invoke-WebRequest -UseBasicParsing -Uri 'https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp.exe' -OutFile 'tools\yt-dlp.exe' } catch { Write-Host '[UYARI] yt-dlp indirilemedi, yerel ve RTMP/SRT/NDI kaynaklar calismaya devam eder.' }"
)
if exist "%~dp0tools\yt-dlp.exe" (
    echo [OK] yt-dlp hazir.
)

:: 3b. DENO KONTROL VE OTOMATIK INDIRME (Modern yt-dlp YouTube JS cozucusu icin)
where deno >nul 2>&1
if %errorlevel% neq 0 (
    echo [!] Deno indiriliyor ^(YouTube baglantilarinin sorunsuz cozumlenmesi icin^)...
    powershell -NoProfile -ExecutionPolicy Bypass -Command ^
        "[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12; " ^
        "try { Invoke-WebRequest -UseBasicParsing -Uri 'https://github.com/denoland/deno/releases/latest/download/deno-x86_64-pc-windows-msvc.zip' -OutFile 'tools\deno.zip'; Expand-Archive -Path 'tools\deno.zip' -DestinationPath 'tools' -Force; Remove-Item 'tools\deno.zip' -Force } catch { Write-Host '[UYARI] Deno indirilemedi, Node.js veya sistem Deno varsa kullanilacaktir.' }"
)
if exist "%~dp0tools\deno.exe" (
    echo [OK] Deno hazir.
)

:: 4. GO BAGIMLILIKLARINI CEK VE UYGULAMAYI DERLE
echo.
echo [*] Go modulleri indiriliyor...
go mod download
if %errorlevel% neq 0 (
    echo [UYARI] go mod download sirasinda uyari olustu, tekrar deneniyor...
    go mod tidy
)

echo [*] Uygulama derleniyor ^(bin\playout.exe^)...
go build -o "bin\playout.exe" ./cmd/playout
if %errorlevel% neq 0 (
    echo [HATA] Derleme basarisiz oldu!
    pause
    exit /b 1
)
echo [OK] Derleme tamamlandi: bin\playout.exe

:: 5. SUNUCUYU BASLAT (Uygulama penceresi bin\playout.exe tarafindan tek olarak acilir)
echo.
echo ============================================================
echo   Panel:   http://localhost:3000/
echo   Overlay: http://localhost:3000/overlay
echo   Kapatmak icin bu pencerede Ctrl+C tuslayin.
echo ============================================================
echo.

"bin\playout.exe" -config configs\config.yaml

echo.
echo Uygulama kapatildi.
pause
