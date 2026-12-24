using System;
using System.Drawing;
using System.Windows.Forms;
using System.Net;
using System.Net.Sockets;
using System.Net.Http;
using System.Linq;
using System.Collections.Generic;
using System.IO;
using BioPlayout.Models;
using LibVLCSharp.Shared;


namespace BioPlayout.Forms
{
    public class SettingsForm : Form
    {
        private AppConfig _config;
        private string[] _categories;
        private LibVLC _libVLC;
        private TabControl tabs = null!;
        private string _localIp = "Tespit ediliyor...";
        private string _publicIp = "Tespit ediliyor...";
        private Label lblIps = null!;
        
        public SettingsForm(AppConfig config, string[] categories, LibVLC libVLC)
        {
            _config = config;
            _categories = categories;
            _libVLC = libVLC;
            DetectIPs();
            // 5 adet RTMP Girişi hazırla
            if (_config.RtmpInputs.Count == 0) {
                for (int i = 1; i <= 5; i++) {
                    _config.RtmpInputs.Add(new RtmpInputConfig { 
                        Name = $"RTMP Giriş {i}", 
                        Port = 1935 + i,
                        RecordPath = @"C:\rtmpkayit"
                    });
                }
            }
            else
            {
                // Mevcut girişlerde yol boşsa varsayılanı ata
                foreach(var input in _config.RtmpInputs)
                {
                    if (string.IsNullOrEmpty(input.RecordPath)) input.RecordPath = @"C:\rtmpkayit";
                }
            }
            tabs = new TabControl();
            this.Text = "SİSTEM AYARLARI";
            this.Size = new Size(700, 650);
            this.BackColor = Color.FromArgb(25, 25, 25);
            this.ForeColor = Color.White;
            this.FormBorderStyle = FormBorderStyle.FixedDialog;
            this.StartPosition = FormStartPosition.CenterParent;

            InitializeTabs();
        }

