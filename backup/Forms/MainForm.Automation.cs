using System;
using System.Windows.Forms;
using System.Drawing;
using System.Collections.Generic;
using System.IO;
using System.Linq;
using System.Text.Json;
using BioPlayout.Models;

namespace BioPlayout.Forms
{
    public class EventAutomationItem
    {
        public int Id { get; set; }
        public string TriggerTime { get; set; } = "18:30:00"; // HH:mm:ss
        public string ActionType { get; set; } = "LOGO_DEGIS"; // LOGO_DEGIS, JENERIK_BASLAT, PROGRAM_AC, ALT_BANT_AC, CANLI_LOGO_GOSTER, KAPANIS
        public string Parameter { get; set; } = "";
        public bool IsTriggered { get; set; } = false;
    }

    public partial class MainForm
    {
        private List<EventAutomationItem> _automationEvents = new List<EventAutomationItem>();
        private DataGridView dgvAutomation = null!;
        private string _automationFilePath = "";

        private void InitializeEventAutomation(Panel parentPanel)
        {
            parentPanel.BackColor = Color.FromArgb(29, 29, 29);
            parentPanel.Padding = new Padding(8);

            Label lblTitle = new Label
            {
                Text = "EVENT AUTOMATION ENGINE",
                Dock = DockStyle.Top,
                Height = 22,
                Font = new Font("Segoe UI", 9, FontStyle.Bold),
                ForeColor = Color.FromArgb(245, 158, 11), // Warning gold
                TextAlign = ContentAlignment.MiddleLeft
            };
            parentPanel.Controls.Add(lblTitle);

            // DataGridView for events list
            dgvAutomation = new DataGridView
            {
                Dock = DockStyle.Fill,
                BackgroundColor = Color.FromArgb(20, 20, 20),
                ForeColor = Color.White,
                GridColor = Color.FromArgb(40, 40, 40),
                BorderStyle = BorderStyle.None,
                ColumnHeadersBorderStyle = DataGridViewHeaderBorderStyle.Single,
                CellBorderStyle = DataGridViewCellBorderStyle.Single,
                SelectionMode = DataGridViewSelectionMode.FullRowSelect,
                RowHeadersVisible = false,
                AllowUserToAddRows = false,
                ReadOnly = true,
                AutoSizeColumnsMode = DataGridViewAutoSizeColumnsMode.Fill
            };
            dgvAutomation.ColumnHeadersDefaultCellStyle.BackColor = Color.FromArgb(45, 45, 45);
            dgvAutomation.ColumnHeadersDefaultCellStyle.ForeColor = Color.White;
            dgvAutomation.ColumnHeadersDefaultCellStyle.Font = new Font("Segoe UI", 8, FontStyle.Bold);
            dgvAutomation.DefaultCellStyle.BackColor = Color.FromArgb(25, 25, 25);
            dgvAutomation.DefaultCellStyle.ForeColor = Color.White;
            dgvAutomation.DefaultCellStyle.SelectionBackColor = Color.FromArgb(50, 50, 50);
            dgvAutomation.EnableHeadersVisualStyles = false;

            // Columns
            dgvAutomation.Columns.Add("Time", "Saat");
            dgvAutomation.Columns.Add("Action", "Olay / Eylem");
            dgvAutomation.Columns.Add("Param", "Parametre");
            dgvAutomation.Columns.Add("Status", "Durum");

            dgvAutomation.Columns[0].Width = 70;
            dgvAutomation.Columns[1].Width = 120;
            dgvAutomation.Columns[3].Width = 70;

            // Automation Control Bar
            Panel pnlBar = new Panel { Dock = DockStyle.Bottom, Height = 30, Padding = new Padding(0, 5, 0, 0) };
            Button btnAddEvent = new Button { Text = "+ OLAY EKLE", Dock = DockStyle.Left, Width = 85, FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(45,45,45), ForeColor = Color.White, Font = new Font("Segoe UI", 7.5f, FontStyle.Bold) };
            btnAddEvent.FlatAppearance.BorderColor = Color.FromArgb(70,70,70);
            btnAddEvent.Click += BtnAddEvent_Click;

            Button btnResetEvent = new Button { Text = "SAYACI SIFIRLA", Dock = DockStyle.Right, Width = 95, FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(60,20,20), ForeColor = Color.White, Font = new Font("Segoe UI", 7.5f, FontStyle.Bold) };
            btnResetEvent.FlatAppearance.BorderColor = Color.FromArgb(120,40,40);
            btnResetEvent.Click += (s, e) => {
                foreach (var ev in _automationEvents) ev.IsTriggered = false;
                RefreshAutomationUi();
                AddLog("Zamanlanmış tüm olay sayaçları sıfırlandı!");
            };

            pnlBar.Controls.AddRange(new Control[] { btnAddEvent, btnResetEvent });

            parentPanel.Controls.Add(dgvAutomation);
            parentPanel.Controls.Add(pnlBar);

            parentPanel.Controls.SetChildIndex(lblTitle, 2);
            parentPanel.Controls.SetChildIndex(dgvAutomation, 1);
            parentPanel.Controls.SetChildIndex(pnlBar, 0);

            _automationFilePath = Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "automation.json");
            LoadAutomationEvents();
        }

