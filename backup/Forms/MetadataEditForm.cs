using System;
using System.Drawing;
using System.Windows.Forms;
using System.IO;
using System.Collections.Generic;
using System.Linq;
using System.Text.Json;
using System.Net.Http;
using System.Text;
using System.Threading.Tasks;
using BioPlayout.Models;
using LibVLCSharp.Shared;
using LibVLCSharp.WinForms;

namespace BioPlayout.Forms
{
    public class MetadataEditForm : Form
    {
        private PlaylistItem _item;
        private string _oldTitle, _oldTags, _oldCat;
        private string _mediaPath;
        private TextBox txtTitle, txtYear, txtDirector, txtActors, txtPoster, txtDesc, txtDuration;
        private RichTextBox txtTags;
        private ComboBox cmbCat, cmbRtukRating;
        private CheckBox chkFixed, chkContinuous, chkLogo, chkSub, chkRtukViolence, chkRtukSexuality, chkRtukNegative;
        private DateTimePicker dtpStart;
        private CheckedListBox clbDays;
        
        private LibVLC? _libVLC;
        private MediaPlayer? _mediaPlayer;
        private VideoView? _videoView;

        public MetadataEditForm(PlaylistItem item, string[] categories, string mediaPath)
        {
            _item = item;
            _mediaPath = mediaPath;
            _oldTitle = item.Title;
            _oldTags = item.Tags;
            _oldCat = item.Category;

            this.Text = "GELİŞMİŞ METADATA EDİTÖRÜ";
            this.Size = new Size(950, 850); // Genişletildi (Önizleme ve RTÜK için)
            this.BackColor = Color.FromArgb(25, 25, 25);
            this.ForeColor = Color.White;
            this.FormBorderStyle = FormBorderStyle.FixedDialog;
            this.StartPosition = FormStartPosition.CenterParent;

            Panel pnlLeft = new Panel { Dock = DockStyle.Left, Width = 450, Padding = new Padding(10) };
            this.Controls.Add(pnlLeft);

            int y = 20;
            AddLabel(pnlLeft, "Başlık:", y);
            txtTitle = AddTextBox(pnlLeft, _item.Title, y); y += 40;

            AddLabel(pnlLeft, "Kategori:", y);
            cmbCat = new ComboBox { Location = new Point(150, y - 3), Width = 280, DropDownStyle = ComboBoxStyle.DropDownList, BackColor = Color.FromArgb(50, 50, 50), ForeColor = Color.White, FlatStyle = FlatStyle.Flat };
            cmbCat.Items.AddRange(categories);
            cmbCat.SelectedItem = _item.Category;
            pnlLeft.Controls.Add(cmbCat); y += 40;

            chkLogo = new CheckBox { Text = "Logo Var", Location = new Point(150, y), Checked = _item.HasLogo, AutoSize = true, ForeColor = Color.White };
            chkSub = new CheckBox { Text = "Film İsmi Göster (RTÜK)", Location = new Point(250, y), Checked = _item.HasSubtitles, AutoSize = true, ForeColor = Color.White };
            pnlLeft.Controls.AddRange(new Control[] { chkLogo, chkSub }); y += 40;

            AddLabel(pnlLeft, "Yapım Yılı:", y);
            txtYear = AddTextBox(pnlLeft, _item.Year, y); y += 40;

            AddLabel(pnlLeft, "Yönetmen:", y);
            txtDirector = AddTextBox(pnlLeft, _item.Director, y); y += 40;

            AddLabel(pnlLeft, "Oyuncular:", y);
            txtActors = AddTextBox(pnlLeft, _item.Actors, y); y += 40;

            AddLabel(pnlLeft, "Afiş URL:", y);
            txtPoster = AddTextBox(pnlLeft, _item.PosterUrl, y); y += 40;

            AddLabel(pnlLeft, "Açıklama:", y);
            txtDesc = new TextBox { Text = _item.Description, Location = new Point(150, y - 3), Width = 280, Height = 60, Multiline = true, BackColor = Color.FromArgb(50, 50, 50), ForeColor = Color.White };
            pnlLeft.Controls.Add(txtDesc); y += 70;

            AddLabel(pnlLeft, "Etiketler:", y);
            txtTags = new RichTextBox { Text = _item.Tags, Location = new Point(150, y - 3), Width = 280, Height = 80, BackColor = Color.FromArgb(50, 50, 50), ForeColor = Color.White };
            pnlLeft.Controls.Add(txtTags); y += 100;

            // RTÜK AKILLI İŞARETLER
            GroupBox grpRtuk = new GroupBox { Text = "RTÜK AKILLI İŞARETLER", Location = new Point(20, y), Width = 410, Height = 130, ForeColor = Color.Yellow, Font = new Font("Segoe UI", 9, FontStyle.Bold) };
            
            Label lblRating = new Label { Text = "Sınıflandırma:", Location = new Point(15, 30), AutoSize = true, ForeColor = Color.White, Font = new Font("Segoe UI", 8) };
            cmbRtukRating = new ComboBox { Location = new Point(130, 27), Width = 260, DropDownStyle = ComboBoxStyle.DropDownList, BackColor = Color.FromArgb(50, 50, 50), ForeColor = Color.White, FlatStyle = FlatStyle.Flat };
            cmbRtukRating.Items.AddRange(new string[] { "Genel İzleyici", "7+", "13+", "18+" });
            cmbRtukRating.SelectedItem = string.IsNullOrEmpty(_item.RtukRating) ? "Genel İzleyici" : (_item.RtukRating == "Genel" ? "Genel İzleyici" : _item.RtukRating);
            
            chkRtukViolence = new CheckBox { Text = "Şiddet/Korku", Location = new Point(15, 75), Checked = _item.RtukViolence, AutoSize = true, ForeColor = Color.White, Font = new Font("Segoe UI", 8) };
            chkRtukSexuality = new CheckBox { Text = "Cinsellik", Location = new Point(140, 75), Checked = _item.RtukSexuality, AutoSize = true, ForeColor = Color.White, Font = new Font("Segoe UI", 8) };
            chkRtukNegative = new CheckBox { Text = "Olumsuz Örnek", Location = new Point(245, 75), Checked = _item.RtukNegative, AutoSize = true, ForeColor = Color.White, Font = new Font("Segoe UI", 8) };
            
            grpRtuk.Controls.AddRange(new Control[] { lblRating, cmbRtukRating, chkRtukViolence, chkRtukSexuality, chkRtukNegative });
            pnlLeft.Controls.Add(grpRtuk); y += 140;

            Panel pnlRight = new Panel { Dock = DockStyle.Fill, Padding = new Padding(10) };
            this.Controls.Add(pnlRight);

            InitializePreview(pnlRight);

            y = 320; // Önizleme altında başlasın
            GroupBox grpPlan = new GroupBox { Text = "PLANLAMA & TEKRAR", Location = new Point(10, y), Width = 410, Height = 250, ForeColor = Color.Yellow };
            chkFixed = new CheckBox { Text = "Sabit Başlangıç Saati:", Location = new Point(20, 30), AutoSize = true, Checked = _item.ScheduledTime.HasValue, ForeColor = Color.White };
            dtpStart = new DateTimePicker { Format = DateTimePickerFormat.Time, ShowUpDown = true, Location = new Point(200, 27), Width = 100, Enabled = _item.ScheduledTime.HasValue, Value = _item.ScheduledTime ?? DateTime.Now, BackColor = Color.FromArgb(50, 50, 50), CalendarForeColor = Color.White };
            chkFixed.CheckedChanged += (s, e) => dtpStart.Enabled = chkFixed.Checked;

            Label lblDays = new Label { Text = "Tekrar Günleri:", Location = new Point(20, 70), AutoSize = true, ForeColor = Color.White };
            clbDays = new CheckedListBox { Location = new Point(150, 70), Width = 240, Height = 100, BackColor = Color.FromArgb(40, 40, 40), ForeColor = Color.White, BorderStyle = BorderStyle.None };
            string[] days = { "Pazartesi", "Salı", "Çarşamba", "Perşembe", "Cuma", "Cumartesi", "Pazar" };
            clbDays.Items.AddRange(days);
            
            if (!string.IsNullOrEmpty(_item.RecurringDays)) {
                var selected = _item.RecurringDays.Split(',');
                foreach (var s in selected) {
                    if (int.TryParse(s, out int dIdx) && dIdx >= 0 && dIdx < 7) clbDays.SetItemChecked(dIdx, true);
                }
            }

            double defaultMins = _item.ExpectedDuration?.TotalMinutes ?? 0;
            int recommendedSeconds = 72; // default fallback (12 * 6)
            if (_item.Category == "HAVA DURUMU")
            {
                try
                {
                    string configPath = Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "config.json");
                    if (File.Exists(configPath))
                    {
                        string json = File.ReadAllText(configPath);
                        using (JsonDocument doc = JsonDocument.Parse(json))
                        {
                            var root = doc.RootElement;
                            int rotationSec = 6;
                            if (root.TryGetProperty("WeatherRotationSpeedSeconds", out var rotProp))
                            {
                                rotationSec = rotProp.GetInt32();
                            }
                            int cityCount = 12;
                            if (root.TryGetProperty("WeatherCities", out var citiesProp) && citiesProp.ValueKind == JsonValueKind.Array)
                            {
                                cityCount = citiesProp.GetArrayLength();
                            }
                            recommendedSeconds = cityCount * rotationSec;
                        }
                    }
                }
                catch { }
                if (defaultMins <= 0)
                {
                    defaultMins = recommendedSeconds / 60.0;
                }
            }

