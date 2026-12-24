using System;
using System.Drawing;
using System.Windows.Forms;
using System.IO;
using System.Collections.Generic;
using System.Linq;
using System.Runtime.InteropServices;
using BioPlayout.Models;
using BioPlayout;

namespace BioPlayout.Forms
{
    public class AddMediaForm : Form
    {
        public PlaylistItem? ResultItem { get; private set; }
        private TabControl tabs = null!;
        private string _mediaPath;
        private string[] _categories;
        private AppConfig _config;
        private List<NdiSdk.source_t> _ndiSources = new List<NdiSdk.source_t>();
        private IntPtr _ndiRecv = IntPtr.Zero;
        private IntPtr _ndiFinder = IntPtr.Zero;
        private PictureBox _ndiPreview;
        private System.Windows.Forms.Timer _ndiTimer;
        private System.Windows.Forms.Timer _ndiDiscoveryTimer;
        private ListBox _lstNdi;
        private DateTimePicker _dtpStart;
        private CheckBox _chkFixed;
        private TextBox _txtDuration;
        private CheckBox _chkContinuous;

        public AddMediaForm(string mediaPath, string[] categories, AppConfig config)
        {
            _mediaPath = mediaPath;
            _categories = categories;
            _config = config;
            this.Text = "YENİ KAYNAK EKLE";
            this.Size = new Size(700, 700);
            this.BackColor = Color.FromArgb(25, 25, 25);
            this.ForeColor = Color.White;

            tabs = new TabControl { Dock = DockStyle.Fill };
            
            // Canlı Yayın Tabı
            TabPage tabLive = new TabPage("CANLI YAYIN") { BackColor = Color.FromArgb(35, 35, 35), ForeColor = Color.White };
            
            int y = 20;
            Label lblType = new Label { Text = "Yayın Tipi:", Location = new Point(20, y), AutoSize = true, ForeColor = Color.White };
            ComboBox cmbType = new ComboBox { Location = new Point(120, y - 3), Width = 150, DropDownStyle = ComboBoxStyle.DropDownList, BackColor = Color.FromArgb(50, 50, 50), ForeColor = Color.White, FlatStyle = FlatStyle.Flat };
            cmbType.Items.AddRange(new string[] { "RTMP / HLS", "NDI", "SDI", "Mini RTMP Alıcı" });
            cmbType.SelectedIndex = 0;
            y += 40;

            Label lblUrl = new Label { Text = "URL / Kaynak:", Location = new Point(20, y), AutoSize = true, ForeColor = Color.White };
            TextBox txtUrl = new TextBox { Location = new Point(120, y - 3), Width = 400, BackColor = Color.FromArgb(50, 50, 50), ForeColor = Color.White };
            
            ComboBox cmbRtmpIn = new ComboBox { Location = new Point(120, y - 3), Width = 400, DropDownStyle = ComboBoxStyle.DropDownList, BackColor = Color.FromArgb(50, 50, 50), ForeColor = Color.White, FlatStyle = FlatStyle.Flat, Visible = false };
            var activeRtmpInputs = _config.RtmpInputs.Where(i => i.Enabled).ToList();
            foreach(var input in activeRtmpInputs) cmbRtmpIn.Items.Add($"{input.Name} (Port: {input.Port})");
            if (cmbRtmpIn.Items.Count > 0) cmbRtmpIn.SelectedIndex = 0;
            
            y += 40;

            _lstNdi = new ListBox { Location = new Point(120, y), Width = 250, Height = 120, Visible = false, BackColor = Color.FromArgb(45, 45, 45), ForeColor = Color.White, BorderStyle = BorderStyle.FixedSingle };
            _ndiPreview = new PictureBox { Location = new Point(380, y), Width = 250, Height = 120, BackColor = Color.Black, SizeMode = PictureBoxSizeMode.StretchImage, Visible = false, BorderStyle = BorderStyle.FixedSingle };
            y += 130;

            // Planlama Alanı
            GroupBox grpPlan = new GroupBox { Text = "PLANLAMA", Location = new Point(20, y), Width = 640, Height = 150, ForeColor = Color.Yellow };
            
            _chkFixed = new CheckBox { Text = "Sabit Başlangıç Saati:", Location = new Point(20, 30), AutoSize = true, ForeColor = Color.White };
            _dtpStart = new DateTimePicker { Format = DateTimePickerFormat.Time, ShowUpDown = true, Location = new Point(200, 27), Width = 100, Enabled = false, BackColor = Color.FromArgb(50, 50, 50), CalendarForeColor = Color.White };
            _chkFixed.CheckedChanged += (s, e) => _dtpStart.Enabled = _chkFixed.Checked;

            Label lblDur = new Label { Text = "Beklenen Süre (Dakika):", Location = new Point(20, 70), AutoSize = true, ForeColor = Color.White };
            _txtDuration = new TextBox { Text = "30", Location = new Point(200, 67), Width = 100, BackColor = Color.FromArgb(50, 50, 50), ForeColor = Color.White };
            grpPlan.Controls.Add(lblDur);
            
            _chkContinuous = new CheckBox { Text = "Süresiz Yayın (Sinyal Kesilene Kadar)", Location = new Point(20, 110), AutoSize = true, Checked = true, ForeColor = Color.White };
            
            grpPlan.Controls.AddRange(new Control[] { _chkFixed, _dtpStart, _txtDuration, _chkContinuous });
            y += 160;

            _ndiTimer = new System.Windows.Forms.Timer { Interval = 33 };
            _ndiTimer.Tick += (s, e) => CaptureNdiFrame();

            _ndiDiscoveryTimer = new System.Windows.Forms.Timer { Interval = 2000 };
            _ndiDiscoveryTimer.Tick += (s, e) => RefreshNdiSources();

            cmbType.SelectedIndexChanged += (s, e) => {
                txtUrl.Visible = cmbType.SelectedIndex == 0 || cmbType.SelectedIndex == 2;
                cmbRtmpIn.Visible = cmbType.SelectedIndex == 3;
                _lstNdi.Visible = cmbType.SelectedIndex == 1;
                _ndiPreview.Visible = cmbType.SelectedIndex == 1;
                
                if (cmbType.SelectedIndex == 1) {
                    StartNdiDiscovery();
                } else {
                    StopNdiDiscovery();
                    StopNdiPreview();
                }
            };

            _lstNdi.SelectedIndexChanged += (s, e) => {
                if (_lstNdi.SelectedIndex != -1 && _lstNdi.SelectedIndex < _ndiSources.Count) 
                    StartNdiPreview(_ndiSources[_lstNdi.SelectedIndex]);
            };

            Button btnAddLive = new Button { Text = "LİSTEYE EKLE", Location = new Point(120, y), Width = 400, Height = 40, FlatStyle = FlatStyle.Flat, BackColor = Color.DarkRed };
            btnAddLive.Click += (s, e) => {
                string typeStr = cmbType.SelectedItem?.ToString() ?? "CANLI";
                string path = "";
                string title = "";

                if (cmbType.SelectedIndex == 0 || cmbType.SelectedIndex == 2) {
                    path = txtUrl.Text;
                    title = $"{typeStr}: {path}";
                } else if (cmbType.SelectedIndex == 1) {
                    path = _lstNdi.SelectedItem?.ToString() ?? "";
                    title = $"NDI: {path}";
                } else if (cmbType.SelectedIndex == 3) {
                    if (cmbRtmpIn.SelectedIndex != -1) {
                        var selectedInput = activeRtmpInputs[cmbRtmpIn.SelectedIndex];
                        path = $"rtmp://127.0.0.1:{selectedInput.Port}/{selectedInput.StreamKey}";
                        title = $"ALICI: {selectedInput.Name}";
                    }
                }
                
                if (string.IsNullOrEmpty(path)) { MessageBox.Show("Lütfen bir kaynak seçin veya URL girin."); return; }

                int durationMins = 0;
                int.TryParse(_txtDuration.Text, out durationMins);

                ResultItem = new PlaylistItem {
                    Title = title,
                    Path = path,
                    Category = "CANLI",
                    ScheduledTime = _chkFixed.Checked ? _dtpStart.Value : (DateTime?)null,
                    ExpectedDuration = durationMins > 0 ? TimeSpan.FromMinutes(durationMins) : (TimeSpan?)null,
                    IsContinuous = _chkContinuous.Checked
                };
                this.DialogResult = DialogResult.OK;
            };
            tabLive.Controls.AddRange(new Control[] { lblType, cmbType, lblUrl, txtUrl, cmbRtmpIn, _lstNdi, _ndiPreview, grpPlan, btnAddLive });

            // Kütüphane Tabı
            TabPage tabLib = new TabPage("KÜTÜPHANEDEN") { BackColor = Color.FromArgb(35, 35, 35), ForeColor = Color.White };
            TextBox txtSearch = new TextBox { Dock = DockStyle.Top, PlaceholderText = "Video Ara...", BackColor = Color.FromArgb(50, 50, 50), ForeColor = Color.White };
            ListBox lstLib = new ListBox { Dock = DockStyle.Fill, BackColor = Color.FromArgb(20, 20, 20), ForeColor = Color.White, BorderStyle = BorderStyle.None };
            
            txtSearch.TextChanged += (s, e) => LoadLibItems(lstLib, _categories, txtSearch.Text);
            LoadLibItems(lstLib, _categories, "");

            lstLib.DoubleClick += (s, e) => {
                if (lstLib.SelectedItem != null) {
                    string itemStr = lstLib.SelectedItem.ToString()!;
                    ResultItem = new PlaylistItem { Title = itemStr, Path = GetFullPath(itemStr, _categories), Category = "Kütüphane" };
                    this.DialogResult = DialogResult.OK;
                }
            };
            tabLib.Controls.AddRange(new Control[] { lstLib, txtSearch });

            tabs.TabPages.AddRange(new TabPage[] { tabLive, tabLib });
            this.Controls.Add(tabs);
        }

