using System;
using System.Drawing;
using System.Windows.Forms;
using System.IO;
using System.Linq;
using System.Threading.Tasks;
using System.Collections.Generic;
using BioPlayout.Models;
using BioPlayout.Services;

namespace BioPlayout.Forms
{
    public class RtukManagerForm : Form
    {
        private readonly MainForm _mainForm;
        private readonly DatabaseService _db;
        private readonly RtukSpotService _spotService;

        // UI Controls
        private TabControl _tabControl = null!;
        private TextBox _txtRtukUrl = null!;
        private Button _btnScrape = null!;
        private Label _lblStatus = null!;

        // Tab 1: Spotlar
        private DataGridView _dgvSpots = null!;
        private Button _btnDownloadSelected = null!;
        private Button _btnDownloadAll = null!;
        private Button _btnPlaySelected = null!;
        private Button _btnToggleActive = null!;

        // Tab 2: Kurallar
        private ListBox _lstRules = null!;
        private NumericUpDown _numMonthlyMin = null!;
        private MaskedTextBox _mtbPtStart = null!;
        private MaskedTextBox _mtbPtEnd = null!;
        private NumericUpDown _numPtMin = null!;
        private MaskedTextBox _mtbActiveStart = null!;
        private MaskedTextBox _mtbActiveEnd = null!;
        private Button _btnSaveRule = null!;

        // Tab 3: Uyum Raporu
        private ListView _lvwCompliance = null!;
        private Button _btnRefreshStats = null!;

        public RtukManagerForm(MainForm mainForm, DatabaseService db, RtukSpotService spotService)
        {
            _mainForm = mainForm;
            _db = db;
            _spotService = spotService;

            Text = "RTÜK Öncelikli Yayın ve Kamu Spotu Yönetim Paneli";
            Size = new Size(950, 650);
            BackColor = Color.FromArgb(25, 25, 25);
            ForeColor = Color.White;
            StartPosition = FormStartPosition.CenterParent;
            Font = new Font("Segoe UI", 9.5f);

            InitializeUI();
            LoadSpots();
            LoadRules();
            LoadComplianceStats();
        }

        private void InitializeUI()
        {
            // Top Control bar (Scraper)
            var pnlTop = new Panel { Dock = DockStyle.Top, Height = 80, BackColor = Color.FromArgb(35, 35, 35), Padding = new Padding(15) };
            
            var lblUrl = new Label { Text = "RTÜK Öncelikli Yayınlar Web Adresi:", Location = new Point(15, 15), AutoSize = true, Font = new Font("Segoe UI", 9.5f, FontStyle.Bold) };
            _txtRtukUrl = new TextBox { 
                Text = "https://www.rtuk.gov.tr/oncelikli-yayinlar/1687", 
                Location = new Point(15, 38), 
                Width = 500, 
                BackColor = Color.FromArgb(50, 50, 50), 
                ForeColor = Color.White, 
                BorderStyle = BorderStyle.FixedSingle 
            };
            
            _btnScrape = new Button { 
                Text = "SİTEYİ TARA VE LİSTEYİ GÜNCELLE", 
                Location = new Point(525, 35), 
                Width = 260, 
                Height = 28, 
                BackColor = Color.FromArgb(0, 122, 204), 
                ForeColor = Color.White, 
                FlatStyle = FlatStyle.Flat,
                Font = new Font("Segoe UI", 9f, FontStyle.Bold)
            };
            _btnScrape.FlatAppearance.BorderSize = 0;
            _btnScrape.Click += BtnScrape_Click;

            _lblStatus = new Label { 
                Text = "Hazır", 
                Location = new Point(15, 63), 
                AutoSize = true, 
                ForeColor = Color.DarkGray,
                Font = new Font("Segoe UI", 8.5f, FontStyle.Italic)
            };

            pnlTop.Controls.Add(lblUrl);
            pnlTop.Controls.Add(_txtRtukUrl);
            pnlTop.Controls.Add(_btnScrape);
            pnlTop.Controls.Add(_lblStatus);

            // Tab Control
            _tabControl = new TabControl { Dock = DockStyle.Fill, Padding = new Point(12, 5) };
            _tabControl.SelectedIndexChanged += (s, e) => {
                if (_tabControl.SelectedIndex == 0) LoadSpots();
                else if (_tabControl.SelectedIndex == 1) LoadRules();
                else if (_tabControl.SelectedIndex == 2) LoadComplianceStats();
            };

            // TAB 1: SPOT LİSTESİ
            var tabSpots = new TabPage("Kamu Spotu Arşivi") { BackColor = Color.FromArgb(25, 25, 25), Padding = new Padding(10) };
            SetupSpotsTab(tabSpots);

            // TAB 2: KANUN KURALLARI
            var tabRules = new TabPage("Mevzuat / Süre Kuralları") { BackColor = Color.FromArgb(25, 25, 25), Padding = new Padding(10) };
            SetupRulesTab(tabRules);

            // TAB 3: UYUM ANALİZİ
            var tabCompliance = new TabPage("Yasal Uyum & İstatistikler") { BackColor = Color.FromArgb(25, 25, 25), Padding = new Padding(10) };
            SetupComplianceTab(tabCompliance);

            _tabControl.TabPages.Add(tabSpots);
            _tabControl.TabPages.Add(tabRules);
            _tabControl.TabPages.Add(tabCompliance);

            Controls.Add(_tabControl);
            Controls.Add(pnlTop);
        }