            Label lblDur = new Label { Text = "Beklenen Süre (Dakika):", Location = new Point(20, 180), AutoSize = true, ForeColor = Color.White };
            txtDuration = new TextBox { Text = defaultMins > 0 ? defaultMins.ToString("F2") : "0", Location = new Point(220, 177), Width = 100, BackColor = Color.FromArgb(50, 50, 50), ForeColor = Color.White };
            
            chkContinuous = new CheckBox { Text = "Süresiz Yayın (Sinyal Kesilene Kadar)", Location = new Point(20, 215), AutoSize = true, Checked = _item.IsContinuous, ForeColor = Color.White };
            
            grpPlan.Controls.AddRange(new Control[] { chkFixed, dtpStart, lblDays, clbDays, lblDur, txtDuration, chkContinuous });

            if (_item.Category == "HAVA DURUMU")
            {
                Label lblWeatherHint = new Label
                {
                    Text = $"* Önerilen Hava Durumu Süresi: {recommendedSeconds / 60} dk {recommendedSeconds % 60} sn ({recommendedSeconds} sn)",
                    Location = new Point(20, 245),
                    Size = new Size(380, 20),
                    ForeColor = Color.LightGreen,
                    Font = new Font("Segoe UI", 8, FontStyle.Italic)
                };
                grpPlan.Height = 280;
                grpPlan.Controls.Add(lblWeatherHint);
            }

