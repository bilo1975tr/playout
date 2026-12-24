using System;
using System.Windows.Forms;
using System.IO;
using System.Linq;
using System.Threading.Tasks;
using System.Threading;
using System.Collections.Generic;
using System.Text;
using BioPlayout.Models;
using BioPlayout.Services;
using LibVLCSharp.Shared;

namespace BioPlayout.Forms
{
    public partial class MainForm
    {
        private void LoadLibrary()
        {
            lstLibrary.Items.Clear();
            string selectedCat = cmbCategories.SelectedItem?.ToString() ?? "TÜMÜ";
            var items = _dbService.GetAllMedia(selectedCat);
            foreach (var item in items)
            {
                lstLibrary.Items.Add(selectedCat == "TÜMÜ" ? $"[{item.Category}] {item.Title}" : item.Title);
            }
        }

        private void UploadVideo()
        {
            using (FolderBrowserDialog fbd = new FolderBrowserDialog()) {
                fbd.Description = "Videoların bulunduğu klasörü seçin";
                if (fbd.ShowDialog() == DialogResult.OK) {
                    string selectedCat = cmbCategories.SelectedItem?.ToString() ?? "TÜMÜ";
                    if (selectedCat == "TÜMÜ") { MessageBox.Show("Lütfen önce bir kategori seçin (Örn: Türk Sineması)."); return; }
                    
                    string[] files;
                    try {
                        files = Directory.GetFiles(fbd.SelectedPath, "*.*", SearchOption.TopDirectoryOnly)
                            .Where(f => f.EndsWith(".mp4", StringComparison.OrdinalIgnoreCase) || 
                                        f.EndsWith(".mkv", StringComparison.OrdinalIgnoreCase) || 
                                        f.EndsWith(".mov", StringComparison.OrdinalIgnoreCase) || 
                                        f.EndsWith(".wmv", StringComparison.OrdinalIgnoreCase) || 
                                        f.EndsWith(".webm", StringComparison.OrdinalIgnoreCase) || 
                                        f.EndsWith(".avi", StringComparison.OrdinalIgnoreCase))
                            .ToArray();
                    } catch (Exception ex) {
                        MessageBox.Show("Klasör okunurken hata oluştu: " + ex.Message);
                        return;
                    }

                    if (files.Length == 0) {
                        MessageBox.Show("Seçilen klasörde desteklenen video dosyası bulunamadı.");
                        return;
                    }

                    AddLog($"{files.Length} adet dosya bulundu, kütüphaneye ekleniyor...");
                    prgUpload.Maximum = files.Length;
                    prgUpload.Value = 0;
                    prgUpload.Visible = true;
                    
                    Task.Run(async () => {
                        int completed = 0;
                        var dbItems = new List<PlaylistItem>();
                        
                        // ONCE HIZLICA VERITABANINA YAZ
                        foreach (var file in files) {
                            var item = new PlaylistItem { 
                                Title = Path.GetFileNameWithoutExtension(file), 
                                Path = file, 
                                Category = selectedCat,
                                Duration = TimeSpan.Zero,
                                ExpectedDuration = TimeSpan.Zero
                            };
                            _dbService.AddOrUpdateMedia(item);
                            dbItems.Add(item);
                        }

                        // KUTUPHANEYI HEMEN GOSTER
                        this.Invoke(new Action(() => {
                            LoadLibrary();
                            AddLog($"{files.Length} adet video sisteme çok hızlı kaydedildi. Süreleri taranıyor...");
                        }));
                        
                        // ARKA PLANDA SURELERI HESAPLA 
                        var options = new ParallelOptions { MaxDegreeOfParallelism = 4 };
                        await Parallel.ForEachAsync(dbItems, options, async (item, ct) => {
                            try { 
                                item.Duration = await _mediaInfoService.GetDurationAsync(item.Path);
                                item.ExpectedDuration = item.Duration;
                                _dbService.AddOrUpdateMedia(item);
                                
                                int currentCount = Interlocked.Increment(ref completed);
                                
                                this.Invoke(new Action(() => {
                                    prgUpload.Value = currentCount;
                                    if (currentCount % 10 == 0 || currentCount == files.Length) {
                                        LoadLibrary(); // Guncellenen sureleri UI'da goster
                                    }
                                }));
                            }
                            catch { }
                        });
                        
                        this.Invoke(new Action(() => {
                            prgUpload.Visible = false;
                            AddLog("Tüm dosyaların süre taraması tamamlandı!");
                            LoadLibrary();
                        }));
                    });
                }
            }
        }

