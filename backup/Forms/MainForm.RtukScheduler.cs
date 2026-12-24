using System;
using System.Collections.Generic;
using System.IO;
using System.Linq;
using System.Threading.Tasks;
using System.Windows.Forms;
using BioPlayout.Models;

namespace BioPlayout.Forms
{
    public partial class MainForm
    {
        private bool _isProcessingRtuk = false;
        private static int _lastSelectedSpotIndex = 0;

        /// <summary>
        /// Proaktif RTÜK Enjektörü ve Sanal Film Bölücü.
        /// Çalma listesini tarar, her saatin 20. ve 40. dakikalarına denk gelecek şekilde uzun filmleri sanal olarak bölerek
        /// araya veritabanındaki aktif kamu spotlarından birini INSERT eder.
        /// </summary>
        public void InjectRtukSpotsAndSplitFilmsProactively()
        {
            if (!_config.RtukAutoPlaySpots) return;
            if (_isProcessingRtuk) return;

            _isProcessingRtuk = true;

            try
            {
                // Veritabanındaki aktif kamu spotlarını yükle
                var activeSpots = _dbService.GetAllRtukSpots()
                    .Where(s => s.IsActive && !string.IsNullOrEmpty(s.LocalPath) && File.Exists(s.LocalPath))
                    .ToList();

                if (activeSpots.Count == 0)
                {
                    AddLog("[RTÜK ENJEKTÖRÜ] Veritabanında yayınlanabilir aktif/indirili kamu spotu bulunamadı!");
                    return;
                }

                bool playlistChanged = false;
                
                lock (_playlistItems)
                {
                    DateTime currentStart = DateTime.Now;

                    // Eğer aktif oynatılan bir video varsa bitiş zamanını referans alalım
                    if (_currentItem != null && _programPlayer != null && _programPlayer.IsPlaying)
                    {
                        long remMs = _programPlayer.Length - _programPlayer.Time;
                        if (remMs > 0)
                        {
                            currentStart = currentStart.AddMilliseconds(remMs);
                        }
                    }

                    int startIndex = GetPlaylistSelectedIndex() + 1;
                    if (startIndex < 0) startIndex = 0;

                    // Çalma listesini sondan başa tarayalım ki araya ekleme yaparken indeksler kaymasın
                    for (int i = _playlistItems.Count - 1; i >= startIndex; i--)
                    {
                        var item = _playlistItems[i];

                        // Zaten bölünen, kilitli veya kamu spotu olanları es geç
                        if (item.IsRtukSpot || item.IsLocked || item.Title.Contains("(Part ") || item.Duration <= TimeSpan.FromMinutes(10))
                        {
                            continue;
                        }

                        // Bu elemanın tahmini başlama zamanını hesaplayalım
                        // (Öncesindeki ögelerin toplam süresini currentStart üzerine ekleyerek bulacağız)
                        DateTime itemStart = currentStart;
                        for (int k = startIndex; k < i; k++)
                        {
                            itemStart = itemStart.Add(_playlistItems[k].Duration);
                        }
                        DateTime itemEnd = itemStart.Add(item.Duration);

                        // Bu yayının süresi boyunca saatlik 20. veya 40. dakika geçişi var mı?
                        DateTime targetSplitTime = DateTime.MinValue;

                        // itemStart'tan başlayıp dakika dakika kontrol edelim
                        DateTime temp = itemStart;
                        while (temp < itemEnd)
                        {
                            if (temp.Minute == 20 || temp.Minute == 40)
                            {
                                // Geçiş anı bulundu! Tam bu dakikada bölelim.
                                targetSplitTime = temp;
                                break;
                            }
                            temp = temp.AddMinutes(1);
                        }

                        if (targetSplitTime != DateTime.MinValue && targetSplitTime > itemStart && targetSplitTime < itemEnd)
                        {
                            // Sanal olarak ikiye bölme noktası (milisaniye cinsinden offset)
                            TimeSpan firstPartDuration = targetSplitTime - itemStart;
                            long splitOffsetMs = (long)firstPartDuration.TotalMilliseconds;

                            // Orijinal toplam milisaniye
                            long originalTotalMs = (long)item.Duration.TotalMilliseconds;

                            if (splitOffsetMs > 10000 && (originalTotalMs - splitOffsetMs) > 10000) // Her iki taraf da en az 10 sn olmalı
                            {
                                AddLog($"[RTÜK ENJEKTÖRÜ] '{item.Title}' yayını {targetSplitTime:HH:mm:ss} geçişinde sanal olarak bölünerek kamu spotu enjekte ediliyor.");

                                // Sıradaki aktif kamu spotunu seç
                                _lastSelectedSpotIndex = _lastSelectedSpotIndex % activeSpots.Count;
                                var chosenSpot = activeSpots[_lastSelectedSpotIndex];
                                _lastSelectedSpotIndex++;

                                // Part 1 Oluştur
                                var part1 = new PlaylistItem
                                {
                                    Title = $"{item.Title} (Part 1)",
                                    Path = item.Path,
                                    Category = item.Category,
                                    StartTime = item.StartTime,
                                    EndTime = item.StartTime + splitOffsetMs,
                                    Duration = TimeSpan.FromMilliseconds(splitOffsetMs),
                                    ExpectedDuration = TimeSpan.FromMilliseconds(splitOffsetMs),
                                    Director = item.Director,
                                    Description = item.Description,
                                    PosterUrl = item.PosterUrl,
                                    RtukRating = item.RtukRating,
                                    RtukViolence = item.RtukViolence,
                                    RtukSexuality = item.RtukSexuality,
                                    RtukNegative = item.RtukNegative
                                };

                                // Kamu Spotu Oluştur
                                var spotItem = new PlaylistItem
                                {
                                    Title = $"[RTÜK KAMU SPOTU] {chosenSpot.KurumAdi} - {chosenSpot.Konu}",
                                    Path = chosenSpot.LocalPath,
                                    Category = "KAMU SPOTU",
                                    StartTime = 0,
                                    EndTime = 0,
                                    Duration = TimeSpan.FromSeconds(45), // Varsayılan 45sn
                                    ExpectedDuration = TimeSpan.FromSeconds(45),
                                    IsLocked = true,
                                    IsRtukSpot = true
                                };

                                // Part 2 Oluştur
                                long remainingMs = originalTotalMs - splitOffsetMs;
                                var part2 = new PlaylistItem
                                {
                                    Title = $"{item.Title} (Part 2)",
                                    Path = item.Path,
                                    Category = item.Category,
                                    StartTime = item.StartTime + splitOffsetMs,
                                    EndTime = item.EndTime,
                                    Duration = TimeSpan.FromMilliseconds(remainingMs),
                                    ExpectedDuration = TimeSpan.FromMilliseconds(remainingMs),
                                    Director = item.Director,
                                    Description = item.Description,
                                    PosterUrl = item.PosterUrl,
                                    RtukRating = item.RtukRating,
                                    RtukViolence = item.RtukViolence,
                                    RtukSexuality = item.RtukSexuality,
                                    RtukNegative = item.RtukNegative
                                };

                                // Orijinal elemanı listeden kaldır ve bölümleri yerleştir
                                _playlistItems.RemoveAt(i);
                                _playlistItems.Insert(i, part2);
                                _playlistItems.Insert(i, spotItem);
                                _playlistItems.Insert(i, part1);

                                playlistChanged = true;
                            }
                        }
                    }
                }

                if (playlistChanged)
                {
                    RefreshPlaylistUi();
                }
            }
            catch (Exception ex)
            {
                AddLog($"[RTÜK ENJEKTÖRÜ HATASI] Proaktif enjeksiyon başarısız: {ex.Message}");
            }
            finally
            {
                _isProcessingRtuk = false;
            }
        }