        private void SetupSpotsTab(TabPage page)
        {
            var split = new SplitContainer { Dock = DockStyle.Fill, Orientation = Orientation.Horizontal, SplitterDistance = 420 };
            page.Controls.Add(split);

            // Grid
            _dgvSpots = new DataGridView { 
                Dock = DockStyle.Fill, 
                BackgroundColor = Color.FromArgb(30, 30, 30), 
                ForeColor = Color.White,
                GridColor = Color.FromArgb(50, 50, 50),
                BorderStyle = BorderStyle.None,
                SelectionMode = DataGridViewSelectionMode.FullRowSelect,
                MultiSelect = false,
                AllowUserToAddRows = false,
                AllowUserToDeleteRows = false,
                ReadOnly = true,
                RowHeadersVisible = false,
                AutoSizeColumnsMode = DataGridViewAutoSizeColumnsMode.Fill
            };
            
            _dgvSpots.ColumnHeadersDefaultCellStyle.BackColor = Color.FromArgb(45, 45, 45);
            _dgvSpots.ColumnHeadersDefaultCellStyle.ForeColor = Color.White;
            _dgvSpots.ColumnHeadersDefaultCellStyle.Font = new Font("Segoe UI", 9f, FontStyle.Bold);
            _dgvSpots.EnableHeadersVisualStyles = false;
            _dgvSpots.DefaultCellStyle.BackColor = Color.FromArgb(30, 30, 30);
            _dgvSpots.DefaultCellStyle.ForeColor = Color.White;
            _dgvSpots.DefaultCellStyle.SelectionBackColor = Color.FromArgb(0, 122, 204);
            _dgvSpots.DefaultCellStyle.SelectionForeColor = Color.White;

            _dgvSpots.Columns.Add("Id", "ID");
            _dgvSpots.Columns.Add("KanunNo", "Kanun No");
            _dgvSpots.Columns.Add("KurumAdi", "Kurum Adı");
            _dgvSpots.Columns.Add("KararTarihi", "Karar Tarihi");
            _dgvSpots.Columns.Add("Konu", "Spotun Konusu");
            _dgvSpots.Columns.Add("Status", "Dosya Durumu");
            _dgvSpots.Columns.Add("Active", "Aktif mi");

            _dgvSpots.Columns["Id"].Width = 40;
            _dgvSpots.Columns["KanunNo"].Width = 80;
            _dgvSpots.Columns["KurumAdi"].Width = 180;
            _dgvSpots.Columns["KararTarihi"].Width = 100;
            _dgvSpots.Columns["Status"].Width = 120;
            _dgvSpots.Columns["Active"].Width = 60;

            split.Panel1.Controls.Add(_dgvSpots);

            // Action Buttons panel
            var pnlActions = new FlowLayoutPanel { Dock = DockStyle.Fill, FlowDirection = FlowDirection.LeftToRight, Padding = new Padding(10) };
            
            _btnDownloadSelected = new Button { Text = "Seçilen Spotu İndir & Ayıkla", Width = 180, Height = 35, BackColor = Color.FromArgb(0, 150, 136), ForeColor = Color.White, FlatStyle = FlatStyle.Flat };
            _btnDownloadSelected.FlatAppearance.BorderSize = 0;
            _btnDownloadSelected.Click += BtnDownloadSelected_Click;

            _btnDownloadAll = new Button { Text = "Tüm Eksikleri İndir", Width = 160, Height = 35, BackColor = Color.FromArgb(63, 81, 181), ForeColor = Color.White, FlatStyle = FlatStyle.Flat };
            _btnDownloadAll.FlatAppearance.BorderSize = 0;
            _btnDownloadAll.Click += BtnDownloadAll_Click;

            _btnPlaySelected = new Button { Text = "Seçilen Spotu Şimdi Oynat (Pgm)", Width = 210, Height = 35, BackColor = Color.FromArgb(229, 57, 53), ForeColor = Color.White, FlatStyle = FlatStyle.Flat };
            _btnPlaySelected.FlatAppearance.BorderSize = 0;
            _btnPlaySelected.Click += BtnPlaySelected_Click;

            _btnToggleActive = new Button { Text = "Aktiflik Değiştir", Width = 130, Height = 35, BackColor = Color.FromArgb(120, 120, 120), ForeColor = Color.White, FlatStyle = FlatStyle.Flat };
            _btnToggleActive.FlatAppearance.BorderSize = 0;
            _btnToggleActive.Click += BtnToggleActive_Click;

            pnlActions.Controls.Add(_btnDownloadSelected);
            pnlActions.Controls.Add(_btnDownloadAll);
            pnlActions.Controls.Add(_btnPlaySelected);
            pnlActions.Controls.Add(_btnToggleActive);

            split.Panel2.Controls.Add(pnlActions);
        }

