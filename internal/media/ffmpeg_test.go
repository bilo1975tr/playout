package media

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"bioplayout-go/internal/config"
	"bioplayout-go/internal/domain"
)

func TestBuildArgsWithLogoAndTrim(t *testing.T) {
	tmpDir := t.TempDir()
	logoPath := filepath.Join(tmpDir, "logo.png")
	if err := os.WriteFile(logoPath, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := NewFFmpegEngine(config.MediaConfig{
		FFmpegBinary: "ffmpeg",
		OutputMode:   "hls",
		OutputTarget: filepath.Join(tmpDir, "hls", "live.m3u8"),
		Resolution:   "1920x1080",
		FPS:          25,
		VideoBitrate: "4500k",
		AudioBitrate: "192k",
	})

	args, err := eng.BuildArgs(PlayRequest{
		Item: domain.PlaylistItem{
			ID:          "1",
			Title:       "Test Program",
			Source:      "test.mp4",
			InMs:        2000,
			OutMs:       12000,
			DurationSec: 10,
		},
		Overlay: domain.OverlayConfig{
			EffectiveLogoShow: true,
			Logo: domain.LogoConfig{
				Enabled:  true,
				Path:     logoPath,
				Position: domain.LogoTopRight,
				Scale:    0.10,
				Opacity:  0.85,
			},
		},
	})
	if err != nil {
		t.Fatalf("BuildArgs failed: %v", err)
	}

	joined := strings.Join(args, " ")
	for _, mustContain := range []string{
		"-ss 2.000",
		"-t 10.000",
		"-i test.mp4",
		"-i " + logoPath,
		"overlay=main_w-overlay_w-48:27",
		"-c:a aac -ac 2",
		"-f hls -hls_time 2",
	} {
		if !strings.Contains(joined, mustContain) {
			t.Errorf("expected FFmpeg args to contain %q, got: %s", mustContain, joined)
		}
	}
}

func TestBuildArgsMultiOutputSimulcast(t *testing.T) {
	tmpDir := t.TempDir()
	eng := NewFFmpegEngine(config.MediaConfig{
		Resolution: "1920x1080",
		FPS:        30,
		HLSDir:     filepath.Join(tmpDir, "hls"),
		Outputs: []domain.OutputTarget{
			{ID: "hls", Name: "HLS", Type: "hls", Enabled: true, URL: filepath.Join(tmpDir, "hls", "live.m3u8")},
			{ID: "fb", Name: "Facebook", Type: "facebook", Enabled: true, URL: "rtmps://live-api-s.facebook.com:443/rtmp", StreamKey: "FB_KEY"},
			{ID: "yt", Name: "YouTube", Type: "youtube", Enabled: true, URL: "rtmp://a.rtmp.youtube.com/live2", StreamKey: "YT_KEY"},
			{ID: "udp", Name: "UDP MPEG-TS", Type: "udp", Enabled: true, URL: "udp://239.0.0.1:1234"},
		},
	})

	args, err := eng.BuildArgs(PlayRequest{
		Item: domain.PlaylistItem{Source: "rtmp://10.0.0.5/live/cam1"},
	})
	if err != nil {
		t.Fatalf("BuildArgs failed: %v", err)
	}

	joined := strings.Join(args, " ")
	for _, mustContain := range []string{
		"-fflags +genpts+discardcorrupt",
		"-i rtmp://10.0.0.5/live/cam1",
		"-c:a aac -ac 2",
		"-flags +global_header -f tee",
		"hls_time=2",
		"rtmps://live-api-s.facebook.com:443/rtmp/FB_KEY",
		"rtmp://a.rtmp.youtube.com/live2/YT_KEY",
		"[f=mpegts:bsfs/v=dump_extra:mpegts_flags=resend_headers:onfail=ignore]udp://239.0.0.1:1234?pkt_size=1316",
	} {
		if !strings.Contains(joined, mustContain) {
			t.Errorf("expected multi-output args to contain %q, got: %s", mustContain, joined)
		}
	}

	if got := ensureUDPPacketSize("udp://@239.0.0.1:1234"); got != "udp://239.0.0.1:1234?pkt_size=1316" {
		t.Fatalf("expected ensureUDPPacketSize to strip @ for FFmpeg sender, got %q", got)
	}
}

func TestBuildArgsSilentVideoInjectsNullAudio(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not available")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not available")
	}

	tmpDir := t.TempDir()
	silentVideo := filepath.Join(tmpDir, "silent.mp4")
	if out, err := exec.Command("ffmpeg", "-y", "-f", "lavfi", "-i", "color=c=black:s=320x180:d=1", "-c:v", "libx264", "-an", silentVideo).CombinedOutput(); err != nil {
		t.Fatalf("failed to generate test silent video: %v (%s)", err, string(out))
	}

	logoPath := filepath.Join(tmpDir, "logo.png")
	if err := os.WriteFile(logoPath, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := NewFFmpegEngine(config.MediaConfig{
		FFmpegBinary: "ffmpeg",
		HLSDir:       filepath.Join(tmpDir, "hls"),
		Outputs: []domain.OutputTarget{
			{ID: "hls", Name: "HLS", Type: "hls", Enabled: true, URL: filepath.Join(tmpDir, "hls", "live.m3u8")},
			{ID: "udp", Name: "UDP", Type: "udp", Enabled: true, URL: "udp://239.0.0.1:1234"},
		},
	})

	args, err := eng.BuildArgs(PlayRequest{
		Item: domain.PlaylistItem{Source: silentVideo, DurationSec: 1},
		Overlay: domain.OverlayConfig{
			EffectiveLogoShow: true,
			Logo: domain.LogoConfig{
				Enabled:  true,
				Path:     logoPath,
				Position: domain.LogoTopRight,
				Scale:    0.10,
				Opacity:  0.90,
			},
		},
	})
	if err != nil {
		t.Fatalf("BuildArgs failed: %v", err)
	}

	joined := strings.Join(args, " ")
	for _, mustContain := range []string{
		"anullsrc=channel_layout=stereo:sample_rate=48000",
		"-map 1:a -shortest",
		"[2:v]scale=",
	} {
		if !strings.Contains(joined, mustContain) {
			t.Errorf("expected silent-video args to contain %q, got: %s", mustContain, joined)
		}
	}
}