            pnlRight.Controls.Add(grpPlan); y += 260;

            Button btnUndo = new Button { Text = "DEĞİŞİKLİKLERİ GERİ AL", Location = new Point(10, 600), Width = 410, Height = 35, FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(60, 60, 60) };
            btnUndo.Click += (s, e) => RestoreOld();
            pnlRight.Controls.Add(btnUndo);

            Button btnSave = new Button { Text = "KAYDET VE DOSYAYI TAŞI", Dock = DockStyle.Bottom, Height = 60, FlatStyle = FlatStyle.Flat, BackColor = Color.DarkGreen, Font = new Font("Segoe UI", 12, FontStyle.Bold) };
            btnSave.Click += (s, e) => SaveAndMove();
            this.Controls.Add(btnSave);

            Button btnAiFill = new Button { Text = "AI İLE DOLDUR (GEMINI)", Location = new Point(10, 645), Width = 410, Height = 35, FlatStyle = FlatStyle.Flat, BackColor = Color.Purple, Font = new Font("Segoe UI", 9, FontStyle.Bold) };
            btnAiFill.Click += async (s, e) => await FillWithAi();
            pnlRight.Controls.Add(btnAiFill);
        }

        private async Task FillWithAi()
        {
            string apiKey = Environment.GetEnvironmentVariable("GEMINI_API_KEY") ?? "";
            if (File.Exists(".env.local")) {
                var lines = File.ReadAllLines(".env.local");
                foreach (var line in lines) {
                    if (line.StartsWith("GEMINI_API_KEY=")) {
                        apiKey = line.Replace("GEMINI_API_KEY=", "").Trim();
                        break;
                    }
                }
            }

            if (string.IsNullOrEmpty(apiKey)) {
                MessageBox.Show("AI için API anahtarı gerekli (.env.local dosyasına GEMINI_API_KEY ekleyin).");
                return;
            }

            try {
                string fileName = Path.GetFileNameWithoutExtension(_item.Path);
                string prompt = $"Aşağıdaki video dosyası adı için metadata bilgilerini tahmin et. " +
                                $"Sadece JSON formatında döndür. Alanlar: title, year, director, actors, description, tags (virgülle ayrılmış). " +
                                $"Dosya Adı: {fileName}";

                using (var client = new HttpClient()) {
                    var requestBody = new { contents = new[] { new { parts = new[] { new { text = prompt } } } } };
                    var content = new StringContent(JsonSerializer.Serialize(requestBody), Encoding.UTF8, "application/json");
                    var response = await client.PostAsync($"https://generativelanguage.googleapis.com/v1beta/models/gemini-1.5-flash:generateContent?key={apiKey}", content);
                    
                    if (response.IsSuccessStatusCode) {
                        var json = await response.Content.ReadAsStringAsync();
                        using (JsonDocument doc = JsonDocument.Parse(json)) {
                            var text = doc.RootElement.GetProperty("candidates")[0].GetProperty("content").GetProperty("parts")[0].GetProperty("text").GetString();
                            if (text != null) {
                                // JSON'u ayıkla (Markdown blokları varsa temizle)
                                string cleanJson = text;
                                if (text.Contains("```json")) {
                                    cleanJson = text.Split("```json")[1].Split("```")[0].Trim();
                                } else if (text.Contains("```")) {
                                    cleanJson = text.Split("```")[1].Split("```")[0].Trim();
                                }

                                var aiData = JsonSerializer.Deserialize<Dictionary<string, string>>(cleanJson);
                                if (aiData != null) {
                                    if (aiData.ContainsKey("title")) txtTitle.Text = aiData["title"];
                                    if (aiData.ContainsKey("year")) txtYear.Text = aiData["year"];
                                    if (aiData.ContainsKey("director")) txtDirector.Text = aiData["director"];
                                    if (aiData.ContainsKey("actors")) txtActors.Text = aiData["actors"];
                                    if (aiData.ContainsKey("description")) txtDesc.Text = aiData["description"];
                                    if (aiData.ContainsKey("tags")) txtTags.Text = aiData["tags"];
                                    MessageBox.Show("Metadata AI tarafından başarıyla dolduruldu.");
                                }
                            }
                        }
                    } else {
                        MessageBox.Show("AI Hatası: " + response.ReasonPhrase);
                    }
                }
            } catch (Exception ex) {
                MessageBox.Show("AI İşleme Hatası: " + ex.Message);
            }
        }