        private void InitializeTabs()
        {
            tabs = new TabControl { Dock = DockStyle.Fill };
            
            CheckBox? chkWeatherEnabled = null;
            CheckBox? chkWeatherLocalOnly = null;
            NumericUpDown? numWeatherRotationSpeed = null;
            DataGridView? dgvWeatherCities = null;
            TextBox? txtWeatherMapPath = null;
            CheckBox? chkWeatherMapGuide = null;
            
            ComboBox? cmbWeatherMode = null;
            ComboBox? cmbWeatherSelectedProvince = null;
            TextBox? txtWeatherSelectedDistrict = null;
            CheckBox? chkWeatherDetailsEnabled = null;
            CheckBox? chkWeatherForecast3DayEnabled = null;
            CheckBox? chkDownloadCityPhotos = null;
            
            // --- ÇIKIŞ AYARLARI ---
            TabPage tabOutput = new TabPage("ÇIKIŞ") { BackColor = Color.FromArgb(35, 35, 35), ForeColor = Color.White };
            FlowLayoutPanel flowOutput = new FlowLayoutPanel { 
                Dock = DockStyle.Fill, 
                AutoScroll = true, 
                Padding = new Padding(15),
                FlowDirection = FlowDirection.TopDown,
                WrapContents = false
            };

            AddGroupTitle(flowOutput, "GENEL ÇIKIŞ");
            var cmbRes = AddComboBox(flowOutput, "Çıkış Çözünürlüğü:", new string[] { "1920x1080", "1280x720", "720x576" }, _config.OutputResolution);

            AddGroupTitle(flowOutput, "NDI ÇIKIŞ");
            var chkNdi = AddCheckBox(flowOutput, "NDI Etkinleştir", _config.NdiEnabled);
            var txtNdiName = AddTextBox(flowOutput, "NDI Kanal İsmi:", _config.NdiName);
            var txtNdiAudioDelay = AddTextBox(flowOutput, "NDI Ses Geciktirme (ms):", _config.NdiAudioDelayMs.ToString());

            AddGroupTitle(flowOutput, "SDI ÇIKIŞ");
            var chkSdi = AddCheckBox(flowOutput, "SDI Etkinleştir", _config.SdiEnabled);
            var cmbSdiCard = AddComboBox(flowOutput, "Kart Seç:", new string[] { "Blackmagic DeckLink", "AJA Kona", "Bluefish444" }, _config.SdiCard);

            AddGroupTitle(flowOutput, "RTMP ÇIKIŞ");
            var chkRtmp = AddCheckBox(flowOutput, "RTMP Etkinleştir", _config.RtmpEnabled);
            var txtRtmpUrl = AddTextBox(flowOutput, "RTMP Adres:", _config.RtmpUrl);
            var txtRtmpKey = AddTextBox(flowOutput, "RTMP Şifre (Key):", _config.RtmpKey);

            AddGroupTitle(flowOutput, "DİĞER YAYINLAR");
            var chkSrt = AddCheckBox(flowOutput, "SRT Etkinleştir", _config.SrtEnabled);
            var txtSrtUrl = AddTextBox(flowOutput, "SRT URL:", _config.SrtUrl);
            var chkUdp = AddCheckBox(flowOutput, "UDP Etkinleştir", _config.UdpEnabled);
            var txtUdpUrl = AddTextBox(flowOutput, "UDP URL:", _config.UdpUrl);
            var chkHls = AddCheckBox(flowOutput, "HLS / M3U8 Etkinleştir", _config.HlsEnabled);
            var txtHlsPath = AddTextBox(flowOutput, "HLS Kayıt Yolu:", _config.HlsPath);
            var chkEpg = AddCheckBox(flowOutput, "XML (EPG) Çıktısı", _config.EpgEnabled);
            var txtEpgPath = AddEpgFileBox(flowOutput, "EPG XML Kayıt Yolu:", _config.EpgPath);

            AddStreamingGuidePanel(flowOutput);

            tabOutput.Controls.Add(flowOutput);

            // --- GÖRÜNTÜ AYARLARI ---
            TabPage tabVideo = new TabPage("GÖRÜNTÜ") { BackColor = Color.FromArgb(35, 35, 35), ForeColor = Color.White };
            FlowLayoutPanel flowVideo = new FlowLayoutPanel { Dock = DockStyle.Fill, FlowDirection = FlowDirection.TopDown, WrapContents = false, Padding = new Padding(15) };
            AddGroupTitle(flowVideo, "VİDEO İŞLEME");
            AddComboBox(flowVideo, "Önizleme Kalitesi:", new string[] { "Düşük", "Orta", "Yüksek" }, "Orta");
            tabVideo.Controls.Add(flowVideo);



            // --- RTMP ALICI (GİRİŞ) ---
            TabPage tabRtmpIn = new TabPage("RTMP ALICI") { BackColor = Color.FromArgb(35, 35, 35), ForeColor = Color.White };
            FlowLayoutPanel flowRtmpIn = new FlowLayoutPanel { Dock = DockStyle.Fill, AutoScroll = true, FlowDirection = FlowDirection.TopDown, WrapContents = false, Padding = new Padding(15) };
            
            AddGroupTitle(flowRtmpIn, "IP ADRESLERİNİZ");
            lblIps = new Label { 
                Text = $"Yerel IP: {_localIp}\nDış IP: {_publicIp}", 
                Width = 580, Height = 50, 
                ForeColor = Color.LightBlue, 
                Font = new Font("Consolas", 10, FontStyle.Bold),
                Margin = new Padding(10, 5, 0, 10)
            };
            flowRtmpIn.Controls.Add(lblIps);

            var rtmpControls = new List<(CheckBox en, TextBox name, TextBox port, TextBox key, TextBox path)>();

            for (int i = 0; i < 5; i++)
            {
                var cfg = _config.RtmpInputs[i];
                AddGroupTitle(flowRtmpIn, $"GİRİŞ #{i + 1}");
                var chk = AddCheckBox(flowRtmpIn, "Bu Girişi Etkinleştir", cfg.Enabled);
                var txtName = AddTextBox(flowRtmpIn, "Giriş Adı:", cfg.Name);
                var txtPort = AddTextBox(flowRtmpIn, "Port:", cfg.Port.ToString());
                var txtKey = AddTextBox(flowRtmpIn, "Stream Key:", cfg.StreamKey);
                
                // Tam Adres Gösterimi
                Label lblFullUrl = new Label { 
                    Text = $"Gönderilecek Adres: rtmp://{_localIp}:{cfg.Port}/live/{cfg.StreamKey}", 
                    Width = 580, Height = 25, 
                    ForeColor = Color.Gray, 
                    Font = new Font("Segoe UI", 8, FontStyle.Italic),
                    Margin = new Padding(10, 0, 0, 5)
                };
                flowRtmpIn.Controls.Add(lblFullUrl);

                // Port veya Key değiştikçe adresi güncelle
                txtPort.TextChanged += (s, e) => lblFullUrl.Text = $"Gönderilecek Adres: rtmp://{_localIp}:{txtPort.Text}/live/{txtKey.Text}";
                txtKey.TextChanged += (s, e) => lblFullUrl.Text = $"Gönderilecek Adres: rtmp://{_localIp}:{txtPort.Text}/live/{txtKey.Text}";

                var txtPath = AddPathBox(flowRtmpIn, "Kayıt Yolu:", cfg.RecordPath);
                rtmpControls.Add((chk, txtName, txtPort, txtKey, txtPath));
            }
            tabRtmpIn.Controls.Add(flowRtmpIn);

            // --- RTÜK & LOGO ---
            TabPage tabRtuk = new TabPage("RTÜK & LOGO") { BackColor = Color.FromArgb(35, 35, 35), ForeColor = Color.White };
            FlowLayoutPanel flowRtuk = new FlowLayoutPanel { Dock = DockStyle.Fill, AutoScroll = true, FlowDirection = FlowDirection.TopDown, WrapContents = false, Padding = new Padding(15) };
            
            AddGroupTitle(flowRtuk, "LOGO DOSYALARI");
            var txtLogo = AddFileBox(flowRtuk, "Kanal Logosu:", _config.LogoPath, _config.MainLogoSettings);
            var txtAdLogo = AddFileBox(flowRtuk, "Reklam Logosu:", _config.AdLogoPath, _config.AdLogoSettings);
            var txtPsaLogo = AddFileBox(flowRtuk, "Kamu Spotu Logosu:", _config.PsaLogoPath, _config.PsaLogoSettings);
            var txtLiveLogo = AddFileBox(flowRtuk, "Canlı İbaresi:", _config.LiveLogoPath, _config.LiveLogoSettings);

            AddGroupTitle(flowRtuk, "RTÜK KURALLARI");
            var cmbPsaMode = AddComboBox(flowRtuk, "Kamu Spotu Logo Modu:", new string[] { "Normal + Kamu Spotu", "Reklam + Kamu Spotu", "Sadece Kamu Spotu" }, _config.PsaMode.ToString());
            var txtAdLimit = AddTextBox(flowRtuk, "Saatlik Reklam Sınırı (dk):", _config.RtukAdLimitMinutes.ToString());

            AddGroupTitle(flowRtuk, "AZ SONRA (NEXT UP)");
            var chkAzSonra = AddCheckBox(flowRtuk, "Az Sonra Bandını Etkinleştir", _config.AzSonraEnabled);
            Label lblAzInfo = new Label { Text = "Hangi kategorilerde 'Az Sonra' gösterilsin?", Width = 580, Height = 20, ForeColor = Color.Gray, Font = new Font("Segoe UI", 8) };
            flowRtuk.Controls.Add(lblAzInfo);
            var clbAzSonra = AddCheckedListBox(flowRtuk, _categories, _config.AzSonraCategories);

            tabRtuk.Controls.Add(flowRtuk);

            // --- AI AYARLARI ---
            TabPage tabAi = new TabPage("AI") { BackColor = Color.FromArgb(35, 35, 35), ForeColor = Color.White };
            FlowLayoutPanel flowAi = new FlowLayoutPanel { Dock = DockStyle.Fill, FlowDirection = FlowDirection.TopDown, WrapContents = false, Padding = new Padding(15) };
            var chkAi = AddCheckBox(flowAi, "Manuel AI / Akıllı Kuşak Planlayıcıyı Etkinleştir", _config.AiEnabled);
            
            AddGroupTitle(flowAi, "MANUEL AI - AKILLI YAYIN KUŞAKLARI ŞABLONU");
            Label lblAiInfo = new Label { 
                Text = "Günün bölümlerine (Kuşaklara) göre yayınlanacak kategori/tür şablonunu belirleyin. Virgülle ayırarak birden fazla tür yazabilirsiniz. Akıllı planlayıcı kütüphanenizden bu türlere uyan içerikleri otomatik yerleştirir.", 
                Width = 580, Height = 45, ForeColor = Color.Gray, Font = new Font("Segoe UI", 8) 
            };
            flowAi.Controls.Add(lblAiInfo);

            var txtMorning = AddTextBox(flowAi, "Sabah Kuşağı (06:00-12:00):", _config.DaypartMorningGenres ?? "Haber, Çizgi Film, Çocuk");
            var txtAfternoon = AddTextBox(flowAi, "Öğle Kuşağı (12:00-18:00):", _config.DaypartAfternoonGenres ?? "Belgesel, Yemek, Yaşam, Kadın");
            var txtPrime = AddTextBox(flowAi, "Prime Time (18:00-00:00):", _config.DaypartPrimeGenres ?? "Sinema, Komedi, Yabancı Sinema, Drama, Dizi");
            var txtNight = AddTextBox(flowAi, "Gece Kuşağı (00:00-06:00):", _config.DaypartNightGenres ?? "Müzik, Gece Sineması, Talk Show, Eğlence");

            Button btnFillInternet = new Button { 
                Text = "İNTERNET YAYIN ŞABLONLARINI DOLDUR (ÖNERİ)", 
                Width = 580, Height = 35, FlatStyle = FlatStyle.Flat, 
                BackColor = Color.FromArgb(0, 120, 215), ForeColor = Color.White, 
                Font = new Font("Segoe UI", 9, FontStyle.Bold), Margin = new Padding(10, 15, 10, 10) 
            };
            btnFillInternet.Click += (s, e) => {
                txtMorning.Text = "Haber, Sabah Programı, Çizgi Film, Çocuk";
                txtAfternoon.Text = "Belgesel, Yemek, Yaşam, Kadın, Aktüalite";
                txtPrime.Text = "Sinema, Komedi, Yabancı Sinema, Drama, Dizi";
                txtNight.Text = "Müzik, Late Night, Talk Show, Eğlence";
                MessageBox.Show("Popüler TV yayın kuşakları şablonu internet verilerine göre dolduruldu! Ayarları kaydetmeyi unutmayın.", "Şablon Yüklendi", MessageBoxButtons.OK, MessageBoxIcon.Information);
            };
            flowAi.Controls.Add(btnFillInternet);
            tabAi.Controls.Add(flowAi);

            // --- SİSTEM ---
            TabPage tabSystem = new TabPage("SİSTEM") { BackColor = Color.FromArgb(35, 35, 35), ForeColor = Color.White };
            FlowLayoutPanel flowSystem = new FlowLayoutPanel { Dock = DockStyle.Fill, AutoScroll = true, FlowDirection = FlowDirection.TopDown, WrapContents = false, Padding = new Padding(15) };
            AddGroupTitle(flowSystem, "BİLDİRİMLER");
            Label lblNotifyInfo = new Label { Text = "Hangi kategoriler için sistem bildirimi yapılsın?", Width = 580, Height = 20, ForeColor = Color.Gray, Font = new Font("Segoe UI", 8) };
            flowSystem.Controls.Add(lblNotifyInfo);
            var clbNotify = AddCheckedListBox(flowSystem, _categories, _config.NotificationCategories);
            
            AddGroupTitle(flowSystem, "VARSAYILANLAR");
            var txtDefRec = AddPathBox(flowSystem, "Varsayılan Kayıt Yolu:", _config.RtmpInputs.FirstOrDefault()?.RecordPath ?? @"C:\rtmpkayit");

            AddGroupTitle(flowSystem, "LOGO DÖNÜŞTÜRÜCÜ (AUTO-FIX)");
            var txtFfmpeg = AddPathBox(flowSystem, "FFmpeg.exe Yolu:", _config.FfmpegPath);
            Label lblFixInfo = new Label { Text = "Mavi arka planlı videoları şeffaf VP9'a dönüştürür.", Width = 580, Height = 20, ForeColor = Color.Gray, Font = new Font("Segoe UI", 8) };
            flowSystem.Controls.Add(lblFixInfo);
            
            Button btnFixLogo = new Button { Text = "LOGO ŞEFFAFLIĞINI TAMİR ET (DÖNÜŞTÜR)", Width = 580, Height = 40, FlatStyle = FlatStyle.Flat, BackColor = Color.DarkGreen, ForeColor = Color.White, Font = new Font("Segoe UI", 9, FontStyle.Bold), Margin = new Padding(10, 5, 10, 10) };
            btnFixLogo.Click += (s, e) => {
                string ffmpeg = txtFfmpeg.Text;
                if (!File.Exists(ffmpeg)) { MessageBox.Show("Hata: FFmpeg.exe bulunamadı! Lütfen geçerli bir yol seçin."); return; }

                using (OpenFileDialog ofd = new OpenFileDialog { Title = "Dönüştürülecek Logoyu Seçin", Filter = "Video Dosyaları|*.mp4;*.mkv;*.mov;*.avi;*.wmv;*.webm" }) {
                    if (ofd.ShowDialog() == DialogResult.OK) {
                        string input = ofd.FileName;
                        string output = Path.Combine(Path.GetDirectoryName(input)!, Path.GetFileNameWithoutExtension(input) + "_TRANSPARENT.webm");
                        
                        try {
                            btnFixLogo.Enabled = false;
                            btnFixLogo.Text = "DÖNÜŞTÜRÜLÜYOR... LÜTFEN BEKLEYİN";
                            
                            // FFmpeg komutu: VP9 + Alpha kanalını koruyarak WebM yap (En uyumlu ayarlar)
                            string args = $"-i \"{input}\" -c:v libvpx-vp9 -pix_fmt yuva420p -lossless 1 -auto-alt-ref 0 -metadata:s:v:0 alpha_mode=1 -y \"{output}\"";
                            
                            var psi = new System.Diagnostics.ProcessStartInfo {
                                FileName = ffmpeg,
                                Arguments = args,
                                CreateNoWindow = true,
                                UseShellExecute = false,
                                WindowStyle = System.Diagnostics.ProcessWindowStyle.Hidden
                            };
                            
                            var proc = System.Diagnostics.Process.Start(psi);
                            proc?.WaitForExit();
                            
                            if (File.Exists(output)) {
                                MessageBox.Show($"Başarılı! Yeni şeffaf logonuz oluşturuldu:\n{output}\n\nŞimdi bu dosyayı ayarlardan logo olarak seçebilirsiniz.");
                            } else {
                                MessageBox.Show("Dönüştürme başarısız oldu. Lütfen FFmpeg ayarlarını kontrol edin.");
                            }
                        } catch (Exception ex) {
                            MessageBox.Show("Hata: " + ex.Message);
                        } finally {
                            btnFixLogo.Enabled = true;
                            btnFixLogo.Text = "LOGO ŞEFFAFLIĞINI TAMİR ET (DÖNÜŞTÜR)";
                        }
                    }
                }
            };
            flowSystem.Controls.Add(btnFixLogo);

            AddGroupTitle(flowSystem, "ÖN-YÜKLEME (PREFETCH)");
            var chkPrefetch = AddCheckBox(flowSystem, "Akıllı Ön-Yükleme Mekanizmasını Etkinleştir (SSD Arabellek)", _config.PrefetchEnabled);
            Label lblPrefetchInfo = new Label { Text = "Ağdaki (SMB/NAS/UNC) büyük dosyaları arka planda yerel SSD'ye önceden yükler.", Width = 580, Height = 20, ForeColor = Color.Gray, Font = new Font("Segoe UI", 8) };
            flowSystem.Controls.Add(lblPrefetchInfo);

            tabSystem.Controls.Add(flowSystem);
                                // --- HAVA DURUMU AYARLARI ---
            TabPage tabWeather = new TabPage("HAVA DURUMU") { BackColor = Color.FromArgb(30, 30, 30), ForeColor = Color.White };
            FlowLayoutPanel flowWeather = new FlowLayoutPanel { Dock = DockStyle.Fill, AutoScroll = true, Padding = new Padding(15) };

            // 1. Ana Kontroller Paneli (On-Air ve Rotation)
            Panel pnlWOpts = new Panel { Width = 580, Height = 110, BackColor = Color.FromArgb(40, 40, 40) };
            chkWeatherEnabled = new CheckBox { Text = "Hava Durumu Katmanını Yayına Ver (ON-AIR)", Checked = _config.WeatherEnabled, Location = new Point(15, 12), Width = 450, Font = new Font("Segoe UI", 9.5f, FontStyle.Bold), ForeColor = Color.Yellow };
            Label lblRotSpeed = new Label { Text = "Slayt Rotasyon Süresi (sn):", Location = new Point(15, 45), Width = 180, Font = new Font("Segoe UI", 9) };
            numWeatherRotationSpeed = new NumericUpDown { Value = _config.WeatherRotationSpeedSeconds, Minimum = 2, Maximum = 60, Location = new Point(200, 43), Width = 80, BackColor = Color.FromArgb(55, 55, 55), ForeColor = Color.White };
            chkWeatherLocalOnly = new CheckBox { Text = "Slaytta Sadece Yerel (İlçe) Şehirleri Döndür", Checked = _config.WeatherLocalOnly, Location = new Point(15, 75), Width = 450, Font = new Font("Segoe UI", 9) };
            pnlWOpts.Controls.AddRange(new Control[] { chkWeatherEnabled, lblRotSpeed, numWeatherRotationSpeed, chkWeatherLocalOnly });
            flowWeather.Controls.Add(pnlWOpts);

            // 2. Yayın Modu Seçimi Grubu (TRT / CNN Türk Meteoroloji Seviyesi)
            GroupBox grpTVMode = new GroupBox { Text = "TV YAYIN MODU VE COĞRAFİ AYARLAR", Width = 580, Height = 175, ForeColor = Color.Aqua, Font = new Font("Segoe UI", 9, FontStyle.Bold) };
            Panel pnlTVInner = new Panel { Dock = DockStyle.Fill, BackColor = Color.FromArgb(35, 35, 35) };
            
            Label lblMode = new Label { Text = "Yayın Modu:", Location = new Point(15, 15), Width = 100, ForeColor = Color.White, Font = new Font("Segoe UI", 9, FontStyle.Regular) };
            cmbWeatherMode = new ComboBox { Location = new Point(130, 11), Width = 280, BackColor = Color.FromArgb(55, 55, 55), ForeColor = Color.White, FlatStyle = FlatStyle.Flat };
            cmbWeatherMode.Items.AddRange(new object[] { "Türkiye Geneli (7 Bölge Zoom)", "Bölgesel Mod", "İl Bazlı (İlçeler Arası Wander)", "İlçe Bazlı (Tekil Detay)" });
            
            // Map configuration fields to UI selections
            if (_config.WeatherMode == "Turkey") cmbWeatherMode.SelectedIndex = 0;
            else if (_config.WeatherMode == "Regional") cmbWeatherMode.SelectedIndex = 1;
            else if (_config.WeatherMode == "Province") cmbWeatherMode.SelectedIndex = 2;
            else if (_config.WeatherMode == "District") cmbWeatherMode.SelectedIndex = 3;
            else cmbWeatherMode.SelectedIndex = 0;

            Panel pnlRegionOpts = new Panel { Location = new Point(15, 48), Size = new Size(540, 110), BackColor = Color.Transparent };
            
            Label lblProv = new Label { Text = "Aktif İl:", Location = new Point(0, 10), Width = 90, ForeColor = Color.White, Font = new Font("Segoe UI", 9, FontStyle.Regular) };
            cmbWeatherSelectedProvince = new ComboBox { Location = new Point(115, 6), Width = 200, BackColor = Color.FromArgb(55, 55, 55), ForeColor = Color.White, FlatStyle = FlatStyle.Flat };
            cmbWeatherSelectedProvince.Items.AddRange(new object[] { "İstanbul", "Ankara", "İzmir", "Tekirdağ", "Antalya", "Trabzon", "Sivas", "Erzurum", "Diyarbakır", "Sinop", "Muğla" });
            cmbWeatherSelectedProvince.SelectedItem = _config.WeatherSelectedProvince ?? "İstanbul";

            Label lblDist = new Label { Text = "Aktif İlçe:", Location = new Point(0, 42), Width = 90, ForeColor = Color.White, Font = new Font("Segoe UI", 9, FontStyle.Regular) };
            txtWeatherSelectedDistrict = new TextBox { Text = _config.WeatherSelectedDistrict ?? "Süleymanpaşa", Location = new Point(115, 39), Width = 200, BackColor = Color.FromArgb(55, 55, 55), ForeColor = Color.White, BorderStyle = BorderStyle.FixedSingle };

            CheckBox chkDetails = new CheckBox { Text = "Meteoroloji Bilgi Paneli (Hissedilen, Nem, vb.)", Checked = _config.WeatherDetailsEnabled, Location = new Point(0, 72), Width = 320, ForeColor = Color.White, Font = new Font("Segoe UI", 9, FontStyle.Regular) };
            CheckBox chkForecast = new CheckBox { Text = "3 Günlük Tahmin Kartlarını Göster", Checked = _config.WeatherForecast3DayEnabled, Location = new Point(325, 72), Width = 210, ForeColor = Color.White, Font = new Font("Segoe UI", 9, FontStyle.Regular) };

            chkWeatherDetailsEnabled = chkDetails;
            chkWeatherForecast3DayEnabled = chkForecast;

            pnlRegionOpts.Controls.AddRange(new Control[] { lblProv, cmbWeatherSelectedProvince, lblDist, txtWeatherSelectedDistrict, chkDetails, chkForecast });
            pnlTVInner.Controls.AddRange(new Control[] { lblMode, cmbWeatherMode, pnlRegionOpts });
            grpTVMode.Controls.Add(pnlTVInner);
            flowWeather.Controls.Add(grpTVMode);

            // Dynamically show/hide context panels based on mode
            Action updateModeUi = () => {
                string sel = cmbWeatherMode.SelectedItem?.ToString() ?? "";
                bool needsProv = sel.Contains("İl Bazlı") || sel.Contains("İlçe Bazlı");
                bool needsDist = sel.Contains("İlçe Bazlı");

                lblProv.Visible = needsProv;
                cmbWeatherSelectedProvince.Visible = needsProv;
                lblDist.Visible = needsDist;
                txtWeatherSelectedDistrict.Visible = needsDist;
            };
            cmbWeatherMode.SelectedIndexChanged += (s, e) => updateModeUi();
            updateModeUi();

            // 3. Görsel ve Dosya Yapılandırması Grubu
            GroupBox grpVisuals = new GroupBox { Text = "HARİTA VE GÖRSEL AYARLARI", Width = 580, Height = 115, ForeColor = Color.MediumSpringGreen, Font = new Font("Segoe UI", 9, FontStyle.Bold) };
            Panel pnlVInner = new Panel { Dock = DockStyle.Fill, BackColor = Color.FromArgb(35, 35, 35) };

            Label lblWMap = new Label { Text = "SVG Harita:", Location = new Point(15, 18), Width = 100, ForeColor = Color.White, Font = new Font("Segoe UI", 9, FontStyle.Regular) };
            txtWeatherMapPath = new TextBox { Text = _config.WeatherMapPath, Location = new Point(130, 15), Width = 280, BackColor = Color.FromArgb(55, 55, 55), ForeColor = Color.White, BorderStyle = BorderStyle.FixedSingle };
            Button btnWMapBrowse = new Button { Text = "SVG SEÇ", Location = new Point(420, 12), Width = 140, FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(0, 120, 215), ForeColor = Color.White };
            btnWMapBrowse.Click += (s, e) => {
                using (OpenFileDialog ofd = new OpenFileDialog { Filter = "SVG Haritaları|*.svg|Tüm Dosyalar|*.*" })
                {
                    if (ofd.ShowDialog() == DialogResult.OK)
                    {
                        txtWeatherMapPath.Text = ofd.FileName;
                    }
                }
            };

            chkWeatherMapGuide = new CheckBox { Text = "Hizalama Çizergesi Göster (Saydam Türkiye Sınırı)", Checked = _config.ShowWeatherMapGuide, Location = new Point(15, 50), Width = 400, ForeColor = Color.White, Font = new Font("Segoe UI", 9, FontStyle.Regular) };
            chkDownloadCityPhotos = new CheckBox { Text = "Wikimedia Arka Planlarını Otomatik İndir ve Cache Et", Checked = _config.DownloadCityPhotos, Location = new Point(15, 80), Width = 400, ForeColor = Color.White, Font = new Font("Segoe UI", 9, FontStyle.Regular) };

            pnlVInner.Controls.AddRange(new Control[] { lblWMap, txtWeatherMapPath, btnWMapBrowse, chkWeatherMapGuide, chkDownloadCityPhotos });
            grpVisuals.Controls.Add(pnlVInner);
            flowWeather.Controls.Add(grpVisuals);

            // 4. Şehir Listesi Grubu
            GroupBox grpWeatherCities = new GroupBox { Text = "AKTİF METEOROLOJİ ŞEHİRLERİ VE DERECELERİ", Width = 580, Height = 280, ForeColor = Color.White, Font = new Font("Segoe UI", 9, FontStyle.Bold) };
            dgvWeatherCities = new DataGridView { 
                Dock = DockStyle.Fill, 
                BackgroundColor = Color.FromArgb(20, 20, 20), 
                ForeColor = Color.Black,
                RowHeadersVisible = false,
                AllowUserToResizeRows = false,
                AutoSizeColumnsMode = DataGridViewAutoSizeColumnsMode.Fill,
                SelectionMode = DataGridViewSelectionMode.FullRowSelect,
                MultiSelect = false
            };
            dgvWeatherCities.Columns.Add(new DataGridViewTextBoxColumn { Name = "cityName", HeaderText = "Şehir / İlçe", Width = 150 });
            dgvWeatherCities.Columns.Add(new DataGridViewTextBoxColumn { Name = "cityTemp", HeaderText = "Derece (°)", Width = 60 });
            dgvWeatherCities.Columns.Add(new DataGridViewTextBoxColumn { Name = "cityCond", HeaderText = "Durum (Güneşli, vb.)", Width = 130 });
            dgvWeatherCities.Columns.Add(new DataGridViewCheckBoxColumn { Name = "cityIsLocal", HeaderText = "Yerel Mi?", Width = 70 });

            if (_config.WeatherCities != null)
            {
                foreach (var city in _config.WeatherCities)
                {
                    dgvWeatherCities.Rows.Add(city.Name, city.Temperature, city.Condition, city.IsLocal);
                }
            }

            Panel pnlListCmds = new Panel { Dock = DockStyle.Bottom, Height = 40 };
            Button btnWAdd = new Button { Text = "YENİ ŞEHİR EKLE", Dock = DockStyle.Left, Width = 130, FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(0, 120, 215), ForeColor = Color.White };
            btnWAdd.Click += (s, ev) => {
                string input = InputBox.ShowDialog(
                    "Eklemek istediğiniz şehri, ilçeyi veya bölgeyi yazın:\n- Bölge Seçenekleri: 'tekirdağ', 'trakya', 'marmara', 'tüm türkiye'\n- Tekil Şehir: Şehir adını girin (Örn: 'sivas', 'rize', 'sinop')",
                    "YENİ METEOROLOJİ BÖLGESİ/ŞEHRİ EKLE"
                );

                if (string.IsNullOrWhiteSpace(input)) return;
                string query = input.Trim().ToLowerInvariant().Replace('I', 'ı').Replace('i', 'i');

                if (query == "tekirdağ" || query == "tekirdag")
                {
                    var tekirdagDistricts = new (string Name, bool IsLocal)[] {
                        ("Tekirdağ", true), ("Süleymanpaşa", true), ("Çorlu", true), ("Çerkezköy", true), ("Malkara", true), 
                        ("Şarköy", true), ("Hayrabolu", true), ("Ergene", true), ("Kapaklı", true), 
                        ("Muratlı", true), ("Saray", true), ("Marmaraereğlisi", true)
                    };
                    foreach (var d in tekirdagDistricts) {
                        if (!dgvWeatherCities.Rows.Cast<DataGridViewRow>().Any(r => r.Cells["cityName"].Value?.ToString()?.ToLowerInvariant() == d.Name.ToLowerInvariant()))
                            dgvWeatherCities.Rows.Add(d.Name, 20, "Güneşli", d.IsLocal);
                    }
                }
                else if (query == "trakya")
                {
                    var trakyaPreset = new (string Name, bool IsLocal)[] {
                        ("Tekirdağ", true), ("Süleymanpaşa", true), ("Çorlu", true), ("Çerkezköy", true), ("Malkara", true), 
                        ("Şarköy", true), ("Hayrabolu", true), ("Ergene", true), ("Kapaklı", true), 
                        ("Muratlı", true), ("Saray", true), ("Marmaraereğlisi", true),
                        ("Edirne", false), ("Kırklareli", false), ("Lüleburgaz", false), ("Keşan", false), ("Uzunköprü", false)
                    };
                    foreach (var d in trakyaPreset) {
                        if (!dgvWeatherCities.Rows.Cast<DataGridViewRow>().Any(r => r.Cells["cityName"].Value?.ToString()?.ToLowerInvariant() == d.Name.ToLowerInvariant()))
                            dgvWeatherCities.Rows.Add(d.Name, 20, "Güneşli", d.IsLocal);
                    }
                }
                else if (query == "marmara")
                {
                    var marmaraPreset = new (string Name, bool IsLocal)[] {
                        ("İstanbul", false), ("Bursa", false), ("Kocaeli", false), ("Balıkesir", false), 
                        ("Çanakkale", false), ("Tekirdağ", true), ("Sakarya", false), ("Yalova", false), 
                        ("Edirne", false), ("Kırklareli", false)
                    };

                    foreach (var d in marmaraPreset) {
                        if (!dgvWeatherCities.Rows.Cast<DataGridViewRow>().Any(r => r.Cells["cityName"].Value?.ToString()?.ToLowerInvariant() == d.Name.ToLowerInvariant()))
                            dgvWeatherCities.Rows.Add(d.Name, 20, "Güneşli", d.IsLocal);
                    }
                }
                else if (query == "tüm türkiye" || query == "tum turkiye" || query == "türkiye" || query == "turkiye")
                {
                    var trPreset = new (string Name, bool IsLocal)[] {
                        ("Adana", false), ("Adıyaman", false), ("Afyonkarahisar", false), ("Ağrı", false), 
                        ("Amasya", false), ("Ankara", false), ("Antalya", false), ("Artvin", false), 
                        ("Aydın", false), ("Balıkesir", false), ("Bilecik", false), ("Bingöl", false), 
                        ("Bitlis", false), ("Bolu", false), ("Burdur", false), ("Bursa", false), 
                        ("Çanakkale", false), ("Çankırı", false), ("Çorum", false), ("Denizli", false), 
                        ("Diyarbakır", false), ("Edirne", false), ("Elazığ", false), ("Erzincan", false), 
                        ("Erzurum", false), ("Eskişehir", false), ("Gaziantep", false), ("Giresun", false), 
                        ("Gümüşhane", false), ("Hakkari", false), ("Hatay", false), ("Isparta", false), 
                        ("Mersin", false), ("İstanbul", false), ("İzmir", false), ("Kars", false), 
                        ("Kastamonu", false), ("Kayseri", false), ("Kırklareli", false), ("Kırşehir", false), 
                        ("Kocaeli", false), ("Konya", false), ("Kütahya", false), ("Malatya", false), 
                        ("Manisa", false), ("Kahramanmaraş", false), ("Mardin", false), ("Muğla", false), 
                        ("Muş", false), ("Nevşehir", false), ("Niğde", false), ("Ordu", false), 
                        ("Rize", false), ("Sakarya", false), ("Samsun", false), ("Siirt", false), 
                        ("Sinop", false), ("Sivas", false), ("Tekirdağ", false), ("Tokat", false), 
                        ("Trabzon", false), ("Tunceli", false), ("Şanlıurfa", false), ("Uşak", false), 
                        ("Van", false), ("Yozgat", false), ("Zonguldak", false), ("Aksaray", false), 
                        ("Bayburt", false), ("Karaman", false), ("Kırıkkale", false), ("Batman", false), 
                        ("Şırnak", false), ("Bartın", false), ("Ardahan", false), ("Iğdır", false), 
                        ("Yalova", false), ("Karabük", false), ("Kilis", false), ("Osmaniye", false), 
                        ("Düzce", false)
                    };
                    foreach (var d in trPreset) {
                        if (!dgvWeatherCities.Rows.Cast<DataGridViewRow>().Any(r => r.Cells["cityName"].Value?.ToString()?.ToLowerInvariant() == d.Name.ToLowerInvariant()))
                            dgvWeatherCities.Rows.Add(d.Name, 20, "Güneşli", d.IsLocal);
                    }
                }
                else
                {
                    string titleCase = System.Globalization.CultureInfo.CurrentCulture.TextInfo.ToTitleCase(query);
                    if (!dgvWeatherCities.Rows.Cast<DataGridViewRow>().Any(r => r.Cells["cityName"].Value?.ToString()?.ToLowerInvariant() == query))
                    {
                        dgvWeatherCities.Rows.Add(titleCase, 20, "Güneşli", false);
                    }
                }
            };
            Button btnWDel = new Button { Text = "SEÇİLENİ SİL", Dock = DockStyle.Left, Width = 110, FlatStyle = FlatStyle.Flat, BackColor = Color.DarkRed, ForeColor = Color.White };
            btnWDel.Click += (s, ev) => {
                if (dgvWeatherCities.SelectedRows.Count > 0)
                {
                    dgvWeatherCities.Rows.RemoveAt(dgvWeatherCities.SelectedRows[0].Index);
                }
            };
            Button btnWDefault = new Button { Text = "VARSAYILAN SIFIRLA", Dock = DockStyle.Right, Width = 140, FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(60, 60, 60), ForeColor = Color.White };
            btnWDefault.Click += (s, ev) => {
                dgvWeatherCities.Rows.Clear();
                var d = new AppConfig().WeatherCities ?? new AppConfig().WeatherCities;
                foreach (var city in d)
                {
                    dgvWeatherCities.Rows.Add(city.Name, city.Temperature, city.Condition, city.IsLocal);
                }
            };
            pnlListCmds.Controls.AddRange(new Control[] { btnWAdd, btnWDel, btnWDefault });
            grpWeatherCities.Controls.AddRange(new Control[] { dgvWeatherCities, pnlListCmds });
            // Kullanıcı talebi üzerine ayarlardaki şehir listesi arayüzden kaldırıldı (arka planda otomatik gösterim sağlandığı için)
            // flowWeather.Controls.Add(grpWeatherCities);

            tabWeather.Controls.Add(flowWeather);

            tabs.TabPages.AddRange(new TabPage[] { tabOutput, tabVideo, tabRtmpIn, tabRtuk, tabAi, tabSystem, tabWeather });
            
            Button btnSave = new Button { Text = "AYARLARI KAYDET", Dock = DockStyle.Bottom, Height = 50, FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(0, 120, 215), Font = new Font("Segoe UI", 10, FontStyle.Bold) };
            btnSave.Click += (s, e) => {
                _config.OutputResolution = cmbRes.SelectedItem?.ToString() ?? "1920x1080";
                _config.NdiEnabled = chkNdi.Checked;
                _config.NdiName = txtNdiName.Text;
                if (int.TryParse(txtNdiAudioDelay.Text, out int delay))
                {
                    _config.NdiAudioDelayMs = delay;
                }
                _config.SdiEnabled = chkSdi.Checked;
                _config.SdiCard = cmbSdiCard.SelectedItem?.ToString() ?? "";
                _config.RtmpEnabled = chkRtmp.Checked;
                _config.RtmpUrl = txtRtmpUrl.Text;
                _config.RtmpKey = txtRtmpKey.Text;
                _config.SrtEnabled = chkSrt.Checked;
                _config.SrtUrl = txtSrtUrl.Text;
                _config.UdpEnabled = chkUdp.Checked;
                _config.UdpUrl = txtUdpUrl.Text;
                _config.HlsEnabled = chkHls.Checked;
                _config.HlsPath = txtHlsPath.Text;
                _config.EpgEnabled = chkEpg.Checked;
                _config.EpgPath = txtEpgPath.Text;
                


                // RTMP Girişlerini Kaydet
                for (int i = 0; i < 5; i++)
                {
                    var ctrl = rtmpControls[i];
                    _config.RtmpInputs[i].Enabled = ctrl.en.Checked;
                    _config.RtmpInputs[i].Name = ctrl.name.Text;
                    _config.RtmpInputs[i].Port = int.TryParse(ctrl.port.Text, out int p) ? p : 1935 + i;
                    _config.RtmpInputs[i].StreamKey = ctrl.key.Text;
                    _config.RtmpInputs[i].RecordPath = ctrl.path.Text;
                }

                // RTÜK & Logo
                _config.LogoPath = txtLogo.Text;
                _config.AdLogoPath = txtAdLogo.Text;
                _config.PsaLogoPath = txtPsaLogo.Text;
                _config.LiveLogoPath = txtLiveLogo.Text;
                _config.PsaMode = (PsaLogoMode)cmbPsaMode.SelectedIndex;
                _config.RtukAdLimitMinutes = int.TryParse(txtAdLimit.Text, out int limit) ? limit : 12;
                _config.AzSonraEnabled = chkAzSonra.Checked;
                _config.AzSonraCategories = clbAzSonra.CheckedItems.Cast<string>().ToList();

                // AI
                _config.AiEnabled = chkAi.Checked;
                _config.DaypartMorningGenres = txtMorning.Text;
                _config.DaypartAfternoonGenres = txtAfternoon.Text;
                _config.DaypartPrimeGenres = txtPrime.Text;
                _config.DaypartNightGenres = txtNight.Text;

                // Hava Durumu
                if (chkWeatherEnabled != null) _config.WeatherEnabled = chkWeatherEnabled.Checked;
                if (chkWeatherLocalOnly != null) _config.WeatherLocalOnly = chkWeatherLocalOnly.Checked;
                if (numWeatherRotationSpeed != null) _config.WeatherRotationSpeedSeconds = (int)numWeatherRotationSpeed.Value;
                if (txtWeatherMapPath != null) _config.WeatherMapPath = txtWeatherMapPath.Text;
                if (chkWeatherMapGuide != null) _config.ShowWeatherMapGuide = chkWeatherMapGuide.Checked;

                if (cmbWeatherMode != null)
                {
                    if (cmbWeatherMode.SelectedIndex == 0) _config.WeatherMode = "Turkey";
                    else if (cmbWeatherMode.SelectedIndex == 1) _config.WeatherMode = "Regional";
                    else if (cmbWeatherMode.SelectedIndex == 2) _config.WeatherMode = "Province";
                    else if (cmbWeatherMode.SelectedIndex == 3) _config.WeatherMode = "District";
                }
                if (cmbWeatherSelectedProvince != null && cmbWeatherSelectedProvince.SelectedItem != null)
                {
                    _config.WeatherSelectedProvince = cmbWeatherSelectedProvince.SelectedItem.ToString() ?? "";
                }
                if (txtWeatherSelectedDistrict != null)
                {
                    _config.WeatherSelectedDistrict = txtWeatherSelectedDistrict.Text;
                }
                if (chkWeatherDetailsEnabled != null)
                {
                    _config.WeatherDetailsEnabled = chkWeatherDetailsEnabled.Checked;
                }
                if (chkWeatherForecast3DayEnabled != null)
                {
                    _config.WeatherForecast3DayEnabled = chkWeatherForecast3DayEnabled.Checked;
                }
                if (chkDownloadCityPhotos != null)
                {
                    _config.DownloadCityPhotos = chkDownloadCityPhotos.Checked;
                }
                
                if (dgvWeatherCities != null)
                {
                    var list = new List<WeatherCityInfo>();
                    foreach (DataGridViewRow row in dgvWeatherCities.Rows)
                    {
                        if (row.IsNewRow) continue;
                        string name = row.Cells["cityName"].Value?.ToString() ?? "";
                        if (string.IsNullOrEmpty(name)) continue;

                        int temp = 20;
                        int.TryParse(row.Cells["cityTemp"].Value?.ToString(), out temp);

                        string cond = row.Cells["cityCond"].Value?.ToString() ?? "Güneşli";
                        bool isLocal = false;
                        if (row.Cells["cityIsLocal"].Value is bool b) isLocal = b;
                        else if (row.Cells["cityIsLocal"].Value?.ToString() == "True") isLocal = true;

                        list.Add(new WeatherCityInfo { Name = name, Temperature = temp, Condition = cond, IsLocal = isLocal });
                    }
                    _config.WeatherCities = list;
                }

                // Sistem
                _config.NotificationCategories = clbNotify.CheckedItems.Cast<string>().ToList();
                _config.FfmpegPath = txtFfmpeg.Text;
                _config.PrefetchEnabled = chkPrefetch.Checked;
                
                this.DialogResult = DialogResult.OK;
            };

            this.Controls.Add(tabs);
            this.Controls.Add(btnSave);
        }