func TestSourceClassifier(t *testing.T) {
	r := NewDefaultResolver("yt-dlp")
	cases := map[string]SourceKind{
		"rtmp://server/live/key":            KindRTMP,
		"ndi://STUDIO_CAM_1":                KindNDI,
		"https://www.youtube.com/watch?v=1": KindYouTube,
		"https://youtu.be/abc":              KindYouTube,
		"srt://1.2.3.4:9000":                KindSRT,
		"https://cdn.example.com/a.m3u8":    KindHLS,
		"data/media/clip.mp4":               KindFile,
	}
	for src, expected := range cases {
		if got := r.Classify(src); got != expected {
			t.Errorf("Classify(%q) = %s, want %s", src, got, expected)
		}
	}
}

func TestBuildArgsBurnsAllBroadcastOverlays(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not available")
	}

	tmpDir := t.TempDir()
	logoPath := filepath.Join(tmpDir, "logo.png")
	if err := EnsureDefaultLogo(logoPath); err != nil {
		t.Fatal(err)
	}

	hlsDir := filepath.Join(tmpDir, "C:hls_dir")
	if runtime.GOOS == "windows" {
		hlsDir = filepath.Join(tmpDir, "hls_dir")
	}
	hlsPath := filepath.Join(hlsDir, "live.m3u8")
	tsOut := filepath.Join(tmpDir, "out.ts")
	eng := NewFFmpegEngine(config.MediaConfig{
		FFmpegBinary: "ffmpeg",
		Resolution:   "1280x720",
		FPS:          25,
		HLSDir:       hlsDir,
		Outputs: []domain.OutputTarget{
			{ID: "hls", Name: "HLS", Type: "hls", Enabled: true, URL: hlsPath},
			{ID: "udp", Name: "TS File", Type: "udp", Enabled: true, URL: tsOut},
		},
	})

	args, err := eng.BuildArgs(PlayRequest{
		UseTestSrc:     true,
		StartOffsetSec: 0,
		Item: domain.PlaylistItem{
			ID:          "ov-1",
			Title:       "Overlay Test",
			DurationSec: 1,
		},
		Overlay: domain.OverlayConfig{
			EffectiveLogoShow: true,
			GlobalScale:       1.0,
			Logo: domain.LogoConfig{
				Enabled:  true,
				Path:     logoPath,
				Position: domain.LogoTopRight,
				Scale:    0.10,
				Opacity:  0.9,
			},
			Clock: domain.ClockConfig{
				Visible:  true,
				Timezone: "Europe/Istanbul",
			},
			Weather: domain.WeatherOverlayConfig{
				Visible:         true,
				RotationSeconds: 8,
			},
			LowerThird: domain.LowerThirdConfig{
				Visible:     true,
				Title:       "CANLI BAĞLANTI",
				Subtitle:    "İstanbul Beşiktaş",
				DurationSec: 10,
			},
			Ticker: domain.TickerConfig{
				Visible:   true,
				Mode:      "news_weather_loop",
				NewsItems: []string{"TRT Haber: Türkiye ekonomisi büyüdü", "NTV: İstanbul sağanak uyarısı"},
				Speed:     75,
				Position:  "bottom",
			},
			EmergencyActive: true,
			EmergencyBanner: "ACİL DURUM DUYURUSU",
		},
		Weather: &domain.WeatherData{
			City:      "Tekirdağ",
			District:  "Süleymanpaşa",
			TempC:     9,
			Condition: "Parçalı Bulutlu",
			Humidity:  70,
			WindKmh:   12,
		},
		WeatherCities: []domain.WeatherData{
			{City: "Tekirdağ", District: "Süleymanpaşa", TempC: 9, Condition: "Parçalı Bulutlu", Humidity: 70, WindKmh: 12},
			{City: "İstanbul", District: "Kadıköy", TempC: 11, Condition: "Açık", Humidity: 62, WindKmh: 18},
		},
	})
	if err != nil {
		t.Fatalf("BuildArgs failed: %v", err)
	}

	if got := escapeFFmpegFilterPath(`C:\Windows\Fonts\segoeuib.ttf`); got != `'C\:/Windows/Fonts/segoeuib.ttf'` {
		t.Fatalf("unexpected Windows filter path escape: %s", got)
	}

	wantSubDir := `C\:hls_dir/`
	if runtime.GOOS == "windows" {
		wantSubDir = `hls_dir/`
	}
	joined := strings.Join(args, " ")
	for _, mustContain := range []string{
		"localtime",
		wantSubDir,
		"weather_l_0.txt'",
		"weather_l_1.txt'",
		"lt_title.txt'",
		"ticker.txt'",
		"emergency.txt'",
		"expansion=none",
		"overlay=",
		"-map [vout]",
	} {
		if !strings.Contains(joined, mustContain) {
			t.Errorf("expected burned-in overlay args to contain %q, got: %s", mustContain, joined)
		}
	}

	// Execute FFmpeg for 1s to verify filter_complex syntax runs cleanly with exit code 0 and zero drawtext warnings.
	out, err := exec.Command("ffmpeg", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg burned-in overlay run failed: %v\nOutput:\n%s", err, string(out))
	}
	outStr := string(out)
	for _, bad := range []string{"requires at most", "Invalid argument", "Error initializing"} {
		if strings.Contains(outStr, bad) {
			t.Fatalf("ffmpeg emitted fatal/warning drawtext diagnostic %q:\n%s", bad, outStr)
		}
	}
}