        private void StartNdiDiscovery()
        {
            StopNdiDiscovery();
            NdiSdk.find_create_t findDesc = new NdiSdk.find_create_t { show_local_sources = true };
            _ndiFinder = NdiSdk.FindCreateV2(ref findDesc);
            if (_ndiFinder != IntPtr.Zero) {
                _ndiDiscoveryTimer.Start();
                RefreshNdiSources();
            }
        }

        private void StopNdiDiscovery()
        {
            _ndiDiscoveryTimer.Stop();
            if (_ndiFinder != IntPtr.Zero) {
                NdiSdk.FindDestroy(_ndiFinder);
                _ndiFinder = IntPtr.Zero;
            }
        }

        private void RefreshNdiSources()
        {
            if (_ndiFinder == IntPtr.Zero) return;

            uint numSources = 0;
            IntPtr sourcesPtr = NdiSdk.FindGetCurrentSources(_ndiFinder, out numSources);
            
            if (sourcesPtr != IntPtr.Zero) {
                int size = Marshal.SizeOf(typeof(NdiSdk.source_t));
                List<NdiSdk.source_t> newSources = new List<NdiSdk.source_t>();
                List<string> newNames = new List<string>();

                for (int i = 0; i < numSources; i++) {
                    IntPtr sourcePtr = new IntPtr(sourcesPtr.ToInt64() + (i * size));
                    NdiSdk.source_t source = Marshal.PtrToStructure<NdiSdk.source_t>(sourcePtr);
                    newSources.Add(source);
                    newNames.Add(Marshal.PtrToStringAnsi(source.p_ndi_name) ?? "Unknown");
                }

                // Sadece liste değiştiyse güncelle (titremeyi önlemek için)
                if (newNames.Count != _ndiSources.Count || !newNames.SequenceEqual(_ndiSources.Select(s => Marshal.PtrToStringAnsi(s.p_ndi_name)))) {
                    int selectedIdx = _lstNdi.SelectedIndex;
                    _ndiSources = newSources;
                    _lstNdi.Items.Clear();
                    _lstNdi.Items.AddRange(newNames.ToArray());
                    if (selectedIdx != -1 && selectedIdx < _lstNdi.Items.Count) _lstNdi.SelectedIndex = selectedIdx;
                }
            }
        }