        private void AddLabel(FlowLayoutPanel pnl, string text, Color color)
        {
            Label lbl = new Label { Text = text, Width = 580, Height = 25, ForeColor = color, Font = new Font("Segoe UI", 9, FontStyle.Italic), Margin = new Padding(10, 2, 0, 8) };
            pnl.Controls.Add(lbl);
        }

        private void AddGroupTitle(FlowLayoutPanel pnl, string title)
        {
            Label lbl = new Label { Text = title, Width = 580, Height = 30, Font = new Font("Segoe UI", 10, FontStyle.Bold), ForeColor = Color.Yellow, TextAlign = ContentAlignment.BottomLeft, Margin = new Padding(0, 15, 0, 5) };
            pnl.Controls.Add(lbl);
        }

        private CheckBox AddCheckBox(FlowLayoutPanel pnl, string text, bool isChecked)
        {
            CheckBox chk = new CheckBox { Text = text, Checked = isChecked, Width = 580, ForeColor = Color.White, Margin = new Padding(10, 5, 0, 5) };
            pnl.Controls.Add(chk);
            return chk;
        }

        private TextBox AddTextBox(FlowLayoutPanel pnl, string label, string text)
        {
            Panel row = new Panel { Width = 580, Height = 30, Margin = new Padding(10, 2, 0, 2) };
            Label lbl = new Label { Text = label, Width = 150, Location = new Point(0, 5), ForeColor = Color.White };
            TextBox txt = new TextBox { Text = text, Width = 380, Location = new Point(160, 2), BackColor = Color.FromArgb(50, 50, 50), ForeColor = Color.White, BorderStyle = BorderStyle.FixedSingle };
            row.Controls.AddRange(new Control[] { lbl, txt });
            pnl.Controls.Add(row);
            return txt;
        }

