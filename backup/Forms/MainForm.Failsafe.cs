using System;
using System.Windows.Forms;
using System.Drawing;
using System.IO;
using System.Linq;
using System.Runtime.InteropServices;
using System.Threading.Tasks;
using LibVLCSharp.Shared;

namespace BioPlayout.Forms
{
    public partial class MainForm
    {
        // Failsafe & Dead Air States
        private double _consecutiveSilenceDuration = 0;
        private double _consecutiveBlackDuration = 0;
        private double _consecutiveFreezeDuration = 0;
        private int _lastFrameHash = 0;
        private DateTime _lastVideoAnalysisTime = DateTime.MinValue;
        private bool _isFailsafeActive = false;
        private bool _isPanicActive = false;
        private bool _showEmergencyAlert = false;

        // Secondary Backup Player
        private MediaPlayer? _backupPlayer;

        // Failsafe Controls
        private Button btnPanicBlack = null!;
        private Button btnPanicLoop = null!;
        private Button btnPanicAlert = null!;
        private Button btnPanicRestore = null!;

        private void InitializeFailsafeSystem(Panel parentPanel)
        {
            // Create a gorgeous Emergency Control Panel (Panic Center) in the Action Panel or separate panel
            parentPanel.BackColor = Color.FromArgb(29, 29, 29);
            parentPanel.Padding = new Padding(8);

            Label lblPanicTitle = new Label
            {
                Text = "FAILSAFE & PANIC CONTROL",
                Dock = DockStyle.Top,
                Height = 22,
                Font = new Font("Segoe UI", 9, FontStyle.Bold),
                ForeColor = Color.FromArgb(239, 68, 68), // Red tint
                TextAlign = ContentAlignment.MiddleLeft
            };
            parentPanel.Controls.Add(lblPanicTitle);

            FlowLayoutPanel flpButtons = new FlowLayoutPanel
            {
                Dock = DockStyle.Fill,
                FlowDirection = FlowDirection.TopDown,
                WrapContents = false,
                Padding = new Padding(0, 5, 0, 0),
                BackColor = Color.Transparent
            };

            btnPanicBlack = CreateFailsafeButton("ACİL SİYAH (BLACK SCREEN)", Color.FromArgb(40, 0, 0), Color.Red);
            btnPanicBlack.Click += (s, e) => TriggerPanicBlack();

            btnPanicLoop = CreateFailsafeButton("LOGO + ACİL DÖNGÜ (MUSIC)", Color.FromArgb(70, 40, 0), Color.Orange);
            btnPanicLoop.Click += (s, e) => TriggerPanicLoop();

            btnPanicAlert = CreateFailsafeButton("ACİL DUYURU BANDI (CG)", Color.FromArgb(0, 40, 80), Color.DodgerBlue);
            btnPanicAlert.Click += (s, e) => TriggerPanicAlert();

            btnPanicRestore = CreateFailsafeButton("YAYINI NORMALLEŞTİR (RESTORE)", Color.FromArgb(0, 50, 20), Color.Lime);
            btnPanicRestore.Click += (s, e) => RestoreNormalBroadcast();

            flpButtons.Controls.AddRange(new Control[] { btnPanicBlack, btnPanicLoop, btnPanicAlert, btnPanicRestore });
            parentPanel.Controls.Add(flpButtons);
            parentPanel.Controls.SetChildIndex(lblPanicTitle, 1);

            // Initialize Backup Player
            try
            {
                _backupPlayer = new MediaPlayer(_libVLC);
                _backupPlayer.Mute = true; // Stay in background standby
            }
            catch { }
        }

        private Button CreateFailsafeButton(string text, Color backColor, Color borderColor)
        {
            var btn = new Button
            {
                Text = text,
                Width = 135,
                Height = 35,
                FlatStyle = FlatStyle.Flat,
                BackColor = backColor,
                ForeColor = Color.White,
                Font = new Font("Segoe UI", 8, FontStyle.Bold),
                Margin = new Padding(0, 3, 0, 3),
                Cursor = Cursors.Hand
            };
            btn.FlatAppearance.BorderColor = borderColor;
            btn.FlatAppearance.BorderSize = 1;
            return btn;
        }