        private async void AddToPlaylist()
        {
            if (lstLibrary.SelectedItem != null) {
                string itemStr = lstLibrary.SelectedItem.ToString()!;
                var item = _dbService.GetAllMedia().FirstOrDefault(m => m.Title == itemStr || $"[{m.Category}] {m.Title}" == itemStr);
                if (item != null) {
                    await AddItemToPlaylist(item);
                }
            }
        }

        private void OpenTrim()
        {
            int selIdx = GetPlaylistSelectedIndex();
            PlaylistItem? item = null;
            lock (_playlistItems)
            {
                if (selIdx >= 0 && selIdx < _playlistItems.Count) {
                    item = _playlistItems[selIdx];
                }
            }
            if (item != null) {
                using (var tf = new TrimForm(_libVLC, item)) {
                    tf.ShowDialog();
                }
            }
        }

        private void OpenMetadataEdit()
        {
            int selIdx = GetPlaylistSelectedIndex();
            PlaylistItem? item = null;
            lock (_playlistItems)
            {
                if (selIdx >= 0 && selIdx < _playlistItems.Count) {
                    item = _playlistItems[selIdx];
                }
            }
            if (item != null) {
                using (var te = new MetadataEditForm(item, categories, mediaPath)) {
                    if (te.ShowDialog() == DialogResult.OK) {
                        lock (_playlistItems)
                        {
                            _playlistItems[selIdx] = item; // Refresh display
                        }
                        _dbService.AddOrUpdateMedia(item); // Veritabanını güncelle
                        RefreshPlaylistUi();
                        LoadLibrary(); // Kategori değişmiş olabilir, kütüphaneyi yenile
                    }
                }
            }
        }

        private void OpenMetadataEditFromLibrary()
        {
            if (lstLibrary.SelectedItem != null) {
                string itemStr = lstLibrary.SelectedItem.ToString()!;
                var item = _dbService.GetAllMedia().FirstOrDefault(m => m.Title == itemStr || $"[{m.Category}] {m.Title}" == itemStr);
                if (item != null) {
                    using (var te = new MetadataEditForm(item, categories, mediaPath)) {
                        if (te.ShowDialog() == DialogResult.OK) {
                            _dbService.AddOrUpdateMedia(item); // Veritabanını güncelle
                            LoadLibrary(); // Listeyi yenile
                        }
                    }
                }
            }
        }

        private void DeleteFromLibrary()
        {
            if (lstLibrary.SelectedItem != null) {
                string itemStr = lstLibrary.SelectedItem.ToString()!;
                var item = _dbService.GetAllMedia().FirstOrDefault(m => m.Title == itemStr || $"[{m.Category}] {m.Title}" == itemStr);
                if (item != null) {
                    var dr = MessageBox.Show($"{item.Title} kütüphaneden silinsin mi? (Dosya silinmez, sadece kaydı silinir)", "Silme Onayı", MessageBoxButtons.YesNo);
                    if (dr == DialogResult.Yes) {
                        _dbService.DeleteMedia(item.Id);
                        LoadLibrary();
                        AddLog($"{item.Title} kütüphaneden silindi.");
                    }
                }
            }
        }

        private void UploadDolguVideos()
        {
            using (OpenFileDialog ofd = new OpenFileDialog { Multiselect = true, Filter = "Video Dosyaları|*.mp4;*.mkv;*.mov;*.wmv;*.webm;*.avi|Tüm Dosyalar|*.*" })
            {
                if (ofd.ShowDialog() == DialogResult.OK && ofd.FileNames.Length > 0)
                {
                    CopyVideosToDolgu(ofd.FileNames);
                }
            }
        }