        private ComboBox AddComboBox(FlowLayoutPanel pnl, string label, string[] items, string selected)
        {
            Panel row = new Panel { Width = 580, Height = 30, Margin = new Padding(10, 2, 0, 2) };
            Label lbl = new Label { Text = label, Width = 150, Location = new Point(0, 5), ForeColor = Color.White };
            ComboBox cmb = new ComboBox { Width = 380, Location = new Point(160, 2), BackColor = Color.FromArgb(50, 50, 50), ForeColor = Color.White, FlatStyle = FlatStyle.Flat };
            cmb.Items.AddRange(items);
            cmb.SelectedItem = selected;
            row.Controls.AddRange(new Control[] { lbl, cmb });
            pnl.Controls.Add(row);
            return cmb;
        }

        private TextBox AddPathBox(FlowLayoutPanel pnl, string label, string text)
        {
            Panel row = new Panel { Width = 580, Height = 30, Margin = new Padding(10, 2, 0, 2) };
            Label lbl = new Label { Text = label, Width = 150, Location = new Point(0, 5), ForeColor = Color.White };
            TextBox txt = new TextBox { Text = text, Width = 300, Location = new Point(160, 2), BackColor = Color.FromArgb(50, 50, 50), ForeColor = Color.White, BorderStyle = BorderStyle.FixedSingle };
            Button btn = new Button { Text = "Göz At", Width = 70, Height = 26, Location = new Point(470, 0), FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(70, 70, 70), ForeColor = Color.White };
            
            btn.Click += (s, e) => {
                using (FolderBrowserDialog fbd = new FolderBrowserDialog()) {
                    if (fbd.ShowDialog() == DialogResult.OK) txt.Text = fbd.SelectedPath;
                }
            };

            row.Controls.AddRange(new Control[] { lbl, txt, btn });
            pnl.Controls.Add(row);
            return txt;
        }

