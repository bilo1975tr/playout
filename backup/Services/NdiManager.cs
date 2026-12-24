using System;
using System.Runtime.InteropServices;
using BioPlayout;

namespace BioPlayout.Services
{
    public class NdiManager : IDisposable
    {
        private IntPtr _ndiInstance = IntPtr.Zero;
        private NdiSdk.video_frame_v2_t _videoFrame;
        private int _width, _height;

        private class DelayedAudioFrame
        {
            public float[] Data = Array.Empty<float>();
            public int Samples;
            public int Channels;
            public int SampleRate;
            public DateTime TargetTime;
            public long Timecode;
        }

        private readonly System.Collections.Generic.Queue<DelayedAudioFrame> _audioQueue = new System.Collections.Generic.Queue<DelayedAudioFrame>();
        private readonly object _audioQueueLock = new object();
        public int AudioDelayMs { get; set; } = 80;

        private System.Threading.Thread? _audioThread;
        private volatile bool _audioRunning;

        public NdiManager(string sourceName, int width = 1920, int height = 1080)
        {
            _width = width;
            _height = height;

            // NDI Başlat
            try {
                if (!NdiSdk.Initialize())
                {
                    throw new Exception("NDI Başlatılamadı.");
                }
            } catch {
                throw new Exception("NDI Çalışma Zamanı (Runtime) bulunamadı. Lütfen NDI 5/6 Runtime yükleyin.");
            }

            // Sender Ayarları
            IntPtr namePtr = Marshal.StringToHGlobalAnsi(sourceName);
            NdiSdk.send_create_t sendDesc = new NdiSdk.send_create_t
            {
                p_ndi_name = namePtr,
                p_groups = IntPtr.Zero,
                clock_video = false, // VLC (Kullanıcı) kendi saatini sağladığı için her ikisi de false olmalıdır (Çift saatleme ve senkron kaymasını önler)
                clock_audio = false
            };

            _ndiInstance = NdiSdk.SendCreate(ref sendDesc);
            Marshal.FreeHGlobal(namePtr);

            // Video Frame Hazırla
            _videoFrame = new NdiSdk.video_frame_v2_t
            {
                xres = _width,
                yres = _height,
                FourCC = (uint)NdiSdk.FourCC_type_e.FourCC_type_BGRA,
                frame_rate_N = 30000,
                frame_rate_D = 1001,
                picture_aspect_ratio = (float)_width / _height,
                frame_format_type = 1, // Progressive
                timecode = unchecked((long)0x8000000000000000), // NDIlib_send_timecode_default (Ses ile aynı otomatik zaman kodunu atar ve mükemmel AV senkronu sağlar)
                p_data = IntPtr.Zero,
                line_stride_in_bytes = _width * 4
            };

            StartAudioThread();
        }

        public void SendFrame(IntPtr data, long timecode = unchecked((long)0x8000000000000000))
        {
            if (_ndiInstance == IntPtr.Zero) return;
            _videoFrame.p_data = data;
            _videoFrame.timecode = timecode;
            NdiSdk.SendVideoV2(_ndiInstance, ref _videoFrame);
        }

        public void SendAudio(IntPtr data, int samples, int channels, int sampleRate, long timecode = unchecked((long)0x8000000000000000))
        {
            if (_ndiInstance == IntPtr.Zero) return;

            int delay = AudioDelayMs;
            if (delay <= 0)
            {
                var audioFrame = new NdiSdk.audio_frame_v2_t
                {
                    sample_rate = sampleRate,
                    no_channels = channels,
                    no_samples = samples,
                    timecode = timecode,
                    p_data = data,
                    channel_stride_in_bytes = samples * 4,
                    p_metadata = IntPtr.Zero,
                    timestamp = 0
                };
                NdiSdk.SendAudioV2(_ndiInstance, ref audioFrame);
                return;
            }

            // Copy data to delay queue
            int totalFloats = samples * channels;
            float[] copiedData = new float[totalFloats];
            Marshal.Copy(data, copiedData, 0, totalFloats);

            var frame = new DelayedAudioFrame
            {
                Data = copiedData,
                Samples = samples,
                Channels = channels,
                SampleRate = sampleRate,
                TargetTime = DateTime.UtcNow.AddMilliseconds(delay),
                Timecode = timecode
            };

            lock (_audioQueueLock)
            {
                _audioQueue.Enqueue(frame);
            }
        }

        private void SendMaturedAudio(DelayedAudioFrame frame)
        {
            GCHandle pinned = GCHandle.Alloc(frame.Data, GCHandleType.Pinned);
            try
            {
                var audioFrame = new NdiSdk.audio_frame_v2_t
                {
                    sample_rate = frame.SampleRate,
                    no_channels = frame.Channels,
                    no_samples = frame.Samples,
                    timecode = frame.Timecode,
                    p_data = pinned.AddrOfPinnedObject(),
                    channel_stride_in_bytes = frame.Samples * 4,
                    p_metadata = IntPtr.Zero,
                    timestamp = 0
                };
                NdiSdk.SendAudioV2(_ndiInstance, ref audioFrame);
            }
            finally
            {
                pinned.Free();
            }
        }

        public void SendAudioFrame(ref NdiSdk.audio_frame_v2_t frame)
        {
            if (_ndiInstance == IntPtr.Zero) return;
            NdiSdk.SendAudioV2(_ndiInstance, ref frame);
        }

        public void ClearAudioQueue()
        {
            lock (_audioQueueLock)
            {
                _audioQueue.Clear();
            }
        }

        public void Dispose()
        {
            _audioRunning = false;
            if (_audioThread != null)
            {
                _audioThread.Join(200);
            }

            if (_ndiInstance != IntPtr.Zero)
            {
                NdiSdk.SendDestroy(_ndiInstance);
                _ndiInstance = IntPtr.Zero;
            }
        }

        private void StartAudioThread()
        {
            _audioRunning = true;
            _audioThread = new System.Threading.Thread(() =>
            {
                while (_audioRunning)
                {
                    try
                    {
                        System.Collections.Generic.List<DelayedAudioFrame> maturedFrames = new System.Collections.Generic.List<DelayedAudioFrame>();
                        lock (_audioQueueLock)
                        {
                            while (_audioQueue.Count > 0 && _audioQueue.Peek().TargetTime <= DateTime.UtcNow)
                            {
                                maturedFrames.Add(_audioQueue.Dequeue());
                            }
                        }

                        foreach (var frame in maturedFrames)
                        {
                            SendMaturedAudio(frame);
                        }

                        System.Threading.Thread.Sleep(2);
                    }
                    catch
                    {
                        // Ignore background thread errors
                    }
                }
            })
            {
                IsBackground = true,
                Priority = System.Threading.ThreadPriority.AboveNormal
            };
            _audioThread.Start();
        }
    }
}