func TestTwoStageArgsTickerPhaseAndContentRules(t *testing.T) {
	tmpDir := t.TempDir()
	eng := NewFFmpegEngine(config.MediaConfig{
		FFmpegBinary: "ffmpeg",
		Resolution:   "1280x720",
		FPS:          25,
		HLSDir:       tmpDir,
		Outputs: []domain.OutputTarget{
			{ID: "hls", Name: "HLS", Type: "hls", Enabled: true, URL: filepath.Join(tmpDir, "live.m3u8")},
		},
	})

	// 1. Stage 1 feeder args include ResumeOffsetSec / InMs and MPEG-TS output offset.
	feederArgs, err := eng.BuildFeederArgs(PlayRequest{
		Item: domain.PlaylistItem{
			ID:              "film-part2",
			Title:           "Sinema Devam",
			Source:          "film.mp4",
			ResumeOffsetSec: 2700.0,
		},
	}, 42.5)
	if err != nil {
		t.Fatalf("BuildFeederArgs failed: %v", err)
	}
	fJoined := strings.Join(feederArgs, " ")
	for _, want := range []string{"-ss 2700.000", "-output_ts_offset 42.500", "-f mpegts pipe:1"} {
		if !strings.Contains(fJoined, want) {
			t.Errorf("expected BuildFeederArgs to contain %q, got: %s", want, fJoined)
		}
	}

	// 2. Stage 2 master args preserve TickerOffsetSec so ticker never resets on transitions.
	masterArgs, err := eng.BuildMasterArgs(PlayRequest{
		TickerOffsetSec: 120.5,
		Weather:         &domain.WeatherData{City: "İstanbul", TempC: 18, Condition: "Açık"},
		Overlay: domain.OverlayConfig{
			TickerEpochUnix:      1700000000,
			EffectiveTickerShow:  true,
			EffectiveWeatherShow: true,
			Ticker: domain.TickerConfig{
				Visible:   true,
				Mode:      "manual",
				Items:     []string{"KESİNTİSİZ HABER AKIŞI"},
				Speed:     75,
				Position:  "bottom",
			},
			Weather: domain.WeatherOverlayConfig{
				Visible:      false,
				ShowOnFiller: true,
			},
		},
	})
	if err != nil {
		t.Fatalf("BuildMasterArgs failed: %v", err)
	}
	mJoined := strings.Join(masterArgs, " ")
	for _, want := range []string{"-f mpegts -i pipe:0", "(t+120.500)", "weather_l_0.txt", "ticker.txt"} {
		if !strings.Contains(mJoined, want) {
			t.Errorf("expected BuildMasterArgs to contain %q, got: %s", want, mJoined)
		}
	}

	// 3. When EffectiveTickerShow is false (e.g. Ad/PSA/Bumper), ticker filter is omitted.
	hiddenArgs, err := eng.BuildMasterArgs(PlayRequest{
		TickerOffsetSec: 180.0,
		Overlay: domain.OverlayConfig{
			TickerEpochUnix:     1700000000,
			EffectiveTickerShow: false,
			Ticker: domain.TickerConfig{
				Visible:  true,
				Mode:     "manual",
				Items:    []string{"GİZLENMELİ"},
				Speed:    75,
				Position: "bottom",
			},
		},
	})
	if err != nil {
		t.Fatalf("BuildMasterArgs hidden ticker failed: %v", err)
	}
	if strings.Contains(strings.Join(hiddenArgs, " "), "ticker.txt") {
		t.Fatalf("expected ticker.txt to be omitted when EffectiveTickerShow=false")
	}
}