        // Dead Air Analyzer (called in callbacks or watchdog timer)
        private void AnalyzeVideoFrameForDeadAir(IntPtr finalBuffer, int width, int height)
        {
            if (finalBuffer == IntPtr.Zero) return;

            int pitch = width * 4;
            bool isAllBlack = true;
            int frameHash = 0;

            unsafe
            {
                byte* ptr = (byte*)finalBuffer.ToPointer();
                if (ptr != null)
                {
                    // Sample 8x8 grid (64 points) across the frame
                    for (int gy = 1; gy <= 8; gy++)
                    {
                        int py = (height / 10) * gy;
                        for (int gx = 1; gx <= 8; gx++)
                        {
                            int px = (width / 10) * gx;
                            int idx = (py * pitch) + (px * 4);

                            byte b = ptr[idx];
                            byte g = ptr[idx + 1];
                            byte r = ptr[idx + 2];

                            // Check if color is above black threshold
                            if (r > 12 || g > 12 || b > 12)
                            {
                                isAllBlack = false;
                            }

                            // Build very simple hash
                            frameHash = (frameHash * 33) + (r ^ g ^ b);
                        }
                    }
                }
            }

            // Update state with precise actual time differences to prevent frame drop calculation skew
            DateTime now = DateTime.UtcNow;
            double elapsed = 0.04; // default fallback if first frame or too long
            if (_lastVideoAnalysisTime != DateTime.MinValue)
            {
                elapsed = (now - _lastVideoAnalysisTime).TotalSeconds;
                if (elapsed > 1.0) elapsed = 1.0; // clamp to avoid massive jumps on resume/startup
            }
            _lastVideoAnalysisTime = now;

            if (isAllBlack)
            {
                _consecutiveBlackDuration += elapsed;
            }
            else
            {
                _consecutiveBlackDuration = 0;
            }

            if (frameHash == _lastFrameHash)
            {
                _consecutiveFreezeDuration += elapsed;
            }
            else
            {
                _consecutiveFreezeDuration = 0;
                _lastFrameHash = frameHash;
            }
        }

        private void AnalyzeAudioForDeadAir(short[] samples, int totalFloats)
        {
            if (samples == null || totalFloats == 0) return;

            double sum = 0;
            for (int i = 0; i < totalFloats; i++)
            {
                float val = samples[i] / 32768.0f;
                sum += val * val;
            }

            double rms = Math.Sqrt(sum / totalFloats);
            if (rms < 0.0005) // extremely quiet
            {
                _consecutiveSilenceDuration += (totalFloats / 96000.0); // 48000Hz stereo samples count estimation
            }
            else
            {
                _consecutiveSilenceDuration = 0;
            }
        }

        // Failsafe Watchdog tick (called once a second inside standard timer)
        private void ProcessDeadAirWatchdog()
        {
            if (_isPanicActive || _isFailsafeActive) return;

            // Log warnings / Take action
            if (_consecutiveBlackDuration >= 30 || _consecutiveFreezeDuration >= 30 || _consecutiveSilenceDuration >= 30)
            {
                TriggerAutomaticFailSafe();
            }
            else if (_consecutiveBlackDuration >= 20 || _consecutiveFreezeDuration >= 20 || _consecutiveSilenceDuration >= 20)
            {
                if (DateTime.Now.Second % 5 == 0) // Log once every 5 seconds
                {
                    AddLog("KRİTİK UYARI: Dead Air Tespit Edildi! 20 saniyeyi aştı. Kurtarma modülü 10 saniye sonra devreye girecek!");
                }
            }
            else if (_consecutiveBlackDuration >= 10 || _consecutiveFreezeDuration >= 10 || _consecutiveSilenceDuration >= 10)
            {
                if (DateTime.Now.Second % 5 == 0)
                {
                    AddLog("UYARI: Sinyal kaybı veya sessizlik tespit edildi (10 saniye). Sistem izleniyor.");
                }
            }
        }

        private void TriggerAutomaticFailSafe()
        {
            _isFailsafeActive = true;
            AddLog("OTOMATİK FAILSAFE DEVREYE GİRDİ! Yayında donma/siyah ekran/sessizlik tespit edildiği için Acil Durum moduna geçiliyor...");

            // Try secondary backup player switch or emergency loop
            Task.Run(() => {
                this.BeginInvoke(new Action(() => {
                    TriggerPanicLoop();
                }));
            });
        }

        // Panic Options Implementation
        private void TriggerPanicBlack()
        {
            _isPanicActive = true;
            AddLog("PANİK BUTONU: ACİL SİYAH ekran yayına verildi!");
            
            try
            {
                _programPlayer?.Stop();
                if (_renderEngine != null)
                {
                    _renderEngine.IsPanicBlackActive = true;
                }
                // We let render engine output black
                _renderEngine?.ClearVideoFrame();
            }
            catch (Exception ex)
            {
                AddLog($"PanicBlack Hatası: {ex.Message}");
            }
        }