        private void StartNdiPreview(NdiSdk.source_t source)
        {
            StopNdiPreview();
            NdiSdk.recv_create_v3_t recvDesc = new NdiSdk.recv_create_v3_t {
                source_to_connect_to = source,
                color_format = 0, // BGRX
                bandwidth = 0, // Highest
                allow_video_fields = false
            };
            _ndiRecv = NdiSdk.RecvCreateV3(ref recvDesc);
            if (_ndiRecv != IntPtr.Zero) _ndiTimer.Start();
        }

        private void StopNdiPreview()
        {
            _ndiTimer.Stop();
            if (_ndiRecv != IntPtr.Zero) {
                NdiSdk.RecvDestroy(_ndiRecv);
                _ndiRecv = IntPtr.Zero;
            }
        }

        private void CaptureNdiFrame()
        {
            if (_ndiRecv == IntPtr.Zero) return;
            NdiSdk.video_frame_v2_t videoFrame;
            NdiSdk.audio_frame_v2_t audioFrame;
            int frameType = NdiSdk.RecvCaptureV2(_ndiRecv, out videoFrame, out audioFrame, IntPtr.Zero, 10);
            if (frameType == 1) {
                if (videoFrame.p_data != IntPtr.Zero) {
                    try {
                        Bitmap bmp = new Bitmap(videoFrame.xres, videoFrame.yres, videoFrame.line_stride_in_bytes, System.Drawing.Imaging.PixelFormat.Format32bppRgb, videoFrame.p_data);
                        var oldImg = _ndiPreview.Image;
                        _ndiPreview.Image = new Bitmap(bmp);
                        if (oldImg != null) oldImg.Dispose();
                    } catch { }
                }
                NdiSdk.RecvFreeVideoV2(_ndiRecv, ref videoFrame);
            } else if (frameType == 2) {
                NdiSdk.RecvFreeAudioV2(_ndiRecv, ref audioFrame);
            }
        }

        protected override void OnFormClosing(FormClosingEventArgs e)
        {
            StopNdiDiscovery();
            StopNdiPreview();
            base.OnFormClosing(e);
        }

        private void LoadLibItems(ListBox lb, string[] categories, string filter)
        {
            lb.Items.Clear();
            foreach (var cat in categories) {
                string catPath = Path.Combine(_mediaPath, cat);
                if (Directory.Exists(catPath)) {
                    var files = Directory.GetFiles(catPath).Select(Path.GetFileName);
                    foreach (var f in files) {
                        if (f != null && (string.IsNullOrEmpty(filter) || f.ToLower().Contains(filter.ToLower())))
                            lb.Items.Add($"[{cat}] {f}");
                    }
                }
            }
        }

        private string GetFullPath(string item, string[] categories)
        {
            if (item.StartsWith("[")) {
                int endIdx = item.IndexOf("]");
                string cat = item.Substring(1, endIdx - 1);
                string fileName = item.Substring(endIdx + 2);
                return Path.Combine(_mediaPath, cat, fileName);
            }
            return Path.Combine(_mediaPath, item);
        }
    }
}
