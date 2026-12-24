@echo off
title Bio Playout v8.0 - C# Native Edition
echo ==================================================
echo Bio Playout v8.0 - Native App Launcher
echo ==================================================

:: 1. Check .NET SDK
dotnet --version >nul 2>&1
if %errorlevel% neq 0 (
    echo [!] .NET SDK not found. Please install .NET 8 SDK.
    echo Download link: https://dotnet.microsoft.com/en-us/download/dotnet/8.0
    pause
    exit
) else (
    echo [OK] .NET SDK is installed.
)

:: 2. Check FFmpeg
ffmpeg -version >nul 2>&1
if %errorlevel% neq 0 (
    echo [!] FFmpeg not found in PATH. Checking C:\ffmpeg...
    if not exist "C:\ffmpeg" (
        echo [!] FFmpeg not found. Downloading...
        powershell -Command "Invoke-WebRequest -Uri 'https://www.gyan.dev/ffmpeg/builds/ffmpeg-release-essentials.zip' -OutFile 'ffmpeg.zip'"
        echo [!] Extracting FFmpeg...
        powershell -Command "Expand-Archive -Path 'ffmpeg.zip' -DestinationPath 'C:\ffmpeg' -Force"
        del ffmpeg.zip
    )
    
    for /f "delims=" %%i in ('dir /s /b /ad "C:\ffmpeg\*bin"') do (
        set "FFMPEG_BIN=%%i"
        goto :found_ffmpeg
    )
    
    :found_ffmpeg
    if defined FFMPEG_BIN (
        echo [OK] FFmpeg found at: %FFMPEG_BIN%
        set "PATH=%PATH%;%FFMPEG_BIN%"
    ) else (
        echo [HATA] FFmpeg could not be located in C:\ffmpeg.
        pause
        exit
    )
) else (
    echo [OK] FFmpeg is ready.
)

:: 3. Check NDI Runtime and Copy DLL
set "NDI_DLL_PATH=C:\Program Files\NDI\NDI 6 Runtime\v6\Processing.NDI.Lib.x64.dll"
if exist "%NDI_DLL_PATH%" (
    if not exist "Processing.NDI.Lib.x64.dll" (
        echo [OK] NDI DLL kopyalaniyor...
        copy "%NDI_DLL_PATH%" "Processing.NDI.Lib.x64.dll"
    ) else (
        echo [OK] NDI DLL zaten mevcut.
    )
) else (
    echo [UYARI] NDI 6 Runtime bulunamadi. NDI ozellikleri calismayabilir.
    echo Indirme: https://ndi.video/download-ndi-runtime/
)

:: 4. Check Media folder
if not exist "media" (
    mkdir "media"
    echo [OK] Media folder created.
)

:: 5. Load Environment Variables from .env.local
if exist ".env.local" (
    for /f "usebackq tokens=1,2 delims==" %%a in (".env.local") do (
        if "%%a"=="GEMINI_API_KEY" (
            set "GEMINI_API_KEY=%%b"
            echo [OK] GEMINI_API_KEY .env.local dosyasindan yuklendi.
        )
    )
)

:: 6. Run Native App
echo ==================================================
echo Starting Native Windows Application...
echo ==================================================
dotnet run --project BioPlayout.csproj

pause