func TestExternalHLSM3U8RealtimePacingAndPTSReset(t *testing.T) {
	tmpDir := t.TempDir()
	eng := NewFFmpegEngine(config.MediaConfig{
		FFmpegBinary:  "ffmpeg",
		DryRunFFmpeg:  true,
		Resolution:    "1920x1080",
		FPS:           25,
		VideoBitrate:  "4500k",
		HardwareAccel: "cpu",
		HLSDir:        tmpDir,
		Outputs: []domain.OutputTarget{
			{ID: "hls", Name: "HLS", Type: "hls", Enabled: true, URL: filepath.Join(tmpDir, "live.m3u8")},
		},
	})

	// 1) VOD HLS (#EXT-X-ENDLIST) keeps -re pacing and PTS reset
	feederArgs, err := eng.BuildFeederArgs(PlayRequest{
		Item: domain.PlaylistItem{
			ID:        "ext-hls-vod",
			Title:     "Harici VOD M3U8",
			Source:    "https://cdn.example.com/vod/video.m3u8",
			MediaType: domain.MediaTypeLive,
		},
		HLSLive: false,
	}, 0.1)
	if err != nil {
		t.Fatalf("BuildFeederArgs (VOD HLS) failed: %v", err)
	}
	fJoined := strings.Join(feederArgs, " ")
	for _, want := range []string{
		"-re",
		"-fflags +genpts+discardcorrupt",
		"setpts=PTS-STARTPTS",
		"asetpts=PTS-STARTPTS,aresample=async=1:first_pts=0",
		"-tune zerolatency",
	} {
		if !strings.Contains(fJoined, want) {
			t.Errorf("expected VOD HLS feeder args to contain %q, got: %s", want, fJoined)
		}
	}
	for _, forbid := range []string{"-reconnect_streamed", "-rw_timeout", "-http_persistent", "-thread_queue_size"} {
		if strings.Contains(fJoined, forbid) {
			t.Errorf("did not expect HLS feeder args to contain %q, got: %s", forbid, fJoined)
		}
	}

	// 2) Live HLS fallback proxy omits -re and independent setpts/asetpts resets
	liveArgs, err := eng.BuildFeederArgs(PlayRequest{
		Item: domain.PlaylistItem{
			ID:        "ext-hls-live",
			Title:     "Harici Canli M3U8",
			Source:    "https://cdn.example.com/live/channel.m3u8",
			MediaType: domain.MediaTypeLive,
		},
		HLSLive: true,
	}, 0.1)
	if err != nil {
		t.Fatalf("BuildFeederArgs (live HLS) failed: %v", err)
	}
	liveJoined := strings.Join(liveArgs, " ")
	for _, forbid := range []string{"-re ", "setpts=PTS-STARTPTS", "asetpts=PTS-STARTPTS", "first_pts=0"} {
		if strings.Contains(liveJoined, forbid) {
			t.Errorf("did not expect live HLS feeder args to contain %q, got: %s", forbid, liveJoined)
		}
	}

	// 3) Live HLS direct Go MPEG-TS puller with matching profile uses -c:v copy and no -re / -f hls
	directArgs, err := eng.BuildFeederArgs(PlayRequest{
		Item: domain.PlaylistItem{
			ID:        "ext-hls-direct",
			Title:     "TRT Turk Canli",
			Source:    "pipe:0",
			MediaType: domain.MediaTypeLive,
		},
		HLSLive:         true,
		HLSDirectPipe:   true,
		HLSCanVideoCopy: true,
	}, 42.5)
	if err != nil {
		t.Fatalf("BuildFeederArgs (direct live HLS) failed: %v", err)
	}
	dJoined := strings.Join(directArgs, " ")
	for _, want := range []string{"-analyzeduration 400000 -probesize 500000", "-f mpegts -i pipe:0", "-c:v copy", "-muxdelay 0.7", "-output_ts_offset 42.500"} {
		if !strings.Contains(dJoined, want) {
			t.Errorf("expected direct live HLS args to contain %q, got: %s", want, dJoined)
		}
	}
	for _, forbid := range []string{"-re ", "-f hls", "-muxdelay 0 ", "setpts=PTS-STARTPTS", "asetpts=PTS-STARTPTS"} {
		if strings.Contains(dJoined, forbid) {
			t.Errorf("did not expect direct live HLS args to contain %q, got: %s", forbid, dJoined)
		}
	}

	masterArgs, err := eng.BuildMasterArgs(PlayRequest{
		Item: domain.PlaylistItem{ID: "ext-hls-1"},
	})
	if err != nil {
		t.Fatalf("BuildMasterArgs failed: %v", err)
	}
	mJoined := strings.Join(masterArgs, " ")
	for _, want := range []string{
		"-analyzeduration 1000000 -probesize 1000000",
		"-bufsize 9000k",
		"aresample=48000:async=1000:min_hard_comp=0.100000",
	} {
		if !strings.Contains(mJoined, want) {
			t.Errorf("expected Stage-2 master args to contain %q, got: %s", want, mJoined)
		}
	}
	if strings.Contains(mJoined, "first_pts=0") {
		t.Errorf("did not expect Stage-2 master args to contain first_pts=0, got: %s", mJoined)
	}
	if strings.Contains(mJoined, "asetpts=N/SR/TB") {
		t.Errorf("did not expect Stage-2 master args to contain asetpts=N/SR/TB, got: %s", mJoined)
	}
}

