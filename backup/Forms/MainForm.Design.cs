using System;
using System.Windows.Forms;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.IO;
using System.Linq;

namespace BioPlayout.Forms
{
    public partial class MainForm
    {
        // Design Panel & Tab controls
        private Panel pnlOperationsCenter = null!;
        private TabControl tabActionCenter = null!;
        private TabPage tabBroadcastControl = null!;
        private TabPage tabOverlayCG = null!;
        private TabPage tabFailsafePanic = null!;

        public void ApplyModernThemeAndBentoLayout()
        {
            // Set Form properties
            this.BackColor = Color.FromArgb(20, 20, 20);
            this.ForeColor = Color.FromArgb(234, 234, 234);
            this.Font = new Font("Segoe UI", 9F, FontStyle.Regular);

            // Reorganize TOP PANEL (Bento Grid for PREVIEW, TIME INFO, PGM)
            ReorganizeTopPanelAsBentoGrid();

            // Reorganize BOTTOM PANEL (Combined Logs & Health Dashboard)
            ReorganizeBottomPanelAsOperationsCenter();

            // Reorganize MIDDLE PANEL (Library, Playlist, Styled Action Tab Center)
            ReorganizeMiddlePanelWithActionCenter();

            // Customize Playlist DataGridView formatting & progress rendering
            ConfigurePlaylistStyling();

            // Trigger missing media guard scan
            RunMissingMediaGuard();

            // Setup right-click on log panel for As-Run Exports
            SetupLogPanelContextMenu();
        }

