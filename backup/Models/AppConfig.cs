namespace BioPlayout.Models
{
    public class RtmpInputConfig
    {
        public bool Enabled { get; set; } = false;
        public string Name { get; set; } = "RTMP Giriş";
        public int Port { get; set; } = 1935;
        public string StreamKey { get; set; } = "live";
        public string RecordPath { get; set; } = "";
        public bool AutoRecord { get; set; } = true;
    }

    public enum PsaLogoMode
    {
        NormalAndPsa = 0,
        AdAndPsa = 1,
        OnlyPsa = 2
    }

    public class LogoSettings
    {
        public int X { get; set; } = 1600;
        public int Y { get; set; } = 50;
        public int Width { get; set; } = 250;
        public int Height { get; set; } = 120;
        public float Opacity { get; set; } = 1.0f;
        public int CropLeft { get; set; } = 0;
        public int CropRight { get; set; } = 0;
        public int CropTop { get; set; } = 0;
        public int CropBottom { get; set; } = 0;
    }

    public class WeatherCityInfo
    {
        public string Name { get; set; } = "";
        public int Temperature { get; set; } = 20;
        public string Condition { get; set; } = "Güneşli"; // Güneşli, Bulutlu, Yağmurlu, Karlı, Fırtınalı
        public bool IsLocal { get; set; } = false;

        // Profesyonel TV meteoroloji ekranı için gelişmiş parametreler
        public int FeelsLike { get; set; } = 21;
        public int Humidity { get; set; } = 60; // %
        public int Pressure { get; set; } = 1013; // hPa
        public int WindSpeed { get; set; } = 12; // km/h
        public string Sunrise { get; set; } = "05:45";
        public string Sunset { get; set; } = "20:35";

        // 3 Günlük Tahmin
        public string ConditionTomorrow { get; set; } = "Güneşli";
        public int TempTomorrow { get; set; } = 22;
        public string ConditionNextDay { get; set; } = "Parçalı Bulutlu";
        public int TempNextDay { get; set; } = 21;
    }

    public class AppConfig
    {
        // Çıkış Ayarları
        public bool NdiEnabled { get; set; } = true;
        public string NdiName { get; set; } = "BIO_PLAYOUT_1";
        public int NdiAudioDelayMs { get; set; } = 80; // Ses geciktirme (milisaniye, lip sync için)
        public string OutputResolution { get; set; } = "1920x1080";

        // SDI
        public bool SdiEnabled { get; set; } = false;
        public string SdiCard { get; set; } = "";

        // RTMP Çıkış
        public bool RtmpEnabled { get; set; } = false;
        public string RtmpUrl { get; set; } = "";
        public string RtmpKey { get; set; } = "";

        // Mini RTMP Alıcı (Giriş)
        public List<RtmpInputConfig> RtmpInputs { get; set; } = new List<RtmpInputConfig>();

        // SRT / UDP / HLS
        public bool SrtEnabled { get; set; } = false;
        public string SrtUrl { get; set; } = "";
        public bool UdpEnabled { get; set; } = false;
        public string UdpUrl { get; set; } = "";
        public bool HlsEnabled { get; set; } = false;
        public string HlsPath { get; set; } = "";

        // EPG
        public bool EpgEnabled { get; set; } = false;
        public string EpgPath { get; set; } = "";

        // AI & Diğer
        public string VideoResolution { get; set; } = "1920x1080";
        public bool AiEnabled { get; set; } = true;
        public string AiModel { get; set; } = "Gemini-1.5-Pro";
        public string DaypartMorningGenres { get; set; } = "Haber, Çizgi Film, Çocuk";
        public string DaypartAfternoonGenres { get; set; } = "Belgesel, Yemek, Yaşam, Kadın";
        public string DaypartPrimeGenres { get; set; } = "Sinema, Komedi, Yabancı Sinema, Drama, Dizi";
        public string DaypartNightGenres { get; set; } = "Müzik, Gece Sineması, Talk Show, Eğlence";
        public bool AutoPlaylist { get; set; } = false;
        public bool AudioNormalization { get; set; } = true;
        public bool BroadcastOriginalAudio { get; set; } = true;
        public bool PrefetchEnabled { get; set; } = true;

        // RTÜK & Logo Ayarları
        public string LogoPath { get; set; } = "";
        public string AdLogoPath { get; set; } = "";
        public string PsaLogoPath { get; set; } = "";
        public string LiveLogoPath { get; set; } = "";
        public PsaLogoMode PsaMode { get; set; } = PsaLogoMode.NormalAndPsa;

        public LogoSettings MainLogoSettings { get; set; } = new LogoSettings { X = 1600, Y = 50, Width = 250, Height = 120 };
        public LogoSettings AdLogoSettings { get; set; } = new LogoSettings { X = 1600, Y = 50, Width = 250, Height = 120 };
        public LogoSettings PsaLogoSettings { get; set; } = new LogoSettings { X = 1600, Y = 180, Width = 250, Height = 120 };
        public LogoSettings LiveLogoSettings { get; set; } = new LogoSettings { X = 1600, Y = 50, Width = 250, Height = 120 };
        
        // Az Sonra (Next Up)
        public bool AzSonraEnabled { get; set; } = true;
        public List<string> AzSonraCategories { get; set; } = new List<string> { "Film", "Dizi", "Belgesel", "Çizgi Film" };
        
        // Bildirimler
        public List<string> NotificationCategories { get; set; } = new List<string> { "Canlı", "Film" };

        // RTÜK Kuralları
        public int RtukAdLimitMinutes { get; set; } = 12;
        public bool RtukPsaMandatory { get; set; } = true;
        public bool RtukAutoPlaySpots { get; set; } = false; // RTÜK Kurallarına Uy (Otomatik Kamu Spotu Yayını)
        public DateTime RtukLastSyncTime { get; set; } = DateTime.MinValue;
        public string FfmpegPath { get; set; } = @"C:\Users\Administrator\Downloads\Shutter Encoder 20.0 Windows 64bits\Library\ffmpeg.exe";

        // Hava Durumu (Weather Broadcast Platform)
        public bool WeatherEnabled { get; set; } = false;
        public int WeatherRotationSpeedSeconds { get; set; } = 6;
        public bool WeatherLocalOnly { get; set; } = false; // false = hem yerel hem ulusal dönsün, true = sadece yerel dönsün
        public DateTime WeatherLastSyncTime { get; set; } = DateTime.MinValue;
        public string WeatherMapPath { get; set; } = "tr.svg";
        public bool ShowWeatherMapGuide { get; set; } = true;

        // Rebuilt TV meteorology platform features
        public string WeatherMode { get; set; } = "Turkey"; // Turkey (Türkiye Geneli), Regional (Bölgesel), Province (İl Bazlı), District (İlçe Bazlı)
        public string WeatherSelectedProvince { get; set; } = "İstanbul";
        public string WeatherSelectedDistrict { get; set; } = "Süleymanpaşa";
        public bool WeatherDetailsEnabled { get; set; } = true;
        public bool WeatherForecast3DayEnabled { get; set; } = true;
        public bool DownloadCityPhotos { get; set; } = true;

        public System.Collections.Generic.List<WeatherCityInfo> WeatherCities { get; set; } = new System.Collections.Generic.List<WeatherCityInfo>
        {
            // Yerel (Tekirdağ ilçeleri)
            new WeatherCityInfo { Name = "Süleymanpaşa", Temperature = 22, Condition = "Güneşli", IsLocal = true },
            new WeatherCityInfo { Name = "Çorlu", Temperature = 21, Condition = "Bulutlu", IsLocal = true },
            new WeatherCityInfo { Name = "Çerkezköy", Temperature = 20, Condition = "Bulutlu", IsLocal = true },
            new WeatherCityInfo { Name = "Malkara", Temperature = 19, Condition = "Yağmurlu", IsLocal = true },
            new WeatherCityInfo { Name = "Şarköy", Temperature = 23, Condition = "Güneşli", IsLocal = true },
            new WeatherCityInfo { Name = "Hayrabolu", Temperature = 21, Condition = "Parçalı Bulutlu", IsLocal = true },
            // Ulusal (Büyükşehirler)
            new WeatherCityInfo { Name = "İstanbul", Temperature = 24, Condition = "Güneşli", IsLocal = false },
            new WeatherCityInfo { Name = "Ankara", Temperature = 21, Condition = "Parçalı Bulutlu", IsLocal = false },
            new WeatherCityInfo { Name = "İzmir", Temperature = 28, Condition = "Güneşli", IsLocal = false },
            new WeatherCityInfo { Name = "Antalya", Temperature = 29, Condition = "Güneşli", IsLocal = false },
            new WeatherCityInfo { Name = "Trabzon", Temperature = 18, Condition = "Yağmurlu", IsLocal = false },
            new WeatherCityInfo { Name = "Erzurum", Temperature = 14, Condition = "Parçalı Bulutlu", IsLocal = false }
        };
    }
}
