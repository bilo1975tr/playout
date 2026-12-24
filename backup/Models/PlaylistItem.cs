using System;

namespace BioPlayout.Models
{
    public class PlaylistItem
    {
        public int Id { get; set; }
        public string Title { get; set; } = "";
        public string Path { get; set; } = "";
        public long StartTime { get; set; } = 0; // ms (Trim start)
        public long EndTime { get; set; } = 0;   // ms (Trim end, 0 ise sonuna kadar)
        public string Category { get; set; } = "Genel";
        public string Tags { get; set; } = "";
        public string AudioTrack { get; set; } = "1"; // Default track
        
        // Yeni Planlama Özellikleri
        public DateTime? ScheduledTime { get; set; } // Sabit başlangıç saati
        public TimeSpan? ExpectedDuration { get; set; } // Beklenen süre
        public bool IsContinuous { get; set; } = false; // Süresiz yayın (Sinyal kesilene kadar)
        
        // AI & Metadata Özellikleri
        public TimeSpan Duration { get; set; } = TimeSpan.Zero;
        public bool HasLogo { get; set; } = false;
        public bool HasSubtitles { get; set; } = false;
        public bool IsRecurring { get; set; } = false;
        public string RecurringDays { get; set; } = ""; // "1,3,5" (Pzt, Çar, Cum)
        
        public string Year { get; set; } = "";
        public string Actors { get; set; } = "";
        public string Director { get; set; } = "";
        public string Description { get; set; } = "";
        public string PosterUrl { get; set; } = "";

        // RTÜK Akıllı İşaretler
        public string RtukRating { get; set; } = "Genel"; // "Genel", "7+", "13+", "18+", "Sınırsız" vs veya boş
        public bool RtukViolence { get; set; } = false; // Şiddet / Korku
        public bool RtukSexuality { get; set; } = false; // Cinsellik
        public bool RtukNegative { get; set; } = false; // Olumsuz Örnek
        public bool IsLocked { get; set; } = false; // Kilitli
        public bool IsRtukSpot { get; set; } = false; // RTÜK Kamu Spotu
        public long ResumeTime { get; set; } = 0; // Kaldığı milisaniye (Resume)

        public override string ToString() 
        {
            string timeStr = ScheduledTime.HasValue ? $"[{ScheduledTime.Value:HH:mm:ss}] " : "";
            string durStr = Duration > TimeSpan.Zero ? $" ({Duration:hh\\:mm\\:ss})" : "";
            return $"{timeStr}{Title}{durStr}";
        }
    }
}
