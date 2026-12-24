using System;
using System.Runtime.InteropServices;
using SkiaSharp;
using BioPlayout.Models;

namespace BioPlayout.Services
{
    public class RenderEngine : IDisposable
    {
        public int Width { get; private set; }
        public int Height { get; private set; }
        public AppConfig? Config { get; set; }

        // Şehir manzara resimleri önbelleği
        private System.Collections.Generic.Dictionary<string, SKBitmap?> _cachedCitySceneryBitmaps = new System.Collections.Generic.Dictionary<string, SKBitmap?>(StringComparer.OrdinalIgnoreCase);
        private System.Collections.Generic.Dictionary<string, bool> _citySceneryLoadingFlags = new System.Collections.Generic.Dictionary<string, bool>(StringComparer.OrdinalIgnoreCase);

        private SKBitmap _finalBitmap;
        private SKCanvas _canvas;
        private SKSurface _surface;

        // Harita resmi önbelleği
        private string _cachedWeatherMapPath = "";
        private SKBitmap? _cachedWeatherMapBitmap = null;
        private System.Collections.Generic.List<SKPath>? _cachedWeatherMapSvgPaths = null;
        private SKRect? _svgTotalBounds = null;

        // Katmanlar
        public SKBitmap? VideoFrame { get; set; }
        public SKBitmap? LogoFrame { get; set; }
        public SKBitmap? AdLogoFrame { get; set; }
        public SKBitmap? PsaLogoFrame { get; set; }
        public SKBitmap? LiveLogoFrame { get; set; }
        public bool IsPanicBlackActive { get; set; } = false;
        
        // Final tampon bellek (NDI ve UI için)
        public IntPtr FinalBuffer { get; private set; }

        public RenderEngine(int width = 1920, int height = 1080)
        {
            Width = width;
            Height = height;

            SKImageInfo info = new SKImageInfo(Width, Height, SKColorType.Bgra8888, SKAlphaType.Premul);
            _finalBitmap = new SKBitmap(info);
            FinalBuffer = _finalBitmap.GetPixels();
            
            _surface = SKSurface.Create(info, FinalBuffer, Width * 4);
            _canvas = _surface.Canvas;
        }
        public void Render(
            LogoSettings mainS, LogoSettings adS, LogoSettings psaS, LogoSettings liveS, 
            bool isAd, bool isPsa, bool isLive, bool isAzSonra, string azSonraText,
            bool showRtuk, string rtukRating, bool rtukViolence, bool rtukSexuality, bool rtukNegative,
            bool showProgramTitle, string programTitleText,
            bool showWeather, WeatherCityInfo? weatherCity,
            bool isWeatherBulletin = false, System.Collections.Generic.List<WeatherCityInfo>? allWeatherCities = null, double elapsedSeconds = 0,
            string weatherMapPath = "", bool showWeatherMapGuide = true
        )
        {
            lock (this)
            {
                _canvas.Clear(SKColors.Black); // Standart yayın için siyah temizlik

                if (IsPanicBlackActive)
                {
                    _canvas.Flush();
                    return;
                }

                if (isWeatherBulletin && allWeatherCities != null && allWeatherCities.Count > 0)
                {
                    DrawWeatherBulletin(_canvas, allWeatherCities, elapsedSeconds, weatherMapPath, showWeatherMapGuide);
                }
                else
                {
                    // 1. Video Katmanı (En altta)
                    if (VideoFrame != null)
                    {
                        _canvas.DrawBitmap(VideoFrame, new SKRect(0, 0, Width, Height));
                    }

                    // 2. Logolar
                    if (isAd)
                    {
                        DrawLogo(AdLogoFrame, adS);
                    }
                    else if (isPsa)
                    {
                        DrawLogo(LogoFrame, mainS);
                        DrawLogo(PsaLogoFrame, psaS);
                    }
                    else
                    {
                        DrawLogo(LogoFrame, mainS);
                        if (isLive) DrawLogo(LiveLogoFrame, liveS);
                    }
                    
                    // 3. RTÜK Akıllı İşaretler (Gösterim şartı sağlandığında ve Reklam değilse)
                    if (showRtuk && !isAd)
                    {
                        float rx = 80;
                        float ry = 80;
                        float rsize = 80;
                        float spacing = 95;

                        // Önce yaş sınıfı badgesi çiz
                        if (!string.IsNullOrEmpty(rtukRating) && rtukRating != "Boş" && rtukRating != "None" && rtukRating != "Yok")
                        {
                            DrawRtukRatingBadge(_canvas, rtukRating, rx, ry, rsize);
                            rx += spacing;
                        }

                        // İçerik uyarıları badgesi çiz
                        if (rtukViolence)
                        {
                            DrawRtukContentWarningBadge(_canvas, "Violence", rx, ry, rsize);
                            rx += spacing;
                        }
                        if (rtukSexuality)
                        {
                            DrawRtukContentWarningBadge(_canvas, "Sexuality", rx, ry, rsize);
                            rx += spacing;
                        }
                        if (rtukNegative)
                        {
                            DrawRtukContentWarningBadge(_canvas, "Negative", rx, ry, rsize);
                            rx += spacing;
                        }
                    }

                    // 4. RTÜK Zorunlu Program Adı Watermark (Reklam değilse)
                    if (showProgramTitle && !isAd && !string.IsNullOrEmpty(programTitleText))
                    {
                        DrawProgramTitleWatermark(_canvas, programTitleText);
                    }

                    // 5. Hava Durumu Grafik Bindirme (CG) (Reklam değilken gösterilsin)
                    if (showWeather && !isAd && weatherCity != null)
                    {
                        DrawWeatherWidget(_canvas, weatherCity);
                    }

                    // 6. Az Sonra Bandı (CG)
                    if (isAzSonra)
                    {
                        DrawAzSonra(azSonraText);
                    }
                }

                _canvas.Flush();
            }
        }

        private void DrawWeatherWidget(SKCanvas canvas, WeatherCityInfo city)
        {
            if (city == null) return;

            // X ve Y pozisyonları: Sol-Alt veya Sağ-Alt. Sağ-Alt (X=1550, Y=700, G=290, Y=120) çok şık ve dengeli!
            float w = 290;
            float h = 120;
            float x = Width - w - 80; // 1920 - 290 - 80 = 1550
            float y = Height - h - 180; // Az Sonra bandının hemen üstünde (Y = 550) veya yan tarafta

            using (var paint = new SKPaint { IsAntialias = true })
            {
                // Arka plan: Cam efekti (Siyah yarı şeffaf + parıltılı gölgeli kenarlar)
                paint.Color = SKColors.Black.WithAlpha(190);
                var rect = new SKRect(x, y, x + w, y + h);
                canvas.DrawRoundRect(rect, 15, 15, paint);

                // Kenar çizgi rengi: Yerel için Turkuaz, Ulusal için Turuncu/Sarı
                paint.Style = SKPaintStyle.Stroke;
                paint.StrokeWidth = 2.5f;
                paint.Color = city.IsLocal ? new SKColor(0, 229, 255) : new SKColor(255, 167, 38);
                canvas.DrawRoundRect(rect, 15, 15, paint);

                paint.Style = SKPaintStyle.Fill;

                // Üst Etiket: "YEREL HAVA DURUMU" veya "HAVA DURUMU"
                using (var tFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 13))
                using (var tPaint = new SKPaint { IsAntialias = true, Color = city.IsLocal ? new SKColor(0, 229, 255) : new SKColor(255, 167, 38) })
                {
                    string label = city.IsLocal ? "YEREL HAVA DURUMU" : "HAVA DURUMU";
                    canvas.DrawText(label, x + 20, y + 27, tFont, tPaint);
                }

                // Şehir Adı
                using (var cFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 22))
                using (var cPaint = new SKPaint { IsAntialias = true, Color = SKColors.White })
                {
                    string cityName = city.Name.ToUpperInvariant();
                    float cw = MeasureTextWidth(cFont, cityName);
                    if (cw > 150)
                    {
                        using (var smallCFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 18))
                        {
                            canvas.DrawText(cityName, x + 20, y + 65, smallCFont, cPaint);
                        }
                    }
                    else
                    {
                        canvas.DrawText(cityName, x + 20, y + 65, cFont, cPaint);
                    }
                }

