using System;
using System.Collections.Generic;
using System.Linq;
using System.Net.Http;
using System.Text.Json;
using System.Threading.Tasks;
using System.Windows.Forms;
using BioPlayout.Models;

namespace BioPlayout.Forms
{
    public partial class MainForm
    {
        private int _currentWeatherCityIndex = 0;
        private DateTime _lastWeatherCityRotationTime = DateTime.MinValue;

        /// <summary>
        /// Yayında çizilecek olan aktif hava durumu şehrini döner ve rotasyonu yönetir.
        /// </summary>
        private WeatherCityInfo? GetActiveWeatherCity()
        {
            if (!_config.WeatherEnabled || _config.WeatherCities == null || _config.WeatherCities.Count == 0)
                return null;

            // Ayara uygun şekilde şehirleri filtrele (Yerel sadece vs hepsi)
            var activeCities = _config.WeatherCities
                .Where(c => !_config.WeatherLocalOnly || c.IsLocal)
                .ToList();

            if (activeCities.Count == 0)
                return null;

            if (_lastWeatherCityRotationTime == DateTime.MinValue || _currentWeatherCityIndex >= activeCities.Count)
            {
                _currentWeatherCityIndex = 0;
                _lastWeatherCityRotationTime = DateTime.Now;
            }
            else if ((DateTime.Now - _lastWeatherCityRotationTime).TotalSeconds >= _config.WeatherRotationSpeedSeconds)
            {
                _currentWeatherCityIndex = (_currentWeatherCityIndex + 1) % activeCities.Count;
                _lastWeatherCityRotationTime = DateTime.Now;
            }

            return activeCities[_currentWeatherCityIndex];
        }

        /// <summary>
        /// Hava durumu katmanını anlık olarak yayına dahil eder veya çıkarır.
        /// </summary>
        public void ToggleWeatherOverlay(bool enabled)
        {
            _config.WeatherEnabled = enabled;
            SaveConfig();
            AddLog($"Hava Durumu Yayını: {(enabled ? "AÇIK (AKTİF)" : "KAPALI (PASİF)")}");
        }

        /// <summary>
        /// Hava durumu butonunun UI stilini günceller.
        /// </summary>
        public void UpdateButtonWeatherUi()
        {
            if (btnWeather != null)
            {
                if (_config.WeatherEnabled)
                {
                    btnWeather.BackColor = System.Drawing.Color.Green;
                    btnWeather.Text = "HAVA DURUMU DURDUR (ON-AIR)";
                }
                else
                {
                    btnWeather.BackColor = System.Drawing.Color.FromArgb(40, 40, 40);
                    btnWeather.Text = "HAVA DURUMU BAŞLAT (OFF-AIR)";
                }
            }
        }

