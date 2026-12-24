using System;
using System.Collections.Generic;
using Microsoft.Data.Sqlite;
using BioPlayout.Models;
using System.IO;

namespace BioPlayout.Services
{
    public class DatabaseService
    {
        private string _dbPath;
        private static readonly object _lock = new object();

        public DatabaseService(string dbPath)
        {
            _dbPath = dbPath;
            InitializeDatabase();
        }

        private void InitializeDatabase()
        {
            using (var connection = new SqliteConnection($"Data Source={_dbPath}"))
            {
                connection.Open();
                
                // WAL modunu aktif et (Es zamanli okuma/yazma performansi icin)
                var walCommand = connection.CreateCommand();
                walCommand.CommandText = "PRAGMA journal_mode=WAL;";
                walCommand.ExecuteNonQuery();

                var command = connection.CreateCommand();
                command.CommandText = @"
                    CREATE TABLE IF NOT EXISTS Library (
                        Id INTEGER PRIMARY KEY AUTOINCREMENT,
                        Title TEXT,
                        Path TEXT UNIQUE,
                        Category TEXT,
                        Tags TEXT,
                        Duration TEXT,
                        HasLogo INTEGER,
                        HasSubtitles INTEGER,
                        Year TEXT,
                        Director TEXT,
                        Actors TEXT,
                        Description TEXT,
                        PosterUrl TEXT,
                        RtukRating TEXT,
                        RtukViolence INTEGER,
                        RtukSexuality INTEGER,
                        RtukNegative INTEGER
                    );
                    
                    CREATE TABLE IF NOT EXISTS SeriesSchedules (
                        Id INTEGER PRIMARY KEY AUTOINCREMENT,
                        SeriesName TEXT,
                        FolderPath TEXT,
                        TargetCategory TEXT,
                        DaysOfWeek TEXT,
                        PlayTime TEXT,
                        LastPlayedEpisode INTEGER
                    );

                    CREATE TABLE IF NOT EXISTS AsRunLogs (
                        Id INTEGER PRIMARY KEY AUTOINCREMENT,
                        Title TEXT,
                        Path TEXT,
                        Category TEXT,
                        StartTime TEXT,
                        EndTime TEXT,
                        DurationSeconds REAL,
                        Status TEXT,
                        OperatorName TEXT
                    );

                    CREATE TABLE IF NOT EXISTS RtukSpots (
                        Id INTEGER PRIMARY KEY AUTOINCREMENT,
                        KanunNo INTEGER,
                        KanunAdi TEXT,
                        KurumAdi TEXT,
                        SpotTuru TEXT,
                        KararTarihi TEXT,
                        Konu TEXT,
                        DownloadUrl TEXT UNIQUE,
                        LocalPath TEXT,
                        IsActive INTEGER DEFAULT 1
                    );

                    CREATE TABLE IF NOT EXISTS RtukRules (
                        KanunNo INTEGER PRIMARY KEY,
                        AylikSureDakika INTEGER,
                        PrimeTimeBaslangic TEXT,
                        PrimeTimeBitis TEXT,
                        PrimeTimeSureDakika INTEGER,
                        GecerliSaatBaslangic TEXT,
                        GecerliSaatBitis TEXT
                    );
                ";
                command.ExecuteNonQuery();

                // Seed varsayılan RTÜK kanun kuralları (4207 ve 6284)
                var seedCmd = connection.CreateCommand();
                seedCmd.CommandText = @"
                    INSERT OR IGNORE INTO RtukRules (KanunNo, AylikSureDakika, PrimeTimeBaslangic, PrimeTimeBitis, PrimeTimeSureDakika, GecerliSaatBaslangic, GecerliSaatBitis)
                    VALUES 
                    (4207, 90, '17:00', '22:00', 30, '08:00', '22:00'),
                    (6284, 90, '17:00', '22:00', 30, '08:00', '22:00');
                ";
                seedCmd.ExecuteNonQuery();

                // Geriye dönük uyumluluk için sütun ekleme kontrolü (Eski DB'ler çökmesin diye)
                string[] columns = { 
                    "RtukRating TEXT", 
                    "RtukViolence INTEGER DEFAULT 0", 
                    "RtukSexuality INTEGER DEFAULT 0", 
                    "RtukNegative INTEGER DEFAULT 0" 
                };
                foreach (var col in columns)
                {
                    try
                    {
                        var alterCmd = connection.CreateCommand();
                        alterCmd.CommandText = $"ALTER TABLE Library ADD COLUMN {col};";
                        alterCmd.ExecuteNonQuery();
                    }
                    catch { /* Sütun zaten varsa hata fırlatabilir, yoksay */ }
                }
            }
        }

