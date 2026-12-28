<div align="center">

<img src="./docs/screenshots/banner.png" alt="BIO Playout Logo" width="760" />

# BIO Playout

**Go tabanlı, tek kurulumlu, RTÜK mevzuatına tam uyumlu profesyonel TV yayın otomasyon ve playout sistemi.**

[![Release](https://img.shields.io/github/v/release/bilo1975tr/playout?style=flat-square&color=f59e0b&label=S%C3%BCr%C3%BCm)](https://github.com/bilo1975tr/playout/releases/latest)
[![Platform](https://img.shields.io/badge/Platform-Windows%20x64-0284c7?style=flat-square)](https://github.com/bilo1975tr/playout/releases/latest)
[![Go](https://img.shields.io/badge/Go-1.23-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![GitHub Stars](https://img.shields.io/github/stars/bilo1975tr/playout?style=flat-square&color=eab308&label=Y%C4%B1ld%C4%B1z)](https://github.com/bilo1975tr/playout/stargazers)
[![Issues](https://img.shields.io/github/issues/bilo1975tr/playout?style=flat-square&label=Bildirimler)](https://github.com/bilo1975tr/playout/issues)

[Son Sürümü İndir](https://github.com/bilo1975tr/playout/releases/latest) • [Ekran Görüntüleri](#-ekran-g%C3%B6r%C3%BCnt%C3%BCleri) • [Neden Farklı?](#-bio-playoutu-di%C4%9Ferlerinden-ay%C4%B1ran-%C3%B6zellikler) • [Kurulum](#-kurulum) • [Destek ve Bağış](#-destek-ve-ba%C4%9F%C4%B1%C5%9F)

</div>

---

## 📌 Hakkında

**BIO Playout**, yerel ve ulusal TV kanalları, web TV yayıncıları, belediye/kurum kanalları ve içerik üreticileri için geliştirilmiş hafif ama güçlü bir **yayın otomasyon ve playout motorudur**.

Harici sunucu, veritabanı veya karmaşık kurulum gerektirmeden tek bir Windows kurulum paketi (`BioPlayout-Setup.exe`) ile çalışır. Yayın için gereken **FFmpeg, FFprobe, yt-dlp ve Deno** araçları kurulum paketine gömülü gelir; modern web kontrol paneli ise doğrudan uygulama içerisinden sunulur.

---

## 📸 Ekran Görüntüleri

### Yayın Masası (Canlı Önizleme, Akış Yönetimi ve Acil Yayın)
![BIO Playout Yayın Masası](./docs/screenshots/yayin-masasi.png)

### Grafik ve RTÜK (Akıllı İşaretler, Öncelikli Yayın, Kayan Yazı ve Hava Durumu)
![BIO Playout Grafik ve RTÜK Paneli](./docs/screenshots/grafik-rtuk.png)

---

## 🚀 BIO Playout'u Diğerlerinden Ayıran Özellikler

Klasik veya yabancı playout yazılımlarının aksine BIO Playout, doğrudan Türkiye yayıncılık pratiği ve kesintisiz tek-makine operasyonu için tasarlanmıştır:

| Özellik | Geleneksel Playout Sistemleri | BIO Playout |
| --- | --- | --- |
| **RTÜK Kamu Spotu Otomasyonu** | Yok veya tamamen manuel | Resmi katalogdan otomatik indirme (ZIP/RAR), kanun bazlı kota/saat takibi ve tek tık onay |
| **Aynı Spotu Tekrarlamama** | Rastgele veya düz liste | Kanun bazlı sıralı rotasyon (`a1 → a2 → a3 → a1`), arka arkaya aynı spot oynatılmaz |
| **Akıllı İşaretler & Öncelikli Yayın** | Manuel PNG/bindirme hazırlığı | Yerleşik RTÜK akıllı işaretleri, şeffaf olmayan "Öncelikli Yayın" logosu ve CSV/yazdırılabilir rapor |
| **Yayın Kesintisizliği** | Dosya geçişinde logo/yazı sıfırlanır | **2 Aşamalı FFmpeg boru hattı** — saat, kayan yazı, hava durumu ve logo geçişlerde kopmaz |
| **Kurulum Kolaylığı** | Ayrı ayrı araç ve bağımlılık kurulumu | `ffmpeg`, `ffprobe`, `yt-dlp`, `deno` dahil tek kurulum (`BioPlayout-Setup.exe`) |
| **Masaüstü Deneyimi** | Konsol penceresi açık kalır | Penceresiz çalışma + **Windows Sistem Tepsisi** (kapatınca arka planda devam ve bildirim) |
| **Güncelleme Sistemi** | Elle indirip eski dosyaları değiştirme | GitHub Releases üzerinden **otomatik sürüm kontrolü** ve SHA-256 doğrulama |
| **Hava Durumu & Haber Bandı** | Ücretli API anahtarı veya dış servis | API anahtarsız **Open-Meteo** çoklu şehir hava durumu ve canlı RSS son dakika bandı |
| **Lisans ve Maliyet** | Yüksek aylık/yıllık lisans ücretleri | Açık kaynak ve ücretsiz — yerel verileriniz tamamen sizin makinenizde kalır |

---

## ✨ Temel Yetenekler

### 🎛️ Çoklu Giriş ve Çoklu Çıkış
- **Desteklenen kaynaklar:** Yerel video dosyaları (`MP4`, `MKV`, vb.), `HLS / M3U8`, `RTMP / RTMPS`, `SRT`, `UDP MPEG-TS`, `RTSP`, `NDI` ve `YouTube / Twitch` (dahili `yt-dlp` + `deno` ile).
- **Eşzamanlı çıkışlar:** Web Önizleme (`HLS`), `YouTube Live`, `Facebook Live`, `NDI`, `SRT` ve `UDP MPEG-TS` çıkışlarına aynı anda yayın gönderme.
- **Akıllı en-boy oranı koruması:** `fit` (kırpmadan tam görüntü), `fill` ve `stretch` modları ile farklı çözünürlük/SAR oranlı videolarda bozulma ve kırpılma önleme.

### 🇹🇷 Yerleşik RTÜK Mevzuat Motoru
Resmi RTÜK katalog bağlantısından (`oncelikli-yayinlar/1687`) arşivleri en küçük dosyadan başlayarak indirir, içerisindeki tüm geçerli TV spotlarını SHA-256 tekilleştirmesiyle kütüphaneye alır ve **Otomatik Mod** açıkken uygun saat dilimlerinde yayın akışına ekler. Kullanıcının onayını kaldırdığı spotlar hiçbir otomatik işlemde yeniden açılmaz.

| Kanun No | Kapsam | Aylık Minimum Hedef | Prime-Time (`17:00–22:00`) | Geçerli Saatler (TRT) |
| --- | --- | --- | --- | --- |
| **4207** | Tütün ve Zararlı Alışkanlıklarla Mücadele | 90 dk | 30 dk | `08:00–22:00` |
| **6284** | Ailenin Korunması ve Kadına Şiddetle Mücadele | 90 dk | 30 dk | `08:00–22:00` |
| **5199** | Hayvanları Koruma Kanunu (TV) | 120 dk | 24 dk | `08:00–22:00` |
| **6502** | Tüketicinin Korunması Hakkında Kanun (Md. 59) | 15 dk | — | `08:00–22:00` |
| **6112** | RTÜK Öncelikli Yayınlar Havuzu (Md. 14/5) | 90 dk | 30 dk | `08:00–22:00` |

### 🎨 Canlı Grafikler ve Overlay Katmanları
- **HTML5 Overlay (`/overlay.html`)** ve doğrudan videoya işleme (`burn-in`) desteği.
- Kanal logosu (konum, boyut, şeffaflık ayarı ve reklam/kamu spotunda otomatik gizleme).
- Çoklu şehir döngülü canlı **hava durumu** (varsayılan: İstanbul, Ankara, İzmir, Tekirdağ; düzenlenebilir).
- Canlı **RSS kayan yazı** bandı (TRT Haber, NTV, BBC Türkçe, Habertürk ve özel RSS kaynakları).
- Tek tıkla devreye giren **Acil Yayın** bandı ve **As-Run** yayın raporu.

### 🛡️ Kesintisiz Otomasyon ve Sistem Tepsisi
- **24 Saatlik Otomatik Akış Kurucu**, liste döngüsü, boşluk/dolgu (filler) yönetimi ve uzun programlarda kamu spotu arası.
- **Port çakışması koruması:** Başka bir uygulama `:3000` portunu kullanıyorsa otomatik olarak boş port seçer.
- **Donma algılama (Watchdog):** Kesilen veya yanıt vermeyen kaynaklarda otomatik kurtarma ve yeniden başlatma.
- **Sistem Tepsisi:** Uygulama penceresi kapatıldığında yayın arka planda sürer, bildirim gösterilir; tepsi simgesinden paneli yeniden açabilir, canlı overlay ekranına geçebilir veya **Uygulamayı Kapat** ile tüm işlemleri temizce sonlandırabilirsiniz.

---

## 💻 Kurulum

### Windows (Önerilen)
1. [Releases](https://github.com/bilo1975tr/playout/releases/latest) sayfasından en güncel **`BioPlayout-Setup-vX.Y.Z.exe`** dosyasını indirin.
2. Kurulum sihirbazını tamamlayın (yönetici izni gerektirmez, kullanıcı dizinine kurulur).
3. Masaüstü veya Başlat menüsündeki **BIO Playout** kısayolu ile başlatın.
4. Uygulama özel penceresinde açılır; kapatma düğmesine bastığınızda **sistem tepsisine** küçülür.

> **Not:** İlk açılışta Windows SmartScreen uyarısı çıkarsa *"Ek bilgi → Yine de çalıştır"* seçeneğiyle devam edebilirsiniz. Tüm yayın bileşenleri (`ffmpeg`, `ffprobe`, `yt-dlp`, `deno`) kurulum paketine dahildir.

### Kaynak Koddan Derleme
Gereksinimler: **Go 1.23+**

```bash
git clone https://github.com/bilo1975tr/playout.git
cd playout

# Testleri çalıştır
go test ./...

# Windows (penceresiz masaüstü modu) için derle
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-H=windowsgui" -o BioPlayout.exe ./cmd/playout
```

---

## 🗂️ Proje Yapısı

```text
├── cmd/playout/          # Uygulama giriş noktası ve Windows sistem tepsisi
├── internal/
│   ├── ai/               # 24 saatlik otomatik yayın akışı planlayıcı
│   ├── api/              # HTTP / WebSocket API ve HLS sunucusu
│   ├── config/           # YAML yapılandırma yöneticisi
│   ├── domain/           # Ortak veri modelleri
│   ├── library/          # Medya kütüphanesi ve klasör yönetimi
│   ├── media/            # 2 aşamalı FFmpeg motoru, HLS proxy ve yt-dlp çözücü
│   ├── overlay/          # Kanal grafikleri ve overlay yöneticisi
│   ├── psa/              # RTÜK kamu spotu kuralları, senkronizasyon ve kota takibi
│   ├── scheduler/        # Canlı yayın zamanlayıcı ve kurtarma (watchdog) motoru
│   ├── ticker/           # Canlı RSS haber bandı okuyucu
│   ├── updater/          # GitHub Releases otomatik güncelleme modülü
│   └── weather/          # Open-Meteo çoklu şehir hava durumu servisi
├── web/static/           # Gömülü web arayüzü, canlı overlay ve oynatıcı
├── configs/config.yaml   # Varsayılan ayar dosyası
├── installer/            # Inno Setup Windows kurulum paketi ve ikonlar
└── .github/workflows/    # Otomatik test, etiketleme ve Windows Release derlemesi
```

---

## ❤️ Destek ve Bağış

**BIO Playout** tamamen gönüllü olarak geliştirilmekte ve ücretsiz paylaşılmaktadır. Proje işinize yarıyorsa gelişimine katkıda bulunabilirsiniz:

- ⭐ Depoya **GitHub'da yıldız vererek** daha fazla yayıncıya ulaşmasına destek olabilirsiniz.
- 🐛 Hata bildirimlerini ve özellik önerilerinizi [Issues](https://github.com/bilo1975tr/playout/issues) üzerinden paylaşabilirsiniz.
- 🤝 Kod katkısı için Pull Request gönderebilirsiniz.
- ☕ **Maddi destek / bağış** ile geliştirme sürecine ve test altyapısına katkıda bulunabilirsiniz:
  - **GitHub Sponsors:** _[Bağlantınızı buraya ekleyin]_
  - **Buy Me a Coffee / Kreosus:** _[Bağlantınızı buraya ekleyin]_
  - **IBAN / Banka Bilgisi:** _[Alıcı adı ve IBAN bilginizi buraya ekleyin]_

> Bağış ve destek bilgileri yalnızca proje sahibi tarafından güncellenmelidir.

---

<div align="center">

**BIO Playout** — Kesintisiz ve akıllı TV yayın otomasyonu.

</div>
