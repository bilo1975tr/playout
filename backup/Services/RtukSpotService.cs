using System;
using System.IO;
using System.Net.Http;
using System.Text.RegularExpressions;
using System.Threading.Tasks;
using System.Collections.Generic;
using System.Linq;
using BioPlayout.Models;
using SharpCompress.Archives;
using SharpCompress.Common;

namespace BioPlayout.Services
{
    public class RtukSpotService
    {
        private readonly DatabaseService _dbService;
        private static readonly object _lock = new object();

        public RtukSpotService(DatabaseService dbService)
        {
            _dbService = dbService;
        }

        private string CleanHtml(string input)
        {
            if (string.IsNullOrEmpty(input)) return "";
            string clean = Regex.Replace(input, "<[^>]*>", "").Trim();
            clean = System.Net.WebUtility.HtmlDecode(clean);
            clean = Regex.Replace(clean, @"\s+", " ");
            return clean;
        }

        private string GetSlug(string input)
        {
            if (string.IsNullOrEmpty(input)) return "spot";
            string slug = input.ToLowerInvariant()
                .Replace("ı", "i")
                .Replace("ğ", "g")
                .Replace("ü", "u")
                .Replace("ş", "s")
                .Replace("ö", "o")
                .Replace("ç", "c");
            
            slug = Regex.Replace(slug, @"[^a-z0-9\s-_]", "");
            slug = Regex.Replace(slug, @"\s+", "_");
            slug = slug.Trim('_');
            if (slug.Length > 50) slug = slug.Substring(0, 50);
            return slug;
        }

        public async Task<int> FetchAndParseRtukSpotsAsync(string url)
        {
            try
            {
                using (var client = new HttpClient())
                {
                    client.DefaultRequestHeaders.Add("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/115.0.0.0 Safari/537.36");
                    string html = await client.GetStringAsync(url);

                    // Kanun başlıklarını bulalım: örn "4207 SAYILI KANUN KAPSAMINDA YAYINLANACAK ÖNCELİKLİ YAYINLAR"
                    // Regex hem başlığı hem de sayfanın geri kalanındaki yerleşimini yakalar
                    var lawHeaderRegex = new Regex(@"(?i)(\d+)\s*SAYILI\s*KANUN\s*KAPSAMINDA\s*YAYINLANACAK\s*ÖNCELİKLİ\s*YAYINLAR", RegexOptions.Compiled);
                    var matches = lawHeaderRegex.Matches(html);

                    if (matches.Count == 0) return 0;

                    int count = 0;

                    for (int i = 0; i < matches.Count; i++)
                    {
                        int lawNo = int.Parse(matches[i].Groups[1].Value);
                        int startIdx = matches[i].Index;
                        int endIdx = (i + 1 < matches.Count) ? matches[i + 1].Index : html.Length;

                        string segment = html.Substring(startIdx, endIdx - startIdx);

                        // Bu segment içindeki tüm tablo satırlarını (tr) bulalım
                        var rowMatches = Regex.Matches(segment, @"<tr[^>]*>(.*?)</tr>", RegexOptions.Singleline);
                        foreach (Match rowMatch in rowMatches)
                        {
                            string rowHtml = rowMatch.Groups[1].Value;
                            if (rowHtml.Contains("<th") || rowHtml.Contains("KURUM-KURULUŞ")) continue;

                            var cellMatches = Regex.Matches(rowHtml, @"<td[^>]*>(.*?)</td>", RegexOptions.Singleline);
                            if (cellMatches.Count < 3) continue;

                            // Href .rar linkini arayalım
                            var linkMatch = Regex.Match(rowHtml, @"href=""([^""]+\.rar)""", RegexOptions.IgnoreCase);
                            if (!linkMatch.Success) continue;

                            string downloadUrl = linkMatch.Groups[1].Value;
                            if (!downloadUrl.StartsWith("http", StringComparison.OrdinalIgnoreCase))
                            {
                                downloadUrl = "https://www.rtuk.gov.tr" + (downloadUrl.StartsWith("/") ? "" : "/") + downloadUrl;
                            }

                            string kurum = CleanHtml(cellMatches[0].Groups[1].Value);
                            string spotTuru = cellMatches.Count > 1 ? CleanHtml(cellMatches[1].Groups[1].Value) : "1 adet TV";
                            string kararTarihi = cellMatches.Count > 2 ? CleanHtml(cellMatches[2].Groups[1].Value) : "";
                            string konu = cellMatches.Count > 3 ? CleanHtml(cellMatches[3].Groups[1].Value) : "";

                            if (string.IsNullOrEmpty(kurum) || kurum.Contains("KURUM-KURULUŞ")) continue;

                            var spot = new RtukSpot
                            {
                                KanunNo = lawNo,
                                KanunAdi = $"{lawNo} Sayılı Kanun Kapsamındaki Öncelikli Yayınlar",
                                KurumAdi = kurum,
                                SpotTuru = spotTuru,
                                KararTarihi = kararTarihi,
                                Konu = konu,
                                DownloadUrl = downloadUrl,
                                IsActive = true
                            };

                            _dbService.AddOrUpdateRtukSpot(spot);
                            count++;

                            // Otomatik kanun kuralı yoksa oluşturalım
                            var existingRules = _dbService.GetAllRtukRules();
                            if (!existingRules.Any(r => r.KanunNo == lawNo))
                            {
                                _dbService.SaveRtukRule(new RtukRule
                                {
                                    KanunNo = lawNo,
                                    AylikSureDakika = 90,
                                    PrimeTimeBaslangic = "17:00",
                                    PrimeTimeBitis = "22:00",
                                    PrimeTimeSureDakika = 30,
                                    GecerliSaatBaslangic = "08:00",
                                    GecerliSaatBitis = "22:00"
                                });
                            }
                        }
                    }

                    return count;
                }
            }
            catch (Exception ex)
            {
                FileLogHelper.SafeAppendAllText("rtuk_error.log", $"[{DateTime.Now}] Scrape Error: {ex.Message}\n{ex.StackTrace}\n");
                return 0;
            }
        }

