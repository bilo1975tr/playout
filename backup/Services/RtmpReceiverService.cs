using System;
using System.Collections.Generic;
using System.IO;
using LibVLCSharp.Shared;
using BioPlayout.Models;
using System.Threading.Tasks;

namespace BioPlayout.Services
{
    public class RtmpReceiverService
    {
        private LibVLC _libVLC;
        private List<MediaPlayer> _receivers = new List<MediaPlayer>();
        private AppConfig _config;
        public event Action<string>? OnStreamStarted;
        public event Action<string>? OnStreamStopped;

        public RtmpReceiverService(LibVLC libVLC, AppConfig config)
        {
            _libVLC = libVLC;
            _config = config;
        }

        public void StartAll()
        {
            StopAll();
            foreach (var input in _config.RtmpInputs)
            {
                if (input.Enabled)
                {
                    StartReceiver(input);
                }
            }
        }

        public void StopAll()
        {
            foreach (var player in _receivers)
            {
                player.Stop();
                player.Dispose();
            }
            _receivers.Clear();
        }

        private void StartReceiver(RtmpInputConfig input)
        {
            var player = new MediaPlayer(_libVLC);
            
            // VLC RTMP Receiver URL (Listening mode)
            // Note: This assumes the sender pushes to this address/port
            string url = $"rtmp://0.0.0.0:{input.Port}/{input.StreamKey}";
            var media = new Media(_libVLC, new Uri(url));

            // Kayıt Ayarları
            if (!string.IsNullOrEmpty(input.RecordPath))
            {
                if (!Directory.Exists(input.RecordPath)) Directory.CreateDirectory(input.RecordPath);
                string fileName = $"{input.Name}_{DateTime.Now:yyyyMMdd_HHmmss}.mp4";
                string fullPath = Path.Combine(input.RecordPath, fileName);
                
                // sout ile hem izle hem kaydet (display yerine dummy kullanıyoruz çünkü arka planda çalışacak)
                media.AddOption($":sout=#transcode{{vcodec=h264,acodec=mp3}}:duplicate{{dst=std{{access=file,mux=mp4,dst='{fullPath}'}}}}");
            }

            player.Media = media;
            
            player.Playing += (s, e) => OnStreamStarted?.Invoke(input.Name);
            player.Stopped += (s, e) => OnStreamStopped?.Invoke(input.Name);
            player.EncounteredError += (s, e) => OnStreamStopped?.Invoke($"{input.Name} (Hata)");

            player.Play();
            _receivers.Add(player);
        }
    }
}
