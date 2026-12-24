using System;
using System.Windows.Forms;
using System.IO;
using System.Linq;
using System.Threading.Tasks;
using System.Drawing;
using BioPlayout.Models;
using LibVLCSharp.Shared;

namespace BioPlayout.Forms
{
    public partial class MainForm
    {
        private void LoadToPreview()
        {
            int selIdx = GetPlaylistSelectedIndex();
            PlaylistItem? item = null;
            lock (_playlistItems)
            {
                if (selIdx >= 0 && selIdx < _playlistItems.Count) {
                    item = _playlistItems[selIdx];
                }
            }
            if (item != null) {
                PreviewItem(item);
            }
        }

        private void LoadToPreviewFromLibrary()
        {
            if (lstLibrary.SelectedItem != null) {
                string itemStr = lstLibrary.SelectedItem.ToString()!;
                var item = _dbService.GetAllMedia().FirstOrDefault(m => m.Title == itemStr || $"[{m.Category}] {m.Title}" == itemStr);
                if (item != null) PreviewItem(item);
            }
        }

        private void PreviewItem(PlaylistItem item)
        {
            if (File.Exists(item.Path) || item.Path.Contains("://")) {
                _previewPlayer.Media = new Media(_libVLC, new Uri(item.Path));
                _previewPlayer.Mute = _localPrevVolumeMuted;
                _previewPlayer.Volume = _localPrevVolume;
                // Kullanıcı "tıklayınca oynasın ama play demeden başlamasın" dediği için 
                // Önce oynatıp ilk kareyi alıyoruz sonra duraklatıyoruz.
                _previewPlayer.Play();
                Task.Run(async () => {
                    await Task.Delay(200);
                    this.Invoke(new Action(() => _previewPlayer.Pause()));
                });
                currentSpeedIndex = 0; lblSpeed.Text = "1x";
            }
        }

        private void HandleSpeedChange(object? sender, EventArgs e)
        {
            currentSpeedIndex = (currentSpeedIndex + 1) % speeds.Length;
            float speed = speeds[currentSpeedIndex];
            _previewPlayer.SetRate(speed);
            lblSpeed.Text = $"{speed}x";
        }

        private void StartProgram()
        {
            int count = 0;
            lock (_playlistItems)
            {
                count = _playlistItems.Count;
            }
            if (count == 0) return;
            
            int targetIdx = GetPlaylistSelectedIndex();
            if (targetIdx == -1) targetIdx = 0;
            
            PlayItemAt(targetIdx);
        }

        private void LogPreviousPlaybackIfNeeded()
        {
            if (_isRtukSpotPlaying && _currentRtukSpot != null)
            {
                double duration = (DateTime.Now - _rtukPlayStartTime).TotalSeconds;
                _dbService.InsertAsRunLog(
                    _currentRtukSpot.KurumAdi, 
                    _currentRtukSpot.LocalPath, 
                    $"RTÜK Kamu Spotu (Kanun: {_currentRtukSpot.KanunNo})", 
                    _rtukPlayStartTime, 
                    DateTime.Now, 
                    duration, 
                    "TAMAMLANDI", 
                    "SİSTEM"
                );
                _isRtukSpotPlaying = false;
                _currentRtukSpot = null;
            }
            else if (_currentItem != null && !_isFillerPlaying)
            {
                try
                {
                    long lastPos = _programPlayer.Time;
                    long totalMs = _programPlayer.Length;
                    if (lastPos > 0 && totalMs > 0 && lastPos < totalMs - 2000)
                    {
                        _currentItem.ResumeTime = lastPos;
                    }
                    else
                    {
                        _currentItem.ResumeTime = 0;
                    }
                }
                catch { }
                LogPlayToAsRun(_currentItem, _lastPlayStartTime, DateTime.Now, "TAMAMLANDI");
            }
        }

        private void PlayRtukSpot(RtukSpot spot)
        {
            if (string.IsNullOrEmpty(spot.LocalPath) || !File.Exists(spot.LocalPath))
            {
                AddLog($"HATA: Kamu spotu video dosyası bulunamadı: {spot.LocalPath}");
                PlayFiller();
                return;
            }

            LogPreviousPlaybackIfNeeded();

            _currentItem = null;
            _isFillerPlaying = false;
            _isRtukSpotPlaying = true;
            _currentRtukSpot = spot;
            _rtukPlayStartTime = DateTime.Now;

            _programPlayer.SetVideoFormatCallbacks(VlcVideoFormatCallback, null);
            _programPlayer.SetVideoCallbacks(VlcLockCallback, null, VlcDisplayCallback);
            
            Media media = new Media(_programLibVLC, spot.LocalPath, FromType.FromPath);
            
            string? soutStr = GetSoutString();
            if (!string.IsNullOrEmpty(soutStr)) {
                media.AddOption($":sout={soutStr}");
            }
            media.AddOption(":sout-keep");
            media.AddOption(":no-osd");

            if (_config.AudioNormalization) media.AddOption(":audio-filter=compressor");

            _programPlayer.Media = media;
            _programPlayer.Mute = false;
            _programPlayer.Volume = 100;

            string normSuffix = _config.AudioNormalization ? " - [Ses Kompresörü Aktif]" : "";
            AddLog($"KAMU SPOTU YAYINI BAŞLADI (Kanun: {spot.KanunNo}): {spot.KurumAdi}{normSuffix}");
            
            _programPlayer.Play();
            _lastPlayStartTime = DateTime.Now;
        }

        public void PlayRtukSpotDirectly(RtukSpot spot)
        {
            if (this.InvokeRequired)
            {
                this.Invoke(new Action(() => PlayRtukSpot(spot)));
            }
            else
            {
                PlayRtukSpot(spot);
            }
        }
    }
}