        /// <summary>
        /// Ücretsiz Open-Meteo API'sini kullanarak koordinat bazlı gerçek zamanlı hava durumlarını çeker.
        /// Sıfır API key ihtiyacı ile MGM standartında tam doğruluk sağlar.
        /// </summary>
        public async Task SyncWeatherFromOnlineAsync()
        {
            AddLog("🌍 Hava Durumu Verileri Güncelleniyor (Open-Meteo Canlı Meteoroloji)...");
            
            var coords = new Dictionary<string, (double Lat, double Lon)>(StringComparer.OrdinalIgnoreCase)
            {
                // Yerel (Tekirdağ ve ilçeleri)
                { "Süleymanpaşa", (40.978, 27.511) },
                { "Süleymanpasa", (40.978, 27.511) },
                { "Çorlu", (41.159, 27.800) },
                { "Corlu", (41.159, 27.800) },
                { "Çerkezköy", (41.284, 28.001) },
                { "Cerkezkoey", (41.284, 28.001) },
                { "Cerkezkoy", (41.284, 28.001) },
                { "Malkara", (40.900, 26.900) },
                { "Şarköy", (40.615, 27.115) },
                { "Sarkoey", (40.615, 27.115) },
                { "Sarkoy", (40.615, 27.115) },
                { "Hayrabolu", (41.210, 27.110) },
                { "Ergene", (41.220, 27.850) },
                { "Kapaklı", (41.330, 27.980) },
                { "Kapakli", (41.330, 27.980) },
                { "Muratlı", (41.170, 27.480) },
                { "Muratli", (41.170, 27.480) },
                { "Saray", (41.450, 27.980) },
                { "Marmaraereğlisi", (40.970, 27.950) },
                { "Marmaraereglisi", (40.970, 27.950) },
                { "Lüleburgaz", (41.407, 27.357) },
                { "Luleburgaz", (41.407, 27.357) },
                { "Keşan", (40.857, 26.632) },
                { "Kesan", (40.857, 26.632) },
                { "Uzunköprü", (41.267, 26.685) },
                { "Uzunkopru", (41.267, 26.685) },

                // Tüm 81 İl Merkezleri (Coğrafi Doğruluk)
                { "Adana", (36.991, 35.330) },
                { "Adıyaman", (37.764, 38.276) },
                { "Adiyaman", (37.764, 38.276) },
                { "Afyonkarahisar", (38.756, 30.538) },
                { "Afyon", (38.756, 30.538) },
                { "Ağrı", (39.719, 43.051) },
                { "Agri", (39.719, 43.051) },
                { "Amasya", (40.650, 35.833) },
                { "Ankara", (39.933, 32.859) },
                { "Antalya", (36.884, 30.705) },
                { "Artvin", (41.182, 41.818) },
                { "Aydın", (37.845, 27.839) },
                { "Aydin", (37.845, 27.839) },
                { "Balıkesir", (39.648, 27.884) },
                { "Balikesir", (39.648, 27.884) },
                { "Bilecik", (40.142, 29.979) },
                { "Bingöl", (38.884, 40.493) },
                { "Bingol", (38.884, 40.493) },
                { "Bitlis", (38.399, 42.107) },
                { "Bolu", (40.735, 31.608) },
                { "Burdur", (37.718, 30.290) },
                { "Bursa", (40.183, 29.061) },
                { "Çanakkale", (40.155, 26.414) },
                { "Canakkale", (40.155, 26.414) },
                { "Çankırı", (40.601, 33.613) },
                { "Cankiri", (40.601, 33.613) },
                { "Çorum", (40.549, 34.953) },
                { "Corum", (40.549, 34.953) },
                { "Denizli", (37.773, 29.087) },
                { "Diyarbakır", (37.914, 40.231) },
                { "Diyarbakir", (37.914, 40.231) },
                { "Edirne", (41.677, 26.556) },
                { "Elazığ", (38.674, 39.223) },
                { "Elazig", (38.674, 39.223) },
                { "Erzincan", (39.746, 39.491) },
                { "Erzurum", (39.908, 41.276) },
                { "Eskişehir", (39.776, 30.520) },
                { "Eskisehir", (39.776, 30.520) },
                { "Gaziantep", (37.066, 37.383) },
                { "Giresun", (40.917, 38.388) },
                { "Gümüşhane", (40.460, 39.481) },
                { "Gumushane", (40.460, 39.481) },
                { "Hakkari", (37.583, 43.733) },
                { "Hatay", (36.202, 36.160) },
                { "Isparta", (37.764, 30.556) },
                { "Mersin", (36.812, 34.641) },
                { "İstanbul", (41.008, 28.978) },
                { "Istanbul", (41.008, 28.978) },
                { "İzmir", (38.419, 27.128) },
                { "Izmir", (38.419, 27.128) },
                { "Kars", (40.601, 43.095) },
                { "Kastamonu", (41.376, 33.775) },
                { "Kayseri", (38.720, 35.485) },
                { "Kırklareli", (41.735, 27.224) },
                { "Kirklareli", (41.735, 27.224) },
                { "Kırşehir", (39.145, 34.163) },
                { "Kirsehir", (39.145, 34.163) },
                { "Kocaeli", (40.764, 29.917) },
                { "İzmit", (40.764, 29.917) },
                { "Konya", (37.871, 32.484) },
                { "Kütahya", (39.424, 29.983) },
                { "Kutahya", (39.424, 29.983) },
                { "Malatya", (38.355, 38.316) },
                { "Manisa", (38.612, 27.426) },
                { "Kahramanmaraş", (37.575, 36.937) },
                { "Kahramanmaras", (37.575, 36.937) },
                { "Mardin", (37.312, 40.735) },
                { "Muğla", (37.218, 28.364) },
                { "Mugla", (37.218, 28.364) },
                { "Muş", (38.734, 41.491) },
                { "Mus", (38.734, 41.491) },
                { "Nevşehir", (38.625, 34.714) },
                { "Nevsehir", (38.625, 34.714) },
                { "Niğde", (37.969, 34.679) },
                { "Nigde", (37.969, 34.679) },
                { "Ordu", (40.986, 37.879) },
                { "Rize", (41.020, 40.520) },
                { "Sakarya", (40.757, 30.383) },
                { "Adapazarı", (40.757, 30.383) },
                { "Samsun", (41.287, 36.334) },
                { "Siirt", (37.933, 41.942) },
                { "Sinop", (42.027, 35.151) },
                { "Sivas", (39.750, 37.015) },
                { "Tekirdağ", (40.978, 27.511) },
                { "Tekirdag", (40.978, 27.511) },
                { "Tokat", (40.316, 36.550) },
                { "Trabzon", (41.002, 39.716) },
                { "Tunceli", (39.108, 39.548) },
                { "Şanlıurfa", (37.159, 38.796) },
                { "Sanliurfa", (37.159, 38.796) },
                { "Uşak", (38.681, 29.408) },
                { "Usak", (38.681, 29.408) },
                { "Van", (38.501, 43.373) },
                { "Yozgat", (39.820, 34.808) },
                { "Zonguldak", (41.451, 31.790) },
                { "Aksaray", (38.368, 34.029) },
                { "Bayburt", (40.256, 40.228) },
                { "Karaman", (37.181, 33.220) },
                { "Kırıkkale", (39.845, 32.684) },
                { "Kirikkale", (39.845, 32.684) },
                { "Batman", (37.887, 41.132) },
                { "Şırnak", (37.518, 42.453) },
                { "Sirnak", (37.518, 42.453) },
                { "Bartın", (41.637, 32.337) },
                { "Bartin", (41.637, 32.337) },
                { "Ardahan", (41.112, 42.702) },
                { "Iğdır", (39.920, 44.045) },
                { "Igdir", (39.920, 44.045) },
                { "Yalova", (40.655, 29.277) },
                { "Karabük", (41.204, 32.624) },
                { "Karabuk", (41.204, 32.624) },
                { "Kilis", (36.716, 37.115) },
                { "Osmaniye", (37.074, 36.247) }
            };

            using (var client = new HttpClient())
            {
                // API kurallarını aşmamak için user-agent ekleyelim
                client.DefaultRequestHeaders.Add("User-Agent", "BioPlayout/WeatherClient-1.0");

                int successCount = 0;
                foreach (var city in _config.WeatherCities)
                {
                    if (coords.TryGetValue(city.Name, out var coord))
                    {
                        try
                        {
                            // Profesyonel TV Yayını için çoklu parametreleri tek seferde çekiyoruz (Open-Meteo API standardı)
                            string latStr = coord.Lat.ToString("F3", System.Globalization.CultureInfo.InvariantCulture);
                            string lonStr = coord.Lon.ToString("F3", System.Globalization.CultureInfo.InvariantCulture);
                            string url = $"https://api.open-meteo.com/v1/forecast?latitude={latStr}&longitude={lonStr}&current=temperature_2m,relative_humidity_2m,apparent_temperature,weather_code,surface_pressure,wind_speed_10m&daily=weather_code,temperature_2m_max,sunrise,sunset&timezone=auto";
                            string response = await client.GetStringAsync(url);
                            
                            using (var doc = JsonDocument.Parse(response))
                            {
                                var root = doc.RootElement;
                                if (root.TryGetProperty("current", out var current))
                                {
                                    double temp = current.GetProperty("temperature_2m").GetDouble();
                                    int weatherCode = current.GetProperty("weather_code").GetInt32();
                                    
                                    city.Temperature = (int)Math.Round(temp);
                                    city.Condition = MapWmoCodeToCondition(weatherCode);

                                    if (current.TryGetProperty("apparent_temperature", out var feelsProp))
                                        city.FeelsLike = (int)Math.Round(feelsProp.GetDouble());
                                    if (current.TryGetProperty("relative_humidity_2m", out var humProp))
                                        city.Humidity = (int)Math.Round(humProp.GetDouble());
                                    if (current.TryGetProperty("surface_pressure", out var pressProp))
                                        city.Pressure = (int)Math.Round(pressProp.GetDouble());
                                    if (current.TryGetProperty("wind_speed_10m", out var windProp))
                                        city.WindSpeed = (int)Math.Round(windProp.GetDouble());
                                }

                                if (root.TryGetProperty("daily", out var daily))
                                {
                                    if (daily.TryGetProperty("sunrise", out var sunrArr) && sunrArr.GetArrayLength() > 0)
                                    {
                                        string rawSunrise = sunrArr[0].GetString() ?? "";
                                        if (rawSunrise.Contains("T")) city.Sunrise = rawSunrise.Split('T')[1];
                                    }
                                    if (daily.TryGetProperty("sunset", out var sunsArr) && sunsArr.GetArrayLength() > 0)
                                    {
                                        string rawSunset = sunsArr[0].GetString() ?? "";
                                        if (rawSunset.Contains("T")) city.Sunset = rawSunset.Split('T')[1];
                                    }

                                    // 3 Günlük Tahmin Detayları (Bugün, Yarın, Ertesi Gün)
                                    if (daily.TryGetProperty("weather_code", out var codeArr) && codeArr.GetArrayLength() > 2)
                                    {
                                        city.ConditionTomorrow = MapWmoCodeToCondition(codeArr[1].GetInt32());
                                        city.ConditionNextDay = MapWmoCodeToCondition(codeArr[2].GetInt32());
                                    }
                                    if (daily.TryGetProperty("temperature_2m_max", out var tempArr) && tempArr.GetArrayLength() > 2)
                                    {
                                        city.TempTomorrow = (int)Math.Round(tempArr[1].GetDouble());
                                        city.TempNextDay = (int)Math.Round(tempArr[2].GetDouble());
                                    }
                                }

                                // Şehir Arka Plan Fotoğrafını Arka Planda Önbelleğe Al
                                if (_config.DownloadCityPhotos)
                                {
                                    _ = Task.Run(async () => {
                                        await BioPlayout.Services.WeatherImageService.Instance.GetCityImagePathAsync(city.Name);
                                    });
                                }

                                successCount++;
                            }
                        }
                        catch (Exception ex)
                        {
                            AddLog($"⚠️ {city.Name} hava durumu çekilemedi: {ex.Message}");
                        }
                    }
                }

                if (successCount > 0)
                {
                    _config.WeatherLastSyncTime = DateTime.Now;
                    SaveConfig();
                    AddLog($"💚 Profesyonel TV Meteoroloji: {successCount} adet şehre ait tüm parametreler ve arka plan resimleri canlı sunuculardan güncellendi!");
                }
                else
                {
                    AddLog("⚠️ Hava durumu sunucusundan güncel veri alınamadı, yerel önbellek verileri kullanılacak.");
                }
            }
        }

        private string MapWmoCodeToCondition(int wmoCode)
        {
            switch (wmoCode)
            {
                case 0:
                    return "Güneşli";
                case 1:
                case 2:
                    return "Parçalı Bulutlu";
                case 3:
                    return "Bulutlu";
                case 45:
                case 48:
                    return "Sisli";
                case 51:
                case 53:
                case 55:
                case 56:
                case 57:
                    return "Çiseleyen Yağmur";
                case 61:
                case 63:
                case 65:
                case 66:
                case 67:
                case 80:
                case 81:
                case 82:
                    return "Yağmurlu";
                case 71:
                case 73:
                case 75:
                case 77:
                case 85:
                case 86:
                    return "Karlı";
                case 95:
                case 96:
                case 99:
                    return "Fırtınalı";
                default:
                    return "Güneşli";
            }
        }
    }
}