        private TextBox AddFileBox(FlowLayoutPanel pnl, string label, string text, LogoSettings settings)
        {
            Panel row = new Panel { Width = 580, Height = 30, Margin = new Padding(10, 2, 0, 2) };
            Label lbl = new Label { Text = label, Width = 120, Location = new Point(0, 5), ForeColor = Color.White };
            TextBox txt = new TextBox { Text = text, Width = 280, Location = new Point(130, 2), BackColor = Color.FromArgb(50, 50, 50), ForeColor = Color.White, BorderStyle = BorderStyle.FixedSingle };
            Button btn = new Button { Text = "Seç", Width = 45, Height = 26, Location = new Point(420, 0), FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(70, 70, 70), ForeColor = Color.White };
            Button btnEdit = new Button { Text = "Düzenle", Width = 70, Height = 26, Location = new Point(470, 0), FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(0, 80, 150), ForeColor = Color.White };
            
            btn.Click += (s, e) => {
                using (OpenFileDialog ofd = new OpenFileDialog { Filter = "Medya Dosyaları|*.png;*.jpg;*.jpeg;*.bmp;*.gif;*.mp4;*.mkv;*.mov;*.avi;*.wmv;*.webm" }) {
                    if (ofd.ShowDialog() == DialogResult.OK) txt.Text = ofd.FileName;
                }
            };

            btnEdit.Click += (s, e) => {
                if (string.IsNullOrEmpty(txt.Text)) { MessageBox.Show("Önce bir dosya seçmelisiniz."); return; }
                using (var editor = new LogoEditorForm(settings, txt.Text, _config.FfmpegPath)) {
                    editor.ShowDialog();
                }
            };

            row.Controls.AddRange(new Control[] { lbl, txt, btn, btnEdit });
            pnl.Controls.Add(row);
            return txt;
        }

