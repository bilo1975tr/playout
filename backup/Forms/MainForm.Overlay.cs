using System;
using System.Windows.Forms;
using System.Drawing;
using System.Collections.Generic;
using System.IO;
using System.Linq;

namespace BioPlayout.Forms
{
    public class OverlayLayer
    {
        public int Id { get; set; }
        public string Name { get; set; } = "";
        public int Order { get; set; } // 1 (lowest) to 5 (highest)
        public bool IsVisible { get; set; } = true;
        public float Opacity { get; set; } = 1.0f;
        public string AnimationType { get; set; } = "FADE"; // FADE, SLIDE, NONE
        public TimeSpan StartTime { get; set; } = TimeSpan.Zero;
        public TimeSpan EndTime { get; set; } = TimeSpan.FromSeconds(30);
        public bool TimelineEnabled { get; set; } = false;
    }

    public partial class MainForm
    {
        private List<OverlayLayer> _overlayLayers = new List<OverlayLayer>();
        private ListBox lstOverlayLayers = null!;
        private CheckBox chkLayerVisible = null!;
        private TrackBar trkLayerOpacity = null!;
        private ComboBox cmbLayerAnim = null!;
        private TextBox txtLayerStart = null!;
        private TextBox txtLayerEnd = null!;
        private CheckBox chkLayerTimeline = null!;