        private void SetupRulesTab(TabPage page)
        {
            var split = new SplitContainer { Dock = DockStyle.Fill, Orientation = Orientation.Horizontal, SplitterDistance = 150 };
            page.Controls.Add(split);

            // Left panel (list of laws/rules)
            _lstRules = new ListBox { 
                Dock = DockStyle.Fill, 
                BackColor = Color.FromArgb(30, 30, 30), 
                ForeColor = Color.White, 
                Font = new Font("Segoe UI", 11),
                BorderStyle = BorderStyle.FixedSingle
            };
            _lstRules.SelectedIndexChanged += LstRules_SelectedIndexChanged;
            split.Panel1.Controls.Add(_lstRules);

            // Editor controls inside Panel2
            var pnlEditor = new Panel { Dock = DockStyle.Fill, Padding = new Padding(15) };
            
            int y = 15;
            pnlEditor.Controls.Add(new Label { Text = "Aylık Minimum Zorunlu Süre (Dakika):", Location = new Point(20, y), AutoSize = true, Font = new Font("Segoe UI", 9.5f, FontStyle.Bold) });
            _numMonthlyMin = new NumericUpDown { Location = new Point(350, y), Width = 100, Minimum = 1, Maximum = 1000, Value = 90, BackColor = Color.FromArgb(50,50,50), ForeColor = Color.White };
            pnlEditor.Controls.Add(_numMonthlyMin);

            y += 40;
            pnlEditor.Controls.Add(new Label { Text = "Prime Time Saat Aralığı (Örn: 17:00-22:00):", Location = new Point(20, y), AutoSize = true });
            _mtbPtStart = new MaskedTextBox { Location = new Point(350, y), Width = 60, Mask = "00:00", BackColor = Color.FromArgb(50,50,50), ForeColor = Color.White };
            _mtbPtEnd = new MaskedTextBox { Location = new Point(420, y), Width = 60, Mask = "00:00", BackColor = Color.FromArgb(50,50,50), ForeColor = Color.White };
            pnlEditor.Controls.Add(_mtbPtStart);
            pnlEditor.Controls.Add(new Label { Text = "-", Location = new Point(412, y), AutoSize = true });
            pnlEditor.Controls.Add(_mtbPtEnd);

            y += 40;
            pnlEditor.Controls.Add(new Label { Text = "Prime Time Minimum Zorunlu Süre (Dakika):", Location = new Point(20, y), AutoSize = true, Font = new Font("Segoe UI", 9.5f, FontStyle.Bold) });
            _numPtMin = new NumericUpDown { Location = new Point(350, y), Width = 100, Minimum = 0, Maximum = 500, Value = 30, BackColor = Color.FromArgb(50,50,50), ForeColor = Color.White };
            pnlEditor.Controls.Add(_numPtMin);

            y += 40;
            pnlEditor.Controls.Add(new Label { Text = "Yayın Yapılabilir Saat Aralığı (Örn: 08:00-22:00):", Location = new Point(20, y), AutoSize = true });
            _mtbActiveStart = new MaskedTextBox { Location = new Point(350, y), Width = 60, Mask = "00:00", BackColor = Color.FromArgb(50,50,50), ForeColor = Color.White };
            _mtbActiveEnd = new MaskedTextBox { Location = new Point(420, y), Width = 60, Mask = "00:00", BackColor = Color.FromArgb(50,50,50), ForeColor = Color.White };
            pnlEditor.Controls.Add(_mtbActiveStart);
            pnlEditor.Controls.Add(new Label { Text = "-", Location = new Point(412, y), AutoSize = true });
            pnlEditor.Controls.Add(_mtbActiveEnd);

            y += 50;
            _btnSaveRule = new Button { 
                Text = "MEVZUAT KURALINI SİSTEME KAYDET", 
                Location = new Point(20, y), 
                Width = 430, 
                Height = 35, 
                BackColor = Color.FromArgb(76, 175, 80), 
                ForeColor = Color.White, 
                FlatStyle = FlatStyle.Flat,
                Font = new Font("Segoe UI", 9.5f, FontStyle.Bold)
            };
            _btnSaveRule.FlatAppearance.BorderSize = 0;
            _btnSaveRule.Click += BtnSaveRule_Click;
            pnlEditor.Controls.Add(_btnSaveRule);

            split.Panel2.Controls.Add(pnlEditor);
        }

