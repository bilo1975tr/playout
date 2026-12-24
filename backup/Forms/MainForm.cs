using System;
using System.Windows.Forms;
using System.Drawing;
using System.Diagnostics;
using System.IO;
using System.Collections.Generic;
using System.Linq;
using System.Text.Json;
using System.Net.Http;
using System.Text;
using System.Threading.Tasks;
using System.Runtime.InteropServices;
using System.Drawing.Imaging;
using LibVLCSharp.Shared;
using LibVLCSharp.WinForms;

using SkiaSharp;
using BioPlayout.Models;
using BioPlayout.Services;
using BioPlayout;

namespace BioPlayout.Forms
{
    public partial class MainForm : Form
    {
        // --- UI Components ---
        private PictureBox previewView = null!;
        private PictureBox programView = null!;
        private Bitmap? _pgmPreviewBmp1;
        private Bitmap? _pgmPreviewBmp2;
        private bool _usePgmBmp1 = true;
        private int _consecutivePlaybackFailures = 0;
        private IntPtr _uiBuffer = IntPtr.Zero;
        private readonly object _uiLock = new object();
        private volatile bool _uiFrameReady = false;
        private System.Windows.Forms.Timer _pgmDrawTimer = null!;
        private DataGridView dgvPlaylist = null!;
        private List<PlaylistItem> _playlistItems = new List<PlaylistItem>();
        private ContextMenuStrip menuPlaylist = null!;
        private ListBox lstLibrary = null!;
        private ContextMenuStrip menuLibrary = null!;
        private ComboBox cmbCategories = null!;
        private Panel pnlLibCategories = null!;
        private Panel pnlLibList = null!;
        private Label lblLibCatTitle = null!;
        private Button btnTake = null!;
        private Button btnPlay = null!;
        private Button btnStop = null!;
        private Button btnRewind = null!;
        private Button btnForward = null!;
        private Button btnSpeed = null!;
        private Button btnAdd = null!;
        private Button btnUpload = null!;
        private Button btnSeries = null!;
        private Button btnRefresh = null!;
        private Button btnSettings = null!;
        private Button btnWeather = null!;
        private Button btnRtuk = null!;
        private CheckBox chkRtukAutoPlay = null!;
        private Button btnAiPlay = null!;
        private Label lblStatus = null!;
        private Label lblClock = null!;
        private Label lblClockBottom = null!;
        private Label lblPgmElapsed = null!;
        private Label lblPgmRemaining = null!;
        private Label lblPlaylistEnd = null!;
        private Label lblSpeed = null!;
        private RichTextBox txtLogs = null!;

        // --- VLC & NDI ---
        private LibVLC _libVLC;
        private LibVLC _programLibVLC = null!;
        private MediaPlayer _previewPlayer;
        private MediaPlayer _programPlayer;
        private bool _localPgmVolumeMuted = false;
        private int _localPgmVolume = 100;
        private bool _localPrevVolumeMuted = false;
        private int _localPrevVolume = 100;




        
        private RenderEngine _renderEngine;
        private SKBitmap? _vlcFrame;
        private SKBitmap? _previewVlcFrame;
        private IntPtr _vlcBuffer = IntPtr.Zero;
        private IntPtr _previewVlcBuffer = IntPtr.Zero;
        private int _previewWidth, _previewHeight;
        private readonly object _vlcLock = new object();
        private readonly object _previewVlcLock = new object();
        private NdiManager? _ndiManager = null;
        private IntPtr _pgmNdiRecv = IntPtr.Zero;
        private System.Threading.Thread? _pgmNdiThread = null;
        private volatile bool _pgmNdiRunning = false;
        private DateTime _lastNdiFrameTime = DateTime.MinValue;
        private System.Windows.Forms.Timer _schedulerTimer = null!;
        private PlaylistItem? _currentItem = null;
        private int _playingIndex
        {
            get
            {
                if (_currentItem == null) return -1;
                lock (_playlistItems)
                {
                    return _playlistItems.IndexOf(_currentItem);
                }
            }
        }
        private bool _isFillerPlaying = false;
        private int _draggedRowIndex = -1;
        
        // --- Logo & Overlay ---
        private SKBitmap? _logoSkia = null;
        private SKBitmap? _adLogoSkia = null;
        private SKBitmap? _psaLogoSkia = null;
        private SKBitmap? _liveLogoSkia = null;

        private VideoLogoPlayer? _logoVid = null;
        private VideoLogoPlayer? _adLogoVid = null;
        private VideoLogoPlayer? _psaLogoVid = null;
        private VideoLogoPlayer? _liveLogoVid = null;

        private bool _isAzSonraVisible = false;
        private string _azSonraText = "";
        private DateTime _azSonraHideTime = DateTime.MinValue;
        
        private ProgressBar prgUpload = null!;
        
        private Panel pnlTop = null!;
        private Panel pnlPreview = null!;
        private Panel pnlTimeInfo = null!;
        private Panel pnlProgram = null!;
        private Panel pnlMiddle = null!;
        private GroupBox grpLib = null!;
        private GroupBox grpPlay = null!;
        
        private DatabaseService _dbService;
        private MediaInfoService _mediaInfoService;
        private RtukSpotService _rtukSpotService;
        private RtmpReceiverService _rtmpReceiver;
        
