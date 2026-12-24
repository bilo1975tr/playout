# BioPlayout - Geliştirici ve Mimari Kılavuzu

Bu belge, **BioPlayout** otomasyon ve yayıncılık yazılımının mimari yapısını, karşılaşılan kritik kilitlenme (deadlock), performans (GC churn) ve ağ gecikmesi sorunlarının nasıl çözüldüğünü ve gelecekteki geliştirmelerde dikkat edilmesi gereken kuralları içerir.

---

## 📺 1. Genel Mimari Yapı

BioPlayout, yüksek kararlılık gerektiren kesintisiz bir yayın otomasyon sistemidir. Yazılım, ana ekran (`MainForm`) ve bu ekranı destekleyen kısmi sınıflar (partial classes) ile servis katmanlarından oluşur:

*   **`MainForm.cs`**: Ana arayüz, VLC oynatıcı (`MediaPlayer`) entegrasyonu, video geri çağırım döngüleri ve oynatma akış kontrolü.
*   **`MainForm.Playback.cs`**: Oynatıcı kontrolleri, dosya seçimi ve önizleme mantığı.
*   **`MainForm.Prefetch.cs`**: Ağ paylaşımlarından (`\\192.168.1.105\...`) okunan dosyaların yerel SSD önbelleğine (`Local Cache`) arka planda kopyalanmasını sağlayan prefetch motoru.
*   **`MainForm.Failsafe.cs`**: Yayın donması, siyah ekran veya ses sessizliği durumlarında devreye giren acil durum dolgu yayını (Failsafe & Watchdog) kontrolü.
*   **`MainForm.RtukScheduler.cs`**: RTÜK kamu spotu ve reklamların planlanan zamanlarda akışa otomatik enjekte edilmesini sağlayan akıllı planlayıcı.
*   **`RenderEngine.cs`**: SkiaSharp tabanlı yüksek performanslı çizim ve katman birleştirme (Overlays, Logos, Weather Bulletins, Clock) motoru.
*   **`LogoEditorForm.cs`**: Yayın logolarının koordinat, ölçek ve şeffaflık ayarlarını canlı önizleme ile düzenleyen araç.

---

## ⚡ 2. Kritik Kararlılık ve Performans Çözümleri

Uygulamanın uzun süreli çalışmalarda donmasını, bellek tüketiminin (Garbage Collector) şişmesini ve kilitlenmesini engellemek için uygulanan çekirdek mühendislik çözümleri aşağıdadır:

### A. UI Thread Engelleme ve Donma Önleme (Thread Isolation & Double Buffering)
*   **Sorun:** NDI ve VLC geri çağırımları saniyede 25-60 kez çalışarak arayüz kilitlenmesine neden oluyordu. `BeginInvoke` ile her karede yapılan doğrudan çizimler UI mesaj kuyruğunu bloke ediyordu.
*   **Çözüm:** 
    *   **`_uiBuffer`**: Arka plan iş parçacıkları (VLC/NDI) oluşturulan kareyi doğrudan UI iş parçacığına göndermek yerine, kilitli bir bellek alanına (`_uiBuffer` - `IntPtr`) kopyalar (`Buffer.MemoryCopy`).
    *   **`_pgmDrawTimer`**: Arayüz (UI), saniyede sabit 25 kez (40ms interval) çalışan bir timer vasıtasıyla bu bellekten görüntüyü çeker (`PgmDrawTimer_Tick`). Bu sayede UI thread'i saniyede yüzlerce asenkron çağrıyla yorulmaz ve kilitlenmez.
    *   **Double Buffering**: `_pgmPreviewBmp1` ve `_pgmPreviewBmp2` kullanılarak çift tamponlama yapılmıştır. Bir tampon ekranda gösterilirken diğeri arka planda güncellenir.

### B. Bellek Sızıntısı ve GC Churn Azaltma (Zero-Allocation Preview)
*   **Sorun:** Her kare güncellemesinde `new Bitmap()` yapılması, saniyede 200 MB'ı aşan bir Garbage Collector (GC) yüküne yol açıyor ve GC temizleme aşamasında uygulamayı birkaç saniyeliğine tamamen donduruyordu.
*   **Çözüm:** 
    *   Sistem başlatılırken iki adet sabit `Bitmap` nesnesi (1920x1080, `Format32bppPArgb`) önceden tahsis edilir.
    *   Her kare güncellemesinde yeni nesne yaratılmaz; var olan bitmap nesnelerinin pikselleri `LockBits` ve `unsafe` bellek kopyalama (`Buffer.MemoryCopy`) ile doğrudan güncellenir.
    *   Logo Editöründe checkerboard (damalı arka plan) çizimi için her karede döngüyle kareler çizmek yerine, tek seferlik bir `TextureBrush` oluşturulmuş ve donanım hızlandırmalı tek bir `FillRectangle` çağrısına dönüştürülmüştür.