        private CheckedListBox AddCheckedListBox(FlowLayoutPanel pnl, string[] items, List<string> selectedItems)
        {
            CheckedListBox clb = new CheckedListBox { 
                Width = 580, Height = 100, 
                BackColor = Color.FromArgb(45, 45, 45), 
                ForeColor = Color.White, 
                BorderStyle = BorderStyle.FixedSingle,
                CheckOnClick = true,
                Margin = new Padding(10, 5, 0, 5)
            };
            clb.Items.AddRange(items);
            for (int i = 0; i < clb.Items.Count; i++)
            {
                var item = clb.Items[i]?.ToString();
                if (item != null && selectedItems.Contains(item))
                    clb.SetItemChecked(i, true);
            }
            pnl.Controls.Add(clb);
            return clb;
        }

        private void DetectIPs()
        {
            try {
                // Yerel IP
                var host = Dns.GetHostEntry(Dns.GetHostName());
                _localIp = host.AddressList.FirstOrDefault(ip => ip.AddressFamily == AddressFamily.InterNetwork)?.ToString() ?? "127.0.0.1";

                // Dış IP (Async call in sync constructor - simple approach)
                Task.Run(async () => {
                    try {
                        using (var client = new HttpClient()) {
                            _publicIp = await client.GetStringAsync("https://api.ipify.org");
                            if (lblIps != null && !lblIps.IsDisposed)
                            {
                                lblIps.Invoke(new Action(() => {
                                    lblIps.Text = $"Yerel IP: {_localIp}\nDış IP: {_publicIp}";
                                }));
                            }
                        }
                    } catch { _publicIp = "Tespit edilemedi"; }
                });
            } catch { _localIp = "127.0.0.1"; }
        }

