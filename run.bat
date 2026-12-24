@echo off
chcp 65001 >nul
setlocal enabledelayedexpansion
title BIO Playout (Go + FFmpeg) - Otomatik Kurulum ve Baslatici

cd /d "%~dp0"

echo ============================================================
echo   BIO Playout - Go + FFmpeg Yayin Otomasyonu Baslatiliyor
echo ============================================================
echo.

:: Calisma klasorlerini olustur
for %%D in ("bin" "tools" "data" "data\hls" "data\media" "data\rtuk_quarantine" "data\rtuk_spots") do (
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

:: 2. FFMPEG + FFPROBE KONTROL VE OTOMATIK INDIRME (tools\ffmpeg veya C:\ffmpeg)
where ffmpeg >nul 2>&1
if %errorlevel% neq 0 (
    for /f "delims=" %%i in ('dir /s /b /ad "%~dp0tools\ffmpeg\*bin" 2^>nul') do set "FFMPEG_BIN=%%i"
    if not defined FFMPEG_BIN (
        for /f "delims=" %%i in ('dir /s /b /ad "C:\ffmpeg\*bin" 2^>nul') do set "FFMPEG_BIN=%%i"
    )
    if not defined FFMPEG_BIN (
        echo [!] FFmpeg / FFprobe bulunamadi. Otomatik indiriliyor...
        powershell -NoProfile -ExecutionPolicy Bypass -Command ^
            "[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12; " ^
            "Invoke-WebRequest -UseBasicParsing -Uri 'https://www.gyan.dev/ffmpeg/builds/ffmpeg-release-essentials.zip' -OutFile 'tools\ffmpeg.zip'; " ^
            "Expand-Archive -Path 'tools\ffmpeg.zip' -DestinationPath 'tools\ffmpeg' -Force; " ^
            "Remove-Item 'tools\ffmpeg.zip' -Force"
        for /f "delims=" %%i in ('dir /s /b /ad "%~dp0tools\ffmpeg\*bin" 2^>nul') do set "FFMPEG_BIN=%%i"
    )
    if defined FFMPEG_BIN (
        set "PATH=!FFMPEG_BIN!;%PATH%"
    )
)

where ffmpeg >nul 2>&1
if %errorlevel% equ 0 (
    echo [OK] FFmpeg ve FFprobe hazir.
) else (
    echo [HATA] FFmpeg kurulumu basarisiz oldu. Internet baglantinizi kontrol edin.
    pause
    exit /b 1
)

:: 3. YT-DLP KONTROL VE OTOMATIK INDIRME (YouTube / Canli URL destegi icin)
set "PATH=%~dp0tools;%PATH%"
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

:: 5. TARAYICIYI OTOMATIK AC VE SUNUCUYU BASLAT
echo.
echo ============================================================
echo   Panel:   http://localhost:3000/
echo   Overlay: http://localhost:3000/overlay
echo   Kapatmak icin bu pencerede Ctrl+C tuslayin.
echo ============================================================
echo.

start "" /b cmd /c "timeout /t 3 /nobreak >nul && start http://localhost:3000/"
"bin\playout.exe" -config configs\config.yaml

echo.
echo Uygulama kapatildi.
pause