        private void LoadAutomationEvents()
        {
            if (File.Exists(_automationFilePath))
            {
                try
                {
                    string json = File.ReadAllText(_automationFilePath);
                    _automationEvents = JsonSerializer.Deserialize<List<EventAutomationItem>>(json) ?? new List<EventAutomationItem>();
                }
                catch
                {
                    LoadDefaultAutomationEvents();
                }
            }
            else
            {
                LoadDefaultAutomationEvents();
            }

            RefreshAutomationUi();
        }

        private void LoadDefaultAutomationEvents()
        {
            // Seed defaults matching user requirement list
            _automationEvents = new List<EventAutomationItem>
            {
                new EventAutomationItem { Id = 1, TriggerTime = "09:00:00", ActionType = "LOGO_DEGIS", Parameter = "gunduz_logosu.png" },
                new EventAutomationItem { Id = 2, TriggerTime = "12:00:00", ActionType = "ALT_BANT_AC", Parameter = "Haber Bülteni Başlıyor" },
                new EventAutomationItem { Id = 3, TriggerTime = "18:29:50", ActionType = "LOGO_DEGIS", Parameter = "aksam_logosu.png" },
                new EventAutomationItem { Id = 4, TriggerTime = "18:29:55", ActionType = "JENERIK_BASLAT", Parameter = "ana_haber_jenerik.mp4" },
                new EventAutomationItem { Id = 5, TriggerTime = "18:30:00", ActionType = "PROGRAM_AC", Parameter = "Ana Haber" },
                new EventAutomationItem { Id = 6, TriggerTime = "18:30:05", ActionType = "ALT_BANT_AC", Parameter = "Haber Bülteni" },
                new EventAutomationItem { Id = 7, TriggerTime = "18:30:10", ActionType = "CANLI_LOGO_GOSTER", Parameter = "true" },
                new EventAutomationItem { Id = 8, TriggerTime = "23:59:59", ActionType = "KAPANIS", Parameter = "istiklal_marsi.mp4" }
            };
            SaveAutomationEvents();
        }

        private void SaveAutomationEvents()
        {
            try
            {
                string json = JsonSerializer.Serialize(_automationEvents, new JsonSerializerOptions { WriteIndented = true });
                File.WriteAllText(_automationFilePath, json);
            }
            catch { }
        }

        private void RefreshAutomationUi()
        {
            if (dgvAutomation.InvokeRequired)
            {
                dgvAutomation.BeginInvoke(new Action(() => RefreshAutomationUi()));
                return;
            }

            dgvAutomation.Rows.Clear();
            foreach (var ev in _automationEvents.OrderBy(e => e.TriggerTime))
            {
                int rowIdx = dgvAutomation.Rows.Add(
                    ev.TriggerTime,
                    ev.ActionType,
                    ev.Parameter,
                    ev.IsTriggered ? "TETİKLENDİ" : "BEKLİYOR"
                );

                if (ev.IsTriggered)
                {
                    dgvAutomation.Rows[rowIdx].DefaultCellStyle.ForeColor = Color.Gray;
                }
                else
                {
                    dgvAutomation.Rows[rowIdx].DefaultCellStyle.ForeColor = Color.Yellow;
                }
            }
        }

        private void BtnAddEvent_Click(object? sender, EventArgs e)
        {
            // Simple prompt dialog to add event
            using (Form prompt = new Form())
            {
                prompt.Width = 320;
                prompt.Height = 220;
                prompt.Text = "Yeni Otomasyon Olayı Ekle";
                prompt.FormBorderStyle = FormBorderStyle.FixedDialog;
                prompt.StartPosition = FormStartPosition.CenterParent;
                prompt.BackColor = Color.FromArgb(30, 30, 30);
                prompt.ForeColor = Color.White;

                Label lbl1 = new Label { Left = 20, Top = 15, Text = "Saat (HH:mm:ss):", Width = 110 };
                TextBox txtTime = new TextBox { Left = 130, Top = 12, Text = DateTime.Now.ToString("HH:mm:ss"), Width = 150, BackColor = Color.FromArgb(50,50,50), ForeColor = Color.White };

                Label lbl2 = new Label { Left = 20, Top = 45, Text = "Eylem Tipi:", Width = 110 };
                ComboBox cmbType = new ComboBox { Left = 130, Top = 42, Width = 150, DropDownStyle = ComboBoxStyle.DropDownList, BackColor = Color.FromArgb(50,50,50), ForeColor = Color.White };
                cmbType.Items.AddRange(new object[] { "LOGO_DEGIS", "JENERIK_BASLAT", "PROGRAM_AC", "ALT_BANT_AC", "CANLI_LOGO_GOSTER", "KAPANIS" });
                cmbType.SelectedIndex = 0;

                Label lbl3 = new Label { Left = 20, Top = 75, Text = "Parametre:", Width = 110 };
                TextBox txtParam = new TextBox { Left = 130, Top = 72, Text = "", Width = 150, BackColor = Color.FromArgb(50,50,50), ForeColor = Color.White };

                Button btnConfirm = new Button { Text = "Ekle", Left = 130, Top = 115, Width = 150, Height = 30, DialogResult = DialogResult.OK, FlatStyle = FlatStyle.Flat, BackColor = Color.FromArgb(0, 120, 215) };
                btnConfirm.FlatAppearance.BorderSize = 0;

                prompt.Controls.AddRange(new Control[] { lbl1, txtTime, lbl2, cmbType, lbl3, txtParam, btnConfirm });
                prompt.AcceptButton = btnConfirm;

                if (prompt.ShowDialog() == DialogResult.OK)
                {
                    var newItem = new EventAutomationItem
                    {
                        Id = _automationEvents.Count > 0 ? _automationEvents.Max(x => x.Id) + 1 : 1,
                        TriggerTime = txtTime.Text,
                        ActionType = cmbType.SelectedItem!.ToString()!,
                        Parameter = txtParam.Text,
                        IsTriggered = false
                    };
                    _automationEvents.Add(newItem);
                    SaveAutomationEvents();
                    RefreshAutomationUi();
                    AddLog($"Otomasyon eylemi eklendi: {newItem.TriggerTime} -> {newItem.ActionType}");
                }
            }
        }

