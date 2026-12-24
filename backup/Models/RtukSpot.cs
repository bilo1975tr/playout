using System;

namespace BioPlayout.Models
{
    public class RtukSpot
    {
        public int Id { get; set; }
        public int KanunNo { get; set; }
        public string KanunAdi { get; set; } = "";
        public string KurumAdi { get; set; } = "";
        public string SpotTuru { get; set; } = ""; // e.g. "1 adet TV", "1 adet TV, 1 adet Radyo"
        public string KararTarihi { get; set; } = "";
        public string Konu { get; set; } = "";
        public string DownloadUrl { get; set; } = "";
        public string LocalPath { get; set; } = ""; // Path to the extracted video file(s)
        public bool IsActive { get; set; } = true;
    }
}