        private void SetupComplianceTab(TabPage page)
        {
            var split = new SplitContainer { Dock = DockStyle.Fill, Orientation = Orientation.Horizontal, SplitterDistance = 420 };
            page.Controls.Add(split);

            // ListView
            _lvwCompliance = new ListView { 
                Dock = DockStyle.Fill, 
                View = View.Details, 
                FullRowSelect = true, 
                GridLines = true, 
                BackColor = Color.FromArgb(30, 30, 30), 
                ForeColor = Color.White,
                Font = new Font("Segoe UI", 10)
            };
            
            _lvwCompliance.Columns.Add("Kanun / Mevzuat No", 150);
            _lvwCompliance.Columns.Add("Aylık Zorunlu Süre", 130);
            _lvwCompliance.Columns.Add("Bu Ay Oynatılan", 130);
            _lvwCompliance.Columns.Add("Aylık Uyum Durumu", 150);
            _lvwCompliance.Columns.Add("Prime Time Zorunlu", 130);
            _lvwCompliance.Columns.Add("Bu Ay PT Oynatılan", 130);
            _lvwCompliance.Columns.Add("PT Uyum Durumu", 150);

            split.Panel1.Controls.Add(_lvwCompliance);

            _btnRefreshStats = new Button { 
                Text = "İSTATİSTİKLERİ VE YASAL UYUM DEĞERLERİNİ HESAPLA / YENİLE", 
                Location = new Point(15, 15), 
                Width = 450, 
                Height = 38, 
                BackColor = Color.FromArgb(63, 81, 181), 
                ForeColor = Color.White, 
                FlatStyle = FlatStyle.Flat,
                Font = new Font("Segoe UI", 9.5f, FontStyle.Bold)
            };
            _btnRefreshStats.FlatAppearance.BorderSize = 0;
            _btnRefreshStats.Click += (s, e) => LoadComplianceStats();

            split.Panel2.Controls.Add(_btnRefreshStats);
        }