        private void TriggerPanicLoop()
        {
            _isPanicActive = true;
            AddLog("PANİK BUTONU: Acil durum logosu ve kurtarma müziği döngüsü başlatıldı!");

            try
            {
                // Find a loop video or play custom backup stream/item
                string emergencyFile = Path.Combine(mediaPath, "Dolgu", "emergency_loop.mp4");
                if (!File.Exists(emergencyFile))
                {
                    // Fallback to any file in Dolgu
                    string dolguDir = Path.Combine(mediaPath, "Dolgu");
                    if (Directory.Exists(dolguDir))
                    {
                        var files = Directory.GetFiles(dolguDir, "*.mp4");
                        if (files.Length > 0) emergencyFile = files[0];
                    }
                }

                if (File.Exists(emergencyFile))
                {
                    PlayEmergencyFile(emergencyFile);
                }
                else
                {
                    AddLog("HATA: Acil durum kurtarma videosu (Dolgu klasöründe) bulunamadı! Siyah ekrana geçiliyor.");
                    TriggerPanicBlack();
                }
            }
            catch (Exception ex)
            {
                AddLog($"PanicLoop Hatası: {ex.Message}");
            }
        }

        private void PlayEmergencyFile(string filePath)
        {
            try
            {
                _programPlayer?.Stop();
                var media = new Media(_libVLC, new Uri(filePath));
                media.AddOption(":vpx-alpha-mode=1");
                media.AddOption(":video-canvas-alpha");
                _programPlayer?.Play(media);
            }
            catch (Exception ex)
            {
                AddLog($"PlayEmergencyFile Hatası: {ex.Message}");
            }
        }

        private void TriggerPanicAlert()
        {
            _showEmergencyAlert = !_showEmergencyAlert;
            AddLog($"PANİK BUTONU: Acil Durum Duyuru Bandı Gösterimi: {_showEmergencyAlert}");
        }

        private void RestoreNormalBroadcast()
        {
            _isPanicActive = false;
            _isFailsafeActive = false;
            _showEmergencyAlert = false;
            _consecutiveBlackDuration = 0;
            _consecutiveFreezeDuration = 0;
            _consecutiveSilenceDuration = 0;
            if (_renderEngine != null)
            {
                _renderEngine.IsPanicBlackActive = false;
            }

            AddLog("YAYIN NORMALLEŞTİRİLDİ: Normal yayın akışına geri dönülüyor...");
            
            // Re-play current playlist item
            PlayCurrentItem();
        }

        private void PlayCurrentItem()
        {
            if (_currentItem == null)
            {
                int count = 0;
                lock (_playlistItems)
                {
                    count = _playlistItems.Count;
                }
                if (count > 0)
                {
                    PlayItemAt(0);
                }
                return;
            }
            int idx = -1;
            int fallbackCount = 0;
            lock (_playlistItems)
            {
                idx = _playlistItems.IndexOf(_currentItem);
                fallbackCount = _playlistItems.Count;
            }
            if (idx >= 0)
            {
                PlayItemAt(idx);
            }
            else if (fallbackCount > 0)
            {
                PlayItemAt(0);
            }
        }

        // Secondary backup player failover
        private void CheckSecondaryBackupChannel()
        {
            if (_programPlayer == null || _backupPlayer == null) return;

            // If primary player encounters a sudden stopped state without user intervention, transfer to backup
            if (_programPlayer.State == VLCState.Error)
            {
                AddLog("YAYIN MOTORU HATASI! Otomatik olarak ikincil yedek motor (Secondary Backup Channel) devreye alınıyor...");
                try
                {
                    // Take current path and transfer to backup
                    if (_currentItem != null)
                    {
                        _backupPlayer.Mute = false;
                        var m = new Media(_libVLC, new Uri(_currentItem.Path));
                        m.AddOption(":vpx-alpha-mode=1");
                        m.AddOption(":video-canvas-alpha");
                        _backupPlayer.Play(m);

                        // Swap references so backup acts as primary temporarily
                        var temp = _programPlayer;
                        _programPlayer = _backupPlayer;
                        _backupPlayer = temp;
                    }
                }
                catch (Exception ex)
                {
                    AddLog($"Yedek Motor Geçiş Hatası: {ex.Message}");
                }
            }
        }
    }
}
