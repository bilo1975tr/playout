using System;
using System.Windows.Forms;
using System.Drawing;
using System.Diagnostics;
using System.IO;
using System.Linq;
using System.Net.NetworkInformation;
using LibVLCSharp.Shared;
using BioPlayout.Models;

namespace BioPlayout.Forms
{
    public partial class MainForm
    {
        // Health UI Controls
        private Panel pnlHealthDashboard = null!;
        private System.Windows.Forms.Timer tmrHealthUpdater = null!;
        private ToolTip healthToolTip = null!;

        // Health Indicators
        private Label lblCpuStatus = null!;
        private Label lblRamStatus = null!;
        private Label lblDiskStatus = null!;
        private Label lblVlcStatus = null!;
        private Label lblNdiStatus = null!;
        private Label lblCgStatus = null!;
        private Label lblNextMediaStatus = null!;
        private Label lblAudioStatus = null!;
        private Label lblNetStatus = null!;

        // CPU Usage Tracking Fields (to prevent Thread.Sleep on the UI thread)
        private TimeSpan _lastCpuTime = TimeSpan.Zero;
        private DateTime _lastCpuCheckTime = DateTime.MinValue;

        private void InitializeHealthMonitor(Panel parentPanel)
        {
            // Initialize ToolTip
            healthToolTip = new ToolTip
            {
                AutomaticDelay = 150,
                AutoPopDelay = 15000,
                InitialDelay = 150,
                ReshowDelay = 100,
                ShowAlways = true,
                ToolTipIcon = ToolTipIcon.Info
            };

            // Build the Dashboard UI
            pnlHealthDashboard = new Panel
            {
                Dock = DockStyle.Fill,
                BackColor = Color.FromArgb(29, 29, 29),
                Padding = new Padding(8)
            };

            Label lblHealthTitle = new Label
            {
                Text = "BROADCAST HEALTH MONITOR",
                Dock = DockStyle.Top,
                Height = 20,
                Font = new Font("Segoe UI", 9, FontStyle.Bold),
                ForeColor = Color.FromArgb(170, 170, 170),
                TextAlign = ContentAlignment.MiddleLeft
            };
            pnlHealthDashboard.Controls.Add(lblHealthTitle);

            // Grid for Health Items (3x3 Bento Cards)
            TableLayoutPanel tlpHealthGrid = new TableLayoutPanel
            {
                Dock = DockStyle.Fill,
                RowCount = 3,
                ColumnCount = 3,
                Padding = new Padding(0, 5, 0, 0),
                BackColor = Color.Transparent
            };

            for (int i = 0; i < 3; i++)
            {
                tlpHealthGrid.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 33.33F));
                tlpHealthGrid.RowStyles.Add(new RowStyle(SizeType.Percent, 33.33F));
            }

            // Create individual health monitor widgets with tooltip titles and descriptions
            lblCpuStatus = CreateHealthCard("⚙️", "CPU Kullanımı", "0.0%", "Uygulamanın anlık işlemci kullanımını gösterir. Sağlıklı bir yayın akışı için %80'in altında olması önerilir.");
            lblRamStatus = CreateHealthCard("🧠", "Bellek (RAM) Kullanımı", "0 MB", "Uygulamanın fiziksel bellek tüketimini gösterir. Sürekli artış yayın performansını etkileyebilir.");
            lblDiskStatus = CreateHealthCard("🖴", "Disk Durumu", "0 GB Boş", "Yayın videolarının ve log verilerinin saklandığı disk bölümündeki kullanılabilir boş alanı gösterir.");
            lblVlcStatus = CreateHealthCard("🎬", "VLC Motoru Durumu", "HAZIR", "VLC oynatıcısının güncel durumunu gösterir. Oynatılıyor, Hazır, Hata gibi yayın akış durumlarını bildirir.");
            lblNdiStatus = CreateHealthCard("📡", "NDI Çıkış Durumu", "PASİF", "NDI ağ üzerinden canlı yayın çıkış sinyalinin aktif veya pasif olduğunu belirtir.");
            lblCgStatus = CreateHealthCard("🎨", "Overlay (CG) Grafik Motoru", "AKTİF", "Logo, hava durumu, az sonra bandı ve dinamik grafiklerin ekrana bindirildiği SkiaSharp grafik motorunun durumunu gösterir.");
            lblNextMediaStatus = CreateHealthCard("⏭️", "Sonraki Medya Durumu", "TAMAM", "Playlist'teki bir sonraki medyanın varlığını ve erişilebilirliğini kontrol eder.");
            lblAudioStatus = CreateHealthCard("🔊", "Yayın Ses Sinyali Durumu", "NORMAL", "Yayın ses çıkış sinyalini izler. Monitör sesinin kapalı olması veya uzun süreli sessizlik durumunda sizi uyarır.");
            lblNetStatus = CreateHealthCard("🌐", "Ağ Bağlantı Durumu", "NORMAL", "Sunucunun yerel ağ ve genel internet bağlantısının durumunu denetler.");