        private TextBox AddEpgFileBox(FlowLayoutPanel pnl, string label, string text)
        {
            Panel row = new Panel { Width = 580, Height = 30, Margin = new Padding(10, 2, 0, 2) };
            Label lbl = new Label { Text = label, Width = 150, Location = new Point(0, 5), ForeColor = Color.White };
            TextBox txt = new TextBox { Text = text, Width = 300, Location = new Point(160, 2), BackColor = Color.FromArgb(50, 50, 50), ForeColor = Color.White, BorderStyle = BorderStyle.FixedSingle };
            Button btn = new Button { Text = "Göz At", Width = 70, Height = 26, Location = new Point(470, 0), FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(70, 70, 70), ForeColor = Color.White };
            
            btn.Click += (s, e) => {
                using (SaveFileDialog sfd = new SaveFileDialog { Filter = "XML Dosyası (*.xml)|*.xml", Title = "EPG XML Kayıt Dosyası Seç" }) {
                    if (sfd.ShowDialog() == DialogResult.OK) txt.Text = sfd.FileName;
                }
            };

            row.Controls.AddRange(new Control[] { lbl, txt, btn });
            pnl.Controls.Add(row);
            return txt;
        }

        private void AddStreamingGuidePanel(FlowLayoutPanel pnl)
        {
            GroupBox grpGuide = new GroupBox { 
                Text = "YAYIN BAĞLANTI REHBERİ & KULLANIM KILAVUZU", 
                Width = 580, 
                Height = 180, 
                ForeColor = Color.Orange, 
                Font = new Font("Segoe UI", 9, FontStyle.Bold),
                Margin = new Padding(10, 15, 0, 10)
            };

            FlowLayoutPanel flowGuide = new FlowLayoutPanel { 
                Dock = DockStyle.Fill, 
                FlowDirection = FlowDirection.TopDown, 
                WrapContents = false, 
                Padding = new Padding(10) 
            };

            Label lblUrls = new Label { 
                Text = "Aktif Yayın Adresleri:\n" +
                       $"• NDI Çıkış Adresi: ndi://{_localIp}/{(_config.NdiEnabled ? _config.NdiName : "[Devre Dışı]")}\n" +
                       $"• RTMP Adresi: {(_config.RtmpEnabled ? _config.RtmpUrl + "/" + _config.RtmpKey : "[Devre Dışı]")}\n" +
                       $"• SRT Çıkış Adresi: {(_config.SrtEnabled ? _config.SrtUrl : "[Devre Dışı]")}\n" +
                       $"• UDP Çıkış Adresi: {(_config.UdpEnabled ? _config.UdpUrl : "[Devre Dışı]")}",
                Width = 550, 
                Height = 85, 
                ForeColor = Color.LightSkyBlue, 
                Font = new Font("Consolas", 8.5f, FontStyle.Bold) 
            };
            flowGuide.Controls.Add(lblUrls);

            FlowLayoutPanel flowBtns = new FlowLayoutPanel { 
                Width = 550, 
                Height = 40, 
                FlowDirection = FlowDirection.LeftToRight 
            };

            Button btnNdiGuide = new Button { Text = "NDI Kılavuzu", Width = 110, Height = 28, FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(45, 45, 45), ForeColor = Color.White, Font = new Font("Segoe UI", 8f, FontStyle.Bold) };
            btnNdiGuide.Click += (s, e) => ShowGuide("NDI", "NDI BAĞLANTI REHBERİ\n\n" +
                "1. OBS Studio:\n" +
                "   - OBS için 'obs-ndi' eklentisinin kurulu olduğundan emin olun.\n" +
                "   - Kaynaklar kısmından Ekle (+) -> NDI Source adımlarını takip edin.\n" +
                "   - Source Name kısmından '" + _config.NdiName + "' seçeneğini seçin.\n\n" +
                "2. vMix:\n" +
                "   - Sol alttan 'Add Input' butonuna tıklayın.\n" +
                "   - 'NDI / Desktop Capture' sekmesini seçin.\n" +
                "   - Gelen listeden '" + _config.NdiName + "' yayınını seçip onaylayın.\n\n" +
                "3. VLC Media Player:\n" +
                "   - NDI Plugin kurulu ise, Araçlar -> Hizmet Keşfi altından NDI'yi seçerek yayını izleyebilirsiniz.");

            Button btnRtmpGuide = new Button { Text = "RTMP Kılavuzu", Width = 110, Height = 28, FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(45, 45, 45), ForeColor = Color.White, Font = new Font("Segoe UI", 8f, FontStyle.Bold) };
            btnRtmpGuide.Click += (s, e) => ShowGuide("RTMP", "RTMP BAĞLANTI REHBERİ\n\n" +
                "1. Yayını Harici Platforma Göndermek (OBS/vMix -> Playout RTMP Alıcı):\n" +
                "   - Playout'un RTMP ALICI sekmesinde etkinleştirdiğiniz port (Örn: 1935) ve stream key'i kullanın.\n" +
                "   - Harici encoder adresine 'rtmp://" + _localIp + ":[Port]/live' ve yayın anahtarına 'stream_key' yazarak yayını Playout'a basabilirsiniz.\n\n" +
                "2. Playout RTMP Çıkışını İzlemek (Playout -> YouTube/Facebook/Nginx):\n" +
                "   - Ayarlar -> ÇIKIŞ sekmesindeki RTMP Adresi ve RTMP Şifresini doldurup 'RTMP Etkinleştir' kutusunu işaretleyin.");

            Button btnSrtGuide = new Button { Text = "SRT Kılavuzu", Width = 110, Height = 28, FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(45, 45, 45), ForeColor = Color.White, Font = new Font("Segoe UI", 8f, FontStyle.Bold) };
            btnSrtGuide.Click += (s, e) => ShowGuide("SRT", "SRT (Secure Reliable Transport) REHBERİ\n\n" +
                "SRT, düşük gecikmeli broadcast standardıdır.\n\n" +
                "1. vMix / OBS Giriş Olarak Eklemek:\n" +
                "   - vMix'te 'Add Input' -> 'Stream / SRT' adımlarını izleyin.\n" +
                "   - SRT Caller modunu seçip adres kısmına '" + _config.SrtUrl + "' yazın.\n\n" +
                "2. Donanımsal Dekoderler:\n" +
                "   - SRT Decoder cihazınıza Playout SRT adresini girerek yayını SDI/HDMI çıkışına dönüştürebilirsiniz.");

            Button btnUdpGuide = new Button { Text = "UDP Kılavuzu", Width = 110, Height = 28, FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(45, 45, 45), ForeColor = Color.White, Font = new Font("Segoe UI", 8f, FontStyle.Bold) };
            btnUdpGuide.Click += (s, e) => ShowGuide("UDP", "UDP MULTICAST / UNICAST REHBERİ\n\n" +
                "UDP protokolü, yerel ağ içi hızlı aktarımlar için idealdir.\n\n" +
                "1. VLC Media Player ile İzleme:\n" +
                "   - VLC'de Medya -> Ağ Akışı Aç (Ctrl+N) seçin.\n" +
                "   - Adres kısmına '" + _config.UdpUrl + "' yazarak Oynat deyin.\n\n" +
                "2. IPTV / Otomasyon Entegrasyonu:\n" +
                "   - UDP stream adresi IPTV headend veya diğer plautot'lar tarafından doğrudan ham video akışı olarak çözülebilir.");

            flowBtns.Controls.AddRange(new Control[] { btnNdiGuide, btnRtmpGuide, btnSrtGuide, btnUdpGuide });
            flowGuide.Controls.Add(flowBtns);

            grpGuide.Controls.Add(flowGuide);
            pnl.Controls.Add(grpGuide);
        }

