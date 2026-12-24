using System;
using System.Diagnostics;
using System.Threading;
using System.Threading.Tasks;
using System.Runtime.InteropServices;
using SkiaSharp;
using System.IO;

namespace BioPlayout.Services
{
    public class VideoLogoPlayer : IDisposable
    {
        public Process? PlayerProcess { get; private set; }
        public IntPtr Buffer { get; private set; } = IntPtr.Zero;
        public int Width { get; private set; } = 0;
        public int Height { get; private set; } = 0;
        public readonly object LockObject = new object();
        
        private string _ffmpegBin;
        private string _path;
        private SKBitmap? _currentFrame;
        private CancellationTokenSource _cts;

        public bool IsPlaying { get; private set; } = true;

        public void Play()
        {
            IsPlaying = true;
        }

        public void Pause()
        {
            IsPlaying = false;
        }

        public SKBitmap? GetCurrentFrame()
        {
            if (Buffer == IntPtr.Zero || Width <= 0 || Height <= 0) return null;
            
            lock (LockObject)
            {
                if (_currentFrame == null || _currentFrame.Width != Width || _currentFrame.Height != Height)
                {
                    _currentFrame?.Dispose();
                    var info = new SKImageInfo(Width, Height, SKColorType.Bgra8888, SKAlphaType.Unpremul);
                    _currentFrame = new SKBitmap(info);
                }
                
                // Güvenli bellek kopyalama
                var ptr = _currentFrame.GetPixels();
                long bytesToCopy = Width * Height * 4;
                try {
                    unsafe {
                        System.Buffer.MemoryCopy(Buffer.ToPointer(), ptr.ToPointer(), bytesToCopy, bytesToCopy);
                    }
                } catch { }
                
                return _currentFrame;
            }
        }

        public VideoLogoPlayer(string ffmpegPath, string path)
        {
            _ffmpegBin = File.Exists(ffmpegPath) ? ffmpegPath : "ffmpeg";
            _path = path;
            _cts = new CancellationTokenSource();

            FileLogHelper.SafeAppendAllText("logo_debug.log", $"[{DateTime.Now:HH:mm:ss}] FFmpeg VideoLogoPlayer initialized for: {path} (using: {_ffmpegBin})\n");
            
            Task.Run(() => {
                GetVideoDimensions();

                if (Width > 0 && Height > 0 && !_cts.IsCancellationRequested)
                {
                    Buffer = Marshal.AllocHGlobal(Width * Height * 4);
                    StartPlayback();
                }
                else
                {
                    FileLogHelper.SafeAppendAllText("logo_debug.log", $"[{DateTime.Now:HH:mm:ss}] ERROR: Could not determine video dimensions. Cancelled: {_cts.IsCancellationRequested}\n");
                }
            });
        }

        private void GetVideoDimensions()
        {
            try
            {
                var psi = new ProcessStartInfo {
                    FileName = _ffmpegBin,
                    Arguments = $"-i \"{_path}\"",
                    UseShellExecute = false,
                    RedirectStandardError = true,
                    CreateNoWindow = true
                };
                using var p = Process.Start(psi);
                if (p != null)
                {
                    string output = p.StandardError.ReadToEnd();
                    p.WaitForExit(2000);
                    var match = System.Text.RegularExpressions.Regex.Match(output, @"(\d{2,5})x(\d{2,5})");
                    if (match.Success)
                    {
                        Width = int.Parse(match.Groups[1].Value);
                        Height = int.Parse(match.Groups[2].Value);
                        FileLogHelper.SafeAppendAllText("logo_debug.log", $"[{DateTime.Now:HH:mm:ss}] FFmpeg detected size: {Width}x{Height}\n");
                    }
                }
            }
            catch (Exception ex)
            {
                FileLogHelper.SafeAppendAllText("logo_debug.log", $"[{DateTime.Now:HH:mm:ss}] FFmpeg dimension read error: {ex.Message}\n");
            }
        }

        private void StartPlayback()
        {
            Task.Run(() => {
                try {
                    string ext = Path.GetExtension(_path).ToLower();
                    string extraInputArgs = ext == ".webm" ? "-c:v libvpx-vp9 -vpx-alpha-mode 1 " : "";

                    var psi = new ProcessStartInfo {
                        FileName = _ffmpegBin,
                        // vcodec rawvideo ve pix_fmt bgra: SkiaSharp ile %100 uyumlu
                        // -re (Real-time): Video karelerini orijinal hızında çözerek çok hızlı oynamasını engeller.
                        Arguments = $"-loglevel error {extraInputArgs}-stream_loop -1 -re -i \"{_path}\" -f rawvideo -pix_fmt bgra -",
                        UseShellExecute = false,
                        RedirectStandardOutput = true,
                        RedirectStandardError = true,
                        CreateNoWindow = true
                    };
                    PlayerProcess = Process.Start(psi);
                    if (PlayerProcess == null) return;

                    using var stream = PlayerProcess.StandardOutput.BaseStream;
                    int frameSize = Width * Height * 4;
                    byte[] buffer = new byte[frameSize];
                    
                    while (!_cts.IsCancellationRequested && !PlayerProcess.HasExited)
                    {
                        if (!IsPlaying)
                        {
                            Thread.Sleep(50);
                            continue;
                        }

                        int totalRead = 0;
                        while (totalRead < frameSize) {
                            int read = stream.Read(buffer, totalRead, frameSize - totalRead);
                            if (read == 0) break;
                            totalRead += read;
                        }

                        if (totalRead == frameSize) {
                            lock (LockObject) {
                                if (Buffer != IntPtr.Zero) 
                                {
                                    Marshal.Copy(buffer, 0, Buffer, frameSize);
                                }
                            }
                        } else {
                            break; // EOF
                        }
                    }
                } 
                catch (Exception ex) {
                    FileLogHelper.SafeAppendAllText("logo_debug.log", $"[{DateTime.Now:HH:mm:ss}] FFmpeg Playback error: {ex.Message}\n");
                }
            }, _cts.Token);
        }

        public void Dispose()
        {
            _cts.Cancel();
            if (PlayerProcess != null)
            {
                try {
                    if (!PlayerProcess.HasExited) PlayerProcess.Kill();
                } catch { }
                PlayerProcess.Dispose();
            }
            if (Buffer != IntPtr.Zero)
            {
                lock(LockObject) {
                    if (Buffer != IntPtr.Zero) {
                        Marshal.FreeHGlobal(Buffer);
                        Buffer = IntPtr.Zero;
                    }
                }
            }
            _currentFrame?.Dispose();
        }
    }

    public static class FileLogHelper
    {
        private static readonly object _lock = new object();

        public static void SafeAppendAllText(string filePath, string content)
        {
            lock (_lock)
            {
                for (int i = 0; i < 5; i++)
                {
                    try
                    {
                        System.IO.File.AppendAllText(filePath, content);
                        return;
                    }
                    catch (System.IO.IOException)
                    {
                        System.Threading.Thread.Sleep(50);
                    }
                }
            }
        }
    }
}
