using System;
using System.Drawing;
using System.Windows.Forms;
using LibVLCSharp.Shared;
using LibVLCSharp.WinForms;
using BioPlayout.Models;

namespace BioPlayout.Forms
{
    public class TrimForm : Form
    {
        private LibVLC _libVLC;
        private MediaPlayer _player;
        private VideoView _videoView;
        private TrackBar _trackStart, _trackEnd;
        private Label _lblStart, _lblEnd;
        private PlaylistItem _item;

        public TrimForm(LibVLC libVLC, PlaylistItem item)
        {
            _libVLC = libVLC;
            _item = item;
            _player = new MediaPlayer(_libVLC);

            this.Text = $"TRIM: {item.Title}";
            this.Size = new Size(800, 600);
            this.BackColor = Color.FromArgb(25, 25, 25);
            this.ForeColor = Color.White;

            _videoView = new VideoView { Dock = DockStyle.Top, Height = 400, MediaPlayer = _player, BackColor = Color.Black };
            
            Panel pnlControls = new Panel { Dock = DockStyle.Fill, Padding = new Padding(20) };
            
            _lblStart = new Label { Text = "Başlangıç: 0 ms", Dock = DockStyle.Top, Height = 25, ForeColor = Color.White };
            _trackStart = new TrackBar { Dock = DockStyle.Top, Minimum = 0, Maximum = 1000, Value = 0, BackColor = Color.FromArgb(35, 35, 35) };
            
            _lblEnd = new Label { Text = "Bitiş: 0 ms", Dock = DockStyle.Top, Height = 25, Margin = new Padding(0, 20, 0, 0), ForeColor = Color.White };
            _trackEnd = new TrackBar { Dock = DockStyle.Top, Minimum = 0, Maximum = 1000, Value = 1000, BackColor = Color.FromArgb(35, 35, 35) };

            Button btnSave = new Button { Text = "KAYDET", Dock = DockStyle.Bottom, Height = 40, FlatStyle = FlatStyle.Flat, BackColor = Color.DarkGreen };
            btnSave.Click += (s, e) => {
                _item.StartTime = (long)((double)_trackStart.Value / 1000 * _player.Length);
                _item.EndTime = (long)((double)_trackEnd.Value / 1000 * _player.Length);
                this.DialogResult = DialogResult.OK;
            };

            pnlControls.Controls.AddRange(new Control[] { _trackEnd, _lblEnd, _trackStart, _lblStart, btnSave });
            this.Controls.AddRange(new Control[] { _videoView, pnlControls });

            this.Load += (s, e) => {
                _player.Media = new Media(_libVLC, new Uri(_item.Path));
                _player.Play();
                System.Threading.Tasks.Task.Run(async () => {
                    while (_player.Length <= 0) await System.Threading.Tasks.Task.Delay(100);
                    this.Invoke(new Action(() => {
                        _trackStart.Value = (int)((double)_item.StartTime / _player.Length * 1000);
                        _trackEnd.Value = _item.EndTime == 0 ? 1000 : (int)((double)_item.EndTime / _player.Length * 1000);
                        UpdateLabels();
                    }));
                });
            };

            _trackStart.Scroll += (s, e) => {
                UpdateLabels();
                _player.Time = (long)((double)_trackStart.Value / 1000 * _player.Length);
            };
            _trackEnd.Scroll += (s, e) => UpdateLabels();
        }

        private void UpdateLabels()
        {
            if (_player.Length <= 0) return;
            long startMs = (long)((double)_trackStart.Value / 1000 * _player.Length);
            long endMs = (long)((double)_trackEnd.Value / 1000 * _player.Length);
            _lblStart.Text = $"Başlangıç: {TimeSpan.FromMilliseconds(startMs):hh\\:mm\\:ss}";
            _lblEnd.Text = $"Bitiş: {TimeSpan.FromMilliseconds(endMs):hh\\:mm\\:ss}";
        }

        protected override void OnFormClosing(FormClosingEventArgs e)
        {
            _player.Dispose();
            base.OnFormClosing(e);
        }
    }
}
