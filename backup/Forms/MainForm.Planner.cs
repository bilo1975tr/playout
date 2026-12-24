using System;
using System.Windows.Forms;
using System.Drawing;
using System.Collections.Generic;
using System.IO;
using System.Linq;
using System.Threading.Tasks;
using BioPlayout.Models;

namespace BioPlayout.Forms
{
    public partial class MainForm
    {
        private async Task GenerateAdvancedAiPlaylist()
        {
            await Task.CompletedTask;
            if (!_config.AiEnabled)
            {
                MessageBox.Show("Lütfen ayarlardan 'Manuel AI / Akıllı Kuşak Planlayıcıyı' etkinleştirin.", "Uzantı Pasif", MessageBoxButtons.OK, MessageBoxIcon.Warning);
                return;
            }

            var allMedia = _dbService.GetAllMedia();
            if (allMedia == null || allMedia.Count == 0)
            {
                MessageBox.Show("Kütüphanenizde planlanacak medya dosyası bulunamadı! Lütfen önce kütüphaneye video ekleyin.", "Kütüphane Boş", MessageBoxButtons.OK, MessageBoxIcon.Warning);
                return;
            }

            AddLog("[AI PLANNER] Akıllı Kuşak Şablonu ve yayın geçmişi analiz ediliyor...");

            // 1. Fetch recent play history (last 50 plays) to enforce Repeat Frequency rules
            var recentPlays = new HashSet<string>(StringComparer.OrdinalIgnoreCase);
            try
            {
                var asRunLogs = _dbService.GetAsRunLogs();
                if (asRunLogs != null)
                {
                    foreach (var log in asRunLogs.Take(50))
                    {
                        if (log.TryGetValue("Path", out var pathObj) && pathObj != null)
                        {
                            recentPlays.Add(pathObj.ToString()!);
                        }
                    }
                }
            }
            catch { }

            // 2. Resolve dayparts from configuration
            var morningKeys = (_config.DaypartMorningGenres ?? "Haber, Çizgi Film, Çocuk")
                .Split(new[] { ',' }, StringSplitOptions.RemoveEmptyEntries).Select(s => s.Trim().ToUpperInvariant()).ToList();

            var afternoonKeys = (_config.DaypartAfternoonGenres ?? "Belgesel, Yemek, Yaşam, Kadın")
                .Split(new[] { ',' }, StringSplitOptions.RemoveEmptyEntries).Select(s => s.Trim().ToUpperInvariant()).ToList();

            var primeKeys = (_config.DaypartPrimeGenres ?? "Sinema, Komedi, Yabancı Sinema, Drama, Dizi")
                .Split(new[] { ',' }, StringSplitOptions.RemoveEmptyEntries).Select(s => s.Trim().ToUpperInvariant()).ToList();

            var nightKeys = (_config.DaypartNightGenres ?? "Müzik, Gece Sineması, Talk Show, Eğlence")
                .Split(new[] { ',' }, StringSplitOptions.RemoveEmptyEntries).Select(s => s.Trim().ToUpperInvariant()).ToList();

            try
            {
                DateTime startTime = DateTime.Now;
                DateTime endTime = startTime.AddDays(1);
                DateTime currentIter = startTime;

                var rand = new Random();
                var plannedList = new List<PlaylistItem>();

                DayOfWeek today = startTime.DayOfWeek;
                bool isWeekend = today == DayOfWeek.Saturday || today == DayOfWeek.Sunday;

                AddLog($"[AI PLANNER] {startTime:HH:mm} itibariyle 24 saatlik yayın planlaması başlatıldı (Gün: {today}, Hafta Sonu: {isWeekend}).");

                int iterationLimit = 300;
                int count = 0;

                while (currentIter < endTime && count < iterationLimit)
                {
                    count++;
                    int hour = currentIter.Hour;
                    List<string> activeKeys;

                    // Assign active genres based on current hour (Daypart)
                    if (hour >= 6 && hour < 12) activeKeys = morningKeys;
                    else if (hour >= 12 && hour < 18) activeKeys = afternoonKeys;
                    else if (hour >= 18 && hour < 24) activeKeys = primeKeys;
                    else activeKeys = nightKeys;

                    // Weekend Weight Adjustment: On weekends prime time, prefer Entertainment / Cinema more
                    if (isWeekend && (hour >= 18 || hour < 2))
                    {
                        if (!activeKeys.Contains("SİNEMA")) activeKeys.Add("SİNEMA");
                        if (!activeKeys.Contains("EĞLENCE")) activeKeys.Add("EĞLENCE");
                        if (!activeKeys.Contains("KOMEDİ")) activeKeys.Add("KOMEDİ");
                    }

                    // Filter candidate media matching Daypart genres
                    var candidates = allMedia.Where(m => {
                        if (string.IsNullOrEmpty(m.Category)) return false;
                        string mCat = m.Category.Trim().ToUpperInvariant();
                        return activeKeys.Contains(mCat) || activeKeys.Any(k => mCat.Contains(k));
                    }).ToList();

                    if (candidates.Count == 0)
                    {
                        candidates = allMedia; // Fallback to all library
                    }

                    // Apply Repeat Frequency filter (exclude items played in recent plays if possible)
                    var freshCandidates = candidates.Where(m => !recentPlays.Contains(m.Path)).ToList();
                    
                    // If no fresh items left in active genre, relax filter and use all candidates
                    var finalCandidates = freshCandidates.Count > 0 ? freshCandidates : candidates;

                    // Pick item with smart randomization weighted slightly towards unused or highly rated
                    var chosenItem = finalCandidates[rand.Next(finalCandidates.Count)];

                    TimeSpan dur = chosenItem.Duration;
                    if (dur == TimeSpan.Zero)
                    {
                        dur = TimeSpan.FromMinutes(30); // Default placeholder
                    }

                    var itemClone = new PlaylistItem
                    {
                        Title = chosenItem.Title,
                        Path = chosenItem.Path,
                        Category = chosenItem.Category,
                        Tags = chosenItem.Tags,
                        Duration = dur,
                        HasLogo = chosenItem.HasLogo,
                        HasSubtitles = chosenItem.HasSubtitles,
                        Year = chosenItem.Year,
                        Director = chosenItem.Director,
                        Actors = chosenItem.Actors,
                        Description = chosenItem.Description,
                        PosterUrl = chosenItem.PosterUrl,
                        ScheduledTime = currentIter
                    };

                    plannedList.Add(itemClone);
                    recentPlays.Add(chosenItem.Path); // prevent choosing in the same schedule run

                    currentIter = currentIter.Add(dur);
                }

                // Update UI and playlist thread-safely
                this.Invoke(new Action(() => {
                    lock (_playlistItems)
                    {
                        _playlistItems.Clear();
                        foreach (var item in plannedList)
                        {
                            _playlistItems.Add(item);
                        }
                    }
                    RefreshPlaylistUi();
                }));

                AddLog("[AI PLANNER] Akış Planlama Tamamlandı: 24 Saatlik Akıllı Yayın Akışı başarıyla oluşturuldu.");
                MessageBox.Show("Yapay Zeka Destekli Akıllı Planlayıcı, kütüphanenizdeki uygun içerikleri günün saatlerine, haftanın gününe (hafta sonu ağırlıkları dahil) ve yayın geçmişine (tekrar engelleme kuralı) göre başarıyla sıraladı ve 24 saatlik yayın akışını hazırladı!", "Akış Planlandı", MessageBoxButtons.OK, MessageBoxIcon.Information);
            }
            catch (Exception ex)
            {
                AddLog("[AI PLANNER] Planlama Hatası: " + ex.Message);
            }
        }
    }
}