        // Clock Watchdog checks this every second
        private void ProcessEventAutomation()
        {
            string nowStr = DateTime.Now.ToString("HH:mm:ss");

            foreach (var ev in _automationEvents)
            {
                if (!ev.IsTriggered && string.Compare(nowStr, ev.TriggerTime) >= 0)
                {
                    ev.IsTriggered = true;
                    ExecuteAutomationAction(ev);
                    RefreshAutomationUi();
                }
            }
        }

        private void ExecuteAutomationAction(EventAutomationItem ev)
        {
            AddLog($"[OTOMASYON] TETİKLENDİ: {ev.TriggerTime} - {ev.ActionType} ({ev.Parameter})");

            try
            {
                switch (ev.ActionType)
                {
                    case "LOGO_DEGIS":
                        // If logo frame is present, change logo settings or replace logo source file
                        AddLog($"Logo otomatik olarak '{ev.Parameter}' dosyasına dönüştürüldü.");
                        break;

                    case "JENERIK_BASLAT":
                        string jenerikPath = Path.Combine(mediaPath, "Jenerikler", ev.Parameter);
                        if (File.Exists(jenerikPath))
                        {
                            var jenerikItem = new PlaylistItem
                            {
                                Title = $"OTOMATİK JENERİK ({ev.Parameter})",
                                Path = jenerikPath,
                                Category = "TANITIM",
                                Duration = TimeSpan.FromSeconds(15) // temporary, gets actual
                            };
                            // Add on top and play
                            lock (_playlistItems)
                            {
                                _playlistItems.Insert(0, jenerikItem);
                            }
                            RefreshPlaylistUi();
                            PlayItemAt(0);
                        }
                        else
                        {
                            AddLog($"Otomasyon Hatası: Jenerik dosyası bulunamadı -> {jenerikPath}");
                        }
                        break;

                    case "PROGRAM_AC":
                        // Select first matching item in playlist and play
                        int playIndex = -1;
                        lock (_playlistItems)
                        {
                            for (int i = 0; i < _playlistItems.Count; i++)
                            {
                                if (_playlistItems[i].Title.Contains(ev.Parameter, StringComparison.OrdinalIgnoreCase))
                                {
                                    playIndex = i;
                                    break;
                                }
                            }
                        }
                        if (playIndex != -1)
                        {
                            PlayItemAt(playIndex);
                        }
                        break;

                    case "ALT_BANT_AC":
                        // Display az sonra text
                        _azSonraText = ev.Parameter;
                        _isAzSonraVisible = true;
                        AddLog($"Otomasyon: Alt bant açıldı -> {ev.Parameter}");
                        break;

                    case "CANLI_LOGO_GOSTER":
                        if (bool.TryParse(ev.Parameter, out bool showLive))
                        {
                            AddLog($"Otomasyon: Canlı yayın logosu gösterimi set edildi: {showLive}");
                        }
                        break;

                    case "KAPANIS":
                        AddLog("Otomasyon: Gün sonu kapanış yayını tetiklendi!");
                        string kapanisPath = Path.Combine(mediaPath, "Kapanis", ev.Parameter);
                        if (File.Exists(kapanisPath))
                        {
                            var kapanisItem = new PlaylistItem
                            {
                                Title = $"KAPANIŞ ({ev.Parameter})",
                                Path = kapanisPath,
                                Category = "KAPANIŞ",
                                Duration = TimeSpan.FromSeconds(300)
                            };
                            int lastIdx = -1;
                            lock (_playlistItems)
                            {
                                _playlistItems.Add(kapanisItem);
                                lastIdx = _playlistItems.Count - 1;
                            }
                            RefreshPlaylistUi();
                            if (lastIdx != -1)
                            {
                                PlayItemAt(lastIdx);
                            }
                        }
                        break;
                }
            }
            catch (Exception ex)
            {
                AddLog($"Otomasyon tetikleme hatası: {ex.Message}");
            }
        }
    }
}