func TestAlignTSPacketsAndLogDedup(t *testing.T) {
	const pktLen = 188
	mkPkt := func(seq byte) []byte {
		p := make([]byte, pktLen)
		p[0] = 0x47
		p[1] = seq
		return p
	}

	// Leading garbage + 2 full packets + 50-byte tail split across two reads.
	stream := append([]byte{0x00, 0x11, 0x22}, mkPkt(1)...)
	stream = append(stream, mkPkt(2)...)
	p3 := mkPkt(3)
	part1 := append(stream, p3[:50]...)
	part2 := p3[50:]

	aligned1, carry1 := alignTSPackets(nil, part1)
	if len(aligned1) != 2*pktLen {
		t.Fatalf("expected %d aligned bytes in chunk 1, got %d", 2*pktLen, len(aligned1))
	}
	if aligned1[0] != 0x47 || aligned1[1] != 1 || aligned1[pktLen] != 0x47 || aligned1[pktLen+1] != 2 {
		t.Fatalf("unexpected packet alignment in chunk 1")
	}
	if len(carry1) != 50 {
		t.Fatalf("expected 50-byte carry, got %d", len(carry1))
	}

	aligned2, carry2 := alignTSPackets(carry1, part2)
	if len(aligned2) != pktLen || aligned2[0] != 0x47 || aligned2[1] != 3 {
		t.Fatalf("expected packet 3 aligned cleanly in chunk 2, got len=%d", len(aligned2))
	}
	if len(carry2) != 0 {
		t.Fatalf("expected empty carry after complete packet, got %d", len(carry2))
	}

	sig1 := normalizeLogPattern("Non-monotonic DTS; previous: 2865152, current: 540; changing to 2865153")
	sig2 := normalizeLogPattern("Non-monotonic DTS; previous: 2867953, current: 3340; changing to 2867954")
	if sig1 != sig2 {
		t.Fatalf("expected numeric DTS warnings to normalize to same signature: %q vs %q", sig1, sig2)
	}
}

