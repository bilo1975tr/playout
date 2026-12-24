using System;

namespace BioPlayout.Models
{
    public class RtukRule
    {
        public int KanunNo { get; set; }
        public int AylikSureDakika { get; set; } = 90; // Default 90 minutes
        public string PrimeTimeBaslangic { get; set; } = "17:00";
        public string PrimeTimeBitis { get; set; } = "22:00";
        public int PrimeTimeSureDakika { get; set; } = 30; // Default 30 minutes in Prime Time
        public string GecerliSaatBaslangic { get; set; } = "08:00";
        public string GecerliSaatBitis { get; set; } = "22:00";

        public override string ToString()
        {
            string name = GetLawName(KanunNo);
            return $"{KanunNo} Sayılı Kanun ({name}) - Aylık: {AylikSureDakika} dk / PT: {PrimeTimeSureDakika} dk";
        }

        private string GetLawName(int lawNo)
        {
            switch (lawNo)
            {
                case 4207: return "Tütün Mamulleri Kontrolü";
                case 6284: return "Ailenin Korunması ve Şiddetin Önlenmesi";
                case 6331: return "İş Sağlığı ve Güvenliği";
                case 5544: return "Mesleki Yeterlilik Kurumu";
                case 2872: return "Çevre Kanunu";
                default: return "Genel Mevzuat";
            }
        }
    }
}
