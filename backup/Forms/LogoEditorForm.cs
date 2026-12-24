using System;
using System.Drawing;
using System.Windows.Forms;
using System.Drawing.Imaging;
using System.Linq;
using System.IO;
using BioPlayout.Models;
using BioPlayout.Services;

namespace BioPlayout.Forms
{
    public class LogoEditorForm : Form
    {
        private LogoSettings _settings;
        private string _logoPath;
        private Bitmap? _originalBmp;
        private VideoLogoPlayer? _videoPlayer;
        private string _ffmpegPath;
        private System.Windows.Forms.Timer _refreshTimer;

        // Optimized double buffers and textured checkerboard brush to prevent GC memory churn
        private Bitmap? _previewBmp1;
        private Bitmap? _previewBmp2;
        private Graphics? _graphics1;
        private Graphics? _graphics2;
        private bool _useBmp1 = true;
        private TextureBrush? _checkerBrush;

        private PictureBox _preview = null!;
        private Button _btnPlayPause = null!;
        private NumericUpDown _numX = null!, _numY = null!, _numW = null!, _numH = null!, _numOp = null!;
        private NumericUpDown _numCL = null!, _numCR = null!, _numCT = null!, _numCB = null!;

        public LogoEditorForm(LogoSettings settings, string logoPath, string ffmpegPath)
        {
            _settings = settings;
            _logoPath = logoPath;
            _ffmpegPath = ffmpegPath;
            this.Text = "LOGO DÜZENLEYİCİ";
            this.Size = new Size(1000, 700);
            this.BackColor = Color.FromArgb(25, 25, 25);
            this.ForeColor = Color.White;
            this.StartPosition = FormStartPosition.CenterParent;

            if (System.IO.File.Exists(_logoPath))
            {
                string ext = System.IO.Path.GetExtension(_logoPath).ToLower();
                string[] vidExts = { ".mp4", ".mkv", ".mov", ".avi", ".wmv", ".webm" };

                if (vidExts.Contains(ext))
                {
                    _videoPlayer = new VideoLogoPlayer(_ffmpegPath, _logoPath);
                }
                else
                {
                    try { _originalBmp = new Bitmap(_logoPath); } catch { }
                }
            }

            _refreshTimer = new System.Windows.Forms.Timer { Interval = 40 };
            _refreshTimer.Tick += (s, e) => UpdatePreview();

            // Pre-allocate double buffers and create highly optimized hardware-accelerated texture brush for checkerboard
            _previewBmp1 = new Bitmap(1920, 1080, System.Drawing.Imaging.PixelFormat.Format32bppPArgb);
            _previewBmp2 = new Bitmap(1920, 1080, System.Drawing.Imaging.PixelFormat.Format32bppPArgb);
            _graphics1 = Graphics.FromImage(_previewBmp1);
            _graphics2 = Graphics.FromImage(_previewBmp2);
            
            _graphics1.InterpolationMode = System.Drawing.Drawing2D.InterpolationMode.HighQualityBilinear;
            _graphics2.InterpolationMode = System.Drawing.Drawing2D.InterpolationMode.HighQualityBilinear;

            using (Bitmap tile = new Bitmap(128, 128))
            {
                using (Graphics tg = Graphics.FromImage(tile))
                {
                    using (Brush bDark = new SolidBrush(Color.FromArgb(60, 60, 60)))
                    using (Brush bLight = new SolidBrush(Color.FromArgb(90, 90, 90)))
                    {
                        tg.FillRectangle(bDark, 0, 0, 64, 64);
                        tg.FillRectangle(bLight, 64, 0, 64, 64);
                        tg.FillRectangle(bLight, 0, 64, 64, 64);
                        tg.FillRectangle(bDark, 64, 64, 64, 64);
                    }
                }
                _checkerBrush = new TextureBrush(tile);
            }

            InitializeComponents();
            
            if (_videoPlayer != null) _refreshTimer.Start();
            else UpdatePreview();
        }

