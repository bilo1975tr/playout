using System;
using System.Drawing;
using System.Windows.Forms;
using BioPlayout.Models;
using BioPlayout.Services;

namespace BioPlayout.Forms
{
    public class SeriesManagerForm : Form
    {
        private DatabaseService _db = null!;
        private ListBox _lstSeries = null!;
        private TextBox _txtName = null!;
        private TextBox _txtFolder = null!;
        private ComboBox _cmbCategory = null!;
        private CheckedListBox _clbDays = null!;
        private DateTimePicker _dtpTime = null!;
        private Button _btnSave = null!;
        private Button _btnDelete = null!;
        
        public SeriesManagerForm(DatabaseService db)
        {
            _db = db;
            Text = "Dizi Planlama Yönetimi";
            Size = new Size(800, 500);
            BackColor = Color.FromArgb(30, 30, 30);
            ForeColor = Color.White;
            StartPosition = FormStartPosition.CenterParent;
            
            InitializeUI();
            LoadSchedules();
        }
        
        private void InitializeUI()
        {
            var leftPanel = new Panel { Dock = DockStyle.Left, Width = 300, Padding = new Padding(10) };
            _lstSeries = new ListBox { Dock = DockStyle.Fill, BackColor = Color.FromArgb(40,40,40), ForeColor = Color.White, Font = new Font("Segoe UI", 10) };
            _lstSeries.SelectedIndexChanged += LstSeries_SelectedIndexChanged;
            leftPanel.Controls.Add(_lstSeries);
            
            var rightPanel = new Panel { Dock = DockStyle.Fill, Padding = new Padding(20) };
            
            int y = 20;
            rightPanel.Controls.Add(new Label { Text = "Dizi Adı:", Location = new Point(20, y), AutoSize = true });
            _txtName = new TextBox { Location = new Point(150, y), Width = 300, BackColor = Color.FromArgb(50,50,50), ForeColor = Color.White };
            rightPanel.Controls.Add(_txtName);
            
            y += 40;
            rightPanel.Controls.Add(new Label { Text = "Klasör Yolu:", Location = new Point(20, y), AutoSize = true });
            _txtFolder = new TextBox { Location = new Point(150, y), Width = 250, BackColor = Color.FromArgb(50,50,50), ForeColor = Color.White };
            var btnBrowse = new Button { Text = "...", Location = new Point(410, y), Width = 40, BackColor = Color.Gray, FlatStyle = FlatStyle.Flat };
            btnBrowse.Click += (s,e) => {
                using (var fbd = new FolderBrowserDialog()) {
                    if (fbd.ShowDialog() == DialogResult.OK) _txtFolder.Text = fbd.SelectedPath;
                }
            };
            rightPanel.Controls.Add(_txtFolder);
            rightPanel.Controls.Add(btnBrowse);
            
            y += 40;
            rightPanel.Controls.Add(new Label { Text = "Kategori:", Location = new Point(20, y), AutoSize = true });
            _cmbCategory = new ComboBox { Location = new Point(150, y), Width = 300, DropDownStyle = ComboBoxStyle.DropDownList, BackColor = Color.FromArgb(50,50,50), ForeColor = Color.White };
            _cmbCategory.Items.AddRange(new string[] { "Yerli Dizi", "Yabancı Dizi", "Türk Sineması", "Yabancı Sinema" });
            _cmbCategory.SelectedIndex = 0;
            rightPanel.Controls.Add(_cmbCategory);
            
            y += 40;
            rightPanel.Controls.Add(new Label { Text = "Yayın Günleri:", Location = new Point(20, y), AutoSize = true });
            _clbDays = new CheckedListBox { Location = new Point(150, y), Width = 300, Height = 130, BackColor = Color.FromArgb(50,50,50), ForeColor = Color.White };
            _clbDays.Items.AddRange(new string[] { "Pazartesi", "Salı", "Çarşamba", "Perşembe", "Cuma", "Cumartesi", "Pazar" });
            rightPanel.Controls.Add(_clbDays);
            
            y += 140;
            rightPanel.Controls.Add(new Label { Text = "Yayın Saati:", Location = new Point(20, y), AutoSize = true });
            _dtpTime = new DateTimePicker { Location = new Point(150, y), Width = 100, Format = DateTimePickerFormat.Time, ShowUpDown = true };
            rightPanel.Controls.Add(_dtpTime);
            
            y += 60;
            _btnSave = new Button { Text = "KAYDET", Location = new Point(150, y), Width = 100, Height = 35, BackColor = Color.Green, FlatStyle = FlatStyle.Flat };
            _btnSave.Click += BtnSave_Click;
            rightPanel.Controls.Add(_btnSave);
            
            _btnDelete = new Button { Text = "SİL", Location = new Point(260, y), Width = 100, Height = 35, BackColor = Color.Red, FlatStyle = FlatStyle.Flat };
            _btnDelete.Click += BtnDelete_Click;
            rightPanel.Controls.Add(_btnDelete);
            
            Button btnNew = new Button { Text = "YENİ", Location = new Point(370, y), Width = 100, Height = 35, BackColor = Color.DodgerBlue, FlatStyle = FlatStyle.Flat };
            btnNew.Click += (s,e) => {
                _lstSeries.SelectedIndex = -1;
                _txtName.Text = "";
                _txtFolder.Text = "";
                _cmbCategory.SelectedIndex = 0;
                for(int i=0; i<_clbDays.Items.Count; i++) _clbDays.SetItemChecked(i, false);
                _dtpTime.Value = DateTime.Today;
            };
            rightPanel.Controls.Add(btnNew);
            
            Controls.Add(rightPanel);
            Controls.Add(leftPanel);
        }
        