        private void ImportDolguFolder()
        {
            using (FolderBrowserDialog fbd = new FolderBrowserDialog { Description = "Dolgu klasörüne kopyalanacak videoların bulunduğu klasör" })
            {
                if (fbd.ShowDialog() == DialogResult.OK)
                {
                    try
                    {
                        string[] files = Directory.GetFiles(fbd.SelectedPath, "*.*", SearchOption.TopDirectoryOnly)
                            .Where(f => f.EndsWith(".mp4", StringComparison.OrdinalIgnoreCase) || 
                                        f.EndsWith(".mkv", StringComparison.OrdinalIgnoreCase) || 
                                        f.EndsWith(".mov", StringComparison.OrdinalIgnoreCase) || 
                                        f.EndsWith(".wmv", StringComparison.OrdinalIgnoreCase) || 
                                        f.EndsWith(".webm", StringComparison.OrdinalIgnoreCase) || 
                                        f.EndsWith(".avi", StringComparison.OrdinalIgnoreCase))
                            .ToArray();

                        if (files.Length == 0)
                        {
                            MessageBox.Show("Seçilen klasörde desteklenen video dosyası (.mp4, .mkv, .webm, vb.) bulunamadı.", "Video Bulunamadı", MessageBoxButtons.OK, MessageBoxIcon.Information);
                            return;
                        }

                        CopyVideosToDolgu(files);
                    }
                    catch (Exception ex)
                    {
                        MessageBox.Show("Klasör okunurken hata oluştu: " + ex.Message, "Hata", MessageBoxButtons.OK, MessageBoxIcon.Error);
                    }
                }
            }
        }

        private void CopyVideosToDolgu(string[] sourceFiles)
        {
            string fillerPath = Path.Combine(mediaPath, "Dolgu");
            if (!Directory.Exists(fillerPath)) Directory.CreateDirectory(fillerPath);

            AddLog($"{sourceFiles.Length} adet dolgu dosyası kopyalanıyor ve kütüphaneye ekleniyor...");
            prgUpload.Maximum = sourceFiles.Length;
            prgUpload.Value = 0;
            prgUpload.Visible = true;

            Task.Run(async () =>
            {
                int completed = 0;
                var dbItems = new List<PlaylistItem>();

                foreach (var srcFile in sourceFiles)
                {
                    try
                    {
                        string fileName = Path.GetFileName(srcFile);
                        string destPath = Path.Combine(fillerPath, fileName);

                        // Eğer dosya zaten hedefte yoksa veya boyutu farklıysa kopyala
                        if (!File.Exists(destPath))
                        {
                            File.Copy(srcFile, destPath, true);
                        }

                        var item = new PlaylistItem
                        {
                            Title = Path.GetFileNameWithoutExtension(destPath),
                            Path = destPath,
                            Category = "Dolgu",
                            Duration = TimeSpan.Zero,
                            ExpectedDuration = TimeSpan.Zero
                        };

                        _dbService.AddOrUpdateMedia(item);
                        dbItems.Add(item);
                    }
                    catch (Exception ex)
                    {
                        AddLog($"Dosya kopyalama hatası ({Path.GetFileName(srcFile)}): {ex.Message}");
                    }
                }

                // Kütüphaneyi hemen tazele
                this.Invoke(new Action(() =>
                {
                    LoadLibrary();
                    AddLog($"{sourceFiles.Length} adet dolgu videosu fiziksel klasöre kopyalandı ve veritabanına işlendi. Süreleri taranıyor...");
                }));

                // Arka planda video sürelerini oku
                var options = new ParallelOptions { MaxDegreeOfParallelism = 4 };
                await Parallel.ForEachAsync(dbItems, options, async (item, ct) =>
                {
                    try
                    {
                        item.Duration = await _mediaInfoService.GetDurationAsync(item.Path);
                        item.ExpectedDuration = item.Duration;
                        _dbService.AddOrUpdateMedia(item);

                        int currentCount = Interlocked.Increment(ref completed);
                        this.Invoke(new Action(() =>
                        {
                            prgUpload.Value = currentCount;
                            if (currentCount % 10 == 0 || currentCount == dbItems.Count)
                            {
                                LoadLibrary();
                            }
                        }));
                    }
                    catch { }
                });

                this.Invoke(new Action(() =>
                {
                    prgUpload.Visible = false;
                    AddLog("Dolgu videolarının süre taraması tamamlandı!");
                    LoadLibrary();
                }));
            });
        }
    }
}