        private void InitializeComponents()
        {
            Panel pnlControls = new Panel { Dock = DockStyle.Left, Width = 300, Padding = new Padding(10), BackColor = Color.FromArgb(35, 35, 35) };
            
            int y = 10;
            AddLabel(pnlControls, "KONUM VE BOYUT", ref y, Color.Yellow);
            _numX = AddNumeric(pnlControls, "X Konumu:", 0, 1920, _settings.X, ref y);
            _numY = AddNumeric(pnlControls, "Y Konumu:", 0, 1080, _settings.Y, ref y);
            _numW = AddNumeric(pnlControls, "Genişlik:", 10, 1920, _settings.Width, ref y);
            _numH = AddNumeric(pnlControls, "Yükseklik:", 10, 1080, _settings.Height, ref y);

            y += 10;
            AddLabel(pnlControls, "SAYDAMLIK", ref y, Color.Yellow);
            _numOp = AddNumeric(pnlControls, "Opasite (0-100):", 0, 100, (int)(_settings.Opacity * 100), ref y);

            y += 10;
            AddLabel(pnlControls, "KIRPMA (CROP)", ref y, Color.Yellow);
            _numCL = AddNumeric(pnlControls, "Sol:", 0, 1000, _settings.CropLeft, ref y);
            _numCR = AddNumeric(pnlControls, "Sağ:", 0, 1000, _settings.CropRight, ref y);
            _numCT = AddNumeric(pnlControls, "Üst:", 0, 1000, _settings.CropTop, ref y);
            _numCB = AddNumeric(pnlControls, "Alt:", 0, 1000, _settings.CropBottom, ref y);

            y += 10;
            AddLabel(pnlControls, "VİDEO KONTROL", ref y, Color.Yellow);
            _btnPlayPause = new Button { 
                Text = "DURDUR", 
                Location = new Point(10, y), 
                Width = 230, 
                Height = 45, 
                FlatStyle = FlatStyle.Flat, 
                BackColor = Color.FromArgb(180, 0, 0), // Daha belirgin Kırmızı
                ForeColor = Color.White,
                Font = new Font("Segoe UI", 10, FontStyle.Bold),
                FlatAppearance = { BorderSize = 2, BorderColor = Color.White }
            };
            _btnPlayPause.Click += (s, e) => {
                if (_videoPlayer != null)
                {
                    if (_videoPlayer.IsPlaying)
                    {
                        _videoPlayer.Pause();
                        _btnPlayPause.Text = "OYNAT";
                        _btnPlayPause.BackColor = Color.FromArgb(0, 150, 0); // Daha belirgin Yeşil
                    }
                    else
                    {
                        _videoPlayer.Play();
                        _btnPlayPause.Text = "DURDUR";
                        _btnPlayPause.BackColor = Color.FromArgb(180, 0, 0);
                    }
                }
            };
            pnlControls.Controls.Add(_btnPlayPause);
            if (_videoPlayer == null) {
                _btnPlayPause.Enabled = false;
                _btnPlayPause.Text = "STREÇ LOGO (SABİT)";
                _btnPlayPause.BackColor = Color.FromArgb(45, 45, 45);
            }
            y += 55;

            Button btnSave = new Button { Text = "UYGULA VE KAPAT", Dock = DockStyle.Bottom, Height = 40, FlatStyle = FlatStyle.Flat, BackColor = Color.DarkGreen };
            btnSave.Click += (s, e) => {
                _settings.X = (int)_numX.Value;
                _settings.Y = (int)_numY.Value;
                _settings.Width = (int)_numW.Value;
                _settings.Height = (int)_numH.Value;
                _settings.Opacity = (float)_numOp.Value / 100f;
                _settings.CropLeft = (int)_numCL.Value;
                _settings.CropRight = (int)_numCR.Value;
                _settings.CropTop = (int)_numCT.Value;
                _settings.CropBottom = (int)_numCB.Value;
                this.DialogResult = DialogResult.OK;
            };
            pnlControls.Controls.Add(btnSave);

            _preview = new PictureBox { Dock = DockStyle.Fill, BackColor = Color.FromArgb(15, 15, 15), SizeMode = PictureBoxSizeMode.Zoom };
            
            this.Controls.Add(_preview);
            this.Controls.Add(pnlControls);

            // Eventler
            _numX.ValueChanged += (s, e) => UpdatePreview();
            _numY.ValueChanged += (s, e) => UpdatePreview();
            _numW.ValueChanged += (s, e) => UpdatePreview();
            _numH.ValueChanged += (s, e) => UpdatePreview();
            _numOp.ValueChanged += (s, e) => UpdatePreview();
            _numCL.ValueChanged += (s, e) => UpdatePreview();
            _numCR.ValueChanged += (s, e) => UpdatePreview();
            _numCT.ValueChanged += (s, e) => UpdatePreview();
            _numCB.ValueChanged += (s, e) => UpdatePreview();
        }

        private void AddLabel(Panel p, string text, ref int y, Color color)
        {
            Label lbl = new Label { Text = text, Location = new Point(10, y), Width = 280, ForeColor = color, Font = new Font("Segoe UI", 9, FontStyle.Bold) };
            p.Controls.Add(lbl);
            y += 25;
        }

        private NumericUpDown AddNumeric(Panel p, string label, int min, int max, int val, ref int y)
        {
            Label lbl = new Label { Text = label, Location = new Point(10, y), Width = 120, ForeColor = Color.White };
            NumericUpDown num = new NumericUpDown { Location = new Point(140, y - 2), Width = 100, Minimum = min, Maximum = max, Value = val, BackColor = Color.FromArgb(50, 50, 50), ForeColor = Color.White };
            p.Controls.AddRange(new Control[] { lbl, num });
            y += 30;
            return num;
        }