        private void InitializePreview(Control parent)
        {
            _libVLC = new LibVLC();
            _mediaPlayer = new MediaPlayer(_libVLC);
            _videoView = new VideoView { 
                Location = new Point(0, 0), 
                Size = new Size(410, 280), 
                BackColor = Color.Black,
                MediaPlayer = _mediaPlayer
            };
            parent.Controls.Add(_videoView);

            if (File.Exists(_item.Path))
            {
                _mediaPlayer.Media = new Media(_libVLC, new Uri(_item.Path));
                _mediaPlayer.Mute = true;
                _mediaPlayer.Play();
            }
        }

        protected override void OnFormClosing(FormClosingEventArgs e)
        {
            _mediaPlayer?.Stop();
            _mediaPlayer?.Dispose();
            _libVLC?.Dispose();
            base.OnFormClosing(e);
        }

        private void AddLabel(Control parent, string text, int y)
        {
            parent.Controls.Add(new Label { Text = text, Location = new Point(20, y), AutoSize = true, ForeColor = Color.White });
        }

        private TextBox AddTextBox(Control parent, string text, int y)
        {
            var tb = new TextBox { Text = text, Location = new Point(150, y - 3), Width = 280, BackColor = Color.FromArgb(50, 50, 50), ForeColor = Color.White };
            parent.Controls.Add(tb);
            return tb;
        }