        public void AddOrUpdateMedia(PlaylistItem item)
        {
            lock (_lock)
            {
                using (var connection = new SqliteConnection($"Data Source={_dbPath}"))
                {
                    connection.Open();
                    var command = connection.CreateCommand();
                    command.CommandText = @"
                        INSERT INTO Library (Title, Path, Category, Tags, Duration, HasLogo, HasSubtitles, Year, Director, Actors, Description, PosterUrl, RtukRating, RtukViolence, RtukSexuality, RtukNegative)
                        VALUES ($title, $path, $category, $tags, $duration, $hasLogo, $hasSubtitles, $year, $director, $actors, $description, $posterUrl, $rtukRating, $rtukViolence, $rtukSexuality, $rtukNegative)
                        ON CONFLICT(Path) DO UPDATE SET
                            Title = $title,
                            Category = $category,
                            Tags = $tags,
                            Duration = $duration,
                            HasLogo = $hasLogo,
                            HasSubtitles = $hasSubtitles,
                            Year = $year,
                            Director = $director,
                            Actors = $actors,
                            Description = $description,
                            PosterUrl = $posterUrl,
                            RtukRating = $rtukRating,
                            RtukViolence = $rtukViolence,
                            RtukSexuality = $rtukSexuality,
                            RtukNegative = $rtukNegative;
                    ";
                    command.Parameters.AddWithValue("$title", item.Title);
                    command.Parameters.AddWithValue("$path", item.Path);
                    command.Parameters.AddWithValue("$category", item.Category);
                    command.Parameters.AddWithValue("$tags", item.Tags ?? "");
                    command.Parameters.AddWithValue("$duration", item.Duration.ToString());
                    command.Parameters.AddWithValue("$hasLogo", item.HasLogo ? 1 : 0);
                    command.Parameters.AddWithValue("$hasSubtitles", item.HasSubtitles ? 1 : 0);
                    command.Parameters.AddWithValue("$year", item.Year ?? "");
                    command.Parameters.AddWithValue("$director", item.Director ?? "");
                    command.Parameters.AddWithValue("$actors", item.Actors ?? "");
                    command.Parameters.AddWithValue("$description", item.Description ?? "");
                    command.Parameters.AddWithValue("$posterUrl", item.PosterUrl ?? "");
                    command.Parameters.AddWithValue("$rtukRating", item.RtukRating ?? "Genel");
                    command.Parameters.AddWithValue("$rtukViolence", item.RtukViolence ? 1 : 0);
                    command.Parameters.AddWithValue("$rtukSexuality", item.RtukSexuality ? 1 : 0);
                    command.Parameters.AddWithValue("$rtukNegative", item.RtukNegative ? 1 : 0);
                    command.ExecuteNonQuery();
                }
            }
        }