        private void ShowGuide(string title, string content)
        {
            MessageBox.Show(content, $"{title} Yayın Kurulum Kılavuzu", MessageBoxButtons.OK, MessageBoxIcon.Information);
        }
    }

    public static class InputBox
    {
        public static string ShowDialog(string text, string caption, string defaultValue = "")
        {
            Form prompt = new Form()
            {
                Width = 500,
                Height = 220,
                FormBorderStyle = FormBorderStyle.FixedDialog,
                Text = caption,
                StartPosition = FormStartPosition.CenterParent,
                BackColor = Color.FromArgb(30, 30, 30),
                ForeColor = Color.White,
                MaximizeBox = false,
                MinimizeBox = false
            };
            Label textLabel = new Label() { Left = 20, Top = 15, Text = text, Width = 460, Height = 55, ForeColor = Color.Yellow, Font = new Font("Segoe UI", 9, FontStyle.Bold) };
            TextBox textBox = new TextBox() { Left = 20, Top = 75, Width = 440, BackColor = Color.FromArgb(50, 50, 50), ForeColor = Color.White, Font = new Font("Segoe UI", 10), Text = defaultValue };
            Button confirmation = new Button() { Text = "EKLE", Left = 260, Width = 95, Top = 125, Height = 35, DialogResult = DialogResult.OK, FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(0, 120, 215), ForeColor = Color.White };
            Button cancel = new Button() { Text = "İPTAL", Left = 365, Width = 95, Top = 125, Height = 35, DialogResult = DialogResult.Cancel, FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(60, 60, 60), ForeColor = Color.White };
            
            confirmation.Click += (sender, e) => { prompt.Close(); };
            cancel.Click += (sender, e) => { prompt.Close(); };
            
            prompt.Controls.Add(textBox);
            prompt.Controls.Add(confirmation);
            prompt.Controls.Add(cancel);
            prompt.Controls.Add(textLabel);
            prompt.AcceptButton = confirmation;
            prompt.CancelButton = cancel;

            return prompt.ShowDialog() == DialogResult.OK ? textBox.Text : "";
        }
    }
}