### C. Deadlock (Ölümcül Kilitlenme) Koruması
*   **Sorun:** Aynı kilidin (`_vlcLock`) hem çizim motoru, hem NDI gönderme, hem de UI thread tarafından beklenmesi zincirleme kilitlenmeye yol açıyordu.
*   **Çözüm:** 
    *   Arayüz çizimi için bağımsız bir `_uiLock` tanımlanmıştır. 
    *   VLC ve NDI arka plan işleri kendi thread'lerinde çalışırken UI thread'ini asla bloke etmez.
    *   NDI paket yakalama döngüsündeki (`NdiCaptureLoop`) `Thread.Sleep(1)` kaldırılmış ve yerine NDI SDK'nın doğal bloklama süresi olan `20ms` bekleme parametresi (`RecvCaptureV2` timeout) eklenmiştir. Bu sayede işlemci tüketimi %0'a yakın seviyede tutulur.

### D. Sonsuz Oynatma Döngüsü ve Ağ Gecikmesi Koruması
*   **Sorun:** Ağ paylaşımlarından okuma yaparken yaşanan milisaniyelik kesintiler VLC oynatıcısının "Sona Erdi" (Ended) veya "Hata" sinyali göndermesine yol açıyor, sistem sürekli bir sonraki videoya geçmeye çalışarak sonsuz bir döngü sarmalına giriyordu.
*   **Çözüm:**
    *   **`_consecutivePlaybackFailures`**: Üst üste gelen oynatma hataları ve 3 saniyeden kısa süren oynatım denemeleri takip edilir.
    *   Üst üste 3 kez başarısızlık veya döngü tespit edildiğinde sistem otomatik olarak yerel diskteki kesintisiz dolgu yayınına (`PlayFiller()`) geçerek yayının kararmasını ve uygulamanın çökmesini engeller.
    *   Yayın en az 5 saniye boyunca kesintisiz devam ederse hata sayacı otomatik olarak sıfırlanır.

---

## 🛠️ 3. Yeni Özellik Geliştirme Yönergeleri

Uygulamaya yeni bir özellik eklerken veya var olan kodları düzenlerken aşağıdaki kurallara **mutlaka** uyulmalıdır:

### 1. UI Thread Altın Kuralı
> **"Arayüz iş parçacığı (UI Thread) üzerinde asla ağır işlem yapma!"**
*   Ağ erişimi (UNC file access), veritabanı sorguları, dosya kopyalama (prefetch), CPU tabanlı ağır çizimler veya `Thread.Sleep` çağrıları asla UI thread üzerinde çalıştırılmamalıdır.
*   Bunun yerine `Task.Run` veya özel arka plan thread'leri kullanılmalıdır.

### 2. Kilit (Lock) Güvenliği
*   `_playlistItems` listesi üzerinde okuma veya yazma yaparken (özellikle arayüz yenileme ve prefetch işlemleri sırasında) mutlaka `lock (_playlistItems)` veya güvenli yerel kopyalar (`ToList()`) tercih edilmelidir.
*   Grafik tamponları kopyalanırken bellek sızıntısını ve güvensiz erişimi (`Access Violation Exception`) önlemek için mutlaka `lock (_uiLock)` bloğu kullanılmalıdır.

### 3. Kaynak Yönetimi (IDisposable)
*   Oluşturulan her `Bitmap`, `Graphics`, `Brush`, `Pen` ve unmanaged bellek tahsisi (`Marshal.AllocHGlobal`) mutlaka ilgili formun kapanışında (`OnFormClosing`) veya `using` blokları içinde dispose edilmelidir.
*   Çift tampon bitmap'lerinin dispose süreçleri kilit esnasında değil, form kapatılırken kontrollü şekilde gerçekleştirilmelidir.

---

## 📂 4. Dosya ve Dizin Yapısı Kılavuzu

*   **`/Forms/`**: Windows Forms ekranları. Tasarım kodları `.Designer.cs` dosyalarında, iş mantığı ise ana ve kısmi `.cs` dosyalarındadır.
*   **`/Services/`**: Çizim motoru (`RenderEngine`), yayın veritabanı servisleri ve ağ yayın alıcı servisleri.
*   **`NdiSdk.cs`**: NewTek NDI SDK sarmalayıcı sınıfı (interop).
*   **`Program.cs`**: Uygulama giriş noktası ve yüksek DPI ayarları.