        private void UpdatePreview()
        {
            if (_previewBmp1 == null || _previewBmp2 == null || _checkerBrush == null) return;

            Bitmap activeBmp = _useBmp1 ? _previewBmp1 : _previewBmp2;
            Graphics g = _useBmp1 ? _graphics1! : _graphics2!;

            // 1. Draw Checkerboard Background in a single, hardware-accelerated texture fill call
            g.FillRectangle(_checkerBrush, 0, 0, 1920, 1080);
            
            if (_originalBmp != null || (_videoPlayer != null && _videoPlayer.Buffer != IntPtr.Zero))
            {
                // Logo çizimi
                Bitmap? toDraw = _originalBmp;
                bool disposeAfter = false;

                if (_videoPlayer != null && _videoPlayer.Buffer != IntPtr.Zero)
                {
                    // Şeffaflığı korumak için PArgb kullan
                    toDraw = new Bitmap(_videoPlayer.Width, _videoPlayer.Height, _videoPlayer.Width * 4, PixelFormat.Format32bppPArgb, _videoPlayer.Buffer);
                    disposeAfter = true;

                    // --- DEBUG LOGGING ---
                    try {
                        if (!File.Exists("logo_debug.log") || new FileInfo("logo_debug.log").Length < 5000)
                        {
                            LogAlphaStatus(_videoPlayer.Buffer, _videoPlayer.Width, _videoPlayer.Height);
                        }
                    } catch { }
                }

                if (toDraw != null)
                {
                    try {
                        int cl = (int)_numCL.Value;
                        int cr = (int)_numCR.Value;
                        int ct = (int)_numCT.Value;
                        int cb = (int)_numCB.Value;

                        int srcW = toDraw.Width - cl - cr;
                        int srcH = toDraw.Height - ct - cb;

                        if (srcW > 0 && srcH > 0)
                        {
                            Rectangle srcRect = new Rectangle(cl, ct, srcW, srcH);
                            Rectangle destRect = new Rectangle((int)_numX.Value, (int)_numY.Value, (int)_numW.Value, (int)_numH.Value);

                            float opacity = (float)_numOp.Value / 100f;
                            ColorMatrix matrix = new ColorMatrix { Matrix33 = opacity };
                            ImageAttributes attributes = new ImageAttributes();
                            attributes.SetColorMatrix(matrix, ColorMatrixFlag.Default, ColorAdjustType.Bitmap);

                            g.DrawImage(toDraw, destRect, srcRect.X, srcRect.Y, srcRect.Width, srcRect.Height, GraphicsUnit.Pixel, attributes);
                        }
                    }
                    catch { }
                    finally {
                        if (disposeAfter) toDraw.Dispose();
                    }
                }
            }

            // Swap and assign to the picture box
            var old = _preview.Image;
            _preview.Image = activeBmp;
            _useBmp1 = !_useBmp1;
            
            // Note: Since activeBmp is a pre-allocated double-buffer managed by this Form, 
            // we do NOT dispose it. We only dispose the previously active image wrapper if it was not one of our double buffers.
            if (old != null && old != _previewBmp1 && old != _previewBmp2) 
            {
                old.Dispose();
            }
        }

        private void LogAlphaStatus(IntPtr buffer, int w, int h)
        {
            try
            {
                int totalPixels = w * h;
                int alphaZeroCount = 0;
                int alphaFullCount = 0;
                int alphaPartialCount = 0;

                unsafe
                {
                    byte* ptr = (byte*)buffer.ToPointer();
                    // Örnekleme yap (her 100 pikselde bir)
                    for (int i = 0; i < totalPixels; i += 100)
                    {
                        byte a = ptr[i * 4 + 3]; // BGRA formatında 4. byte Alfadır
                        if (a == 0) alphaZeroCount++;
                        else if (a == 255) alphaFullCount++;
                        else alphaPartialCount++;
                    }
                }

                string logMsg = $"[{DateTime.Now:HH:mm:ss}] Logo Debug: W:{w} H:{h} | " +
                                $"Örnekleme (Alpha): Tam Saydam:{alphaZeroCount}, Tam Opak:{alphaFullCount}, Yarı Saydam:{alphaPartialCount}\n";
                
                if (alphaFullCount > 0 && alphaZeroCount == 0 && alphaPartialCount == 0)
                {
                    logMsg += "Kritik Uyarı: Video buffer'ında hiç şeffaf piksel bulunamadı. Tüm pikseller %100 opak (255).\n";
                }

                File.AppendAllText("logo_debug.log", logMsg);
            }
            catch { }
        }

        protected override void OnFormClosing(FormClosingEventArgs e)
        {
            _refreshTimer.Stop();
            _videoPlayer?.Dispose();

            _graphics1?.Dispose();
            _graphics2?.Dispose();
            _previewBmp1?.Dispose();
            _previewBmp2?.Dispose();
            _checkerBrush?.Dispose();

            base.OnFormClosing(e);
        }
    }
}