            tlpHealthGrid.Controls.Add(lblCpuStatus, 0, 0);
            tlpHealthGrid.Controls.Add(lblRamStatus, 1, 0);
            tlpHealthGrid.Controls.Add(lblDiskStatus, 2, 0);

            tlpHealthGrid.Controls.Add(lblVlcStatus, 0, 1);
            tlpHealthGrid.Controls.Add(lblNdiStatus, 1, 1);
            tlpHealthGrid.Controls.Add(lblCgStatus, 2, 1);

            tlpHealthGrid.Controls.Add(lblNextMediaStatus, 0, 2);
            tlpHealthGrid.Controls.Add(lblAudioStatus, 1, 2);
            tlpHealthGrid.Controls.Add(lblNetStatus, 2, 2);

            pnlHealthDashboard.Controls.Add(tlpHealthGrid);
            pnlHealthDashboard.Controls.SetChildIndex(lblHealthTitle, 1); // keep title on top

            parentPanel.Controls.Add(pnlHealthDashboard);

            // Register background update timer
            tmrHealthUpdater = new System.Windows.Forms.Timer { Interval = 2000 }; // 2 seconds
            tmrHealthUpdater.Tick += (s, e) => UpdateHealthStatus();
            tmrHealthUpdater.Start();
        }

        private Label CreateHealthCard(string icon, string title, string initialValue, string description)
        {
            var card = new Label
            {
                Dock = DockStyle.Fill,
                BackColor = Color.FromArgb(20, 20, 20),
                ForeColor = Color.FromArgb(234, 234, 234),
                Font = new Font("Segoe UI", 10.0f, FontStyle.Bold),
                TextAlign = ContentAlignment.MiddleCenter,
                BorderStyle = BorderStyle.None,
                Margin = new Padding(3),
                Text = $"{icon}  {initialValue}"
            };

            // Register tooltip for hovering description
            healthToolTip.SetToolTip(card, description);

            // Hover effects
            card.MouseEnter += (s, e) =>
            {
                card.BackColor = Color.FromArgb(32, 32, 32);
                healthToolTip.ToolTipTitle = title;
            };
            card.MouseLeave += (s, e) =>
            {
                card.BackColor = Color.FromArgb(20, 20, 20);
            };

            // Paint border-like background by catching Paint event
            card.Paint += (s, e) =>
            {
                using (var pen = new Pen(Color.FromArgb(42, 42, 42), 1))
                {
                    e.Graphics.DrawRectangle(pen, 0, 0, card.Width - 1, card.Height - 1);
                }
            };

            return card;
        }

        private void UpdateHealthStatus()
        {
            if (this.IsDisposed) return;

            // 1. CPU Usage
            double cpu = GetCpuUsageEstimate();
            UpdateCardState(lblCpuStatus, "⚙️", $"{cpu:F1}%", cpu > 40 ? (cpu > 75 ? Color.Red : Color.Orange) : Color.Lime);

            // 2. RAM Usage
            double ramMb = Process.GetCurrentProcess().WorkingSet64 / 1024.0 / 1024.0;
            UpdateCardState(lblRamStatus, "🧠", $"{ramMb:F1} MB", ramMb > 400 ? (ramMb > 800 ? Color.Red : Color.Orange) : Color.Lime);

            // 3. Disk Status
            string diskStr = "N/A";
            Color diskColor = Color.Lime;
            try
            {
                var drive = new DriveInfo(Path.GetPathRoot(mediaPath) ?? "C:\\");
                double freeGb = drive.AvailableFreeSpace / 1024.0 / 1024.0 / 1024.0;
                diskStr = $"{freeGb:F1} GB";
                if (freeGb < 5.0) diskColor = Color.Red;
                else if (freeGb < 20.0) diskColor = Color.Orange;
            }
            catch { }
            UpdateCardState(lblDiskStatus, "🖴", diskStr, diskColor);

            // 4. VLC Motoru (Türkçe Durum Çevirileri)
            string vlcStr = "HAZIR";
            Color vlcColor = Color.Lime;
            if (_programPlayer != null)
            {
                var state = _programPlayer.State;
                switch (state)
                {
                    case VLCState.NothingSpecial:
                        vlcStr = "HAZIR";
                        break;
                    case VLCState.Opening:
                        vlcStr = "AÇILIYOR";
                        break;
                    case VLCState.Buffering:
                        vlcStr = "YÜKLENİYOR";
                        break;
                    case VLCState.Playing:
                        vlcStr = "YAYINDA";
                        break;
                    case VLCState.Paused:
                        vlcStr = "DURAKLATILDI";
                        break;
                    case VLCState.Stopped:
                        vlcStr = "DURDURULDU";
                        vlcColor = Color.Orange;
                        break;
                    case VLCState.Ended:
                        vlcStr = "BİTTİ";
                        break;
                    case VLCState.Error:
                        vlcStr = "HATA";
                        vlcColor = Color.Red;
                        break;
                    default:
                        vlcStr = "HAZIR";
                        break;
                }
            }
            UpdateCardState(lblVlcStatus, "🎬", vlcStr, vlcColor);

            // 5. NDI Çıkış
            string ndiStr = _config.NdiEnabled ? "AKTİF" : "PASİF";
            Color ndiColor = _config.NdiEnabled ? Color.Lime : Color.FromArgb(120, 120, 120);
            UpdateCardState(lblNdiStatus, "📡", ndiStr, ndiColor);

            // 6. Overlay (CG) Motoru
            string cgStr = _renderEngine != null ? "AKTİF" : "HAZIR";
            Color cgColor = _renderEngine != null ? Color.Lime : Color.Orange;
            UpdateCardState(lblCgStatus, "🎨", cgStr, cgColor);

            // 7. Sonraki Medya Dosyası
            string nextStr = "YOK";
            Color nextColor = Color.Lime;
            int selIdx = GetPlaylistSelectedIndex();
            int nextIdx = selIdx + 1;
            PlaylistItem? item = null;
            lock (_playlistItems)
            {
                if (nextIdx >= 0 && nextIdx < _playlistItems.Count)
                {
                    item = _playlistItems[nextIdx];
                }
            }
            if (item != null)
            {
                bool isLiveOrUrl = item.Category == "CANLI" || item.Path.Contains("://");
                bool exists = isLiveOrUrl || File.Exists(item.Path);
                nextStr = exists ? "TAMAM" : "EKSİK ⚠️";
                nextColor = exists ? Color.Lime : Color.Red;
            }
            UpdateCardState(lblNextMediaStatus, "⏭️", nextStr, nextColor);

            // 8. Ses Sinyali (Silence or Mute or Normal)
            string audioStr = "NORMAL";
            Color audioColor = Color.Lime;
            if (_localPgmVolumeMuted)
            {
                audioStr = "SESSİZ";
                audioColor = Color.Orange;
            }
            else if (_consecutiveSilenceDuration > 5)
            {
                audioStr = "SESSİZLİK ⚠️";
                audioColor = Color.Red;
            }
            UpdateCardState(lblAudioStatus, "🔊", audioStr, audioColor);

            // 9. Ağ Bağlantısı
            bool netOk = NetworkInterface.GetIsNetworkAvailable();
            string netStr = netOk ? "BAĞLI" : "KOPUK";
            Color netColor = netOk ? Color.Lime : Color.Red;
            UpdateCardState(lblNetStatus, "🌐", netStr, netColor);
        }

        private void UpdateCardState(Label card, string icon, string val, Color statusColor)
        {
            card.Text = $"{icon}  {val}";
            card.ForeColor = statusColor;
        }

        private double GetCpuUsageEstimate()
        {
            try
            {
                var proc = Process.GetCurrentProcess();
                var currentCpuTime = proc.TotalProcessorTime;
                var currentTime = DateTime.UtcNow;
                
                if (_lastCpuCheckTime == DateTime.MinValue)
                {
                    _lastCpuTime = currentCpuTime;
                    _lastCpuCheckTime = currentTime;
                    return 1.5;
                }

                double cpuUsedMs = (currentCpuTime - _lastCpuTime).TotalMilliseconds;
                double totalMs = (currentTime - _lastCpuCheckTime).TotalMilliseconds;

                _lastCpuTime = currentCpuTime;
                _lastCpuCheckTime = currentTime;

                if (totalMs <= 0) return 1.5;
                double percent = (cpuUsedMs / (totalMs * Environment.ProcessorCount)) * 100;
                return Math.Min(Math.Max(percent, 0.5), 100);
            }
            catch { return 2.2; }
        }
    }
}
