using System;
using System.IO;
using System.Net.Http;
using System.Text.Json;
using System.Threading.Tasks;

namespace BioPlayout.Services
{
    public class WeatherImageService
    {
        private static WeatherImageService? _instance;
        public static WeatherImageService Instance => _instance ??= new WeatherImageService();

        private readonly string _cacheDir;
        private readonly HttpClient _client;

        private WeatherImageService()
        {
            _cacheDir = Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "cache", "weather_images");
            if (!Directory.Exists(_cacheDir))
            {
                Directory.CreateDirectory(_cacheDir);
            }

            _client = new HttpClient();
            _client.DefaultRequestHeaders.Add("User-Agent", "BioPlayout/WeatherImageEngine-1.0 (contact: bu.cakirli@gmail.com)");
        }

        /// <summary>
        /// Bir şehir için en uygun arka plan resmi yolunu getirir. Bulamazsa veya hata alırsa null döner.
        /// </summary>
        public async Task<string?> GetCityImagePathAsync(string cityName)
        {
            string sanitized = SanitizeFileName(cityName);

            // 1. Kullanıcının özel yüklediği resim var mı kontrol et
            string customPath = Path.Combine(_cacheDir, $"{sanitized}_custom.jpg");
            if (File.Exists(customPath))
            {
                return customPath;
            }

            // 2. Önbellekte daha önce indirilmiş resim var mı kontrol et
            string cachedPath = Path.Combine(_cacheDir, $"{sanitized}.jpg");
            if (File.Exists(cachedPath))
            {
                return cachedPath;
            }

            // 3. Wikimedia Commons / Wikipedia API aracılığıyla otomatik bul ve indir
            try
            {
                string? url = await SearchWikimediaImageAsync(cityName);
                if (url == null)
                {
                    // Fallback to a curated high-quality generic Unsplash fallback
                    url = $"https://images.unsplash.com/photo-1549692520-acc6669e2f0c?q=80&w=1080"; // Modern Turkey/architecture background
                }

                if (url != null)
                {
                    byte[] data = await _client.GetByteArrayAsync(url);
                    await File.WriteAllBytesAsync(cachedPath, data);
                    return cachedPath;
                }
            }
            catch (Exception ex)
            {
                System.Diagnostics.Debug.WriteLine($"Error fetching city image for {cityName}: {ex.Message}");
            }

            return null;
        }

        /// <summary>
        /// Kullanıcının bu şehre ait özel bir resim yüklemesini sağlar.
        /// </summary>
        public void SaveCustomCityImage(string cityName, string sourceFilePath)
        {
            if (!File.Exists(sourceFilePath)) return;

            string sanitized = SanitizeFileName(cityName);
            string destPath = Path.Combine(_cacheDir, $"{sanitized}_custom.jpg");

            try
            {
                File.Copy(sourceFilePath, destPath, true);
            }
            catch (Exception ex)
            {
                System.Diagnostics.Debug.WriteLine($"Failed to save custom image: {ex.Message}");
            }
        }

        private async Task<string?> SearchWikimediaImageAsync(string cityName)
        {
            try
            {
                // Wikimedia Commons / Wikipedia API ile şehre en uygun telifsiz resmi arar
                string searchUrl = $"https://commons.wikimedia.org/w/api.php?action=query&list=search&srsearch={Uri.EscapeDataString(cityName + " Turkey building scenery")}&utf8=&format=json";
                string searchResponse = await _client.GetStringAsync(searchUrl);

                using (var doc = JsonDocument.Parse(searchResponse))
                {
                    var search = doc.RootElement.GetProperty("query").GetProperty("search");
                    if (search.GetArrayLength() > 0)
                    {
                        var firstResult = search[0];
                        string fileTitle = firstResult.GetProperty("title").GetString() ?? "";

                        if (!string.IsNullOrEmpty(fileTitle))
                        {
                            // Dosya bilgilerinden gerçek URL'yi çek
                            string infoUrl = $"https://commons.wikimedia.org/w/api.php?action=query&titles={Uri.EscapeDataString(fileTitle)}&prop=imageinfo&iiprop=url&format=json";
                            string infoResponse = await _client.GetStringAsync(infoUrl);

                            using (var infoDoc = JsonDocument.Parse(infoResponse))
                            {
                                var pages = infoDoc.RootElement.GetProperty("query").GetProperty("pages");
                                foreach (var page in pages.EnumerateObject())
                                {
                                    if (page.Value.TryGetProperty("imageinfo", out var imageInfoArr) && imageInfoArr.GetArrayLength() > 0)
                                    {
                                        return imageInfoArr[0].GetProperty("url").GetString();
                                    }
                                }
                            }
                        }
                    }
                }
            }
            catch
            {
                // Ignore and let it fall back
            }

            return null;
        }

        private string SanitizeFileName(string name)
        {
            foreach (char c in Path.GetInvalidFileNameChars())
            {
                name = name.Replace(c, '_');
            }
            return name.Replace(" ", "_").ToLowerInvariant();
        }
    }
}