        // LOAD LOGIC
        private void LoadSpots()
        {
            _dgvSpots.Rows.Clear();
            var list = _db.GetAllRtukSpots();
            foreach (var spot in list)
            {
                string downloadStatus = "İndirilmedi";
                if (!string.IsNullOrEmpty(spot.LocalPath) && File.Exists(spot.LocalPath))
                {
                    downloadStatus = "Mevcut (Yerel Dosya)";
                }

                _dgvSpots.Rows.Add(
                    spot.Id,
                    spot.KanunNo,
                    spot.KurumAdi,
                    spot.KararTarihi,
                    spot.Konu,
                    downloadStatus,
                    spot.IsActive ? "Evet" : "Hayır"
                );
            }
        }

        private void LoadRules()
        {
            _lstRules.Items.Clear();
            var list = _db.GetAllRtukRules();
            foreach (var r in list)
            {
                _lstRules.Items.Add(r);
            }
            _lstRules.DisplayMember = "DisplayString";
        }

        private void LoadComplianceStats()
        {
            _lvwCompliance.Items.Clear();
            var rules = _db.GetAllRtukRules();

            foreach (var rule in rules)
            {
                double playedSec = _db.GetRtukPlaySecondsThisMonth(rule.KanunNo);
                double playedMin = playedSec / 60.0;
                
                double playedSecPt = _db.GetRtukPrimeTimePlaySecondsThisMonth(rule.KanunNo, rule.PrimeTimeBaslangic, rule.PrimeTimeBitis);
                double playedMinPt = playedSecPt / 60.0;

                bool monthlyOk = playedMin >= rule.AylikSureDakika;
                bool ptOk = playedMinPt >= rule.PrimeTimeSureDakika;

                var item = new ListViewItem($"{rule.KanunNo} Sayılı Kanun");
                item.SubItems.Add($"{rule.AylikSureDakika} dk");
                item.SubItems.Add($"{playedMin:F1} dk");
                
                var subMonthly = item.SubItems.Add(monthlyOk ? "✓ Yasal Uyum Sağlandı" : "✗ Eksik Yayın Süresi");
                subMonthly.ForeColor = monthlyOk ? Color.LightGreen : Color.LightCoral;

                item.SubItems.Add($"{rule.PrimeTimeSureDakika} dk");
                item.SubItems.Add($"{playedMinPt:F1} dk");

                var subPt = item.SubItems.Add(ptOk ? "✓ Yasal Uyum Sağlandı" : "✗ Eksik Prime-Time");
                subPt.ForeColor = ptOk ? Color.LightGreen : Color.LightCoral;

                item.UseItemStyleForSubItems = false;
                _lvwCompliance.Items.Add(item);
            }
        }