        // --- State ---
        private bool _isRtukSpotPlaying = false;
        private RtukSpot? _currentRtukSpot = null;
        private DateTime _rtukPlayStartTime = DateTime.MinValue;
        private AppConfig _config = new AppConfig();
        private string configPath = Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "config.json");
        private string dbPath = Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "library.db");
        private string mediaPath = Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "media");
        private string[] categories = { 
            "Türk Sineması", "Yabancı Sinema", 
            "Yerli Dizi", "Yabancı Dizi", 
            "Türk Belgesel", "Yabancı Belgesel", 
            "Yerli Çizgi Film", "Yabancı Çizgi Film",
            "Dolgu", "Zorunlu Kamu Spotları", "Reklam",
            "CANLI", "HAVA DURUMU"
        };
        private float[] speeds = { 1.0f, 2.0f, 4.0f, 8.0f, 16.0f };
        private int currentSpeedIndex = 0;

        private int GetPlaylistSelectedIndex()
        {
            if (dgvPlaylist != null && dgvPlaylist.SelectedRows.Count > 0)
                return dgvPlaylist.SelectedRows[0].Index;
            return -1;
        }

        private void DgvPlaylist_CellBeginEdit(object? sender, DataGridViewCellCancelEventArgs e)
        {
            int count = 0;
            PlaylistItem? item = null;
            lock (_playlistItems)
            {
                count = _playlistItems.Count;
                if (e.RowIndex >= 0 && e.RowIndex < count)
                {
                    item = _playlistItems[e.RowIndex];
                }
            }
            if (item == null) return;
            var colName = dgvPlaylist.Columns[e.ColumnIndex].Name;

            if (colName == "colStart" && item.ScheduledTime.HasValue)
            {
                e.Cancel = true; // Kilitliyse saat değiştirilemesin
            }
        }

        private void DgvPlaylist_CellDoubleClick(object? sender, DataGridViewCellEventArgs e)
        {
            int count = 0;
            PlaylistItem? item = null;
            lock (_playlistItems)
            {
                count = _playlistItems.Count;
                if (e.RowIndex >= 0 && e.RowIndex < count)
                {
                    item = _playlistItems[e.RowIndex];
                }
            }
            if (item == null) return;
            var colName = dgvPlaylist.Columns[e.ColumnIndex].Name;

            if (colName == "colLock")
            {
                if (item.ScheduledTime.HasValue)
                {
                    // Kilidi aç
                    item.ScheduledTime = null;
                }
                else
                {
                    // Kilidi kapat, o anki hesaplanmış saati sabitle
                    var val = dgvPlaylist.Rows[e.RowIndex].Cells["colStart"].Value?.ToString();
                    if (DateTime.TryParse(val, out DateTime parsed))
                    {
                        item.ScheduledTime = parsed;
                    }
                }
                _dbService.AddOrUpdateMedia(item);
                this.BeginInvoke(new Action(RefreshPlaylistUi));
            }
        }

        private void DgvPlaylist_CellMouseDown(object? sender, DataGridViewCellMouseEventArgs e)
        {
            int count = 0;
            lock (_playlistItems)
            {
                count = _playlistItems.Count;
            }
            if (e.Button == MouseButtons.Right && e.RowIndex >= 0 && e.RowIndex < count)
            {
                dgvPlaylist.ClearSelection();
                dgvPlaylist.Rows[e.RowIndex].Selected = true;
            }
        }

        private void DgvPlaylist_CellEndEdit(object? sender, DataGridViewCellEventArgs e)
        {
            int count = 0;
            PlaylistItem? item = null;
            lock (_playlistItems)
            {
                count = _playlistItems.Count;
                if (e.RowIndex >= 0 && e.RowIndex < count)
                {
                    item = _playlistItems[e.RowIndex];
                }
            }
            if (item == null) return;
            
            // "colDuration" (3) / "colStart" (1) / "colAudio"
            var colName = dgvPlaylist.Columns[e.ColumnIndex].Name;
            if (colName == "colDuration")
            {
                var val = dgvPlaylist.Rows[e.RowIndex].Cells[e.ColumnIndex].Value?.ToString();
                if (TimeSpan.TryParse(val, out TimeSpan parsed))
                {
                    item.Duration = parsed;
                    _dbService.AddOrUpdateMedia(item); 
                }
            }
            else if (colName == "colStart")
            {
                var val = dgvPlaylist.Rows[e.RowIndex].Cells[e.ColumnIndex].Value?.ToString();
                if (DateTime.TryParse(val, out DateTime parsed))
                {
                    if (val != null && val.Length <= 8 && parsed < DateTime.Now.AddMinutes(-5)) 
                    {
                        // Kullanıcı sadece saat girmişse ve saat geçmişse muhtemelen yarına planlıyordur.
                        parsed = parsed.AddDays(1);
                    }
                    item.ScheduledTime = parsed;
                }
                else if (string.IsNullOrWhiteSpace(val))
                {
                    item.ScheduledTime = null;
                }
            }
            else if (colName == "colAudio")
            {
                var val = dgvPlaylist.Rows[e.RowIndex].Cells[e.ColumnIndex].Value?.ToString();
                item.AudioTrack = string.IsNullOrWhiteSpace(val) ? "1" : val;
            }
            this.BeginInvoke(new Action(RefreshPlaylistUi));
        }

        private void AutoSortPlaylist()
        {
            if (_playlistItems == null || _playlistItems.Count <= 1) return;

            bool changed = true;
            int safeguard = 1000;
            while (changed && safeguard-- > 0)
            {
                changed = false;
                
                DateTime currentStart = DateTime.Now;
                if (_currentItem != null && _programPlayer != null && _programPlayer.IsPlaying)
                {
                    long remMs = _programPlayer.Length - _programPlayer.Time;
                    if (remMs < 0) remMs = 0;
                    currentStart = currentStart.AddMilliseconds(remMs);
                }

                for (int i = 0; i < _playlistItems.Count - 1; i++)
                {
                    var item1 = _playlistItems[i];
                    DateTime start1 = item1.ScheduledTime ?? currentStart;
                    if (item1.ScheduledTime.HasValue && start1 > currentStart) {
                        currentStart = start1;
                    }

                    // Advance for next item assuming item1 is played here
                    DateTime nextStart = currentStart;
                    if (!item1.ScheduledTime.HasValue) nextStart = nextStart.Add(item1.Duration);
                    else nextStart = start1.Add(item1.Duration);
                    
                    var item2 = _playlistItems[i + 1];
                    DateTime start2 = item2.ScheduledTime ?? nextStart;

                    if (start1 > start2)
                    {
                        // They are out of chronological order! Swap them.
                        _playlistItems[i] = item2;
                        _playlistItems[i + 1] = item1;
                        changed = true;
                        break;
                    }
                    
                    currentStart = nextStart;
                }
            }
        }

        private void DgvPlaylist_SelectionChanged(object? sender, EventArgs e)
        {
            if (!_isRefreshingPlaylist) LoadToPreview();
        }

        private bool _isRefreshingPlaylist = false;

        private void RefreshPlaylistUi()
        {
            if (dgvPlaylist.InvokeRequired)
            {
                dgvPlaylist.Invoke(new Action(RefreshPlaylistUi));
                return;
            }

            _isRefreshingPlaylist = true;
            try
            {
                dgvPlaylist.SuspendLayout();

                if (_config.RtukAutoPlaySpots && !_isProcessingRtuk)
                {
                    InjectRtukSpotsAndSplitFilmsProactively();
                }

                lock (_playlistItems)
                {
                    AutoSortPlaylist();

                    int selIdx = GetPlaylistSelectedIndex();

                    DateTime currentStart = DateTime.Now;
                    if (_currentItem != null)
                    {
                         if (_programPlayer != null && _programPlayer.IsPlaying)
                         {
                            long remMs = _programPlayer.Length - _programPlayer.Time;
                            if(remMs < 0) remMs = 0;
                            currentStart = currentStart.AddMilliseconds(remMs);
                         }
                    }

                    dgvPlaylist.Rows.Clear();
                    for (int i = 0; i < _playlistItems.Count; i++)
                    {
                        var item = _playlistItems[i];
                        string lockStr = "";
                        DateTime startT = currentStart;
                        
                        if (item.ScheduledTime.HasValue) 
                        {
                            lockStr = "KİLİTLİ";
                            startT = item.ScheduledTime.Value;
                            if (startT > currentStart) currentStart = startT; 
                        }

                        DateTime endT = startT.Add(item.Duration);

                        string tcStart = TimeSpan.FromMilliseconds(item.StartTime).ToString(@"hh\:mm\:ss");
                        string tcEnd = item.EndTime > 0 ? TimeSpan.FromMilliseconds(item.EndTime).ToString(@"hh\:mm\:ss") : item.Duration.ToString(@"hh\:mm\:ss");

                        int rowId = dgvPlaylist.Rows.Add(new object[] {
                            lockStr,
                            startT.ToString("HH:mm:ss"),
                            item.Title,
                            item.AudioTrack,
                            $"{tcStart} - {tcEnd}",
                            item.Duration.ToString(@"hh\:mm\:ss"),
                            endT.ToString("HH:mm:ss"),
                            item.Category
                        });

                        dgvPlaylist.Rows[rowId].Tag = item;
                        if (item.ScheduledTime.HasValue) {
                            dgvPlaylist.Rows[rowId].Cells["colLock"].Style.ForeColor = Color.Red;
                            dgvPlaylist.Rows[rowId].Cells["colLock"].Style.Font = new Font(dgvPlaylist.Font, FontStyle.Bold);
                        }
                        
                        if (!item.ScheduledTime.HasValue) {
                            currentStart = endT; 
                        }
                    }

                    if (selIdx >= 0 && selIdx < dgvPlaylist.Rows.Count)
                        dgvPlaylist.Rows[selIdx].Selected = true;

                    ValidateRtukAdCompliance();
                }
            }
            finally
            {
                dgvPlaylist.ResumeLayout();
                _isRefreshingPlaylist = false;
            }
        }

        private void ValidateRtukAdCompliance()
        {
            try
            {
                var hourlyAdSeconds = new Dictionary<int, double>();
                DateTime currentStart = DateTime.Now;
                if (_currentItem != null && _programPlayer != null && _programPlayer.IsPlaying)
                {
                    long remMs = _programPlayer.Length - _programPlayer.Time;
                    if (remMs < 0) remMs = 0;
                    currentStart = currentStart.AddMilliseconds(remMs);
                }

                for (int i = 0; i < _playlistItems.Count; i++)
                {
                    var item = _playlistItems[i];
                    DateTime startT = item.ScheduledTime.HasValue ? item.ScheduledTime.Value : currentStart;
                    if (item.ScheduledTime.HasValue && startT > currentStart) 
                    {
                        currentStart = startT;
                    }

                    int hourKey = startT.Hour;
                    if (item.Category == "Reklam")
                    {
                        if (!hourlyAdSeconds.ContainsKey(hourKey)) hourlyAdSeconds[hourKey] = 0;
                        hourlyAdSeconds[hourKey] += item.Duration.TotalSeconds;
                    }

                    currentStart = startT.Add(item.Duration);
                }

                bool hasAdViolation = false;
                foreach (var kv in hourlyAdSeconds)
                {
                    double mins = kv.Value / 60.0;
                    if (mins > _config.RtukAdLimitMinutes)
                    {
                        hasAdViolation = true;
                        AddLog($"⚠️ RTÜK UYARISI: {kv.Key:D2}:00 - {((kv.Key + 1) % 24):D2}:00 saatleri arasındaki toplam reklam süresi ({mins:F1} dakika), saatlik yasal sınırı ({_config.RtukAdLimitMinutes} dk) aşmaktadır!");
                    }
                }

                // Sadece arada denetleme teyidi verelim (Log karmaşasını önlemek adına çok sık yazmaması için ve playlist boş değilse)
                if (!hasAdViolation && hourlyAdSeconds.Count > 0 && new Random().Next(0, 5) == 0)
                {
                    AddLog("💚 RTÜK Reklam Denetimi: Yayındaki reklam planlamaları yasal sürelere uygundur.");
                }
            }
            catch { }
        }

        public MainForm()
        {
            this.SuspendLayout();
            InitializeComponents();
            LoadConfig();
            UpdateButtonWeatherUi();
            LoadLogos();
            _dbService = new DatabaseService(dbPath);
            _rtukSpotService = new RtukSpotService(_dbService);
            _mediaInfoService = new MediaInfoService();
            Core.Initialize();
            
            // VLC Logging en başta aktif edelim
            _libVLC = new LibVLC("--no-video-title-show", "--no-stats", "--no-spu");
            _programLibVLC = new LibVLC("--no-video-title-show", "--no-stats", "--no-spu");
            
            _libVLC.Log += (s, e) => {
                string msg = $"[VLC {e.Level}] {e.Message}";
                if (e.Module != null) msg = $"[VLC {e.Module}] {e.Message}";
                FileLogHelper.SafeAppendAllText("vlc_audio.log", $"[{DateTime.Now:HH:mm:ss}] {msg}\n");
            };
            
            _programLibVLC.Log += (s, e) => {
                string msg = $"[VLC_PGM {e.Level}] {e.Message}";
                if (e.Module != null) msg = $"[VLC_PGM {e.Module}] {e.Message}";
                FileLogHelper.SafeAppendAllText("vlc_audio.log", $"[{DateTime.Now:HH:mm:ss}] {msg}\n");
            };

            // Mevcut Ses Cihazlarını Listele
            Task.Run(() => {
                try {
                    var outputs = _libVLC.AudioOutputs;
                    foreach (var output in outputs) {
                        FileLogHelper.SafeAppendAllText("vlc_audio.log", $"[{DateTime.Now:HH:mm:ss}] AUDIO_OUTPUT: {output.Name} ({output.Description})\n");
                    }
                } catch (Exception ex) {
                    FileLogHelper.SafeAppendAllText("vlc_audio.log", $"[{DateTime.Now:HH:mm:ss}] AUDIO_DEVICE_LIST_ERROR: {ex.Message}\n");
                }
            });

            _previewPlayer = new MediaPlayer(_libVLC);
            _previewPlayer.SetVideoFormatCallbacks(VlcPreviewFormatCallback, null);
            _previewPlayer.SetVideoCallbacks(VlcPreviewLockCallback, null, VlcPreviewDisplayCallback);
            _previewPlayer.Mute = false;
            
            _renderEngine = new RenderEngine(1920, 1080);
            _renderEngine.Config = _config;
            _pgmPreviewBmp1 = new Bitmap(1920, 1080, PixelFormat.Format32bppPArgb);
            _pgmPreviewBmp2 = new Bitmap(1920, 1080, PixelFormat.Format32bppPArgb);
            _uiBuffer = Marshal.AllocHGlobal(1920 * 1080 * 4);
            _pgmDrawTimer = new System.Windows.Forms.Timer { Interval = 40 };
            _pgmDrawTimer.Tick += PgmDrawTimer_Tick;
            _pgmDrawTimer.Start();
            _programPlayer = new MediaPlayer(_programLibVLC);
            _programPlayer.SetVideoFormatCallbacks(VlcVideoFormatCallback, null);
            _programPlayer.SetVideoCallbacks(VlcLockCallback, null, VlcDisplayCallback);
            _programPlayer.SetAudioFormat("S16N", 48000, 2);
            _programPlayer.SetAudioCallbacks(VlcAudioPlayCallback, null, null, null, null);
            InitLocalAudio();
            _programPlayer.Mute = false;
            _programPlayer.Volume = 100;
            
            _previewPlayer.Playing += (s, e) => {
                if (this.IsDisposed) return;
                this.BeginInvoke(new Action(() => {
                    _previewPlayer.Mute = _localPrevVolumeMuted;
                    _previewPlayer.Volume = _localPrevVolume;
                }));
            };

            _programPlayer.Playing += (s, e) => {
                if (this.IsDisposed) return;
                this.BeginInvoke(new Action(() => {
                    _programPlayer.Mute = false;
                    _programPlayer.Volume = 100;
                }));
            };

            this.ResumeLayout(false);

            _programPlayer.EncounteredError += (s, e) => {
                if (this.IsDisposed) return;
                this.BeginInvoke(new Action(() => {
                    _consecutivePlaybackFailures++;
                    AddLog($"VLC HATASI: Yayın oynatılamadı! (Hata Sayısı: {_consecutivePlaybackFailures})");
                    PlayNextOrFiller();
                }));
            };
            _programPlayer.EndReached += (s, e) => {
                if (this.IsDisposed) return;
                this.BeginInvoke(new Action(() => {
                    if (_currentItem != null && _currentItem.Category == "HAVA DURUMU")
                    {
                        _programPlayer.Position = 0;
                        _programPlayer.Play();
                    }
                    else
                    {
                        if (_currentItem != null && (DateTime.Now - _lastPlayStartTime).TotalSeconds < 3.0)
                        {
                            _consecutivePlaybackFailures++;
                            AddLog($"UYARI: '{_currentItem.Title}' yayını çok kısa sürdü (< 3 sn). Hata tespiti tetiklendi.");
                        }
                        PlayNextOrFiller();
                    }
                }));
            };

            _rtmpReceiver = new RtmpReceiverService(_libVLC, _config);
            _rtmpReceiver.OnStreamStarted += (name) => {
                this.Invoke(new Action(() => {
                    AddLog($"!!! RTMP YAYINI GELİYOR: {name} !!!");
                    MessageBox.Show($"{name} üzerinden yeni bir RTMP yayını başladı ve kaydediliyor!", "RTMP Bildirimi", MessageBoxButtons.OK, MessageBoxIcon.Information);
                }));
            };
            _rtmpReceiver.StartAll();

            this.Text = "Bio Playout v8.0 - C# Profesyonel Yayın Sistemi";
            this.Size = new Size(1280, 850);
            this.BackColor = Color.FromArgb(20, 20, 20);
            this.ForeColor = Color.White;
            this.StartPosition = FormStartPosition.CenterScreen;

            InitializeMediaFolders();
            LoadLibrary();

            // Apply modern bento design & operations center styling
            ApplyModernThemeAndBentoLayout();
            
            // PGM NDI capture will be handled by a dedicated background thread instead of a UI timer

            _schedulerTimer = new System.Windows.Forms.Timer { Interval = 1000 };
            _schedulerTimer.Tick += (s, e) => CheckScheduleAndWatchdog();
            _schedulerTimer.Start();

            System.Windows.Forms.Timer timer = new System.Windows.Forms.Timer { Interval = 1000 };
            timer.Tick += (s, e) => UpdateTimeLabels();
            timer.Start();

            InitializePrefetch();
        }

        protected override void OnLoad(EventArgs e)
        {
            base.OnLoad(e);
        }

        private void UpdateTimeLabels()
        {
            string nowStr = DateTime.Now.ToString("HH:mm:ss");
            if (lblClock != null) lblClock.Text = nowStr;
            if (lblClockBottom != null) lblClockBottom.Text = nowStr;

            if (_programPlayer.IsPlaying)
            {
                long currentMs = _programPlayer.Time;
                long totalMs = _programPlayer.Length;

                if (currentMs >= 0)
                {
                    TimeSpan elapsed = TimeSpan.FromMilliseconds(currentMs);
                    lblPgmElapsed.Text = elapsed.ToString(@"hh\:mm\:ss");

                    if (totalMs > 0)
                    {
                        TimeSpan remaining = TimeSpan.FromMilliseconds(totalMs - currentMs);
                        lblPgmRemaining.Text = remaining.ToString(@"hh\:mm\:ss");
                    }
                    else
                    {
                        lblPgmRemaining.Text = "CANLI";
                    }
                }
                
                // Az Sonra Tetikleyici Kontrolü
                CheckAzSonraTrigger();
            }
            else
            {
                lblPgmElapsed.Text = "00:00:00";
                lblPgmRemaining.Text = "00:00:00";
            }

            // Playlist Bitiş Hesaplama
            CalculatePlaylistEndTime();
        }

        private void CheckAzSonraTrigger()
        {
            if (!_config.AzSonraEnabled || !_programPlayer.IsPlaying || _currentItem == null) return;
            
            // Kamu spotunda asla çıkmaz
            if (_currentItem.Category == "Zorunlu Kamu Spotları" || _currentItem.Category == "Kamu Spotu")
            {
                _isAzSonraVisible = false;
                return;
            }

            // Seçili kategorilerde miyiz?
            if (!_config.AzSonraCategories.Contains(_currentItem.Category)) return;

            long totalMs = _programPlayer.Length;
            long currentMs = _programPlayer.Time;
            
            if (totalMs <= 0) return;

            long remainingMs = totalMs - currentMs;
            
            // Bitime 30 saniye kala tetikle (30-25 saniye arası pencere)
            if (remainingMs > 25000 && remainingMs < 30000 && !_isAzSonraVisible)
            {
                int nextIdx = GetPlaylistSelectedIndex() + 1;
                PlaylistItem? nextItem = null;
                lock (_playlistItems)
                {
                    if (nextIdx < _playlistItems.Count)
                    {
                        nextItem = _playlistItems[nextIdx];
                    }
                }
                if (nextItem != null)
                {
                    _azSonraText = nextItem.Title;
                    _isAzSonraVisible = true;
                    _azSonraHideTime = DateTime.Now.AddSeconds(5);
                }
            }

            if (_isAzSonraVisible && DateTime.Now > _azSonraHideTime)
            {
                _isAzSonraVisible = false;
            }
        }

        private void CalculatePlaylistEndTime()
        {
            TimeSpan totalRemaining = TimeSpan.Zero;

            // 1. Şu an oynayanın kalanı
            if (_programPlayer.IsPlaying)
            {
                long currentMs = _programPlayer.Time;
                long totalMs = _programPlayer.Length;
                if (totalMs > currentMs && currentMs >= 0)
                {
                    totalRemaining += TimeSpan.FromMilliseconds(totalMs - currentMs);
                }
            }

            // 2. Playlist'teki diğerlerinin toplamı
            int startIdx = GetPlaylistSelectedIndex() + 1;
            if (startIdx < 0) startIdx = 0;

            lock (_playlistItems)
            {
                for (int i = startIdx; i < _playlistItems.Count; i++)
                {
                    if (_playlistItems[i] is PlaylistItem item)
                    {
                        totalRemaining += item.Duration;
                    }
                }
            }

            DateTime endTime = DateTime.Now.Add(totalRemaining);
            lblPlaylistEnd.Text = endTime.ToString("HH:mm:ss");
        }

        private void LoadConfig()
        {
            if (File.Exists(configPath))
            {
                try {
                    string json = File.ReadAllText(configPath);
                    _config = JsonSerializer.Deserialize<AppConfig>(json) ?? new AppConfig();
                } catch { _config = new AppConfig(); }
            }

            if (_config.WeatherCities == null || _config.WeatherCities.Count == 0)
            {
                _config = _config ?? new AppConfig();
                _config.WeatherCities = new AppConfig().WeatherCities;
            }
        }

        private void SaveConfig()
        {
            string json = JsonSerializer.Serialize(_config, new JsonSerializerOptions { WriteIndented = true });
            File.WriteAllText(configPath, json);
        }





        private void InitializeMediaFolders()
        {
            if (!Directory.Exists(mediaPath)) Directory.CreateDirectory(mediaPath);
            foreach (var cat in categories)
            {
                string catPath = Path.Combine(mediaPath, cat);
                if (!Directory.Exists(catPath)) Directory.CreateDirectory(catPath);
            }
        }

        private void InitializeComponents()
        {
            // --- Üst Panel (Preview & PGM) ---
            pnlTop = new Panel { Dock = DockStyle.Top, Height = 350, Padding = new Padding(5) };
            
            pnlPreview = new Panel { Dock = DockStyle.Left, Width = 480, BorderStyle = BorderStyle.FixedSingle };
            Label lblPrevTitle = new Label { Text = "ÖNİZLEME (PREVIEW)", Dock = DockStyle.Top, Height = 25, TextAlign = ContentAlignment.MiddleCenter, Font = new Font("Segoe UI", 9, FontStyle.Bold), ForeColor = Color.White };
            previewView = new PictureBox { Dock = DockStyle.Fill, BackColor = Color.Black, SizeMode = PictureBoxSizeMode.StretchImage };
            
            Panel pnlPrevControls = new Panel { Dock = DockStyle.Bottom, Height = 40, BackColor = Color.FromArgb(35, 35, 35) };
            btnPlay = CreateControlBtn("OYNAT", 0, 75);
            btnStop = CreateControlBtn("DUR", 75, 60);
            btnRewind = CreateControlBtn("<<", 135, 45);
            btnForward = CreateControlBtn(">>", 180, 45);
            btnSpeed = CreateControlBtn("HIZ", 225, 60);
            lblSpeed = new Label { Text = "1x", ForeColor = Color.Yellow, AutoSize = true, Location = new Point(295, 12), Font = new Font("Segoe UI", 9, FontStyle.Bold) };
            
            btnPlay.Click += (s, e) => {
                _previewPlayer.Play();
                _previewPlayer.Mute = _localPrevVolumeMuted;
                _previewPlayer.Volume = _localPrevVolume;
            };
            btnStop.Click += (s, e) => _previewPlayer.Pause();
            btnRewind.Click += (s, e) => _previewPlayer.Time -= 10000;
            btnForward.Click += (s, e) => _previewPlayer.Time += 10000;
            btnSpeed.Click += HandleSpeedChange;
            
            pnlPrevControls.Controls.AddRange(new Control[] { btnPlay, btnStop, btnRewind, btnForward, btnSpeed, lblSpeed });

            // Önizleme Yerel Monitör Ses Kontrolü
            Panel pnlPrevAudioControls = new Panel { Dock = DockStyle.Bottom, Height = 40, BackColor = Color.FromArgb(30, 30, 30), Padding = new Padding(10, 5, 10, 5) };
            
            Button btnPrevMute = new Button
            {
                Text = "🔊 SESLİ",
                Width = 85,
                Dock = DockStyle.Left,
                FlatStyle = FlatStyle.Flat,
                BackColor = Color.FromArgb(20, 120, 20),
                ForeColor = Color.White,
                Font = new Font("Segoe UI", 8, FontStyle.Bold),
                Cursor = Cursors.Hand
            };
            btnPrevMute.FlatAppearance.BorderSize = 0;
            
            TrackBar tbPrevVolume = new TrackBar
            {
                Minimum = 0,
                Maximum = 100,
                Value = 100,
                TickStyle = TickStyle.None,
                Orientation = Orientation.Horizontal,
                Dock = DockStyle.Fill,
                BackColor = Color.FromArgb(30, 30, 30)
            };
            
            Label lblPrevVolumeVal = new Label
            {
                Text = "%100",
                Width = 55,
                Dock = DockStyle.Right,
                TextAlign = ContentAlignment.MiddleCenter,
                ForeColor = Color.Lime,
                Font = new Font("Segoe UI", 9, FontStyle.Bold)
            };

            btnPrevMute.Click += (s, e) => {
                _localPrevVolumeMuted = !_localPrevVolumeMuted;
                if (_previewPlayer != null) {
                    _previewPlayer.Mute = _localPrevVolumeMuted;
                }
                if (_localPrevVolumeMuted) {
                    btnPrevMute.Text = "🔇 SESSİZ";
                    btnPrevMute.BackColor = Color.FromArgb(120, 20, 20);
                    btnPrevMute.ForeColor = Color.Gold;
                    tbPrevVolume.Enabled = false;
                } else {
                    btnPrevMute.Text = "🔊 SESLİ";
                    btnPrevMute.BackColor = Color.FromArgb(20, 120, 20);
                    btnPrevMute.ForeColor = Color.White;
                    tbPrevVolume.Enabled = true;
                }
            };

            tbPrevVolume.Scroll += (s, e) => {
                _localPrevVolume = tbPrevVolume.Value;
                if (_previewPlayer != null) {
                    _previewPlayer.Volume = _localPrevVolume;
                }
                lblPrevVolumeVal.Text = $"%{_localPrevVolume}";
            };

            pnlPrevAudioControls.Controls.AddRange(new Control[] { tbPrevVolume, btnPrevMute, lblPrevVolumeVal });
            pnlPreview.Controls.AddRange(new Control[] { pnlPrevAudioControls, pnlPrevControls, lblPrevTitle, previewView });

            pnlTimeInfo = new Panel { Dock = DockStyle.Fill, BackColor = Color.FromArgb(30, 30, 30), Padding = new Padding(0, 50, 0, 0) };
            lblClock = new Label { Text = "00:00:00", Dock = DockStyle.Top, Height = 40, TextAlign = ContentAlignment.MiddleCenter, Font = new Font("Segoe UI", 16, FontStyle.Bold), ForeColor = Color.Cyan };
            
            Label lblElapsedTitle = new Label { Text = "OYNANAN", Dock = DockStyle.Top, Height = 20, TextAlign = ContentAlignment.MiddleCenter, Font = new Font("Segoe UI", 8, FontStyle.Bold), ForeColor = Color.Gray };
            lblPgmElapsed = new Label { Text = "00:00:00", Dock = DockStyle.Top, Height = 30, TextAlign = ContentAlignment.MiddleCenter, Font = new Font("Segoe UI", 12, FontStyle.Bold), ForeColor = Color.White };
            
            Label lblRemainingTitle = new Label { Text = "KALAN", Dock = DockStyle.Top, Height = 20, TextAlign = ContentAlignment.MiddleCenter, Font = new Font("Segoe UI", 8, FontStyle.Bold), ForeColor = Color.Gray };
            lblPgmRemaining = new Label { Text = "00:00:00", Dock = DockStyle.Top, Height = 30, TextAlign = ContentAlignment.MiddleCenter, Font = new Font("Segoe UI", 12, FontStyle.Bold), ForeColor = Color.Yellow };
            
            Label lblEndTitle = new Label { Text = "PLAYLIST BİTİŞ", Dock = DockStyle.Top, Height = 20, TextAlign = ContentAlignment.MiddleCenter, Font = new Font("Segoe UI", 8, FontStyle.Bold), ForeColor = Color.Gray };
            lblPlaylistEnd = new Label { Text = "00:00:00", Dock = DockStyle.Top, Height = 30, TextAlign = ContentAlignment.MiddleCenter, Font = new Font("Segoe UI", 12, FontStyle.Bold), ForeColor = Color.Lime };

            pnlTimeInfo.Controls.AddRange(new Control[] { lblPlaylistEnd, lblEndTitle, lblPgmRemaining, lblRemainingTitle, lblPgmElapsed, lblElapsedTitle, lblClock });

            pnlProgram = new Panel { Dock = DockStyle.Right, Width = 480, BorderStyle = BorderStyle.FixedSingle };
            Label lblPgmTitle = new Label { Text = "PROGRAM (PGM)", Dock = DockStyle.Top, Height = 25, TextAlign = ContentAlignment.MiddleCenter, Font = new Font("Segoe UI", 9, FontStyle.Bold), ForeColor = Color.Red };
            programView = new PictureBox { Dock = DockStyle.Fill, BackColor = Color.Black, SizeMode = PictureBoxSizeMode.StretchImage };
            
            // PGM Yerel Monitör Ses Kontrolü
            Panel pnlPgmAudioControls = new Panel { Dock = DockStyle.Bottom, Height = 40, BackColor = Color.FromArgb(30, 30, 30), Padding = new Padding(10, 5, 10, 5) };
            
            Button btnPgmMute = new Button
            {
                Text = "🔊 SESLİ",
                Width = 85,
                Dock = DockStyle.Left,
                FlatStyle = FlatStyle.Flat,
                BackColor = Color.FromArgb(20, 120, 20),
                ForeColor = Color.White,
                Font = new Font("Segoe UI", 8, FontStyle.Bold),
                Cursor = Cursors.Hand
            };
            btnPgmMute.FlatAppearance.BorderSize = 0;
            
            TrackBar tbPgmVolume = new TrackBar
            {
                Minimum = 0,
                Maximum = 100,
                Value = 100,
                TickStyle = TickStyle.None,
                Orientation = Orientation.Horizontal,
                Dock = DockStyle.Fill,
                BackColor = Color.FromArgb(30, 30, 30)
            };
            
            Label lblPgmVolumeVal = new Label
            {
                Text = "%100",
                Width = 55,
                Dock = DockStyle.Right,
                TextAlign = ContentAlignment.MiddleCenter,
                ForeColor = Color.Lime,
                Font = new Font("Segoe UI", 9, FontStyle.Bold)
            };

            btnPgmMute.Click += (s, e) => {
                _localPgmVolumeMuted = !_localPgmVolumeMuted;
                if (_programPlayer != null) {
                    _programPlayer.Mute = false;
                }
                if (_localPgmVolumeMuted) {
                    btnPgmMute.Text = "🔇 SESSİZ";
                    btnPgmMute.BackColor = Color.FromArgb(120, 20, 20);
                    btnPgmMute.ForeColor = Color.Gold;
                    tbPgmVolume.Enabled = false;
                    AddLog("YEREL MONİTÖR SESİ KAPATILDI (YAYINDA SES DEVAM EDER)");
                } else {
                    btnPgmMute.Text = "🔊 SESLİ";
                    btnPgmMute.BackColor = Color.FromArgb(20, 120, 20);
                    btnPgmMute.ForeColor = Color.White;
                    tbPgmVolume.Enabled = true;
                    AddLog("YEREL MONİTÖR SESİ AÇILDI");
                }
            };

            tbPgmVolume.Scroll += (s, e) => {
                _localPgmVolume = tbPgmVolume.Value;
                if (_programPlayer != null) {
                    _programPlayer.Volume = 100;
                }
                lblPgmVolumeVal.Text = $"%{_localPgmVolume}";
            };

            pnlPgmAudioControls.Controls.AddRange(new Control[] { tbPgmVolume, btnPgmMute, lblPgmVolumeVal });
            
            pnlProgram.Controls.AddRange(new Control[] { pnlPgmAudioControls, lblPgmTitle, programView });

            pnlTop.Controls.AddRange(new Control[] { pnlTimeInfo, pnlPreview, pnlProgram });

            // --- Orta Panel (Playlist & Library) ---
            pnlMiddle = new Panel { Dock = DockStyle.Fill, Padding = new Padding(5) };
            
            grpLib = new GroupBox { Text = "KÜTÜPHANE", Dock = DockStyle.Left, Width = 300, ForeColor = Color.White };
            
            // Görünmez cmbCategories
            cmbCategories = new ComboBox { Visible = false };
            cmbCategories.Items.Add("TÜMÜ");
            cmbCategories.Items.AddRange(categories);
            cmbCategories.SelectedIndex = 0;
            cmbCategories.SelectedIndexChanged += (s, e) => LoadLibrary();

            // 1. Kategori Butonları Paneli
            pnlLibCategories = new Panel { Dock = DockStyle.Fill, BackColor = Color.FromArgb(20, 20, 20) };
            FlowLayoutPanel flpCategories = new FlowLayoutPanel
            {
                Dock = DockStyle.Fill,
                FlowDirection = FlowDirection.TopDown,
                WrapContents = false,
                AutoScroll = true,
                Padding = new Padding(10)
            };
            pnlLibCategories.Controls.Add(flpCategories);

            // Yardımcı buton üretme lambda
            Func<string, Color, Action, Button> createCatBtn = (text, color, onClick) => {
                var btn = new Button
                {
                    Text = text,
                    Width = 260,
                    Height = 45,
                    FlatStyle = FlatStyle.Flat,
                    BackColor = color,
                    ForeColor = Color.White,
                    Font = new Font("Segoe UI", 9.5f, FontStyle.Bold),
                    Margin = new Padding(0, 0, 0, 8),
                    Cursor = Cursors.Hand
                };
                btn.FlatAppearance.BorderSize = 0;
                btn.Click += (s, e) => onClick();
                return btn;
            };

            // Butonları oluştur
            var btnDolgu = createCatBtn("DOLGU VİDEOLARI", Color.FromArgb(218, 165, 32), () => SelectCategoryAndShowList("Dolgu"));
            
            var btnSinema = createCatBtn("SİNEMA ▾", Color.FromArgb(70, 130, 180), () => {
                ContextMenuStrip menuCinema = new ContextMenuStrip();
                menuCinema.Items.Add("Yerli Sinema", null, (s, e) => SelectCategoryAndShowList("Türk Sineması"));
                menuCinema.Items.Add("Yabancı Sinema", null, (s, e) => SelectCategoryAndShowList("Yabancı Sinema"));
                menuCinema.Show(Cursor.Position);
            });

            var btnDizi = createCatBtn("DİZİLER ▾", Color.FromArgb(46, 139, 87), () => {
                ContextMenuStrip menuSeries = new ContextMenuStrip();
                menuSeries.Items.Add("Yerli Dizi", null, (s, e) => SelectCategoryAndShowList("Yerli Dizi"));
                menuSeries.Items.Add("Yabancı Dizi", null, (s, e) => SelectCategoryAndShowList("Yabancı Dizi"));
                menuSeries.Show(Cursor.Position);
            });

            var btnBelgesel = createCatBtn("BELGESELLER ▾", Color.FromArgb(160, 82, 45), () => {
                ContextMenuStrip menuDoc = new ContextMenuStrip();
                menuDoc.Items.Add("Türk Belgesel", null, (s, e) => SelectCategoryAndShowList("Türk Belgesel"));
                menuDoc.Items.Add("Yabancı Belgesel", null, (s, e) => SelectCategoryAndShowList("Yabancı Belgesel"));
                menuDoc.Show(Cursor.Position);
            });

            var btnCizgi = createCatBtn("ÇİZGİ FİLMLER ▾", Color.FromArgb(128, 0, 128), () => {
                ContextMenuStrip menuToon = new ContextMenuStrip();
                menuToon.Items.Add("Yerli Çizgi Film", null, (s, e) => SelectCategoryAndShowList("Yerli Çizgi Film"));
                menuToon.Items.Add("Yabancı Çizgi Film", null, (s, e) => SelectCategoryAndShowList("Yabancı Çizgi Film"));
                menuToon.Show(Cursor.Position);
            });

            var btnKamu = createCatBtn("KAMU SPOTLARI", Color.FromArgb(178, 34, 34), () => SelectCategoryAndShowList("Zorunlu Kamu Spotları"));
            var btnReklam = createCatBtn("REKLAMLAR", Color.FromArgb(112, 128, 144), () => SelectCategoryAndShowList("Reklam"));
            var btnCanli = createCatBtn("CANLI AKIŞLAR", Color.FromArgb(139, 0, 0), () => SelectCategoryAndShowList("CANLI"));
            var btnHavadurumu = createCatBtn("HAVA DURUMU", Color.FromArgb(0, 139, 139), () => SelectCategoryAndShowList("HAVA DURUMU"));

            flpCategories.Controls.AddRange(new Control[] { btnDolgu, btnSinema, btnDizi, btnBelgesel, btnCizgi, btnKamu, btnReklam, btnCanli, btnHavadurumu });

            // 2. Kategori Listeleme Paneli (ListBox + Controls)
            pnlLibList = new Panel { Dock = DockStyle.Fill, BackColor = Color.FromArgb(25, 25, 25), Visible = false };
            
            // Header: Geri Dön + Kategori Başlığı
            Panel pnlListHeader = new Panel { Dock = DockStyle.Top, Height = 40, BackColor = Color.FromArgb(30, 30, 30) };
            Button btnLibBack = new Button
            {
                Text = "◀ GERİ",
                Dock = DockStyle.Left,
                Width = 70,
                FlatStyle = FlatStyle.Flat,
                BackColor = Color.FromArgb(220, 53, 69),
                ForeColor = Color.White,
                Font = new Font("Segoe UI", 9, FontStyle.Bold),
                Cursor = Cursors.Hand
            };
            btnLibBack.FlatAppearance.BorderSize = 0;
            btnLibBack.Click += (s, e) => {
                pnlLibList.Visible = false;
                pnlLibCategories.Visible = true;
            };
            
            lblLibCatTitle = new Label
            {
                Text = "LİSTE",
                Dock = DockStyle.Fill,
                TextAlign = ContentAlignment.MiddleCenter,
                ForeColor = Color.Yellow,
                Font = new Font("Segoe UI", 10, FontStyle.Bold)
            };
            pnlListHeader.Controls.AddRange(new Control[] { lblLibCatTitle, btnLibBack });

            lstLibrary = new ListBox { Dock = DockStyle.Fill, BackColor = Color.FromArgb(25, 25, 25), ForeColor = Color.White, BorderStyle = BorderStyle.None, AllowDrop = true };
            lstLibrary.SelectedIndexChanged += (s, e) => LoadToPreviewFromLibrary();
            lstLibrary.MouseDown += (s, e) => {
                if (lstLibrary.SelectedItem != null && e.Button == MouseButtons.Left)
                    lstLibrary.DoDragDrop(lstLibrary.SelectedItem, DragDropEffects.Copy);
            };
            lstLibrary.DragEnter += (s, e) => {
                if (e.Data != null && e.Data.GetDataPresent(DataFormats.FileDrop)) e.Effect = DragDropEffects.Copy;
                else e.Effect = DragDropEffects.None;
            };
            lstLibrary.DragDrop += (s, e) => {
                if (e.Data != null && e.Data.GetDataPresent(DataFormats.FileDrop)) {
                    string[]? files = e.Data.GetData(DataFormats.FileDrop) as string[];
                    if (files == null) return;
                    string selectedCat = cmbCategories.SelectedItem?.ToString() ?? "Genel";
                    if (selectedCat == "TÜMÜ") selectedCat = "Genel";
                    string[] vidExts = { ".mp4", ".mkv", ".mov", ".avi", ".wmv", ".webm" };

                    if (selectedCat == "Dolgu")
                    {
                        var filesToCopy = new List<string>();
                        foreach (string file in files)
                        {
                            if (File.Exists(file) && vidExts.Contains(Path.GetExtension(file).ToLower()))
                            {
                                filesToCopy.Add(file);
                            }
                        }
                        if (filesToCopy.Count > 0)
                        {
                            CopyVideosToDolgu(filesToCopy.ToArray());
                        }
                        return;
                    }

                    bool dbChanged = false;
                    foreach (string file in files) {
                        try {
                            if (File.Exists(file) && vidExts.Contains(Path.GetExtension(file).ToLower())) {
                                var item = new PlaylistItem {
                                    Title = Path.GetFileNameWithoutExtension(file),
                                    Path = file,
                                    Category = selectedCat,
                                    Duration = TimeSpan.Zero,
                                    ExpectedDuration = TimeSpan.Zero
                                };
                                _dbService.AddOrUpdateMedia(item);
                                dbChanged = true;
                                
                                Task.Run(async () => {
                                    item.Duration = await _mediaInfoService.GetDurationAsync(item.Path);
                                    item.ExpectedDuration = item.Duration;
                                    _dbService.AddOrUpdateMedia(item);
                                    Invoke(new Action(() => LoadLibrary()));
                                });
                            }
                        } catch { }
                    }
                    if (dbChanged) LoadLibrary();
                }
            };

            // Library Context Menu
            menuLibrary = new ContextMenuStrip();
            var menuLibAdd = new ToolStripMenuItem("Playlist'e Ekle", null, (s, e) => AddToPlaylist());
            var menuLibMetadata = new ToolStripMenuItem("Metadata Edit", null, (s, e) => OpenMetadataEditFromLibrary());
            var menuLibDelete = new ToolStripMenuItem("Kütüphaneden Sil", null, (s, e) => DeleteFromLibrary());
            menuLibrary.Items.AddRange(new ToolStripItem[] { menuLibAdd, menuLibMetadata, new ToolStripSeparator(), menuLibDelete });
            lstLibrary.ContextMenuStrip = menuLibrary;

            TableLayoutPanel pnlLibBtns = new TableLayoutPanel
            {
                Dock = DockStyle.Bottom,
                Height = 74,
                RowCount = 2,
                ColumnCount = 2,
                BackColor = Color.FromArgb(25, 25, 25),
                Padding = new Padding(0),
                Margin = new Padding(0)
            };
            pnlLibBtns.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 50F));
            pnlLibBtns.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 50F));
            pnlLibBtns.RowStyles.Add(new RowStyle(SizeType.Percent, 50F));
            pnlLibBtns.RowStyles.Add(new RowStyle(SizeType.Percent, 50F));

            btnRefresh = new Button 
            { 
                Text = "YENİLE", 
                Dock = DockStyle.Fill, 
                FlatStyle = FlatStyle.Flat, 
                BackColor = Color.FromArgb(60, 60, 60), 
                ForeColor = Color.White, 
                Font = new Font("Segoe UI", 9, FontStyle.Bold)
            };
            btnRefresh.FlatAppearance.BorderSize = 0;
            btnRefresh.Click += (s, e) => LoadLibrary();
            
            prgUpload = new ProgressBar { Dock = DockStyle.Bottom, Height = 15, Visible = false, Style = ProgressBarStyle.Continuous };
            grpLib.Controls.Add(prgUpload);

            btnUpload = new Button 
            { 
                Text = "TOPLU VİDEO EKLE", 
                Dock = DockStyle.Fill, 
                FlatStyle = FlatStyle.Flat, 
                BackColor = Color.FromArgb(0, 120, 215), 
                ForeColor = Color.White, 
                Font = new Font("Segoe UI", 8f, FontStyle.Bold) 
            };
            btnUpload.FlatAppearance.BorderSize = 0;
            btnUpload.Click += (s, e) => {
                string selectedCat = cmbCategories.SelectedItem?.ToString() ?? "TÜMÜ";
                if (selectedCat == "Dolgu")
                {
                    UploadDolguVideos();
                }
                else
                {
                    UploadVideo();
                }
            };

            btnSeries = new Button 
            { 
                Text = "DİZİ PLANLA", 
                Dock = DockStyle.Fill, 
                FlatStyle = FlatStyle.Flat, 
                BackColor = Color.FromArgb(218, 112, 214), 
                ForeColor = Color.White, 
                Font = new Font("Segoe UI", 8.5f, FontStyle.Bold) 
            };
            btnSeries.FlatAppearance.BorderSize = 0;
            btnSeries.Click += (s, e) => {
                string selectedCat = cmbCategories.SelectedItem?.ToString() ?? "TÜMÜ";
                if (selectedCat == "Dolgu")
                {
                    ImportDolguFolder();
                }
                else
                {
                    using (var f = new SeriesManagerForm(_dbService)) { f.ShowDialog(); }
                }
            };

            btnAdd = new Button 
            { 
                Text = "LİSTEYE AT", 
                Dock = DockStyle.Fill, 
                FlatStyle = FlatStyle.Flat, 
                BackColor = Color.FromArgb(46, 117, 89), 
                ForeColor = Color.White, 
                Font = new Font("Segoe UI", 9, FontStyle.Bold)
            };
            btnAdd.FlatAppearance.BorderSize = 0;
            btnAdd.Click += (s, e) => AddToPlaylist();

            pnlLibBtns.Controls.Add(btnAdd, 0, 0);
            pnlLibBtns.Controls.Add(btnRefresh, 1, 0);
            pnlLibBtns.Controls.Add(btnUpload, 0, 1);
            pnlLibBtns.Controls.Add(btnSeries, 1, 1);
            
            pnlLibList.Controls.AddRange(new Control[] { lstLibrary, pnlListHeader, pnlLibBtns });
            
            // grpLib'e panelleri ve cmbCategories'i ekle
            grpLib.Controls.AddRange(new Control[] { pnlLibCategories, pnlLibList, cmbCategories });

            grpPlay = new GroupBox { Text = "PLAYLIST", Dock = DockStyle.Fill, ForeColor = Color.White };
            dgvPlaylist = new DataGridView { 
                Dock = DockStyle.Fill, 
                BackgroundColor = Color.FromArgb(15, 15, 15), 
                ForeColor = Color.Black, 
                BorderStyle = BorderStyle.None, 
                AllowUserToAddRows = false,
                AllowUserToDeleteRows = false,
                AllowUserToResizeRows = false,
                RowHeadersVisible = false,
                SelectionMode = DataGridViewSelectionMode.FullRowSelect,
                MultiSelect = false,
                ReadOnly = false,
                AutoSizeColumnsMode = DataGridViewAutoSizeColumnsMode.Fill,
                AllowDrop = true
            };
            dgvPlaylist.Columns.Add(new DataGridViewTextBoxColumn { Name = "colLock", HeaderText = "Durum", Width = 50, ReadOnly = true, DefaultCellStyle = new DataGridViewCellStyle { Alignment = DataGridViewContentAlignment.MiddleCenter } });
            dgvPlaylist.Columns.Add(new DataGridViewTextBoxColumn { Name = "colStart", HeaderText = "Başlama", Width = 70 });
            dgvPlaylist.Columns.Add(new DataGridViewTextBoxColumn { Name = "colTitle", HeaderText = "Video", FillWeight = 100, ReadOnly = true });
            dgvPlaylist.Columns.Add(new DataGridViewTextBoxColumn { Name = "colAudio", HeaderText = "Ses", Width = 50 });
            dgvPlaylist.Columns.Add(new DataGridViewTextBoxColumn { Name = "colTC", HeaderText = "TC (In/Out)", Width = 110, ReadOnly = true });
            dgvPlaylist.Columns.Add(new DataGridViewTextBoxColumn { Name = "colDuration", HeaderText = "Süre", Width = 70 });
            dgvPlaylist.Columns.Add(new DataGridViewTextBoxColumn { Name = "colEnd", HeaderText = "Bitiş", Width = 70, ReadOnly = true });
            dgvPlaylist.Columns.Add(new DataGridViewTextBoxColumn { Name = "colCategory", HeaderText = "Kategori", Width = 80, ReadOnly = true });
            
            // Enable DoubleBuffered on dgvPlaylist via reflection to eliminate flickering
            try
            {
                typeof(DataGridView).GetProperty("DoubleBuffered", System.Reflection.BindingFlags.Instance | System.Reflection.BindingFlags.NonPublic)
                    ?.SetValue(dgvPlaylist, true, null);
            }
            catch { }
            
            dgvPlaylist.SelectionChanged += DgvPlaylist_SelectionChanged;
            dgvPlaylist.CellEndEdit += DgvPlaylist_CellEndEdit;
            dgvPlaylist.CellBeginEdit += DgvPlaylist_CellBeginEdit;
            dgvPlaylist.CellDoubleClick += DgvPlaylist_CellDoubleClick;
            dgvPlaylist.CellMouseDown += DgvPlaylist_CellMouseDown;
            
            dgvPlaylist.MouseDown += (s, e) => {
                if (e.Button == MouseButtons.Left) {
                    var hit = dgvPlaylist.HitTest(e.X, e.Y);
                    if (hit.Type == DataGridViewHitTestType.Cell && hit.RowIndex >= 0 && hit.RowIndex < _playlistItems.Count) {
                        _draggedRowIndex = hit.RowIndex;
                    }
                }
            };

            dgvPlaylist.MouseMove += (s, e) => {
                if (e.Button == MouseButtons.Left && _draggedRowIndex >= 0) {
                    dgvPlaylist.DoDragDrop(dgvPlaylist.Rows[_draggedRowIndex], DragDropEffects.Move);
                }
            };

            dgvPlaylist.MouseUp += (s, e) => {
                _draggedRowIndex = -1;
            };

            dgvPlaylist.DragEnter += (s, e) => {
                if (e.Data != null && (e.Data.GetDataPresent(typeof(DataGridViewRow)) || e.Data.GetDataPresent(DataFormats.FileDrop) || e.Data.GetDataPresent(typeof(PlaylistItem)) || e.Data.GetDataPresent(typeof(string)))) {
                    e.Effect = e.Data.GetDataPresent(typeof(DataGridViewRow)) ? DragDropEffects.Move : DragDropEffects.Copy;
                } else {
                    e.Effect = DragDropEffects.None;
                }
            };

            dgvPlaylist.DragOver += (s, e) => {
                if (e.Data != null && e.Data.GetDataPresent(typeof(DataGridViewRow))) {
                    e.Effect = DragDropEffects.Move;
                } else if (e.Data != null && (e.Data.GetDataPresent(DataFormats.FileDrop) || e.Data.GetDataPresent(typeof(PlaylistItem)) || e.Data.GetDataPresent(typeof(string)))) {
                    e.Effect = DragDropEffects.Copy;
                } else {
                    e.Effect = DragDropEffects.None;
                }
            };

            dgvPlaylist.DragDrop += async (s, e) => {
                if (e.Data != null && e.Data.GetDataPresent(typeof(DataGridViewRow))) {
                    Point clientPoint = dgvPlaylist.PointToClient(new Point(e.X, e.Y));
                    var hit = dgvPlaylist.HitTest(clientPoint.X, clientPoint.Y);
                    int targetRowIndex = hit.RowIndex;
                    if (_draggedRowIndex >= 0 && targetRowIndex >= 0 && targetRowIndex < _playlistItems.Count && _draggedRowIndex != targetRowIndex) {
                        lock (_playlistItems)
                        {
                            var draggedItem = _playlistItems[_draggedRowIndex];
                            _playlistItems.RemoveAt(_draggedRowIndex);
                            _playlistItems.Insert(targetRowIndex, draggedItem);
                        }
                        _draggedRowIndex = -1;
                        RefreshPlaylistUi();
                        AddLog("Öge sırası başarıyla taşındı.");
                    }
                } else if (e.Data != null && e.Data.GetDataPresent(DataFormats.FileDrop)) {
                    string[]? files = e.Data.GetData(DataFormats.FileDrop) as string[];
                    if (files == null) return;
                    string selectedCat = cmbCategories.SelectedItem?.ToString() ?? "Genel";
                    if (selectedCat == "TÜMÜ") selectedCat = "Genel";
                    string[] vidExts = { ".mp4", ".mkv", ".mov", ".avi", ".wmv", ".webm" };
                    bool dbChanged = false;

                    foreach (string file in files) {
                        try {
                            if (System.IO.File.Exists(file) && vidExts.Contains(System.IO.Path.GetExtension(file).ToLower())) {
                                var item = new PlaylistItem {
                                    Title = System.IO.Path.GetFileNameWithoutExtension(file),
                                    Path = file,
                                    Category = selectedCat
                                };
                                
                                _dbService.AddOrUpdateMedia(item);
                                dbChanged = true;
                                await AddItemToPlaylist(item);
                            }
                        } catch { }
                    }
                    if (dbChanged) LoadLibrary();
                } else if (e.Data != null && e.Data.GetDataPresent(typeof(PlaylistItem))) {
                    var item = (PlaylistItem?)e.Data.GetData(typeof(PlaylistItem));
                    if (item != null) await AddItemToPlaylist(item);
                } else if (e.Data != null && e.Data.GetDataPresent(typeof(string))) {
                    string? itemStr = (string?)e.Data.GetData(typeof(string));
                    if (itemStr != null) {
                        var item = _dbService.GetAllMedia().FirstOrDefault(m => m.Title == itemStr || $"[{m.Category}] {m.Title}" == itemStr);
                        if (item != null) await AddItemToPlaylist(item);
                    }
                }
            };
            
            // Context Menu
            menuPlaylist = new ContextMenuStrip();
            var menuTrim = new ToolStripMenuItem("Edit / Trim", null, (s, e) => OpenTrim());
            var menuMetadata = new ToolStripMenuItem("Metadata Edit", null, (s, e) => OpenMetadataEdit());
            var menuEpg = new ToolStripMenuItem("EPG Dışa Aktar (XML)", null, (s, e) => ExportEpg());
            var menuAdd = new ToolStripMenuItem("Ekle");
            var menuAddLive = new ToolStripMenuItem("Canlı Yayın", null, (s, e) => OpenAddMedia());
            var menuAddLib = new ToolStripMenuItem("Kütüphaneden", null, (s, e) => OpenAddMedia());
            var menuAddWeather = new ToolStripMenuItem("Hava Durumu", null, async (s, e) => {
                var weatherItem = new PlaylistItem
                {
                    Title = "Canlı Hava Durumu Bülteni",
                    Category = "HAVA DURUMU",
                    Duration = TimeSpan.Zero
                };
                await AddItemToPlaylist(weatherItem);
            });
            menuAdd.DropDownItems.AddRange(new ToolStripItem[] { menuAddLive, menuAddLib, menuAddWeather });
            var menuDelete = new ToolStripMenuItem("Programı İptal Et (Sil)", null, (s, e) => { 
                int selIdx = GetPlaylistSelectedIndex();
                if (selIdx != -1) {
                    lock (_playlistItems)
                    {
                        _playlistItems.RemoveAt(selIdx); 
                    }
                    RefreshPlaylistUi();
                } 
            });
            menuPlaylist.Items.AddRange(new ToolStripItem[] { menuTrim, menuMetadata, new ToolStripSeparator(), menuAdd, menuDelete });
            dgvPlaylist.ContextMenuStrip = menuPlaylist;

            grpPlay.Controls.Add(dgvPlaylist);

            Panel pnlMainControls = new Panel { Dock = DockStyle.Right, Width = 150, Padding = new Padding(10) };
            btnTake = new Button { Text = "YAYINA VER", Dock = DockStyle.Top, Height = 100, FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(0, 120, 215), Font = new Font("Segoe UI", 12, FontStyle.Bold) };
            btnTake.Click += (s, e) => StartProgram();

            btnAiPlay = new Button { Text = "AKILLI KUŞAK PLANLA", Dock = DockStyle.Top, Height = 60, FlatStyle = FlatStyle.Flat, BackColor = Color.Purple, Font = new Font("Segoe UI", 11, FontStyle.Bold), ForeColor = Color.White, Margin = new Padding(0, 10, 0, 0) };
            btnAiPlay.Click += async (s, e) => await GenerateAiPlaylist();

            lblStatus = new Label { Text = "HAZIR", Dock = DockStyle.Top, Height = 30, TextAlign = ContentAlignment.MiddleCenter, Font = new Font("Segoe UI", 10, FontStyle.Bold), ForeColor = Color.White };
            btnSettings = new Button { Text = "AYARLAR", Dock = DockStyle.Bottom, Height = 40, FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(50, 50, 50), ForeColor = Color.White };
            btnSettings.Click += (s, e) => {
                using (var sf = new SettingsForm(_config, categories, _libVLC)) {
                    if (sf.ShowDialog() == DialogResult.OK) {
                        SaveConfig();
                        LoadLogos();
                        _rtmpReceiver.StartAll(); // Ayarlar değişince alıcıları yeniden başlat
                        AddLog("Ayarlar güncellendi.");
                    }
                }
            };
            
            btnWeather = new Button { Text = "HAVA DURUMU (CG)", Dock = DockStyle.Bottom, Height = 40, FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(40, 40, 40), ForeColor = Color.White };
            btnWeather.Click += (s, e) => {
                ToggleWeatherOverlay(!_config.WeatherEnabled);
                UpdateButtonWeatherUi();
            };

            btnRtuk = new Button { Text = "RTÜK YÖNETİMİ", Dock = DockStyle.Bottom, Height = 40, FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(168, 85, 247), ForeColor = Color.White };
            btnRtuk.Click += (s, e) => {
                using (var rf = new RtukManagerForm(this, _dbService, _rtukSpotService)) {
                    rf.ShowDialog();
                }
            };

            chkRtukAutoPlay = new CheckBox { 
                Text = "RTÜK Kurallarına Uy", 
                Dock = DockStyle.Bottom, 
                Height = 30, 
                ForeColor = Color.White,
                Checked = _config.RtukAutoPlaySpots
            };
            chkRtukAutoPlay.CheckedChanged += (s, e) => {
                _config.RtukAutoPlaySpots = chkRtukAutoPlay.Checked;
                SaveConfig();
                AddLog($"RTÜK Kurallarına Uyumu: {(_config.RtukAutoPlaySpots ? "AKTİF" : "PASİF")}");
            };
            
            ContextMenuStrip menuWeather = new ContextMenuStrip();
            var menuSyncWeather = new ToolStripMenuItem("Canlı Meteoroloji Güncelle (MGM Flaş)", null, async (s, e) => {
                try {
                    await SyncWeatherFromOnlineAsync();
                } catch (Exception ex) {
                    AddLog($"Hava durumu canlı güncelleme hatası: {ex.Message}");
                }
            });
            var menuLocalOnlyToggle = new ToolStripMenuItem("Sadece Yerel Şehirler Dön", null, (s, e) => {
                _config.WeatherLocalOnly = !_config.WeatherLocalOnly;
                SaveConfig();
                AddLog($"Hava Durumu Rotasyonu: {(_config.WeatherLocalOnly ? "Sadece Yerel (İlçeler)" : "Tüm Şehirler (Yerel + Ulusal)")}");
            });
            menuWeather.Items.AddRange(new ToolStripItem[] { menuSyncWeather, menuLocalOnlyToggle });
            btnWeather.ContextMenuStrip = menuWeather;

            lblClockBottom = new Label { Text = "00:00:00", Dock = DockStyle.Bottom, Height = 40, TextAlign = ContentAlignment.MiddleCenter, Font = new Font("Consolas", 14, FontStyle.Bold), ForeColor = Color.Yellow };
            pnlMainControls.Controls.AddRange(new Control[] { btnTake, btnAiPlay, lblStatus, btnSettings, btnWeather, btnRtuk, chkRtukAutoPlay, lblClockBottom });

            pnlMiddle.Controls.AddRange(new Control[] { grpPlay, grpLib, pnlMainControls });

            txtLogs = new RichTextBox { Dock = DockStyle.Bottom, Height = 100, BackColor = Color.Black, ForeColor = Color.Lime, BorderStyle = BorderStyle.None, ReadOnly = true, Font = new Font("Consolas", 8) };

            this.Controls.AddRange(new Control[] { pnlMiddle, pnlTop, txtLogs });
        }

        private Button CreateControlBtn(string text, int x, int w)
        {
            return new Button { 
                Text = text, Location = new Point(x, 0), Size = new Size(w, 40), 
                FlatStyle = FlatStyle.Flat, FlatAppearance = { BorderSize = 0 },
                BackColor = Color.FromArgb(45, 45, 45), ForeColor = Color.White, Font = new Font("Segoe UI", 10, FontStyle.Bold)
            };
        }


        private async Task AddItemToPlaylist(PlaylistItem item)
        {
            if (item.Category == "HAVA DURUMU" && (item.Duration == TimeSpan.Zero || item.ExpectedDuration == null))
            {
                int recommendedSeconds = GetRecommendedWeatherDuration();
                item.Duration = TimeSpan.FromSeconds(recommendedSeconds);
                item.ExpectedDuration = item.Duration;
                AddLog($"HAVA DURUMU: Önerilen bülten süresi otomatik olarak hesaplandı: {recommendedSeconds} saniye.");
            }

            int selIdx = GetPlaylistSelectedIndex();
            bool inserted = false;
            lock (_playlistItems)
            {
                if (selIdx >= 0 && selIdx < _playlistItems.Count)
                {
                    _playlistItems.Insert(selIdx + 1, item);
                    inserted = true;
                }
                else
                {
                    _playlistItems.Add(item);
                }
            }

            RefreshPlaylistUi();

            if (inserted)
            {
                AddLog($"{item.Title} seçili ögenin altına eklendi.");
                // Yeni eklenen satırı seçelim
                if (selIdx + 1 < dgvPlaylist.Rows.Count)
                {
                    dgvPlaylist.ClearSelection();
                    dgvPlaylist.Rows[selIdx + 1].Selected = true;
                }
            }
            else
            {
                AddLog($"{item.Title} listeye eklendi.");
            }

            if (item.Duration == TimeSpan.Zero && !item.Path.Contains("://"))
            {
                AddLog($"{item.Title} süresi taranıyor...");
                item.Duration = await _mediaInfoService.GetDurationAsync(item.Path);
                item.ExpectedDuration = item.Duration;
                
                // Listeyi yenile (Süreyi göstermesi için)
                lock (_playlistItems)
                {
                    int idx = _playlistItems.IndexOf(item);
                    if (idx != -1) {
                        _playlistItems[idx] = item;
                    }
                }
                RefreshPlaylistUi();
                
                // Veritabanını da güncelle ki bir dahaki sefere taramasın
                _dbService.AddOrUpdateMedia(item);
                AddLog($"{item.Title} süresi bulundu: {item.Duration:hh\\:mm\\:ss}");
            }

            if (_config.EpgEnabled) AutoExportEpg();
        }

        private void AutoExportEpg()
        {
            try {
                string path = string.IsNullOrEmpty(_config.EpgPath) ? Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "epg.xml") : _config.EpgPath;
                StringBuilder sb = new StringBuilder();
                sb.AppendLine("<?xml version=\"1.0\" encoding=\"UTF-8\"?>");
                sb.AppendLine("<tv>");
                DateTime current = DateTime.Now;
                List<PlaylistItem> snapshot;
                lock (_playlistItems)
                {
                    snapshot = _playlistItems.ToList();
                }
                foreach (PlaylistItem item in snapshot) {
                    DateTime start = item.ScheduledTime ?? current;
                    DateTime end = start.Add(item.Duration > TimeSpan.Zero ? item.Duration : TimeSpan.FromMinutes(30));
                    sb.AppendLine($"  <programme start=\"{start:yyyyMMddHHmmss}\" stop=\"{end:yyyyMMddHHmmss}\">");
                    sb.AppendLine($"    <title>{item.Title}</title>");
                    sb.AppendLine($"    <category>{item.Category}</category>");
                    sb.AppendLine($"    <desc>{item.Description}</desc>");
                    sb.AppendLine("  </programme>");
                    current = end;
                }
                sb.AppendLine("</tv>");
                File.WriteAllText(path, sb.ToString());
            } catch { }
        }

        private string GetFullPath(string item)
        {
            if (item.StartsWith("[")) {
                int endIdx = item.IndexOf("]");
                string cat = item.Substring(1, endIdx - 1);
                string fileName = item.Substring(endIdx + 2);
                return Path.Combine(mediaPath, cat, fileName);
            }
            return Path.Combine(mediaPath, item);
        }


        private async void OpenAddMedia()
        {
            using (var am = new AddMediaForm(mediaPath, categories, _config)) {
                if (am.ShowDialog() == DialogResult.OK && am.ResultItem != null) {
                    await AddItemToPlaylist(am.ResultItem);
                }
            }
        }



        private void PlayItemAt(int index)
        {
            PlaylistItem? item = null;
            lock (_playlistItems)
            {
                if (index < 0 || index >= _playlistItems.Count) return;
                item = _playlistItems[index];
            }
            if (item == null) return;

            // Döngü Kontrolü (Eğer aynı öğe 3 saniye içinde tekrar başlatılmaya çalışılıyorsa bir hata vardır)
            if (_currentItem == item && (DateTime.Now - _lastPlayStartTime).TotalSeconds < 3)
            {
                _consecutivePlaybackFailures++;
                AddLog($"UYARI: '{item.Title}' için yayın döngüsü tespit edildi! Dolguya geçiliyor...");
                PlayFiller();
                return;
            }

            if (_consecutivePlaybackFailures >= 3)
            {
                AddLog("CRITICAL: Üst üste 3 kez oynatma başarısız oldu! Acil durum yerel dolgu yayını başlatılıyor.");
                _consecutivePlaybackFailures = 0;
                PlayFiller();
                return;
            }

            try {
                LogPreviousPlaybackIfNeeded();

                _currentItem = item;
                _isFillerPlaying = false;
                _lastPlayStartTime = DateTime.Now;
                
                AddLog($"YAYIN BAŞLATILIYOR: {item.Title}");
                
                _programPlayer.Stop();
                StopPgmNdi();
                lock (_vlcLock) { _renderEngine.VideoFrame = null; }

                bool isNdiSource = item.Category == "CANLI" && !item.Path.Contains("://") && !File.Exists(item.Path);

                if (_config.NdiEnabled)
                {
                    if (_ndiManager != null) _ndiManager.Dispose();
                    _ndiManager = new NdiManager(_config.NdiName);
                    _ndiManager.AudioDelayMs = _config.NdiAudioDelayMs;
                }

                if (isNdiSource)
                {
                    AddLog($"NDI KAYNAĞI BAĞLANILIYOR: {item.Path}");
                    _lastNdiFrameTime = DateTime.Now;
                    StartPgmNdi(item.Path);
                }
                else
                {
                    bool isWeatherBulletin = item.Category == "HAVA DURUMU";
                    string playPath = item.Path;

                    if (!isWeatherBulletin && IsNetworkPath(item.Path))
                    {
                        string cachedPath = GetCachedPath(item.Path);
                        if (File.Exists(cachedPath))
                        {
                            playPath = cachedPath;
                            AddLog($"AĞ KESİNTİSİZLİK DESTEĞİ: Yayın yerel SSD ön-belleğinden (Prefetch) oynatılıyor: {item.Title}");
                        }
                    }
                    
                    if (isWeatherBulletin)
                    {
                        // Play a background filler video in VLC so NDI/frames keep flowing behind our bulletin vector painter
                        string fillerPath = Path.Combine(mediaPath, "Dolgu");
                        var files = Directory.Exists(fillerPath) ? System.IO.Directory.GetFiles(fillerPath, "*.*")
                            .Where(s => s.EndsWith(".mp4", System.StringComparison.OrdinalIgnoreCase) || 
                                        s.EndsWith(".mkv", System.StringComparison.OrdinalIgnoreCase) || 
                                        s.EndsWith(".mov", System.StringComparison.OrdinalIgnoreCase) || 
                                        s.EndsWith(".avi", System.StringComparison.OrdinalIgnoreCase)).ToList() : new System.Collections.Generic.List<string>();
                        if (files.Count > 0)
                        {
                            playPath = files[0];
                        }
                        else
                        {
                            var allMedia = _dbService.GetAllMedia();
                            if (allMedia.Count > 0) playPath = allMedia[0].Path;
                        }
                    }

                    if (!isWeatherBulletin && !System.IO.File.Exists(playPath) && !playPath.Contains("://")) {
                        AddLog($"HATA: Dosya bulunamadı -> {playPath}");
                        PlayNextOrFiller();
                        return;
                    }

                    _programPlayer.SetVideoFormatCallbacks(VlcVideoFormatCallback, null);
                    _programPlayer.SetVideoCallbacks(VlcLockCallback, null, VlcDisplayCallback);
                    
                    // Yerel dosyalar için FromPath, URL'ler için FromLocation kullan
                    Media media;
                    if (playPath.Contains("://"))
                        media = new Media(_programLibVLC, playPath, FromType.FromLocation);
                    else
                        media = new Media(_programLibVLC, playPath, FromType.FromPath);
                    
                    // --- Çıkış ve Yayın Ayarları (sout) ---
                    string? soutStr = GetSoutString();
                    if (!string.IsNullOrEmpty(soutStr)) {
                        media.AddOption($":sout={soutStr}");
                        AddLog($"DEBUG: PGM Sout -> {soutStr}");
                    }
                    media.AddOption(":sout-keep");
                    media.AddOption(":no-osd"); // OSD'yi kapat (VLC yazılarını engelle)
                    media.AddOption(":no-video-title-show"); // Video başlığını gösterme

                    // Ses Normalizasyonu
                    if (_config.AudioNormalization)
                    {
                        media.AddOption(":audio-filter=compressor");
                    }

                    long startMs = item.ResumeTime > 0 ? item.ResumeTime : item.StartTime;
                    if (startMs > 0) media.AddOption($":start-time={startMs / 1000.0}");
                    if (item.EndTime > 0) media.AddOption($":stop-time={item.EndTime / 1000.0}");
                    
                    if (int.TryParse(item.AudioTrack, out int trk) && trk >= 1) {
                        media.AddOption($":audio-track={trk - 1}");
                    }
                    else if (item.AudioTrack?.ToLowerInvariant() == "all" || item.AudioTrack?.ToLowerInvariant() == "hepsi") {
                        media.AddOption(":sout-all");
                    }
                    
                    _programPlayer.Media = media;
                    _programPlayer.Mute = false;
                    _programPlayer.Volume = 100;

                    string normSuffix = _config.AudioNormalization ? " - [Ses Kompresörü Aktif]" : "";
                    AddLog($"YAYIN BAŞLADI: {item.Title}{normSuffix}");
                    FileLogHelper.SafeAppendAllText("vlc_audio.log", $"[{DateTime.Now:HH:mm:ss}] START_PLAY: {item.Title}{normSuffix}\n");

                    // RTÜK Film İsmi Gösterimi
                    if (item.HasSubtitles) {
                        _programPlayer.SetMarqueeInt(VideoMarqueeOption.Enable, 1);
                        _programPlayer.SetMarqueeString(VideoMarqueeOption.Text, item.Title);
                        _programPlayer.SetMarqueeInt(VideoMarqueeOption.Size, 30);
                        _programPlayer.SetMarqueeInt(VideoMarqueeOption.Position, 8); // Alt Sağ
                        _programPlayer.SetMarqueeInt(VideoMarqueeOption.Opacity, 180);
                        _programPlayer.SetMarqueeInt(VideoMarqueeOption.Color, 0xFFFFFF);
                    } else {
                        _programPlayer.SetMarqueeInt(VideoMarqueeOption.Enable, 0);
                    }

                    if (!_programPlayer.Play())
                    {
                        AddLog($"HATA: '{item.Title}' oynatılamadı! (VLC Play False döndü)");
                        PlayNextOrFiller();
                        return;
                    }
                }

                btnTake.BackColor = Color.Red;
                lblStatus.Text = "YAYINDA";
                lblStatus.ForeColor = Color.Red;
            } catch (Exception ex) {
                AddLog("Yayın başlatma hatası: " + ex.Message);
            }
        }

        private DateTime _lastSeriesCheck = DateTime.MinValue;
        private void CheckSeriesSchedules(DateTime now)
        {
            if ((now - _lastSeriesCheck).TotalSeconds < 30) return;
            _lastSeriesCheck = now;

            int currentDayVal = (int)now.DayOfWeek;
            int myDayIdx = currentDayVal == 0 ? 6 : currentDayVal - 1; // Pzt=0, Sal=1...
            
            var seriesList = _dbService.GetAllSeriesSchedules();
            bool addedNew = false;
            
            foreach (var series in seriesList)
            {
                if (string.IsNullOrWhiteSpace(series.DaysOfWeek)) continue;
                var days = series.DaysOfWeek.Split(',');
                
                if (days.Contains(myDayIdx.ToString()))
                {
                    DateTime scheduledDateTime = now.Date.Add(series.PlayTime);
                    
                    // Eğer yayın saati geçmişse es geç
                    if (now > scheduledDateTime.AddMinutes(10)) continue;

                    // Bu dizinin bugünkü bölümü playlist'te var mı?
                    bool exists = false;
                    lock (_playlistItems)
                    {
                        exists = _playlistItems.Any(p => 
                            p.ScheduledTime.HasValue && 
                            p.ScheduledTime.Value == scheduledDateTime && 
                            p.Title.StartsWith(series.SeriesName));
                    }

                    if (!exists)
                    {
                        try {
                            if (Directory.Exists(series.FolderPath))
                            {
                                var files = Directory.GetFiles(series.FolderPath, "*.*", SearchOption.TopDirectoryOnly)
                                    .Where(s => s.EndsWith(".mp4", StringComparison.OrdinalIgnoreCase) || 
                                                s.EndsWith(".mkv", StringComparison.OrdinalIgnoreCase) ||
                                                s.EndsWith(".ts", StringComparison.OrdinalIgnoreCase) ||
                                                s.EndsWith(".webm", StringComparison.OrdinalIgnoreCase) ||
                                                s.EndsWith(".mov", StringComparison.OrdinalIgnoreCase))
                                    .OrderBy(f => f)
                                    .ToList();

                                if (files.Count > series.LastPlayedEpisode)
                                {
                                    string nextEpisode = files[series.LastPlayedEpisode];
                                    
                                    var item = new PlaylistItem {
                                        Title = $"{series.SeriesName} - Bölüm {series.LastPlayedEpisode + 1}",
                                        Path = nextEpisode,
                                        Category = series.TargetCategory,
                                        ScheduledTime = scheduledDateTime
                                    };
                                    
                                    lock (_playlistItems)
                                    {
                                        _playlistItems.Add(item);
                                    }
                                    addedNew = true;
                                    
                                    // Veritabanını güncelle ve LastPlayedEpisode artır
                                    series.LastPlayedEpisode++;
                                    _dbService.SaveSeriesSchedule(series);
                                    
                                    AddLog($"DİZİ YAKALANDI: {item.Title}. Sıraya eklendi!");
                                }
                            }
                        } catch (Exception ex) {
                            AddLog($"Dizi Hatası ({series.SeriesName}): {ex.Message}");
                        }
                    }
                }
            }
            if(addedNew) {
                RefreshPlaylistUi();
            }
        }

        private void CheckScheduleAndWatchdog()
        {
            DateTime now = DateTime.Now;

            // Hava Durumu 6 Saatte Bir Otomatik Güncelleme
            if (_config.WeatherEnabled && _config.WeatherCities != null && _config.WeatherCities.Count > 0)
            {
                if (_config.WeatherLastSyncTime == DateTime.MinValue || 
                    (now - _config.WeatherLastSyncTime).TotalHours >= 6.0)
                {
                    _config.WeatherLastSyncTime = now;
                    SaveConfig();

                    Task.Run(async () => {
                        try {
                            await SyncWeatherFromOnlineAsync();
                        } catch (Exception ex) {
                            AddLog($"Hava durumu otomatik güncellemede hata oluştu: {ex.Message}");
                        }
                    });
                }
            }

            // RTÜK Otomatik Günlük Senkronizasyon (Günde 1 kez)
            if (_config.RtukAutoPlaySpots)
            {
                if (_config.RtukLastSyncTime.Date < now.Date || _config.RtukLastSyncTime == DateTime.MinValue)
                {
                    _config.RtukLastSyncTime = now;
                    SaveConfig();

                    Task.Run(async () => {
                        try {
                            await SyncRtukSpotsDailyAsync();
                        } catch (Exception ex) {
                            AddLog($"RTÜK otomatik günlük güncellemede hata oluştu: {ex.Message}");
                        }
                    });
                }
            }

            CheckSeriesSchedules(now);

            // Oynatma kararlılık takibi: Yayın 5 saniyeyi başarılı geçerse ardışık hata sayacını sıfırla
            if (_currentItem != null && _programPlayer != null && _programPlayer.IsPlaying)
            {
                if ((now - _lastPlayStartTime).TotalSeconds > 5.0 && _consecutivePlaybackFailures > 0)
                {
                    _consecutivePlaybackFailures = 0;
                }
            }

            // 1. Sabit Saat Kontrolü (Fixed Schedule)
            int fixedPlayIdx = -1;
            string fixedTitle = "";
            lock (_playlistItems)
            {
                for (int i = 0; i < _playlistItems.Count; i++)
                {
                    var item = _playlistItems[i];
                    if (item.ScheduledTime.HasValue)
                    {
                        // Eğer saati geldiyse ve şu an o oynamıyorsa (veya dolgu oynuyorsa) başlat
                        if (Math.Abs((item.ScheduledTime.Value - now).TotalSeconds) < 2)
                        {
                            if (_currentItem != item)
                            {
                                fixedPlayIdx = i;
                                fixedTitle = item.Title;
                                break;
                            }
                        }
                    }
                }
            }
            if (fixedPlayIdx != -1)
            {
                AddLog($"SABİT SAAT GELDİ: {fixedTitle}");
                PlayItemAt(fixedPlayIdx);
                return;
            }

            // 2. Watchdog (Canlı Yayın Kesintisi)
            if (_currentItem != null && _currentItem.Category == "CANLI")
            {
                bool signalLost = false;
                if (_pgmNdiRecv != IntPtr.Zero)
                {
                    // NDI Sinyal Kontrolü (Son 3 saniyede kare gelmediyse)
                    if ((now - _lastNdiFrameTime).TotalSeconds > 3) signalLost = true;
                }
                else if (_programPlayer == null || _programPlayer.State == VLCState.Stopped || _programPlayer.State == VLCState.Error)
                {
                    // RTMP/HLS Sinyal Kontrolü
                    signalLost = true;
                }

                if (signalLost)
                {
                    AddLog($"SİNYAL KAYBI TESPİT EDİLDİ: {_currentItem.Title}");
                    PlayNextOrFiller();
                }
            }

            // 2.5 HAVA DURUMU (Sanal Bülten Süre Kontrolü)
            if (_currentItem != null && _currentItem.Category == "HAVA DURUMU")
            {
                double secondsPlayed = (now - _lastPlayStartTime).TotalSeconds;
                double maxDuration = _currentItem.Duration.TotalSeconds > 0 ? _currentItem.Duration.TotalSeconds : 30.0;
                if (secondsPlayed >= maxDuration)
                {
                    AddLog($"HAVA DURUMU BÜLTENİ TAMAMLANDI: {_currentItem.Title} ({maxDuration} sn)");
                    PlayNextOrFiller();
                    return;
                }
            }

            // 2.6 DOLGU ve HAVA DURUMU İÇİN ANLIK KESME KONTROLÜ
            if (_isFillerPlaying || (_currentItem != null && (_currentItem.Category == "Dolgu" || _currentItem.Category == "HAVA DURUMU")))
            {
                int nextIdx = GetPlaylistSelectedIndex() + 1;
                PlaylistItem? nextItem = null;
                lock (_playlistItems)
                {
                    if (nextIdx >= 0 && nextIdx < _playlistItems.Count)
                    {
                        nextItem = _playlistItems[nextIdx];
                    }
                }
                if (nextItem != null && nextItem.ScheduledTime.HasValue)
                {
                    if (now >= nextItem.ScheduledTime.Value.AddSeconds(-1))
                    {
                        AddLog($"DOLGU KESİLDİ: Sabit saatli '{nextItem.Title}' yayın saati geldiği için yayına alınıyor.");
                        PlayItemAt(nextIdx);
                        return;
                    }
                }
            }

            // 3. Normal Video veya Dolgu Bitiş Kontrolü
            if (_currentItem != null || _isFillerPlaying)
            {
                if (_programPlayer != null && _programPlayer.State == VLCState.Ended)
                {
                    PlayNextOrFiller();
                }
            }

            // --- ADVANCED WATCHDOG IMPLEMENTATION ---
            try
            {
                // Dead Air Watchdog
                ProcessDeadAirWatchdog();

                // Event Automation Watchdog - Disabled per user request
                // ProcessEventAutomation();

                // Overlay Timeline Check (if active item is playing)
                if (_currentItem != null && _programPlayer != null && _programPlayer.State == VLCState.Playing)
                {
                    double elapsed = (DateTime.Now - _lastPlayStartTime).TotalSeconds;
                    ProcessOverlayTimeline(elapsed);
                }

                // Secondary backup check
                CheckSecondaryBackupChannel();
            }
            catch { }
        }

        private DateTime _lastPlayStartTime = DateTime.MinValue;

        private string? GetBestFillerForGap(TimeSpan gap)
        {
            if (gap <= TimeSpan.Zero) return null;

            var dolguMedia = _dbService.GetAllMedia("Dolgu");
            if (dolguMedia == null || dolguMedia.Count == 0)
            {
                dolguMedia = _dbService.GetAllMedia().Where(m => m.Category != null && m.Category.Trim().Equals("Dolgu", StringComparison.OrdinalIgnoreCase)).ToList();
            }

            string fillerPath = Path.Combine(mediaPath, "Dolgu");
            var localFillerFiles = Directory.Exists(fillerPath) ? Directory.GetFiles(fillerPath, "*.*")
                .Where(s => s.EndsWith(".mp4", StringComparison.OrdinalIgnoreCase) || 
                            s.EndsWith(".mkv", StringComparison.OrdinalIgnoreCase) || 
                            s.EndsWith(".webm", StringComparison.OrdinalIgnoreCase) || 
                            s.EndsWith(".mov", StringComparison.OrdinalIgnoreCase) || 
                            s.EndsWith(".avi", StringComparison.OrdinalIgnoreCase)).ToList() : new List<string>();

            var candidates = new List<Tuple<string, TimeSpan>>();

            foreach (var item in dolguMedia)
            {
                if (item.Duration > TimeSpan.Zero)
                {
                    candidates.Add(new Tuple<string, TimeSpan>(item.Path, item.Duration));
                }
            }

            foreach (var file in localFillerFiles)
            {
                if (!candidates.Any(c => c.Item1.Equals(file, StringComparison.OrdinalIgnoreCase)))
                {
                    var dbRecord = _dbService.GetAllMedia().FirstOrDefault(m => m.Path.Equals(file, StringComparison.OrdinalIgnoreCase));
                    if (dbRecord != null && dbRecord.Duration > TimeSpan.Zero)
                    {
                        candidates.Add(new Tuple<string, TimeSpan>(file, dbRecord.Duration));
                    }
                    else
                    {
                        candidates.Add(new Tuple<string, TimeSpan>(file, TimeSpan.FromMinutes(3)));
                    }
                }
            }

            if (candidates.Count == 0) return null;

            var sortedCandidates = candidates
                .OrderBy(c => Math.Abs((c.Item2 - gap).TotalSeconds))
                .ToList();

            var best = sortedCandidates.FirstOrDefault();
            if (best != null)
            {
                AddLog($"AKILLI DOLGU SEÇİMİ: Gap süresi '{gap:hh\\:mm\\:ss}' için en uygun dolgu videosu seçildi: {Path.GetFileName(best.Item1)} (Süre: {best.Item2:hh\\:mm\\:ss}, Fark: {Math.Abs((best.Item2 - gap).TotalSeconds):0.0} sn)");
                return best.Item1;
            }

            return null;
        }

        private void PlayNextOrFiller()
        {
            // Eğer son yayın başlatma üzerinden 1.5 saniye geçmediyse ve tekrar çağrılıyorsa, 
            // muhtemelen bir hata döngüsü vardır. Durdurup dolguya geçelim.
            if ((DateTime.Now - _lastPlayStartTime).TotalSeconds < 1.5)
            {
                AddLog("UYARI: Yayın döngüsü tespit edildi, dolguya geçiliyor.");
                PlayFiller();
                return;
            }

            // Stop işlemini asenkron yapalım ki UI kilitlenmesin
            Task.Run(() => {
                _programPlayer.Stop();
                StopPgmNdi();
                
                this.BeginInvoke(new Action(() => {
                    // Bir sonraki öğeyi bul
                    int currentIdx = -1;
                    int playlistCount = 0;
                    PlaylistItem? nextItem = null;
                    lock (_playlistItems)
                    {
                        playlistCount = _playlistItems.Count;
                        if (_currentItem != null)
                        {
                            for (int i = 0; i < playlistCount; i++)
                            {
                                if (_playlistItems[i] == _currentItem) { currentIdx = i; break; }
                            }
                        }

                        int nextIdx = currentIdx + 1;
                        if (nextIdx < playlistCount)
                        {
                            nextItem = _playlistItems[nextIdx];
                        }
                    }

                    int nextIdxToPlay = currentIdx + 1;

                    if (nextItem != null)
                    {
                        if (nextItem.ScheduledTime.HasValue && nextItem.ScheduledTime.Value > DateTime.Now)
                        {
                            TimeSpan gap = nextItem.ScheduledTime.Value - DateTime.Now;
                            PlayFiller(gap);
                        }
                        else
                        {
                            PlayItemAt(nextIdxToPlay);
                        }
                    }
                    else
                    {
                        // Bir sonraki tam saate kadar olan boşluğu hesapla ve dolgu koy
                        DateTime nowLocal = DateTime.Now;
                        DateTime nextHour = nowLocal.Date.AddHours(nowLocal.Hour + 1);
                        TimeSpan gap = nextHour - nowLocal;
                        PlayFiller(gap);
                    }
                }));
            });
        }

        private void PlayFiller(TimeSpan? gap = null)
        {
            if (_isFillerPlaying && _programPlayer.State == VLCState.Playing) return;

            // Eğer RTÜK kurallarına uy aktifse ve eksik/zorunlu kamu spotumuz varsa onu öncelikli oynat!
            if (_config.RtukAutoPlaySpots)
            {
                var pendingSpot = _rtukSpotService.GetPendingRtukSpot();
                if (pendingSpot != null)
                {
                    AddLog($"RTÜK KAMU SPOTU ZORUNLULUĞU: Kanun {pendingSpot.KanunNo} kapsamındaki kamu spotu yayına veriliyor: {pendingSpot.KurumAdi}");
                    PlayRtukSpot(pendingSpot);
                    return;
                }
            }

            // %25 ihtimalle hava durumunu dolgu olarak araya sokabiliriz (hava durumu aktifse)
            Random fillerRnd = new Random();
            if (_config.WeatherEnabled && fillerRnd.Next(100) < 25)
            {
                AddLog("DOLGU SİSTEMİ: Hava Durumu bülteni dolgu olarak yayına veriliyor.");
                PlayWeatherAsFiller();
                return;
            }

            string? randomFiller = null;

            // Eğer hedef gap süresi varsa, en uygun dolguyu seç
            if (gap.HasValue && gap.Value > TimeSpan.Zero)
            {
                randomFiller = GetBestFillerForGap(gap.Value);
            }

            if (string.IsNullOrEmpty(randomFiller))
            {
                string fillerPath = Path.Combine(mediaPath, "Dolgu");
                if (!Directory.Exists(fillerPath)) Directory.CreateDirectory(fillerPath);

                var files = Directory.GetFiles(fillerPath, "*.*")
                    .Where(s => s.EndsWith(".mp4", StringComparison.OrdinalIgnoreCase) || 
                                s.EndsWith(".mkv", StringComparison.OrdinalIgnoreCase) || 
                                s.EndsWith(".webm", StringComparison.OrdinalIgnoreCase) || 
                                s.EndsWith(".mov", StringComparison.OrdinalIgnoreCase) || 
                                s.EndsWith(".avi", StringComparison.OrdinalIgnoreCase)).ToList();

                if (files.Count > 0)
                {
                    Random rnd = new Random();
                    randomFiller = files[rnd.Next(files.Count)];
                }
                else
                {
                    // Dolgu klasörü boşsa kütüphaneden rastgele bir şey seç (Acil durum yedeği)
                    var allMedia = _dbService.GetAllMedia();
                    if (allMedia.Count > 0)
                    {
                        Random rnd = new Random();
                        var libItem = allMedia[rnd.Next(allMedia.Count)];
                        randomFiller = libItem.Path;
                        AddLog($"UYARI: Dolgu klasörü boş, kütüphaneden yedek seçildi: {libItem.Title}");
                    }
                }
            }

            if (!string.IsNullOrEmpty(randomFiller))
            {
                LogPreviousPlaybackIfNeeded();
                AddLog($"DOLGU YAYINI BAŞLATILDI: {Path.GetFileName(randomFiller)}");
                
                _programPlayer.SetVideoFormatCallbacks(VlcVideoFormatCallback, null);
                _programPlayer.SetVideoCallbacks(VlcLockCallback, null, VlcDisplayCallback);
                
                Media media;
                if (randomFiller.Contains("://"))
                    media = new Media(_programLibVLC, randomFiller, FromType.FromLocation);
                else
                    media = new Media(_programLibVLC, randomFiller, FromType.FromPath);
                
                // Dolgu için de aynı yayın ayarlarını uygula
                string? soutStr = GetSoutString();
                if (!string.IsNullOrEmpty(soutStr)) {
                    media.AddOption($":sout={soutStr}");
                    AddLog($"DEBUG: Dolgu Sout -> {soutStr}");
                }
                media.AddOption(":sout-keep");
                media.AddOption(":no-osd");

                if (_config.AudioNormalization) media.AddOption(":audio-filter=compressor");

                _programPlayer.Media = media;
                _programPlayer.Mute = false;
                _programPlayer.Volume = 100;

                string normSuffix = _config.AudioNormalization ? " - [Ses Kompresörü Aktif]" : "";
                FileLogHelper.SafeAppendAllText("vlc_audio.log", $"[{DateTime.Now:HH:mm:ss}] START_FILLER: {Path.GetFileName(randomFiller)}{normSuffix}\n");
                AddLog($"OTOMATİK DOLGU BAŞLADI: {Path.GetFileName(randomFiller)}{normSuffix}");

                _programPlayer.Play();
                _lastPlayStartTime = DateTime.Now;
                
                _isFillerPlaying = true;
                _currentItem = null;
            }
            else
            {
                AddLog("HATA: Oynatılacak hiçbir video (Dolgu veya Kütüphane) bulunamadı!");
                lblStatus.Text = "SİYAH EKRAN";
                lblStatus.ForeColor = Color.Orange;
            }
        }

        private string? GetSoutString()
        {
            bool isRtmp = _config.RtmpEnabled && !string.IsNullOrEmpty(_config.RtmpUrl);
            bool isUdp = _config.UdpEnabled && !string.IsNullOrEmpty(_config.UdpUrl);
            bool isSrt = _config.SrtEnabled && !string.IsNullOrEmpty(_config.SrtUrl);
            bool isHls = _config.HlsEnabled && !string.IsNullOrEmpty(_config.HlsPath);
            bool isSdi = _config.SdiEnabled && !string.IsNullOrEmpty(_config.SdiCard);

            // Eğer hiçbir harici yayın aktif değilse sout kullanma (vmem/display varsayılan çalışır)
            if (!isRtmp && !isUdp && !isSrt && !isHls && !isSdi) return null;

            List<string> transcodeOpts = new List<string>();
            
            // Görüntü Ayarları
            string[] res = _config.OutputResolution.Split('x');
            if (res.Length == 2) {
                transcodeOpts.Add($"width={res[0]}");
                transcodeOpts.Add($"height={res[1]}");
            }
            transcodeOpts.Add("vcodec=h264");
            transcodeOpts.Add("vb=4000");
            transcodeOpts.Add("fps=25");
            
            // Ses Ayarları - MPGA (MPEG Audio) en uyumlu VLC kodeğidir
            transcodeOpts.Add("acodec=mpga");
            transcodeOpts.Add("ab=192");
            transcodeOpts.Add("samplerate=48000");
            transcodeOpts.Add("channels=2");
            
            if (_config.BroadcastOriginalAudio) transcodeOpts.Add("soverlay");
            if (_config.AudioNormalization) transcodeOpts.Add("af=compressor");

            StringBuilder sout = new StringBuilder("#transcode{");
            sout.Append(string.Join(",", transcodeOpts));
            sout.Append("}:duplicate{dst=display");
            
            // Log audio parameters
            FileLogHelper.SafeAppendAllText("vlc_audio.log", $"[{DateTime.Now:HH:mm:ss}] SOUT OLUŞTURULDU: {sout.ToString()}\n");

            if (isRtmp)
            {
                string fullRtmp = _config.RtmpUrl;
                if (!string.IsNullOrEmpty(_config.RtmpKey)) fullRtmp += "/" + _config.RtmpKey;
                sout.Append($",dst=std{{access=rtmp,mux=ffmpeg{{mux=flv}},dst={fullRtmp}}}");
            }

            if (isUdp)
                sout.Append($",dst=std{{access=udp,mux=ts,dst={_config.UdpUrl}}}");

            if (isSrt)
                sout.Append($",dst=std{{access=srt,mux=ts,dst={_config.SrtUrl}}}");

            if (isHls)
                sout.Append($",dst=std{{access=livehttp,mux=ts,dst={_config.HlsPath}/stream.ts}}");

            if (isSdi)
            {
                sout.Append(",dst=decklinkoutput{card-index=0}");
            }

            sout.Append("}");
            return sout.ToString();
        }

        private void StartPgmNdi(string sourceName)
        {
            StopPgmNdi();
            
            // NDI Finder ile kaynağı bul
            NdiSdk.find_create_t findDesc = new NdiSdk.find_create_t { show_local_sources = true };
            IntPtr finder = NdiSdk.FindCreateV2(ref findDesc);
            if (finder == IntPtr.Zero) return;

            System.Threading.Thread.Sleep(500); // Kaynakların bulunması için kısa bekleme

            uint numSources = 0;
            IntPtr sourcesPtr = NdiSdk.FindGetCurrentSources(finder, out numSources);
            NdiSdk.source_t targetSource = default;
            bool found = false;

            if (sourcesPtr != IntPtr.Zero) {
                int size = Marshal.SizeOf(typeof(NdiSdk.source_t));
                for (int i = 0; i < numSources; i++) {
                    IntPtr sourcePtr = new IntPtr(sourcesPtr.ToInt64() + (i * size));
                    NdiSdk.source_t source = Marshal.PtrToStructure<NdiSdk.source_t>(sourcePtr);
                    string name = Marshal.PtrToStringAnsi(source.p_ndi_name) ?? "";
                    if (name.Contains(sourceName)) {
                        targetSource = source;
                        found = true;
                        break;
                    }
                }
            }

            NdiSdk.FindDestroy(finder);

            if (found) {
                NdiSdk.recv_create_v3_t recvDesc = new NdiSdk.recv_create_v3_t {
                    source_to_connect_to = targetSource,
                    color_format = 0, // BGRX
                    bandwidth = 0, // Highest
                    allow_video_fields = false
                };
                _pgmNdiRecv = NdiSdk.RecvCreateV3(ref recvDesc);
                if (_pgmNdiRecv != IntPtr.Zero) {
                    _pgmNdiRunning = true;
                    _pgmNdiThread = new System.Threading.Thread(NdiCaptureLoop) {
                        IsBackground = true,
                        Priority = System.Threading.ThreadPriority.AboveNormal,
                        Name = "NDIPgmCaptureThread"
                    };
                    _pgmNdiThread.Start();
                    AddLog("NDI PGM ALICISI BAŞLATILDI.");
                }
            } else {
                AddLog("HATA: NDI Kaynağı ağda bulunamadı!");
            }
        }

        private void StopPgmNdi()
        {
            _pgmNdiRunning = false;
            if (_pgmNdiThread != null) {
                if (_pgmNdiThread.IsAlive) {
                    _pgmNdiThread.Join(150);
                }
                _pgmNdiThread = null;
            }
            if (_pgmNdiRecv != IntPtr.Zero) {
                NdiSdk.RecvDestroy(_pgmNdiRecv);
                _pgmNdiRecv = IntPtr.Zero;
            }
        }

        private void NdiCaptureLoop()
        {
            while (_pgmNdiRunning && _pgmNdiRecv != IntPtr.Zero)
            {
                CapturePgmNdiFrame();
            }
        }

        private void CapturePgmNdiFrame()
        {
            if (_pgmNdiRecv == IntPtr.Zero) return;

            while (true)
            {
                NdiSdk.video_frame_v2_t vf;
                NdiSdk.audio_frame_v2_t af;
                int frameType = NdiSdk.RecvCaptureV2(_pgmNdiRecv, out vf, out af, IntPtr.Zero, 20);

                if (frameType == 0) // NDIlib_frame_type_none
                {
                    break;
                }
                else if (frameType == 1) // NDIlib_frame_type_video
                {
                    if (vf.p_data != IntPtr.Zero) {
                        try {
                            lock (_vlcLock)
                            {
                                if (_vlcBuffer == IntPtr.Zero)
                                {
                                    int size = 1920 * 1080 * 4;
                                    _vlcBuffer = Marshal.AllocHGlobal(size);
                                    _vlcFrame = new SKBitmap();
                                    _vlcFrame.InstallPixels(new SKImageInfo(1920, 1080, SKColorType.Bgra8888, SKAlphaType.Premul), _vlcBuffer, 1920 * 4);
                                }

                                // Kareyi PGM buffer'ına kopyala
                                unsafe {
                                    Buffer.MemoryCopy((void*)vf.p_data, (void*)_vlcBuffer, 1920 * 1080 * 4, 1920 * 1080 * 4);
                                    
                                    // Canlı Giriş için Alpha'yı 255 yap (Arka plan şeffaf kalmasın)
                                    uint* ptr = (uint*)_vlcBuffer.ToPointer();
                                    for (int i = 0; i < 1920 * 1080; i++) ptr[i] |= 0xFF000000;
                                }
                                _lastNdiFrameTime = DateTime.Now;

                                // RENDER
                                _renderEngine.Config = _config;
                                _renderEngine.VideoFrame = _vlcFrame;
                                _renderEngine.LogoFrame = _logoVid?.GetCurrentFrame() ?? _logoSkia;
                                _renderEngine.AdLogoFrame = _adLogoVid?.GetCurrentFrame() ?? _adLogoSkia;
                                _renderEngine.PsaLogoFrame = _psaLogoVid?.GetCurrentFrame() ?? _psaLogoSkia;
                                _renderEngine.LiveLogoFrame = _liveLogoVid?.GetCurrentFrame() ?? _liveLogoSkia;
                                
                                bool isWeatherBulletin1 = (_currentItem != null && _currentItem.Category == "HAVA DURUMU");
                                double elapsedSeconds1 = (DateTime.Now - _lastPlayStartTime).TotalSeconds;
                                
                                _renderEngine.Render(
                                    _config.MainLogoSettings, 
                                    _config.AdLogoSettings, 
                                    _config.PsaLogoSettings, 
                                    _config.LiveLogoSettings, 
                                    false, false, true, _isAzSonraVisible, _azSonraText,
                                    false, "", false, false, false,
                                    false, "",
                                    _config.WeatherEnabled, GetActiveWeatherCity(),
                                    isWeatherBulletin1, _config.WeatherCities, elapsedSeconds1,
                                    _config.WeatherMapPath, _config.ShowWeatherMapGuide
                                );
                                
                                // NDI Out'a gönder
                                if (_config.NdiEnabled && _ndiManager != null) _ndiManager.SendFrame(_renderEngine.FinalBuffer);

                                // PGM Preview tamponuna kopyala (kilitli ve son derece güvenli)
                                lock (_uiLock)
                                {
                                    if (_uiBuffer != IntPtr.Zero && _renderEngine.FinalBuffer != IntPtr.Zero)
                                    {
                                        unsafe {
                                            Buffer.MemoryCopy(
                                                (void*)_renderEngine.FinalBuffer, 
                                                (void*)_uiBuffer, 
                                                1920 * 1080 * 4, 
                                                1920 * 1080 * 4);
                                        }
                                        _uiFrameReady = true;
                                    }
                                }
                            }
                        } catch { }
                    }
                    NdiSdk.RecvFreeVideoV2(_pgmNdiRecv, ref vf);
                }
                else if (frameType == 2) // NDIlib_frame_type_audio
                {
                    if (af.p_data != IntPtr.Zero && af.no_samples > 0)
                    {
                        try
                        {
                            // NDI Out'a gönder
                            if (_config.NdiEnabled && _ndiManager != null)
                            {
                                _ndiManager.SendAudioFrame(ref af);
                            }

                            // Yerel Monitör Ses Çıkışı (WaveOut)
                            if (!_localPgmVolumeMuted && _localPgmVolume > 0 && af.no_channels > 0)
                            {
                                int numChannels = af.no_channels;
                                int numSamples = af.no_samples;
                                int totalSamples = numSamples * numChannels;

                                float[] fData = new float[totalSamples];
                                Marshal.Copy(af.p_data, fData, 0, totalSamples);

                                // WaveOut 16-bit PCM oluştur
                                byte[] pcmBytes = new byte[totalSamples * 2];
                                short[] intSamples = new short[totalSamples];

                                for (int s = 0; s < numSamples; s++)
                                {
                                    for (int c = 0; c < numChannels && c < 2; c++)
                                    {
                                        int planarIndex = (c * numSamples) + s;
                                        int interleavedIndex = (s * numChannels) + c;

                                        float val = fData[planarIndex];
                                        if (val < -1.0f) val = -1.0f;
                                        if (val > 1.0f) val = 1.0f;

                                        intSamples[interleavedIndex] = (short)(val * 32767);
                                    }
                                }

                                Buffer.BlockCopy(intSamples, 0, pcmBytes, 0, pcmBytes.Length);

                                GCHandle pinned = GCHandle.Alloc(pcmBytes, GCHandleType.Pinned);
                                try
                                {
                                    PlayLocalAudio(pinned.AddrOfPinnedObject(), pcmBytes.Length);
                                }
                                finally
                                {
                                    pinned.Free();
                                }
                            }
                        }
                        catch { }
                    }
                    NdiSdk.RecvFreeAudioV2(_pgmNdiRecv, ref af);
                }
                else if (frameType == 4 || frameType == 100) // Error or status change
                {
                    break;
                }
            }
        }

        // --- VLC Video Callbackleri ---
        private uint VlcPreviewFormatCallback(ref IntPtr opaque, IntPtr chroma, ref uint width, ref uint height, ref uint pitches, ref uint lines)
        {
            byte[] rv32 = { (byte)'R', (byte)'V', (byte)'3', (byte)'2' };
            Marshal.Copy(rv32, 0, chroma, 4);

            _previewWidth = (int)width;
            _previewHeight = (int)height;
            pitches = (uint)(_previewWidth * 4);
            lines = (uint)_previewHeight;

            lock (_previewVlcLock)
            {
                if (_previewVlcBuffer != IntPtr.Zero) Marshal.FreeHGlobal(_previewVlcBuffer);
                _previewVlcBuffer = Marshal.AllocHGlobal(_previewWidth * _previewHeight * 4);
                
                _previewVlcFrame?.Dispose();
                _previewVlcFrame = new SKBitmap();
                _previewVlcFrame.InstallPixels(new SKImageInfo(_previewWidth, _previewHeight, SKColorType.Bgra8888, SKAlphaType.Premul), _previewVlcBuffer, (int)pitches);
            }

            return 1;
        }

        private IntPtr VlcPreviewLockCallback(IntPtr opaque, IntPtr planes)
        {
            if (_previewVlcBuffer != IntPtr.Zero) Marshal.WriteIntPtr(planes, _previewVlcBuffer);
            return IntPtr.Zero;
        }

        private void VlcPreviewDisplayCallback(IntPtr opaque, IntPtr picture)
        {
            if (previewView.IsDisposed) return;
            try {
                previewView.BeginInvoke(new Action(() => {
                    lock (_previewVlcLock)
                    {
                        if (_previewVlcBuffer == IntPtr.Zero || _previewWidth <= 0) return;
                        
                        Bitmap? tempBmp = null;
                        try {
                            tempBmp = new Bitmap(_previewWidth, _previewHeight, _previewWidth * 4, PixelFormat.Format32bppPArgb, _previewVlcBuffer);
                            var oldImg = previewView.Image;
                            previewView.Image = new Bitmap(tempBmp); // Deep copy clone to sever unmanaged pointer ties
                            if (oldImg != null) oldImg.Dispose();
                        }
                        finally {
                            tempBmp?.Dispose();
                        }
                    }
                }));
            } catch { }
        }

        private uint VlcVideoFormatCallback(ref IntPtr opaque, IntPtr chroma, ref uint width, ref uint height, ref uint pitches, ref uint lines)
        {
            byte[] rv32 = { (byte)'R', (byte)'V', (byte)'3', (byte)'2' };
            Marshal.Copy(rv32, 0, chroma, 4);

            uint w = 1920;
            uint h = 1080;
            width = w;
            height = h;
            pitches = w * 4;
            lines = h;

            lock (_vlcLock)
            {
                if (_vlcBuffer != IntPtr.Zero) Marshal.FreeHGlobal(_vlcBuffer);
                _vlcBuffer = Marshal.AllocHGlobal((int)(w * h * 4));
                
                _vlcFrame?.Dispose();
                _vlcFrame = new SKBitmap();
                _vlcFrame.InstallPixels(new SKImageInfo((int)w, (int)h, SKColorType.Bgra8888, SKAlphaType.Premul), _vlcBuffer, (int)pitches);
            }

            return 1;
        }

        private IntPtr VlcLockCallback(IntPtr opaque, IntPtr planes)
        {
            if (_vlcBuffer != IntPtr.Zero) Marshal.WriteIntPtr(planes, _vlcBuffer);
            return IntPtr.Zero;
        }

        private void VlcDisplayCallback(IntPtr opaque, IntPtr picture)
        {
            lock (_vlcLock)
            {
                if (_vlcFrame == null) return;
                
                // Durum tespiti
                bool isAd = _currentItem?.Category == "Reklam";
                bool isPsa = _currentItem?.Category == "Zorunlu Kamu Spotları" || _currentItem?.Category == "Kamu Spotu";
                bool isLive = _currentItem?.Category == "CANLI" || _currentItem?.IsContinuous == true;

                // Render motoruna aktar
                _renderEngine.Config = _config;
                _renderEngine.VideoFrame = _vlcFrame;
                
                // Dinamik Logo Seçimi (Video vs Static)
                _renderEngine.LogoFrame = _logoVid?.GetCurrentFrame() ?? _logoSkia;
                _renderEngine.AdLogoFrame = _adLogoVid?.GetCurrentFrame() ?? _adLogoSkia;
                _renderEngine.PsaLogoFrame = _psaLogoVid?.GetCurrentFrame() ?? _psaLogoSkia;
                _renderEngine.LiveLogoFrame = _liveLogoVid?.GetCurrentFrame() ?? _liveLogoSkia;
                
                // RTÜK İşaretleri Gösterim Şartı (Yayın başladıktan sonra ilk 15 saniye)
                double elapsedSeconds = (DateTime.Now - _lastPlayStartTime).TotalSeconds;
                bool showRtuk = elapsedSeconds >= 0 && elapsedSeconds <= 15;
                
                string rtukRating = _currentItem?.RtukRating ?? "Genel";
                bool rtukViolence = _currentItem != null && _currentItem.RtukViolence;
                bool rtukSexuality = _currentItem != null && _currentItem.RtukSexuality;
                bool rtukNegative = _currentItem != null && _currentItem.RtukNegative;

                // RTÜK Zorunlu Program Başlığı Gösterimi (HasSubtitles etiketi ve reklam değilken)
                bool showProgramTitle = _currentItem != null && _currentItem.HasSubtitles;
                string programTitle = _currentItem?.Title ?? "";

                bool isWeatherBulletin = (_currentItem != null && _currentItem.Category == "HAVA DURUMU");
                _renderEngine.Render(
                    _config.MainLogoSettings, 
                    _config.AdLogoSettings, 
                    _config.PsaLogoSettings,
                    _config.LiveLogoSettings,
                    isAd, isPsa, isLive, _isAzSonraVisible, _azSonraText,
                    showRtuk, rtukRating, rtukViolence, rtukSexuality, rtukNegative,
                    showProgramTitle, programTitle,
                    _config.WeatherEnabled, GetActiveWeatherCity(),
                    isWeatherBulletin, _config.WeatherCities, elapsedSeconds,
                    _config.WeatherMapPath, _config.ShowWeatherMapGuide
                );

                // Analyze render buffer for dead air (Black screen / Frozen frame)
                AnalyzeVideoFrameForDeadAir(_renderEngine.FinalBuffer, 1920, 1080);

                // NDI Gönder
                if (_config.NdiEnabled && _ndiManager != null)
                {
                    long vlcTime = _programPlayer.Time;
                    long timecode = (vlcTime > 0) ? (vlcTime * 10000) : unchecked((long)0x8000000000000000);
                    _ndiManager.SendFrame(_renderEngine.FinalBuffer, timecode);
                }

                // PGM Preview tamponuna kopyala (kilitli ve son derece güvenli)
                lock (_uiLock)
                {
                    if (_uiBuffer != IntPtr.Zero && _renderEngine.FinalBuffer != IntPtr.Zero)
                    {
                        unsafe {
                            Buffer.MemoryCopy(
                                (void*)_renderEngine.FinalBuffer, 
                                (void*)_uiBuffer, 
                                1920 * 1080 * 4, 
                                1920 * 1080 * 4);
                        }
                        _uiFrameReady = true;
                    }
                }
            }
        }

        private void PgmDrawTimer_Tick(object? sender, EventArgs e)
        {
            if (!_uiFrameReady || _uiBuffer == IntPtr.Zero || _pgmPreviewBmp1 == null || _pgmPreviewBmp2 == null) return;
            
            try {
                lock (_uiLock)
                {
                    _uiFrameReady = false;
                    Bitmap activeBmp = _usePgmBmp1 ? _pgmPreviewBmp1 : _pgmPreviewBmp2;
                    
                    BitmapData data = activeBmp.LockBits(
                        new Rectangle(0, 0, 1920, 1080), 
                        ImageLockMode.WriteOnly, 
                        PixelFormat.Format32bppPArgb);
                    try {
                        unsafe {
                            Buffer.MemoryCopy(
                                (void*)_uiBuffer, 
                                (void*)data.Scan0, 
                                1920 * 1080 * 4, 
                                1920 * 1080 * 4);
                        }
                    }
                    finally {
                        activeBmp.UnlockBits(data);
                    }

                    var oldImg = programView.Image;
                    programView.Image = activeBmp;
                    _usePgmBmp1 = !_usePgmBmp1;

                    if (oldImg != null && oldImg != _pgmPreviewBmp1 && oldImg != _pgmPreviewBmp2)
                    {
                        oldImg.Dispose();
                    }
                }
            } catch { }
        }

        private void LoadLogos()
        {
            try {
                lock (_vlcLock)
                {
                    _logoSkia?.Dispose(); _logoSkia = null;
                    _adLogoSkia?.Dispose(); _adLogoSkia = null;
                    _psaLogoSkia?.Dispose(); _psaLogoSkia = null;
                    _liveLogoSkia?.Dispose(); _liveLogoSkia = null;
                    
                    _logoVid?.Dispose(); _logoVid = null;
                    _adLogoVid?.Dispose(); _adLogoVid = null;
                    _psaLogoVid?.Dispose(); _psaLogoVid = null;
                    _liveLogoVid?.Dispose(); _liveLogoVid = null;

                    LoadResource(_config.LogoPath, out _logoSkia, out _logoVid);
                    LoadResource(_config.AdLogoPath, out _adLogoSkia, out _adLogoVid);
                    LoadResource(_config.PsaLogoPath, out _psaLogoSkia, out _psaLogoVid);
                    LoadResource(_config.LiveLogoPath, out _liveLogoSkia, out _liveLogoVid);
                }
            } catch (Exception ex) {
                AddLog("Logo yükleme hatası: " + ex.Message);
            }
        }

        private void LoadResource(string path, out SKBitmap? skia, out VideoLogoPlayer? vid)
        {
            skia = null; vid = null;
            if (string.IsNullOrEmpty(path) || !File.Exists(path)) return;

            string ext = Path.GetExtension(path).ToLower();
            string[] vidExts = { ".mp4", ".mkv", ".mov", ".avi", ".wmv", ".webm" };

            if (vidExts.Contains(ext))
            {
                vid = new VideoLogoPlayer(_config.FfmpegPath, path);
            }
            else
            {
                try {
                    using (var stream = File.OpenRead(path))
                    using (var codec = SKCodec.Create(stream))
                    {
                        if (codec != null)
                        {
                            var info = new SKImageInfo(codec.Info.Width, codec.Info.Height, SKColorType.Bgra8888, SKAlphaType.Premul);
                            skia = new SKBitmap(info);
                            codec.GetPixels(skia.Info, skia.GetPixels());
                        }
                        else
                        {
                            // Fallback
                            stream.Position = 0;
                            skia = SKBitmap.Decode(stream);
                        }
                    }
                } catch { }
            }
        }

        private void ExportEpg()
        {
            using (SaveFileDialog sfd = new SaveFileDialog { Filter = "XML Dosyası|*.xml", FileName = "epg.xml" }) {
                if (sfd.ShowDialog() == DialogResult.OK) {
                    StringBuilder sb = new StringBuilder();
                    sb.AppendLine("<?xml version=\"1.0\" encoding=\"UTF-8\"?>");
                    sb.AppendLine("<tv>");
                    DateTime current = DateTime.Now;
                    List<PlaylistItem> snapshot;
                    lock (_playlistItems)
                    {
                        snapshot = _playlistItems.ToList();
                    }
                    foreach (PlaylistItem item in snapshot) {
                        DateTime start = item.ScheduledTime ?? current;
                        DateTime end = start.Add(item.Duration > TimeSpan.Zero ? item.Duration : TimeSpan.FromMinutes(30));
                        sb.AppendLine($"  <programme start=\"{start:yyyyMMddHHmmss}\" stop=\"{end:yyyyMMddHHmmss}\">");
                        sb.AppendLine($"    <title>{item.Title}</title>");
                        sb.AppendLine($"    <category>{item.Category}</category>");
                        sb.AppendLine($"    <desc>{item.Description}</desc>");
                        sb.AppendLine("  </programme>");
                        current = end;
                    }
                    sb.AppendLine("</tv>");
                    File.WriteAllText(sfd.FileName, sb.ToString());
                    AddLog("EPG başarıyla dışa aktarıldı.");
                }
            }
        }

        private async Task GenerateAiPlaylist()
        {
            await Task.CompletedTask;
            if (!_config.AiEnabled)
            {
                MessageBox.Show("Lütfen ayarlardan 'Manuel AI / Akıllı Kuşak Planlayıcıyı' etkinleştirin.", "Uzantı Pasif", MessageBoxButtons.OK, MessageBoxIcon.Warning);
                return;
            }

            var allMedia = _dbService.GetAllMedia();
            if (allMedia == null || allMedia.Count == 0)
            {
                MessageBox.Show("Kütüphanenizde planlanacak medya dosyası bulunamadı! Lütfen önce kütüphaneye video ekleyin.", "Kütüphane Boş", MessageBoxButtons.OK, MessageBoxIcon.Warning);
                return;
            }

            AddLog("Manuel AI: Akıllı Kuşak Şablonu analiz ediliyor...");

            // Get categories from configuration
            var morningKeys = (_config.DaypartMorningGenres ?? "Haber, Çizgi Film, Çocuk")
                .Split(new[] { ',' }, StringSplitOptions.RemoveEmptyEntries)
                .Select(s => s.Trim().ToUpperInvariant())
                .ToList();

            var afternoonKeys = (_config.DaypartAfternoonGenres ?? "Belgesel, Yemek, Yaşam, Kadın")
                .Split(new[] { ',' }, StringSplitOptions.RemoveEmptyEntries)
                .Select(s => s.Trim().ToUpperInvariant())
                .ToList();

            var primeKeys = (_config.DaypartPrimeGenres ?? "Sinema, Komedi, Yabancı Sinema, Drama, Dizi")
                .Split(new[] { ',' }, StringSplitOptions.RemoveEmptyEntries)
                .Select(s => s.Trim().ToUpperInvariant())
                .ToList();

            var nightKeys = (_config.DaypartNightGenres ?? "Müzik, Gece Sineması, Talk Show, Eğlence")
                .Split(new[] { ',' }, StringSplitOptions.RemoveEmptyEntries)
                .Select(s => s.Trim().ToUpperInvariant())
                .ToList();

            try
            {
                // Plan for 24 hours starting from now
                DateTime startTime = DateTime.Now;
                DateTime endTime = startTime.AddDays(1);
                DateTime currentIter = startTime;

                var rand = new Random();
                var plannedList = new List<PlaylistItem>();

                AddLog($"Manuel AI: {startTime:HH:mm} itibariyle 24 saatlik akıllı kuşak planlaması başlatıldı...");

                int iterationLimit = 200; // Evading infinite loop
                int count = 0;

                while (currentIter < endTime && count < iterationLimit)
                {
                    count++;
                    int hour = currentIter.Hour;
                    List<string> activeKeys;

                    if (hour >= 6 && hour < 12)
                    {
                        activeKeys = morningKeys;
                    }
                    else if (hour >= 12 && hour < 18)
                    {
                        activeKeys = afternoonKeys;
                    }
                    else if (hour >= 18 && hour < 24)
                    {
                        activeKeys = primeKeys;
                    }
                    else
                    {
                        activeKeys = nightKeys;
                    }

                    // Find candidates matching any of these keywords
                    var candidates = allMedia.Where(m => {
                        if (string.IsNullOrEmpty(m.Category)) return false;
                        string mCat = m.Category.Trim().ToUpperInvariant();
                        return activeKeys.Contains(mCat) || activeKeys.Any(k => mCat.Contains(k));
                    }).ToList();

                    if (candidates.Count == 0)
                    {
                        // Fallback to all media if no specific match
                        candidates = allMedia;
                    }

                    // Pick random item
                    var chosenItem = candidates[rand.Next(candidates.Count)];

                    // Ensure duration is set
                    TimeSpan dur = chosenItem.Duration;
                    if (dur == TimeSpan.Zero)
                    {
                        dur = TimeSpan.FromMinutes(30); // Default placeholder
                    }

                    var itemClone = new PlaylistItem
                    {
                        Title = chosenItem.Title,
                        Path = chosenItem.Path,
                        Category = chosenItem.Category,
                        Tags = chosenItem.Tags,
                        Duration = dur,
                        HasLogo = chosenItem.HasLogo,
                        HasSubtitles = chosenItem.HasSubtitles,
                        Year = chosenItem.Year,
                        Director = chosenItem.Director,
                        Actors = chosenItem.Actors,
                        Description = chosenItem.Description,
                        PosterUrl = chosenItem.PosterUrl,
                        ScheduledTime = null // Let it cascade fluidly
                    };

                    plannedList.Add(itemClone);
                    currentIter = currentIter.Add(dur);
                }

                lock (_playlistItems)
                {
                    _playlistItems.Clear();
                    foreach (var item in plannedList)
                    {
                        _playlistItems.Add(item);
                    }
                }

                RefreshPlaylistUi();
                AddLog("Manuel AI: 24 Saatlik Akıllı Yayın Akışı başarıyla oluşturuldu.");
                MessageBox.Show("Akıllı Kuşak Planlayıcısı, kütüphanenizdeki uygun içerikleri günün saatlerine (Sabah, Öğle, Akşam, Gece) göre başarıyla sıraladı ve 24 saatlik yayın akışını hazırladı!", "Akış Planlandı", MessageBoxButtons.OK, MessageBoxIcon.Information);
            }
            catch (Exception ex)
            {
                AddLog("Planlama Hatası: " + ex.Message);
            }
        }

        private void AddLog(string msg)
        {
            txtLogs.AppendText($"[{DateTime.Now.ToString("HH:mm:ss")}] {msg}\n");
            txtLogs.ScrollToCaret();
        }

        private void SelectCategoryAndShowList(string categoryName)
        {
            if (cmbCategories != null)
            {
                cmbCategories.SelectedItem = categoryName;
            }
            if (lblLibCatTitle != null)
            {
                lblLibCatTitle.Text = categoryName.ToUpper();
            }

            // Butonları kategoriye göre uyarla
            if (btnUpload != null && btnSeries != null)
            {
                if (categoryName == "Dolgu")
                {
                    btnUpload.Text = "DOLGU VİDEO EKLE";
                    btnUpload.BackColor = Color.FromArgb(40, 167, 69); // Şık success yeşili
                    btnSeries.Text = "DOLGU KLASÖR AKTAR";
                    btnSeries.BackColor = Color.FromArgb(40, 139, 139); // Şık Teal
                }
                else
                {
                    btnUpload.Text = "TOPLU VİDEO EKLE";
                    btnUpload.BackColor = Color.FromArgb(0, 120, 215); // Standart mavi
                    btnSeries.Text = "DİZİ PLANLA";
                    btnSeries.BackColor = Color.FromArgb(218, 112, 214); // Orchid/Pinkish veya Orange
                }
            }

            if (pnlLibCategories != null) pnlLibCategories.Visible = false;
            if (pnlLibList != null) pnlLibList.Visible = true;
            
            LoadLibrary();
        }

        public int GetRecommendedWeatherDuration()
        {
            int cityCount = _config?.WeatherCities?.Count ?? 12;
            int rotationSec = _config?.WeatherRotationSpeedSeconds ?? 6;
            int calculated = cityCount * rotationSec;
            return calculated < 120 ? 120 : calculated;
        }

        private void PlayWeatherAsFiller()
        {
            var weatherItem = new PlaylistItem
            {
                Title = "Canlı Hava Durumu Bülteni",
                Category = "HAVA DURUMU",
                Duration = TimeSpan.FromSeconds(GetRecommendedWeatherDuration())
            };
            _currentItem = weatherItem;
            _isFillerPlaying = false; 
            _lastPlayStartTime = DateTime.Now;

            string fillerPath = Path.Combine(mediaPath, "Dolgu");
            string playPath = "";
            var files = Directory.Exists(fillerPath) ? Directory.GetFiles(fillerPath, "*.*")
                .Where(s => s.EndsWith(".mp4", System.StringComparison.OrdinalIgnoreCase) || 
                            s.EndsWith(".mkv", System.StringComparison.OrdinalIgnoreCase) || 
                            s.EndsWith(".mov", System.StringComparison.OrdinalIgnoreCase) || 
                            s.EndsWith(".avi", System.StringComparison.OrdinalIgnoreCase)).ToList() : new List<string>();
            if (files.Count > 0) playPath = files[0];
            else {
                var allMedia = _dbService.GetAllMedia();
                if (allMedia.Count > 0) playPath = allMedia[0].Path;
            }

            if (!string.IsNullOrEmpty(playPath))
            {
                _programPlayer.SetVideoFormatCallbacks(VlcVideoFormatCallback, null);
                _programPlayer.SetVideoCallbacks(VlcLockCallback, null, VlcDisplayCallback);
                Media media = new Media(_programLibVLC, playPath, FromType.FromPath);
                string? soutStr = GetSoutString();
                if (!string.IsNullOrEmpty(soutStr)) media.AddOption($":sout={soutStr}");
                media.AddOption(":sout-keep");
                media.AddOption(":no-osd");
                if (_config.AudioNormalization) media.AddOption(":audio-filter=compressor");
                _programPlayer.Media = media;
                _programPlayer.Mute = false;
                _programPlayer.Volume = 100;
                _programPlayer.Play();
            }
        }

        // --- WINDOWS WAVEOUT SIFIR-EKLENTI LOCAL SES MOTORU & NDI SES ENTEGRASYONU ---
        [DllImport("winmm.dll")]
        public static extern int waveOutOpen(out IntPtr phwo, uint uDeviceID, ref WAVEFORMATEX pwfx, IntPtr dwCallback, IntPtr dwInstance, uint fdwOpen);

        [DllImport("winmm.dll")]
        public static extern int waveOutClose(IntPtr hwo);

        [DllImport("winmm.dll")]
        public static extern int waveOutPrepareHeader(IntPtr hwo, IntPtr pwh, uint cbwh);

        [DllImport("winmm.dll")]
        public static extern int waveOutUnprepareHeader(IntPtr hwo, IntPtr pwh, uint cbwh);

        [DllImport("winmm.dll")]
        public static extern int waveOutWrite(IntPtr hwo, IntPtr pwh, uint cbwh);

        [DllImport("winmm.dll")]
        public static extern int waveOutReset(IntPtr hwo);

        [StructLayout(LayoutKind.Sequential)]
        public struct WAVEFORMATEX
        {
            public ushort wFormatTag;
            public ushort nChannels;
            public uint nSamplesPerSec;
            public uint nAvgBytesPerSec;
            public ushort nBlockAlign;
            public ushort wBitsPerSample;
            public ushort cbSize;
        }

        [StructLayout(LayoutKind.Sequential)]
        public struct WAVEHDR
        {
            public IntPtr lpData;
            public uint dwBufferLength;
            public uint dwBytesRecorded;
            public IntPtr dwUser;
            public uint dwFlags;
            public uint dwLoops;
            public IntPtr lpNext;
            public IntPtr reserved;
        }

        private IntPtr _hWaveOut = IntPtr.Zero;
        private readonly List<IntPtr> _activeAudioHeaders = new List<IntPtr>();
        private readonly object _audioLock = new object();

        private void InitLocalAudio()
        {
            try
            {
                WAVEFORMATEX format = new WAVEFORMATEX
                {
                    wFormatTag = 1, // WAVE_FORMAT_PCM
                    nChannels = 2,
                    nSamplesPerSec = 48000,
                    wBitsPerSample = 16,
                    cbSize = 0
                };
                format.nBlockAlign = (ushort)(format.nChannels * (format.wBitsPerSample / 8));
                format.nAvgBytesPerSec = format.nSamplesPerSec * format.nBlockAlign;

                int result = waveOutOpen(out _hWaveOut, unchecked((uint)-1), ref format, IntPtr.Zero, IntPtr.Zero, 0);
                if (result != 0)
                {
                    FileLogHelper.SafeAppendAllText("vlc_audio.log", $"[{DateTime.Now:HH:mm:ss}] LOCAL_AUDIO_INIT_FAILED: Code {result}\n");
                }
            }
            catch (Exception ex)
            {
                FileLogHelper.SafeAppendAllText("vlc_audio.log", $"[{DateTime.Now:HH:mm:ss}] LOCAL_AUDIO_INIT_ERROR: {ex.Message}\n");
            }
        }

        private void VlcAudioPlayCallback(IntPtr opaque, IntPtr samples, uint count, long pts)
        {
            if (this.IsDisposed) return;

            int sampleCount = (int)count;
            int totalFloats = sampleCount * 2;

            float[] planarData = new float[totalFloats];
            short[] tempBuffer = new short[totalFloats];
            Marshal.Copy(samples, tempBuffer, 0, totalFloats);

            // Analyze audio samples for silence (Dead Air Detection)
            AnalyzeAudioForDeadAir(tempBuffer, totalFloats);

            // NDI Float Planar formatına dönüştür (L... sonra R...)
            for (int i = 0; i < sampleCount; i++)
            {
                planarData[i] = tempBuffer[i * 2] / 32768.0f; // Sol
                planarData[sampleCount + i] = tempBuffer[i * 2 + 1] / 32768.0f; // Sağ
            }

            if (_config.NdiEnabled && _ndiManager != null)
            {
                GCHandle pinnedArray = GCHandle.Alloc(planarData, GCHandleType.Pinned);
                try
                {
                    IntPtr pointer = pinnedArray.AddrOfPinnedObject();
                    long vlcTime = _programPlayer.Time;
                    long timecode = (vlcTime > 0) ? (vlcTime * 10000) : unchecked((long)0x8000000000000000);
                    _ndiManager.SendAudio(pointer, sampleCount, 2, 48000, timecode);
                }
                finally
                {
                    pinnedArray.Free();
                }
            }

            if (!_localPgmVolumeMuted && _localPgmVolume > 0)
            {
                PlayLocalAudio(samples, sampleCount * 4);
            }
        }

        private void PlayLocalAudio(IntPtr samples, int bytesCount)
        {
            if (_hWaveOut == IntPtr.Zero || samples == IntPtr.Zero || bytesCount <= 0) return;

            try
            {
                byte[] buffer = new byte[bytesCount];
                Marshal.Copy(samples, buffer, 0, bytesCount);

                float volFactor = _localPgmVolume / 100.0f;
                if (volFactor < 0.99f)
                {
                    int samplesCount = bytesCount / 2;
                    short[] shortBuffer = new short[samplesCount];
                    Buffer.BlockCopy(buffer, 0, shortBuffer, 0, bytesCount);

                    for (int i = 0; i < samplesCount; i++)
                    {
                        shortBuffer[i] = (short)(shortBuffer[i] * volFactor);
                    }

                    Buffer.BlockCopy(shortBuffer, 0, buffer, 0, bytesCount);
                }

                IntPtr hGlobal = Marshal.AllocHGlobal(bytesCount);
                Marshal.Copy(buffer, 0, hGlobal, bytesCount);

                WAVEHDR header = new WAVEHDR
                {
                    lpData = hGlobal,
                    dwBufferLength = (uint)bytesCount,
                    dwFlags = 0,
                    dwLoops = 0,
                    dwUser = hGlobal
                };

                IntPtr hHeader = Marshal.AllocHGlobal(Marshal.SizeOf<WAVEHDR>());
                Marshal.StructureToPtr(header, hHeader, false);

                waveOutPrepareHeader(_hWaveOut, hHeader, (uint)Marshal.SizeOf<WAVEHDR>());
                waveOutWrite(_hWaveOut, hHeader, (uint)Marshal.SizeOf<WAVEHDR>());

                CleanupCompletedAudioHeaders();
                lock (_audioLock)
                {
                    _activeAudioHeaders.Add(hHeader);
                }
            }
            catch (Exception ex)
            {
                FileLogHelper.SafeAppendAllText("vlc_audio.log", $"[{DateTime.Now:HH:mm:ss}] PLAY_LOCAL_AUDIO_ERROR: {ex.Message}\n");
            }
        }

        private void CleanupCompletedAudioHeaders()
        {
            lock (_audioLock)
            {
                for (int i = _activeAudioHeaders.Count - 1; i >= 0; i--)
                {
                    IntPtr hHeader = _activeAudioHeaders[i];
                    WAVEHDR header = Marshal.PtrToStructure<WAVEHDR>(hHeader);
                    if ((header.dwFlags & 0x01) != 0) // WHDR_DONE
                    {
                        waveOutUnprepareHeader(_hWaveOut, hHeader, (uint)Marshal.SizeOf<WAVEHDR>());
                        Marshal.FreeHGlobal(header.lpData);
                        Marshal.FreeHGlobal(hHeader);
                        _activeAudioHeaders.RemoveAt(i);
                    }
                }
            }
        }

        protected override void OnFormClosing(FormClosingEventArgs e)
        {
            _prefetchRunning = false;
            if (_hWaveOut != IntPtr.Zero)
            {
                waveOutReset(_hWaveOut);
                waveOutClose(_hWaveOut);
                _hWaveOut = IntPtr.Zero;
            }
            lock (_audioLock)
            {
                foreach (var hHeader in _activeAudioHeaders)
                {
                    WAVEHDR header = Marshal.PtrToStructure<WAVEHDR>(hHeader);
                    waveOutUnprepareHeader(_hWaveOut, hHeader, (uint)Marshal.SizeOf<WAVEHDR>());
                    Marshal.FreeHGlobal(header.lpData);
                    Marshal.FreeHGlobal(hHeader);
                }
                _activeAudioHeaders.Clear();
            }

            _previewPlayer.Dispose(); 
            _programPlayer.Dispose(); 
            _programLibVLC?.Dispose();
            _libVLC.Dispose();
            if (_ndiManager != null) _ndiManager.Dispose();
            _renderEngine.Dispose();
            _pgmPreviewBmp1?.Dispose();
            _pgmPreviewBmp2?.Dispose();
            if (_pgmDrawTimer != null) {
                _pgmDrawTimer.Stop();
                _pgmDrawTimer.Dispose();
            }
            if (_uiBuffer != IntPtr.Zero) {
                Marshal.FreeHGlobal(_uiBuffer);
                _uiBuffer = IntPtr.Zero;
            }
            if (_vlcBuffer != IntPtr.Zero) Marshal.FreeHGlobal(_vlcBuffer);
            if (_previewVlcBuffer != IntPtr.Zero) Marshal.FreeHGlobal(_previewVlcBuffer);
            _vlcFrame?.Dispose();
            _previewVlcFrame?.Dispose();
            base.OnFormClosing(e);
        }
    }

    // Helper class for NDI initialization
    public static class Core
    {
        public static void Initialize()
        {
            try {
                NdiSdk.Initialize();
            } catch { }
        }
    }
}