        public List<PlaylistItem> GetAllMedia(string category = "TÜMÜ")
        {
            lock (_lock)
            {
                var list = new List<PlaylistItem>();
                using (var connection = new SqliteConnection($"Data Source={_dbPath}"))
                {
                    connection.Open();
                    var command = connection.CreateCommand();
                    string queryBase = "SELECT Id, Title, Path, Category, Tags, Duration, HasLogo, HasSubtitles, Year, Director, Actors, Description, PosterUrl, RtukRating, RtukViolence, RtukSexuality, RtukNegative FROM Library";
                    
                    if (category == "TÜMÜ")
                        command.CommandText = queryBase;
                    else
                    {
                        command.CommandText = queryBase + " WHERE Category = $cat";
                        command.Parameters.AddWithValue("$cat", category);
                    }

                    using (var reader = command.ExecuteReader())
                    {
                        while (reader.Read())
                        {
                            list.Add(new PlaylistItem
                            {
                                Id = reader.GetInt32(0),
                                Title = reader.GetString(1),
                                Path = reader.GetString(2),
                                Category = reader.GetString(3),
                                Tags = reader.GetString(4),
                                Duration = TimeSpan.Parse(reader.GetString(5)),
                                HasLogo = reader.GetInt32(6) == 1,
                                HasSubtitles = reader.GetInt32(7) == 1,
                                Year = reader.GetString(8),
                                Director = reader.GetString(9),
                                Actors = reader.GetString(10),
                                Description = reader.GetString(11),
                                PosterUrl = reader.GetString(12),
                                RtukRating = reader.IsDBNull(13) ? "Genel" : reader.GetString(13),
                                RtukViolence = !reader.IsDBNull(14) && reader.GetInt32(14) == 1,
                                RtukSexuality = !reader.IsDBNull(15) && reader.GetInt32(15) == 1,
                                RtukNegative = !reader.IsDBNull(16) && reader.GetInt32(16) == 1
                            });
                        }
                    }
                }
                return list;
            }
        }

        public void DeleteMedia(int id)
        {
            lock (_lock)
            {
                using (var connection = new SqliteConnection($"Data Source={_dbPath}"))
                {
                    connection.Open();
                    var command = connection.CreateCommand();
                    command.CommandText = "DELETE FROM Library WHERE Id = $id";
                    command.Parameters.AddWithValue("$id", id);
                    command.ExecuteNonQuery();
                }
            }
        }
        public void SaveSeriesSchedule(SeriesSchedule schedule)
        {
            lock (_lock)
            {
                using (var connection = new SqliteConnection($"Data Source={_dbPath}"))
                {
                    connection.Open();
                    var command = connection.CreateCommand();
                    if (schedule.Id == 0)
                    {
                        command.CommandText = @"
                            INSERT INTO SeriesSchedules (SeriesName, FolderPath, TargetCategory, DaysOfWeek, PlayTime, LastPlayedEpisode)
                            VALUES ($name, $folder, $cat, $days, $time, $lastEp)
                        ";
                    }
                    else
                    {
                        command.CommandText = @"
                            UPDATE SeriesSchedules SET 
                                SeriesName = $name, 
                                FolderPath = $folder, 
                                TargetCategory = $cat, 
                                DaysOfWeek = $days, 
                                PlayTime = $time, 
                                LastPlayedEpisode = $lastEp
                            WHERE Id = $id
                        ";
                        command.Parameters.AddWithValue("$id", schedule.Id);
                    }

                    command.Parameters.AddWithValue("$name", schedule.SeriesName ?? "");
                    command.Parameters.AddWithValue("$folder", schedule.FolderPath ?? "");
                    command.Parameters.AddWithValue("$cat", schedule.TargetCategory ?? "Yerli Dizi");
                    command.Parameters.AddWithValue("$days", schedule.DaysOfWeek ?? "");
                    command.Parameters.AddWithValue("$time", schedule.PlayTime.ToString());
                    command.Parameters.AddWithValue("$lastEp", schedule.LastPlayedEpisode);
                    
                    command.ExecuteNonQuery();
                }
            }
        }

        public List<SeriesSchedule> GetAllSeriesSchedules()
        {
            lock (_lock)
            {
                var list = new List<SeriesSchedule>();
                using (var connection = new SqliteConnection($"Data Source={_dbPath}"))
                {
                    connection.Open();
                    var command = connection.CreateCommand();
                    command.CommandText = "SELECT Id, SeriesName, FolderPath, TargetCategory, DaysOfWeek, PlayTime, LastPlayedEpisode FROM SeriesSchedules";

                    using (var reader = command.ExecuteReader())
                    {
                        while (reader.Read())
                        {
                            list.Add(new SeriesSchedule
                            {
                                Id = reader.GetInt32(0),
                                SeriesName = reader.GetString(1),
                                FolderPath = reader.GetString(2),
                                TargetCategory = reader.GetString(3),
                                DaysOfWeek = reader.GetString(4),
                                PlayTime = TimeSpan.Parse(reader.GetString(5)),
                                LastPlayedEpisode = reader.GetInt32(6)
                            });
                        }
                    }
                }
                return list;
            }
        }