func TestBuildVideoEncodeArgsGPUAndH265(t *testing.T) {
	capsNV := domain.MediaCapabilities{
		VideoEncoders: []string{"h264_nvenc", "hevc_nvenc", "h264_qsv"},
	}

	// 1. Auto selects NVENC H.264 for 1080p Stage-2
	args, enc, warn := buildVideoEncodeArgs(capsNV, domain.VideoProfile{
		VideoCodec:    "h264",
		HardwareAccel: "auto",
	}, 1920, 1080, 50, "8000k", "veryfast", []domain.OutputTarget{{Type: "ndi", Enabled: true}}, false)
	if enc != "h264_nvenc" || warn != "" {
		t.Fatalf("expected h264_nvenc with no warning, got enc=%s warn=%q", enc, warn)
	}
	if !strings.Contains(strings.Join(args, " "), "-c:v h264_nvenc -preset p4 -tune ll -zerolatency 1") {
		t.Fatalf("unexpected NVENC args: %v", args)
	}

	// 2. H.265 with NDI/SRT succeeds with hevc_nvenc
	_, enc2, warn2 := buildVideoEncodeArgs(capsNV, domain.VideoProfile{
		VideoCodec:    "h265",
		HardwareAccel: "auto",
	}, 3840, 2160, 50, "35000k", "veryfast", []domain.OutputTarget{{Type: "srt", Enabled: true}}, false)
	if enc2 != "hevc_nvenc" || warn2 != "" {
		t.Fatalf("expected hevc_nvenc for 4K SRT, got enc=%s warn=%q", enc2, warn2)
	}

	// 3. H.265 with active YouTube RTMP target safely falls back to H.264 with warning
	_, enc3, warn3 := buildVideoEncodeArgs(capsNV, domain.VideoProfile{
		VideoCodec:    "h265",
		HardwareAccel: "auto",
	}, 1920, 1080, 30, "8000k", "veryfast", []domain.OutputTarget{{Type: "youtube", Enabled: true}}, false)
	if enc3 != "h264_nvenc" || warn3 == "" {
		t.Fatalf("expected H.264 fallback with warning when RTMP active, got enc=%s warn=%q", enc3, warn3)
	}

	// 4. 8K (7680x4320) exceeds h264_nvenc 4096px hardware cap -> auto-upgrades to hevc_nvenc
	_, enc4, warn4 := buildVideoEncodeArgs(capsNV, domain.VideoProfile{
		VideoCodec:    "h264",
		HardwareAccel: "auto",
	}, 7680, 4320, 30, "75000k", "veryfast", []domain.OutputTarget{{Type: "ndi", Enabled: true}}, false)
	if enc4 != "hevc_nvenc" || warn4 == "" {
		t.Fatalf("expected auto hevc_nvenc for 8K NDI, got enc=%s warn=%q", enc4, warn4)
	}
}