                // Hava Durumu Metni (Açıklama)
                using (var condFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Normal), 13))
                using (var condPaint = new SKPaint { IsAntialias = true, Color = new SKColor(200, 200, 200) })
                {
                    canvas.DrawText(city.Condition, x + 20, y + 95, condFont, condPaint);
                }

                // Vektörel Hava Durumu İkonu
                float iconSize = 46;
                float iconX = x + w - iconSize - 110;
                float iconY = y + h / 2f - iconSize / 2f + 5;
                DrawVectorWeatherIcon(canvas, city.Condition, iconX, iconY, iconSize);

                // Sıcaklık Metni
                using (var tempFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 34))
                using (var tempPaint = new SKPaint { IsAntialias = true, Color = SKColors.White })
                {
                    string tempStr = $"{city.Temperature}°";
                    float tw = MeasureTextWidth(tempFont, tempStr);
                    canvas.DrawText(tempStr, x + w - tw - 20, y + h / 2f + 16, tempFont, tempPaint);
                }
            }
        }

        private void DrawVectorWeatherIcon(SKCanvas canvas, string condition, float x, float y, float size)
        {
            float cx = x + size / 2f;
            float cy = y + size / 2f;

            using (var paint = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Fill })
            {
                string cond = condition.ToLowerInvariant();
                if (cond.Contains("güneş") || cond == "sunny" || cond == "clear")
                {
                    // Altın Parlayan Güneş
                    paint.Color = new SKColor(255, 215, 0); // Gold
                    canvas.DrawCircle(cx, cy, size * 0.35f, paint);

                    paint.Style = SKPaintStyle.Stroke;
                    paint.StrokeWidth = 3;
                    float r1 = size * 0.38f;
                    float r2 = size * 0.48f;
                    for (int i = 0; i < 8; i++)
                    {
                        double angle = i * Math.PI / 4;
                        float x1 = cx + (float)(Math.Cos(angle) * r1);
                        float y1 = cy + (float)(Math.Sin(angle) * r1);
                        float x2 = cx + (float)(Math.Cos(angle) * r2);
                        float y2 = cy + (float)(Math.Sin(angle) * r2);
                        canvas.DrawLine(x1, y1, x2, y2, paint);
                    }
                }
                else if (cond.Contains("yağmur") || cond == "rainy")
                {
                    // Bulut + Yağmur taneleri
                    paint.Color = new SKColor(144, 164, 174); // Bulut grisi
                    canvas.DrawCircle(cx - size * 0.15f, cy - size * 0.05f, size * 0.22f, paint);
                    canvas.DrawCircle(cx + size * 0.15f, cy - size * 0.05f, size * 0.22f, paint);
                    canvas.DrawRect(new SKRect(cx - size * 0.15f, cy - size * 0.15f, cx + size * 0.15f, cy + size * 0.17f), paint);
                    canvas.DrawCircle(cx, cy - size * 0.15f, size * 0.25f, paint);

                    // Yağmur çizgileri
                    paint.Style = SKPaintStyle.Stroke;
                    paint.StrokeWidth = 2f;
                    paint.Color = new SKColor(33, 150, 243); // Yağmur mavisi
                    float rx = cx - size * 0.2f;
                    float ry = cy + size * 0.2f;
                    for (int i = 0; i < 3; i++)
                    {
                        canvas.DrawLine(rx, ry, rx - size * 0.05f, ry + size * 0.18f, paint);
                        rx += size * 0.2f;
                    }
                }
                else if (cond.Contains("kar") || cond == "snowy")
                {
                    // Bulut + Kar taneleri
                    paint.Color = new SKColor(176, 190, 197);
                    canvas.DrawCircle(cx - size * 0.15f, cy - size * 0.05f, size * 0.22f, paint);
                    canvas.DrawCircle(cx + size * 0.15f, cy - size * 0.05f, size * 0.22f, paint);
                    canvas.DrawRect(new SKRect(cx - size * 0.15f, cy - size * 0.15f, cx + size * 0.15f, cy + size * 0.17f), paint);
                    canvas.DrawCircle(cx, cy - size * 0.15f, size * 0.25f, paint);

                    // Kar taneleri
                    paint.Style = SKPaintStyle.Fill;
                    paint.Color = SKColors.White;
                    canvas.DrawCircle(cx - size * 0.15f, cy + size * 0.24f, 2.5f, paint);
                    canvas.DrawCircle(cx, cy + size * 0.28f, 3f, paint);
                    canvas.DrawCircle(cx + size * 0.15f, cy + size * 0.24f, 2.5f, paint);
                }
                else if (cond.Contains("fırtına") || cond == "stormy" || cond.Contains("şebek") || cond.Contains("gök"))
                {
                    // Koyu bulut + şimşek
                    paint.Color = new SKColor(69, 90, 100);
                    canvas.DrawCircle(cx - size * 0.15f, cy - size * 0.05f, size * 0.22f, paint);
                    canvas.DrawCircle(cx + size * 0.15f, cy - size * 0.05f, size * 0.22f, paint);
                    canvas.DrawRect(new SKRect(cx - size * 0.15f, cy - size * 0.15f, cx + size * 0.15f, cy + size * 0.17f), paint);
                    canvas.DrawCircle(cx, cy - size * 0.15f, size * 0.25f, paint);

                    // Şimşek çakması
                    paint.Color = new SKColor(255, 235, 59); // Sarı
                    using (var lightningPath = new SKPath())
                    {
                        lightningPath.MoveTo(cx + size * 0.05f, cy + size * 0.12f);
                        lightningPath.LineTo(cx - size * 0.12f, cy + size * 0.33f);
                        lightningPath.LineTo(cx, cy + size * 0.33f);
                        lightningPath.LineTo(cx - size * 0.05f, cy + size * 0.52f);
                        lightningPath.LineTo(cx + size * 0.12f, cy + size * 0.28f);
                        lightningPath.LineTo(cx, cy + size * 0.28f);
                        lightningPath.Close();
                        canvas.DrawPath(lightningPath, paint);
                    }
                }
                else // Bulutlu / Parçalı Bulutlu / Kapalı
                {
                    // Üst üste binen bulut katmanları (Yumuşak gölgeli)
                    paint.Color = new SKColor(120, 144, 156); // Arka gri bulut
                    canvas.DrawCircle(cx - size * 0.1f, cy - size * 0.1f, size * 0.22f, paint);

                    paint.Color = new SKColor(245, 245, 245); // Ön beyaz bulut
                    canvas.DrawCircle(cx - size * 0.12f, cy + size * 0.08f, size * 0.18f, paint);
                    canvas.DrawCircle(cx + size * 0.15f, cy + size * 0.08f, size * 0.18f, paint);
                    canvas.DrawRect(new SKRect(cx - size * 0.12f, cy - size * 0.02f, cx + size * 0.15f, cy + size * 0.22f), paint);
                    canvas.DrawCircle(cx, cy + size * 0.02f, size * 0.22f, paint);
                }
            }
        }

        private void DrawRtukRatingBadge(SKCanvas canvas, string rating, float x, float y, float size)
        {
            float radius = size / 2f;
            float cx = x + radius;
            float cy = y + radius;

            using (var paint = new SKPaint { IsAntialias = true })
            {
                if (rating.Contains("Genel") || rating == "G")
                {
                    // Şık bir yeşil halka şeklinde Genel İzleyici
                    paint.Color = new SKColor(46, 125, 50); // Forest Green
                    canvas.DrawCircle(cx, cy, radius, paint);

                    paint.Color = SKColors.White;
                    using (var font = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), size * 0.28f))
                    {
                        string t = "GENEL";
                        float tw = MeasureTextWidth(font, t);
                        canvas.DrawText(t, cx - tw / 2f, cy + (size * 0.1f), font, paint);
                    }
                }
                else if (rating.Contains("7"))
                {
                    // Kırmızı daire, beyaz kalın "+7" (veya "7+")
                    paint.Color = new SKColor(198, 40, 40); // Crimson Red
                    canvas.DrawCircle(cx, cy, radius, paint);

                    paint.Color = SKColors.White;
                    using (var font = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), size * 0.45f))
                    {
                        string t = "7+";
                        float tw = MeasureTextWidth(font, t);
                        canvas.DrawText(t, cx - tw / 2f, cy + (size * 0.16f), font, paint);
                    }
                }
                else if (rating.Contains("13"))
                {
                    paint.Color = new SKColor(198, 40, 40);
                    canvas.DrawCircle(cx, cy, radius, paint);

                    paint.Color = SKColors.White;
                    using (var font = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), size * 0.45f))
                    {
                        string t = "13+";
                        float tw = MeasureTextWidth(font, t);
                        canvas.DrawText(t, cx - tw / 2f, cy + (size * 0.16f), font, paint);
                    }
                }
                else if (rating.Contains("18"))
                {
                    // Dışı siyah, içi kırmızı 18+ korumalı daire
                    paint.Color = SKColors.Black;
                    canvas.DrawCircle(cx, cy, radius, paint);

                    paint.Color = new SKColor(198, 40, 40);
                    canvas.DrawCircle(cx, cy, radius * 0.85f, paint);

                    paint.Color = SKColors.White;
                    using (var font = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), size * 0.42f))
                    {
                        string t = "18+";
                        float tw = MeasureTextWidth(font, t);
                        canvas.DrawText(t, cx - tw / 2f, cy + (size * 0.15f), font, paint);
                    }
                }
            }
        }

        private void DrawRtukContentWarningBadge(SKCanvas canvas, string type, float x, float y, float size)
        {
            using (var paint = new SKPaint { IsAntialias = true })
            {
                // Siyah üçgen zemin
                paint.Color = SKColors.Black;
                using (var path = new SKPath())
                {
                    path.MoveTo(x + size / 2f, y);
                    path.LineTo(x + size, y + size);
                    path.LineTo(x, y + size);
                    path.Close();
                    canvas.DrawPath(path, paint);
                }

                float cx = x + size / 2f;
                float cy = y + size * 0.65f;

                if (type == "Violence")
                {
                    // Şiddet/Korku: Üçgen içinde beyaz "!" ünlem işareti
                    paint.Color = SKColors.White;
                    using (var font = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), size * 0.5f))
                    {
                        string t = "!";
                        float tw = MeasureTextWidth(font, t);
                        canvas.DrawText(t, cx - tw / 2f, cy, font, paint);
                    }
                }
                else if (type == "Sexuality")
                {
                    // Cinsellik: Üçgen içine kırmızımsı bir kalp çiz
                    paint.Style = SKPaintStyle.Fill;
                    paint.Color = new SKColor(229, 57, 53);
                    using (var heartPath = new SKPath())
                    {
                        float hx = cx;
                        float hy = y + size * 0.48f;
                        float hs = size * 0.35f;
                        heartPath.MoveTo(hx, hy + hs * 0.3f);
                        heartPath.CubicTo(hx - hs * 0.5f, hy - hs * 0.3f, hx - hs * 0.9f, hy + hs * 0.3f, hx, hy + hs * 0.9f);
                        heartPath.CubicTo(hx + hs * 0.9f, hy + hs * 0.3f, hx + hs * 0.5f, hy - hs * 0.3f, hx, hy + hs * 0.3f);
                        heartPath.Close();
                        canvas.DrawPath(heartPath, paint);
                    }
                }
                else if (type == "Negative")
                {
                    // Olumsuz Örnek: Beyaz bir çarpraz çizgi işareti dairesel
                    paint.Style = SKPaintStyle.Stroke;
                    paint.Color = SKColors.White;
                    paint.StrokeWidth = size * 0.08f;
                    float cr = size * 0.18f;
                    float ncy = cy - size * 0.1f;
                    canvas.DrawCircle(cx, ncy, cr, paint);
                    canvas.DrawLine(cx - cr, ncy + cr * 0.7f, cx + cr, ncy - cr * 0.7f, paint);
                }
            }
        }

        private void DrawProgramTitleWatermark(SKCanvas canvas, string text)
        {
            // Sol alt tarafta yarı şeffaf bant içinde film/program adı
            float x = 80;
            float y = Height - 120;

            using (var paint = new SKPaint 
            { 
                Color = SKColors.Black.WithAlpha(160),
                IsAntialias = true 
            })
            {
                using (var font = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 24))
                {
                    string label = "YAYIN: ";
                    string fullText = label + text.ToUpperInvariant();
                    float textWidth = MeasureTextWidth(font, fullText);
                    float paddingX = 25;

                    // Köşeleri yuvarlatılmış şeffaf siyah kapsül
                    canvas.DrawRoundRect(
                        new SKRect(x, y - 35, x + textWidth + paddingX * 2, y + 15), 
                        12, 12, paint
                    );

                    paint.Style = SKPaintStyle.Fill;
                    
                    // "YAYIN: " turuncu/sarı renkte
                    paint.Color = SKColors.Yellow;
                    canvas.DrawText(label, x + paddingX, y, font, paint);

                    // Değer beyaz renkte
                    paint.Color = SKColors.White;
                    float labelWidth = MeasureTextWidth(font, label);
                    canvas.DrawText(text.ToUpperInvariant(), x + paddingX + labelWidth, y, font, paint);
                }
            }
        }

        private float MeasureTextWidth(SKFont font, string text)
        {
            if (string.IsNullOrEmpty(text)) return 0f;
            using (var paint = new SKPaint { TextSize = font.Size, Typeface = font.Typeface })
            {
                return paint.MeasureText(text);
            }
        }

        private void DrawLogo(SKBitmap? logo, LogoSettings s)
        {
            if (logo == null) return;
            
            using (var paint = new SKPaint 
            { 
                IsAntialias = true,
                FilterQuality = SKFilterQuality.High,
                BlendMode = SKBlendMode.SrcOver,
                Color = new SKColor(255, 255, 255, (byte)(s.Opacity * 255))
            })
            {
                _canvas.DrawBitmap(logo, new SKRect(s.X, s.Y, s.X + s.Width, s.Y + s.Height), paint);
            }
        }

        private void DrawAzSonra(string text)
        {
            float y = 850;
            float h = 100;
            
            using (var paint = new SKPaint { Color = SKColors.Black.WithAlpha(200) })
            {
                _canvas.DrawRect(0, y, Width, h, paint);
            }
            
            using (var accent = new SKPaint { Color = SKColors.Yellow })
            {
                _canvas.DrawRect(0, y, 10, h, accent);
                
                using (var font = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 40))
                {
                    _canvas.DrawText("AZ SONRA:", 50, y + 65, font, accent);
                    
                    using (var white = new SKPaint { Color = SKColors.White })
                    {
                        _canvas.DrawText(text, 300, y + 65, font, white);
                    }
                }
            }
        }

        private void DrawWeatherBulletin(SKCanvas canvas, System.Collections.Generic.List<WeatherCityInfo> cities, double elapsedSec, string weatherMapPath = "", bool showWeatherMapGuide = true)
        {
            // Harita resmi önbelleğe yükle
            if (!string.IsNullOrEmpty(weatherMapPath) && weatherMapPath != _cachedWeatherMapPath)
            {
                try
                {
                    _cachedWeatherMapBitmap?.Dispose();
                    _cachedWeatherMapBitmap = null;
                    
                    if (_cachedWeatherMapSvgPaths != null)
                    {
                        foreach (var p in _cachedWeatherMapSvgPaths) p.Dispose();
                        _cachedWeatherMapSvgPaths = null;
                    }
                    _svgTotalBounds = null;

                    string resolvedPath = weatherMapPath;
                    if (!System.IO.File.Exists(resolvedPath))
                    {
                        resolvedPath = System.IO.Path.Combine(AppDomain.CurrentDomain.BaseDirectory, weatherMapPath);
                    }

                    if (System.IO.File.Exists(resolvedPath))
                    {
                        if (resolvedPath.EndsWith(".svg", StringComparison.OrdinalIgnoreCase))
                        {
                            _cachedWeatherMapSvgPaths = LoadSvgPaths(resolvedPath);
                        }
                        else
                        {
                            _cachedWeatherMapBitmap = SKBitmap.Decode(resolvedPath);
                        }
                        _cachedWeatherMapPath = weatherMapPath;
                    }
                }
                catch (Exception ex)
                {
                    System.Diagnostics.Debug.WriteLine("Özel harita yükleme hatası: " + ex.Message);
                }
            }

            // Döngüsel Zaman Yönetimi (Giriş + 7 Bölge + 7 Günlük Ekran)
            // Giriş jenerik: 0.0 - 8.0 saniye
            // Bölgesel haritalar: 8.0 - 120.0 saniye
            // 7 Günlük Tekirdağ/Bölgesel Rapor: 120.0 - 140.0 saniye!
            // Toplam döngü süresi = 140 saniyedir.
            double cycleSec = elapsedSec;
            if (cycleSec > 140.0)
            {
                cycleSec = 8.0 + ((cycleSec - 8.0) % 132.0); // 132 = (140 - 8)
            }

            bool isLocalMode = cities.All(c => c.IsLocal);

            // Jenerik Giriş Ekranı (İlk 8 Saniye)
            if (elapsedSec < 8.0)
            {
                float introAlpha = elapsedSec < 7.0 ? 1.0f : Math.Max(0.0f, (float)((8.0 - elapsedSec) / 1.0));
                
                using (var savePaint = new SKPaint { Color = SKColors.White.WithAlpha((byte)(255 * introAlpha)) })
                {
                    canvas.SaveLayer(savePaint);

                    // Dev dairesel radar glow efekti
                    using (var bGlow = new SKPaint { IsAntialias = true, Color = isLocalMode ? new SKColor(0, 229, 255, 15) : new SKColor(255, 167, 38, 15) })
                    {
                        float pulse = (float)(Math.Sin(elapsedSec * 2.5) * 20.0);
                        canvas.DrawCircle(Width / 2f, Height / 2f, 280f + pulse, bGlow);
                    }

                    // Radar tarama çizgileri
                    using (var scanPaint = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Stroke, StrokeWidth = 1, Color = isLocalMode ? new SKColor(0, 229, 255, 30) : new SKColor(255, 167, 38, 30) })
                    {
                        float scanY = (float)((elapsedSec * 150) % Height);
                        canvas.DrawLine(0, scanY, Width, scanY, scanPaint);
                        canvas.DrawCircle(Width / 2f, Height / 2f, (float)((elapsedSec * 120) % 400), scanPaint);
                    }

                    // Orta Jenerik Paneli
                    float panelY = Height / 2f - 140;
                    using (var pnlPaint = new SKPaint { IsAntialias = true, Color = SKColors.Black.WithAlpha(160) })
                    {
                        var rect = new SKRect(Width / 2f - 450, panelY, Width / 2f + 450, panelY + 280);
                        canvas.DrawRoundRect(rect, 20, 20, pnlPaint);

                        using (var border = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Stroke, StrokeWidth = 3, Color = isLocalMode ? new SKColor(0, 229, 255, 180) : new SKColor(255, 167, 38, 180) })
                        {
                            canvas.DrawRoundRect(rect, 20, 20, border);
                        }
                    }

                    // Başlıklar
                    using (var subFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 22))
                    using (var subPaint = new SKPaint { IsAntialias = true, Color = isLocalMode ? new SKColor(0, 229, 255) : new SKColor(255, 167, 38) })
                    {
                        string subTitle = isLocalMode ? "BÖLGESEL METEOROLOJİ SERVİSİ" : "TÜRKİYE TAHMİN RAPORU";
                        float sw = MeasureTextWidth(subFont, subTitle);
                        canvas.DrawText(subTitle, Width / 2f - sw / 2f, panelY + 70, subFont, subPaint);
                    }

                    using (var mainFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 60))
                    using (var shadowPaint = new SKPaint { IsAntialias = true, Color = SKColors.Black })
                    using (var mainPaint = new SKPaint { IsAntialias = true, Color = SKColors.White })
                    {
                        string mainTitle = "HAVA DURUMU";
                        float mw = MeasureTextWidth(mainFont, mainTitle);
                        // Drop shadow
                        canvas.DrawText(mainTitle, Width / 2f - mw / 2f + 4, panelY + 160 + 4, mainFont, shadowPaint);
                        canvas.DrawText(mainTitle, Width / 2f - mw / 2f, panelY + 160, mainFont, mainPaint);
                    }

                    using (var descFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Italic), 16))
                    using (var descPaint = new SKPaint { IsAntialias = true, Color = new SKColor(180, 190, 200) })
                    {
                        string descText = isLocalMode ? "Marmara & Tekirdağ Bölgesel Yayın Entegrasyonu" : "Ulusal Canlı Animasyonlu Hava Durumu Bülteni";
                        float dw = MeasureTextWidth(descFont, descText);
                        canvas.DrawText(descText, Width / 2f - dw / 2f, panelY + 225, descFont, descPaint);
                    }

                    // Köşelere dekoratif artılar (+)
                    using (var crossPaint = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Stroke, StrokeWidth = 2, Color = isLocalMode ? new SKColor(0, 229, 255) : new SKColor(255, 167, 38) })
                    {
                        void DrawCross(float cx, float cy)
                        {
                            canvas.DrawLine(cx - 10, cy, cx + 10, cy, crossPaint);
                            canvas.DrawLine(cx, cy - 10, cx, cy + 10, crossPaint);
                        }
                        DrawCross(Width / 2f - 420, panelY + 30);
                        DrawCross(Width / 2f + 420, panelY + 30);
                        DrawCross(Width / 2f - 420, panelY + 250);
                        DrawCross(Width / 2f + 420, panelY + 250);
                    }

                    canvas.Restore();
                }
                return;
            }

            // 7 Günlük Bölgesel/Tekirdağ Raporu Ekranı
            if (cycleSec >= 120.0 && cycleSec < 140.0 && (Config == null || Config.WeatherMode == "Turkey" || Config.WeatherMode == "Regional"))
            {
                Draw7DayForecastScreen(canvas, cities, cycleSec);
                return;
            }

            // Gelişmiş Mod Yönlendirici (Province & District)
            if (Config != null)
            {
                if (Config.WeatherMode == "Province")
                {
                    RenderProvinceMode(canvas, cities, elapsedSec);
                    return;
                }
                else if (Config.WeatherMode == "District")
                {
                    RenderDistrictMode(canvas, cities, elapsedSec);
                    return;
                }
            }

            // Background gradient
            using (var pnt = new SKPaint())
            {
                pnt.Shader = SKShader.CreateRadialGradient(
                    new SKPoint(Width / 2f, Height / 2f),
                    Width * 0.8f,
                    new SKColor[] { new SKColor(15, 23, 42), new SKColor(3, 4, 8) },
                    null,
                    SKShaderTileMode.Clamp
                );
                canvas.DrawRect(new SKRect(0, 0, Width, Height), pnt);
            }

            // Draw abstract overlay grid
            using (var gridPaint = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Stroke, Color = new SKColor(255, 255, 255, 12), StrokeWidth = 1 })
            {
                for (int gx = 100; gx < Width; gx += 160) canvas.DrawLine(gx, 0, gx, Height, gridPaint);
                for (int gy = 80; gy < Height; gy += 120) canvas.DrawLine(0, gy, Width, gy, gridPaint);
            }

            // Local Helper Functions
            string GetRegionalDefaultCondition(string regionName, string cityName)
            {
                if (regionName.Contains("TRAKYA") || regionName.Contains("MERKEZ") || regionName.Contains("BATI"))
                {
                    if (cityName.Contains("Süleyman") || cityName.Contains("Şarköy")) return "Güneşli";
                    if (cityName.Contains("Malkara") || cityName.Contains("Hayrabolu")) return "Parçalı Bulutlu";
                    return "Rüzgarlı";
                }
                if (regionName.Contains("MARMARA")) return "Parçalı Bulutlu";
                if (regionName.Contains("EGE")) return "Açık";
                if (regionName.Contains("AKDENİZ")) return "Güneşli";
                if (regionName.Contains("İÇ ANADOLU")) return "Parçalı Bulutlu";
                if (regionName.Contains("KARADENİZ")) return "Yağmurlu";
                if (regionName.Contains("DOĞU ANADOLU")) return "Bulutlu";
                if (regionName.Contains("GÜNEYDOĞU")) return "Güneşli";
                return "Açık";
            }

            int GetRegionalDefaultTemp(string regionName, string cityName)
            {
                int hash = Math.Abs(cityName.GetHashCode() % 4);
                if (regionName.Contains("TRAKYA") || regionName.Contains("MERKEZ") || regionName.Contains("BATI"))
                {
                    return 20 + hash;
                }
                if (regionName.Contains("MARMARA")) return 21 + hash;
                if (regionName.Contains("EGE")) return 26 + hash;
                if (regionName.Contains("AKDENİZ")) return 29 + hash;
                if (regionName.Contains("İÇ ANADOLU")) return 18 + hash;
                if (regionName.Contains("KARADENİZ")) return 15 + hash;
                if (regionName.Contains("DOĞU ANADOLU")) return 11 + hash;
                if (regionName.Contains("GÜNEYDOĞU")) return 31 + hash;
                return 22;
            }

            // Bölgeler Listesi
            var regions = new System.Collections.Generic.List<(string RegionName, double Start, double End, System.Collections.Generic.List<string> Cities)>();
            if (isLocalMode)
            {
                regions.Add(("TEKİRDAĞ MERKEZ VE DOĞU BÖLGESİ", 8.0, 45.0, new System.Collections.Generic.List<string> { "Süleymanpaşa", "Çorlu", "Çerkezköy", "Kapaklı", "Muratlı", "Ergene" }));
                regions.Add(("TEKİRDAĞ BATI VE GÜNEY BÖLGESİ", 45.0, 83.0, new System.Collections.Generic.List<string> { "Malkara", "Şarköy", "Hayrabolu", "Saray", "Marmaraereğlisi" }));
                regions.Add(("TRAKYA ÇEVRE MERKEZLERİ", 83.0, 120.0, new System.Collections.Generic.List<string> { "Lüleburgaz", "Keşan", "Uzunköprü", "Edirne" }));
            }
            else
            {
                regions.Add(("MARMARA BÖLGESİ", 8.0, 24.0, new System.Collections.Generic.List<string> { "İstanbul", "Edirne", "Bursa", "Kocaeli", "Balıkesir", "Sakarya", "Tekirdağ", "Çanakkale" }));
                regions.Add(("EGE BÖLGESİ", 24.0, 40.0, new System.Collections.Generic.List<string> { "İzmir", "Manisa", "Aydın", "Muğla", "Denizli", "Afyon", "Kütahya", "Uşak" }));
                regions.Add(("AKDENİZ BÖLGESİ", 40.0, 56.0, new System.Collections.Generic.List<string> { "Antalya", "Adana", "Mersin", "Hatay", "Isparta", "Kahramanmaraş", "Burdur", "Osmaniye" }));
                regions.Add(("İÇ ANADOLU BÖLGESİ", 56.0, 72.0, new System.Collections.Generic.List<string> { "Ankara", "Eskişehir", "Konya", "Kayseri", "Sivas", "Nevşehir", "Yozgat", "Aksaray" }));
                regions.Add(("KARADENİZ BÖLGESİ", 72.0, 88.0, new System.Collections.Generic.List<string> { "Samsun", "Trabzon", "Rize", "Bolu", "Sinop", "Ordu", "Giresun", "Zonguldak", "Amasya" }));
                regions.Add(("DOĞU ANADOLU BÖLGESİ", 88.0, 104.0, new System.Collections.Generic.List<string> { "Erzurum", "Van", "Malatya", "Kars", "Elazığ", "Erzincan", "Ağrı", "Iğdır" }));
                regions.Add(("GÜNEYDOĞU ANADOLU BÖLGESİ", 104.0, 120.0, new System.Collections.Generic.List<string> { "Diyarbakır", "Şanlıurfa", "Gaziantep", "Mardin", "Batman", "Adıyaman", "Siirt", "Şırnak" }));
            }

            // Aktif Bölgeyi Bul
            var activeRegion = regions.FirstOrDefault(r => cycleSec >= r.Start && cycleSec < r.End);
            if (activeRegion.RegionName == null)
            {
                activeRegion = regions.Last();
            }

            // Dinamik Yumuşak Bölgesel Zoom Koordinatlarını Hesapla
            var zoom = GetZoomTargetForTime(cycleSec, isLocalMode);

            // Harita Çizim Blokları
            if (_cachedWeatherMapSvgPaths != null && _cachedWeatherMapSvgPaths.Count > 0)
            {
                // Türkiye kara sınırlarının uç noktalarının koordinatları (Sinop 42.102 N, Gökçeada 25.668 E, Hatay 35.818 S, Iğdır 44.829 W)
                var pTopLeft = ProjectCoordZoomed(42.102, 25.668, isLocalMode, zoom.Lat, zoom.Lon, zoom.Scale);
                var pBottomRight = ProjectCoordZoomed(35.818, 44.829, isLocalMode, zoom.Lat, zoom.Lon, zoom.Scale);
                var mapRect = new SKRect(pTopLeft.X, pTopLeft.Y, pBottomRight.X, pBottomRight.Y);

                if (_svgTotalBounds == null)
                {
                    _svgTotalBounds = CalculateSvgBounds(_cachedWeatherMapSvgPaths);
                }

                if (_svgTotalBounds != null && _svgTotalBounds.Value.Width > 0 && _svgTotalBounds.Value.Height > 0)
                {
                    var totalBounds = _svgTotalBounds.Value;
                    float scaleX = mapRect.Width / totalBounds.Width;
                    float scaleY = mapRect.Height / totalBounds.Height;
                    float scale = Math.Min(scaleX, scaleY);

                    float dx = mapRect.Left + (mapRect.Width - totalBounds.Width * scale) / 2f - totalBounds.Left * scale;
                    float dy = mapRect.Top + (mapRect.Height - totalBounds.Height * scale) / 2f - totalBounds.Top * scale;

                    SKMatrix matrix = SKMatrix.CreateScale(scale, scale);
                    matrix = SKMatrix.Concat(SKMatrix.CreateTranslation(dx, dy), matrix);

                    // Türkiye Haritası İçin Broadcast Standartlarında Harika Şık Renkler
                    using (var fillPaint = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Fill, Color = new SKColor(22, 38, 64, 180) })
                    using (var strokePaint = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Stroke, StrokeWidth = 1.2f / scale, Color = new SKColor(0, 229, 255, 120) })
                    {
                        canvas.Save();
                        canvas.Concat(ref matrix);
                        foreach (var path in _cachedWeatherMapSvgPaths)
                        {
                            canvas.DrawPath(path, fillPaint);
                            canvas.DrawPath(path, strokePaint);
                        }
                        canvas.Restore();
                    }
                }
            }
            else if (_cachedWeatherMapBitmap != null)
            {
                var pTopLeft = ProjectCoordZoomed(42.3, 25.4, isLocalMode, zoom.Lat, zoom.Lon, zoom.Scale);
                var pBottomRight = ProjectCoordZoomed(35.7, 45.0, isLocalMode, zoom.Lat, zoom.Lon, zoom.Scale);

                var mapRect = new SKRect(pTopLeft.X, pTopLeft.Y, pBottomRight.X, pBottomRight.Y);
                using (var bgPaint = new SKPaint { IsAntialias = true, FilterQuality = SKFilterQuality.High })
                {
                    canvas.DrawBitmap(_cachedWeatherMapBitmap, mapRect, bgPaint);
                }
            }
            else
            {
                var vertices = isLocalMode ? GetLocalOutline() : GetTurkeyOutline();
                using (var mapPath = new SKPath())
                using (var mapPaint = new SKPaint { IsAntialias = true })
                {
                    var first = ProjectCoordZoomed(vertices[0].Lat, vertices[0].Lon, isLocalMode, zoom.Lat, zoom.Lon, zoom.Scale);
                    mapPath.MoveTo(first.X, first.Y);
                    for (int i = 1; i < vertices.Count; i++)
                    {
                        var pt = ProjectCoordZoomed(vertices[i].Lat, vertices[i].Lon, isLocalMode, zoom.Lat, zoom.Lon, zoom.Scale);
                        mapPath.LineTo(pt.X, pt.Y);
                    }
                    mapPath.Close();

                    mapPaint.Style = SKPaintStyle.Fill;
                    mapPaint.Color = new SKColor(20, 32, 64, 150);
                    canvas.DrawPath(mapPath, mapPaint);

                    mapPaint.Style = SKPaintStyle.Stroke;
                    mapPaint.StrokeWidth = 3f;
                    mapPaint.Color = isLocalMode ? new SKColor(0, 229, 255, 180) : new SKColor(255, 167, 38, 180);
                    canvas.DrawPath(mapPath, mapPaint);
                }
            }

            // Saydam Neon Hizalama Çizergesi (Türkiye Sınırları Kılavuzu)
            if (_cachedWeatherMapBitmap != null && showWeatherMapGuide)
            {
                var vertices = isLocalMode ? GetLocalOutline() : GetTurkeyOutline();
                using (var mapPath = new SKPath())
                using (var mapPaint = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Stroke, StrokeWidth = 2.5f })
                {
                    var first = ProjectCoordZoomed(vertices[0].Lat, vertices[0].Lon, isLocalMode, zoom.Lat, zoom.Lon, zoom.Scale);
                    mapPath.MoveTo(first.X, first.Y);
                    for (int i = 1; i < vertices.Count; i++)
                    {
                        var pt = ProjectCoordZoomed(vertices[i].Lat, vertices[i].Lon, isLocalMode, zoom.Lat, zoom.Lon, zoom.Scale);
                        mapPath.LineTo(pt.X, pt.Y);
                    }
                    mapPath.Close();

                    mapPaint.Color = isLocalMode ? new SKColor(0, 229, 255, 150) : new SKColor(255, 167, 38, 150);
                    canvas.DrawPath(mapPath, mapPaint);
                }
            }

            // Üst Bilgi Başlık Çubuğu
            using (var boxPaint = new SKPaint { IsAntialias = true, Color = SKColors.Black.WithAlpha(180) })
            {
                var headerRect = new SKRect(80, 50, Width - 80, 150);
                canvas.DrawRoundRect(headerRect, 15, 15, boxPaint);

                using (var linePaint = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Stroke, StrokeWidth = 2, Color = isLocalMode ? new SKColor(0, 229, 255) : new SKColor(255, 167, 38) })
                {
                    canvas.DrawRoundRect(headerRect, 15, 15, linePaint);
                }

                // Dinamik Bölge Bilgisini Başlıkta Göster
                using (var titleFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 30))
                using (var titlePaint = new SKPaint { IsAntialias = true, Color = SKColors.White })
                {
                    string headerText = isLocalMode ? $"BÖLGESEL RAPOR - {activeRegion.RegionName}" : $"YURTTA HAVA TAHMİNİ - {activeRegion.RegionName}";
                    canvas.DrawText(headerText, 110, 112, titleFont, titlePaint);
                }

                using (var dateFont = new SKFont(SKTypeface.FromFamilyName("Consolas", SKFontStyle.Bold), 20))
                using (var datePaint = new SKPaint { IsAntialias = true, Color = SKColors.Yellow })
                {
                    string dateStr = DateTime.Now.ToString("dd.MM.yyyy - HH:mm:ss");
                    float dw = MeasureTextWidth(dateFont, dateStr);
                    canvas.DrawText(dateStr, Width - 120 - dw, 108, dateFont, datePaint);
                }
            }

            // Aktif Bölgenin Şehirlerini Çiz
            double stageSec = cycleSec - activeRegion.Start;
            double stageDuration = activeRegion.End - activeRegion.Start;
            
            float transitionAlpha = 1.0f;
            if (stageSec < 1.0) transitionAlpha = (float)(stageSec / 1.0);
            else if (stageSec > stageDuration - 1.5) transitionAlpha = (float)((stageDuration - stageSec) / 1.5);

            var placedCards = new System.Collections.Generic.List<SKRect>();

            for (int i = 0; i < activeRegion.Cities.Count; i++)
            {
                string cityName = activeRegion.Cities[i];
                if (BulletinCoords.TryGetValue(cityName, out var coord))
                {
                    double cityDelay = i * 0.40;
                    float cityAlpha = Math.Max(0f, Math.Min(1f, (float)((stageSec - cityDelay) / 0.8))) * transitionAlpha;

                    if (cityAlpha <= 0f) continue;

                    var pin = ProjectCoordZoomed(coord.Lat, coord.Lon, isLocalMode, zoom.Lat, zoom.Lon, zoom.Scale);

                    var userCity = cities.FirstOrDefault(c => c.Name.Equals(cityName, StringComparison.OrdinalIgnoreCase));
                    string condition = userCity != null ? userCity.Condition : GetRegionalDefaultCondition(activeRegion.RegionName, cityName);
                    int temp = userCity != null ? userCity.Temperature : GetRegionalDefaultTemp(activeRegion.RegionName, cityName);

                    // Parlayan Pin Çizimi
                    using (var pinPaint = new SKPaint { IsAntialias = true })
                    {
                        byte alphaByte = (byte)(255 * cityAlpha);

                        float pulseFactor = (float)(Math.Sin(elapsedSec * 4f + i) * 6f + 14f);
                        pinPaint.Style = SKPaintStyle.Stroke;
                        pinPaint.StrokeWidth = 2;
                        pinPaint.Color = isLocalMode ? new SKColor(0, 229, 255, (byte)(100 * cityAlpha)) : new SKColor(255, 167, 38, (byte)(100 * cityAlpha));
                        canvas.DrawCircle(pin.X, pin.Y, pulseFactor, pinPaint);

                        pinPaint.Style = SKPaintStyle.Fill;
                        pinPaint.Color = isLocalMode ? new SKColor(0, 229, 255, alphaByte) : new SKColor(255, 235, 59, alphaByte);
                        canvas.DrawCircle(pin.X, pin.Y, 6f, pinPaint);
                    }

                    // Bilgi Kutusu (Glass Panel)
                    float boxW = 195;
                    float boxH = 75;
                    float boxX = pin.X + 15;
                    if (boxX + boxW > Width - 50) boxX = pin.X - boxW - 15;
                    float boxY = pin.Y - boxH / 2f;

                    // Akıllı Çakışma Önleme Sistemi (Akıllı Dağıtıcı)
                    var cardRect = new SKRect(boxX, boxY, boxX + boxW, boxY + boxH);
                    bool hasIntersection = true;
                    int attempts = 0;
                    while (hasIntersection && attempts < 15)
                    {
                        hasIntersection = false;
                        foreach (var other in placedCards)
                        {
                            if (cardRect.IntersectsWith(other))
                            {
                                hasIntersection = true;
                                float pushAmount = other.Bottom - cardRect.Top + 4;
                                if (cardRect.Top < other.Top)
                                {
                                    pushAmount = -(cardRect.Bottom - other.Top + 4);
                                }
                                cardRect.Offset(0, pushAmount);
                                break;
                            }
                        }

                        // Sınırlar dışında kalmasın
                        if (cardRect.Top < 160)
                        {
                            cardRect = new SKRect(cardRect.Left, 160, cardRect.Right, 160 + cardRect.Height);
                        }
                        if (cardRect.Bottom > Height - 100)
                        {
                            cardRect = new SKRect(cardRect.Left, Height - 100 - cardRect.Height, cardRect.Right, Height - 100);
                        }

                        attempts++;
                    }

                    placedCards.Add(cardRect);
                    boxX = cardRect.Left;
                    boxY = cardRect.Top;

                    // Eğer kart kaydırıldıysa pimi karta bağlayan şık bir ince çizgi çizelim
                    if (Math.Abs(boxY + boxH / 2f - pin.Y) > 8)
                    {
                        float targetX = (boxX > pin.X) ? boxX : boxX + boxW;
                        using (var linePaint = new SKPaint
                        {
                            IsAntialias = true,
                            Style = SKPaintStyle.Stroke,
                            StrokeWidth = 1f,
                            Color = isLocalMode ? new SKColor(0, 229, 255, (byte)(100 * cityAlpha)) : new SKColor(255, 167, 38, (byte)(100 * cityAlpha))
                        })
                        {
                            canvas.DrawLine(pin.X, pin.Y, targetX, boxY + boxH / 2f, linePaint);
                        }
                    }

                    var glassRect = new SKRect(boxX, boxY, boxX + boxW, boxY + boxH);
                    using (var glassPaint = new SKPaint { IsAntialias = true, Color = SKColors.Black.WithAlpha((byte)(195 * cityAlpha)) })
                    {
                        canvas.DrawRoundRect(glassRect, 10, 10, glassPaint);

                        using (var borderPaint = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Stroke, StrokeWidth = 1.5f, Color = isLocalMode ? new SKColor(0, 229, 255, (byte)(150 * cityAlpha)) : new SKColor(255, 235, 59, (byte)(150 * cityAlpha)) })
                        {
                            canvas.DrawRoundRect(glassRect, 10, 10, borderPaint);
                        }
                    }

                    // Şehir İsmi
                    using (var fontName = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 15))
                    using (var paintName = new SKPaint { IsAntialias = true, Color = SKColors.White.WithAlpha((byte)(255 * cityAlpha)) })
                    {
                        canvas.DrawText(cityName.ToUpperInvariant(), boxX + 12, boxY + 28, fontName, paintName);
                    }

                    using (var fontCond = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Normal), 11))
                    using (var paintCond = new SKPaint { IsAntialias = true, Color = new SKColor(180, 190, 210, (byte)(255 * cityAlpha)) })
                    {
                        canvas.DrawText(condition, boxX + 12, boxY + 48, fontCond, paintCond);
                    }

                    // Sıcaklık
                    using (var fontTemp = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 26))
                    using (var paintTemp = new SKPaint { IsAntialias = true, Color = SKColors.White.WithAlpha((byte)(255 * cityAlpha)) })
                    {
                        string tStr = $"{temp}°";
                        float tw = MeasureTextWidth(fontTemp, tStr);
                        canvas.DrawText(tStr, boxX + boxW - tw - 12, boxY + boxH / 2f + 10, fontTemp, paintTemp);
                    }

                    float micSize = 25;
                    DrawVectorWeatherIcon(canvas, condition, boxX + boxW - micSize - 55, boxY + boxH / 2f - micSize / 2f, micSize);
                }
            }

            // Footer / Alt Bilgi
            using (var legPaint = new SKPaint { IsAntialias = true, Color = new SKColor(140, 150, 170, 150) })
            using (var legFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Italic), 12))
            {
                string legText = "MGM Canlı Ölçüm Verileri - Coğrafi Bölgelere Göre Otomatik Odaklamalı Animasyon Bülteni (C# RenderEngine v8.5)";
                float lw = MeasureTextWidth(legFont, legText);
                canvas.DrawText(legText, Width / 2f - lw / 2f, Height - 40, legFont, legPaint);
            }
        }

        private void Draw7DayForecastScreen(SKCanvas canvas, System.Collections.Generic.List<WeatherCityInfo> cities, double cycleSec)
        {
            // Background gradient
            using (var pnt = new SKPaint())
            {
                pnt.Shader = SKShader.CreateRadialGradient(
                    new SKPoint(Width / 2f, Height / 2f),
                    Width * 0.8f,
                    new SKColor[] { new SKColor(11, 16, 30), new SKColor(2, 3, 6) },
                    null,
                    SKShaderTileMode.Clamp
                );
                canvas.DrawRect(new SKRect(0, 0, Width, Height), pnt);
            }

            // Draw abstract overlay grid
            using (var gridPaint = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Stroke, Color = new SKColor(255, 255, 255, 8), StrokeWidth = 1 })
            {
                for (int gx = 100; gx < Width; gx += 160) canvas.DrawLine(gx, 0, gx, Height, gridPaint);
                for (int gy = 80; gy < Height; gy += 120) canvas.DrawLine(0, gy, Width, gy, gridPaint);
            }

            // Header Box
            using (var boxPaint = new SKPaint { IsAntialias = true, Color = SKColors.Black.WithAlpha(180) })
            {
                var headerRect = new SKRect(80, 50, Width - 80, 150);
                canvas.DrawRoundRect(headerRect, 15, 15, boxPaint);

                using (var linePaint = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Stroke, StrokeWidth = 2, Color = new SKColor(0, 229, 255) })
                {
                    canvas.DrawRoundRect(headerRect, 15, 15, linePaint);
                }

                using (var titleFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 30))
                using (var titlePaint = new SKPaint { IsAntialias = true, Color = SKColors.White })
                {
                    canvas.DrawText("7 GÜNLÜK COĞRAFİ VE YEREL TAHMİN BÜLTENİ", 110, 112, titleFont, titlePaint);
                }

                using (var dateFont = new SKFont(SKTypeface.FromFamilyName("Consolas", SKFontStyle.Bold), 20))
                using (var datePaint = new SKPaint { IsAntialias = true, Color = SKColors.Yellow })
                {
                    string dateStr = DateTime.Now.ToString("dd.MM.yyyy - HH:mm:ss");
                    float dw = MeasureTextWidth(dateFont, dateStr);
                    canvas.DrawText(dateStr, Width - 120 - dw, 108, dateFont, datePaint);
                }
            }

            var tekirdag = cities.FirstOrDefault(c => c.Name.Equals("Süleymanpaşa", StringComparison.OrdinalIgnoreCase) || c.Name.Equals("Tekirdağ", StringComparison.OrdinalIgnoreCase));
            int baseTemp = tekirdag != null ? tekirdag.Temperature : 21;
            string baseCond = tekirdag != null ? tekirdag.Condition : "Parçalı Bulutlu";

            string[] daysOfWeek = { "PAZAR", "PAZARTESİ", "SALI", "ÇARŞAMBA", "PERŞEMBE", "CUMA", "CUMARTESİ" };
            var conditions = new[] { baseCond, "Parçalı Bulutlu", "Bulutlu", "Hafif Yağmurlu", "Güneşli", "Açık", "Güneşli" };
            var tempOffsets = new[] { 0, -1, -2, -4, -1, 1, 2 };
            var nightOffsets = new[] { -6, -6, -7, -8, -6, -5, -4 };

            float cardW = 210;
            float cardH = 480;
            float spacing = 20;
            float totalW = 7 * cardW + 6 * spacing; 
            float startX = (Width - totalW) / 2f; 
            float startY = 240;

            double screenSec = cycleSec - 120.0;

            for (int i = 0; i < 7; i++)
            {
                double delay = i * 0.15;
                float alpha = Math.Max(0f, Math.Min(1f, (float)((screenSec - delay) / 0.8)));

                if (alpha <= 0f) continue;

                var date = DateTime.Now.AddDays(i);
                string dayName = daysOfWeek[(int)date.DayOfWeek];
                if (i == 0) dayName = "BUGÜN";
                else if (i == 1) dayName = "YARIN";

                string cond = conditions[i % conditions.Length];
                int dayTemp = baseTemp + tempOffsets[i % tempOffsets.Length];
                int nightTemp = baseTemp + nightOffsets[i % nightOffsets.Length];

                float xValue = startX + i * (cardW + spacing);
                var rect = new SKRect(xValue, startY, xValue + cardW, startY + cardH);

                float slideOffset = (1f - alpha) * 40f;
                rect.Offset(0, slideOffset);

                using (var cardPaint = new SKPaint { IsAntialias = true, Color = SKColors.Black.WithAlpha((byte)(200 * alpha)) })
                {
                    canvas.DrawRoundRect(rect, 15, 15, cardPaint);

                    using (var border = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Stroke, StrokeWidth = 1.5f, Color = new SKColor(0, 229, 255, (byte)(160 * alpha)) })
                    {
                        canvas.DrawRoundRect(rect, 15, 15, border);
                    }
                }

                using (var fName = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 18))
                using (var pName = new SKPaint { IsAntialias = true, Color = (i == 0 || i == 1) ? SKColors.Yellow.WithAlpha((byte)(255 * alpha)) : SKColors.White.WithAlpha((byte)(255 * alpha)) })
                {
                    float nw = MeasureTextWidth(fName, dayName);
                    canvas.DrawText(dayName, rect.Left + (cardW - nw) / 2f, rect.Top + 50, fName, pName);
                }

                using (var fDate = new SKFont(SKTypeface.FromFamilyName("Consolas", SKFontStyle.Normal), 13))
                using (var pDate = new SKPaint { IsAntialias = true, Color = new SKColor(160, 170, 190, (byte)(255 * alpha)) })
                {
                    string dateStr = date.ToString("dd.MM");
                    float dw = MeasureTextWidth(fDate, dateStr);
                    canvas.DrawText(dateStr, rect.Left + (cardW - dw) / 2f, rect.Top + 80, fDate, pDate);
                }

                float icSize = 75;
                float icX = rect.Left + (cardW - icSize) / 2f;
                float icY = rect.Top + 130;
                DrawVectorWeatherIcon(canvas, cond, icX, icY, icSize);

                using (var fCond = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 14))
                using (var pCond = new SKPaint { IsAntialias = true, Color = new SKColor(200, 220, 240, (byte)(255 * alpha)) })
                {
                    float cw = MeasureTextWidth(fCond, cond);
                    canvas.DrawText(cond, rect.Left + (cardW - cw) / 2f, rect.Top + 270, fCond, pCond);
                }

                using (var divPaint = new SKPaint { Color = new SKColor(255, 255, 255, (byte)(30 * alpha)), StrokeWidth = 1 })
                {
                    canvas.DrawLine(rect.Left + 25, rect.Top + 310, rect.Right - 25, rect.Top + 310, divPaint);
                }

                using (var fDay = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 36))
                using (var pDay = new SKPaint { IsAntialias = true, Color = SKColors.White.WithAlpha((byte)(255 * alpha)) })
                {
                    string dStr = $"{dayTemp}°";
                    float tw = MeasureTextWidth(fDay, dStr);
                    canvas.DrawText(dStr, rect.Left + (cardW / 2f - tw) / 2f + 10, rect.Top + 380, fDay, pDay);
                }

                using (var fNight = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 22))
                using (var pNight = new SKPaint { IsAntialias = true, Color = new SKColor(0, 184, 212, (byte)(255 * alpha)) })
                {
                    string nStr = $"{nightTemp}°";
                    float tw = MeasureTextWidth(fNight, nStr);
                    canvas.DrawText(nStr, rect.Left + cardW / 2f + (cardW / 2f - tw) / 2f - 10, rect.Top + 375, fNight, pNight);
                }

                using (var fLbl = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Italic), 11))
                using (var pLbl = new SKPaint { IsAntialias = true, Color = new SKColor(140, 150, 160, (byte)(255 * alpha)) })
                {
                    canvas.DrawText("Gündüz", rect.Left + 30, rect.Top + 420, fLbl, pLbl);
                    canvas.DrawText("Gece", rect.Right - 65, rect.Top + 420, fLbl, pLbl);
                }
            }

            using (var legPaint = new SKPaint { IsAntialias = true, Color = new SKColor(140, 150, 170, 150) })
            using (var legFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Italic), 12))
            {
                string legText = "Milli Meteoroloji Servisi Tekirdağ Haftalık Tahmin Entegrasyonu - Bölgesel Coğrafi Grafik Arayüzü (RenderEngine v8.5)";
                float lw = MeasureTextWidth(legFont, legText);
                canvas.DrawText(legText, Width / 2f - lw / 2f, Height - 40, legFont, legPaint);
            }
        }

        private void EnsureCitySceneryLoaded(string city)
        {
            if (string.IsNullOrEmpty(city)) return;
            if (_cachedCitySceneryBitmaps.ContainsKey(city)) return;

            if (!_citySceneryLoadingFlags.TryGetValue(city, out bool loading) || !loading)
            {
                _citySceneryLoadingFlags[city] = true;
                System.Threading.Tasks.Task.Run(async () => {
                    try
                    {
                        string? path = await BioPlayout.Services.WeatherImageService.Instance.GetCityImagePathAsync(city);
                        if (System.IO.File.Exists(path))
                        {
                            var bmp = SKBitmap.Decode(path);
                            lock (_cachedCitySceneryBitmaps)
                            {
                                _cachedCitySceneryBitmaps[city] = bmp;
                            }
                        }
                    }
                    catch (Exception ex)
                    {
                        System.Diagnostics.Debug.WriteLine($"Manzara resmi yuklenemedi ({city}): " + ex.Message);
                    }
                });
            }
        }

        private SKBitmap? GetCitySceneryBitmap(string city)
        {
            if (string.IsNullOrEmpty(city)) return null;
            EnsureCitySceneryLoaded(city);
            lock (_cachedCitySceneryBitmaps)
            {
                if (_cachedCitySceneryBitmaps.TryGetValue(city, out var bmp)) return bmp;
            }
            return null;
        }

        private void RenderDistrictMode(SKCanvas canvas, System.Collections.Generic.List<WeatherCityInfo> cities, double elapsedSec)
        {
            string districtName = Config?.WeatherSelectedDistrict ?? "Süleymanpaşa";
            string provinceName = Config?.WeatherSelectedProvince ?? "Tekirdağ";

            var cityData = cities.FirstOrDefault(c => c.Name.Equals(districtName, StringComparison.OrdinalIgnoreCase)) ??
                           cities.FirstOrDefault(c => c.Name.Equals(provinceName, StringComparison.OrdinalIgnoreCase)) ??
                           new WeatherCityInfo { Name = districtName, Temperature = 21, Condition = "Parçalı Bulutlu", Humidity = 65, WindSpeed = 12, FeelsLike = 20, Pressure = 1012, Sunrise = "05:45", Sunset = "20:30" };

            var scenery = GetCitySceneryBitmap(districtName) ?? GetCitySceneryBitmap(provinceName);
            if (scenery != null)
            {
                canvas.DrawBitmap(scenery, new SKRect(0, 0, Width, Height));
                using (var filterPaint = new SKPaint { Color = SKColors.Black.WithAlpha(130) })
                {
                    canvas.DrawRect(new SKRect(0, 0, Width, Height), filterPaint);
                }
            }
            else
            {
                using (var pnt = new SKPaint())
                {
                    pnt.Shader = SKShader.CreateRadialGradient(
                        new SKPoint(Width / 2f, Height / 2f),
                        Width * 0.8f,
                        new SKColor[] { new SKColor(11, 22, 44), new SKColor(2, 4, 8) },
                        null,
                        SKShaderTileMode.Clamp
                    );
                    canvas.DrawRect(new SKRect(0, 0, Width, Height), pnt);
                }
            }

            using (var gridPaint = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Stroke, Color = new SKColor(255, 255, 255, 10), StrokeWidth = 1 })
            {
                for (int gx = 100; gx < Width; gx += 160) canvas.DrawLine(gx, 0, gx, Height, gridPaint);
                for (int gy = 80; gy < Height; gy += 120) canvas.DrawLine(0, gy, Width, gy, gridPaint);
            }

            var pnlHeader = new SKRect(80, 50, Width - 80, 150);
            using (var glassPaint = new SKPaint { IsAntialias = true, Color = SKColors.Black.WithAlpha(200) })
            {
                canvas.DrawRoundRect(pnlHeader, 15, 15, glassPaint);
                using (var borderPaint = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Stroke, StrokeWidth = 2, Color = new SKColor(0, 229, 255) })
                {
                    canvas.DrawRoundRect(pnlHeader, 15, 15, borderPaint);
                }
            }

            using (var fontMain = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 30))
            using (var paintText = new SKPaint { IsAntialias = true, Color = SKColors.White })
            {
                string headerTitle = $"ILCE DETAY METEOROLOJI BULTENI - {provinceName.ToUpperInvariant()} / {districtName.ToUpperInvariant()}";
                canvas.DrawText(headerTitle, 110, 112, fontMain, paintText);
            }

            using (var fontClock = new SKFont(SKTypeface.FromFamilyName("Consolas", SKFontStyle.Bold), 20))
            using (var paintClock = new SKPaint { IsAntialias = true, Color = SKColors.Yellow })
            {
                string clockStr = DateTime.Now.ToString("dd.MM.yyyy - HH:mm:ss");
                float cw = MeasureTextWidth(fontClock, clockStr);
                canvas.DrawText(clockStr, Width - 120 - cw, 108, fontClock, paintClock);
            }

            var pnlLeft = new SKRect(100, 200, 550, 940);
            using (var glassPaint = new SKPaint { IsAntialias = true, Color = SKColors.Black.WithAlpha(180) })
            {
                canvas.DrawRoundRect(pnlLeft, 20, 20, glassPaint);
                using (var border = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Stroke, StrokeWidth = 1.5f, Color = new SKColor(255, 255, 255, 40) })
                {
                    canvas.DrawRoundRect(pnlLeft, 20, 20, border);
                }
            }

            using (var fontTitle = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 38))
            using (var paintTitle = new SKPaint { IsAntialias = true, Color = SKColors.Yellow })
            {
                float tw = MeasureTextWidth(fontTitle, districtName.ToUpperInvariant());
                canvas.DrawText(districtName.ToUpperInvariant(), pnlLeft.Left + (pnlLeft.Width - tw) / 2f, pnlLeft.Top + 70, fontTitle, paintTitle);
            }

            using (var fontTempGrad = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 92))
            using (var paintTemp = new SKPaint { IsAntialias = true, Color = SKColors.White })
            {
                string tempStr = $"{cityData.Temperature}°";
                float tw = MeasureTextWidth(fontTempGrad, tempStr);
                canvas.DrawText(tempStr, pnlLeft.Left + (pnlLeft.Width - tw) / 2f, pnlLeft.Top + 230, fontTempGrad, paintTemp);
            }

            float bigIconSize = 180;
            DrawVectorWeatherIcon(canvas, cityData.Condition, pnlLeft.Left + (pnlLeft.Width - bigIconSize) / 2f, pnlLeft.Top + 280, bigIconSize);

            using (var fontCond = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 24))
            using (var paintCond = new SKPaint { IsAntialias = true, Color = new SKColor(0, 229, 255) })
            {
                float cw = MeasureTextWidth(fontCond, cityData.Condition);
                canvas.DrawText(cityData.Condition, pnlLeft.Left + (pnlLeft.Width - cw) / 2f, pnlLeft.Top + 540, fontCond, paintCond);
            }

            using (var fontSlo = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Italic), 15))
            using (var paintSlo = new SKPaint { IsAntialias = true, Color = new SKColor(180, 190, 200) })
            {
                string sloText = "Anlik Meteorolojik Radar Entegrasyonu";
                float sw = MeasureTextWidth(fontSlo, sloText);
                canvas.DrawText(sloText, pnlLeft.Left + (pnlLeft.Width - sw) / 2f, pnlLeft.Bottom - 60, fontSlo, paintSlo);
            }

            var pnlRightTop = new SKRect(590, 200, Width - 100, 600);
            using (var glassPaint = new SKPaint { IsAntialias = true, Color = SKColors.Black.WithAlpha(180) })
            {
                canvas.DrawRoundRect(pnlRightTop, 20, 20, glassPaint);
                using (var border = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Stroke, StrokeWidth = 1.5f, Color = new SKColor(0, 229, 255, 60) })
                {
                    canvas.DrawRoundRect(pnlRightTop, 20, 20, border);
                }
            }

            using (var grpFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 18))
            using (var grpPaint = new SKPaint { IsAntialias = true, Color = SKColors.Aqua })
            {
                canvas.DrawText("GUNCEL HAVA PARAMETRELERI", pnlRightTop.Left + 30, pnlRightTop.Top + 45, grpFont, grpPaint);
            }

            var details = new[] {
                ("Hissedilen Sicaklik", $"{cityData.FeelsLike}°C", "Termometre hassasiyeti"),
                ("Ruzgar Esinti Hizi", $"{cityData.WindSpeed} km/s", "Kuzey-Dogu ruzgari"),
                ("Bagil Nem Orani", $"%{cityData.Humidity}", "Nem sensor olcumu"),
                ("Atmosfer Basinci", $"{cityData.Pressure} hPa", "Hafif barometrik veriler"),
                ("Gunesin Dogusu", cityData.Sunrise, "Ufuk cizgisi vakti"),
                ("Gunesin Batisi", cityData.Sunset, "Aksam batim bulteni")
            };

            float rowW = (pnlRightTop.Width - 90) / 3f;
            float rowH = 130;

            for (int i = 0; i < details.Length; i++)
            {
                int r = i / 3;
                int c = i % 3;

                float rx = pnlRightTop.Left + 30 + c * (rowW + 15);
                float ry = pnlRightTop.Top + 80 + r * (rowH + 15);

                var cellRect = new SKRect(rx, ry, rx + rowW, ry + rowH);
                using (var bgPaint = new SKPaint { IsAntialias = true, Color = SKColors.White.WithAlpha(15) })
                {
                    canvas.DrawRoundRect(cellRect, 10, 10, bgPaint);
                }

                using (var lblFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Normal), 14))
                using (var lblPaint = new SKPaint { IsAntialias = true, Color = new SKColor(200, 210, 220) })
                {
                    canvas.DrawText(details[i].Item1, rx + 15, ry + 35, lblFont, lblPaint);
                }

                using (var valFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 26))
                using (var valPaint = new SKPaint { IsAntialias = true, Color = SKColors.White })
                {
                    canvas.DrawText(details[i].Item2, rx + 15, ry + 80, valFont, valPaint);

                    using (var subFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Italic), 11))
                    using (var subPaint = new SKPaint { IsAntialias = true, Color = new SKColor(130, 140, 150) })
                    {
                        float width = MeasureTextWidth(valFont, details[i].Item2);
                        canvas.DrawText(details[i].Item3, rx + 30 + width, ry + 78, subFont, subPaint);
                    }
                }
            }

            var pnlRightBottom = new SKRect(590, 620, Width - 100, 940);
            using (var glassPaint = new SKPaint { IsAntialias = true, Color = SKColors.Black.WithAlpha(180) })
            {
                canvas.DrawRoundRect(pnlRightBottom, 20, 20, glassPaint);
                using (var border = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Stroke, StrokeWidth = 1.5f, Color = new SKColor(255, 255, 255, 40) })
                {
                    canvas.DrawRoundRect(pnlRightBottom, 20, 20, border);
                }
            }

            using (var grpFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 18))
            using (var grpPaint = new SKPaint { IsAntialias = true, Color = SKColors.Yellow })
            {
                canvas.DrawText("3 GUNLUK COGRAFI TAHMIN RAPORU", pnlRightBottom.Left + 30, pnlRightBottom.Top + 45, grpFont, grpPaint);
            }

            float cardW = (pnlRightBottom.Width - 90) / 3f;
            float cardH = 220;

            string[] dayNames = { "BUGUN", "YARIN", DateTime.Now.AddDays(2).ToString("dddd").ToUpperInvariant() };
            var baseConditions = new[] { cityData.Condition, "Parcali Bulutlu", "Gunesli" };
            var baseOffsetMax = new[] { 0, 1, 3 };
            var baseOffsetMin = new[] { -5, -6, -4 };

            for (int i = 0; i < 3; i++)
            {
                float cx1 = pnlRightBottom.Left + 30 + i * (cardW + 15);
                float cy1 = pnlRightBottom.Top + 70;

                var cardRect = new SKRect(cx1, cy1, cx1 + cardW, cy1 + cardH);
                using (var cardPaint = new SKPaint { IsAntialias = true, Color = SKColors.White.WithAlpha(10) })
                {
                    canvas.DrawRoundRect(cardRect, 12, 12, cardPaint);
                }

                using (var dFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 18))
                using (var dPaint = new SKPaint { IsAntialias = true, Color = i == 0 ? SKColors.Yellow : SKColors.White })
                {
                    canvas.DrawText(dayNames[i], cx1 + 20, cy1 + 45, dFont, dPaint);
                }

                float smIconSize = 65;
                DrawVectorWeatherIcon(canvas, baseConditions[i], cx1 + 20, cy1 + 75, smIconSize);

                using (var cFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Normal), 13))
                using (var cPaint = new SKPaint { IsAntialias = true, Color = new SKColor(190, 200, 210) })
                {
                    canvas.DrawText(baseConditions[i], cx1 + 20, cy1 + 160, cFont, cPaint);
                }

                int maxDeg = cityData.Temperature + baseOffsetMax[i];
                int minDeg = cityData.Temperature + baseOffsetMin[i];

                using (var tMaxFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 26))
                using (var tMaxPaint = new SKPaint { IsAntialias = true, Color = SKColors.White })
                {
                    string tStr = $"{maxDeg}°";
                    canvas.DrawText(tStr, cx1 + cardW - 100, cy1 + 95, tMaxFont, tMaxPaint);
                }

                using (var tMinFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 18))
                using (var tMinPaint = new SKPaint { IsAntialias = true, Color = new SKColor(0, 184, 212) })
                {
                    string tStr = $"{minDeg}°";
                    canvas.DrawText(tStr, cx1 + cardW - 100, cy1 + 140, tMinFont, tMinPaint);
                }

                using (var lblFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Italic), 11))
                using (var lblPaint = new SKPaint { IsAntialias = true, Color = new SKColor(140, 150, 160) })
                {
                    canvas.DrawText("E.Yuksek", cx1 + cardW - 100, cy1 + 55, lblFont, lblPaint);
                    canvas.DrawText("E.Dusuk", cx1 + cardW - 100, cy1 + 175, lblFont, lblPaint);
                }
            }

            using (var legPaint = new SKPaint { IsAntialias = true, Color = new SKColor(140, 150, 170, 150) })
            using (var legFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Italic), 12))
            {
                string legText = $"MGM Canli Olcum Istasyonu - {districtName.ToUpperInvariant()} Detay Analitik Yayin Katmani (C# RenderEngine v8.5)";
                float lw = MeasureTextWidth(legFont, legText);
                canvas.DrawText(legText, Width / 2f - lw / 2f, Height - 35, legFont, legPaint);
            }
        }

        private void RenderProvinceMode(SKCanvas canvas, System.Collections.Generic.List<WeatherCityInfo> cities, double elapsedSec)
        {
            string provinceName = Config?.WeatherSelectedProvince ?? "Tekirdağ";

            var localCities = cities.Where(c => c.IsLocal || c.Name.Equals(provinceName, StringComparison.OrdinalIgnoreCase)).ToList();
            if (localCities.Count == 0) localCities = cities;

            double rotSec = Config?.WeatherRotationSpeedSeconds ?? 7.0;
            int totalCities = localCities.Count;
            int activeIdx = (int)(elapsedSec / rotSec) % totalCities;
            int prevIdx = (activeIdx - 1 + totalCities) % totalCities;

            double stageSec = elapsedSec % rotSec;
            double transitionDur = 1.8;

            var activeCity = localCities[activeIdx];
            var prevCity = localCities[prevIdx];

            double latActive = 41.0, lonActive = 27.5;
            if (BulletinCoords.TryGetValue(activeCity.Name, out var coord)) { latActive = coord.Lat; lonActive = coord.Lon; }
            else if (BulletinCoords.TryGetValue(provinceName, out var provCoord)) { latActive = provCoord.Lat; lonActive = provCoord.Lon; }

            double latPrev = 41.0, lonPrev = 27.5;
            if (BulletinCoords.TryGetValue(prevCity.Name, out var pcoord)) { latPrev = pcoord.Lat; lonPrev = pcoord.Lon; }
            else if (BulletinCoords.TryGetValue(provinceName, out var provCoord)) { latPrev = provCoord.Lat; lonPrev = provCoord.Lon; }

            double latNow = latPrev;
            double lonNow = lonPrev;
            float scaleNow = 1.3f;

            if (stageSec < transitionDur)
            {
                double t = stageSec / transitionDur;
                double smoothT = t * t * (3 - 2 * t);
                latNow = latPrev + (latActive - latPrev) * smoothT;
                lonNow = lonPrev + (lonActive - lonPrev) * smoothT;
                scaleNow = 1.3f + (float)Math.Sin(smoothT * Math.PI) * 0.15f;
            }
            else
            {
                latNow = latActive;
                lonNow = lonActive;
            }

            var scenery = GetCitySceneryBitmap(provinceName);
            if (scenery != null)
            {
                canvas.DrawBitmap(scenery, new SKRect(0, 0, Width, Height));
                using (var filterPaint = new SKPaint { Color = SKColors.Black.WithAlpha(140) })
                {
                    canvas.DrawRect(new SKRect(0, 0, Width, Height), filterPaint);
                }
            }
            else
            {
                using (var pnt = new SKPaint())
                {
                    pnt.Shader = SKShader.CreateRadialGradient(
                        new SKPoint(Width / 2f, Height / 2f),
                        Width * 0.8f,
                        new SKColor[] { new SKColor(15, 23, 42), new SKColor(3, 4, 8) },
                        null,
                        SKShaderTileMode.Clamp
                    );
                    canvas.DrawRect(new SKRect(0, 0, Width, Height), pnt);
                }
            }

            var pnlHeader = new SKRect(80, 50, Width - 80, 150);
            using (var glassPaint = new SKPaint { IsAntialias = true, Color = SKColors.Black.WithAlpha(185) })
            {
                canvas.DrawRoundRect(pnlHeader, 15, 15, glassPaint);
                using (var borderPaint = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Stroke, StrokeWidth = 2, Color = new SKColor(0, 229, 255) })
                {
                    canvas.DrawRoundRect(pnlHeader, 15, 15, borderPaint);
                }
            }

            using (var fontMain = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 30))
            using (var paintText = new SKPaint { IsAntialias = true, Color = SKColors.White })
            {
                string headerTitle = $"IL ANALIZ METEOROLOJISI - DOGAL HARITA ODAK: {provinceName.ToUpperInvariant()} - {activeCity.Name.ToUpperInvariant()}";
                canvas.DrawText(headerTitle, 110, 112, fontMain, paintText);
            }

            using (var fontClock = new SKFont(SKTypeface.FromFamilyName("Consolas", SKFontStyle.Bold), 20))
            using (var paintClock = new SKPaint { IsAntialias = true, Color = SKColors.Yellow })
            {
                string clockStr = DateTime.Now.ToString("dd.MM.yyyy - HH:mm:ss");
                float cw = MeasureTextWidth(fontClock, clockStr);
                canvas.DrawText(clockStr, Width - 120 - cw, 108, fontClock, paintClock);
            }

            var focalCenter = new SKPoint(480, 560);
            var centerProj = ProjectCoord(latNow, lonNow, true);

            if (_cachedWeatherMapSvgPaths != null && _cachedWeatherMapSvgPaths.Count > 0)
            {
                // Türkiye kara sınırlarının uç noktalarının koordinatları (Sinop 42.102 N, Gökçeada 25.668 E, Hatay 35.818 S, Iğdır 44.829 W)
                var pTopLeft = ProjectCoord(42.102, 25.668, true);
                var pBottomRight = ProjectCoord(35.818, 44.829, true);

                float cx = focalCenter.X + (pTopLeft.X - centerProj.X) * scaleNow;
                float cy = focalCenter.Y + (pTopLeft.Y - centerProj.Y) * scaleNow;
                float cw = (pBottomRight.X - pTopLeft.X) * scaleNow;
                float ch = (pBottomRight.Y - pTopLeft.Y) * scaleNow;

                var mapRect = new SKRect(cx, cy, cx + cw, cy + ch);

                if (_svgTotalBounds == null)
                {
                    _svgTotalBounds = CalculateSvgBounds(_cachedWeatherMapSvgPaths);
                }

                if (_svgTotalBounds != null && _svgTotalBounds.Value.Width > 0 && _svgTotalBounds.Value.Height > 0)
                {
                    var totalBounds = _svgTotalBounds.Value;
                    float scaleX = mapRect.Width / totalBounds.Width;
                    float scaleY = mapRect.Height / totalBounds.Height;
                    float scale = Math.Min(scaleX, scaleY);

                    float dx = mapRect.Left + (mapRect.Width - totalBounds.Width * scale) / 2f - totalBounds.Left * scale;
                    float dy = mapRect.Top + (mapRect.Height - totalBounds.Height * scale) / 2f - totalBounds.Top * scale;

                    SKMatrix matrix = SKMatrix.CreateScale(scale, scale);
                    matrix = SKMatrix.Concat(SKMatrix.CreateTranslation(dx, dy), matrix);

                    using (var fillPaint = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Fill, Color = new SKColor(22, 38, 64, 180) })
                    using (var strokePaint = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Stroke, StrokeWidth = 1.2f / scale, Color = new SKColor(0, 229, 255, 120) })
                    {
                        canvas.Save();
                        canvas.Concat(ref matrix);
                        foreach (var path in _cachedWeatherMapSvgPaths)
                        {
                            canvas.DrawPath(path, fillPaint);
                            canvas.DrawPath(path, strokePaint);
                        }
                        canvas.Restore();
                    }
                }
            }
            else if (_cachedWeatherMapBitmap != null)
            {
                var pTopLeft = ProjectCoord(42.3, 25.4, true);
                var pBottomRight = ProjectCoord(35.7, 45.0, true);

                float cx = focalCenter.X + (pTopLeft.X - centerProj.X) * scaleNow;
                float cy = focalCenter.Y + (pTopLeft.Y - centerProj.Y) * scaleNow;
                float cw = (pBottomRight.X - pTopLeft.X) * scaleNow;
                float ch = (pBottomRight.Y - pTopLeft.Y) * scaleNow;

                canvas.DrawBitmap(_cachedWeatherMapBitmap, new SKRect(cx, cy, cx + cw, cy + ch));
            }
            else
            {
                var vertices = GetLocalOutline();
                using (var mapPath = new SKPath())
                using (var mapPaint = new SKPaint { IsAntialias = true })
                {
                    var p0 = ProjectCoord(vertices[0].Lat, vertices[0].Lon, true);
                    float x0 = focalCenter.X + (p0.X - centerProj.X) * scaleNow;
                    float y0 = focalCenter.Y + (p0.Y - centerProj.Y) * scaleNow;
                    mapPath.MoveTo(x0, y0);

                    for (int i = 1; i < vertices.Count; i++)
                    {
                        var pi = ProjectCoord(vertices[i].Lat, vertices[i].Lon, true);
                        float xi = focalCenter.X + (pi.X - centerProj.X) * scaleNow;
                        float yi = focalCenter.Y + (pi.Y - centerProj.Y) * scaleNow;
                        mapPath.LineTo(xi, yi);
                    }
                    mapPath.Close();

                    mapPaint.Style = SKPaintStyle.Fill;
                    mapPaint.Color = new SKColor(20, 40, 80, 140);
                    canvas.DrawPath(mapPath, mapPaint);

                    mapPaint.Style = SKPaintStyle.Stroke;
                    mapPaint.StrokeWidth = 3f;
                    mapPaint.Color = new SKColor(0, 229, 255);
                    canvas.DrawPath(mapPath, mapPaint);
                }
            }

            for (int i = 0; i < localCities.Count; i++)
            {
                var city = localCities[i];
                if (BulletinCoords.TryGetValue(city.Name, out var pt))
                {
                    var proj = ProjectCoord(pt.Lat, pt.Lon, true);
                    float px = focalCenter.X + (proj.X - centerProj.X) * scaleNow;
                    float py = focalCenter.Y + (proj.Y - centerProj.Y) * scaleNow;

                    bool isActive = (i == activeIdx);
                    float pinSize = isActive ? (10f + (float)Math.Sin(elapsedSec * 4f) * 3f) : 6f;

                    using (var pinPaint = new SKPaint { IsAntialias = true })
                    {
                        pinPaint.Style = isActive ? SKPaintStyle.Stroke : SKPaintStyle.Fill;
                        pinPaint.Color = isActive ? new SKColor(255, 235, 59) : new SKColor(0, 229, 255, 180);
                        canvas.DrawCircle(px, py, pinSize, pinPaint);

                        if (isActive)
                        {
                            pinPaint.Style = SKPaintStyle.Fill;
                            pinPaint.Color = new SKColor(255, 87, 34);
                            canvas.DrawCircle(px, py, 4f, pinPaint);
                        }
                    }

                    using (var fontLbl = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), isActive ? 15 : 12))
                    using (var paintLbl = new SKPaint { IsAntialias = true, Color = isActive ? SKColors.Yellow : SKColors.White })
                    {
                        canvas.DrawText(city.Name, px + 12, py + 5, fontLbl, paintLbl);
                    }
                }
            }

            var pnlRight = new SKRect(1000, 200, Width - 100, 940);
            using (var glassPaint = new SKPaint { IsAntialias = true, Color = SKColors.Black.WithAlpha(195) })
            {
                canvas.DrawRoundRect(pnlRight, 20, 20, glassPaint);
                using (var border = new SKPaint { IsAntialias = true, Style = SKPaintStyle.Stroke, StrokeWidth = 2f, Color = new SKColor(0, 229, 255, 120) })
                {
                    canvas.DrawRoundRect(pnlRight, 20, 20, border);
                }
            }

            using (var fontTitle = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 36))
            using (var paintTitle = new SKPaint { IsAntialias = true, Color = SKColors.Yellow })
            {
                canvas.DrawText(activeCity.Name.ToUpperInvariant(), pnlRight.Left + 40, pnlRight.Top + 75, fontTitle, paintTitle);
                
                using (var lPaint = new SKPaint { Color = new SKColor(0, 229, 255, 80), StrokeWidth = 2 })
                {
                    canvas.DrawLine(pnlRight.Left + 40, pnlRight.Top + 95, pnlRight.Right - 40, pnlRight.Top + 95, lPaint);
                }
            }

            using (var fontTempLeft = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 80))
            using (var paintTemp = new SKPaint { IsAntialias = true, Color = SKColors.White })
            {
                string tempStr = $"{activeCity.Temperature}°";
                canvas.DrawText(tempStr, pnlRight.Left + 40, pnlRight.Top + 200, fontTempLeft, paintTemp);
            }

            float rIconSize = 120;
            DrawVectorWeatherIcon(canvas, activeCity.Condition, pnlRight.Right - rIconSize - 50, pnlRight.Top + 110, rIconSize);

            using (var fontCond = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 22))
            using (var paintCond = new SKPaint { IsAntialias = true, Color = new SKColor(0, 229, 255) })
            {
                canvas.DrawText(activeCity.Condition, pnlRight.Left + 40, pnlRight.Top + 245, fontCond, paintCond);
            }

            var stats = new[] {
                ("Hissedilen Sicaklik:", $"{activeCity.FeelsLike}°C"),
                ("Ruzgar Esinti Akisi:", $"{activeCity.WindSpeed} km/s"),
                ("Nem Orani (Bagil):", $"%{activeCity.Humidity}"),
                ("Basinc Gucu:", $"{activeCity.Pressure} hPa"),
                ("Gun Dogumu / Batimi:", $"{activeCity.Sunrise} / {activeCity.Sunset}")
            };

            float sy = pnlRight.Top + 290;
            for (int i = 0; i < stats.Length; i++)
            {
                using (var fLabel = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Normal), 16))
                using (var fValue = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 18))
                using (var pLabel = new SKPaint { IsAntialias = true, Color = new SKColor(180, 190, 200) })
                using (var pValue = new SKPaint { IsAntialias = true, Color = SKColors.White })
                {
                    canvas.DrawText(stats[i].Item1, pnlRight.Left + 40, sy + i * 45, fLabel, pLabel);
                    canvas.DrawText(stats[i].Item2, pnlRight.Left + 260, sy + i * 45, fValue, pValue);
                }
            }

            float miniW = (pnlRight.Width - 100) / 3f;
            float miniH = 140;

            string[] dayNames = { "BUGUN", "YARIN", DateTime.Now.AddDays(2).ToString("dddd").ToUpperInvariant() };
            var baseConditions = new[] { activeCity.Condition, "Parcali Bulutlu", "Gunesli" };
            var baseOffsetMax = new[] { 0, 1, 3 };
            var baseOffsetMin = new[] { -5, -6, -4 };

            for (int i = 0; i < 3; i++)
            {
                float mx1 = pnlRight.Left + 40 + i * (miniW + 10);
                float my1 = pnlRight.Bottom - 180;

                var miniRect = new SKRect(mx1, my1, mx1 + miniW, my1 + miniH);
                using (var mPaint = new SKPaint { IsAntialias = true, Color = SKColors.White.WithAlpha(12) })
                {
                    canvas.DrawRoundRect(miniRect, 10, 10, mPaint);
                }

                using (var fDay = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 14))
                using (var pDay = new SKPaint { IsAntialias = true, Color = i == 0 ? SKColors.Yellow : SKColors.White })
                {
                    canvas.DrawText(dayNames[i], mx1 + 15, my1 + 30, fDay, pDay);
                }

                int maxDeg = activeCity.Temperature + baseOffsetMax[i];
                int minDeg = activeCity.Temperature + baseOffsetMin[i];

                using (var fDeg = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Bold), 20))
                using (var pDeg1 = new SKPaint { IsAntialias = true, Color = SKColors.White })
                using (var pDeg2 = new SKPaint { IsAntialias = true, Color = new SKColor(0, 184, 212) })
                {
                    canvas.DrawText($"{maxDeg}°", mx1 + 15, my1 + 65, fDeg, pDeg1);
                    canvas.DrawText($"{minDeg}°", mx1 + 15, my1 + 105, fDeg, pDeg2);
                }

                float subIconSize = 45;
                DrawVectorWeatherIcon(canvas, baseConditions[i], mx1 + miniW - subIconSize - 15, my1 + miniH - subIconSize - 15, subIconSize);
            }

            using (var legPaint = new SKPaint { IsAntialias = true, Color = new SKColor(140, 150, 170, 150) })
            using (var legFont = new SKFont(SKTypeface.FromFamilyName("Segoe UI", SKFontStyle.Italic), 12))
            {
                string legText = $"MGM Canli Olcum Verileri - {provinceName.ToUpperInvariant()} Otomatik Odaklamali Wander Slayti (C# RenderEngine v8.5)";
                float lw = MeasureTextWidth(legFont, legText);
                canvas.DrawText(legText, Width / 2f - lw / 2f, Height - 35, legFont, legPaint);
            }
        }

        private (double Lat, double Lon, float Scale) GetZoomTargetForTime(double cycleSec, bool isLocalMode)
        {
            if (isLocalMode)
            {
                return (41.1, 27.2, 1.0f);
            }

            var list = new System.Collections.Generic.List<(string Name, double Start, double End, double Lat, double Lon, float Scale)>
            {
                ("MARMARA BÖLGESİ", 8.0, 24.0, 40.5, 29.0, 2.2f),
                ("EGE BÖLGESİ", 24.0, 40.0, 38.2, 28.0, 2.2f),
                ("AKDENİZ BÖLGESİ", 40.0, 56.0, 37.0, 33.0, 2.0f),
                ("İÇ ANADOLU BÖLGESİ", 56.0, 72.0, 39.2, 33.5, 1.8f),
                ("KARADENİZ BÖLGESİ", 72.0, 88.0, 41.0, 36.5, 1.8f),
                ("DOĞU ANADOLU BÖLGESİ", 88.0, 104.0, 39.5, 42.0, 2.0f),
                ("GÜNEYDOĞU ANADOLU BÖLGESİ", 104.0, 120.0, 37.5, 40.0, 2.2f)
            };

            if (cycleSec < 8.0)
            {
                return (39.0, 35.2, 1.0f);
            }

            int activeIdx = list.FindIndex(r => cycleSec >= r.Start && cycleSec < r.End);
            if (activeIdx == -1) activeIdx = list.Count - 1;

            var active = list[activeIdx];
            
            double prevLat = 39.0, prevLon = 35.2;
            float prevScale = 1.0f;
            if (activeIdx > 0)
            {
                prevLat = list[activeIdx - 1].Lat;
                prevLon = list[activeIdx - 1].Lon;
                prevScale = list[activeIdx - 1].Scale;
            }

            double relTime = cycleSec - active.Start;
            double transitionDuration = 1.8; // 1.8 saniye yumuşak pan-zoom geçişi
            if (relTime < transitionDuration)
            {
                double t = relTime / transitionDuration;
                double smoothT = t * t * (3 - 2 * t);
                
                double lat = prevLat + (active.Lat - prevLat) * smoothT;
                double lon = prevLon + (active.Lon - prevLon) * smoothT;
                float scale = prevScale + (active.Scale - prevScale) * (float)smoothT;
                return (lat, lon, scale);
            }
            else
            {
                return (active.Lat, active.Lon, active.Scale);
            }
        }

        private SKPoint ProjectCoordZoomed(double lat, double lon, bool isLocal, double currentLat, double currentLon, float currentScale)
        {
            var basePoint = ProjectCoord(lat, lon, isLocal);
            if (isLocal) return basePoint;

            var focalCenter = new SKPoint(960, 580);
            var centerProj = ProjectCoord(currentLat, currentLon, false);

            float x = focalCenter.X + (basePoint.X - centerProj.X) * currentScale;
            float y = focalCenter.Y + (basePoint.Y - centerProj.Y) * currentScale;

            return new SKPoint(x, y);
        }

        private SKPoint ProjectCoord(double lat, double lon, bool isLocal)
        {
            if (isLocal)
            {
                // Tekirdağ local projection zoom
                float pctX = (float)((lon - 26.3) / 1.9);
                float x = 280 + pctX * 1360;
                float pctY = (float)((41.6 - lat) / 1.2);
                float y = 260 + pctY * 620;
                return new SKPoint(x, y);
            }
            else
            {
                // Turkey wide projection
                float pctX = (float)((lon - 25.4) / 19.6);
                float x = 260 + pctX * 1400;
                float pctY = (float)((42.3 - lat) / 6.6);
                float y = 280 + pctY * 600;
                return new SKPoint(x, y);
            }
        }

        private System.Collections.Generic.List<(double Lat, double Lon)> GetTurkeyOutline()
        {
            return new System.Collections.Generic.List<(double Lat, double Lon)>
            {
                (41.7, 26.5), (41.0, 27.5), (40.6, 26.2), (38.4, 26.3), (36.5, 29.0),
                (36.8, 30.7), (36.1, 33.5), (36.2, 36.1), (37.0, 37.5), (37.1, 42.5),
                (37.5, 44.3), (39.7, 44.4), (41.3, 41.5), (41.0, 39.7), (41.3, 36.3),
                (42.0, 35.15), (41.4, 31.8), (41.2, 29.0), (41.7, 28.0)
            };
        }

        private System.Collections.Generic.List<(double Lat, double Lon)> GetLocalOutline()
        {
            return new System.Collections.Generic.List<(double Lat, double Lon)>
            {
                (41.5, 27.2), (41.3, 28.0), (41.0, 28.0), (40.6, 27.1), (40.9, 26.8), (41.2, 27.0)
            };
        }

        private static readonly System.Collections.Generic.Dictionary<string, (double Lat, double Lon)> BulletinCoords = new System.Collections.Generic.Dictionary<string, (double Lat, double Lon)>(StringComparer.OrdinalIgnoreCase)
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
            { "Osmaniye", (37.074, 36.247) },
            { "Düzce", (40.841, 31.158) },
            { "Duzce", (40.841, 31.158) }
        };

        private System.Collections.Generic.List<SKPath> LoadSvgPaths(string filePath)
        {
            var list = new System.Collections.Generic.List<SKPath>();
            try
            {
                if (System.IO.File.Exists(filePath))
                {
                    // XML dosyasını pürüzsüzcene yükle
                    var doc = System.Xml.Linq.XDocument.Load(filePath);
                    var paths = doc.Descendants().Where(x => x.Name.LocalName.Equals("path", StringComparison.OrdinalIgnoreCase));
                    foreach (var p in paths)
                    {
                        string? d = p.Attribute("d")?.Value;
                        if (!string.IsNullOrEmpty(d))
                        {
                            try
                            {
                                var skPath = SKPath.ParseSvgPathData(d);
                                if (skPath != null && !skPath.IsEmpty)
                                {
                                    list.Add(skPath);
                                }
                            }
                            catch (Exception exPath)
                            {
                                System.Diagnostics.Debug.WriteLine("SVG path ayrıştırma hatası: " + exPath.Message);
                            }
                        }
                    }
                }
            }
            catch (Exception ex)
            {
                System.Diagnostics.Debug.WriteLine("SVG dosya yükleme hatası: " + ex.Message);
            }
            return list;
        }

        private SKRect CalculateSvgBounds(System.Collections.Generic.List<SKPath> paths)
        {
            if (paths == null || paths.Count == 0) return new SKRect();

            // Önce tüm yolları kapsayan mutlak sınırları bulalım
            SKRect absoluteBounds = new SKRect();
            bool firstAbs = true;
            foreach (var path in paths)
            {
                var bounds = path.Bounds;
                if (bounds.Width == 0 || bounds.Height == 0) continue;
                if (firstAbs)
                {
                    absoluteBounds = bounds;
                    firstAbs = false;
                }
                else
                {
                    absoluteBounds = new SKRect(
                        Math.Min(absoluteBounds.Left, bounds.Left),
                        Math.Min(absoluteBounds.Top, bounds.Top),
                        Math.Max(absoluteBounds.Right, bounds.Right),
                        Math.Max(absoluteBounds.Bottom, bounds.Bottom)
                    );
                }
            }

            // Şimdi ise büyük arka plan veya deniz çerçevesi gibi yolları eleyerek asıl Türkiye kara sınırlarını hesaplayalım
            SKRect total = new SKRect();
            bool first = true;
            foreach (var path in paths)
            {
                var bounds = path.Bounds;
                if (bounds.Width == 0 || bounds.Height == 0) continue;

                // Mutlak genişlik ve yüksekliğin %90'ından fazlasını kaplayan yollar (muhtemelen arka plan dolgusudur) elenir
                if (bounds.Width >= absoluteBounds.Width * 0.90f && bounds.Height >= absoluteBounds.Height * 0.90f)
                {
                    continue;
                }

                if (first)
                {
                    total = bounds;
                    first = false;
                }
                else
                {
                    total = new SKRect(
                        Math.Min(total.Left, bounds.Left),
                        Math.Min(total.Top, bounds.Top),
                        Math.Max(total.Right, bounds.Right),
                        Math.Max(total.Bottom, bounds.Bottom)
                    );
                }
            }

            if (first) return absoluteBounds;
            return total;
        }

        public void ClearVideoFrame()
        {
            VideoFrame = null;
        }

        public void Dispose()
        {
            _canvas?.Dispose();
            _surface?.Dispose();
            _finalBitmap?.Dispose();
            _cachedWeatherMapBitmap?.Dispose();
            if (_cachedWeatherMapSvgPaths != null)
            {
                foreach (var p in _cachedWeatherMapSvgPaths)
                {
                    p.Dispose();
                }
                _cachedWeatherMapSvgPaths = null;
            }
            lock (_cachedCitySceneryBitmaps)
            {
                foreach (var b in _cachedCitySceneryBitmaps.Values)
                {
                    b?.Dispose();
                }
                _cachedCitySceneryBitmaps.Clear();
            }
        }
    }
}