        public void DeleteSeriesSchedule(int id)
        {
            lock (_lock)
            {
                using (var connection = new SqliteConnection($"Data Source={_dbPath}"))
                {
                    connection.Open();
                    var command = connection.CreateCommand();
                    command.CommandText = "DELETE FROM SeriesSchedules WHERE Id = $id";
                    command.Parameters.AddWithValue("$id", id);
                    command.ExecuteNonQuery();
                }
            }
        }

        public void InsertAsRunLog(string title, string path, string category, DateTime startTime, DateTime endTime, double durationSeconds, string status, string operatorName)
        {
            lock (_lock)
            {
                try
                {
                    using (var connection = new SqliteConnection($"Data Source={_dbPath}"))
                    {
                        connection.Open();
                        var command = connection.CreateCommand();
                        command.CommandText = @"
                            INSERT INTO AsRunLogs (Title, Path, Category, StartTime, EndTime, DurationSeconds, Status, OperatorName)
                            VALUES ($title, $path, $category, $start, $end, $dur, $status, $operator)
                        ";
                        command.Parameters.AddWithValue("$title", title ?? "");
                        command.Parameters.AddWithValue("$path", path ?? "");
                        command.Parameters.AddWithValue("$category", category ?? "");
                        command.Parameters.AddWithValue("$start", startTime.ToString("yyyy-MM-dd HH:mm:ss"));
                        command.Parameters.AddWithValue("$end", endTime.ToString("yyyy-MM-dd HH:mm:ss"));
                        command.Parameters.AddWithValue("$dur", durationSeconds);
                        command.Parameters.AddWithValue("$status", status ?? "");
                        command.Parameters.AddWithValue("$operator", operatorName ?? "");
                        command.ExecuteNonQuery();
                    }
                }
                catch { }
            }
        }

        public List<Dictionary<string, object>> GetAsRunLogs()
        {
            lock (_lock)
            {
                var list = new List<Dictionary<string, object>>();
                try
                {
                    using (var connection = new SqliteConnection($"Data Source={_dbPath}"))
                    {
                        connection.Open();
                        var command = connection.CreateCommand();
                        command.CommandText = "SELECT Id, Title, Path, Category, StartTime, EndTime, DurationSeconds, Status, OperatorName FROM AsRunLogs ORDER BY Id DESC LIMIT 1000";

                        using (var reader = command.ExecuteReader())
                        {
                            while (reader.Read())
                            {
                                var row = new Dictionary<string, object>
                                {
                                    { "Id", reader.GetInt32(0) },
                                    { "Title", reader.IsDBNull(1) ? "" : reader.GetString(1) },
                                    { "Path", reader.IsDBNull(2) ? "" : reader.GetString(2) },
                                    { "Category", reader.IsDBNull(3) ? "" : reader.GetString(3) },
                                    { "StartTime", reader.IsDBNull(4) ? "" : reader.GetString(4) },
                                    { "EndTime", reader.IsDBNull(5) ? "" : reader.GetString(5) },
                                    { "DurationSeconds", reader.IsDBNull(6) ? 0.0 : reader.GetDouble(6) },
                                    { "Status", reader.IsDBNull(7) ? "" : reader.GetString(7) },
                                    { "OperatorName", reader.IsDBNull(8) ? "" : reader.GetString(8) }
                                };
                                list.Add(row);
                            }
                        }
                    }
                }
                catch { }
                return list;
            }
        }