        // EVENT HANDLERS
        private async void BtnScrape_Click(object? sender, EventArgs e)
        {
            string url = _txtRtukUrl.Text.Trim();
            if (string.IsNullOrEmpty(url))
            {
                MessageBox.Show("Lütfen geçerli bir RTÜK Öncelikli Yayınlar web adresi giriniz.", "Uyarı", MessageBoxButtons.OK, MessageBoxIcon.Warning);
                return;
            }

            _btnScrape.Enabled = false;
            _lblStatus.Text = "RTÜK Resmi Web Sitesi taranıyor, lütfen bekleyiniz...";
            _lblStatus.ForeColor = Color.Yellow;

            int count = await Task.Run(() => _spotService.FetchAndParseRtukSpotsAsync(url));

            _btnScrape.Enabled = true;
            if (count > 0)
            {
                _lblStatus.Text = $"Başarılı! Siteden {count} adet kamu spotu kaydı/kanun verisi çekildi ve yerel veritabanına işlendi.";
                _lblStatus.ForeColor = Color.LightGreen;
                LoadSpots();
                LoadRules();
            }
            else
            {
                _lblStatus.Text = "HATA: Sayfa yapısı taranamadı veya siteden veri çekilemedi. Lütfen adresi kontrol ediniz.";
                _lblStatus.ForeColor = Color.LightCoral;
            }
        }

        private async void BtnDownloadSelected_Click(object? sender, EventArgs e)
        {
            if (_dgvSpots.SelectedRows.Count == 0)
            {
                MessageBox.Show("Lütfen listeden indirilecek bir kamu spotu seçiniz.", "Uyarı", MessageBoxButtons.OK, MessageBoxIcon.Warning);
                return;
            }

            int spotId = Convert.ToInt32(_dgvSpots.SelectedRows[0].Cells["Id"].Value);
            var spot = _db.GetAllRtukSpots().FirstOrDefault(s => s.Id == spotId);

            if (spot == null) return;

            _lblStatus.Text = $"{spot.KurumAdi} dosyası indiriliyor...";
            _lblStatus.ForeColor = Color.Yellow;

            bool success = await Task.Run(() => _spotService.DownloadAndExtractSpotAsync(spot, msg => {
                if (this.IsHandleCreated && !this.IsDisposed)
                {
                    this.Invoke(new Action(() => _lblStatus.Text = msg));
                }
            }));

            if (success)
            {
                _lblStatus.Text = $"İndirme tamamlandı: {spot.KurumAdi}";
                _lblStatus.ForeColor = Color.LightGreen;
                LoadSpots();
            }
            else
            {
                _lblStatus.Text = "HATA: Dosya indirilemedi veya arşivden video ayıklanamadı.";
                _lblStatus.ForeColor = Color.LightCoral;
            }
        }

        private async void BtnDownloadAll_Click(object? sender, EventArgs e)
        {
            var missingSpots = _db.GetAllRtukSpots().Where(s => s.IsActive && (string.IsNullOrEmpty(s.LocalPath) || !File.Exists(s.LocalPath))).ToList();

            if (missingSpots.Count == 0)
            {
                MessageBox.Show("Tüm aktif kamu spotu arşiv dosyaları zaten indirilmiş ve yerel diskte mevcut!", "Bilgi", MessageBoxButtons.OK, MessageBoxIcon.Information);
                return;
            }

            _btnDownloadAll.Enabled = false;
            _lblStatus.Text = $"Toplam {missingSpots.Count} adet eksik video sırayla indirilecek...";
            _lblStatus.ForeColor = Color.Yellow;

            int downloadedCount = 0;

            foreach (var spot in missingSpots)
            {
                bool success = await Task.Run(() => _spotService.DownloadAndExtractSpotAsync(spot, msg => {
                    if (this.IsHandleCreated && !this.IsDisposed)
                    {
                        this.Invoke(new Action(() => _lblStatus.Text = $"[{downloadedCount + 1}/{missingSpots.Count}] {msg}"));
                    }
                }));
                if (success) downloadedCount++;
            }

            _btnDownloadAll.Enabled = true;
            _lblStatus.Text = $"Tamamlandı! {downloadedCount} adet yeni kamu spotu başarıyla indirildi.";
            _lblStatus.ForeColor = Color.LightGreen;
            LoadSpots();
        }

