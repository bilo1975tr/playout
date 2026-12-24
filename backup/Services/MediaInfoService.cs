using System;
using System.IO;
using System.Threading.Tasks;
using BioPlayout.Models;

namespace BioPlayout.Services
{
    public class MediaInfoService
    {
        public async Task<TimeSpan> GetDurationAsync(string filePath)
        {
            if (!File.Exists(filePath)) return TimeSpan.Zero;

            return await Task.Run(() =>
            {
                try
                {
                    // TagLib kullanarak dosyanin basindaki metadata bilgisini aninda oku
                    using (var file = TagLib.File.Create(filePath))
                    {
                        if (file.Properties.Duration != TimeSpan.Zero)
                        {
                            return file.Properties.Duration;
                        }
                    }
                }
                catch
                {
                    // Fallback: VLC veya diger yontemler
                }
                return TimeSpan.Zero;
            });
        }
    }
}