        public void AddOrUpdateRtukSpot(RtukSpot spot)
        {
            lock (_lock)
            {
                using (var connection = new SqliteConnection($"Data Source={_dbPath}"))
                {
                    connection.Open();
                    var command = connection.CreateCommand();
                    command.CommandText = @"
                        INSERT INTO RtukSpots (KanunNo, KanunAdi, KurumAdi, SpotTuru, KararTarihi, Konu, DownloadUrl, LocalPath, IsActive)
                        VALUES ($kanunNo, $kanunAdi, $kurumAdi, $spotTuru, $kararTarihi, $konu, $downloadUrl, $localPath, $isActive)
                        ON CONFLICT(DownloadUrl) DO UPDATE SET
                            KanunNo = $kanunNo,
                            KanunAdi = $kanunAdi,
                            KurumAdi = $kurumAdi,
                            SpotTuru = $spotTuru,
                            KararTarihi = $kararTarihi,
                            Konu = $konu,
                            LocalPath = CASE WHEN LocalPath IS NULL OR LocalPath = '' THEN $localPath ELSE LocalPath END,
                            IsActive = $isActive;
                    ";
                    command.Parameters.AddWithValue("$kanunNo", spot.KanunNo);
                    command.Parameters.AddWithValue("$kanunAdi", spot.KanunAdi ?? "");
                    command.Parameters.AddWithValue("$kurumAdi", spot.KurumAdi ?? "");
                    command.Parameters.AddWithValue("$spotTuru", spot.SpotTuru ?? "");
                    command.Parameters.AddWithValue("$kararTarihi", spot.KararTarihi ?? "");
                    command.Parameters.AddWithValue("$konu", spot.Konu ?? "");
                    command.Parameters.AddWithValue("$downloadUrl", spot.DownloadUrl ?? "");
                    command.Parameters.AddWithValue("$localPath", spot.LocalPath ?? "");
                    command.Parameters.AddWithValue("$isActive", spot.IsActive ? 1 : 0);
                    command.ExecuteNonQuery();
                }
            }
        }

        public List<RtukSpot> GetAllRtukSpots()
        {
            lock (_lock)
            {
                var list = new List<RtukSpot>();
                using (var connection = new SqliteConnection($"Data Source={_dbPath}"))
                {
                    connection.Open();
                    var command = connection.CreateCommand();
                    command.CommandText = "SELECT Id, KanunNo, KanunAdi, KurumAdi, SpotTuru, KararTarihi, Konu, DownloadUrl, LocalPath, IsActive FROM RtukSpots";
                    using (var reader = command.ExecuteReader())
                    {
                        while (reader.Read())
                        {
                            list.Add(new RtukSpot
                            {
                                Id = reader.GetInt32(0),
                                KanunNo = reader.GetInt32(1),
                                KanunAdi = reader.GetString(2),
                                KurumAdi = reader.GetString(3),
                                SpotTuru = reader.GetString(4),
                                KararTarihi = reader.GetString(5),
                                Konu = reader.GetString(6),
                                DownloadUrl = reader.GetString(7),
                                LocalPath = reader.IsDBNull(8) ? "" : reader.GetString(8),
                                IsActive = reader.GetInt32(9) == 1
                            });
                        }
                    }
                }
                return list;
            }
        }

        public void DeleteRtukSpot(int id)
        {
            lock (_lock)
            {
                using (var connection = new SqliteConnection($"Data Source={_dbPath}"))
                {
                    connection.Open();
                    var command = connection.CreateCommand();
                    command.CommandText = "DELETE FROM RtukSpots WHERE Id = $id";
                    command.Parameters.AddWithValue("$id", id);
                    command.ExecuteNonQuery();
                }
            }
        }

        public void SaveRtukRule(RtukRule rule)
        {
            lock (_lock)
            {
                using (var connection = new SqliteConnection($"Data Source={_dbPath}"))
                {
                    connection.Open();
                    var command = connection.CreateCommand();
                    command.CommandText = @"
                        INSERT INTO RtukRules (KanunNo, AylikSureDakika, PrimeTimeBaslangic, PrimeTimeBitis, PrimeTimeSureDakika, GecerliSaatBaslangic, GecerliSaatBitis)
                        VALUES ($kanunNo, $aylikSure, $ptBas, $ptBit, $ptSure, $gecBas, $gecBit)
                        ON CONFLICT(KanunNo) DO UPDATE SET
                            AylikSureDakika = $aylikSure,
                            PrimeTimeBaslangic = $ptBas,
                            PrimeTimeBitis = $ptBit,
                            PrimeTimeSureDakika = $ptSure,
                            GecerliSaatBaslangic = $gecBas,
                            GecerliSaatBitis = $gecBit;
                    ";
                    command.Parameters.AddWithValue("$kanunNo", rule.KanunNo);
                    command.Parameters.AddWithValue("$aylikSure", rule.AylikSureDakika);
                    command.Parameters.AddWithValue("$ptBas", rule.PrimeTimeBaslangic ?? "17:00");
                    command.Parameters.AddWithValue("$ptBit", rule.PrimeTimeBitis ?? "22:00");
                    command.Parameters.AddWithValue("$ptSure", rule.PrimeTimeSureDakika);
                    command.Parameters.AddWithValue("$gecBas", rule.GecerliSaatBaslangic ?? "08:00");
                    command.Parameters.AddWithValue("$gecBit", rule.GecerliSaatBitis ?? "22:00");
                    command.ExecuteNonQuery();
                }
            }
        }

