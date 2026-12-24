using System;
using System.Windows.Forms;
using System.Drawing;
using System.IO;
using System.Linq;
using System.Threading.Tasks;
using System.Collections.Generic;
using BioPlayout.Models;

namespace BioPlayout.Forms
{
    public partial class MainForm
    {
        // Missing Media Guard and Backup Suggestion state
        private Dictionary<string, string> _backupSuggestions = new Dictionary<string, string>(StringComparer.OrdinalIgnoreCase);
        private HashSet<string> _missingMediaPaths = new HashSet<string>(StringComparer.OrdinalIgnoreCase);

        private void RunMissingMediaGuard()
        {
            Task.Run(() =>
            {
                if (this.IsDisposed) return;

                var allMedia = _dbService.GetAllMedia();
                var missingPaths = new HashSet<string>(StringComparer.OrdinalIgnoreCase);
                var suggestions = new Dictionary<string, string>(StringComparer.OrdinalIgnoreCase);

                foreach (var item in _playlistItems.ToList())
                {
                    if (item == null) continue;

                    bool isLiveOrUrl = item.Category == "CANLI" || item.Path.Contains("://");
                    bool exists = isLiveOrUrl || File.Exists(item.Path);

                    if (!exists)
                    {
                        missingPaths.Add(item.Path);

                        // Find a backup suggestion (most similar file in the same category)
                        var backupCandidates = allMedia
                            .Where(m => m.Category == item.Category && File.Exists(m.Path) && m.Path != item.Path)
                            .ToList();

                        if (backupCandidates.Count > 0)
                        {
                            var bestMatch = backupCandidates[0];
                            suggestions[item.Path] = $"Yedek Önerisi: {bestMatch.Title} ({bestMatch.Duration:hh\\:mm\\:ss})";
                        }
                        else
                        {
                            // absolute fallback
                            var fallback = allMedia.FirstOrDefault(m => File.Exists(m.Path));
                            if (fallback != null)
                            {
                                suggestions[item.Path] = $"Acil Yedek: {fallback.Title}";
                            }
                            else
                            {
                                suggestions[item.Path] = "Öneri: Dolgu klasörüne acil video ekleyin!";
                            }
                        }
                    }
                }

                // Apply to UI safely
                this.BeginInvoke(new Action(() =>
                {
                    _missingMediaPaths = missingPaths;
                    _backupSuggestions = suggestions;
                    
                    if (missingPaths.Count > 0)
                    {
                        AddLog($"[MEDIA GUARD] DIKKAT! Akışta {missingPaths.Count} adet eksik/bozuk medya dosyası tespit edildi! Raporu Playlist ekranında inceleyebilirsiniz.");
                        RefreshPlaylistUi();
                    }
                }));
            });
        }

        // Returns if an item is missing
        public bool IsPlaylistItemMissing(string path)
        {
            return _missingMediaPaths.Contains(path);
        }

        // Returns backup suggestion text
        public string GetBackupSuggestion(string path)
        {
            if (_backupSuggestions.TryGetValue(path, out var suggestion))
            {
                return suggestion;
            }
            return "";
        }
    }
}