        private void ReorganizeTopPanelAsBentoGrid()
        {
            // Clear standard docking/margins of children of pnlTop
            pnlPreview.Dock = DockStyle.None;
            pnlTimeInfo.Dock = DockStyle.None;
            pnlProgram.Dock = DockStyle.None;

            pnlTop.Controls.Clear();
            pnlTop.Height = 330;
            pnlTop.BackColor = Color.FromArgb(20, 20, 20);
            pnlTop.Padding = new Padding(8);

            // Symmetrical 1-row, 3-column Bento TableLayoutPanel
            TableLayoutPanel tlpBento = new TableLayoutPanel
            {
                Dock = DockStyle.Fill,
                RowCount = 1,
                ColumnCount = 3,
                BackColor = Color.Transparent,
                Margin = new Padding(0)
            };
            tlpBento.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 38F)); // Preview Panel
            tlpBento.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 24F)); // Time Info Panel
            tlpBento.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 38F)); // PGM Panel

            // Wrap each panel in a gorgeous modern card container with custom borders
            Panel cardPreview = CreateBentoCard(pnlPreview, "LIVE PREVIEW / MONITOR");
            Panel cardTimeInfo = CreateBentoCard(pnlTimeInfo, "BROADCAST CLOCK & TIMING");
            Panel cardProgram = CreateBentoCard(pnlProgram, "PROGRAM OUT (PGM)");

            tlpBento.Controls.Add(cardPreview, 0, 0);
            tlpBento.Controls.Add(cardTimeInfo, 1, 0);
            tlpBento.Controls.Add(cardProgram, 2, 0);

            pnlTop.Controls.Add(tlpBento);
        }

        private Panel CreateBentoCard(Panel child, string cardTitle)
        {
            Panel card = new Panel
            {
                Dock = DockStyle.Fill,
                BackColor = Color.FromArgb(29, 29, 29),
                Padding = new Padding(10, 28, 10, 10),
                Margin = new Padding(5)
            };

            // Paint rounded border-like rectangle
            card.Paint += (s, e) =>
            {
                e.Graphics.SmoothingMode = SmoothingMode.AntiAlias;
                using (var pen = new Pen(Color.FromArgb(42, 42, 42), 1.5f))
                {
                    e.Graphics.DrawRectangle(pen, 0, 0, card.Width - 1, card.Height - 1);
                }
            };

            Label lblHeader = new Label
            {
                Text = cardTitle,
                Location = new Point(12, 8),
                Size = new Size(300, 18),
                Font = new Font("Segoe UI", 8.5f, FontStyle.Bold),
                ForeColor = Color.FromArgb(150, 150, 150),
                BackColor = Color.Transparent
            };
            card.Controls.Add(lblHeader);

            child.Dock = DockStyle.Fill;
            child.BackColor = Color.FromArgb(15, 15, 15);
            card.Controls.Add(child);
            card.Controls.SetChildIndex(child, 0); // Put actual preview below header

            return card;
        }

        private void ReorganizeBottomPanelAsOperationsCenter()
        {
            // Remove the default txtLogs from direct form controls
            this.Controls.Remove(txtLogs);

            pnlOperationsCenter = new Panel
            {
                Dock = DockStyle.Bottom,
                Height = 140,
                BackColor = Color.FromArgb(20, 20, 20),
                Padding = new Padding(8, 0, 8, 8)
            };

            TableLayoutPanel tlpOps = new TableLayoutPanel
            {
                Dock = DockStyle.Fill,
                RowCount = 1,
                ColumnCount = 2,
                BackColor = Color.Transparent
            };
            tlpOps.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 55F)); // Logs Box
            tlpOps.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 45F)); // Health Monitor

            // Style txtLogs
            txtLogs.Dock = DockStyle.Fill;
            txtLogs.BackColor = Color.FromArgb(15, 15, 15);
            txtLogs.ForeColor = Color.FromArgb(34, 197, 94); // neon green log
            txtLogs.Font = new Font("Consolas", 8.5f);
            txtLogs.BorderStyle = BorderStyle.None;

            Panel logCard = new Panel
            {
                Dock = DockStyle.Fill,
                BackColor = Color.FromArgb(29, 29, 29),
                Padding = new Padding(8),
                Margin = new Padding(0, 0, 4, 0)
            };
            logCard.Paint += (s, e) => {
                using (var pen = new Pen(Color.FromArgb(42, 42, 42))) e.Graphics.DrawRectangle(pen, 0, 0, logCard.Width - 1, logCard.Height - 1);
            };
            logCard.Controls.Add(txtLogs);

            Panel healthCard = new Panel
            {
                Dock = DockStyle.Fill,
                BackColor = Color.FromArgb(29, 29, 29),
                Padding = new Padding(4),
                Margin = new Padding(4, 0, 0, 0)
            };
            healthCard.Paint += (s, e) => {
                using (var pen = new Pen(Color.FromArgb(42, 42, 42))) e.Graphics.DrawRectangle(pen, 0, 0, healthCard.Width - 1, healthCard.Height - 1);
            };

            // Initialize the Health Monitor inside the right card
            InitializeHealthMonitor(healthCard);

            tlpOps.Controls.Add(logCard, 0, 0);
            tlpOps.Controls.Add(healthCard, 1, 0);

            pnlOperationsCenter.Controls.Add(tlpOps);
            this.Controls.Add(pnlOperationsCenter);
        }

        private void ReorganizeMiddlePanelWithActionCenter()
        {
            pnlMiddle.Dock = DockStyle.Fill;
            pnlMiddle.BackColor = Color.FromArgb(20, 20, 20);
            pnlMiddle.Padding = new Padding(8, 0, 8, 0);

            // Re-dock Left/Fill
            grpLib.Dock = DockStyle.Left;
            grpLib.Width = 320;
            grpLib.BackColor = Color.FromArgb(29, 29, 29);
            grpLib.ForeColor = Color.White;

            grpPlay.Dock = DockStyle.Fill;
            grpPlay.BackColor = Color.FromArgb(29, 29, 29);
            grpPlay.ForeColor = Color.White;

            // Re-arrange the Action Panel (Right Side 150px converted to a beautiful Tab Control panel!)
            Control? originalActionPnl = null;
            foreach (Control ctrl in pnlMiddle.Controls)
            {
                if (ctrl.Width == 150 && ctrl.Dock == DockStyle.Right)
                {
                    originalActionPnl = ctrl;
                    break;
                }
            }

            if (originalActionPnl != null)
            {
                pnlMiddle.Controls.Remove(originalActionPnl);
            }

            // Create a gorgeous 300px wide, multi-tab action control center on the Right
            Panel pnlRightActionContainer = new Panel
            {
                Dock = DockStyle.Right,
                Width = 290,
                BackColor = Color.FromArgb(20, 20, 20),
                Padding = new Padding(8, 0, 0, 0)
            };

            tabActionCenter = new TabControl
            {
                Dock = DockStyle.Fill,
                BackColor = Color.FromArgb(29, 29, 29),
                Alignment = TabAlignment.Top,
                Font = new Font("Segoe UI", 8F, FontStyle.Bold)
            };

            tabBroadcastControl = new TabPage("YAYIN KONTROL") { BackColor = Color.FromArgb(29, 29, 29) };
            tabOverlayCG = new TabPage("OVERLAY (CG)") { BackColor = Color.FromArgb(29, 29, 29) };
            tabFailsafePanic = new TabPage("FAILSAFE (PANİK)") { BackColor = Color.FromArgb(29, 29, 29) };

            // 1. Setup Broadcast Control Tab
            ConfigureBroadcastControlTab(originalActionPnl);

            // 2. Setup Overlay Tab
            InitializeOverlayHub(tabOverlayCG);

            // 3. Setup Failsafe Tab
            InitializeFailsafeSystem(tabFailsafePanic);

            tabActionCenter.TabPages.AddRange(new TabPage[] {
                tabBroadcastControl,
                tabOverlayCG,
                tabFailsafePanic
            });

            pnlRightActionContainer.Controls.Add(tabActionCenter);
            pnlMiddle.Controls.Add(pnlRightActionContainer);

            // Ensure z-ordering is right
            pnlMiddle.Controls.SetChildIndex(grpLib, 2);
            pnlMiddle.Controls.SetChildIndex(grpPlay, 1);
            pnlMiddle.Controls.SetChildIndex(pnlRightActionContainer, 0);
        }

        private void ConfigureBroadcastControlTab(Control? originalActionPnl)
        {
            if (originalActionPnl != null)
            {
                originalActionPnl.Controls.Clear();
            }

            tabBroadcastControl.Padding = new Padding(8);
            FlowLayoutPanel flp = new FlowLayoutPanel
            {
                Dock = DockStyle.Fill,
                FlowDirection = FlowDirection.TopDown,
                WrapContents = false,
                BackColor = Color.Transparent,
                AutoScroll = true
            };

            // Reset Dock property from early initialization to avoid FlowLayoutPanel layout distortion
            btnTake.Dock = DockStyle.None;
            btnAiPlay.Dock = DockStyle.None;
            lblStatus.Dock = DockStyle.None;
            btnSettings.Dock = DockStyle.None;
            btnWeather.Dock = DockStyle.None;
            btnRtuk.Dock = DockStyle.None;
            chkRtukAutoPlay.Dock = DockStyle.None;
            lblClockBottom.Dock = DockStyle.None;

            // Enforce component visibility
            btnTake.Visible = true;
            btnAiPlay.Visible = true;
            lblStatus.Visible = true;
            btnSettings.Visible = true;
            btnWeather.Visible = true;
            btnRtuk.Visible = true;
            chkRtukAutoPlay.Visible = true;
            lblClockBottom.Visible = true;

            // Style main playout buttons
            btnTake.Width = 250;
            btnTake.Height = 55;
            btnTake.FlatStyle = FlatStyle.Flat;
            btnTake.BackColor = Color.FromArgb(34, 197, 94); // Rich success green
            btnTake.ForeColor = Color.White;
            btnTake.Font = new Font("Segoe UI", 12, FontStyle.Bold);
            btnTake.Margin = new Padding(0, 0, 0, 8);
            btnTake.Text = "YAYINA VER (TAKE)";

            btnAiPlay.Width = 250;
            btnAiPlay.Height = 40;
            btnAiPlay.FlatStyle = FlatStyle.Flat;
            btnAiPlay.BackColor = Color.FromArgb(168, 85, 247); // Purple
            btnAiPlay.ForeColor = Color.White;
            btnAiPlay.Font = new Font("Segoe UI", 9.5f, FontStyle.Bold);
            btnAiPlay.Margin = new Padding(0, 0, 0, 8);
            btnAiPlay.Text = "AKILLI PLANLAYICI (AI)";
            btnAiPlay.Click -= GenerateAiPlaylistHandler; // remove old
            btnAiPlay.Click += async (s, e) => await GenerateAdvancedAiPlaylist();

            lblStatus.Width = 250;
            lblStatus.Height = 25;
            lblStatus.BackColor = Color.FromArgb(20, 20, 20);
            lblStatus.ForeColor = Color.Yellow;
            lblStatus.Font = new Font("Segoe UI", 9, FontStyle.Bold);
            lblStatus.TextAlign = ContentAlignment.MiddleCenter;
            lblStatus.Margin = new Padding(0, 0, 0, 8);

            btnSettings.Width = 250;
            btnSettings.Height = 35;
            btnSettings.FlatStyle = FlatStyle.Flat;
            btnSettings.BackColor = Color.FromArgb(50, 50, 50);
            btnSettings.ForeColor = Color.White;
            btnSettings.Font = new Font("Segoe UI", 8.5f, FontStyle.Bold);
            btnSettings.Margin = new Padding(0, 0, 0, 8);
            btnSettings.Text = "AYARLAR";

            btnWeather.Width = 250;
            btnWeather.Height = 35;
            btnWeather.FlatStyle = FlatStyle.Flat;
            btnWeather.BackColor = Color.FromArgb(59, 130, 246); // Info blue
            btnWeather.ForeColor = Color.White;
            btnWeather.Font = new Font("Segoe UI", 8.5f, FontStyle.Bold);
            btnWeather.Margin = new Padding(0, 0, 0, 8);

            btnRtuk.Width = 250;
            btnRtuk.Height = 35;
            btnRtuk.FlatStyle = FlatStyle.Flat;
            btnRtuk.BackColor = Color.FromArgb(147, 51, 234); // Royal Purple accent
            btnRtuk.ForeColor = Color.White;
            btnRtuk.Font = new Font("Segoe UI", 8.5f, FontStyle.Bold);
            btnRtuk.Margin = new Padding(0, 0, 0, 8);
            btnRtuk.Text = "RTÜK YÖNETİMİ";

            chkRtukAutoPlay.Width = 250;
            chkRtukAutoPlay.Height = 30;
            chkRtukAutoPlay.ForeColor = Color.White;
            chkRtukAutoPlay.Font = new Font("Segoe UI", 9f, FontStyle.Bold);
            chkRtukAutoPlay.Margin = new Padding(5, 0, 0, 8);
            chkRtukAutoPlay.Text = "RTÜK Kurallarına Uy";

            lblClockBottom.Width = 250;
            lblClockBottom.Height = 40;
            lblClockBottom.BackColor = Color.FromArgb(15, 15, 15);
            lblClockBottom.ForeColor = Color.Gold;
            lblClockBottom.Font = new Font("Consolas", 14, FontStyle.Bold);
            lblClockBottom.TextAlign = ContentAlignment.MiddleCenter;
            lblClockBottom.Margin = new Padding(0, 10, 0, 0);

            flp.Controls.AddRange(new Control[] {
                btnTake,
                btnAiPlay,
                lblStatus,
                btnWeather,
                btnRtuk,
                chkRtukAutoPlay,
                btnSettings,
                lblClockBottom
            });

            tabBroadcastControl.Controls.Add(flp);
        }

        private void GenerateAiPlaylistHandler(object? sender, EventArgs e) { }

        private void ConfigurePlaylistStyling()
        {
            dgvPlaylist.BackgroundColor = Color.FromArgb(20, 20, 20);
            dgvPlaylist.ForeColor = Color.White;
            dgvPlaylist.GridColor = Color.FromArgb(42, 42, 42);
            dgvPlaylist.BorderStyle = BorderStyle.None;
            dgvPlaylist.ColumnHeadersBorderStyle = DataGridViewHeaderBorderStyle.Single;
            dgvPlaylist.CellBorderStyle = DataGridViewCellBorderStyle.Single;
            dgvPlaylist.SelectionMode = DataGridViewSelectionMode.FullRowSelect;
            dgvPlaylist.DefaultCellStyle.BackColor = Color.FromArgb(25, 25, 25);
            dgvPlaylist.DefaultCellStyle.ForeColor = Color.White;
            dgvPlaylist.DefaultCellStyle.SelectionBackColor = Color.FromArgb(50, 50, 50);
            dgvPlaylist.DefaultCellStyle.SelectionForeColor = Color.White;
            dgvPlaylist.EnableHeadersVisualStyles = false;

            dgvPlaylist.ColumnHeadersDefaultCellStyle.BackColor = Color.FromArgb(45, 45, 45);
            dgvPlaylist.ColumnHeadersDefaultCellStyle.ForeColor = Color.White;
            dgvPlaylist.ColumnHeadersDefaultCellStyle.Font = new Font("Segoe UI", 9, FontStyle.Bold);

            // Grid Cell Formatting & Custom Painting events
            dgvPlaylist.CellFormatting += DgvPlaylist_CellFormatting;
            dgvPlaylist.CellPainting += DgvPlaylist_CellPainting;
        }

        private void DgvPlaylist_CellFormatting(object? sender, DataGridViewCellFormattingEventArgs e)
        {
            if (e.RowIndex < 0 || e.RowIndex >= _playlistItems.Count) return;

            var row = dgvPlaylist.Rows[e.RowIndex];
            var item = _playlistItems[e.RowIndex];

            // 0. RTÜK Kilitli Kamu Spotu Görünümü
            if (item.IsLocked)
            {
                row.DefaultCellStyle.BackColor = Color.FromArgb(42, 28, 61); // Koyu mor
                row.DefaultCellStyle.ForeColor = Color.Gold; // Altın sarısı
                row.DefaultCellStyle.Font = new Font(dgvPlaylist.Font, FontStyle.Bold);
                if (e.ColumnIndex == 0) e.Value = "🔒 RTÜK";
                
                if (IsPlaylistItemMissing(item.Path))
                {
                    if (e.ColumnIndex == 0) e.Value = "🔒 ⚠️ EKSİK";
                }
                return;
            }

            // 1. Missing Media Warning
            bool isMissing = IsPlaylistItemMissing(item.Path);
            if (isMissing)
            {
                row.DefaultCellStyle.BackColor = Color.FromArgb(55, 15, 15);
                row.DefaultCellStyle.ForeColor = Color.FromArgb(239, 68, 68); // Red text
                if (e.ColumnIndex == 0) e.Value = "⚠️ EKSİK";
                
                string suggestion = GetBackupSuggestion(item.Path);
                if (!string.IsNullOrEmpty(suggestion) && e.ColumnIndex == 2)
                {
                    e.Value = $"{item.Title} [{suggestion}]";
                }
                return;
            }

            // 2. Playback statuses
            if (e.RowIndex == _playingIndex)
            {
                row.DefaultCellStyle.BackColor = Color.FromArgb(15, 45, 20);
                row.DefaultCellStyle.ForeColor = Color.FromArgb(34, 197, 94); // neon green
                row.DefaultCellStyle.Font = new Font(dgvPlaylist.Font, FontStyle.Bold);
                if (e.ColumnIndex == 0) e.Value = "▶ YAYINDA";
            }
            else if (e.RowIndex < _playingIndex)
            {
                row.DefaultCellStyle.BackColor = Color.FromArgb(24, 24, 24);
                row.DefaultCellStyle.ForeColor = Color.Gray;
                row.DefaultCellStyle.Font = new Font(dgvPlaylist.Font, FontStyle.Regular);
                if (e.ColumnIndex == 0) e.Value = "✓ GEÇTİ";
            }
            else if (e.RowIndex <= _playingIndex + 3) // First 3 upcoming items highlighted
            {
                row.DefaultCellStyle.BackColor = Color.FromArgb(20, 25, 45);
                row.DefaultCellStyle.ForeColor = Color.FromArgb(59, 130, 246); // Info blue
                row.DefaultCellStyle.Font = new Font(dgvPlaylist.Font, FontStyle.Bold);
                if (e.ColumnIndex == 0) e.Value = "⏱ BEKLE";
            }
            else
            {
                row.DefaultCellStyle.BackColor = Color.FromArgb(25, 25, 25);
                row.DefaultCellStyle.ForeColor = Color.FromArgb(230, 230, 230);
                row.DefaultCellStyle.Font = new Font(dgvPlaylist.Font, FontStyle.Regular);
                if (e.ColumnIndex == 0) e.Value = "◉ HAZIR";
            }
        }

        private void DgvPlaylist_CellPainting(object? sender, DataGridViewCellPaintingEventArgs e)
        {
            if (e.RowIndex < 0 || e.ColumnIndex < 0) return;

            // Paint elegant inline progress bar for the currently playing item in "Süre" column
            if (e.RowIndex == _playingIndex && dgvPlaylist.Columns[e.ColumnIndex].Name == "colDuration")
            {
                e.PaintBackground(e.CellBounds, true);

                double pct = 0;
                if (_currentItem != null && _currentItem.Duration > TimeSpan.Zero)
                {
                    double elapsed = (DateTime.Now - _lastPlayStartTime).TotalSeconds;
                    pct = elapsed / _currentItem.Duration.TotalSeconds;
                    pct = Math.Min(Math.Max(pct, 0), 1);
                }

                if (pct > 0)
                {
                    int fillWidth = (int)(e.CellBounds.Width * pct);
                    using (var brush = new SolidBrush(Color.FromArgb(50, 34, 197, 94))) // translucent green
                    {
                        var fillRect = new Rectangle(e.CellBounds.X, e.CellBounds.Y, fillWidth, e.CellBounds.Height);
                        e.Graphics?.FillRectangle(brush, fillRect);
                    }
                }

                e.PaintContent(e.CellBounds);

                using (var pen = new Pen(Color.FromArgb(42, 42, 42)))
                {
                    e.Graphics?.DrawRectangle(pen, e.CellBounds.X, e.CellBounds.Y, e.CellBounds.Width - 1, e.CellBounds.Height - 1);
                }

                e.Handled = true;
            }
        }

        private void SetupLogPanelContextMenu()
        {
            ContextMenuStrip logMenu = new ContextMenuStrip();
            ToolStripMenuItem mnuExportCsv = new ToolStripMenuItem("As-Run Raporu Al (CSV)", null, (s, e) => ExportAsRunLogs("CSV"));
            ToolStripMenuItem mnuExportExcel = new ToolStripMenuItem("As-Run Raporu Al (Excel)", null, (s, e) => ExportAsRunLogs("EXCEL"));
            ToolStripMenuItem mnuExportPdf = new ToolStripMenuItem("As-Run Raporu Al (PDF/Yazdır)", null, (s, e) => ExportAsRunLogs("PDF"));
            
            logMenu.Items.AddRange(new ToolStripItem[] {
                mnuExportCsv,
                mnuExportExcel,
                mnuExportPdf
            });
            txtLogs.ContextMenuStrip = logMenu;
        }
    }
}