        public List<RtukRule> GetAllRtukRules()
        {
            lock (_lock)
            {
                var list = new List<RtukRule>();
                using (var connection = new SqliteConnection($"Data Source={_dbPath}"))
                {
                    connection.Open();
                    var command = connection.CreateCommand();
                    command.CommandText = "SELECT KanunNo, AylikSureDakika, PrimeTimeBaslangic, PrimeTimeBitis, PrimeTimeSureDakika, GecerliSaatBaslangic, GecerliSaatBitis FROM RtukRules";
                    using (var reader = command.ExecuteReader())
                    {
                        while (reader.Read())
                        {
                            list.Add(new RtukRule
                            {
                                KanunNo = reader.GetInt32(0),
                                AylikSureDakika = reader.GetInt32(1),
                                PrimeTimeBaslangic = reader.GetString(2),
                                PrimeTimeBitis = reader.GetString(3),
                                PrimeTimeSureDakika = reader.GetInt32(4),
                                GecerliSaatBaslangic = reader.GetString(5),
                                GecerliSaatBitis = reader.GetString(6)
                            });
                        }
                    }
                }
                return list;
            }
        }

        public double GetRtukPlaySecondsThisMonth(int kanunNo)
        {
            lock (_lock)
            {
                double seconds = 0;
                try
                {
                    using (var connection = new SqliteConnection($"Data Source={_dbPath}"))
                    {
                        connection.Open();
                        var command = connection.CreateCommand();
                        command.CommandText = "SELECT SUM(DurationSeconds) FROM AsRunLogs WHERE Category = $category AND StartTime >= $startOfMonth";
                        command.Parameters.AddWithValue("$category", $"RTÜK Kamu Spotu (Kanun: {kanunNo})");
                        command.Parameters.AddWithValue("$startOfMonth", DateTime.Now.ToString("yyyy-MM-01 00:00:00"));
                        var val = command.ExecuteScalar();
                        if (val != null && val != DBNull.Value)
                        {
                            seconds = Convert.ToDouble(val);
                        }
                    }
                }
                catch { }
                return seconds;
            }
        }

        public double GetRtukPrimeTimePlaySecondsThisMonth(int kanunNo, string ptBas, string ptBit)
        {
            lock (_lock)
            {
                double seconds = 0;
                try
                {
                    using (var connection = new SqliteConnection($"Data Source={_dbPath}"))
                    {
                        connection.Open();
                        var command = connection.CreateCommand();
                        // Saat aralığını kontrol etmek için SQLite time() fonksiyonunu kullanalım
                        command.CommandText = @"
                            SELECT SUM(DurationSeconds) 
                            FROM AsRunLogs 
                            WHERE Category = $category 
                              AND StartTime >= $startOfMonth
                              AND time(StartTime) >= time($ptBas)
                              AND time(StartTime) <= time($ptBit)
                        ";
                        command.Parameters.AddWithValue("$category", $"RTÜK Kamu Spotu (Kanun: {kanunNo})");
                        command.Parameters.AddWithValue("$startOfMonth", DateTime.Now.ToString("yyyy-MM-01 00:00:00"));
                        command.Parameters.AddWithValue("$ptBas", ptBas);
                        command.Parameters.AddWithValue("$ptBit", ptBit);
                        var val = command.ExecuteScalar();
                        if (val != null && val != DBNull.Value)
                        {
                            seconds = Convert.ToDouble(val);
                        }
                    }
                }
                catch { }
                return seconds;
            }
        }
    }
}