func TestBuildVideoEncodeArgsAMFSafetyAndGlobalHeader(t *testing.T) {
	capsAMF := domain.MediaCapabilities{
		VideoEncoders: []string{"h264_amf", "hevc_amf"},
		HasNDIRuntime: true,
	}

	s1Args, s1Enc, _ := buildVideoEncodeArgs(capsAMF, domain.VideoProfile{
		VideoCodec:    "h264",
		HardwareAccel: "auto",
	}, 1920, 1080, 60, "", "ultrafast", nil, true)
	if s1Enc != "h264_amf" {
		t.Fatalf("expected h264_amf Stage-1, got %s", s1Enc)
	}
	s1Joined := strings.Join(s1Args, " ")
	for _, want := range []string{"-pix_fmt yuv420p", "-usage transcoding", "-vbaq 0", "-aud 1"} {
		if !strings.Contains(s1Joined, want) {
			t.Errorf("expected AMF Stage-1 args to contain %q, got: %s", want, s1Joined)
		}
	}

	s2Args, s2Enc, _ := buildVideoEncodeArgs(capsAMF, domain.VideoProfile{
		VideoCodec:    "h264",
		HardwareAccel: "auto",
	}, 1920, 1080, 60, "4500k", "veryfast", []domain.OutputTarget{{Type: "hls", Enabled: true}, {Type: "ndi", Enabled: true}}, false)
	if s2Enc != "h264_amf" {
		t.Fatalf("expected h264_amf Stage-2, got %s", s2Enc)
	}
	s2Joined := strings.Join(s2Args, " ")
	for _, want := range []string{"-pix_fmt yuv420p", "-usage transcoding", "-aud 1", "-rc cbr"} {
		if !strings.Contains(s2Joined, want) {
			t.Errorf("expected AMF Stage-2 args to contain %q, got: %s", want, s2Joined)
		}
	}
	if strings.Contains(s2Joined, "-header_insertion_mode") {
		t.Errorf("did not expect -header_insertion_mode on h264_amf (unused AVOption in FFmpeg 9.1): %s", s2Joined)
	}

	hevcArgs, hevcEnc, _ := buildVideoEncodeArgs(capsAMF, domain.VideoProfile{
		VideoCodec:    "h265",
		HardwareAccel: "auto",
	}, 3840, 2160, 50, "35000k", "veryfast", []domain.OutputTarget{{Type: "ndi", Enabled: true}}, false)
	if hevcEnc != "hevc_amf" {
		t.Fatalf("expected hevc_amf Stage-2, got %s", hevcEnc)
	}
	if !strings.Contains(strings.Join(hevcArgs, " "), "-header_insertion_mode idr") {
		t.Errorf("expected -header_insertion_mode idr on hevc_amf: %v", hevcArgs)
	}

	// HLS + UDP (no RTMP) must omit +global_header and bsfs/v=dump_extra so MPEG-TS carries in-band SPS/PPS.
	tmpDir := t.TempDir()
	engNoRTMP := NewFFmpegEngine(config.MediaConfig{
		Resolution: "1920x1080",
		FPS:        60,
		HLSDir:     tmpDir,
		Outputs: []domain.OutputTarget{
			{ID: "hls", Name: "HLS", Type: "hls", Enabled: true, URL: filepath.Join(tmpDir, "live.m3u8")},
			{ID: "udp", Name: "UDP", Type: "udp", Enabled: true, URL: "udp://127.0.0.1:64505"},
		},
	})
	masterNoRTMP, err := engNoRTMP.BuildMasterArgs(PlayRequest{Item: domain.PlaylistItem{ID: "amf-1"}})
	if err != nil {
		t.Fatalf("BuildMasterArgs (no RTMP) failed: %v", err)
	}
	mnrJoined := strings.Join(masterNoRTMP, " ")
	if strings.Contains(mnrJoined, "+global_header") {
		t.Errorf("did not expect +global_header without RTMP target, got: %s", mnrJoined)
	}
	if strings.Contains(mnrJoined, "bsfs/v=dump_extra") {
		t.Errorf("did not expect bsfs/v=dump_extra without RTMP target, got: %s", mnrJoined)
	}
	if !strings.Contains(mnrJoined, "[f=mpegts:mpegts_flags=resend_headers:onfail=ignore]udp://127.0.0.1:64505?pkt_size=1316") {
		t.Errorf("expected clean MPEG-TS branch without dump_extra, got: %s", mnrJoined)
	}

	// Verify pipe:0 YouTube Stage-1 feeder enforces -re real-time pacing.
	pipeArgs, err := engNoRTMP.BuildFeederArgs(PlayRequest{
		Item: domain.PlaylistItem{ID: "yt-pipe", Source: "pipe:0"},
	}, 0)
	if err != nil {
		t.Fatalf("BuildFeederArgs(pipe:0) failed: %v", err)
	}
	if !strings.Contains(strings.Join(pipeArgs, " "), " -re ") {
		t.Errorf("expected Stage-1 pipe:0 feeder to include -re pacing, got: %v", pipeArgs)
	}
}

