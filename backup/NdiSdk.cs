using System;
using System.Runtime.InteropServices;

namespace BioPlayout
{
    public static class NdiSdk
    {
        private const string NdiDll = "Processing.NDI.Lib.x64.dll";

        [StructLayout(LayoutKind.Sequential)]
        public struct send_create_t
        {
            public IntPtr p_ndi_name;
            public IntPtr p_groups;
            public bool clock_video;
            public bool clock_audio;
        }

        [StructLayout(LayoutKind.Sequential)]
        public struct video_frame_v2_t
        {
            public int xres;
            public int yres;
            public uint FourCC;
            public int frame_rate_N;
            public int frame_rate_D;
            public float picture_aspect_ratio;
            public int frame_format_type;
            public long timecode;
            public IntPtr p_data;
            public int line_stride_in_bytes;
            public IntPtr p_metadata;
            public long timestamp;
        }

        public enum FourCC_type_e : uint
        {
            FourCC_type_BGRA = 0x41524742,
            FourCC_type_BGRX = 0x58524742,
            FourCC_type_RGBA = 0x41424752,
            FourCC_type_RGBX = 0x58424752,
            FourCC_type_UYVY = 0x59565955,
            FourCC_type_YV12 = 0x32315659,
            FourCC_type_NV12 = 0x3231564e,
            FourCC_type_I420 = 0x30323449
        }

        [DllImport(NdiDll, EntryPoint = "NDIlib_initialize", CallingConvention = CallingConvention.Cdecl)]
        public static extern bool Initialize();

        [DllImport(NdiDll, EntryPoint = "NDIlib_send_create", CallingConvention = CallingConvention.Cdecl)]
        public static extern IntPtr SendCreate(ref send_create_t p_create_settings);

        [DllImport(NdiDll, EntryPoint = "NDIlib_send_destroy", CallingConvention = CallingConvention.Cdecl)]
        public static extern void SendDestroy(IntPtr p_instance);

        [DllImport(NdiDll, EntryPoint = "NDIlib_send_send_video_v2", CallingConvention = CallingConvention.Cdecl)]
        public static extern void SendVideoV2(IntPtr p_instance, ref video_frame_v2_t p_video_data);

        [StructLayout(LayoutKind.Sequential)]
        public struct audio_frame_v2_t
        {
            public int sample_rate;
            public int no_channels;
            public int no_samples;
            public long timecode;
            public IntPtr p_data;
            public int channel_stride_in_bytes;
            public IntPtr p_metadata;
            public long timestamp;
        }

        [DllImport(NdiDll, EntryPoint = "NDIlib_send_send_audio_v2", CallingConvention = CallingConvention.Cdecl)]
        public static extern void SendAudioV2(IntPtr p_instance, ref audio_frame_v2_t p_audio_data);

        [StructLayout(LayoutKind.Sequential)]
        public struct source_t
        {
            public IntPtr p_ndi_name;
            public IntPtr p_url_address;
        }

        [StructLayout(LayoutKind.Sequential)]
        public struct find_create_t
        {
            public bool show_local_sources;
            public IntPtr p_groups;
            public IntPtr p_extra_ips;
        }

        [DllImport(NdiDll, EntryPoint = "NDIlib_find_create_v2", CallingConvention = CallingConvention.Cdecl)]
        public static extern IntPtr FindCreateV2(ref find_create_t p_create_settings);

        [DllImport(NdiDll, EntryPoint = "NDIlib_find_destroy", CallingConvention = CallingConvention.Cdecl)]
        public static extern void FindDestroy(IntPtr p_instance);

        [DllImport(NdiDll, EntryPoint = "NDIlib_find_get_current_sources", CallingConvention = CallingConvention.Cdecl)]
        public static extern IntPtr FindGetCurrentSources(IntPtr p_instance, out uint p_no_sources);

        [DllImport(NdiDll, EntryPoint = "NDIlib_find_wait_for_sources", CallingConvention = CallingConvention.Cdecl)]
        public static extern bool FindWaitForSources(IntPtr p_instance, uint timeout_ms);

        [StructLayout(LayoutKind.Sequential)]
        public struct recv_create_v3_t
        {
            public source_t source_to_connect_to;
            public int color_format;
            public int bandwidth;
            public bool allow_video_fields;
            public IntPtr p_ndi_recv_name;
        }

        [DllImport(NdiDll, EntryPoint = "NDIlib_recv_create_v3", CallingConvention = CallingConvention.Cdecl)]
        public static extern IntPtr RecvCreateV3(ref recv_create_v3_t p_create_settings);

        [DllImport(NdiDll, EntryPoint = "NDIlib_recv_destroy", CallingConvention = CallingConvention.Cdecl)]
        public static extern void RecvDestroy(IntPtr p_instance);

        [DllImport(NdiDll, EntryPoint = "NDIlib_recv_connect", CallingConvention = CallingConvention.Cdecl)]
        public static extern void RecvConnect(IntPtr p_instance, ref source_t p_src);

        [DllImport(NdiDll, EntryPoint = "NDIlib_recv_capture_v2", CallingConvention = CallingConvention.Cdecl)]
        public static extern int RecvCaptureV2(IntPtr p_instance, out video_frame_v2_t p_video_data, out audio_frame_v2_t p_audio_data, IntPtr p_metadata, uint timeout_ms);

        [DllImport(NdiDll, EntryPoint = "NDIlib_recv_free_video_v2", CallingConvention = CallingConvention.Cdecl)]
        public static extern void RecvFreeVideoV2(IntPtr p_instance, ref video_frame_v2_t p_video_data);

        [DllImport(NdiDll, EntryPoint = "NDIlib_recv_free_audio_v2", CallingConvention = CallingConvention.Cdecl)]
        public static extern void RecvFreeAudioV2(IntPtr p_instance, ref audio_frame_v2_t p_audio_data);
    }
}