        public async Task<bool> DownloadAndExtractSpotAsync(RtukSpot spot, Action<string> logAction)
        {
            try
            {
                // Eğer zaten indirilmişse ve video dosyası mevcutsa tekrar çekme!
                if (!string.IsNullOrEmpty(spot.LocalPath) && File.Exists(spot.LocalPath))
                {
                    logAction?.Invoke($"Kamu spotu zaten indirilmiş: {spot.KurumAdi}");
                    return true;
                }

                logAction?.Invoke($"İndiriliyor: {spot.KurumAdi} -> {spot.DownloadUrl}");

                using (var client = new HttpClient())
                {
                    client.DefaultRequestHeaders.Add("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/115.0.0.0 Safari/537.36");
                    var bytes = await client.GetByteArrayAsync(spot.DownloadUrl);

                    string tempRar = Path.Combine(Path.GetTempPath(), $"{Guid.NewGuid()}.rar");
                    File.WriteAllBytes(tempRar, bytes);

                    string targetFolder = Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "RTUK_SPOTS", spot.KanunNo.ToString(), GetSlug(spot.KurumAdi));
                    if (!Directory.Exists(targetFolder)) Directory.CreateDirectory(targetFolder);

                    logAction?.Invoke($"Arşiv ayıklanıyor: {spot.KurumAdi}");

                    using (var archive = ArchiveFactory.Open(tempRar))
                    {
                        foreach (var entry in archive.Entries)
                        {
                            if (!entry.IsDirectory)
                            {
                                string ext = Path.GetExtension(entry.Key).ToLower();
                                if (ext == ".mp4" || ext == ".webm" || ext == ".mkv" || ext == ".mov" || ext == ".avi")
                                {
                                    string destFileName = Path.Combine(targetFolder, Path.GetFileName(entry.Key));
                                    entry.WriteToFile(destFileName, new ExtractionOptions { ExtractFullPath = false, Overwrite = true });
                                    spot.LocalPath = destFileName;
                                }
                            }
                        }
                    }

                    try { File.Delete(tempRar); } catch { }

                    if (!string.IsNullOrEmpty(spot.LocalPath) && File.Exists(spot.LocalPath))
                    {
                        spot.IsActive = true;
                        _dbService.AddOrUpdateRtukSpot(spot);
                        logAction?.Invoke($"Başarıyla indirildi ve ayıklandı: {Path.GetFileName(spot.LocalPath)}");
                        return true;
                    }
                    else
                    {
                        logAction?.Invoke($"UYARI: Arşivden geçerli video dosyası (.mp4, .webm vb.) çıkmadı: {spot.KurumAdi}");
                        return false;
                    }
                }
            }
            catch (Exception ex)
            {
                logAction?.Invoke($"Hata oluştu: {ex.Message}");
                FileLogHelper.SafeAppendAllText("rtuk_error.log", $"[{DateTime.Now}] Download Error for {spot.KurumAdi}: {ex.Message}\n{ex.StackTrace}\n");
                return false;
            }
        }

        public RtukSpot? GetPendingRtukSpot()
        {
            var now = DateTime.Now;
            var rules = _dbService.GetAllRtukRules();
            var spots = _dbService.GetAllRtukSpots().Where(s => s.IsActive && !string.IsNullOrEmpty(s.LocalPath) && File.Exists(s.LocalPath)).ToList();
            
            if (spots.Count == 0) return null;

            foreach (var rule in rules)
            {
                if (!IsTimeInInterval(now, rule.GecerliSaatBaslangic, rule.GecerliSaatBitis))
                    continue;

                var lawSpots = spots.Where(s => s.KanunNo == rule.KanunNo).ToList();
                if (lawSpots.Count == 0) continue;

                double playedTotal = _dbService.GetRtukPlaySecondsThisMonth(rule.KanunNo);
                double playedPt = _dbService.GetRtukPrimeTimePlaySecondsThisMonth(rule.KanunNo, rule.PrimeTimeBaslangic, rule.PrimeTimeBitis);

                bool needToPlay = false;

                // Prime Time Kontrolü (17:00-22:00 gibi)
                bool isPtNow = IsTimeInInterval(now, rule.PrimeTimeBaslangic, rule.PrimeTimeBitis);
                if (isPtNow)
                {
                    double targetPtSeconds = rule.PrimeTimeSureDakika * 60;
                    if (playedPt < targetPtSeconds)
                    {
                        needToPlay = true;
                    }
                }

                // Aylık Toplam Kontrolü (90 dakika gibi)
                if (!needToPlay)
                {
                    double targetTotalSeconds = rule.AylikSureDakika * 60;
                    if (playedTotal < targetTotalSeconds)
                    {
                        needToPlay = true;
                    }
                }

                if (needToPlay)
                {
                    // Bu kanunun aktif spotlarından rastgele birini seçelim
                    var rnd = new Random();
                    return lawSpots[rnd.Next(lawSpots.Count)];
                }
            }

            return null;
        }

        private bool IsTimeInInterval(DateTime time, string startStr, string endStr)
        {
            try
            {
                var start = TimeSpan.Parse(startStr);
                var end = TimeSpan.Parse(endStr);
                var current = time.TimeOfDay;
                if (start <= end)
                {
                    return current >= start && current <= end;
                }
                else
                {
                    return current >= start || current <= end;
                }
            }
            catch
            {
                return false;
            }
        }
    }
}