        private void LoadSchedules()
        {
            _lstSeries.Items.Clear();
            var list = _db.GetAllSeriesSchedules();
            foreach (var item in list)
            {
                _lstSeries.Items.Add(item);
            }
            _lstSeries.DisplayMember = "SeriesName";
        }
        
        private void LstSeries_SelectedIndexChanged(object? sender, EventArgs e)
        {
            if (_lstSeries.SelectedItem is SeriesSchedule s)
            {
                _txtName.Text = s.SeriesName;
                _txtFolder.Text = s.FolderPath;
                _cmbCategory.SelectedItem = s.TargetCategory;
                
                string[] days = s.DaysOfWeek.Split(new[] {','}, StringSplitOptions.RemoveEmptyEntries);
                for(int i=0; i<_clbDays.Items.Count; i++) _clbDays.SetItemChecked(i, false);
                
                foreach (var d in days)
                {
                    if (int.TryParse(d, out int dIdx) && dIdx >= 0 && dIdx < _clbDays.Items.Count)
                    {
                        _clbDays.SetItemChecked(dIdx, true);
                    }
                }
                
                _dtpTime.Value = DateTime.Today.Add(s.PlayTime);
            }
        }
        
        private void BtnSave_Click(object? sender, EventArgs e)
        {
            if (string.IsNullOrWhiteSpace(_txtName.Text) || string.IsNullOrWhiteSpace(_txtFolder.Text))
            {
                MessageBox.Show("Dizi Adı ve Klasör zorunludur.");
                return;
            }
            
            var schedule = _lstSeries.SelectedItem as SeriesSchedule ?? new SeriesSchedule();
            schedule.SeriesName = _txtName.Text;
            schedule.FolderPath = _txtFolder.Text;
            schedule.TargetCategory = _cmbCategory.SelectedItem?.ToString() ?? "Yerli Dizi";
            
            var selDays = new System.Collections.Generic.List<string>();
            for(int i=0; i<_clbDays.Items.Count; i++)
            {
                if (_clbDays.GetItemChecked(i)) selDays.Add(i.ToString());
            }
            schedule.DaysOfWeek = string.Join(",", selDays);
            schedule.PlayTime = _dtpTime.Value.TimeOfDay;
            
            _db.SaveSeriesSchedule(schedule);
            LoadSchedules();
            MessageBox.Show("Kaydedildi.");
        }
        
        private void BtnDelete_Click(object? sender, EventArgs e)
        {
            if (_lstSeries.SelectedItem is SeriesSchedule s)
            {
                _db.DeleteSeriesSchedule(s.Id);
                LoadSchedules();
            }
        }
    }
}