        /// <summary>
        /// Günlük RTÜK Kamu Spotu Güncelleyici ve Kontrolcüsü.
        /// Kamu spotlarını her gün kontrol eder, yeni olanları otomatik olarak çeker ve yerel kütüphaneye kaydeder.
        /// </summary>
        public async Task SyncRtukSpotsDailyAsync()
        {
            if (!_config.RtukAutoPlaySpots) return;

            // Her gün 1 defa kontrol etmek için tarih karşılaştırması yapıyoruz
            if (_config.RtukLastSyncTime.Date >= DateTime.Today && _config.RtukLastSyncTime != DateTime.MinValue)
            {
                return;
            }

            AddLog("[RTÜK] Günlük kamu spotları ve mevzuat güncellemeleri kontrol ediliyor...");

            try
            {
                string url = "https://www.rtuk.gov.tr/oncelikli-yayinlar/1687";
                int count = await Task.Run(() => _rtukSpotService.FetchAndParseRtukSpotsAsync(url));

                _config.RtukLastSyncTime = DateTime.Now;
                SaveConfig();

                if (count > 0)
                {
                    AddLog($"[RTÜK] Günlük senkronizasyon tamamlandı! {count} adet yeni/güncel kamu spotu veritabanına işlendi.");
                }
                else
                {
                    AddLog("[RTÜK] Günlük kontrol yapıldı. Sitede yeni bir kamu spotu değişikliği tespit edilmedi.");
                }
            }
            catch (Exception ex)
            {
                AddLog($"[RTÜK GÜNLÜK SENKRONİZASYON HATASI] {ex.Message}");
            }
        }
    }
}
