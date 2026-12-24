@echo off
title Bio Playout - EXE Yapici
color 0b
echo ==================================================
echo Bio Playout v8.0 - EXE Olusturma Araci
echo ==================================================
echo.
echo [1/4] Eski derleme dosyalari temizleniyor...
if exist Publish rmdir /s /q Publish
if exist bin rmdir /s /q bin
if exist obj rmdir /s /q obj

echo [2/4] Uygulama derleniyor (Release)...
echo Bu islem bilgisayarinizin hizina gore birkac dakika surebilir.
:: Not: SingleFile bazen VLC ve NDI ile sorun cikardigi icin standart publish kullaniyoruz.
dotnet publish -c Release -r win-x64 --self-contained true -o ./Publish

echo.
if %errorlevel% neq 0 (
    color 0c
    echo [HATA] Derleme sirasinda bir sorun olustu!
    echo Lutfen .NET SDK'nin yuklu oldugundan emin olun.
    pause
    exit
)

echo [3/4] NDI Bagimliliklari kontrol ediliyor...
set "NDI_DLL_PATH=C:\Program Files\NDI\NDI 6 Runtime\v6\Processing.NDI.Lib.x64.dll"
if exist "%NDI_DLL_PATH%" (
    copy "%NDI_DLL_PATH%" "Publish\Processing.NDI.Lib.x64.dll" >nul
    echo [OK] NDI DLL Publish klasorune kopyalandi.
) else (
    if exist "Processing.NDI.Lib.x64.dll" (
        copy "Processing.NDI.Lib.x64.dll" "Publish\Processing.NDI.Lib.x64.dll" >nul
        echo [OK] Mevcut NDI DLL Publish klasorune kopyalandi.
    ) else (
        echo [UYARI] NDI DLL bulunamadi! NDI ozellikleri calismayabilir.
    )
)

echo [4/4] Islem basariyla tamamlandi!
echo.
echo EXE Dosyaniz: \Publish\BioPlayout.exe
echo.
echo ONEMLI: 
echo 1. Publish klasorunun icindeki her seyi beraber tasimalisiniz.
echo 2. Eger uygulama acilmazsa, VLC Player'in bilgisayarinizda yuklu oldugundan emin olun.
echo 3. .env.local dosyanizi (API Key varsa) Publish klasorune kopyalamayi unutmayin.
echo.
echo ==================================================
pause