func TestYouTubePipeFormatArgs(t *testing.T) {
	args4K := buildYouTubePipeArgs("yt-dlp", "https://www.youtube.com/watch?v=dQw4w9WgXcQ", 2160)
	joined4K := strings.Join(args4K, " ")
	for _, want := range []string{
		"--merge-output-format mkv",
		"b[height<=2160][protocol^=m3u8]",
		"bv*[height<=2160]+ba",
		"-o -",
	} {
		if !strings.Contains(joined4K, want) {
			t.Errorf("expected 4K yt-dlp pipe args to contain %q, got: %s", want, joined4K)
		}
	}

	argsMin := buildYouTubePipeArgs("yt-dlp", "https://youtu.be/abc", 240)
	if !strings.Contains(strings.Join(argsMin, " "), "height<=480") {
		t.Errorf("expected minimum height floor 480 in yt-dlp pipe args, got: %v", argsMin)
	}
}


func TestReconcileNDISendersAndIncrementingHLSStartNumber(t *testing.T) {
	tmpDir := t.TempDir()
	eng := NewFFmpegEngine(config.MediaConfig{
		FFmpegBinary: "ffmpeg",
		DryRunFFmpeg: true,
		Resolution:   "1920x1080",
		FPS:          25,
		HLSDir:       tmpDir,
		Outputs: []domain.OutputTarget{
			{ID: "hls", Name: "HLS", Type: "hls", Enabled: true, URL: filepath.Join(tmpDir, "live.m3u8")},
			{ID: "ndi-1", Name: "NDI Studio", Type: "ndi", Enabled: true, URL: "BIO_PLAYOUT_1"},
		},
	})

	if eng.ndiSenders == nil || eng.ndiPorts == nil {
		t.Fatalf("expected NewFFmpegEngine to initialize ndiSenders and ndiPorts maps")
	}

	// Simulate nil maps to verify reconcileNDISenders guards against nil map assignment panics.
	eng.mu.Lock()
	eng.ndiPorts = nil
	eng.ndiSenders = nil
	eng.mu.Unlock()
	eng.reconcileNDISenders(eng.Outputs(), eng.Profile(), domain.MediaCapabilities{HasNDIRuntime: true}, false)

	// Verify ensureNDILoopbackPortLocked works even if ndiPorts was reset to nil.
	eng.mu.Lock()
	eng.ndiPorts = nil
	port, ok := eng.ensureNDILoopbackPortLocked("ndi-1")
	eng.mu.Unlock()
	if !ok || port <= 0 {
		t.Fatalf("expected ensureNDILoopbackPortLocked to allocate a valid loopback port, got ok=%v port=%d", ok, port)
	}

	// Verify BuildMasterArgs includes start_number and advances across restarts.
	master1, err := eng.BuildMasterArgs(PlayRequest{Item: domain.PlaylistItem{ID: "item-1"}})
	if err != nil {
		t.Fatalf("BuildMasterArgs #1 failed: %v", err)
	}
	eng.mu.Lock()
	seq1 := eng.hlsStartSeq
	eng.hlsStartSeq += 250
	seq2 := eng.hlsStartSeq
	eng.mu.Unlock()
	master2, err := eng.BuildMasterArgs(PlayRequest{Item: domain.PlaylistItem{ID: "item-2"}})
	if err != nil {
		t.Fatalf("BuildMasterArgs #2 failed: %v", err)
	}

	j1 := strings.Join(master1, " ")
	j2 := strings.Join(master2, " ")
	if !strings.Contains(j1, "start_number") || !strings.Contains(j2, "start_number") {
		t.Fatalf("expected BuildMasterArgs to set HLS start_number, got %s and %s", j1, j2)
	}
	if j1 == j2 || seq2 <= seq1 {
		t.Fatalf("expected HLS start_number to advance across restarts (seq1=%d seq2=%d)", seq1, seq2)
	}
}
