using System;

namespace BioPlayout.Models
{
    public class SeriesSchedule
    {
        public int Id { get; set; }
        public string SeriesName { get; set; } = "";
        public string FolderPath { get; set; } = "";
        public string TargetCategory { get; set; } = "Yerli Dizi";
        public string DaysOfWeek { get; set; } = ""; // e.g. "1,2,5" (Mon, Tue, Fri)
        public TimeSpan PlayTime { get; set; } = TimeSpan.Zero;
        public int LastPlayedEpisode { get; set; } = 0;
    }
}