        private void BtnPlaySelected_Click(object? sender, EventArgs e)
        {
            if (_dgvSpots.SelectedRows.Count == 0) return;

            int spotId = Convert.ToInt32(_dgvSpots.SelectedRows[0].Cells["Id"].Value);
            var spot = _db.GetAllRtukSpots().FirstOrDefault(s => s.Id == spotId);

            if (spot == null) return;

            if (string.IsNullOrEmpty(spot.LocalPath) || !File.Exists(spot.LocalPath))
            {
                MessageBox.Show("Bu kamu spotu henüz indirilmemiş! Lütfen önce indiriniz.", "Dosya Yok", MessageBoxButtons.OK, MessageBoxIcon.Error);
                return;
            }

            _mainForm.PlayRtukSpotDirectly(spot);
            MessageBox.Show($"'{spot.KurumAdi}' kamu spotu doğrudan yayına verilmiştir.", "Yayın Tetiklendi", MessageBoxButtons.OK, MessageBoxIcon.Information);
        }

        private void BtnToggleActive_Click(object? sender, EventArgs e)
        {
            if (_dgvSpots.SelectedRows.Count == 0) return;

            int spotId = Convert.ToInt32(_dgvSpots.SelectedRows[0].Cells["Id"].Value);
            var spot = _db.GetAllRtukSpots().FirstOrDefault(s => s.Id == spotId);

            if (spot == null) return;

            spot.IsActive = !spot.IsActive;
            _db.AddOrUpdateRtukSpot(spot);
            LoadSpots();
        }

        private void LstRules_SelectedIndexChanged(object? sender, EventArgs e)
        {
            if (_lstRules.SelectedItem is RtukRule rule)
            {
                _numMonthlyMin.Value = rule.AylikSureDakika;
                _mtbPtStart.Text = rule.PrimeTimeBaslangic;
                _mtbPtEnd.Text = rule.PrimeTimeBitis;
                _numPtMin.Value = rule.PrimeTimeSureDakika;
                _mtbActiveStart.Text = rule.GecerliSaatBaslangic;
                _mtbActiveEnd.Text = rule.GecerliSaatBitis;
            }
        }

        private void BtnSaveRule_Click(object? sender, EventArgs e)
        {
            if (_lstRules.SelectedItem is RtukRule rule)
            {
                rule.AylikSureDakika = (int)_numMonthlyMin.Value;
                rule.PrimeTimeBaslangic = _mtbPtStart.Text;
                rule.PrimeTimeBitis = _mtbPtEnd.Text;
                rule.PrimeTimeSureDakika = (int)_numPtMin.Value;
                rule.GecerliSaatBaslangic = _mtbActiveStart.Text;
                rule.GecerliSaatBitis = _mtbActiveEnd.Text;

                _db.SaveRtukRule(rule);
                LoadRules();
                LoadComplianceStats();
                MessageBox.Show($"{rule.KanunNo} Sayılı Kanun yasal kural gereksinimleri başarıyla güncellenmiştir.", "Mevzuat Güncellendi", MessageBoxButtons.OK, MessageBoxIcon.Information);
            }
        }
    }

    // ListBox'ta düzgün görüntülenmesi için uzantı sınıfı
    public static class RtukRuleExtensions
    {
        public static string DisplayString(this RtukRule rule)
        {
            return $"{rule.KanunNo} Sayılı Kanun Kuralları - Aylık: {rule.AylikSureDakika} dk | Prime Time: {rule.PrimeTimeSureDakika} dk";
        }
    }
}
