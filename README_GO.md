# BIO Playout — Go + FFmpeg Yayın Otomasyon MVP

Modüler, yüksek kararlılıklı **TV / Dijital Yayıncı Playout ve Yayın Otomasyon Yazılımı** Go (Golang) + FFmpeg + HTML5/WebSocket mimarisi.

## Klasör Yapısı

- `cmd/playout/main.go`: Uygulama giriş noktası, bağımlılıkların başlatılması ve graceful shutdown.
- `internal/domain/models.go`: Çekirdek modeller (`PlaylistItem`, `OverlayConfig`, `PSACampaign`, `WeatherData`, `AsRunEntry`, `PlayoutSnapshot`).
- `internal/config/config.go`: YAML tabanlı konfigürasyon yükleyici ve doğrulama.
- `internal/scheduler/engine.go`: Sıralı + saat hedefli (`hard_time` / `soft_time`) zamanlayıcı, auto-advance, failover ve As-Run (JSON/CSV) kayıt motoru.
- `internal/media/ffmpeg.go`: `MediaEngine` arayüzü, `FFmpegEngine` (komut üretimi, logo `filter_complex`, HLS/RTMP/UDP/SRT/NDI çoklu çıkış, süreç watchdog ve yeniden başlatma).
- `internal/overlay/manager.go`: Z-index sıralı katman yöneticisi (Logo/Bug, Alt Bant, Kayan Yazı, Saat, Hava Durumu, Acil Durum Bandı) ve içerik türüne göre otomatik logo politikası.
- `internal/ticker/service.go`: Otomatik RSS/Atom haber akışı (`TRT Haber`, `NTV`, `BBC Türkçe`, `Habertürk`), önbellek ve Kayan Yazı üzerinde Haberler → Hava Durumu → Haberler döngüsü.
- `internal/psa/`: RTÜK ve Kamu Spotu uyum modülü (`sync.go` ile yalnızca resmi `rtuk.gov.tr` üzerinden arşiv çekme, RAR açma, FFprobe + SHA-256 doğrulama, operatör onay kuyruğu ve CSV beyan raporu).
- `internal/weather/service.go`: `Provider` arayüzü, `OpenMeteoProvider`, JSON önbellek ve 81 il/ilçe koordinat kataloğu.
- `internal/api/server.go`: REST API, WebSocket hub (`/ws`), HLS akış sunumu (`/hls/`), Operatör Web Paneli (`/`) ve HTML5 Browser Overlay (`/overlay`).
- `configs/` & `data/`: `configs/config.yaml`, `data/playlist.json`, `data/psa_campaigns.json`.

## Gereksinimler

- **Go** `1.23+`
- **FFmpeg** `4.4+` (`PATH` içinde `ffmpeg` komutu erişilebilir olmalı)

## Çalıştırma ve Test

```bash
# Tüm birim ve entegrasyon testlerini çalıştır
go test -v ./...

# Derle
go build -o bin/playout ./cmd/playout

# Başlat (varsayılan port: 3000)
./bin/playout -config configs/config.yaml
```

Arayüzler:
- Operatör Kontrol Paneli: `http://localhost:3000/`
- vMix / OBS HTML5 Browser Overlay: `http://localhost:3000/overlay`
- Canlı FFmpeg HLS Çıkışı: `http://localhost:3000/hls/live.m3u8`
