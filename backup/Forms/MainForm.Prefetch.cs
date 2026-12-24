using System;
using System.IO;
using System.Linq;
using System.Threading.Tasks;
using System.Windows.Forms;
using BioPlayout.Models;
using BioPlayout.Services;

namespace BioPlayout.Forms
{
    public partial class MainForm
    {
        private bool _prefetchRunning = true;
        private string? _currentPrefetchingPath = null;
        private readonly string _prefetchCacheDir = Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "Cache", "Playout_Prefetch");

        private void InitializePrefetch()
        {
            try
            {
                if (!Directory.Exists(_prefetchCacheDir))
                {
                    Directory.CreateDirectory(_prefetchCacheDir);
                }
                
                StartPrefetchLoop();
            }
            catch (Exception ex)
            {
                FileLogHelper.SafeAppendAllText("prefetch_error.log", $"[{DateTime.Now}] Init Prefetch Error: {ex.Message}\n{ex.StackTrace}\n");
            }
        }

        private void StartPrefetchLoop()
        {
            Task.Run(async () => {
                // Give some delay at startup
                await Task.Delay(5000);
                while (_prefetchRunning)
                {
                    try
                    {
                        if (!this.IsDisposed)
                        {
                            await UpdatePrefetchAsync();
                        }
                    }
                    catch (Exception ex)
                    {
                        FileLogHelper.SafeAppendAllText("prefetch_error.log", $"[{DateTime.Now}] Loop Error: {ex.Message}\n{ex.StackTrace}\n");
                    }
                    await Task.Delay(TimeSpan.FromSeconds(30));
                }
            });
        }

        private async Task UpdatePrefetchAsync()
        {
            if (!_config.PrefetchEnabled) return;

            // Cleanup unused cache files first
            CleanupUnusedCacheFiles();

            // Get the playing index and create a safe local copy
            int playingIdx = 0;
            var localPlaylist = new System.Collections.Generic.List<PlaylistItem>();
            lock (_playlistItems)
            {
                playingIdx = _currentItem != null ? _playlistItems.IndexOf(_currentItem) : -1;
                if (playingIdx == -1) playingIdx = 0;
                localPlaylist.AddRange(_playlistItems);
            }

            // Find the next 3 network items in the playlist
            var nextNetworkItems = new System.Collections.Generic.List<PlaylistItem>();
            for (int i = playingIdx; i < localPlaylist.Count; i++)
            {
                var item = localPlaylist[i];
                if (IsNetworkPath(item.Path))
                {
                    nextNetworkItems.Add(item);
                    if (nextNetworkItems.Count == 3) break;
                }
            }

            // Now, let's check if we need to copy any of these
            foreach (var item in nextNetworkItems)
            {
                string cachedPath = GetCachedPath(item.Path);
                if (File.Exists(cachedPath)) continue; // Already fully cached

                // Let's copy this item!
                _currentPrefetchingPath = item.Path;
                string tempPath = cachedPath + ".tmp";

                try
                {
                    FileLogHelper.SafeAppendAllText("prefetch.log", $"[{DateTime.Now}] Ön-Yükleme Başladı: {item.Title} -> {tempPath}\n");
                    
                    // Perform the copy block by block so we don't freeze and we can monitor or abort if needed
                    using (var sourceStream = new FileStream(item.Path, FileMode.Open, FileAccess.Read, FileShare.Read, 4096, true))
                    using (var destStream = new FileStream(tempPath, FileMode.Create, FileAccess.Write, FileShare.None, 4096, true))
                    {
                        byte[] buffer = new byte[1024 * 1024]; // 1MB buffer
                        int bytesRead;
                        while ((bytesRead = await sourceStream.ReadAsync(buffer, 0, buffer.Length)) > 0)
                        {
                            if (!_prefetchRunning) break;
                            await destStream.WriteAsync(buffer, 0, bytesRead);
                        }
                    }

                    if (_prefetchRunning)
                    {
                        if (File.Exists(cachedPath)) File.Delete(cachedPath);
                        File.Move(tempPath, cachedPath);
                        
                        if (this.IsHandleCreated && !this.IsDisposed)
                        {
                            this.Invoke(new Action(() => AddLog($"ÖN-YÜKLEME TAMAMLANDI (Yerel SSD): {item.Title}")));
                        }
                        
                        FileLogHelper.SafeAppendAllText("prefetch.log", $"[{DateTime.Now}] Ön-Yükleme Tamamlandı: {item.Title} -> {cachedPath}\n");
                    }
                }
                catch (Exception ex)
                {
                    FileLogHelper.SafeAppendAllText("prefetch_error.log", $"[{DateTime.Now}] Copy Error for {item.Title}: {ex.Message}\n");
                    try { if (File.Exists(tempPath)) File.Delete(tempPath); } catch {}
                }
                finally
                {
                    _currentPrefetchingPath = null;
                }

                // Only do one file copy per interval to not overwhelm disk I/O
                break;
            }
        }

        private void CleanupUnusedCacheFiles()
        {
            try
            {
                if (!Directory.Exists(_prefetchCacheDir)) return;
                
                System.Collections.Generic.HashSet<string> currentPlaylistPaths;
                lock (_playlistItems)
                {
                    currentPlaylistPaths = _playlistItems.Select(item => GetCachedPath(item.Path)).ToHashSet();
                }
                
                // Also keep the currently playing item cached if it was cached
                if (_currentItem != null)
                {
                    currentPlaylistPaths.Add(GetCachedPath(_currentItem.Path));
                }

                var files = Directory.GetFiles(_prefetchCacheDir);
                foreach (var file in files)
                {
                    // Do not delete temp files currently being written
                    if (file.EndsWith(".tmp")) continue;
                    
                    if (!currentPlaylistPaths.Contains(file))
                    {
                        try
                        {
                            File.Delete(file);
                            FileLogHelper.SafeAppendAllText("prefetch.log", $"[{DateTime.Now}] Temizlenen Ön-Yükleme Dosyası: {file}\n");
                        }
                        catch {}
                    }
                }
            }
            catch {}
        }

        private bool IsNetworkPath(string path)
        {
            if (string.IsNullOrEmpty(path)) return false;
            // Matches UNC network shares like \\192.168.1.105\SİNEMA or starting with double slashes
            return path.StartsWith("\\\\") || path.StartsWith("//");
        }

        private string GetCachedPath(string originalPath)
        {
            using (var sha = System.Security.Cryptography.SHA1.Create())
            {
                byte[] hashBytes = sha.ComputeHash(System.Text.Encoding.UTF8.GetBytes(originalPath));
                string hashStr = BitConverter.ToString(hashBytes).Replace("-", "").ToLower().Substring(0, 8);
                string fileName = Path.GetFileName(originalPath);
                return Path.Combine(_prefetchCacheDir, $"{hashStr}_{fileName}");
            }
        }
    }
}