        private void RestoreOld()
        {
            txtTitle.Text = _oldTitle;
            txtTags.Text = _oldTags;
            cmbCat.SelectedItem = _oldCat;
        }

        private void SaveAndMove()
        {
            string newCat = cmbCat.SelectedItem?.ToString() ?? "Genel";
            string oldPath = _item.Path;

            if (newCat != _oldCat && File.Exists(oldPath) && !oldPath.Contains("://")) {
                try {
                    string fileName = Path.GetFileName(oldPath);
                    string targetDir = Path.Combine(_mediaPath, newCat);
                    if (!Directory.Exists(targetDir)) Directory.CreateDirectory(targetDir);
                    
                    string newPath = Path.Combine(targetDir, fileName);
                    if (File.Exists(newPath)) {
                        newPath = Path.Combine(targetDir, Guid.NewGuid().ToString().Substring(0, 8) + "_" + fileName);
                    }

                    File.Move(oldPath, newPath);
                    _item.Path = newPath;
                } catch (Exception ex) {
                    MessageBox.Show("Dosya taşıma hatası: " + ex.Message);
                }
            }

            _item.Title = txtTitle.Text;
            _item.Category = newCat;
            _item.Tags = txtTags.Text;
            _item.Year = txtYear.Text;
            _item.Director = txtDirector.Text;
            _item.Actors = txtActors.Text;
            _item.PosterUrl = txtPoster.Text;
            _item.Description = txtDesc.Text;
            _item.HasLogo = chkLogo.Checked;
            _item.HasSubtitles = chkSub.Checked;

            // RTÜK Değerlerini Kaydet
            string ratingRaw = cmbRtukRating.SelectedItem?.ToString() ?? "Genel İzleyici";
            _item.RtukRating = ratingRaw == "Genel İzleyici" ? "Genel" : ratingRaw;
            _item.RtukViolence = chkRtukViolence.Checked;
            _item.RtukSexuality = chkRtukSexuality.Checked;
            _item.RtukNegative = chkRtukNegative.Checked;

            // Planlama Kaydet
            _item.ScheduledTime = chkFixed.Checked ? dtpStart.Value : (DateTime?)null;
            
            List<string> selectedDays = new List<string>();
            for (int i = 0; i < clbDays.Items.Count; i++) {
                if (clbDays.GetItemChecked(i)) selectedDays.Add(i.ToString());
            }
            _item.RecurringDays = string.Join(",", selectedDays);
            _item.IsRecurring = selectedDays.Count > 0;

            double dur = 0;
            if (double.TryParse(txtDuration.Text.Replace(',', '.'), System.Globalization.NumberStyles.Any, System.Globalization.CultureInfo.InvariantCulture, out dur) && dur > 0)
            {
                _item.ExpectedDuration = TimeSpan.FromMinutes(dur);
                _item.Duration = _item.ExpectedDuration.Value; // Playlist'te görünmesi için Duration'ı da güncelle
            }
            else
            {
                _item.ExpectedDuration = null;
            }
            _item.IsContinuous = chkContinuous.Checked;

            this.DialogResult = DialogResult.OK;
        }
    }
}