        private void InitializeOverlayHub(Panel parentPanel)
        {
            parentPanel.BackColor = Color.FromArgb(29, 29, 29);
            parentPanel.Padding = new Padding(8);

            Label lblTitle = new Label
            {
                Text = "OVERLAY HUB & TIMELINE",
                Dock = DockStyle.Top,
                Height = 22,
                Font = new Font("Segoe UI", 9, FontStyle.Bold),
                ForeColor = Color.FromArgb(59, 130, 246), // Info blue
                TextAlign = ContentAlignment.MiddleLeft
            };
            parentPanel.Controls.Add(lblTitle);

            // Default Layers (Layer 5 down to 1)
            _overlayLayers = new List<OverlayLayer>
            {
                new OverlayLayer { Id = 5, Name = "Layer 5: Breaking News", Order = 5, IsVisible = false, AnimationType = "FADE" },
                new OverlayLayer { Id = 4, Name = "Layer 4: Alt Bant (Ticker)", Order = 4, IsVisible = true, AnimationType = "SLIDE" },
                new OverlayLayer { Id = 3, Name = "Layer 3: Hava Durumu (Weather)", Order = 3, IsVisible = true, AnimationType = "SLIDE" },
                new OverlayLayer { Id = 2, Name = "Layer 2: Reklam Logosu (Ad)", Order = 2, IsVisible = true, AnimationType = "FADE" },
                new OverlayLayer { Id = 1, Name = "Layer 1: Ana Logo (Logo)", Order = 1, IsVisible = true, AnimationType = "NONE" }
            };

            // Layout
            TableLayoutPanel tlpHub = new TableLayoutPanel
            {
                Dock = DockStyle.Fill,
                RowCount = 1,
                ColumnCount = 2,
                Padding = new Padding(0, 5, 0, 0)
            };
            tlpHub.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 50F));
            tlpHub.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 50F));

            // Left side: List with Drag and Drop order
            Panel pnlList = new Panel { Dock = DockStyle.Fill };
            lstOverlayLayers = new ListBox
            {
                Dock = DockStyle.Fill,
                BackColor = Color.FromArgb(20, 20, 20),
                ForeColor = Color.White,
                Font = new Font("Segoe UI", 8.5f, FontStyle.Bold),
                BorderStyle = BorderStyle.FixedSingle,
                AllowDrop = true
            };
            lstOverlayLayers.SelectedIndexChanged += LstOverlayLayers_SelectedIndexChanged;
            lstOverlayLayers.DragEnter += LstOverlayLayers_DragEnter;
            lstOverlayLayers.DragDrop += LstOverlayLayers_DragDrop;
            lstOverlayLayers.MouseDown += LstOverlayLayers_MouseDown;
            pnlList.Controls.Add(lstOverlayLayers);

            Label lblDragHint = new Label
            {
                Text = "Sürükleyip bırakarak katman önceliğini değiştirin.",
                Dock = DockStyle.Bottom,
                Height = 15,
                Font = new Font("Segoe UI", 7, FontStyle.Italic),
                ForeColor = Color.Gray,
                TextAlign = ContentAlignment.MiddleCenter
            };
            pnlList.Controls.Add(lblDragHint);

            // Right side: Controls & Timeline Setting
            FlowLayoutPanel flpControls = new FlowLayoutPanel
            {
                Dock = DockStyle.Fill,
                FlowDirection = FlowDirection.TopDown,
                WrapContents = false,
                Padding = new Padding(5, 0, 0, 0),
                AutoScroll = true
            };

            chkLayerVisible = new CheckBox { Text = "Aktif (Yayında)", ForeColor = Color.White, Font = new Font("Segoe UI", 8, FontStyle.Bold) };
            chkLayerVisible.CheckedChanged += (s, e) => {
                var layer = GetSelectedLayer();
                if (layer != null) {
                    layer.IsVisible = chkLayerVisible.Checked;
                    AddLog($"{layer.Name} durumu güncellendi: {(layer.IsVisible ? "Açık" : "Kapalı")}");
                }
            };

            Label lblOpac = new Label { Text = "Opaklık (Opacity):", ForeColor = Color.Gray, Font = new Font("Segoe UI", 7.5f) };
            trkLayerOpacity = new TrackBar { Minimum = 10, Maximum = 100, Value = 100, TickStyle = TickStyle.None, Height = 22, Width = 110 };
            trkLayerOpacity.Scroll += (s, e) => {
                var layer = GetSelectedLayer();
                if (layer != null) layer.Opacity = trkLayerOpacity.Value / 100.0f;
            };

            Label lblAnim = new Label { Text = "Animasyon Tipi:", ForeColor = Color.Gray, Font = new Font("Segoe UI", 7.5f) };
            cmbLayerAnim = new ComboBox { DropDownStyle = ComboBoxStyle.DropDownList, BackColor = Color.FromArgb(40,40,40), ForeColor = Color.White, Width = 110, Font = new Font("Segoe UI", 8) };
            cmbLayerAnim.Items.AddRange(new object[] { "FADE", "SLIDE", "NONE" });
            cmbLayerAnim.SelectedIndexChanged += (s, e) => {
                var layer = GetSelectedLayer();
                if (layer != null && cmbLayerAnim.SelectedItem != null) {
                    layer.AnimationType = cmbLayerAnim.SelectedItem.ToString()!;
                }
            };

            chkLayerTimeline = new CheckBox { Text = "Zamanlama Planla", ForeColor = Color.White, Font = new Font("Segoe UI", 8, FontStyle.Bold) };
            chkLayerTimeline.CheckedChanged += (s, e) => {
                var layer = GetSelectedLayer();
                if (layer != null) {
                    layer.TimelineEnabled = chkLayerTimeline.Checked;
                    txtLayerStart.Enabled = layer.TimelineEnabled;
                    txtLayerEnd.Enabled = layer.TimelineEnabled;
                }
            };

            Label lblStart = new Label { Text = "Giriş (00:00 saniye):", ForeColor = Color.Gray, Font = new Font("Segoe UI", 7.5f) };
            txtLayerStart = new TextBox { BackColor = Color.FromArgb(40,40,40), ForeColor = Color.White, Width = 110, Font = new Font("Segoe UI", 8) };
            txtLayerStart.TextChanged += (s, e) => {
                var layer = GetSelectedLayer();
                if (layer != null && int.TryParse(txtLayerStart.Text, out int sSecs)) {
                    layer.StartTime = TimeSpan.FromSeconds(sSecs);
                }
            };

            Label lblEnd = new Label { Text = "Çıkış (00:30 saniye):", ForeColor = Color.Gray, Font = new Font("Segoe UI", 7.5f) };
            txtLayerEnd = new TextBox { BackColor = Color.FromArgb(40,40,40), ForeColor = Color.White, Width = 110, Font = new Font("Segoe UI", 8) };
            txtLayerEnd.TextChanged += (s, e) => {
                var layer = GetSelectedLayer();
                if (layer != null && int.TryParse(txtLayerEnd.Text, out int eSecs)) {
                    layer.EndTime = TimeSpan.FromSeconds(eSecs);
                }
            };

            flpControls.Controls.AddRange(new Control[] {
                chkLayerVisible,
                lblOpac, trkLayerOpacity,
                lblAnim, cmbLayerAnim,
                new Panel { Height = 5 }, // spacer
                chkLayerTimeline,
                lblStart, txtLayerStart,
                lblEnd, txtLayerEnd
            });

            tlpHub.Controls.Add(pnlList, 0, 0);
            tlpHub.Controls.Add(flpControls, 1, 0);

            parentPanel.Controls.Add(tlpHub);
            parentPanel.Controls.SetChildIndex(lblTitle, 1);

            RefreshOverlayList();
        }

        private void RefreshOverlayList()
        {
            lstOverlayLayers.Items.Clear();
            // Sort by Order descending so highest layers show on top of listbox
            var sorted = _overlayLayers.OrderByDescending(l => l.Order).ToList();
            foreach (var l in sorted)
            {
                lstOverlayLayers.Items.Add(l.Name);
            }
            if (lstOverlayLayers.Items.Count > 0)
                lstOverlayLayers.SelectedIndex = 0;
        }

        private OverlayLayer? GetSelectedLayer()
        {
            if (lstOverlayLayers.SelectedItem == null) return null;
            string selectedName = lstOverlayLayers.SelectedItem.ToString()!;
            return _overlayLayers.FirstOrDefault(l => l.Name == selectedName);
        }

        private void LstOverlayLayers_SelectedIndexChanged(object? sender, EventArgs e)
        {
            var layer = GetSelectedLayer();
            if (layer == null) return;

            // Update configuration widgets
            chkLayerVisible.Checked = layer.IsVisible;
            trkLayerOpacity.Value = (int)(layer.Opacity * 100);
            cmbLayerAnim.SelectedItem = layer.AnimationType;
            chkLayerTimeline.Checked = layer.TimelineEnabled;
            txtLayerStart.Text = ((int)layer.StartTime.TotalSeconds).ToString();
            txtLayerEnd.Text = ((int)layer.EndTime.TotalSeconds).ToString();

            txtLayerStart.Enabled = layer.TimelineEnabled;
            txtLayerEnd.Enabled = layer.TimelineEnabled;
        }

        // Drag & Drop Sorting logic
        private void LstOverlayLayers_MouseDown(object? sender, MouseEventArgs e)
        {
            if (lstOverlayLayers.SelectedItem == null) return;
            lstOverlayLayers.DoDragDrop(lstOverlayLayers.SelectedItem, DragDropEffects.Move);
        }

        private void LstOverlayLayers_DragEnter(object? sender, DragEventArgs e)
        {
            if (e.Data != null && e.Data.GetDataPresent(DataFormats.StringFormat))
                e.Effect = DragDropEffects.Move;
            else
                e.Effect = DragDropEffects.None;
        }

        private void LstOverlayLayers_DragDrop(object? sender, DragEventArgs e)
        {
            if (e.Data != null && e.Data.GetDataPresent(DataFormats.StringFormat))
            {
                string? data = e.Data.GetData(DataFormats.StringFormat) as string;
                if (data == null) return;
                Point point = lstOverlayLayers.PointToClient(new Point(e.X, e.Y));
                int index = lstOverlayLayers.IndexFromPoint(point);

                if (index < 0) index = lstOverlayLayers.Items.Count - 1;

                // Find drag source layer and target layer
                var sourceLayer = _overlayLayers.FirstOrDefault(l => l.Name == data);
                if (sourceLayer != null)
                {
                    // Find name of item currently at drop index
                    string targetName = lstOverlayLayers.Items[index].ToString()!;
                    var targetLayer = _overlayLayers.FirstOrDefault(l => l.Name == targetName);
                    if (targetLayer != null && sourceLayer != targetLayer)
                    {
                        // Swap orders
                        int tempOrder = sourceLayer.Order;
                        sourceLayer.Order = targetLayer.Order;
                        targetLayer.Order = tempOrder;

                        AddLog($"Grafik katman sıralaması değiştirildi: {sourceLayer.Name} <-> {targetLayer.Name}");
                        RefreshOverlayList();
                        
                        // Select dropped layer
                        for (int i = 0; i < lstOverlayLayers.Items.Count; i++)
                        {
                            if (lstOverlayLayers.Items[i].ToString() == sourceLayer.Name)
                            {
                                lstOverlayLayers.SelectedIndex = i;
                                break;
                            }
                        }
                    }
                }
            }
        }

        // Timeline Schedule checking
        private void ProcessOverlayTimeline(double elapsedSeconds)
        {
            foreach (var layer in _overlayLayers)
            {
                if (layer.TimelineEnabled)
                {
                    bool shouldBeVisible = elapsedSeconds >= layer.StartTime.TotalSeconds && elapsedSeconds <= layer.EndTime.TotalSeconds;
                    if (layer.IsVisible != shouldBeVisible)
                    {
                        layer.IsVisible = shouldBeVisible;
                        // Fire Redraw / Log
                        AddLog($"Grafik Zaman Tüneli: {layer.Name} otomatik olarak {(shouldBeVisible ? "AÇILDI" : "KAPATILDI")}");
                    }
                }
            }
        }

        // Returns layer active status to be used in RenderEngine
        public bool IsLayerVisible(int layerId)
        {
            var layer = _overlayLayers.FirstOrDefault(l => l.Id == layerId);
            return layer != null && layer.IsVisible;
        }

        public float GetLayerOpacity(int layerId)
        {
            var layer = _overlayLayers.FirstOrDefault(l => l.Id == layerId);
            return layer?.Opacity ?? 1.0f;
        }
    }
}
